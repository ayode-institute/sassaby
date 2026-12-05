// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package store

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/ayode-institute/sassaby/redact"
)

// The store is the fleet's single enforcement point: a write carrying a declared
// secret is refused, and nothing is persisted.
func TestWritesCarryingADeclaredSecretAreRefused(t *testing.T) {
	root := t.TempDir()
	s, e := New(root, Options{Padding: DefaultPadding,
		Redactions: redact.New(map[string]string{"github-token": "tok_123456789abc"})})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	if e := s.Mkdir("alpha", 0o700); e != nil {
		t.Fatal(e)
	}

	if e = s.Write("alpha/bravo/@pets[0].name", []byte(`"tok_123456789abc"`), false); e == nil {
		t.Fatal("a write carrying a declared secret must be refused")
	} else if !errors.Is(e, ErrDeclaredSecret) && !errors.Is(e, syscall.EACCES) {
		t.Fatalf("refusal = %v; want a declared-secret refusal or EACCES at the FUSE boundary", e)
	}
	if _, statErr := os.Stat(filepath.Join(root, "alpha", "bravo")); statErr == nil {
		t.Fatal("a refused write left a file behind")
	}

}
