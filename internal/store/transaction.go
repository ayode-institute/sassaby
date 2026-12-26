// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"sort"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/ayode-institute/sassaby/internal/jsonvalue"
	"github.com/ayode-institute/sassaby/internal/tablemeta"
)

const (
	transactionRoot    = ".sassaby-transactions"
	journalName        = "journal.json"
	journalVersion     = 1
	transactionFileMod = 0666
)

// TransactionOp is one ordered operation in a control-socket transaction.
// Records is a pointer so a write operation must supply the field explicitly;
// an empty records list is valid, while an omitted or null field is rejected.
type TransactionOp struct {
	Op        string             `json:"op"`
	Path      string             `json:"path"`
	Records   *[]json.RawMessage `json:"records,omitempty"`
	IfVersion string             `json:"ifVersion,omitempty"`
}

// TransactionResult is the ordered result of one transaction operation.
type TransactionResult struct {
	Op      string            `json:"op"`
	Path    string            `json:"path"`
	Version string            `json:"version,omitempty"`
	Records []json.RawMessage `json:"records,omitempty"`
	Count   int               `json:"count"`
}

type txnTable struct {
	path        string
	origExists  bool
	origData    []byte
	origMeta    tablemeta.Meta
	exists      bool
	values      []any
	valuesValid bool
	curData     []byte
	curVersion  string
	curCount    int64
}

type tableChange struct {
	target string
	delete bool
	data   []byte
	meta   tablemeta.Meta
	exists bool // the target existed before this transaction
}

type journalAction struct {
	Kind    string `json:"kind"`
	Target  string `json:"target"`
	Staged  string `json:"staged,omitempty"`
	Version string `json:"version,omitempty"`
	Length  int64  `json:"length,omitempty"`
	Count   int64  `json:"count,omitempty"`
}

type transactionJournal struct {
	Version int             `json:"version"`
	Actions []journalAction `json:"actions"`
}

// PreparedTransaction holds locks and in-memory results until the control
// server has checked the response size. Commit publishes the staged changes;
// Abort releases the locks without changing the store.
type PreparedTransaction struct {
	s       *Store
	results []TransactionResult
	changes []tableChange
	release func()
	done    bool
}

// Results returns the ordered operation results for the response.
func (p *PreparedTransaction) Results() []TransactionResult { return p.results }

// Abort releases the transaction locks without publishing anything.
func (p *PreparedTransaction) Abort() {
	if p.release != nil {
		p.release()
		p.release = nil
	}
}

// Commit stages and publishes the transaction's changes. Once the redo journal
// is durable the transaction is committed and startup recovery will roll it
// forward after a crash.
func (p *PreparedTransaction) Commit() error {
	if p.done {
		return syscall.EINVAL
	}
	p.done = true
	defer p.Abort()
	if p.s.poisoned() != nil {
		return syscall.EIO
	}
	if len(p.changes) == 0 {
		return nil
	}
	if err := p.s.commitTransaction(p.changes); err != nil {
		if errors.Is(err, ErrDeclaredSecret) {
			return syscall.EACCES
		}
		return err
	}
	return nil
}

func validTxnOp(op TransactionOp) error {
	if strings.TrimSpace(op.Path) == "" {
		return syscall.EINVAL
	}
	switch op.Op {
	case "get", "delete":
		if op.Records != nil {
			return syscall.EINVAL
		}
	case "put", "create", "append":
		if op.Records == nil {
			return syscall.EINVAL
		}
		if op.Op == "create" && op.IfVersion != "" {
			return syscall.EINVAL
		}
	default:
		return syscall.EINVAL
	}
	return nil
}

