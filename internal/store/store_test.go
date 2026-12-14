// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package store

import (
	"bytes"
	"errors"
	"fmt"
	"github.com/ayode-institute/sassaby/internal/jsonvalue"
	"github.com/ayode-institute/sassaby/internal/tablemeta"
	"golang.org/x/sys/unix"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// trailer splits the system metadata record that every read appends. The store
// never writes such a record; it is synthesized from the table's attribute.
func trailer(b []byte) ([]byte, string) {
	trim := bytes.TrimSuffix(b, []byte{'\n'})
	i := bytes.LastIndexByte(trim, '\n')
	line := trim[i+1:]
	v := jsonvalue.Version(line)
	if v == "" {
		return nil, ""
	}
	return trim[:i+1], v
}

// attribute reads a backing table's recorded metadata.
func attribute(t *testing.T, root, name string) tablemeta.Meta {
	t.Helper()
	f, e := os.Open(filepath.Join(root, name))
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

func fixture(t *testing.T) (*Store, string) {
	t.Helper()
	root := t.TempDir()
	s, e := New(root, Options{Padding: DefaultPadding})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	return s, root
}
func write(t *testing.T, s *Store, name, input string) {
	t.Helper()
	if e := s.Write(name, []byte(input), false); e != nil {
		t.Fatal(name, e)
	}
}
func data(t *testing.T, s *Store, name string) string {
	t.Helper()
	b, e := s.Read(name)
	if e != nil {
		t.Fatal(e)
	}
	d, v := trailer(b)
	if v == "" {
		t.Fatal("no version")
	}
	return string(d)
}
func token(t *testing.T, s *Store, name string) string {
	t.Helper()
	b, e := s.Read(name)
	if e != nil {
		t.Fatal(e)
	}
	_, v := trailer(b)
	return v
}
func expect(t *testing.T, e error, want syscall.Errno) {
	t.Helper()
	if !errors.Is(e, want) {
		t.Fatalf("got %v want %v", e, want)
	}
}
func TestWritesAndSelectors(t *testing.T) {
	s, _ := fixture(t)
	if err := s.Mkdir("alpha", 0700); err != nil {
		t.Fatal(err)
	}
	if err := s.Mkdir("alpha/bravo", 0700); err != nil {
		t.Fatal(err)
	}
	write(t, s, "alpha/bravo/@pets[2].pets[2].name", `"Kelly"`)
	if got := data(t, s, "alpha/bravo/@pets"); got != "null\nnull\n{\"pets\":[null,null,{\"name\":\"Kelly\"}]}\n" {
		t.Fatal(got)
	}
	if got := data(t, s, "alpha/bravo/@pets[2].pets[2].name"); got != "\"Kelly\"\n" {
		t.Fatal(got)
	}
	write(t, s, "alpha/bravo/@pets[2].pets", `42`)
	write(t, s, "alpha/bravo/@pets[2].pets.name", `true`)
	if got := data(t, s, "alpha/bravo/@pets[2]"); got != "{\"pets\":{\"name\":true}}\n" {
		t.Fatal(got)
	}
	_, e := s.Read("alpha/bravo/@pets[2].pets.name.x")
	expect(t, e, syscall.ENOENT)
	_, e = s.Read("alpha/bravo/@pets[8]")
	expect(t, e, syscall.ENOENT)
}
func TestFailuresDoNotCreate(t *testing.T) {
	s, root := fixture(t)
	for _, input := range []string{`{"name":`, `{"a":1,"a":2}`, `{"_bad":1}`} {
		expect(t, s.Write("alpha/bravo/@pets[2]", []byte(input), false), syscall.EINVAL)
		entries, _ := os.ReadDir(root)
		if len(entries) != 0 {
			t.Fatal(entries)
		}
	}
	expect(t, s.Write("alpha/@pets[0]", []byte("1\n2"), false), syscall.EINVAL)
	if _, e := os.Stat(filepath.Join(root, "alpha")); !os.IsNotExist(e) {
		t.Fatal(e)
	}
}
func TestPaddingAggregate(t *testing.T) {
	s, root := fixture(t)
	s.opts.Padding = 3
	expect(t, s.Write("alpha/@pets[2].pets[2]", []byte(`1`), false), syscall.EFBIG)
	entries, _ := os.ReadDir(root)
	if len(entries) != 0 {
		t.Fatal(entries)
	}
	write(t, s, "@pets[2].pets[1]", `1`)
}
func TestVersions(t *testing.T) {
	s, _ := fixture(t)
	write(t, s, "@pets", `{"z":1.00,"a":"\u0061"}`)
	v := token(t, s, "@pets")
	write(t, s, "@pets", ` { "a":"a", "z":1e0 } `)
	if token(t, s, "@pets") != v {
		t.Fatal("not canonical")
	}
	write(t, s, "@pets[0].a="+v, `"b"`)
	_, e := s.Read("@pets[99]=" + v)
	expect(t, e, syscall.ESTALE)
	expect(t, s.Delete("@pets[0]="+v), syscall.ESTALE)
	expect(t, s.Write("alpha/@missing="+v, []byte(`1`), false), syscall.ESTALE)
}
func TestMetadataRoundTrip(t *testing.T) {
	s, _ := fixture(t)
	write(t, s, "@pets", `1`)
	b, _ := s.Read("@pets")
	write(t, s, "@pets", `2`)
	if e := s.Write("@pets", b, false); e != nil {
		t.Fatal(e)
	}
	if got := data(t, s, "@pets"); got != "1\n" {
		t.Fatal(got)
	}
	write(t, s, "@empty", `{"_metadata":{"fileVersion":"ignored"}}`)
	if got := data(t, s, "@empty"); got != "" {
		t.Fatal(got)
	}
	expect(t, s.Write("@empty[0]", metadata("ignored"), false), syscall.EINVAL)
	if err := s.Mkdir("deep", 0700); err != nil {
		t.Fatal(err)
	}
	if e := s.Write("deep/@empty", nil, true); e != nil {
		t.Fatal(e)
	}
}

// A table carries its version in an extended attribute. The store has no
// fallback format: a tree that sassaby-migrate has not converted is refused
// rather than adopted or repaired.
func TestUnconvertedTableIsRefused(t *testing.T) {
	s, root := fixture(t)
	p := filepath.Join(root, "@pets.jsonl")
	legacy := []byte("true\n{\"_metadata\":{\"fileVersion\":\"" + strings.Repeat("a", 64) + "\"}}\n")
	if e := os.WriteFile(p, legacy, 0600); e != nil {
		t.Fatal(e)
	}
	if _, e := s.Read("@pets"); !errors.Is(e, ErrUnmigrated) {
		t.Fatalf("read: %v", e)
	}
	// A listing still works, so the tree can be inspected before conversion.
	if _, e := s.Stat("@pets"); e != nil {
		t.Fatalf("stat: %v", e)
	}
	if _, e := s.Read("@pets[0]"); !errors.Is(e, ErrUnmigrated) {
		t.Fatalf("selected read: %v", e)
	}
	if _, e := s.Open("@pets[_count]", os.O_WRONLY|os.O_CREATE, 0600, 0700); !errors.Is(e, ErrUnmigrated) {
		t.Fatalf("append: %v", e)
	}
	if e := s.Write("@pets", []byte("null"), false); !errors.Is(e, ErrUnmigrated) {
		t.Fatalf("replacement: %v", e)
	}
	got, e := os.ReadFile(p)
	if e != nil || !bytes.Equal(got, legacy) {
		t.Fatal("refused table was changed", e)
	}
}

// The recorded metadata describes the file's bytes and is never written into
// them.
func TestRecordedMetadata(t *testing.T) {
	s, root := fixture(t)
	write(t, s, "@pets", "null\n{\"a\":1}")
	backing, e := os.ReadFile(filepath.Join(root, "@pets.jsonl"))
	if e != nil {
		t.Fatal(e)
	}
	if bytes.Contains(backing, []byte("_metadata")) {
		t.Fatalf("metadata record persisted: %q", backing)
	}
	m := attribute(t, root, "@pets.jsonl")
	if m.Length != int64(len(backing)) || m.Count != 2 {
		t.Fatalf("metadata %+v", m)
	}
	if m.Version != tablemeta.Version(backing) {
		t.Fatal("recorded version does not describe the file")
	}
	if token(t, s, "@pets") != m.Version {
		t.Fatal("read version differs from recorded version")
	}
}

// _count and record appends are answered and maintained from the attribute.
func TestAppendMaintainsRecordedCount(t *testing.T) {
	s, root := fixture(t)
	write(t, s, "@pets", "true")
	for i := 0; i < 3; i++ {
		write(t, s, "@pets[_count]", `{"n":`+fmt.Sprint(i)+`}`)
	}
	if got := data(t, s, "@pets._count"); got != "4\n" {
		t.Fatalf("count %q", got)
	}
	if m := attribute(t, root, "@pets.jsonl"); m.Count != 4 {
		t.Fatalf("recorded count %d", m.Count)
	}
	if e := s.Write("@pets", []byte("1\n2"), true); e != nil {
		t.Fatal(e)
	}
	if m := attribute(t, root, "@pets.jsonl"); m.Count != 6 {
		t.Fatalf("recorded count after append %d", m.Count)
	}
	write(t, s, "@pets[0].x", "1")
	if m := attribute(t, root, "@pets.jsonl"); m.Count != 6 {
		t.Fatalf("record write changed the count: %d", m.Count)
	}
	if e := s.Delete("@pets[1]"); e != nil {
		t.Fatal(e)
	}
	if m := attribute(t, root, "@pets.jsonl"); m.Count != 5 {
		t.Fatalf("recorded count after delete %d", m.Count)
	}
	if got := data(t, s, "@pets._count"); got != "5\n" {
		t.Fatalf("count after delete %q", got)
	}
}

// A whole-file replacement does not read the table it replaces, so it must still
// publish when the replacement has no records: the empty result must not be
// mistaken for "nothing changed".
func TestEmptyReplacementTruncates(t *testing.T) {
	s, _ := fixture(t)
	write(t, s, "@pets", "true\nfalse")
	if e := s.Write("@pets", nil, false); e != nil {
		t.Fatal(e)
	}
	if got := data(t, s, "@pets"); got != "" {
		t.Fatalf("content %q", got)
	}
	if got := data(t, s, "@pets._count"); got != "0\n" {
		t.Fatalf("count %q", got)
	}
}

// A table reads as its data followed by the system metadata record, and the
// size the mount presents includes that record: readers that trust st_size —
// cat, cp, tail — must receive the version, which is how a precondition is
// obtained. The backing file itself holds the data only.
func TestSizeIncludesSynthesizedRecord(t *testing.T) {
	s, root := fixture(t)
	write(t, s, "@pets", "true")
	backing, e := os.Stat(filepath.Join(root, "@pets.jsonl"))
	if e != nil {
		t.Fatal(e)
	}
	a, e := s.Stat("@pets")
	if e != nil {
		t.Fatal(e)
	}
	trailer := len(metadata(tablemeta.Version([]byte("true\n"))))
	if a.Size != uint64(backing.Size())+uint64(trailer) {
		t.Fatalf("stat size %d, backing %d, trailer %d", a.Size, backing.Size(), trailer)
	}
	b, e := s.Read("@pets")
	if e != nil {
		t.Fatal(e)
	}
	if uint64(len(b)) != a.Size {
		t.Fatalf("read %d bytes but stat reports %d", len(b), a.Size)
	}
	if _, e = s.Stat("@pets=" + strings.Repeat("a", 64)); !errors.Is(e, syscall.ESTALE) {
		t.Fatalf("stale stat: %v", e)
	}
	if a, e = s.Stat("@pets=" + token(t, s, "@pets")); e != nil || a.Size != uint64(len(b)) {
		t.Fatalf("conditional stat %d %v", a.Size, e)
	}
}
func TestDelete(t *testing.T) {
	s, _ := fixture(t)
	write(t, s, "@pets", "\"Alice\"\n\"Bob\"\n\"Carol\"")
	if e := s.Delete("@pets[1]"); e != nil {
		t.Fatal(e)
	}
	if got := data(t, s, "@pets"); got != "\"Alice\"\n\"Carol\"\n" {
		t.Fatal(got)
	}
	write(t, s, "@pets", `{"a":[1,2,3],"b":true}`)
	s.Delete("@pets[0].a[1]")
	s.Delete("@pets[0].b")
	if got := data(t, s, "@pets"); got != "{\"a\":[1,3]}\n" {
		t.Fatal(got)
	}
	expect(t, s.Delete("@pets[0].b"), syscall.ENOENT)
}
func TestSnapshotAndHandleCommits(t *testing.T) {
	s, _ := fixture(t)
	write(t, s, "@pets", `"old"`)
	reader, e := s.Open("@pets", os.O_RDONLY, 0, 0)
	if e != nil {
		t.Fatal(e)
	}
	defer reader.Release()
	v := token(t, s, "@pets")
	writer, e := s.Open("@pets[0]="+v, os.O_WRONLY|os.O_TRUNC, 0600, 0700)
	if e != nil {
		t.Fatal(e)
	}
	defer writer.Release()
	writer.WriteAt([]byte(`"new"`), 0)
	if e = writer.Commit(); e != nil {
		t.Fatal(e)
	}
	writer.Truncate(0)
	writer.WriteAt([]byte(`"newer"`), 0)
	if e = writer.Commit(); e != nil {
		t.Fatal(e)
	}
	s.Delete("@pets")
	b := make([]byte, 1024)
	n, e := reader.ReadAt(b, 0)
	if e != nil || !bytes.HasPrefix(b[:n], []byte("\"old\"\n")) {
		t.Fatal(e, string(b[:n]))
	}
	writer.Truncate(0)
	writer.WriteAt([]byte(`1`), 0)
	expect(t, writer.Commit(), syscall.ESTALE)
}
func TestAppendRetry(t *testing.T) {
	s, _ := fixture(t)
	h, e := s.Open("@pets", os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600, 0700)
	if e != nil {
		t.Fatal(e)
	}
	defer h.Release()
	h.WriteAt([]byte("1\n{\"x\":"), 0)
	expect(t, h.Commit(), syscall.EINVAL)
	if _, e = s.Read("@pets"); !errors.Is(e, syscall.ENOENT) {
		t.Fatal(e)
	}
	h.WriteAt([]byte("2}"), 0)
	if e = h.Commit(); e != nil {
		t.Fatal(e)
	}
	if e = h.Commit(); e != nil {
		t.Fatal(e)
	}
	h.WriteAt([]byte("3"), 0)
	if e = h.Commit(); e != nil {
		t.Fatal(e)
	}
	if got := data(t, s, "@pets"); got != "1\n{\"x\":2}\n3\n" {
		t.Fatal(got)
	}
}
func TestConcurrentUpdates(t *testing.T) {
	s, _ := fixture(t)
	write(t, s, "@pets", `{}`)
	var wg sync.WaitGroup
	errs := make(chan error, 20)
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			h, e := s.Open(fmt.Sprintf("@pets[0].key%d", i), os.O_WRONLY|os.O_TRUNC|os.O_CREATE, 0600, 0700)
			if e != nil {
				errs <- e
				return
			}
			defer h.Release()
			h.WriteAt([]byte(fmt.Sprint(i)), 0)
			errs <- h.Commit()
		}(i)
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		if e != nil {
			t.Fatal(e)
		}
	}
	for i := 0; i < 20; i++ {
		if got := data(t, s, fmt.Sprintf("@pets[0].key%d", i)); got != fmt.Sprintln(i) {
			t.Fatal(got)
		}
	}
}
func TestLinks(t *testing.T) {
	s, root := fixture(t)
	write(t, s, "@pets", `1`)
	if e := os.Symlink("@pets.jsonl", filepath.Join(root, "@alias.jsonl")); e != nil {
		t.Fatal(e)
	}
	write(t, s, "@alias", `2`)
	if got := data(t, s, "@pets"); got != "2\n" {
		t.Fatal(got)
	}
	if e := s.Delete("@alias"); e != nil {
		t.Fatal(e)
	}
	data(t, s, "@pets")
	os.Symlink("deep/@new.jsonl", filepath.Join(root, "@dangling.jsonl"))
	if err := s.Mkdir("deep", 0700); err != nil {
		t.Fatal(err)
	}
	write(t, s, "@dangling", `3`)
	if got := data(t, s, "deep/@new"); got != "3\n" {
		t.Fatal(got)
	}
	os.Symlink("/etc/passwd", filepath.Join(root, "@escape.jsonl"))
	_, e := s.Read("@escape")
	expect(t, e, syscall.EACCES)
	os.Symlink("@loop.jsonl", filepath.Join(root, "@loop.jsonl"))
	_, e = s.Read("@loop")
	expect(t, e, syscall.ELOOP)
	os.Link(filepath.Join(root, "@pets.jsonl"), filepath.Join(root, "@hard.jsonl"))
	data(t, s, "@hard")
	expect(t, s.Write("@hard", []byte(`4`), false), syscall.EMLINK)
}
func TestRenameAndHidden(t *testing.T) {
	s, root := fixture(t)
	write(t, s, "@pets", `1`)
	write(t, s, "@other", `2`)
	a := token(t, s, "@pets")
	b := token(t, s, "@other")
	expect(t, s.Rename("@pets=wrong", "@other="+b, 0700), syscall.ESTALE)
	if e := s.Rename("@pets="+a, "@other="+b, 0700); e != nil {
		t.Fatal(e)
	}
	if got := data(t, s, "@other"); got != "1\n" {
		t.Fatal(got)
	}
	if err := s.Mkdir("alpha", 0700); err != nil {
		t.Fatal(err)
	}
	if err := s.Mkdir("alpha/bravo", 0700); err != nil {
		t.Fatal(err)
	}
	if e := s.Rename("@other", "alpha/bravo/@pets", 0700); e != nil {
		t.Fatal(e)
	}
	os.WriteFile(filepath.Join(root, "alpha", "notes.txt"), []byte("hidden"), 0600)
	entries, e := s.List("alpha")
	if e != nil || len(entries) != 1 || entries[0].Name != "bravo" {
		t.Fatal(entries, e)
	}
	expect(t, s.Rmdir("alpha"), syscall.ENOTEMPTY)
	os.WriteFile(filepath.Join(root, "block"), nil, 0600)
	expect(t, s.Write("block/@pets", []byte(`1`), false), syscall.ENOTDIR)
}
func TestPreserveAttributes(t *testing.T) {
	s, root := fixture(t)
	write(t, s, "@pets", `1`)
	p := filepath.Join(root, "@pets.jsonl")
	os.Chmod(p, 0640)
	if e := unix.Setxattr(p, "user.test", []byte("hello"), 0); e != nil {
		t.Skipf("xattr unsupported: %v", e)
	}
	write(t, s, "@pets", `2`)
	info, _ := os.Stat(p)
	if info.Mode().Perm() != 0640 {
		t.Fatal(info.Mode())
	}
	b := make([]byte, 10)
	n, e := unix.Getxattr(p, "user.test", b)
	if e != nil || string(b[:n]) != "hello" {
		t.Fatal(e, string(b[:n]))
	}
}
func TestSingleStoreLock(t *testing.T) {
	_, root := fixture(t)
	other, e := New(root, Options{})
	if e == nil {
		other.Close()
		t.Fatal("second writer allowed")
	}
}

