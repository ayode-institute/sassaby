// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package mount

import (
	"bytes"
	"encoding/json"
	"errors"
	"github.com/ayode-institute/sassaby/internal/store"
	"io"
	"os"
	"os/exec"
	"syscall"
	"testing"
)

// Opt-in because creating a real kernel mount is inappropriate on many CI hosts.
func TestMountedShell(t *testing.T) {
	if os.Getenv("SASSABY_FUSE_TEST") != "1" {
		t.Skip("set SASSABY_FUSE_TEST=1 on a host with /dev/fuse")
	}
	if _, e := os.Stat("/dev/fuse"); e != nil {
		t.Fatal(e)
	}
	source := t.TempDir()
	point := t.TempDir()
	s, e := store.New(source, store.Options{Padding: store.DefaultPadding})
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	server, e := Start(point, s, 0022, false)
	if e != nil {
		t.Fatal(e)
	}
	defer func() {
		if e := server.Unmount(); e != nil {
			t.Error(e)
		}
		server.Wait()
	}()
	script := `set -eu
cd "$1"
mkdir -p alpha/bravo new/deep
printf '%s\n' '{"name":"Kelly"}' > 'alpha/bravo/@pets'
cat 'alpha/bravo/@pets[0].name' | head -n 1 | grep -Fx '"Kelly"'
printf '%s\n' '"Juniper"' > 'alpha/bravo/@pets[0].name'
printf '%s\n' 'null' >> 'alpha/bravo/@pets'
rm 'alpha/bravo/@pets[0]'
cat 'alpha/bravo/@pets[0]' | head -n 1 | grep -Fx 'null'
touch 'alpha/bravo/@empty'
mv 'alpha/bravo/@empty' 'alpha/bravo/@renamed'
ls alpha/bravo | grep -Fx '@renamed'
stat 'alpha/bravo/@pets' >/dev/null
printf '%s\n' '{"name":"Julia"}' > 'alpha/bravo/@Pets2'
printf '%s\n' null > 'alpha/bravo/@Pets2[_count]'
cat 'alpha/bravo/@Pets2[0].name' | head -n 1 | grep -Fx '"Julia"'
cat 'alpha/bravo/@Pets2._count' | head -n 1 | grep -Fx '2'
printf '%s\n' true > 'alpha/bravo/@pets2'
cat 'alpha/bravo/@pets2[0]' | head -n 1 | grep -Fx true
ls alpha/bravo | grep -Fx '@Pets2'
mv 'alpha/bravo/@Pets2' 'alpha/bravo/@2026'
cat 'alpha/bravo/@2026._count' | head -n 1 | grep -Fx '2'
rm 'alpha/bravo/@2026'
printf '%s\n' '{"name":"Julia"}' > 'alpha/bravo/@Pets-2'
printf '%s\n' null > 'alpha/bravo/@Pets-2[_count]'
cat 'alpha/bravo/@Pets-2[0].name' | head -n 1 | grep -Fx '"Julia"'
cat 'alpha/bravo/@Pets-2._count' | head -n 1 | grep -Fx '2'
ls alpha/bravo | grep -Fx '@Pets-2'
mv 'alpha/bravo/@Pets-2' 'alpha/bravo/@2026-11-26'
cat 'alpha/bravo/@2026-11-26._count' | head -n 1 | grep -Fx '2'
rm 'alpha/bravo/@2026-11-26'
printf '%s\n' null > 'alpha/bravo/@pets[_count]'
cat 'alpha/bravo/@pets._count' | head -n 1 | grep -Fx '2'
if cat 'alpha/bravo/@pets[_count]'; then exit 1; fi
if printf '%s\n' 0 > 'alpha/bravo/@pets._count'; then exit 1; fi
cat 'alpha/bravo/@pets._count' | head -n 1 | grep -Fx '2'
printf '%s\n' null > 'new/deep/@pets[_count]'
cat 'new/deep/@pets._count' | head -n 1 | grep -Fx '1'
`
	out, e := exec.Command("bash", "-c", script, "sassaby-test", point).CombinedOutput()
	if e != nil {
		b, be := os.ReadFile(source + "/alpha/bravo/@pets.jsonl")
		t.Fatalf("%v\n%s\nbacking=%s err=%v", e, out, b, be)
	}
}

