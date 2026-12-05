// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package mount

import (
	"bytes"
	"github.com/ayode-institute/sassaby/internal/store"
	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"
	"os"
	"syscall"
	"testing"
)

// Exercise real go-fuse protocol dispatch without requiring a kernel mount.
func TestProtocolLifecycle(t *testing.T) {
	root := t.TempDir()
	s, e := store.New(root, store.Options{Padding: store.DefaultPadding})
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	raw := fs.NewNodeFS(&Node{Store: s, Dir: true, Mask: 0022}, &fs.Options{NullPermissions: true})
	header := fuse.InHeader{NodeId: 1, Caller: fuse.Caller{Owner: fuse.Owner{Uid: uint32(os.Getuid()), Gid: uint32(os.Getgid())}, Pid: uint32(os.Getpid())}}
	var dir fuse.EntryOut
	if st := raw.Lookup(nil, &header, "alpha", &dir); st != fuse.Status(syscall.ENOENT) {
		t.Fatal(st)
	}
	if entries, _ := os.ReadDir(root); len(entries) != 0 {
		t.Fatal("lookup created backing directory")
	}
	if st := raw.Mkdir(nil, &fuse.MkdirIn{InHeader: header, Mode: 0755}, "alpha", &dir); st != fuse.OK {
		t.Fatal(st)
	}
	var created fuse.CreateOut
	if st := raw.Create(nil, &fuse.CreateIn{InHeader: fuse.InHeader{NodeId: dir.NodeId, Caller: header.Caller}, Flags: syscall.O_CREAT | syscall.O_WRONLY | syscall.O_TRUNC, Mode: 0644}, "@pets[2].name", &created); st != fuse.OK {
		t.Fatal(st)
	}
	if created.OpenFlags&fuse.FOPEN_DIRECT_IO == 0 {
		t.Fatal("kernel caching enabled")
	}
	input := []byte(`"Kelly"`)
	h := fuse.InHeader{NodeId: created.NodeId, Caller: header.Caller}
	if n, st := raw.Write(nil, &fuse.WriteIn{InHeader: h, Fh: created.Fh, Size: uint32(len(input))}, input); st != fuse.OK || int(n) != len(input) {
		t.Fatal(n, st)
	}
	if _, e := os.Stat(root + "/alpha/@pets.jsonl"); !os.IsNotExist(e) {
		t.Fatal("write published before flush", e)
	}
	if st := raw.Flush(nil, &fuse.FlushIn{InHeader: h, Fh: created.Fh}); st != fuse.OK {
		t.Fatal(st)
	}
	raw.Release(nil, &fuse.ReleaseIn{InHeader: h, Fh: created.Fh})
	got, e := s.Read("alpha/@pets[2].name")
	if e != nil || !bytes.HasPrefix(got, []byte("\"Kelly\"\n")) {
		t.Fatal(string(got), e)
	}
	// A read handle must retain data and metadata across replacement.
	var opened fuse.OpenOut
	if st := raw.Open(nil, &fuse.OpenIn{InHeader: h, Flags: syscall.O_RDONLY}, &opened); st != fuse.OK {
		t.Fatal(st)
	}
	if e = s.Write("alpha/@pets[2].name", []byte(`"Juniper"`), false); e != nil {
		t.Fatal(e)
	}
	result, st := raw.Read(nil, &fuse.ReadIn{InHeader: h, Fh: opened.Fh, Size: 4096}, make([]byte, 4096))
	if st != fuse.OK {
		t.Fatal(st)
	}
	b, st := result.Bytes(make([]byte, 4096))
	if st != fuse.OK || !bytes.Equal(b, got) {
		t.Fatal(st, string(b))
	}
	result.Done()
	raw.Release(nil, &fuse.ReleaseIn{InHeader: h, Fh: opened.Fh})
}
func TestProtocolRejectedWrite(t *testing.T) {
	root := t.TempDir()
	s, e := store.New(root, store.Options{Padding: 100})
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	raw := fs.NewNodeFS(&Node{Store: s, Dir: true, Mask: 0022}, nil)
	var out fuse.CreateOut
	if st := raw.Create(nil, &fuse.CreateIn{InHeader: fuse.InHeader{NodeId: 1}, Flags: syscall.O_WRONLY | syscall.O_CREAT | syscall.O_TRUNC, Mode: 0600}, "@pets", &out); st != 0 {
		t.Fatal(st)
	}
	h := fuse.InHeader{NodeId: out.NodeId}
	raw.Write(nil, &fuse.WriteIn{InHeader: h, Fh: out.Fh, Size: 1}, []byte("{"))
	if st := raw.Flush(nil, &fuse.FlushIn{InHeader: h, Fh: out.Fh}); st != fuse.Status(syscall.EINVAL) {
		t.Fatal(st)
	}
	raw.Release(nil, &fuse.ReleaseIn{InHeader: h, Fh: out.Fh})
	entries, _ := os.ReadDir(root)
	if len(entries) != 0 {
		t.Fatal(entries)
	}
}
