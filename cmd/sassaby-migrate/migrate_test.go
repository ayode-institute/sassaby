// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package main

import (
	"bytes"
	"github.com/ayode-institute/sassaby/internal/tablemeta"
	"golang.org/x/sys/unix"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// legacy writes a table in the pre-attribute format and returns its version.
func legacy(t *testing.T, path, data string) string {
	t.Helper()
	token := tablemeta.Version([]byte(data))
	content := data + `{"_metadata":{"fileVersion":"` + token + `"}}` + "\n"
	if e := os.WriteFile(path, []byte(content), 0644); e != nil {
		t.Fatal(e)
	}
	return token
}

func meta(t *testing.T, path string) tablemeta.Meta {
	t.Helper()
	f, e := os.Open(path)
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	m, e := tablemeta.Get(f)
	if e != nil {
		t.Fatal(e)
	}
	return m
}

func runTree(t *testing.T, dir string, apply bool) (Summary, string) {
	t.Helper()
	var out bytes.Buffer
	sum, e := Run(Options{Dir: dir, Apply: apply, MaxBytes: 1 << 20, Out: &out})
	if e != nil {
		t.Fatal(e)
	}
	return sum, out.String()
}

func noTemporaries(t *testing.T, dir string) {
	t.Helper()
	entries, e := os.ReadDir(dir)
	if e != nil {
		t.Fatal(e)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), tempPrefix) {
			t.Fatalf("temporary file left behind: %s", entry.Name())
		}
	}
	if t.Failed() {
		t.FailNow()
	}
}

func TestMigrateLegacyTable(t *testing.T) {
	dir := t.TempDir()
	if e := os.MkdirAll(filepath.Join(dir, "alpha", "bravo"), 0755); e != nil {
		t.Fatal(e)
	}
	data := "{\"name\":\"Kelly\"}\n{\"name\":\"Juniper\"}\n"
	path := filepath.Join(dir, "alpha", "bravo", "@pets.jsonl")
	token := legacy(t, path, data)

	sum, _ := runTree(t, dir, true)
	if sum.Migrated != 1 || sum.Refused != 0 || sum.Already != 0 {
		t.Fatalf("summary %+v", sum)
	}
	got, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	if string(got) != data {
		t.Fatalf("content %q", got)
	}
	m := meta(t, path)
	if m.Version != token || m.Length != int64(len(data)) || m.Count != 2 {
		t.Fatalf("metadata %+v", m)
	}
	info, e := os.Stat(path)
	if e != nil {
		t.Fatal(e)
	}
	if info.Mode().Perm() != 0644 {
		t.Fatalf("mode %v", info.Mode().Perm())
	}
	noTemporaries(t, filepath.Dir(path))
}

func TestMigrateIsIdempotent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "@pets.jsonl")
	legacy(t, path, "true\n")
	if sum, _ := runTree(t, dir, true); sum.Migrated != 1 {
		t.Fatalf("first run %+v", sum)
	}
	sum, _ := runTree(t, dir, true)
	if sum.Migrated != 0 || sum.Already != 1 || sum.Refused != 0 {
		t.Fatalf("second run %+v", sum)
	}
}

func TestDryRunWritesNothing(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "@pets.jsonl")
	legacy(t, path, "null\n")
	before, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	sum, out := runTree(t, dir, false)
	if sum.Migrated != 1 {
		t.Fatalf("summary %+v", sum)
	}
	after, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("dry run changed the file")
	}
	if !strings.Contains(out, "would") {
		t.Fatalf("output %q", out)
	}
	if _, e := os.Open(path); e == nil {
		f, _ := os.Open(path)
		if _, e := tablemeta.Get(f); e == nil {
			t.Fatal("dry run set the attribute")
		}
		f.Close()
	}
}

func TestRefuseTamperedVersion(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "@pets.jsonl")
	content := "true\n" + `{"_metadata":{"fileVersion":"` + strings.Repeat("a", 64) + `"}}` + "\n"
	if e := os.WriteFile(path, []byte(content), 0644); e != nil {
		t.Fatal(e)
	}
	sum, out := runTree(t, dir, true)
	if sum.Refused != 1 || sum.Migrated != 0 {
		t.Fatalf("summary %+v", sum)
	}
	if !strings.Contains(out, "does not match content") {
		t.Fatalf("output %q", out)
	}
	got, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	if string(got) != content {
		t.Fatal("refused file was changed")
	}
}

func TestMigrateCanonicalWithoutTrailer(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "@pets.jsonl")
	data := "{\"a\":2,\"b\":1}\n"
	if e := os.WriteFile(path, []byte(data), 0644); e != nil {
		t.Fatal(e)
	}
	sum, _ := runTree(t, dir, true)
	if sum.Migrated != 1 || sum.Refused != 0 {
		t.Fatalf("summary %+v", sum)
	}
	m := meta(t, path)
	if m.Version != tablemeta.Version([]byte(data)) || m.Length != int64(len(data)) || m.Count != 1 {
		t.Fatalf("metadata %+v", m)
	}
}