func TestDirectoryAndTimestampOperations(t *testing.T) {
	s, root := fixture(t)
	if err := s.Mkdir("alpha", 0700); err != nil {
		t.Fatal(err)
	}
	if e := s.Mkdir("alpha/bravo", 0750); e != nil {
		t.Fatal(e)
	}
	if e := s.Rename("alpha", "delta", 0750); e != nil {
		t.Fatal(e)
	}
	if e := s.Rmdir("delta/bravo"); e != nil {
		t.Fatal(e)
	}
	if e := s.Rmdir("delta"); e != nil {
		t.Fatal(e)
	}
	write(t, s, "@pets", `1`)
	v := token(t, s, "@pets")
	stamp := time.Unix(1234567890, 123000000)
	if e := s.Times("@pets", &stamp, &stamp); e != nil {
		t.Fatal(e)
	}
	info, e := os.Stat(filepath.Join(root, "@pets.jsonl"))
	if e != nil || !info.ModTime().Equal(stamp) {
		t.Fatal(info, e)
	}
	if token(t, s, "@pets") != v {
		t.Fatal("timestamp changed content version")
	}
	if e := s.Chmod("@pets", 0640); e != nil {
		t.Fatal(e)
	}
	info, _ = os.Stat(filepath.Join(root, "@pets.jsonl"))
	if info.Mode().Perm() != 0640 {
		t.Fatal(info.Mode())
	}
}
func TestOpenWriterRenameAndConflict(t *testing.T) {
	s, _ := fixture(t)
	if err := s.Mkdir("alpha", 0700); err != nil {
		t.Fatal(err)
	}
	write(t, s, "alpha/@pets", `1`)
	h, e := s.Open("alpha/@pets", os.O_WRONLY|os.O_TRUNC, 0600, 0700)
	if e != nil {
		t.Fatal(e)
	}
	defer h.Release()
	h.WriteAt([]byte(`2`), 0)
	if e = s.Rename("alpha", "beta", 0700); e != nil {
		t.Fatal(e)
	}
	expect(t, h.Commit(), syscall.ESTALE)
	v := token(t, s, "beta/@pets")
	h2, e := s.Open("beta/@pets="+v, os.O_WRONLY|os.O_TRUNC, 0600, 0700)
	if e != nil {
		t.Fatal(e)
	}
	defer h2.Release()
	h2.WriteAt([]byte(`3`), 0)
	write(t, s, "beta/@pets", `4`)
	expect(t, h2.Commit(), syscall.ESTALE)
	expect(t, h2.Commit(), syscall.ESTALE)
	if got := data(t, s, "beta/@pets"); got != "4\n" {
		t.Fatal(got)
	}
}
func TestSyncFailureBlocksFurtherMutations(t *testing.T) {
	s, _ := fixture(t)
	write(t, s, "@pets", `1`)
	before, _ := s.Read("@pets")
	s.fault = syscall.EIO
	expect(t, s.Write("@pets", []byte(`2`), false), syscall.EIO)
	expect(t, s.Delete("@pets"), syscall.EIO)
	after, _ := s.Read("@pets")
	if !bytes.Equal(before, after) {
		t.Fatal("mutation after uncertain durability")
	}
}