// PrepareTransaction acquires the store namespace read lock and all resolved
// table locks in sorted order, builds the in-memory final state in request
// order, and returns a prepared transaction. Nothing is staged on disk until
// Commit.
func (s *Store) PrepareTransaction(ops []TransactionOp) (*PreparedTransaction, error) {
	if len(ops) == 0 {
		return nil, syscall.EINVAL
	}
	s.ns.RLock()
	nsHeld := true
	defer func() {
		if nsHeld {
			s.ns.RUnlock()
		}
	}()
	resolved := make([]string, len(ops))
	keys := make([]string, 0, len(ops))
	for i, op := range ops {
		if err := validTxnOp(op); err != nil {
			return nil, err
		}
		p, err := s.resolveTable(op.Path)
		if err != nil {
			return nil, err
		}
		resolved[i] = p
		keys = append(keys, p)
	}
	unlock := s.lockTables(keys...)
	if s.poisoned() != nil {
		unlock()
		return nil, syscall.EIO
	}
	release := func() {
		unlock()
		s.ns.RUnlock()
	}
	nsHeld = false
	ok := false
	defer func() {
		if !ok {
			release()
		}
	}()
	states := make(map[string]*txnTable)
	results := make([]TransactionResult, len(ops))
	for i, op := range ops {
		p := resolved[i]
		st := states[p]
		if st == nil {
			var err error
			st, err = s.loadTxnTable(p)
			if err != nil {
				return nil, err
			}
			states[p] = st
		}
		result, err := s.applyTxnOp(st, op)
		if err != nil {
			return nil, err
		}
		result.Op = op.Op
		result.Path = op.Path
		results[i] = result
	}
	changes, err := s.txnChanges(states)
	if err != nil {
		return nil, err
	}
	ok = true
	return &PreparedTransaction{s: s, results: results, changes: changes, release: release}, nil
}

