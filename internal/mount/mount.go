// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

// Package mount adapts Sassaby storage to go-fuse. Linux only.
package mount

import (
	"context"
	"errors"
	"github.com/ayode-institute/sassaby/internal/reference"
	"github.com/ayode-institute/sassaby/internal/store"
	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"
	"log"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

type Node struct {
	fs.Inode
	Store      *store.Store
	Dir        bool
	Mask       uint32
	Mountpoint string
	Errors     *log.Logger
	rejections *rejectionLog
	pendingMu  sync.Mutex
	pending    *Handle
}

func (n *Node) name() string {
	p := n.Path(n.Root())
	if p == "" {
		return "."
	}
	return p
}
func (n *Node) child(name string) string { return path.Join(n.name(), name) }
func errno(e error) syscall.Errno {
	if e == nil {
		return 0
	}
	var code syscall.Errno
	if errors.As(e, &code) {
		return code
	}
	return syscall.EIO
}
func fill(a store.Attr, out *fuse.Attr) {
	out.Size = a.Size
	out.Mode = a.Mode
	out.Uid = a.UID
	out.Gid = a.GID
	out.Nlink = a.Nlink
	out.Atime = uint64(a.Atime)
	out.Mtime = uint64(a.Mtime)
	out.Ctime = uint64(a.Ctime)
	out.Blksize = 4096
	out.Blocks = (a.Size + 511) / 512
}
func (n *Node) placeholder(dir bool) store.Attr {
	m := uint32(syscall.S_IFREG | 0666)
	if dir {
		m = syscall.S_IFDIR | 0777
	}
	return store.Attr{Mode: m &^ n.Mask, UID: uint32(os.Getuid()), GID: uint32(os.Getgid()), Nlink: 1}
}

// checkDirectoryIdentity rejects operations through a stale directory node.
// The mount root is already bound to the Store's open root descriptor.
func (n *Node) checkDirectoryIdentity() syscall.Errno {
	if n.IsRoot() || n.StableAttr().Mode != syscall.S_IFDIR {
		return 0
	}
	a, err := n.Store.Stat(n.name())
	if err != nil {
		return errno(err)
	}
	return n.matchDirectoryIdentity(a)
}

func (n *Node) matchDirectoryIdentity(a store.Attr) syscall.Errno {
	if !n.IsRoot() && n.StableAttr().Mode == syscall.S_IFDIR {
		stable := n.StableAttr()
		if a.Mode&syscall.S_IFMT != syscall.S_IFDIR || stable.Ino != a.DirectoryIno || stable.Gen != a.DirectoryGen {
			return syscall.ESTALE
		}
	}
	return 0
}

// Missing paths return ENOENT, allowing ordinary mkdir and symlink creation.
func (n *Node) Lookup(ctx context.Context, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	if code := n.checkDirectoryIdentity(); code != 0 {
		return nil, code
	}
	dir := reference.Directory(name)
	if !dir {
		if _, e := reference.Parse(name); e != nil {
			return nil, errno(e)
		}
	}
	a, _, e := n.Store.LinkInfo(n.child(name))
	if errors.Is(e, syscall.EINVAL) || errors.Is(e, syscall.ENOENT) {
		a, e = n.Store.Stat(n.child(name))
	}
	if e != nil {
		return nil, errno(e)
	}
	fill(a, &out.Attr)
	stable := fs.StableAttr{Mode: a.Mode & syscall.S_IFMT}
	if stable.Mode == syscall.S_IFDIR {
		stable.Ino, stable.Gen = a.DirectoryIno, a.DirectoryGen
	}
	if existing := n.GetChild(name); existing != nil {
		prior := existing.StableAttr()
		if prior.Mode == stable.Mode && (stable.Mode != syscall.S_IFDIR || prior == stable) {
			return existing, 0
		}
	}
	child := &Node{Store: n.Store, Dir: dir, Mask: n.Mask, Mountpoint: n.Mountpoint, Errors: n.Errors, rejections: n.rejections}
	return n.NewInode(ctx, child, stable), 0
}
func (n *Node) Getattr(ctx context.Context, f fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	if h, ok := f.(*Handle); ok {
		return h.Getattr(ctx, out)
	}
	a, _, e := n.Store.LinkInfo(n.name())
	if errors.Is(e, syscall.EINVAL) || errors.Is(e, syscall.ENOENT) {
		a, e = n.Store.Stat(n.name())
	}
	if e != nil {
		return errno(e)
	}
	if code := n.matchDirectoryIdentity(a); code != 0 {
		return code
	}
	fill(a, &out.Attr)
	return 0
}
func (n *Node) Readdir(ctx context.Context) (fs.DirStream, syscall.Errno) {
	if code := n.checkDirectoryIdentity(); code != 0 {
		return nil, code
	}
	entries, e := n.Store.List(n.name())
	if e != nil {
		return nil, errno(e)
	}
	out := make([]fuse.DirEntry, 0, len(entries))
	for _, x := range entries {
		mode := uint32(syscall.S_IFREG)
		if x.Dir {
			mode = syscall.S_IFDIR
		}
		if x.Link {
			mode = syscall.S_IFLNK
		}
		out = append(out, fuse.DirEntry{Name: x.Name, Mode: mode})
	}
	return fs.NewListDirStream(out), 0
}
func (n *Node) Open(ctx context.Context, flags uint32) (fs.FileHandle, uint32, syscall.Errno) {
	h, e := n.Store.Open(n.name(), int(flags), os.FileMode(0666&^n.Mask), os.FileMode(0777&^n.Mask))
	if e != nil {
		return nil, 0, errno(e)
	}
	a, e := n.Store.Stat(n.name())
	if e != nil {
		a = n.placeholder(false)
	}
	return &Handle{h: h, attr: a, n: n}, fuse.FOPEN_DIRECT_IO, 0
}
func (n *Node) Create(ctx context.Context, name string, flags, mode uint32, out *fuse.EntryOut) (*fs.Inode, fs.FileHandle, uint32, syscall.Errno) {
	if code := n.checkDirectoryIdentity(); code != 0 {
		return nil, nil, 0, code
	}
	h, e := n.Store.Open(n.child(name), int(flags)|os.O_CREATE, os.FileMode(mode&0777), os.FileMode(0777&^callerMask(ctx, n.Mask)))
	if e != nil {
		return nil, nil, 0, errno(e)
	}
	a := n.placeholder(false)
	a.Mode = syscall.S_IFREG | (mode & 0777)
	fill(a, &out.Attr)
	child := &Node{Store: n.Store, Mask: n.Mask, Mountpoint: n.Mountpoint, Errors: n.Errors, rejections: n.rejections}
	ino := n.NewInode(ctx, child, fs.StableAttr{Mode: syscall.S_IFREG})
	handle := &Handle{h: h, attr: a, n: child}
	child.pending = handle
	return ino, handle, fuse.FOPEN_DIRECT_IO, 0
}
func (n *Node) Symlink(ctx context.Context, target, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	if code := n.checkDirectoryIdentity(); code != 0 {
		return nil, code
	}
	if filepath.IsAbs(target) {
		relative, e := filepath.Rel(n.Mountpoint, target)
		if e != nil || relative == ".." || strings.HasPrefix(relative, "../") {
			return nil, syscall.EACCES
		}
		target, e = filepath.Rel(n.name(), relative)
		if e != nil {
			return nil, syscall.EINVAL
		}
	}
	if e := n.Store.Symlink(n.child(name), target); e != nil {
		return nil, errno(e)
	}
	return n.Lookup(ctx, name, out)
}
func (n *Node) Readlink(ctx context.Context) ([]byte, syscall.Errno) {
	_, target, e := n.Store.LinkInfo(n.name())
	return []byte(target), errno(e)
}

func callerMask(ctx context.Context, fallback uint32) uint32 {
	caller, ok := fuse.FromContext(ctx)
	if !ok {
		return fallback
	}
	b, e := os.ReadFile("/proc/" + strconv.FormatUint(uint64(caller.Pid), 10) + "/status")
	if e != nil {
		return fallback
	}
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(line, "Umask:") {
			v, e := strconv.ParseUint(strings.TrimSpace(strings.TrimPrefix(line, "Umask:")), 8, 32)
			if e == nil {
				return uint32(v)
			}
		}
	}
	return fallback
}
func (n *Node) Mkdir(ctx context.Context, name string, mode uint32, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	if code := n.checkDirectoryIdentity(); code != 0 {
		return nil, code
	}
	if !reference.Directory(name) {
		return nil, syscall.EINVAL
	}
	if e := n.Store.Mkdir(n.child(name), os.FileMode(mode)); e != nil {
		return nil, errno(e)
	}
	return n.Lookup(ctx, name, out)
}
func (n *Node) Unlink(ctx context.Context, name string) syscall.Errno {
	if code := n.checkDirectoryIdentity(); code != 0 {
		return code
	}
	return errno(n.Store.Delete(n.child(name)))
}
func (n *Node) Rmdir(ctx context.Context, name string) syscall.Errno {
	if code := n.checkDirectoryIdentity(); code != 0 {
		return code
	}
	return errno(n.Store.Rmdir(n.child(name)))
}
func (n *Node) Rename(ctx context.Context, name string, parent fs.InodeEmbedder, newName string, flags uint32) syscall.Errno {
	if code := n.checkDirectoryIdentity(); code != 0 {
		return code
	}
	other, ok := parent.(*Node)
	if !ok {
		return syscall.EXDEV
	}
	if flags != 0 {
		return syscall.EOPNOTSUPP
	}
	if code := other.checkDirectoryIdentity(); code != 0 {
		return code
	}
	return errno(n.Store.Rename(n.child(name), other.child(newName), os.FileMode(0777&^callerMask(ctx, n.Mask))))
}
func (n *Node) Setattr(ctx context.Context, f fs.FileHandle, in *fuse.SetAttrIn, out *fuse.AttrOut) syscall.Errno {
	if code := n.checkDirectoryIdentity(); code != 0 {
		return code
	}
	if h, ok := f.(*Handle); ok {
		return h.Setattr(ctx, in, out)
	}
	n.pendingMu.Lock()
	pending := n.pending
	n.pendingMu.Unlock()
	if pending != nil {
		return pending.Setattr(ctx, in, out)
	}
	if _, ok := in.GetUID(); ok {
		return syscall.EOPNOTSUPP
	}
	if _, ok := in.GetGID(); ok {
		return syscall.EOPNOTSUPP
	}
	if size, ok := in.GetSize(); ok {
		h, e := n.Store.Open(n.name(), os.O_WRONLY, 0666, 0777)
		if e != nil {
			return errno(e)
		}
		defer h.Release()
		if e = h.Truncate(size); e != nil {
			return errno(e)
		}
		if e = h.Commit(); e != nil {
			return errno(e)
		}
	}
	if mode, ok := in.GetMode(); ok {
		if e := n.Store.Chmod(n.name(), mode); e != nil {
			return errno(e)
		}
	}
	at, aok := in.GetATime()
	mt, mok := in.GetMTime()
	if aok || mok {
		var a, m *time.Time
		if aok {
			a = &at
		}
		if mok {
			m = &mt
		}
		if e := n.Store.Times(n.name(), a, m); e != nil {
			return errno(e)
		}
	}
	return n.Getattr(ctx, nil, out)
}

