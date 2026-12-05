// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package store

import (
	"bytes"
	"os"
	"syscall"
	"testing"
)

func TestBoundaryPositionsAndRecords(t *testing.T) {
	s, _ := fixture(t)
	for _, content := range []string{"", "null", "null\n" + `{"dataValue":42,"DataValue":43,"items":[5,6]}`} {
		write(t, s, "@table", content)
		for _, suffix := range []string{"._first", "._last", "[_first]", "[_last]"} {
			name := "@table" + suffix
			got, err := s.Read(name)
			if content == "" {
				expect(t, err, syscall.ENOENT)
				_, err = s.Stat(name)
				expect(t, err, syscall.ENOENT)
				continue
			}
			if err != nil {
				t.Fatal(name, err)
			}
			a, err := s.Stat(name)
			if err != nil || a.Size != uint64(len(got)) {
				t.Fatal(name, a, err)
			}
			if token(t, s, name) != token(t, s, "@table") {
				t.Fatal("metadata mismatch", name)
			}
		}
		if content == "" {
			continue
		}
		wantLast := "0\n"
		if content != "null" {
			wantLast = "1\n"
		}
		if got := data(t, s, "@table._first"); got != "0\n" {
			t.Fatal(got)
		}
		if got := data(t, s, "@table._last"); got != wantLast {
			t.Fatal(got)
		}
		if got := data(t, s, "@table[_first]"); got != "null\n" {
			t.Fatal(got)
		}
		if content == "null" && data(t, s, "@table[_last]") != "null\n" {
			t.Fatal("null is a record")
		}
	}
	for name, want := range map[string]string{
		"@table[_last].dataValue": "42\n", "@table[_last].DataValue": "43\n", "@table[_last].items[1]": "6\n",
	} {
		if got := data(t, s, name); got != want {
			t.Fatal(name, got)
		}
	}
	for _, suffix := range []string{"._first", "._last"} {
		expect(t, s.Write("@table"+suffix, []byte("0"), false), syscall.EROFS)
		expect(t, s.Delete("@table"+suffix), syscall.EROFS)
	}
	for _, suffix := range []string{"._first", "._last", "[_first]", "[_last]"} {
		expect(t, s.Rename("@table"+suffix, "@other", 0700), syscall.EOPNOTSUPP)
		expect(t, s.Chmod("@table"+suffix, 0600), syscall.EOPNOTSUPP)
		expect(t, s.Times("@table"+suffix, nil, nil), syscall.EOPNOTSUPP)
		_, err := s.Read("@absent" + suffix)
		expect(t, err, syscall.ENOENT)
		_, err = s.Read("@absent" + suffix + "=abc")
		expect(t, err, syscall.ESTALE)
	}
}

func TestBoundaryMutationsAndEmptyTables(t *testing.T) {
	s, root := fixture(t)
	for _, boundary := range []string{"[_first]", "[_last]"} {
		name := "@table" + boundary
		expect(t, s.Write(name, []byte("null"), false), syscall.ENOENT)
		if _, err := os.Stat(root + "/@table.jsonl"); !os.IsNotExist(err) {
			t.Fatal("created absent table", err)
		}
		write(t, s, "@table", "")
		expect(t, s.Write(name, []byte("null"), false), syscall.ENOENT)
		expect(t, s.Delete(name), syscall.ENOENT)
		if data(t, s, "@table") != "" {
			t.Fatal("created record in empty table")
		}
		if err := s.Delete("@table"); err != nil {
			t.Fatal(err)
		}
	}
	write(t, s, "@table", `{"dataValue":1}
{"dataValue":2}
{"dataValue":3}`)
	write(t, s, "@table[_first].dataValue", "10")
	write(t, s, "@table[_last].dataValue", "30")
	if data(t, s, "@table[0].dataValue") != "10\n" || data(t, s, "@table[2].dataValue") != "30\n" {
		t.Fatal("wrong write target")
	}
	expect(t, s.Write("@table[_last]", []byte("0"), true), syscall.EINVAL)
	expect(t, s.Write("@table[_last]", []byte("0\n1"), false), syscall.EINVAL)
	if err := s.Delete("@table[_last].dataValue"); err != nil {
		t.Fatal(err)
	}
	if data(t, s, "@table[_last]") != "{}\n" {
		t.Fatal("field deletion")
	}
	if err := s.Delete("@table[_last]"); err != nil {
		t.Fatal(err)
	}
	if data(t, s, "@table._last") != "1\n" {
		t.Fatal("last position after deletion")
	}
	if err := s.Delete("@table[_first]"); err != nil {
		t.Fatal(err)
	}
	if data(t, s, "@table[_first].dataValue") != "2\n" {
		t.Fatal("first shifted")
	}
	if err := s.Delete("@table[_last]"); err != nil {
		t.Fatal(err)
	}
	_, err := s.Read("@table._first")
	expect(t, err, syscall.ENOENT)
}

func TestBoundarySnapshotsAndDynamicCommit(t *testing.T) {
	s, _ := fixture(t)
	write(t, s, "@table", `{"dataValue":1}`)
	version := token(t, s, "@table")
	snapshots := map[string]*Handle{}
	for _, name := range []string{"@table._last", "@table[_last].dataValue"} {
		h, err := s.Open(name, os.O_RDONLY, 0600, 0700)
		if err != nil {
			t.Fatal(err)
		}
		defer h.Release()
		snapshots[name] = h
	}
	writer, err := s.Open("@table[_last].dataValue", os.O_WRONLY|os.O_TRUNC, 0600, 0700)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Release()
	checked, err := s.Open("@table[_last].dataValue="+version, os.O_WRONLY|os.O_TRUNC, 0600, 0700)
	if err != nil {
		t.Fatal(err)
	}
	defer checked.Release()
	for _, h := range []*Handle{writer, checked} {
		if _, err := h.WriteAt([]byte("99"), 0); err != nil {
			t.Fatal(err)
		}
	}
	write(t, s, "@table[_count]", `{"dataValue":2}`)
	if err := writer.Commit(); err != nil {
		t.Fatal(err)
	}
	expect(t, checked.Commit(), syscall.ESTALE)
	if data(t, s, "@table[0].dataValue") != "1\n" || data(t, s, "@table[_last].dataValue") != "99\n" {
		t.Fatal("commit used stale position")
	}
	for name, h := range snapshots {
		b := make([]byte, 512)
		n, err := h.ReadAt(b, 0)
		want := "1\n"
		if name == "@table._last" {
			want = "0\n"
		}
		if err != nil || !bytes.HasPrefix(b[:n], []byte(want)) || !bytes.Contains(b[:n], []byte(version)) {
			t.Fatal("snapshot", string(b[:n]), err)
		}
		_, err = s.Read(name + "=" + version)
		expect(t, err, syscall.ESTALE)
	}
	// Resolve again on every commit of an open writer.
	write(t, s, "@table[_count]", `{"dataValue":3}`)
	if _, err := writer.WriteAt([]byte("88"), 0); err != nil {
		t.Fatal(err)
	}
	if err := writer.Commit(); err != nil {
		t.Fatal(err)
	}
	if data(t, s, "@table[_last].dataValue") != "88\n" || data(t, s, "@table[1].dataValue") != "99\n" {
		t.Fatal("second commit pinned index")
	}
	write(t, s, "@table", "")
	if _, err := writer.WriteAt([]byte("77"), 0); err != nil {
		t.Fatal(err)
	}
	expect(t, writer.Commit(), syscall.ENOENT)
	if data(t, s, "@table") != "" {
		t.Fatal("empty commit created record")
	}
}
