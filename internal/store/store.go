// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

// Package store implements the Linux backing store independently of FUSE.
package store

import (
	"errors"
	"fmt"
	"github.com/ayode-institute/sassaby/internal/jsonvalue"
	"github.com/ayode-institute/sassaby/internal/reference"
	"github.com/ayode-institute/sassaby/internal/tablemeta"
	"github.com/ayode-institute/sassaby/redact"
	"golang.org/x/sys/unix"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
)

const DefaultPadding uint64 = 1 << 20
const DefaultMaxBytes int64 = 64 << 20

type Options struct {
	Padding  uint64
	MaxBytes int64
	// NoFSync skips every store fsync while keeping replacement, version,
	// journal and recovery behavior. It provides process-crash durability only;
	// an OS crash, power loss or filesystem failure may lose or reorder committed
	// state. The default (false) is fully fsynced durability.
	NoFSync bool
	// Redactions, when set, is the enforcement point for the fleet's rule that no
	// declared secret is ever persisted. A write whose bytes contain one is
	// refused, naming the secret's label; the store never rewrites content, so a
	// writer's own digest over what it wrote stays valid.
	Redactions *redact.Set
}

// ErrDeclaredSecret classifies a write refused because it carried a value the
// caller declared secret. The store never rewrites content: refusing keeps a
// writer's own digest over what it wrote valid.
var ErrDeclaredSecret = errors.New("write contains a declared secret")

// ErrUnmigrated reports a table whose metadata attribute is absent or
// disagrees with its size. Either the backing tree has not been converted by
// sassaby-migrate, or the file changed outside the store. The store has no
// fallback format and never writes one.
var ErrUnmigrated = errors.New("table metadata is missing or inconsistent; run sassaby-migrate on the backing tree")

// ErrNoAttributeSupport reports a backing filesystem that refuses the metadata
// attribute. There is no fallback: a store that cannot record a table's version
// refuses to serve the tree.
var ErrNoAttributeSupport = errors.New("backing filesystem does not support user extended attributes")

// DeclaredSecretError names the file and the secret's label, never the value.
type DeclaredSecretError struct {
	Path  string
	Label string
}

func (e *DeclaredSecretError) Error() string {
	return e.Path + " contains a declared secret " + e.Label
}

func (e *DeclaredSecretError) Unwrap() error { return ErrDeclaredSecret }

type Store struct {
	root     *os.Root
	rootPath string
	lock     *os.File
	opts     Options
	syncs    atomic.Int64

	// mu guards the lock table, the epoch map and the fault, which are small,
	// short-lived pieces of shared state. Table operations do not take it.
	mu     sync.Mutex
	locks  map[string]*tableLock
	epochs map[string]uint64
	fault  error

	// ns orders namespace operations against table mutations: a rename of a
	// directory cannot interleave with a commit under it, while commits on
	// different tables run together.
	ns sync.RWMutex

	// testPersistHook, when set by a test, runs inside a commit while that
	// table is locked. It exists so a test can prove what does not wait for it.
	testPersistHook func()
	// testFilterHook, when set by a test, runs inside DeleteWhere after the
	// table lock is held and before the replacement is persisted.
	testFilterHook func()
	// testTransactionHook, when set by a test, runs at transaction journal and
	// publication stages to simulate a crash.
	testTransactionHook func(stage string, index int) error
}

// tableLock serializes mutations of one table. refs keeps the map entry alive
// while another operation is waiting on it.
type tableLock struct {
	mu   sync.Mutex
	refs int
}
type Attr struct {
	DirectoryIno, DirectoryGen uint64
	Size                       uint64
	Mode                       uint32
	UID, GID                   uint32
	Atime, Mtime, Ctime        int64
	Nlink                      uint32
}
type Entry struct {
	Name string
	Dir  bool
	Link bool
}

