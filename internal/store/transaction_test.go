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
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/ayode-institute/sassaby/internal/tablemeta"
	"github.com/ayode-institute/sassaby/redact"
)

func transactionOp(op, name string, values ...string) TransactionOp {
	tx := TransactionOp{Op: op, Path: name}
	if op == "get" || op == "delete" {
		return tx
	}
	records := make([]json.RawMessage, len(values))
	for i, value := range values {
		records[i] = json.RawMessage(value)
	}
	tx.Records = &records
	return tx
}

func transactionRecords(result TransactionResult) []string {
	out := make([]string, len(result.Records))
	for i, record := range result.Records {
		out[i] = string(record)
	}
	return out
}

func TestTransactionBatchSnapshotAndReadYourWrites(t *testing.T) {
	s, root := fixture(t)
	write(t, s, "@a", "{\"n\":1}\n{\"n\":2}")
	write(t, s, "@b", `{"b":true}`)
	oldA := token(t, s, "@a")
	oldB := token(t, s, "@b")

	prepared, err := s.PrepareTransaction([]TransactionOp{
		transactionOp("get", "@a"),
		transactionOp("put", "@a", `{"n":3}`),
		transactionOp("get", "@a"),
		transactionOp("append", "@a", `{"n":4}`),
		transactionOp("delete", "@b"),
		transactionOp("create", "@c", `{"x":1}`),
		transactionOp("get", "@c"),
	})
	if err != nil {
		t.Fatal(err)
	}
	results := prepared.Results()
	if len(results) != 7 {
		t.Fatalf("results = %d", len(results))
	}
	if results[0].Op != "get" || results[0].Path != "@a" || results[0].Version != oldA || results[0].Count != 2 {
		t.Fatalf("initial get = %+v", results[0])
	}
	if got := transactionRecords(results[0]); len(got) != 2 || got[0] != `{"n":1}` || got[1] != `{"n":2}` {
		t.Fatalf("initial get records = %q", got)
	}
	if results[1].Version == oldA || results[1].Count != 1 {
		t.Fatalf("put = %+v", results[1])
	}
	if results[2].Version != results[1].Version || results[2].Count != 1 {
		t.Fatalf("read-your-writes get = %+v, put = %+v", results[2], results[1])
	}
	if got := transactionRecords(results[2]); len(got) != 1 || got[0] != `{"n":3}` {
		t.Fatalf("read-your-writes records = %q", got)
	}
	if results[3].Count != 2 || results[3].Version == results[1].Version {
		t.Fatalf("append = %+v", results[3])
	}
	if results[4].Version != oldB || results[4].Count != 1 || len(results[4].Records) != 0 {
		t.Fatalf("delete = %+v", results[4])
	}
	if results[5].Version == "" || results[5].Count != 1 {
		t.Fatalf("create = %+v", results[5])
	}
	if results[6].Version != results[5].Version || results[6].Count != 1 {
		t.Fatalf("get created = %+v", results[6])
	}
	if got := transactionRecords(results[6]); len(got) != 1 || got[0] != `{"x":1}` {
		t.Fatalf("created records = %q", got)
	}
	if err := prepared.Commit(); err != nil {
		t.Fatal(err)
	}
	if got := data(t, s, "@a"); got != "{\"n\":3}\n{\"n\":4}\n" {
		t.Fatalf("@a = %q", got)
	}
	if _, err := s.Read("@b"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("@b remained: %v", err)
	}
	if got := data(t, s, "@c"); got != "{\"x\":1}\n" {
		t.Fatalf("@c = %q", got)
	}
	if m := attribute(t, root, "@a.jsonl"); m.Version != results[3].Version || m.Count != 2 {
		t.Fatalf("@a attribute = %+v", m)
	}
	if m := attribute(t, root, "@c.jsonl"); m.Version != results[5].Version || m.Count != 1 {
		t.Fatalf("@c attribute = %+v", m)
	}
	entries, err := os.ReadDir(filepath.Join(root, transactionRoot))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("transaction directory not empty: %v", entries)
	}
}

