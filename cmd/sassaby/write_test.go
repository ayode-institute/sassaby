// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/ayode-institute/sassaby/internal/mount"
	"github.com/ayode-institute/sassaby/internal/store"
)

func TestWritePrevalidation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "@pets")
	if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, input := range []string{"julia", "{", `{"_private":1}`} {
		if err := writeCommand([]string{path}, strings.NewReader(input)); !errors.Is(err, syscall.EINVAL) {
			t.Fatal(err)
		}
		b, _ := os.ReadFile(path)
		if string(b) != "original" {
			t.Fatal("validation truncated target")
		}
	}
	for _, helper := range []string{"._count", "._first", "._last"} {
		if err := writeCommand([]string{path + helper}, strings.NewReader("0")); !errors.Is(err, syscall.EROFS) {
			t.Fatal(helper, err)
		}
		if _, err := os.Stat(path + helper); !os.IsNotExist(err) {
			t.Fatal("created a file for a read-only helper", err)
		}
	}
}
func TestCheckedMountedWrite(t *testing.T) {
	if os.Getenv("SASSABY_FUSE_TEST") != "1" {
		t.Skip("requires FUSE opt-in")
	}
	s, err := store.New(t.TempDir(), store.Options{Padding: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	point := t.TempDir()
	server, err := mount.Start(point, s, 0022, false)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := server.Unmount(); err != nil {
			t.Error(err)
		}
		server.Wait()
	}()
	path := filepath.Join(point, "@pets")
	if err := writeCommand([]string{path}, strings.NewReader("null")); err != nil {
		t.Fatal(err)
	}
	if err := writeCommand([]string{"--append", path}, strings.NewReader("true")); err != nil {
		t.Fatal(err)
	}
	if err := writeCommand([]string{path + "[_count]"}, strings.NewReader("false")); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil || !strings.HasPrefix(string(b), "null\ntrue\nfalse\n") {
		t.Fatal(string(b), err)
	}
	if err := writeCommand([]string{path + "[9]"}, strings.NewReader("false")); !errors.Is(err, syscall.EFBIG) {
		t.Fatal("commit error", err)
	}
	after, _ := os.ReadFile(path)
	if string(after) != string(b) {
		t.Fatal("failed commit changed target")
	}
	if err := writeCommand([]string{path + "=obsolete"}, strings.NewReader("false")); !errors.Is(err, syscall.ESTALE) {
		t.Fatal("version error", err)
	}
}