func New(source string, opts Options) (*Store, error) {
	if opts.MaxBytes == 0 {
		opts.MaxBytes = DefaultMaxBytes
	}
	abs, e := filepath.Abs(source)
	if e != nil {
		return nil, e
	}
	abs, e = filepath.EvalSymlinks(abs)
	if e != nil {
		return nil, e
	}
	root, e := os.OpenRoot(abs)
	if e != nil {
		return nil, e
	}
	lock, e := root.Open(".")
	if e != nil {
		root.Close()
		return nil, e
	}
	if e = unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); e != nil {
		lock.Close()
		root.Close()
		return nil, e
	}
	if e = probeAttributes(root); e != nil {
		lock.Close()
		root.Close()
		return nil, e
	}
	s := &Store{root: root, rootPath: abs, lock: lock, opts: opts, locks: map[string]*tableLock{}, epochs: map[string]uint64{}}
	if e = s.recoverTransactions(); e != nil {
		_ = s.root.Close()
		_ = s.lock.Close()
		return nil, e
	}
	return s, nil
}

// probeAttributes refuses a backing filesystem that cannot record a table's
// version. The probe file is created under the root and removed immediately;
// hidden entries are already invisible to listings.
func probeAttributes(root *os.Root) error {
	name := fmt.Sprintf(".sassaby-probe-%d-%d", os.Getpid(), tempCounter())
	f, e := root.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return e
	}
	defer func() {
		_ = f.Close()
		_ = root.Remove(name)
	}()
	probe := tablemeta.Meta{Version: tablemeta.Version(nil)}
	if e = tablemeta.Set(f, probe); e != nil {
		return fmt.Errorf("%w: %v", ErrNoAttributeSupport, e)
	}
	if _, e = tablemeta.Get(f); e != nil {
		return fmt.Errorf("%w: %v", ErrNoAttributeSupport, e)
	}
	return nil
}

func (s *Store) Close() error {
	e := s.root.Close()
	_ = s.lock.Close()
	return e
}

// heldLock is one entry of a multi-table lock acquisition.
type heldLock struct {
	key  string
	lock *tableLock
}

// lockTables serializes mutations of the given tables. Keys are taken in sorted
// order, so a two-table operation such as rename cannot deadlock against
// another. The returned function releases them.
func (s *Store) lockTables(paths ...string) func() {
	keys := append([]string(nil), paths...)
	sort.Strings(keys)
	held := make([]heldLock, 0, len(keys))
	for _, key := range keys {
		if len(held) > 0 && held[len(held)-1].key == key {
			continue
		}
		s.mu.Lock()
		l := s.locks[key]
		if l == nil {
			l = &tableLock{}
			s.locks[key] = l
		}
		l.refs++
		s.mu.Unlock()
		l.mu.Lock()
		held = append(held, heldLock{key: key, lock: l})
	}
	return func() {
		for i := len(held) - 1; i >= 0; i-- {
			held[i].lock.mu.Unlock()
		}
		s.mu.Lock()
		for _, h := range held {
			h.lock.refs--
			if h.lock.refs == 0 {
				delete(s.locks, h.key)
			}
		}
		s.mu.Unlock()
	}
}

// epoch reports the rename generation of a table, initializing it so a later
// rename of a containing directory is recorded against it.
func (s *Store) epoch(p string) uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.epochs[p]
	if !ok {
		s.epochs[p] = 0
	}
	return v
}

func (s *Store) bumpEpoch(p string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.epochs[p]++
}

// bumpEpochsUnder invalidates open writers beneath a renamed directory.
func (s *Store) bumpEpochsUnder(prefixes ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for p := range s.epochs {
		for _, prefix := range prefixes {
			if strings.HasPrefix(p, prefix+"/") {
				s.epochs[p]++
			}
		}
	}
}

// poison records a failure after which no further mutation may be promised.
func (s *Store) poison(e error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fault == nil {
		s.fault = e
	}
}

func (s *Store) poisoned() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.fault
}
func split(name string) (string, reference.Ref, error) {
	var r reference.Ref
	if name == "" || strings.HasPrefix(name, "/") {
		return "", r, syscall.EINVAL
	}
	parts := strings.Split(name, "/")
	for _, p := range parts[:len(parts)-1] {
		if !reference.Directory(p) {
			return "", r, syscall.EINVAL
		}
	}
	r, e := reference.Parse(parts[len(parts)-1])
	return path.Join(path.Dir(name), r.Base+".jsonl"), r, e
}
func validDir(name string) bool {
	if name == "" || name == "." {
		return true
	}
	for _, p := range strings.Split(name, "/") {
		if !reference.Directory(p) {
			return false
		}
	}
	return true
}

