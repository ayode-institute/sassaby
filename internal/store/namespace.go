// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package store

import (
	"errors"
	"github.com/ayode-institute/sassaby/internal/jsonvalue"
	"golang.org/x/sys/unix"
	"os"
	"path"
	"strings"
	"syscall"
	"time"
)

func (s *Store) Delete(name string) error {
	if validDir(name) {
		s.ns.Lock()
		defer s.ns.Unlock()
		if s.poisoned() != nil {
			return syscall.EIO
		}
		p, e := s.resolve(name, false)
		if e != nil {
			return e
		}
		info, e := s.root.Lstat(p)
		if e != nil {
			return e
		}
		if info.Mode()&os.ModeSymlink == 0 {
			return syscall.EISDIR
		}
		if e = s.root.Remove(p); e != nil {
			return e
		}
		return s.durable(path.Dir(p))
	}
	p, r, e := split(name)
	if e != nil {
		return e
	}
	if r.ReadOnly() {
		return syscall.EROFS
	}
	if r.Append {
		_, _, e := s.read(name)
		return e
	}
	// A record removal rewrites the table, so it is a data mutation; removing a
	// whole table is a namespace change.
	if r.Selected() {
		s.ns.RLock()
		defer s.ns.RUnlock()
	} else {
		s.ns.Lock()
		defer s.ns.Unlock()
	}
	if s.poisoned() != nil {
		return syscall.EIO
	}
	entry, e := s.resolve(p, false)
	if e != nil {
		return e
	}
	if !r.Selected() && r.Version == "" {
		info, e := s.root.Lstat(entry)
		if e != nil {
			return e
		}
		if info.Mode()&os.ModeSymlink != 0 {
			if e = s.root.Remove(entry); e != nil {
				return e
			}
			s.bumpEpoch(entry)
			return s.durable(path.Dir(entry))
		}
	}
	target, e := s.resolve(p, true)
	if e != nil {
		return e
	}
	if r.Selected() {
		unlock := s.lockTables(target)
		defer unlock()
		if _, e := s.check(target, r.Version); e != nil {
			return e
		}
		b, _, e := s.readTable(target)
		if e != nil {
			return e
		}
		values, e := jsonvalue.Parse(b)
		if e != nil {
			return syscall.EIO
		}
		steps, e := r.ResolveSteps(len(values))
		if e != nil {
			return e
		}
		v, e := removeValue(values, steps)
		if e != nil {
			return e
		}
		b = jsonvalue.Lines(v.([]any))
		return s.persist(target, b, metaFor(b), 0666, 0777)
	}
	if r.Version != "" {
		if _, e = s.check(target, r.Version); e != nil {
			return e
		}
	}
	info, e := s.root.Lstat(entry)
	if e != nil {
		return e
	}
	if info.Mode()&os.ModeSymlink == 0 {
		if e = writable(info); e != nil {
			return e
		}
	}
	if e = s.root.Remove(entry); e != nil {
		return e
	}
	s.bumpEpoch(entry)
	return s.durable(path.Dir(entry))
}
func (s *Store) Mkdir(name string, mode os.FileMode) error {
	s.ns.Lock()
	defer s.ns.Unlock()
	if s.poisoned() != nil {
		return syscall.EIO
	}
	if !validDir(name) || name == "" || name == "." {
		return syscall.EINVAL
	}
	p, e := s.resolve(name, true)
	if e != nil {
		return e
	}
	if _, e = s.root.Stat(p); e == nil {
		return syscall.EEXIST
	}
	if e = s.root.Mkdir(p, mode); e != nil {
		return e
	}
	return s.durable(path.Dir(p))
}
func (s *Store) Rmdir(name string) error {
	s.ns.Lock()
	defer s.ns.Unlock()
	if s.poisoned() != nil {
		return syscall.EIO
	}
	if !validDir(name) || name == "" || name == "." {
		return syscall.EINVAL
	}
	p, e := s.resolve(name, false)
	if e != nil {
		return e
	}
	info, e := s.root.Lstat(p)
	if e != nil {
		return e
	}
	if !info.IsDir() {
		return syscall.ENOTDIR
	}
	if e = s.root.Remove(p); e != nil {
		return e
	}
	return s.durable(path.Dir(p))
}
func (s *Store) Rename(from, to string, dirMode os.FileMode) error {
	s.ns.Lock()
	defer s.ns.Unlock()
	if s.poisoned() != nil {
		return syscall.EIO
	}
	src, dst := from, to
	sourceDir := validDir(from)
	destDir := validDir(to)
	if sourceDir != destDir {
		return syscall.EINVAL
	}
	if !sourceDir {
		a, r, e := split(from)
		if e != nil {
			return e
		}
		b, q, e := split(to)
		if e != nil {
			return e
		}
		if r.Selected() || q.Selected() {
			return syscall.EOPNOTSUPP
		}
		src, dst = a, b
		for _, check := range []struct{ p, v string }{{a, r.Version}, {b, q.Version}} {
			if check.v != "" {
				target, e := s.resolve(check.p, true)
				if e != nil {
					return e
				}
				if _, e = s.check(target, check.v); e != nil {
					return e
				}
			}
		}
	}
	var e error
	src, e = s.resolve(src, false)
	if e != nil {
		return e
	}
	dst, e = s.resolve(dst, false)
	if e != nil {
		return e
	}
	info, e := s.root.Lstat(src)
	if e != nil {
		return e
	}
	if !sourceDir && info.Mode()&os.ModeSymlink == 0 {
		if e = writable(info); e != nil {
			return e
		}
	}
	if sourceDir && !info.IsDir() && info.Mode()&os.ModeSymlink == 0 {
		return syscall.ENOTDIR
	}
	if src == dst {
		return nil
	}
	if sourceDir && strings.HasPrefix(dst, src+"/") {
		return syscall.EINVAL
	}
	if info, e := s.root.Lstat(dst); e == nil && info.Mode().IsRegular() {
		if e = writable(info); e != nil {
			return e
		}
	} else if e != nil && !errors.Is(e, os.ErrNotExist) {
		return e
	}
	if e = s.root.Rename(src, dst); e != nil {
		return e
	}
	s.bumpEpoch(src)
	s.bumpEpoch(dst)
	// Open writers under renamed directories are conservatively invalidated.
	s.bumpEpochsUnder(src, dst)
	if e = s.durable(path.Dir(src)); e != nil {
		return e
	}
	return s.durable(path.Dir(dst))
}
func (s *Store) Times(name string, atime, mtime *time.Time) error {
	s.ns.RLock()
	defer s.ns.RUnlock()
	if s.poisoned() != nil {
		return syscall.EIO
	}
	p := name
	if !validDir(name) {
		base, r, e := split(name)
		if e != nil {
			return e
		}
		if r.Selected() {
			return syscall.EOPNOTSUPP
		}
		p = base
		if r.Version != "" {
			target, e := s.resolve(p, true)
			if e != nil {
				return e
			}
			if _, e = s.check(target, r.Version); e != nil {
				return e
			}
		}
	}
	p, e := s.resolve(p, true)
	if e != nil {
		return e
	}
	unlock := s.lockTables(p)
	defer unlock()
	f, e := s.root.OpenFile(p, os.O_RDONLY|unix.O_NOFOLLOW, 0)
	if e != nil {
		return e
	}
	defer f.Close()
	info, e := f.Stat()
	if e != nil {
		return e
	}
	if info.Mode().IsRegular() {
		if e = writable(info); e != nil {
			return e
		}
	}
	ts := []unix.Timespec{{Nsec: unix.UTIME_OMIT}, {Nsec: unix.UTIME_OMIT}}
	if atime != nil {
		ts[0] = unix.NsecToTimespec(atime.UnixNano())
	}
	if mtime != nil {
		ts[1] = unix.NsecToTimespec(mtime.UnixNano())
	}
	if e = unix.UtimesNanoAt(int(f.Fd()), "", ts, unix.AT_EMPTY_PATH); e != nil {
		return e
	}
	return s.syncFile(f)
}
func (s *Store) Chmod(name string, mode uint32) error {
	s.ns.RLock()
	defer s.ns.RUnlock()
	if s.poisoned() != nil {
		return syscall.EIO
	}
	p := name
	if !validDir(name) {
		base, r, e := split(name)
		if e != nil {
			return e
		}
		if r.Selected() {
			return syscall.EOPNOTSUPP
		}
		p = base
		if r.Version != "" {
			target, e := s.resolve(p, true)
			if e != nil {
				return e
			}
			if _, e = s.check(target, r.Version); e != nil {
				return e
			}
		}
	}
	p, e := s.resolve(p, true)
	if e != nil {
		return e
	}
	unlock := s.lockTables(p)
	defer unlock()
	f, e := s.root.OpenFile(p, os.O_RDONLY|unix.O_NOFOLLOW, 0)
	if e != nil {
		return e
	}
	defer f.Close()
	info, e := f.Stat()
	if e != nil {
		return e
	}
	if info.Mode().IsRegular() {
		if e = writable(info); e != nil {
			return e
		}
	}
	if e = unix.Fchmod(int(f.Fd()), mode); e != nil {
		return e
	}
	return s.syncFile(f)
}
