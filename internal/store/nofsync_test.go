// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package store

import (
	"errors"
	"os"
	"testing"
	"time"
)

func exerciseSyncPaths(t *testing.T, s *Store) {
	t.Helper()
	write(t, s, "@pets", `1`)
	write(t, s, "@pets[0]", `2`)
	if err := s.Mkdir("dir", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := s.Mkdir("empty", 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, s, "dir/@a", `1`)
	if err := s.Symlink("link", "dir"); err != nil {
		t.Fatal(err)
	}
	if err := s.Rename("dir/@a", "dir/@b", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := s.Chmod("dir/@b", 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := s.Times("dir/@b", &now, &now); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete("dir/@b[0]"); err != nil {
		t.Fatal(err)
	}
	write(t, s, "dir/@c", `3`)
	if err := s.Delete("dir/@c"); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete("link"); err != nil {
		t.Fatal(err)
	}
	if err := s.Rmdir("empty"); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete("@pets"); err != nil {
		t.Fatal(err)
	}
	write(t, s, "@t1", `1`)
	write(t, s, "@t2", `2`)
	prepared, err := s.PrepareTransaction([]TransactionOp{
		transactionOp("put", "@t1", `10`),
		transactionOp("create", "@t3", `3`),
		transactionOp("delete", "@t2"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := prepared.Commit(); err != nil {
		t.Fatal(err)
	}
	if got := data(t, s, "@t1"); got != "10\n" {
		t.Fatalf("@t1 = %q", got)
	}
	if got := data(t, s, "@t3"); got != "3\n" {
		t.Fatalf("@t3 = %q", got)
	}
	if _, err := s.Read("@t2"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("@t2 still exists: %v", err)
	}
}

func TestNoFSyncSkipsEveryStoreSync(t *testing.T) {
	fullRoot := t.TempDir()
	full, err := New(fullRoot, Options{Padding: DefaultPadding})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = full.Close() })
	exerciseSyncPaths(t, full)
	if full.syncs.Load() == 0 {
		t.Fatal("default store performed no fsync calls")
	}

	noSyncRoot := t.TempDir()
	noSync, err := New(noSyncRoot, Options{Padding: DefaultPadding, NoFSync: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = noSync.Close() })
	exerciseSyncPaths(t, noSync)
	if got := noSync.syncs.Load(); got != 0 {
		t.Fatalf("NoFSync store performed %d fsync call(s)", got)
	}
}

func TestNoFSyncTransactionRecoveryAfterProcessRestart(t *testing.T) {
	root := t.TempDir()
	s, err := New(root, Options{Padding: DefaultPadding, NoFSync: true})
	if err != nil {
		t.Fatal(err)
	}
	write(t, s, "@a", `{"old":"a"}`)
	write(t, s, "@b", `{"old":"b"}`)
	write(t, s, "@c", `{"old":"c"}`)
	crash := errors.New("simulated process crash")
	s.testTransactionHook = func(stage string, index int) error {
		if stage == "publish" && index == 1 {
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
	recovered, err := New(root, Options{Padding: DefaultPadding, NoFSync: true})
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
	if got := recovered.syncs.Load(); got != 0 {
		t.Fatalf("recovery performed %d fsync call(s)", got)
	}
}