type Handle struct {
	h         *store.Handle
	attr      store.Attr
	n         *Node
	errorMu   sync.Mutex
	lastError string
}

func (h *Handle) Read(ctx context.Context, dest []byte, off int64) (fuse.ReadResult, syscall.Errno) {
	n, e := h.h.ReadAt(dest, off)
	return fuse.ReadResultData(dest[:n]), errno(e)
}
func (h *Handle) Write(ctx context.Context, data []byte, off int64) (uint32, syscall.Errno) {
	n, e := h.h.WriteAt(data, off)
	return uint32(n), h.rejection(ctx, "write", e)
}
func (h *Handle) Flush(ctx context.Context) syscall.Errno {
	if h.h.EmptyStaging() && h.hasOpenDescriptor(ctx) {
		return 0
	}
	return h.rejection(ctx, "flush", h.h.Commit())
}

// Bash closes its duplicated redirection descriptor before sending any bytes.
func (h *Handle) hasOpenDescriptor(ctx context.Context) bool {
	caller, ok := fuse.FromContext(ctx)
	if !ok || h.n.Mountpoint == "" {
		return false
	}
	dir := "/proc/" + strconv.FormatUint(uint64(caller.Pid), 10) + "/fd"
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	target := filepath.Join(h.n.Mountpoint, h.n.name())
	for _, entry := range entries {
		value, err := os.Readlink(filepath.Join(dir, entry.Name()))
		if err == nil && value == target {
			return true
		}
	}
	return false
}
func (h *Handle) Fsync(ctx context.Context, flags uint32) syscall.Errno {
	return h.rejection(ctx, "fsync", h.h.Commit())
}
func (h *Handle) Release(ctx context.Context) syscall.Errno {
	h.n.pendingMu.Lock()
	if h.n.pending == h {
		h.n.pending = nil
	}
	h.n.pendingMu.Unlock()
	h.h.Release()
	return 0
}
func (h *Handle) Getattr(ctx context.Context, out *fuse.AttrOut) syscall.Errno {
	fill(h.attr, &out.Attr)
	out.Size = uint64(h.h.Size())
	return 0
}
func (h *Handle) Setattr(ctx context.Context, in *fuse.SetAttrIn, out *fuse.AttrOut) syscall.Errno {
	if _, ok := in.GetUID(); ok {
		return syscall.EOPNOTSUPP
	}
	if _, ok := in.GetGID(); ok {
		return syscall.EOPNOTSUPP
	}
	if size, ok := in.GetSize(); ok {
		if e := h.h.Truncate(size); e != nil {
			return errno(e)
		}
	}
	if mode, ok := in.GetMode(); ok {
		if e := h.n.Store.Chmod(h.n.name(), mode); e != nil {
			return errno(e)
		}
	}
	at, aok := in.GetATime()
	mt, mok := in.GetMTime()
	if aok || mok {
		var a, m *time.Time
		if aok {
			a = &at
		}
		if mok {
			m = &mt
		}
		e := h.n.Store.Times(h.n.name(), a, m)
		if e != nil && !errors.Is(e, syscall.ENOENT) {
			return errno(e)
		}
	}
	return h.Getattr(ctx, out)
}
func Start(point string, s *store.Store, mask uint32, debug bool, reporters ...*log.Logger) (*fuse.Server, error) {
	zero := time.Duration(0)
	reporter := log.New(os.Stderr, "sassaby: ", log.LstdFlags)
	if len(reporters) > 0 && reporters[0] != nil {
		reporter = reporters[0]
	}
	root := &Node{Store: s, Dir: true, Mask: mask, Mountpoint: point, Errors: reporter}
	root.rejections = newRejectionLog(reporter)
	return fs.Mount(point, root, &fs.Options{MountOptions: fuse.MountOptions{Name: "sassaby", FsName: "sassaby", Debug: debug, Options: []string{"default_permissions"}, DisableReadDirPlus: true, ExtraCapabilities: fuse.CAP_ATOMIC_O_TRUNC}, EntryTimeout: &zero, AttrTimeout: &zero, NegativeTimeout: &zero, NullPermissions: true})
}