func (s *Store) loadTxnTable(p string) (*txnTable, error) {
	st := &txnTable{path: p}
	data, meta, err := s.readTable(p)
	if err == nil {
		st.origExists = true
		st.origData = data
		st.origMeta = meta
		st.exists = true
		st.curData = data
		st.curVersion = meta.Version
		st.curCount = meta.Count
		return st, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	return nil, err
}

func parseTxnRecords(records []json.RawMessage) ([]any, error) {
	out := make([]any, 0, len(records))
	for _, raw := range records {
		values, err := jsonvalue.Parse([]byte(raw))
		if err != nil {
			return nil, fmt.Errorf("%w: invalid record: %v", syscall.EINVAL, err)
		}
		if len(values) != 1 {
			return nil, fmt.Errorf("%w: each transaction record must be one JSON value", syscall.EINVAL)
		}
		out = append(out, values[0])
	}
	return out, nil
}

func (s *Store) setTxnValues(st *txnTable, values []any) error {
	data := jsonvalue.Lines(values)
	if int64(len(data)) > s.opts.MaxBytes {
		return syscall.EFBIG
	}
	st.exists = true
	st.values = values
	st.valuesValid = true
	st.curData = data
	meta := metaFor(data)
	st.curVersion = meta.Version
	st.curCount = meta.Count
	return nil
}

func (s *Store) ensureTxnValues(st *txnTable) error {
	if st.valuesValid {
		return nil
	}
	values, err := jsonvalue.Parse(st.curData)
	if err != nil {
		return syscall.EIO
	}
	st.values = values
	st.valuesValid = true
	st.curCount = int64(len(values))
	return nil
}

func (s *Store) applyTxnOp(st *txnTable, op TransactionOp) (TransactionResult, error) {
	switch op.Op {
	case "get":
		if !st.exists {
			if op.IfVersion != "" {
				return TransactionResult{}, syscall.ESTALE
			}
			return TransactionResult{}, syscall.ENOENT
		}
		if op.IfVersion != "" && op.IfVersion != st.curVersion {
			return TransactionResult{}, syscall.ESTALE
		}
		if err := s.ensureTxnValues(st); err != nil {
			return TransactionResult{}, err
		}
		records := make([]json.RawMessage, 0, len(st.values))
		for _, v := range st.values {
			records = append(records, json.RawMessage(jsonvalue.Canonical(v)))
		}
		return TransactionResult{Version: st.curVersion, Records: records, Count: len(records)}, nil
	case "put", "create", "append":
		values, err := parseTxnRecords(*op.Records)
		if err != nil {
			return TransactionResult{}, err
		}
		switch op.Op {
		case "create":
			if st.exists {
				return TransactionResult{}, syscall.EEXIST
			}
			if err := s.setTxnValues(st, values); err != nil {
				return TransactionResult{}, err
			}
			return TransactionResult{Version: st.curVersion, Count: int(st.curCount)}, nil
		case "put":
			if op.IfVersion != "" {
				if !st.exists || op.IfVersion != st.curVersion {
					return TransactionResult{}, syscall.ESTALE
				}
			}
			if err := s.setTxnValues(st, values); err != nil {
				return TransactionResult{}, err
			}
			return TransactionResult{Version: st.curVersion, Count: int(st.curCount)}, nil
		default: // append
			if op.IfVersion != "" {
				if !st.exists || op.IfVersion != st.curVersion {
					return TransactionResult{}, syscall.ESTALE
				}
			}
			if st.exists {
				if err := s.ensureTxnValues(st); err != nil {
					return TransactionResult{}, err
				}
			}
			combined := append(append([]any(nil), st.values...), values...)
			if err := s.setTxnValues(st, combined); err != nil {
				return TransactionResult{}, err
			}
			return TransactionResult{Version: st.curVersion, Count: int(st.curCount)}, nil
		}
	case "delete":
		if !st.exists {
			if op.IfVersion != "" {
				return TransactionResult{}, syscall.ESTALE
			}
			return TransactionResult{}, syscall.ENOENT
		}
		if op.IfVersion != "" && op.IfVersion != st.curVersion {
			return TransactionResult{}, syscall.ESTALE
		}
		version := st.curVersion
		count := int(st.curCount)
		if st.valuesValid {
			count = len(st.values)
		}
		st.exists = false
		st.values = nil
		st.valuesValid = false
		st.curData = nil
		st.curVersion = ""
		st.curCount = 0
		return TransactionResult{Version: version, Count: count}, nil
	}
	return TransactionResult{}, syscall.EINVAL
}

func (s *Store) txnChanges(states map[string]*txnTable) ([]tableChange, error) {
	paths := make([]string, 0, len(states))
	for p := range states {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	changes := make([]tableChange, 0, len(paths))
	for _, p := range paths {
		st := states[p]
		switch {
		case st.origExists && !st.exists:
			info, err := s.root.Lstat(p)
			if err != nil {
				return nil, err
			}
			if err := writable(info); err != nil {
				return nil, err
			}
			changes = append(changes, tableChange{target: p, delete: true, exists: true})
		case !st.origExists && !st.exists:
			continue
		case st.exists:
			if !st.valuesValid {
				continue
			}
			if st.origExists && bytes.Equal(st.curData, st.origData) && st.curVersion == st.origMeta.Version {
				continue
			}
			if int64(len(st.curData)) > s.opts.MaxBytes {
				return nil, syscall.EFBIG
			}
			if _, found := s.opts.Redactions.Find(st.curData); found {
				return nil, syscall.EACCES
			}
			if st.origExists {
				info, err := s.root.Stat(p)
				if err != nil {
					return nil, err
				}
				if err := writable(info); err != nil {
					return nil, err
				}
			}
			changes = append(changes, tableChange{
				target: p,
				data:   append([]byte(nil), st.curData...),
				meta:   metaFor(st.curData),
				exists: st.origExists,
			})
		}
	}
	return changes, nil
}

func (s *Store) commitTransaction(changes []tableChange) error {
	if s.poisoned() != nil {
		return syscall.EIO
	}
	if err := s.root.Mkdir(transactionRoot, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	if info, err := s.root.Lstat(transactionRoot); err != nil {
		return err
	} else if !info.IsDir() {
		return syscall.ENOTDIR
	}
	if err := s.syncDir("."); err != nil {
		return err
	}
	txDir := path.Join(transactionRoot, fmt.Sprintf("tx-%d-%d", os.Getpid(), tempCounter()))
	if err := s.root.Mkdir(txDir, 0o700); err != nil {
		return err
	}
	cleanup := func() {
		_ = s.root.RemoveAll(txDir)
	}
	journal := transactionJournal{Version: journalVersion}
	for i, change := range changes {
		action := journalAction{Target: change.target}
		if change.delete {
			action.Kind = "delete"
			journal.Actions = append(journal.Actions, action)
			continue
		}
		action.Kind = "write"
		action.Staged = fmt.Sprintf("%04d.data", i)
		action.Version = change.meta.Version
		action.Length = change.meta.Length
		action.Count = change.meta.Count
		if err := s.stageTransactionFile(path.Join(txDir, action.Staged), change); err != nil {
			cleanup()
			return err
		}
		journal.Actions = append(journal.Actions, action)
	}
	encoded, err := json.Marshal(journal)
	if err != nil {
		cleanup()
		return syscall.EIO
	}
	encoded = append(encoded, '\n')
	journalRel := path.Join(txDir, journalName)
	journalTmp := path.Join(txDir, "journal.tmp")
	f, err := s.root.OpenFile(journalTmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		cleanup()
		return err
	}
	if _, err = f.Write(encoded); err == nil {
		err = s.syncFile(f)
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		cleanup()
		return err
	}
	if err := s.root.Rename(journalTmp, journalRel); err != nil {
		cleanup()
		return err
	}
	if err := s.syncDir(txDir); err != nil {
		cleanup()
		return err
	}
	if err := s.syncDir(transactionRoot); err != nil {
		cleanup()
		return err
	}
	// From here on the redo journal is durable: recovery rolls this transaction
	// forward if publication stops partway.
	if s.testTransactionHook != nil {
		if err := s.testTransactionHook("journal", 0); err != nil {
			s.poison(err)
			return err
		}
	}
	if err := s.publishJournal(txDir, journal); err != nil {
		s.poison(err)
		return err
	}
	if s.testTransactionHook != nil {
		if err := s.testTransactionHook("cleanup", len(journal.Actions)-1); err != nil {
			s.poison(err)
			return err
		}
	}
	if err := s.root.RemoveAll(txDir); err != nil {
		s.poison(err)
		return err
	}
	if err := s.syncDir(transactionRoot); err != nil {
		s.poison(err)
		return err
	}
	return nil
}

func (s *Store) stageTransactionFile(stagedRel string, change tableChange) error {
	parent := path.Dir(change.target)
	parentInfo, err := s.root.Stat(parent)
	if err != nil {
		return err
	}
	if !parentInfo.IsDir() {
		return syscall.ENOTDIR
	}
	var oldInfo os.FileInfo
	if change.exists {
		oldInfo, err = s.root.Stat(change.target)
		if err != nil {
			return err
		}
		if err := writable(oldInfo); err != nil {
			return err
		}
	}
	f, err := s.root.OpenFile(stagedRel, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err = f.Write(change.data); err != nil {
		return err
	}
	if change.exists {
		old, err := s.root.OpenFile(change.target, os.O_RDONLY|unix.O_NOFOLLOW, 0)
		if err != nil {
			return err
		}
		defer old.Close()
		if err := preserve(old, f, oldInfo); err != nil {
			return err
		}
	} else if err := f.Chmod(transactionFileMod); err != nil {
		return err
	}
	if err := tablemeta.Set(f, change.meta); err != nil {
		return err
	}
	return s.syncFile(f)
}

func (s *Store) publishJournal(txDir string, journal transactionJournal) error {
	for i, action := range journal.Actions {
		if err := s.applyJournalAction(txDir, action); err != nil {
			return err
		}
		if s.testTransactionHook != nil {
			if err := s.testTransactionHook("publish", i); err != nil {
				s.poison(err)
				return err
			}
		}
	}
	return nil
}

func (s *Store) applyJournalAction(txDir string, action journalAction) error {
	switch action.Kind {
	case "delete":
		err := s.root.Remove(action.Target)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := s.syncDir(path.Dir(action.Target)); err != nil {
			return err
		}
		return nil
	case "write":
		staged := path.Join(txDir, action.Staged)
		if _, err := s.root.Lstat(staged); err == nil {
			if err := s.root.Rename(staged, action.Target); err != nil {
				return err
			}
			if err := s.syncDir(path.Dir(action.Target)); err != nil {
				return err
			}
			return s.syncDir(txDir)
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return s.verifyJournalTarget(action)
	default:
		return syscall.EIO
	}
}

func (s *Store) verifyJournalTarget(action journalAction) error {
	f, err := s.root.OpenFile(action.Target, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() != action.Length {
		return syscall.EIO
	}
	meta, err := tablemeta.Get(f)
	if err != nil {
		return err
	}
	if meta.Version != action.Version || meta.Length != action.Length || meta.Count != action.Count {
		return syscall.EIO
	}
	return nil
}

func validJournalTarget(p string) bool {
	if p == "" || path.Clean(p) != p || strings.HasPrefix(p, "/") || p == "." || p == ".." || strings.HasPrefix(p, "../") {
		return false
	}
	if p == transactionRoot || strings.HasPrefix(p, transactionRoot+"/") {
		return false
	}
	return true
}

func validJournalStaged(p string) bool {
	return p != "" && path.Base(p) == p && p != "." && p != ".." && !strings.Contains(p, "/")
}

func (s *Store) readTransactionJournal(txDir string) (transactionJournal, error) {
	data, err := s.root.ReadFile(path.Join(txDir, journalName))
	if err != nil {
		return transactionJournal{}, err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var journal transactionJournal
	if err := decoder.Decode(&journal); err != nil {
		return transactionJournal{}, fmt.Errorf("decode transaction journal: %w", err)
	}
	if err := ensureJSONEOF(decoder); err != nil {
		return transactionJournal{}, fmt.Errorf("decode transaction journal: %w", err)
	}
	if journal.Version != journalVersion || len(journal.Actions) == 0 {
		return transactionJournal{}, syscall.EIO
	}
	for _, action := range journal.Actions {
		if !validJournalTarget(action.Target) {
			return transactionJournal{}, syscall.EIO
		}
		switch action.Kind {
		case "delete":
			if action.Staged != "" || action.Version != "" || action.Length != 0 || action.Count != 0 {
				return transactionJournal{}, syscall.EIO
			}
		case "write":
			if !validJournalStaged(action.Staged) || !tablemeta.ValidVersion(action.Version) ||
				action.Length < 0 || action.Count < 0 {
				return transactionJournal{}, syscall.EIO
			}
		default:
			return transactionJournal{}, syscall.EIO
		}
	}
	return journal, nil
}

func ensureJSONEOF(decoder *json.Decoder) error {
	var extra any
	err := decoder.Decode(&extra)
	if errors.Is(err, io.EOF) {
		return nil
	}
	if err == nil {
		return syscall.EINVAL
	}
	return err
}

// recoverTransactions rolls forward committed journals and removes incomplete
// pre-commit staging directories. Only one Store may hold the backing root
// lock, so recovery runs before the store serves requests.
func (s *Store) recoverTransactions() error {
	info, err := s.root.Lstat(transactionRoot)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return syscall.ENOTDIR
	}
	dir, err := s.root.Open(transactionRoot)
	if err != nil {
		return err
	}
	entries, readErr := dir.ReadDir(-1)
	closeErr := dir.Close()
	if readErr != nil {
		return readErr
	}
	if closeErr != nil {
		return closeErr
	}
	for _, entry := range entries {
		txDir := path.Join(transactionRoot, entry.Name())
		if !entry.IsDir() {
			return syscall.EIO
		}
		journal, err := s.readTransactionJournal(txDir)
		if errors.Is(err, os.ErrNotExist) {
			if err := s.root.RemoveAll(txDir); err != nil {
				return err
			}
			if err := s.syncDir(transactionRoot); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		if err := s.publishJournal(txDir, journal); err != nil {
			return err
		}
		if err := s.root.RemoveAll(txDir); err != nil {
			return err
		}
		if err := s.syncDir(transactionRoot); err != nil {
			return err
		}
	}
	return s.syncDir(".")
}