func TestTransactionValidationRollbackAndVersionChecks(t *testing.T) {
	s, root := fixture(t)
	write(t, s, "@a", `{"n":1}`)
	oldA := token(t, s, "@a")

	cases := []struct {
		name string
		ops  []TransactionOp
		want syscall.Errno
	}{
		{"empty", nil, syscall.EINVAL},
		{"unknown op", []TransactionOp{{Op: "replace", Path: "@a"}}, syscall.EINVAL},
		{"missing path", []TransactionOp{{Op: "get"}}, syscall.EINVAL},
		{"selector", []TransactionOp{transactionOp("get", "@a[0]")}, syscall.EINVAL},
		{"helper", []TransactionOp{transactionOp("get", "@a._count")}, syscall.EINVAL},
		{"version token in path", []TransactionOp{transactionOp("get", "@a="+oldA)}, syscall.EINVAL},
		{"records on get", []TransactionOp{{Op: "get", Path: "@a", Records: &[]json.RawMessage{json.RawMessage(`1`)}}}, syscall.EINVAL},
		{"missing records on put", []TransactionOp{{Op: "put", Path: "@a"}}, syscall.EINVAL},
		{"ifVersion on create", []TransactionOp{{Op: "create", Path: "@new", Records: &[]json.RawMessage{}, IfVersion: oldA}}, syscall.EINVAL},
		{"missing get", []TransactionOp{transactionOp("get", "@missing")}, syscall.ENOENT},
		{"missing delete", []TransactionOp{transactionOp("delete", "@missing")}, syscall.ENOENT},
		{"missing versioned get", []TransactionOp{{Op: "get", Path: "@missing", IfVersion: oldA}}, syscall.ESTALE},
		{"stale put", []TransactionOp{{Op: "put", Path: "@a", Records: &[]json.RawMessage{json.RawMessage(`2`)}, IfVersion: "stale"}}, syscall.ESTALE},
		{"stale append", []TransactionOp{{Op: "append", Path: "@a", Records: &[]json.RawMessage{json.RawMessage(`2`)}, IfVersion: "stale"}}, syscall.ESTALE},
		{"stale delete", []TransactionOp{{Op: "delete", Path: "@a", IfVersion: "stale"}}, syscall.ESTALE},
		{"duplicate create", []TransactionOp{{Op: "create", Path: "@a", Records: &[]json.RawMessage{}}}, syscall.EEXIST},
		{"invalid JSON", []TransactionOp{transactionOp("put", "@a", `{"dup":1,"dup":2}`)}, syscall.EINVAL},
		{"reserved key", []TransactionOp{transactionOp("put", "@a", `{"_bad":1}`)}, syscall.EINVAL},
		{"metadata record", []TransactionOp{transactionOp("put", "@a", string(metadata(oldA)))}, syscall.EINVAL},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			prepared, err := s.PrepareTransaction(tc.ops)
			if err == nil {
				prepared.Abort()
				t.Fatal("expected a refusal")
			}
			expect(t, err, tc.want)
			if token(t, s, "@a") != oldA {
				t.Fatal("refusal changed @a")
			}
		})
	}

	// An error after an earlier operation in the same batch must leave the
	// earlier in-memory mutation unpublished.
	_, err := s.PrepareTransaction([]TransactionOp{
		transactionOp("put", "@a", `{"n":2}`),
		transactionOp("create", "@after", `1`),
		transactionOp("get", "@missing"),
	})
	expect(t, err, syscall.ENOENT)
	if got := data(t, s, "@a"); got != "{\"n\":1}\n" {
		t.Fatalf("@a changed: %q", got)
	}
	if _, err := os.Stat(filepath.Join(root, "@after.jsonl")); !os.IsNotExist(err) {
		t.Fatal("@after was created")
	}
}