func TestNoImplicitDirectories(t *testing.T) {
	s, root := fixture(t)
	expect(t, s.Write("missing/deep/@pets", []byte("null"), false), syscall.ENOENT)
	expect(t, s.Mkdir("missing/deep", 0700), syscall.ENOENT)
	expect(t, s.Symlink("missing/link", "../target"), syscall.ENOENT)
	write(t, s, "@pets", "true")
	expect(t, s.Rename("@pets", "missing/deep/@pets", 0700), syscall.ENOENT)
	if _, err := os.Stat(root + "/missing"); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if got := data(t, s, "@pets"); got != "true\n" {
		t.Fatal(got)
	}
}

// A commit holds only its own table. Reads, stats and commits of other tables
// must not wait for it; that is the property the store-wide mutex gave up.
func TestCommitDoesNotBlockAnotherTable(t *testing.T) {
	s, _ := fixture(t)
	write(t, s, "@a", "true")
	write(t, s, "@b", "true")

	entered := make(chan struct{})
	release := make(chan struct{})
	var fired atomic.Bool
	s.testPersistHook = func() {
		// Only the first commit pauses; sync.Once would block the second one
		// behind the first, which is the thing under test.
		if fired.CompareAndSwap(false, true) {
			close(entered)
			<-release
		}
	}

	commit := make(chan error, 1)
	go func() {
		h, e := s.Open("@a[_count]", os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600, 0700)
		if e != nil {
			commit <- e
			return
		}
		defer h.Release()
		if _, e = h.WriteAt([]byte("1"), 0); e != nil {
			commit <- e
			return
		}
		commit <- h.Commit()
	}()
	<-entered

	// The paused commit has not published, so @a still reads as its old content.
	done := make(chan string, 4)
	go func() {
		b, e := s.Read("@a")
		switch {
		case e != nil:
			done <- "read @a: " + e.Error()
		case string(b) != "true\n"+string(metadata(tablemeta.Version([]byte("true\n")))):
			done <- "read @a returned unexpected content"
		default:
			done <- ""
		}
	}()
	go func() {
		if _, e := s.Read("@b"); e != nil {
			done <- "read @b: " + e.Error()
		} else {
			done <- ""
		}
	}()
	go func() {
		if _, e := s.Stat("@b"); e != nil {
			done <- "stat @b: " + e.Error()
		} else {
			done <- ""
		}
	}()
	go func() {
		h, e := s.Open("@b[_count]", os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600, 0700)
		if e != nil {
			done <- "open @b: " + e.Error()
			return
		}
		defer h.Release()
		if _, e = h.WriteAt([]byte("2"), 0); e != nil {
			done <- "write @b: " + e.Error()
			return
		}
		if e = h.Commit(); e != nil {
			done <- "commit @b: " + e.Error()
			return
		}
		done <- ""
	}()
	for i := 0; i < 4; i++ {
		select {
		case msg := <-done:
			if msg != "" {
				t.Fatal(msg)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("an operation on another table waited for the paused commit")
		}
	}
	close(release)
	if e := <-commit; e != nil {
		t.Fatal(e)
	}
	if got := data(t, s, "@a"); got != "true\n1\n" {
		t.Fatalf("@a after commit %q", got)
	}
	if got := data(t, s, "@b"); got != "true\n2\n" {
		t.Fatalf("@b after concurrent commit %q", got)
	}
}
