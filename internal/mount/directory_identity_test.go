// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

// Package mount adapts Sassaby storage to go-fuse. Linux only.
package mount

import (
	"context"
	"github.com/ayode-institute/sassaby/internal/store"
	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestProtocolDirectoryForgetAndReplacement(t *testing.T) {
	source := t.TempDir()
	s, e := store.New(source, store.Options{})
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	if e = s.Mkdir("alpha", 0700); e != nil {
		t.Fatal(e)
	}
	raw := fs.NewNodeFS(&Node{Store: s, Dir: true, Mask: 0077}, nil)
	root := fuse.InHeader{NodeId: 1}
	lookup := func() fuse.EntryOut {
		t.Helper()
		var out fuse.EntryOut
		if code := raw.Lookup(nil, &root, "alpha", &out); code != fuse.OK {
			t.Fatal(code)
		}
		return out
	}
	first := lookup()
	raw.Forget(first.NodeId, 1)
	again := lookup()
	if first.Ino != again.Ino || first.Generation != again.Generation {
		t.Fatal("FORGET changed directory identity", first, again)
	}
	if e = os.Rename(filepath.Join(source, "alpha"), filepath.Join(source, "parked")); e != nil {
		t.Fatal(e)
	}
	if e = os.Mkdir(filepath.Join(source, "alpha"), 0700); e != nil {
		t.Fatal(e)
	}
	var attr fuse.AttrOut
	if code := raw.GetAttr(nil, &fuse.GetAttrIn{InHeader: fuse.InHeader{NodeId: again.NodeId}}, &attr); code != fuse.Status(syscall.ESTALE) {
		t.Fatal("old node accepted replacement", code)
	}
	replaced := lookup()
	if replaced.Ino == again.Ino || replaced.Generation == again.Generation {
		t.Fatal("replacement aliased old object")
	}
	raw.Forget(replaced.NodeId, 1)
	if e = os.Remove(filepath.Join(source, "alpha")); e != nil {
		t.Fatal(e)
	}
	if e = os.Mkdir(filepath.Join(source, "alpha"), 0700); e != nil {
		t.Fatal(e)
	}
	recreated := lookup()
	if recreated.Ino == replaced.Ino || recreated.Generation == replaced.Generation {
		t.Fatal("recreation aliased removed object")
	}
	if code := raw.GetAttr(nil, &fuse.GetAttrIn{InHeader: root}, &attr); code != fuse.OK {
		t.Fatal("root identity check", code)
	}
}

func TestMountedDirectoryIdentityAfterForget(t *testing.T) {
	if os.Getenv("SASSABY_FUSE_TEST") != "1" {
		t.Skip("requires disposable FUSE mount opt-in")
	}
	source, point := t.TempDir(), t.TempDir()
	s, e := store.New(source, store.Options{})
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	root := &Node{Store: s, Dir: true, Mask: 0077, Mountpoint: point}
	zero := time.Duration(0)
	server, e := fs.Mount(point, root, &fs.Options{MountOptions: fuse.MountOptions{Name: "sassaby", FsName: "sassaby", Options: []string{"default_permissions"}}, EntryTimeout: &zero, AttrTimeout: &zero, NullPermissions: true})
	if e != nil {
		t.Fatal(e)
	}
	defer func() {
		if e := server.Unmount(); e != nil {
			t.Error(e)
		}
		server.Wait()
	}()
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	must(os.MkdirAll(filepath.Join(point, "atlas/date/run/registry-v2"), 0700))
	names := []string{"atlas", "atlas/date", "atlas/date/run", "atlas/date/run/registry-v2"}
	before := map[string]os.FileInfo{}
	for _, name := range names {
		info, e := os.Stat(filepath.Join(point, name))
		must(e)
		before[name] = info
	}
	var invalidate func(*fs.Inode)
	invalidate = func(n *fs.Inode) {
		for name, child := range n.Children() {
			invalidate(child)
			if code := n.NotifyEntry(name); code != 0 {
				t.Fatal(code)
			}
		}
	}
	invalidate(&root.Inode)
	time.Sleep(100 * time.Millisecond)
	for _, name := range names {
		info, e := os.Stat(filepath.Join(point, name))
		must(e)
		if !os.SameFile(before[name], info) {
			t.Fatalf("unchanged parent identity changed: %s", name)
		}
	}
	must(os.Rename(filepath.Join(source, "atlas/date/run"), filepath.Join(source, "atlas/date/parked")))
	must(os.Mkdir(filepath.Join(source, "atlas/date/run"), 0700))
	invalidate(&root.Inode)
	time.Sleep(100 * time.Millisecond)
	current, e := os.Stat(filepath.Join(point, "atlas/date/run"))
	must(e)
	if os.SameFile(before["atlas/date/run"], current) {
		t.Fatal("real replacement preserved identity")
	}
	must(os.Remove(filepath.Join(point, "atlas/date/run")))
	must(os.Mkdir(filepath.Join(point, "atlas/date/run"), 0700))
	invalidate(&root.Inode)
	time.Sleep(100 * time.Millisecond)
	recreated, e := os.Stat(filepath.Join(point, "atlas/date/run"))
	must(e)
	if os.SameFile(current, recreated) {
		t.Fatal("delete/recreate preserved identity")
	}
}

func TestStaleDirectoryOperationsRefuseReplacement(t *testing.T) {
	source := t.TempDir()
	s, err := store.New(source, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Mkdir("alpha", 0700); err != nil {
		t.Fatal(err)
	}
	root := &Node{Store: s, Dir: true, Mask: 0077}
	raw := fs.NewNodeFS(root, nil)
	var out fuse.EntryOut
	if code := raw.Lookup(nil, &fuse.InHeader{NodeId: 1}, "alpha", &out); code != fuse.OK {
		t.Fatal(code)
	}
	stale := root.GetChild("alpha").Operations().(*Node)
	if err := os.Rename(filepath.Join(source, "alpha"), filepath.Join(source, "parked")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(source, "alpha", "sentinel"), 0700); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	cases := map[string]func() syscall.Errno{
		"lookup":  func() syscall.Errno { _, c := stale.Lookup(ctx, "sentinel", &fuse.EntryOut{}); return c },
		"readdir": func() syscall.Errno { _, c := stale.Readdir(ctx); return c },
		"create": func() syscall.Errno {
			_, h, _, c := stale.Create(ctx, "@unexpected", uint32(os.O_WRONLY), 0600, &fuse.EntryOut{})
			if h != nil {
				t.Fatal("created handle")
			}
			return c
		},
		"symlink":            func() syscall.Errno { _, c := stale.Symlink(ctx, "sentinel", "unexpected", &fuse.EntryOut{}); return c },
		"mkdir":              func() syscall.Errno { _, c := stale.Mkdir(ctx, "unexpected", 0700, &fuse.EntryOut{}); return c },
		"unlink":             func() syscall.Errno { return stale.Unlink(ctx, "@sentinel") },
		"rmdir":              func() syscall.Errno { return stale.Rmdir(ctx, "sentinel") },
		"rename-source":      func() syscall.Errno { return stale.Rename(ctx, "sentinel", root, "unexpected", 0) },
		"rename-destination": func() syscall.Errno { return root.Rename(ctx, "parked", stale, "unexpected", 0) },
		"setattr": func() syscall.Errno {
			return stale.Setattr(ctx, nil, &fuse.SetAttrIn{SetAttrInCommon: fuse.SetAttrInCommon{Valid: fuse.FATTR_MODE, Mode: 0777}}, &fuse.AttrOut{})
		},
	}
	for name, fn := range cases {
		t.Run(name, func(t *testing.T) {
			if code := fn(); code != syscall.ESTALE {
				t.Fatalf("got %v, want ESTALE", code)
			}
		})
	}
	entries, err := os.ReadDir(filepath.Join(source, "alpha"))
	if err != nil || len(entries) != 1 || entries[0].Name() != "sentinel" {
		t.Fatalf("replacement changed: %v %v", entries, err)
	}
	info, err := os.Stat(filepath.Join(source, "alpha"))
	if err != nil || info.Mode().Perm() != 0700 {
		t.Fatal("replacement mode changed", err)
	}
	if _, err := os.Stat(filepath.Join(source, "parked")); err != nil {
		t.Fatal("rename source changed", err)
	}
}