func TestRefuseNonCanonicalWithoutTrailer(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "@pets.jsonl")
	data := "{\"b\":1,\"a\":2}\n"
	if e := os.WriteFile(path, []byte(data), 0644); e != nil {
		t.Fatal(e)
	}
	sum, out := runTree(t, dir, true)
	if sum.Refused != 1 {
		t.Fatalf("summary %+v", sum)
	}
	if !strings.Contains(out, "not canonical") {
		t.Fatalf("output %q", out)
	}
	got, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	if string(got) != data {
		t.Fatal("refused file was changed")
	}
}

func TestMigrateEmptyTable(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "@pets.jsonl")
	if e := os.WriteFile(path, nil, 0644); e != nil {
		t.Fatal(e)
	}
	sum, _ := runTree(t, dir, true)
	if sum.Migrated != 1 || sum.Refused != 0 {
		t.Fatalf("summary %+v", sum)
	}
	m := meta(t, path)
	const empty = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	if m.Version != empty || m.Length != 0 || m.Count != 0 {
		t.Fatalf("metadata %+v", m)
	}
}

func TestRefuseHardLinkedTable(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "@pets.jsonl")
	legacy(t, path, "true\n")
	if e := os.Link(path, filepath.Join(dir, "@dogs.jsonl")); e != nil {
		t.Fatal(e)
	}
	sum, _ := runTree(t, dir, true)
	if sum.Refused != 2 || sum.Migrated != 0 {
		t.Fatalf("summary %+v", sum)
	}
}

func TestIgnoreSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "@pets.jsonl")
	legacy(t, target, "true\n")
	if e := os.Symlink(target, filepath.Join(dir, "@alias.jsonl")); e != nil {
		t.Fatal(e)
	}
	sum, out := runTree(t, dir, true)
	if sum.Migrated != 1 || sum.Ignored != 1 {
		t.Fatalf("summary %+v", sum)
	}
	if !strings.Contains(out, "symbolic link") {
		t.Fatalf("output %q", out)
	}
}

func TestIgnoreNonTableJSONL(t *testing.T) {
	dir := t.TempDir()
	if e := os.WriteFile(filepath.Join(dir, "@pets._count.jsonl"), []byte("{}\n"), 0644); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte("{}\n"), 0644); e != nil {
		t.Fatal(e)
	}
	sum, _ := runTree(t, dir, true)
	if sum.Ignored != 1 || sum.Refused != 0 || sum.Migrated != 0 {
		t.Fatalf("summary %+v", sum)
	}
}

func TestRemoveStaleTemporary(t *testing.T) {
	dir := t.TempDir()
	stale := filepath.Join(dir, tempPrefix+"999-1")
	if e := os.WriteFile(stale, []byte("partial"), 0600); e != nil {
		t.Fatal(e)
	}
	legacy(t, filepath.Join(dir, "@pets.jsonl"), "true\n")
	sum, _ := runTree(t, dir, true)
	if sum.Removed != 1 || sum.Migrated != 1 {
		t.Fatalf("summary %+v", sum)
	}
	if _, e := os.Stat(stale); !os.IsNotExist(e) {
		t.Fatalf("temporary file survived: %v", e)
	}
}

func TestRefuseAttributeMismatch(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "@pets.jsonl")
	if e := os.WriteFile(path, []byte("true\n"), 0644); e != nil {
		t.Fatal(e)
	}
	f, e := os.OpenFile(path, os.O_RDWR, 0)
	if e != nil {
		t.Fatal(e)
	}
	if e = tablemeta.Set(f, tablemeta.Meta{Version: tablemeta.Version([]byte("true\n")), Length: 99, Count: 1}); e != nil {
		t.Fatal(e)
	}
	f.Close()
	sum, out := runTree(t, dir, true)
	if sum.Refused != 1 {
		t.Fatalf("summary %+v", sum)
	}
	if !strings.Contains(out, "does not match file size") {
		t.Fatalf("output %q", out)
	}
}

func TestLockContention(t *testing.T) {
	dir := t.TempDir()
	legacy(t, filepath.Join(dir, "@pets.jsonl"), "true\n")
	lock, e := os.Open(dir)
	if e != nil {
		t.Fatal(e)
	}
	defer lock.Close()
	if e = unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); e != nil {
		t.Fatal(e)
	}
	defer unix.Flock(int(lock.Fd()), unix.LOCK_UN)
	if _, e = Run(Options{Dir: dir, Apply: true, MaxBytes: 1 << 20}); e == nil {
		t.Fatal("expected the run to refuse a locked tree")
	} else if !strings.Contains(e.Error(), "lock") {
		t.Fatalf("error %v", e)
	}
}

func TestUsageRequiresDirectory(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code, e := run([]string{"--apply"}, &stdout, &stderr)
	if e == nil || code != 2 {
		t.Fatalf("code %d error %v", code, e)
	}
	if !strings.Contains(stderr.String(), "Usage:") {
		t.Fatalf("stderr %q", stderr.String())
	}
}