// resolve permits internal absolute links, while root-relative I/O prevents escape races.
func (s *Store) resolve(name string, followFinal bool) (string, error) {
	pending := strings.Split(name, "/")
	done := []string{}
	links := 0
	for len(pending) > 0 {
		part := pending[0]
		pending = pending[1:]
		if part == "" || part == "." {
			continue
		}
		if part == ".." {
			if len(done) == 0 {
				return "", syscall.EACCES
			}
			done = done[:len(done)-1]
			continue
		}
		candidate := path.Join(append(done, part)...)
		info, e := s.root.Lstat(candidate)
		if e != nil && !errors.Is(e, os.ErrNotExist) {
			return "", e
		}
		if e == nil && info.Mode()&os.ModeSymlink != 0 && (followFinal || len(pending) > 0) {
			links++
			if links > 40 {
				return "", syscall.ELOOP
			}
			target, e := s.root.Readlink(candidate)
			if e != nil {
				return "", e
			}
			if filepath.IsAbs(target) {
				rel, e := filepath.Rel(s.rootPath, target)
				if e != nil || rel == ".." || strings.HasPrefix(rel, "../") {
					return "", syscall.EACCES
				}
				done = nil
				target = rel
			}
			pending = append(strings.Split(target, "/"), pending...)
			continue
		}
		if e == nil && len(pending) > 0 && !info.IsDir() {
			return "", syscall.ENOTDIR
		}
		done = append(done, part)
	}
	if len(done) == 0 {
		return ".", nil
	}
	return path.Join(done...), nil
}
func attr(info os.FileInfo) Attr {
	st := info.Sys().(*syscall.Stat_t)
	return Attr{Size: uint64(info.Size()), Mode: st.Mode, UID: st.Uid, GID: st.Gid, Nlink: uint32(st.Nlink), Atime: st.Atim.Sec, Mtime: st.Mtim.Sec, Ctime: st.Ctim.Sec}
}

// metadata is the system record appended to every read. The version it carries
// is the table's recorded one; the store never writes this record to a backing
// file, and never reads one from it.
func metadata(v string) []byte {
	return []byte("{\"_metadata\":{\"fileVersion\":\"" + v + "\"}}\n")
}

// metaFor derives the metadata that describes a table's canonical bytes.
func metaFor(data []byte) tablemeta.Meta {
	return tablemeta.Meta{Version: tablemeta.Version(data), Length: int64(len(data)), Count: tablemeta.Count(data)}
}

