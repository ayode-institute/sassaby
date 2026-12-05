// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

// Package store implements the Linux backing store independently of FUSE.
package store

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/ayode-institute/sassaby/internal/jsonvalue"
	"github.com/ayode-institute/sassaby/internal/reference"
	"github.com/ayode-institute/sassaby/redact"
	"golang.org/x/sys/unix"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
)

const DefaultPadding uint64 = 1 << 20
const DefaultMaxBytes int64 = 64 << 20

type Options struct {
	Padding  uint64
	MaxBytes int64
	// Redactions, when set, is the enforcement point for the fleet's rule that no
	// declared secret is ever persisted. A write whose bytes contain one is
	// refused, naming the secret's label; the store never rewrites content, so a
	// writer's own digest over what it wrote stays valid.
	Redactions *redact.Set
}

// ErrDeclaredSecret classifies a write refused because it carried a value the
// caller declared secret. The store never rewrites content: refusing keeps a
// writer's own digest over what it wrote valid.
var ErrDeclaredSecret = errors.New("write contains a declared secret")

// DeclaredSecretError names the file and the secret's label, never the value.
type DeclaredSecretError struct {
	Path  string
	Label string
}

func (e *DeclaredSecretError) Error() string {
	return e.Path + " contains a declared secret " + e.Label
}

func (e *DeclaredSecretError) Unwrap() error { return ErrDeclaredSecret }

type Store struct {
	mu       sync.Mutex
	root     *os.Root
	rootPath string
	lock     *os.File
	opts     Options
	epochs   map[string]uint64
	fault    error
}
type Attr struct {
	DirectoryIno, DirectoryGen uint64
	Size                       uint64
	Mode                       uint32
	UID, GID                   uint32
	Atime, Mtime, Ctime        int64
	Nlink                      uint32
}
type Entry struct {
	Name string
	Dir  bool
	Link bool
}

func New(source string, opts Options) (*Store, error) {
	if opts.MaxBytes == 0 {
		opts.MaxBytes = DefaultMaxBytes
	}
	abs, e := filepath.Abs(source)
	if e != nil {
		return nil, e
	}
	abs, e = filepath.EvalSymlinks(abs)
	if e != nil {
		return nil, e
	}
	root, e := os.OpenRoot(abs)
	if e != nil {
		return nil, e
	}
	lock, e := root.Open(".")
	if e != nil {
		root.Close()
		return nil, e
	}
	if e = unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); e != nil {
		lock.Close()
		root.Close()
		return nil, e
	}
	return &Store{root: root, rootPath: abs, lock: lock, opts: opts, epochs: map[string]uint64{}}, nil
}
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.root.Close()
	_ = s.lock.Close()
	return e
}
func split(name string) (string, reference.Ref, error) {
	var r reference.Ref
	if name == "" || strings.HasPrefix(name, "/") {
		return "", r, syscall.EINVAL
	}
	parts := strings.Split(name, "/")
	for _, p := range parts[:len(parts)-1] {
		if !reference.Directory(p) {
			return "", r, syscall.EINVAL
		}
	}
	r, e := reference.Parse(parts[len(parts)-1])
	return path.Join(path.Dir(name), r.Base+".jsonl"), r, e
}
func validDir(name string) bool {
	if name == "" || name == "." {
		return true
	}
	for _, p := range strings.Split(name, "/") {
		if !reference.Directory(p) {
			return false
		}
	}
	return true
}