func TestMountedSemantics(t *testing.T) {
	if os.Getenv("SASSABY_FUSE_TEST") != "1" {
		t.Skip("requires explicit FUSE test opt-in")
	}
	source := t.TempDir()
	point := t.TempDir()
	s, e := store.New(source, store.Options{Padding: 10})
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	server, e := Start(point, s, 0022, false)
	if e != nil {
		t.Fatal(e)
	}
	defer func() {
		if e := server.Unmount(); e != nil {
			t.Error(e)
		}
		server.Wait()
	}()
	write := func(name, input string) error { return os.WriteFile(point+"/"+name, []byte(input), 0600) }
	read := func(name string) []byte {
		t.Helper()
		b, e := os.ReadFile(point + "/" + name)
		if e != nil {
			t.Fatal(name, e)
		}
		return b
	}
	if e = write("@pets", `{"name":"Kelly","age":1.0}`); e != nil {
		t.Fatal(e)
	}
	before := read("@pets")
	// Bash must observe definite syntax errors during write(), not only close().
	out, err := exec.Command("bash", "-c", `echo 'julia' > "$1"`, "test", point+"/@pets[3].name").CombinedOutput()
	if err == nil || len(out) == 0 {
		t.Fatalf("invalid shell write succeeded silently: %v %s", err, out)
	}
	if !bytes.Equal(read("@pets"), before) {
		t.Fatal("invalid shell write changed file")
	}
	if e = write("@pets", `{"name":`); !errors.Is(e, syscall.EINVAL) {
		t.Fatal("invalid JSON:", e)
	}
	if !bytes.Equal(read("@pets"), before) {
		t.Fatal("invalid write changed file")
	}
	if e = write("new/deep/@invalid", `{`); !errors.Is(e, syscall.ENOENT) {
		t.Fatal(e)
	}
	if _, e = os.Stat(source + "/new"); !os.IsNotExist(e) {
		t.Fatal("failed write created parents", e)
	}
	lines := bytes.Split(bytes.TrimSpace(before), []byte{'\n'})
	var metadata struct {
		Metadata struct {
			Version string `json:"fileVersion"`
		} `json:"_metadata"`
	}
	if e = json.Unmarshal(lines[len(lines)-1], &metadata); e != nil {
		t.Fatal(e)
	}
	version := metadata.Metadata.Version
	if e = write("@pets[0].name="+version, `"Juniper"`); e != nil {
		t.Fatal(e)
	}
	if e = write("@pets[0].name="+version, `"Other"`); !errors.Is(e, syscall.ESTALE) {
		t.Fatal("stale write:", e)
	}
	if _, e = os.ReadFile(point + "/@pets[99]=" + version); !errors.Is(e, syscall.ESTALE) {
		t.Fatal("stale read:", e)
	}
	if e = write("@pets[2].pets[2]", `true`); e != nil {
		t.Fatal(e)
	}
	if e = write("far/@pets[12]", `1`); !errors.Is(e, syscall.ENOENT) {
		t.Fatal("padding:", e)
	}
	if _, e = os.Stat(source + "/far"); !os.IsNotExist(e) {
		t.Fatal("padding created parents", e)
	}
	selected := read("@pets[0].name")
	info, e := os.Stat(point + "/@pets[0].name")
	if e != nil || info.Size() != int64(len(selected)) {
		t.Fatal("size", info, e)
	}
	reader, e := os.Open(point + "/@pets")
	if e != nil {
		t.Fatal(e)
	}
	old := read("@pets")
	if e = write("@pets", `null`); e != nil {
		t.Fatal(e)
	}
	snapshot, e := io.ReadAll(reader)
	reader.Close()
	if e != nil || !bytes.Equal(snapshot, old) {
		t.Fatal("snapshot", e)
	}
	// Actual descriptor fsync calls: commit -> truncate -> write -> commit.
	lines = bytes.Split(bytes.TrimSpace(read("@pets")), []byte{'\n'})
	json.Unmarshal(lines[len(lines)-1], &metadata)
	h, e := os.OpenFile(point+"/@pets[0]="+metadata.Metadata.Version, os.O_WRONLY|os.O_TRUNC, 0600)
	if e != nil {
		t.Fatal(e)
	}
	h.WriteString(`"One"`)
	if e = h.Sync(); e != nil {
		t.Fatal(e)
	}
	h.Seek(0, 0)
	h.Truncate(0)
	h.WriteString(`"Two"`)
	if e = h.Sync(); e != nil {
		t.Fatal(e)
	}
	if e = h.Close(); e != nil {
		t.Fatal(e)
	}
	if !bytes.HasPrefix(read("@pets[0]"), []byte("\"Two\"\n")) {
		t.Fatal("second conditional fsync")
	}
	// A shell-only truncation must still create an empty logical file.
	command := exec.Command("bash", "-c", `cd "$1"; : > '@empty'`, "test", point)
	if out, e := command.CombinedOutput(); e != nil {
		t.Fatal(e, string(out))
	}
	if b := read("@empty"); bytes.Count(b, []byte{'\n'}) != 1 {
		t.Fatal("empty", string(b))
	}
	if e = os.Symlink("@pets.jsonl", source+"/@alias.jsonl"); e != nil {
		t.Fatal(e)
	}
	if e = write("@alias[0]", `3`); e != nil {
		t.Fatal(e)
	}
	if !bytes.HasPrefix(read("@pets[0]"), []byte("3\n")) {
		t.Fatal("alias update")
	}
	if e = os.Remove(point + "/@alias"); e != nil {
		t.Fatal(e)
	}
	read("@pets")
}

