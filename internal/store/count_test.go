// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package store

import (
	"bytes"
	"fmt"
	"os"
	"sync"
	"syscall"
	"testing"
)

func TestCountHelpers(t *testing.T) {
	s, root := fixture(t)
	_, err := s.Read("@pets._count")
	expect(t, err, syscall.ENOENT)
	write(t, s, "@pets", "")
	if got := data(t, s, "@pets._count"); got != "0\n" {
		t.Fatal(got)
	}
	write(t, s, "@pets[_count]", "null")
	write(t, s, "@pets[_count]", `{"name":"julia"}`)
	if got := data(t, s, "@pets._count"); got != "2\n" {
		t.Fatal(got)
	}
	if token(t, s, "@pets._count") != token(t, s, "@pets") {
		t.Fatal("count version mismatch")
	}
	_, err = s.Read("@pets[_count]")
	expect(t, err, syscall.ENOENT)
	_, err = s.Stat("@pets[_count]")
	expect(t, err, syscall.ENOENT)
	expect(t, s.Write("@pets._count", []byte("0"), false), syscall.EROFS)
	expect(t, s.Delete("@pets._count"), syscall.EROFS)
	expect(t, s.Delete("@pets[_count]"), syscall.ENOENT)
	expect(t, s.Rename("@pets._count", "@other", 0700), syscall.EOPNOTSUPP)
	before := token(t, s, "@pets")
	for _, input := range []string{"", "null\ntrue", "invalid"} {
		expect(t, s.Write("@pets[_count]", []byte(input), false), syscall.EINVAL)
	}
	if token(t, s, "@pets") != before {
		t.Fatal("rejected write changed file")
	}
	expect(t, s.Write("missing/deep/@pets[_count]", []byte(""), false), syscall.EINVAL)
	if _, err = os.Stat(root + "/missing"); !os.IsNotExist(err) {
		t.Fatal("created parents", err)
	}
	for _, dir := range []string{"new", "new/deep"} {
		if err := s.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	write(t, s, "new/deep/@pets[_count]", "true")
	if got := data(t, s, "new/deep/@pets"); got != "true\n" {
		t.Fatal(got)
	}
	h, err := s.Open("@pets._count", os.O_RDONLY, 0600, 0700)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Release()
	write(t, s, "@pets[_count]", "false")
	b := make([]byte, 512)
	n, err := h.ReadAt(b, 0)
	if err != nil || !bytes.HasPrefix(b[:n], []byte("2\n")) {
		t.Fatal("snapshot", string(b[:n]), err)
	}
}

func TestConcurrentCountAppends(t *testing.T) {
	s, _ := fixture(t)
	// All handles open before any commit, including when the file is missing.
	const count = 20
	handles := make([]*Handle, count)
	for i := range handles {
		h, err := s.Open("@pets[_count]", os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600, 0700)
		if err != nil {
			t.Fatal(err)
		}
		handles[i] = h
		if _, err = h.WriteAt([]byte(fmt.Sprint(i)), 0); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	for _, h := range handles {
		wg.Add(1)
		go func(h *Handle) {
			defer wg.Done()
			defer h.Release()
			if err := h.Commit(); err != nil {
				t.Error(err)
			}
			if err := h.Commit(); err != nil {
				t.Error(err)
			}
		}(h)
	}
	wg.Wait()
	if got := data(t, s, "@pets._count"); got != "20\n" {
		t.Fatal(got)
	}
	seen := map[string]bool{}
	for _, line := range bytes.Split(bytes.TrimSpace([]byte(data(t, s, "@pets"))), []byte{'\n'}) {
		seen[string(line)] = true
	}
	for i := 0; i < count; i++ {
		if !seen[fmt.Sprint(i)] {
			t.Fatal("missing record", i)
		}
	}
}

func TestCountVersionAtCommit(t *testing.T) {
	s, _ := fixture(t)
	write(t, s, "@pets", "null")
	version := token(t, s, "@pets")
	h, err := s.Open("@pets[_count]="+version, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600, 0700)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Release()
	if _, err = h.WriteAt([]byte("true"), 0); err != nil {
		t.Fatal(err)
	}
	write(t, s, "@pets[_count]", "false")
	expect(t, h.Commit(), syscall.ESTALE)
	_, err = s.Read("@pets._count=" + version)
	expect(t, err, syscall.ESTALE)
	if got := data(t, s, "@pets"); got != "null\nfalse\n" {
		t.Fatal(got)
	}
}
