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

func TestRejectedWriteNeverPublishesPrefix(t *testing.T) {
	s, root := fixture(t)
	write(t, s, "@pets", `{"name":"kelly"}`)
	version := token(t, s, "@pets")
	for _, name := range []string{"@pets", "new/deep/@pets"} {
		h, err := s.Open(name, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600, 0700)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = h.WriteAt([]byte("null\n"), 0); err != nil {
			t.Fatal(err)
		}
		_, err = h.WriteAt([]byte("julia\n"), 5)
		expect(t, err, syscall.EINVAL)
		expect(t, h.Commit(), syscall.EINVAL)
		h.Release()
	}
	if token(t, s, "@pets") != version {
		t.Fatal("rejected write changed version")
	}
	if _, err := os.Stat(root + "/new"); !os.IsNotExist(err) {
		t.Fatal("created parents", err)
	}
}
func TestChunkedWriteAndCorrection(t *testing.T) {
	s, _ := fixture(t)
	h, err := s.Open("@pets[3].name", os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600, 0700)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Release()
	_, err = h.WriteAt([]byte("julia"), 0)
	expect(t, err, syscall.EINVAL)
	if err = h.Truncate(0); err != nil {
		t.Fatal(err)
	}
	if _, err = h.WriteAt([]byte(`"ju`), 0); err != nil {
		t.Fatal(err)
	}
	expect(t, h.Commit(), syscall.EINVAL)
	if _, err = h.WriteAt([]byte(`lia"`), 3); err != nil {
		t.Fatal(err)
	}
	if err = h.Commit(); err != nil {
		t.Fatal(err)
	}
	if got := data(t, s, "@pets"); got != "null\nnull\nnull\n{\"name\":\"julia\"}\n" {
		t.Fatal(got)
	}
}

func TestOversizedWriteDoesNotCommitEarlierChunk(t *testing.T) {
	s, _ := fixture(t)
	h, err := s.Open("@pets", os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600, 0700)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Release()
	if _, err = h.WriteAt([]byte("null"), 0); err != nil {
		t.Fatal(err)
	}
	_, err = h.WriteAt([]byte("true"), s.opts.MaxBytes)
	expect(t, err, syscall.EFBIG)
	expect(t, h.Commit(), syscall.EFBIG)
	if _, err = s.Read("@pets"); !os.IsNotExist(err) {
		t.Fatal("published partial write", err)
	}
}
