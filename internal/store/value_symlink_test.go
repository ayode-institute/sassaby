// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package store

import (
	"os"
	"syscall"
	"testing"
)

func TestValueSymlinkTargets(t *testing.T) {
	s, root := fixture(t)
	if err := s.Mkdir("nested", 0700); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{
		"@table[_last].dataValue", "@table[_first]", "@table._last", "@table._first", "@table._count",
		"@table[0].dataValue", "@table[_last].dataValue=abc", "@table[_last].jsonl",
	} {
		if err := s.Symlink("nested/value", "../"+target); err != nil {
			t.Fatal(target, err)
		}
		a, got, err := s.LinkInfo("nested/value")
		if err != nil || got != "../"+target || a.Mode&syscall.S_IFMT != syscall.S_IFLNK || a.Size != uint64(len(got)) {
			t.Fatal(target, got, a, err)
		}
		if stored, err := os.Readlink(root + "/nested/value"); err != nil || stored != "../"+target {
			t.Fatal("selector was not retained", stored, err)
		}
		if err := s.Delete("nested/value"); err != nil {
			t.Fatal(err)
		}
	}
	for _, test := range []struct {
		name, target string
		err          syscall.Errno
	}{
		{"@alias", "@table[_last]", syscall.EINVAL},
		{"value", "@table", syscall.EINVAL},
		{"value", "@table[_count]", syscall.EINVAL},
		{"value", "../escape", syscall.EACCES},
		{"value", "@table[_last]._private", syscall.EINVAL},
	} {
		expect(t, s.Symlink(test.name, test.target), test.err)
	}
	if err := s.Symlink("value", "@table[_last].dataValue"); err != nil {
		t.Fatal(err)
	}
	expect(t, s.Symlink("value", "@table[_first]"), syscall.EEXIST)
	if err := s.Rename("value", "renamed", 0700); err != nil {
		t.Fatal(err)
	}
	if _, got, err := s.LinkInfo("renamed"); err != nil || got != "@table[_last].dataValue" {
		t.Fatal(got, err)
	}
}