// tableState opens a table once and returns its descriptor's FileInfo with its
// recorded metadata, so a version check or a stat costs one open and one
// getxattr. The FileInfo is returned even when the metadata is unusable, so a
// caller can still describe an unconverted table.
func (s *Store) tableState(p string) (os.FileInfo, tablemeta.Meta, error) {
	f, e := s.root.OpenFile(p, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if e != nil {
		return nil, tablemeta.Meta{}, e
	}
	defer f.Close()
	info, e := f.Stat()
	if e != nil {
		return nil, tablemeta.Meta{}, e
	}
	if !info.Mode().IsRegular() {
		return info, tablemeta.Meta{}, syscall.EINVAL
	}
	if info.Size() > s.opts.MaxBytes {
		return info, tablemeta.Meta{}, syscall.EFBIG
	}
	meta, e := tablemeta.Get(f)
	if errors.Is(e, tablemeta.ErrAbsent) {
		return info, tablemeta.Meta{}, ErrUnmigrated
	}
	if e != nil {
		return info, tablemeta.Meta{}, e
	}
	if meta.Length != info.Size() {
		return info, tablemeta.Meta{}, fmt.Errorf("%w: recorded length %d does not match size %d", ErrUnmigrated, meta.Length, info.Size())
	}
	return info, meta, nil
}

// readTable returns a table's canonical data and its recorded metadata. The
// version is trusted as recorded; only the length is checked, so opening a table
// stays O(1) in the number of records.
func (s *Store) readTable(p string) ([]byte, tablemeta.Meta, error) {
	f, e := s.root.OpenFile(p, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if e != nil {
		return nil, tablemeta.Meta{}, e
	}
	defer f.Close()
	info, e := f.Stat()
	if e != nil {
		return nil, tablemeta.Meta{}, e
	}
	if !info.Mode().IsRegular() {
		return nil, tablemeta.Meta{}, syscall.EINVAL
	}
	if info.Size() > s.opts.MaxBytes {
		return nil, tablemeta.Meta{}, syscall.EFBIG
	}
	meta, e := tablemeta.Get(f)
	if errors.Is(e, tablemeta.ErrAbsent) {
		return nil, tablemeta.Meta{}, ErrUnmigrated
	}
	if e != nil {
		return nil, tablemeta.Meta{}, e
	}
	if meta.Length != info.Size() {
		return nil, tablemeta.Meta{}, fmt.Errorf("%w: recorded length %d does not match size %d", ErrUnmigrated, meta.Length, info.Size())
	}
	b, e := io.ReadAll(io.LimitReader(f, s.opts.MaxBytes+1))
	if e != nil {
		return nil, tablemeta.Meta{}, e
	}
	if int64(len(b)) > s.opts.MaxBytes {
		return nil, tablemeta.Meta{}, syscall.EFBIG
	}
	if int64(len(b)) != meta.Length {
		return nil, tablemeta.Meta{}, fmt.Errorf("%w: read %d bytes of %d", ErrUnmigrated, len(b), meta.Length)
	}
	return b, meta, nil
}

// check returns the current metadata, comparing a precondition when one is
// given. It never reads the table's content.
func (s *Store) check(p, expected string) (tablemeta.Meta, error) {
	_, meta, e := s.tableState(p)
	if errors.Is(e, os.ErrNotExist) && expected != "" {
		return tablemeta.Meta{}, syscall.ESTALE
	}
	if e != nil {
		return tablemeta.Meta{}, e
	}
	if expected != "" && expected != meta.Version {
		return tablemeta.Meta{}, syscall.ESTALE
	}
	return meta, nil
}

// Read returns the readable form of a reference. A read is one open of one
// inode, so it needs no lock: the bytes and the version it reports come from
// the same generation.
func (s *Store) Read(name string) ([]byte, error) {
	b, _, e := s.read(name)
	return b, e
}

// read returns the readable form of a reference and the table's metadata. Whole
// tables end with the system metadata record that carries the recorded version.
func (s *Store) read(name string) ([]byte, tablemeta.Meta, error) {
	p, r, e := split(name)
	if e != nil {
		return nil, tablemeta.Meta{}, e
	}
	p, e = s.resolve(p, true)
	if e != nil {
		return nil, tablemeta.Meta{}, e
	}
	if r.Append {
		// A write-only helper has no readable record; its version still checks.
		if _, e = s.check(p, r.Version); e != nil {
			return nil, tablemeta.Meta{}, e
		}
		return nil, tablemeta.Meta{}, syscall.ENOENT
	}
	if r.Count || r.Position {
		// Table-wide helpers are answered from the recorded metadata, so reading
		// the count never depends on the table's size.
		_, meta, e := s.tableState(p)
		if e != nil {
			if r.Version != "" && errors.Is(e, os.ErrNotExist) {
				return nil, tablemeta.Meta{}, syscall.ESTALE
			}
			return nil, tablemeta.Meta{}, e
		}
		if r.Version != "" && r.Version != meta.Version {
			return nil, tablemeta.Meta{}, syscall.ESTALE
		}
		if r.Count {
			return append([]byte(strconv.FormatInt(meta.Count, 10)+"\n"), metadata(meta.Version)...), meta, nil
		}
		// The dot helpers report a position, not a record.
		if meta.Count == 0 {
			return nil, tablemeta.Meta{}, syscall.ENOENT
		}
		i := int64(0)
		if r.Boundary == "_last" {
			i = meta.Count - 1
		}
		return append([]byte(strconv.FormatInt(i, 10)+"\n"), metadata(meta.Version)...), meta, nil
	}
	data, meta, e := s.readTable(p)
	if e != nil {
		if r.Version != "" && errors.Is(e, os.ErrNotExist) {
			// A version precondition on a missing table is a conflict, not absence.
			return nil, tablemeta.Meta{}, syscall.ESTALE
		}
		return nil, tablemeta.Meta{}, e
	}
	if r.Version != "" && r.Version != meta.Version {
		return nil, tablemeta.Meta{}, syscall.ESTALE
	}
	if !r.Selected() {
		return append(data, metadata(meta.Version)...), meta, nil
	}
	values, e := jsonvalue.Parse(data)
	if e != nil {
		return nil, tablemeta.Meta{}, syscall.EIO
	}
	steps, e := r.ResolveSteps(len(values))
	if e != nil {
		return nil, tablemeta.Meta{}, e
	}
	x, e := selectValue(values, steps)
	if e != nil {
		return nil, tablemeta.Meta{}, e
	}
	out := append(jsonvalue.Canonical(x), '\n')
	return append(out, metadata(meta.Version)...), meta, nil
}
func (s *Store) Stat(name string) (Attr, error) {
	if validDir(name) {
		p, e := s.resolve(name, true)
		if e != nil {
			return Attr{}, e
		}
		return s.directoryAttr(p)
	}
	p, r, e := split(name)
	if e != nil {
		return Attr{}, e
	}
	p, e = s.resolve(p, true)
	if e != nil {
		return Attr{}, e
	}
	if !r.Selected() {
		// A table reads as its data followed by the system metadata record, so
		// the size the mount presents includes that record. The backing file
		// holds the data only; the record is synthesized from the attribute.
		// One open yields both the attributes and the recorded version.
		info, meta, e := s.tableState(p)
		if e != nil {
			if errors.Is(e, ErrUnmigrated) && info != nil && r.Version == "" {
				// An unconverted table still lists; reading it reports why.
				a := attr(info)
				a.Mode = (a.Mode & 07777) | syscall.S_IFREG
				a.Nlink = 1
				return a, nil
			}
			if r.Version != "" && errors.Is(e, os.ErrNotExist) {
				return Attr{}, syscall.ESTALE
			}
			return Attr{}, e
		}
		if r.Version != "" && r.Version != meta.Version {
			return Attr{}, syscall.ESTALE
		}
		a := attr(info)
		a.Mode = (a.Mode & 07777) | syscall.S_IFREG
		a.Nlink = 1
		a.Size = uint64(meta.Length) + uint64(len(metadata(meta.Version)))
		return a, nil
	}
	info, e := s.root.Stat(p)
	if e != nil {
		if r.Version != "" && errors.Is(e, os.ErrNotExist) {
			return Attr{}, syscall.ESTALE
		}
		return Attr{}, e
	}
	a := attr(info)
	a.Mode = (a.Mode & 07777) | syscall.S_IFREG
	a.Nlink = 1
	b, _, e := s.read(name)
	if e != nil {
		if errors.Is(e, syscall.EIO) && r.Version == "" {
			return a, nil
		}
		return Attr{}, e
	}
	a.Size = uint64(len(b))
	return a, nil
}
func (s *Store) List(name string) ([]Entry, error) {
	if !validDir(name) {
		return nil, syscall.EINVAL
	}
	p, e := s.resolve(name, true)
	if e != nil {
		return nil, e
	}
	f, e := s.root.Open(p)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	entries, e := f.ReadDir(-1)
	if e != nil {
		return nil, e
	}
	out := []Entry{}
	for _, entry := range entries {
		n := entry.Name()
		if reference.Directory(n) {
			if entry.Type()&os.ModeSymlink != 0 {
				out = append(out, Entry{Name: n, Dir: true, Link: entry.Type()&os.ModeSymlink != 0})
				continue
			}
			target, e := s.resolve(path.Join(p, n), true)
			if e != nil {
				continue
			}
			info, e := s.root.Stat(target)
			if e == nil && info.IsDir() {
				out = append(out, Entry{Name: n, Dir: true, Link: entry.Type()&os.ModeSymlink != 0})
			}
		} else if strings.HasSuffix(n, ".jsonl") {
			base := strings.TrimSuffix(n, ".jsonl")
			r, e := reference.Parse(base)
			if e != nil || r.Selected() || r.Version != "" {
				continue
			}
			if entry.Type().IsRegular() || entry.Type()&os.ModeSymlink != 0 {
				out = append(out, Entry{Name: base, Link: entry.Type()&os.ModeSymlink != 0})
			}
		}
	}
	return out, nil
}

// syncFile fsyncs one open file unless the explicit no-fsync durability mode
// is enabled. Every store file fsync goes through this helper.
func (s *Store) syncFile(f *os.File) error {
	if s.opts.NoFSync {
		return nil
	}
	if e := f.Sync(); e != nil {
		return e
	}
	s.syncs.Add(1)
	return nil
}

// syncDir fsyncs one directory unless the explicit no-fsync durability mode is
// enabled. Every store directory fsync goes through this helper.
func (s *Store) syncDir(p string) error {
	if s.opts.NoFSync {
		return nil
	}
	f, e := s.root.Open(p)
	if e != nil {
		return e
	}
	defer f.Close()
	if e = f.Sync(); e != nil {
		return e
	}
	s.syncs.Add(1)
	return nil
}
func (s *Store) durable(p string) error {
	if e := s.syncDir(p); e != nil {
		s.poison(e)
		return e
	}
	return nil
}
func writable(info os.FileInfo) error {
	if !info.Mode().IsRegular() {
		return syscall.EINVAL
	}
	if info.Sys().(*syscall.Stat_t).Nlink > 1 {
		return syscall.EMLINK
	}
	return nil
}

// persist publishes a fully synced replacement. The metadata attribute is set on
// the temporary inode before the rename, so one rename publishes content and
// version together. A post-publication sync error poisons mutations.
func (s *Store) persist(p string, data []byte, meta tablemeta.Meta, mode, dirMode os.FileMode) error {
	if s.poisoned() != nil {
		return syscall.EIO
	}
	if int64(len(data)) > s.opts.MaxBytes {
		return syscall.EFBIG
	}
	if label, found := s.opts.Redactions.Find(data); found {
		return &DeclaredSecretError{Path: p, Label: label}
	}
	info, e := s.root.Stat(p)
	if e != nil && !errors.Is(e, os.ErrNotExist) {
		return e
	}
	if info != nil {
		if e = writable(info); e != nil {
			return e
		}
	}
	parent, e := s.root.OpenRoot(path.Dir(p))
	if e != nil {
		return e
	}
	defer parent.Close()
	temp := ""
	var f *os.File
	for i := 0; i < 100; i++ {
		temp = fmt.Sprintf(".sassaby-%d-%d", os.Getpid(), tempCounter())
		f, e = parent.OpenFile(temp, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
		if e == nil {
			break
		}
		if !errors.Is(e, os.ErrExist) {
			return e
		}
	}
	if e != nil {
		return e
	}
	defer func() { _ = f.Close(); _ = parent.Remove(temp) }()
	if _, e = f.Write(data); e != nil {
		return e
	}
	if info != nil {
		old, e := s.root.OpenFile(p, os.O_RDONLY|unix.O_NOFOLLOW, 0)
		if e != nil {
			return e
		}
		defer old.Close()
		if e = preserve(old, f, info); e != nil {
			return e
		}
	} else {
		if e = f.Chmod(mode); e != nil {
			return e
		}
	}
	if e = tablemeta.Set(f, meta); e != nil {
		return e
	}
	if e = s.syncFile(f); e != nil {
		return e
	}
	if e = parent.Rename(temp, path.Base(p)); e != nil {
		return e
	}
	return s.durable(path.Dir(p))
}
