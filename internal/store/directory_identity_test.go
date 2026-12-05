// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package store

import (
	"errors"
	"golang.org/x/sys/unix"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestDirectoryIdentityBirthAndDevice(t *testing.T) {
	st := unix.Statx_t{Mask: unix.STATX_INO | unix.STATX_BTIME, Ino: 42, Dev_major: 8, Dev_minor: 1, Btime: unix.StatxTimestamp{Sec: 123, Nsec: 456}}
	ino, gen, err := directoryIdentity(st)
	if err != nil || ino < 2 || ino >= 1<<63 || gen == 0 {
		t.Fatal(ino, gen, err)
	}
	for _, change := range []func(*unix.Statx_t){func(s *unix.Statx_t) { s.Btime.Nsec++ }, func(s *unix.Statx_t) { s.Ino++ }, func(s *unix.Statx_t) { s.Dev_minor++ }} {
		next := st
		change(&next)
		i, g, e := directoryIdentity(next)
		if e != nil || i == ino || g == gen {
			t.Fatal("replaced/recycled object reused identity", i, g, e)
		}
	}
	st.Mask &^= unix.STATX_BTIME
	if _, _, err = directoryIdentity(st); !errors.Is(err, syscall.EOPNOTSUPP) {
		t.Fatal("missing birth time accepted", err)
	}
}
func TestDirectoryIdentitySurvivesMutationsAndRename(t *testing.T) {
	root := t.TempDir()
	s, err := New(root, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err = s.Mkdir("alpha", 0700); err != nil {
		t.Fatal(err)
	}
	before, err := s.Stat("alpha")
	if err != nil {
		t.Fatal(err)
	}
	for _, action := range []func() error{func() error { return s.Write("alpha/@events", []byte("1"), false) }, func() error { return s.Mkdir("alpha/child", 0700) }, func() error { return os.Chmod(filepath.Join(root, "alpha"), 0755) }} {
		if err = action(); err != nil {
			t.Fatal(err)
		}
		after, e := s.Stat("alpha")
		if e != nil || after.DirectoryIno != before.DirectoryIno || after.DirectoryGen != before.DirectoryGen {
			t.Fatal("mutation changed identity", e)
		}
	}
	if err = s.Rename("alpha", "bravo", 0700); err != nil {
		t.Fatal(err)
	}
	after, err := s.Stat("bravo")
	if err != nil || after.DirectoryIno != before.DirectoryIno || after.DirectoryGen != before.DirectoryGen {
		t.Fatal("rename changed identity", err)
	}
	if err = os.Mkdir(filepath.Join(root, "alpha"), 0700); err != nil {
		t.Fatal(err)
	}
	replacement, err := s.Stat("alpha")
	if err != nil || replacement.DirectoryIno == before.DirectoryIno {
		t.Fatal("replacement retained identity", err)
	}
}