func TestTransactionNoOpAndCreateDeleteInOneBatch(t *testing.T) {
	s, root := fixture(t)
	write(t, s, "@a", `{"n":1}`)
	version := token(t, s, "@a")

	prepared, err := s.PrepareTransaction([]TransactionOp{
		transactionOp("put", "@a", " { \"n\": 1.0 } "),
		transactionOp("append", "@a"),
		transactionOp("get", "@a"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := prepared.Commit(); err != nil {
		t.Fatal(err)
	}
	if token(t, s, "@a") != version {
		t.Fatal("no-op transaction changed the version")
	}
	if _, err := os.Stat(filepath.Join(root, transactionRoot)); !os.IsNotExist(err) {
		t.Fatalf("no-op transaction created its directory: %v", err)
	}

	prepared, err = s.PrepareTransaction([]TransactionOp{
		transactionOp("delete", "@a"),
		transactionOp("create", "@a", `{"fresh":true}`),
		transactionOp("append", "@a", `{"more":2}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := prepared.Commit(); err != nil {
		t.Fatal(err)
	}
	if got := data(t, s, "@a"); got != "{\"fresh\":true}\n{\"more\":2}\n" {
		t.Fatalf("delete+create = %q", got)
	}
}

func TestTransactionSuccessfulVersionPrecondition(t *testing.T) {
	s, _ := fixture(t)
	write(t, s, "@a", `{"n":1}`)
	version := token(t, s, "@a")
	prepared, err := s.PrepareTransaction([]TransactionOp{
		{Op: "append", Path: "@a", Records: &[]json.RawMessage{json.RawMessage(`{"n":2}`)}, IfVersion: version},
		{Op: "get", Path: "@a"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := prepared.Commit(); err != nil {
		t.Fatal(err)
	}
	if got := data(t, s, "@a"); got != "{\"n\":1}\n{\"n\":2}\n" {
		t.Fatalf("@a = %q", got)
	}
	if token(t, s, "@a") == version {
		t.Fatal("version did not advance")
	}
}

func TestTransactionEmptyCreateAndAppend(t *testing.T) {
	s, root := fixture(t)
	prepared, err := s.PrepareTransaction([]TransactionOp{
		transactionOp("create", "@empty"),
		transactionOp("append", "@appended"),
		transactionOp("put", "@put", `[]`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := prepared.Commit(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"@empty", "@appended"} {
		if got := data(t, s, name); got != "" {
			t.Fatalf("%s = %q", name, got)
		}
		if m := attribute(t, root, name+".jsonl"); m.Count != 0 || m.Length != 0 || m.Version != tablemeta.Version(nil) {
			t.Fatalf("%s metadata = %+v", name, m)
		}
	}
	if got := data(t, s, "@put"); got != "[]\n" {
		t.Fatalf("array record = %q", got)
	}
}

func TestTransactionRedactionAndByteLimits(t *testing.T) {
	root := t.TempDir()
	s, err := New(root, Options{Padding: DefaultPadding, MaxBytes: 1024, Redactions: redact.New(map[string]string{"secret": "super-secret-value"})})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	write(t, s, "@a", `{"ok":true}`)
	version := token(t, s, "@a")
	_, err = s.PrepareTransaction([]TransactionOp{
		transactionOp("put", "@a", `{"leak":"super-secret-value"}`),
	})
	expect(t, err, syscall.EACCES)
	if token(t, s, "@a") != version {
		t.Fatal("redaction refusal changed @a")
	}
	large := `{"x":"` + string(bytes.Repeat([]byte("a"), 2000)) + `"}`
	_, err = s.PrepareTransaction([]TransactionOp{transactionOp("put", "@a", large)})
	expect(t, err, syscall.EFBIG)
	if token(t, s, "@a") != version {
		t.Fatal("byte-limit refusal changed @a")
	}
	if _, err := os.Stat(filepath.Join(root, transactionRoot)); !os.IsNotExist(err) {
		t.Fatalf("refused transaction created its directory: %v", err)
	}
}

func TestTransactionPreservesPermissionsAndAttributes(t *testing.T) {
	s, root := fixture(t)
	write(t, s, "@a", `{"n":1}`)
	backing := filepath.Join(root, "@a.jsonl")
	if err := os.Chmod(backing, 0o640); err != nil {
		t.Fatal(err)
	}
	if err := unix.Setxattr(backing, "user.sassaby.test", []byte("keep"), 0); err != nil {
		t.Fatal(err)
	}
	prepared, err := s.PrepareTransaction([]TransactionOp{transactionOp("put", "@a", `{"n":2}`)})
	if err != nil {
		t.Fatal(err)
	}
	if err := prepared.Commit(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(backing)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o640 {
		t.Fatalf("mode = %04o", info.Mode().Perm())
	}
	buf := make([]byte, 16)
	n, err := unix.Getxattr(backing, "user.sassaby.test", buf)
	if err != nil || string(buf[:n]) != "keep" {
		t.Fatalf("xattr = %q, %v", buf[:n], err)
	}
	if got := data(t, s, "@a"); got != "{\"n\":2}\n" {
		t.Fatalf("@a = %q", got)
	}
}

func TestTransactionJournalRecovery(t *testing.T) {
	for _, tc := range []struct {
		name  string
		stage string
		index int
	}{
		{"after-journal-before-publish", "journal", 0},
		{"after-first-publish", "publish", 0},
		{"after-partial-publish", "publish", 1},
		{"after-all-publish-before-cleanup", "cleanup", 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			s, err := New(root, Options{Padding: DefaultPadding})
			if err != nil {
				t.Fatal(err)
			}
			write(t, s, "@a", `{"old":"a"}`)
			write(t, s, "@b", `{"old":"b"}`)
			write(t, s, "@c", `{"old":"c"}`)
			crash := errors.New("simulated process crash")
			s.testTransactionHook = func(stage string, index int) error {
				if stage == tc.stage && index == tc.index {
					return crash
				}
				return nil
			}
			prepared, err := s.PrepareTransaction([]TransactionOp{
				transactionOp("put", "@a", `{"new":"a"}`),
				transactionOp("append", "@b", `{"new":"b"}`),
				transactionOp("delete", "@c"),
				transactionOp("create", "@d", `{"new":"d"}`),
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := prepared.Commit(); !errors.Is(err, crash) {
				t.Fatalf("commit = %v, want simulated crash", err)
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			recovered, err := New(root, Options{Padding: DefaultPadding})
			if err != nil {
				t.Fatal(err)
			}
			defer recovered.Close()
			if got := data(t, recovered, "@a"); got != "{\"new\":\"a\"}\n" {
				t.Fatalf("@a = %q", got)
			}
			if got := data(t, recovered, "@b"); got != "{\"old\":\"b\"}\n{\"new\":\"b\"}\n" {
				t.Fatalf("@b = %q", got)
			}
			if _, err := recovered.Read("@c"); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("@c remained: %v", err)
			}
			if got := data(t, recovered, "@d"); got != "{\"new\":\"d\"}\n" {
				t.Fatalf("@d = %q", got)
			}
			entries, err := os.ReadDir(filepath.Join(root, transactionRoot))
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 0 {
				t.Fatalf("transaction directory not empty after recovery: %v", entries)
			}
		})
	}
}

func TestTransactionRecoveryCleansIncompleteStagingAndRejectsCorruptJournal(t *testing.T) {
	root := t.TempDir()
	s, err := New(root, Options{Padding: DefaultPadding})
	if err != nil {
		t.Fatal(err)
	}
	write(t, s, "@a", `{"n":1}`)
	if err := s.root.Mkdir(transactionRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	incomplete := filepath.Join(transactionRoot, "tx-incomplete")
	if err := s.root.Mkdir(incomplete, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := s.root.WriteFile(filepath.Join(incomplete, "0000.data"), []byte("staged"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	recovered, err := New(root, Options{Padding: DefaultPadding})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, transactionRoot, "tx-incomplete")); !os.IsNotExist(err) {
		t.Fatalf("incomplete staging remained: %v", err)
	}
	if got := data(t, recovered, "@a"); got != "{\"n\":1}\n" {
		t.Fatalf("@a = %q", got)
	}
	if err := recovered.Close(); err != nil {
		t.Fatal(err)
	}

	corrupt := filepath.Join(root, transactionRoot, "tx-corrupt")
	if err := os.MkdirAll(corrupt, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(corrupt, journalName), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if s2, err := New(root, Options{Padding: DefaultPadding}); err == nil {
		_ = s2.Close()
		t.Fatal("corrupt committed journal was accepted")
	}
	if err := os.RemoveAll(corrupt); err != nil {
		t.Fatal(err)
	}
}

func TestTransactionConcurrentOppositeOrder(t *testing.T) {
	s, _ := fixture(t)
	write(t, s, "@a", `0`)
	write(t, s, "@b", `0`)
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	start := make(chan struct{})
	run := func(first, second, value string) {
		defer wg.Done()
		<-start
		for i := 0; i < 20; i++ {
			prepared, err := s.PrepareTransaction([]TransactionOp{
				transactionOp("put", first, value),
				transactionOp("put", second, value),
			})
			if err == nil {
				err = prepared.Commit()
			}
			if err != nil {
				errs <- err
				return
			}
		}
		errs <- nil
	}
	wg.Add(2)
	go run("@a", "@b", `"left"`)
	go run("@b", "@a", `"right"`)
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if gotA, gotB := data(t, s, "@a"), data(t, s, "@b"); gotA != gotB {
		t.Fatalf("batch torn: @a=%q @b=%q", gotA, gotB)
	}
}