func TestMountedDirectoriesAndSymlinks(t *testing.T) {
	if os.Getenv("SASSABY_FUSE_TEST") != "1" {
		t.Skip("requires explicit FUSE test opt-in")
	}
	source, point := t.TempDir(), t.TempDir()
	s, err := store.New(source, store.Options{Padding: 10})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	server, err := Start(point, s, 0022, false)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := server.Unmount(); err != nil {
			t.Error(err)
		}
		server.Wait()
	}()
	script := `set -eu
cd "$1"
if test -e missing; then exit 1; fi
if printf null > missing/@pets; then exit 1; fi
mkdir -p alpha/bravo
printf '%s\n' '{"name":"Kelly"}' > alpha/bravo/@pets
ln -s alpha/bravo link
test -L link
test "$(readlink link)" = alpha/bravo
cat 'link/@pets[0].name' | head -n 1 | grep -Fx '"Kelly"'
printf '%s\n' '"Julia"' > 'link/@pets[0].name'
rm link
test -d alpha/bravo
cat 'alpha/bravo/@pets[0].name' | head -n 1 | grep -Fx '"Julia"'
ln -s "$1/alpha/bravo" link
mv link moved
rm moved
ln -s absent dangling
test -L dangling
ls | grep -Fx dangling
rm dangling
ln -s loop loop
test -L loop
rm loop
ln -s alpha/bravo/@pets @alias
test -L @alias
cat '@alias[0].name' | head -n 1 | grep -Fx '"Julia"'
rm @alias
test -f alpha/bravo/@pets
ln -s @missing @dangling
test -L @dangling
rm @dangling
if ln -s /tmp outside; then exit 1; fi
if ln -s ../outside escape; then exit 1; fi
if ln -s alpha/bravo alpha; then exit 1; fi
if mv alpha/bravo/@pets missing/@pets; then exit 1; fi
test -f alpha/bravo/@pets
rm alpha/bravo/@pets
rmdir alpha/bravo alpha
`
	out, err := exec.Command("bash", "-c", script, "sassaby-test", point).CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if _, err = os.Stat(source + "/missing"); !os.IsNotExist(err) {
		t.Fatal("implicit parent created", err)
	}
}