// resolve permits internal absolute links, while root-relative I/O prevents escape races.
func (s *Store) resolve(name string, followFinal bool) (string, error) {
	pending := strings.Split(name, "/")
	done := []string{}
	links := 0
	for len(pending) > 0 {
		part := pending[0]
		pending = pending[1:]
		if part == "" || part == "." {
			continue
		}
		if part == ".." {
			if len(done) == 0 {
				return "", syscall.EACCES
			}
			done = done[:len(done)-1]
			continue
		}
		candidate := path.Join(append(done, part)...)
		info, e := s.root.Lstat(candidate)
		if e != nil && !errors.Is(e, os.ErrNotExist) {
			return "", e
		}
		if e == nil && info.Mode()&os.ModeSymlink != 0 && (followFinal || len(pending) > 0) {
			links++
			if links > 40 {
				return "", syscall.ELOOP
			}
			target, e := s.root.Readlink(candidate)
			if e != nil {
				return "", e
			}
			if filepath.IsAbs(target) {
				rel, e := filepath.Rel(s.rootPath, target)
				if e != nil || rel == ".." || strings.HasPrefix(rel, "../") {
					return "", syscall.EACCES
				}
				done = nil
				target = rel
			}
			pending = append(strings.Split(target, "/"), pending...)
			continue
		}
		if e == nil && len(pending) > 0 && !info.IsDir() {
			return "", syscall.ENOTDIR
		}
		done = append(done, part)
	}
	if len(done) == 0 {
		return ".", nil
	}
	return path.Join(done...), nil
}
func attr(info os.FileInfo) Attr {
	st := info.Sys().(*syscall.Stat_t)
	return Attr{Size: uint64(info.Size()), Mode: st.Mode, UID: st.Uid, GID: st.Gid, Nlink: uint32(st.Nlink), Atime: st.Atim.Sec, Mtime: st.Mtim.Sec, Ctime: st.Ctim.Sec}
}
func (s *Store) readBytes(p string) ([]byte, error) {
	f, e := s.root.OpenFile(p, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	info, e := f.Stat()
	if e != nil {
		return nil, e
	}
	if !info.Mode().IsRegular() {
		return nil, syscall.EINVAL
	}
	if info.Size() > s.opts.MaxBytes {
		return nil, syscall.EFBIG
	}
	b, e := io.ReadAll(io.LimitReader(f, s.opts.MaxBytes+1))
	if int64(len(b)) > s.opts.MaxBytes {
		return nil, syscall.EFBIG
	}
	return b, e
}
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
func versioned(values []any) ([]byte, string) {
	data := jsonvalue.Lines(values)
	sum := sha256.Sum256(data)
	v := hex.EncodeToString(sum[:])
	return append(data, metadata(v)...), v
}
func metadata(v string) []byte { return []byte("{\"_metadata\":{\"fileVersion\":\"" + v + "\"}}\n") }
func (s *Store) load(p string) ([]byte, string, error) {
	b, e := s.readBytes(p)
	if e != nil {
		return nil, "", e
	}
	_, v := trailer(b)
	if v != "" {
		return b, v, nil
	}
	values, e := jsonvalue.Parse(b)
	if e != nil {
		return nil, "", syscall.EIO
	}
	b, v = versioned(values)
	if e = s.persist(p, b, 0666, 0777); e != nil {
		return nil, "", e
	}
	return b, v, nil
}
func (s *Store) check(p, expected string) ([]byte, string, error) {
	b, v, e := s.load(p)
	if errors.Is(e, os.ErrNotExist) && expected != "" {
		return nil, "", syscall.ESTALE
	}
	if e != nil {
		return nil, "", e
	}
	if expected != "" && expected != v {
		return nil, "", syscall.ESTALE
	}
	return b, v, nil
}
func (s *Store) Read(name string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.read(name)
}
func (s *Store) read(name string) ([]byte, error) {
	p, r, e := split(name)
	if e != nil {
		return nil, e
	}
	p, e = s.resolve(p, true)
	if e != nil {
		return nil, e
	}
	b, v, e := s.check(p, r.Version)
	if e != nil {
		return nil, e
	}
	if r.Append {
		return nil, syscall.ENOENT
	}
	if !r.Selected() {
		return b, nil
	}
	values, e := jsonvalue.Parse(b)
	if e != nil {
		return nil, syscall.EIO
	}
	if r.Count {
		return append([]byte(fmt.Sprintf("%d\n", len(values))), metadata(v)...), nil
	}
	steps, e := r.ResolveSteps(len(values))
	if e != nil {
		return nil, e
	}
	if r.Position {
		return append([]byte(fmt.Sprintf("%d\n", steps[0].Index)), metadata(v)...), nil
	}
	x, e := selectValue(values, steps)
	if e != nil {
		return nil, e
	}
	out := append(jsonvalue.Canonical(x), '\n')
	return append(out, metadata(v)...), nil
}
func (s *Store) Stat(name string) (Attr, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if validDir(name) {
		p, e := s.resolve(name, true)
		if e != nil {
			return Attr{}, e
		}
		return s.directoryAttr(p)
	}
	p, r, e := split(name)
	if e != nil {
		return Attr{}, e
	}
	p, e = s.resolve(p, true)
	if e != nil {
		return Attr{}, e
	}
	info, e := s.root.Stat(p)
	if e != nil {
		if r.Version != "" && errors.Is(e, os.ErrNotExist) {
			return Attr{}, syscall.ESTALE
		}
		return Attr{}, e
	}
	a := attr(info)
	a.Mode = (a.Mode & 07777) | syscall.S_IFREG
	a.Nlink = 1
	b, e := s.read(name)
	if e != nil {
		if errors.Is(e, syscall.EIO) && !r.Selected() && r.Version == "" {
			return a, nil
		}
		return Attr{}, e
	}
	a.Size = uint64(len(b))
	return a, nil
}
func (s *Store) List(name string) ([]Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !validDir(name) {
		return nil, syscall.EINVAL
	}
	p, e := s.resolve(name, true)
	if e != nil {
		return nil, e
	}
	f, e := s.root.Open(p)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	entries, e := f.ReadDir(-1)
	if e != nil {
		return nil, e
	}
	out := []Entry{}
	for _, entry := range entries {
		n := entry.Name()
		if reference.Directory(n) {
			if entry.Type()&os.ModeSymlink != 0 {
				out = append(out, Entry{Name: n, Dir: true, Link: entry.Type()&os.ModeSymlink != 0})
				continue
			}
			target, e := s.resolve(path.Join(p, n), true)
			if e != nil {
				continue
			}
			info, e := s.root.Stat(target)
			if e == nil && info.IsDir() {
				out = append(out, Entry{Name: n, Dir: true, Link: entry.Type()&os.ModeSymlink != 0})
			}
		} else if strings.HasSuffix(n, ".jsonl") {
			base := strings.TrimSuffix(n, ".jsonl")
			r, e := reference.Parse(base)
			if e != nil || r.Selected() || r.Version != "" {
				continue
			}
			if entry.Type().IsRegular() || entry.Type()&os.ModeSymlink != 0 {
				out = append(out, Entry{Name: base, Link: entry.Type()&os.ModeSymlink != 0})
			}
		}
	}
	return out, nil
}
func (s *Store) syncDir(p string) error {
	f, e := s.root.Open(p)
	if e != nil {
		return e
	}
	defer f.Close()
	return f.Sync()
}
func (s *Store) durable(p string) error {
	if e := s.syncDir(p); e != nil {
		s.fault = e
		return e
	}
	return nil
}
func writable(info os.FileInfo) error {
	if !info.Mode().IsRegular() {
		return syscall.EINVAL
	}
	if info.Sys().(*syscall.Stat_t).Nlink > 1 {
		return syscall.EMLINK
	}
	return nil
}

// persist publishes a fully synced replacement. A post-publication sync error poisons mutations.
func (s *Store) persist(p string, b []byte, mode, dirMode os.FileMode) error {
	if s.fault != nil {
		return syscall.EIO
	}
	if int64(len(b)) > s.opts.MaxBytes {
		return syscall.EFBIG
	}
	if label, found := s.opts.Redactions.Find(b); found {
		return &DeclaredSecretError{Path: p, Label: label}
	}
	info, e := s.root.Stat(p)
	if e != nil && !errors.Is(e, os.ErrNotExist) {
		return e
	}
	if info != nil {
		if e = writable(info); e != nil {
			return e
		}
	}
	parent, e := s.root.OpenRoot(path.Dir(p))
	if e != nil {
		return e
	}
	defer parent.Close()
	temp := ""
	var f *os.File
	for i := 0; i < 100; i++ {
		temp = fmt.Sprintf(".sassaby-%d-%d", os.Getpid(), tempCounter())
		f, e = parent.OpenFile(temp, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
		if e == nil {
			break
		}
		if !errors.Is(e, os.ErrExist) {
			return e
		}
	}
	if e != nil {
		return e
	}
	defer func() { _ = f.Close(); _ = parent.Remove(temp) }()
	if _, e = f.Write(b); e != nil {
		return e
	}
	if info != nil {
		old, e := s.root.OpenFile(p, os.O_RDONLY|unix.O_NOFOLLOW, 0)
		if e != nil {
			return e
		}
		defer old.Close()
		if e = preserve(old, f, info); e != nil {
			return e
		}
	} else {
		if e = f.Chmod(mode); e != nil {
			return e
		}
	}
	if e = f.Sync(); e != nil {
		return e
	}
	if e = parent.Rename(temp, path.Base(p)); e != nil {
		return e
	}
	return s.durable(path.Dir(p))
}
