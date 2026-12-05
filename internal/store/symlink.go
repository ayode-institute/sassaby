// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package store

import (
	"os"
	"path"
	"path/filepath"
	"strings"
	"syscall"
)

func linkPath(name string) (string, error) {
	if validDir(name) {
		return name, nil
	}
	p, r, e := split(name)
	if e != nil {
		return "", e
	}
	if r.Selected() || r.Version != "" {
		return "", syscall.EINVAL
	}
	return p, nil
}

// linkTarget keeps selected paths in virtual form: the kernel follows these
// through FUSE on each open, so a dynamic selector never becomes a fixed index.
// Whole tables still translate to their real backing files.
func linkTarget(name string) (backing string, table bool, err error) {
	if validDir(name) {
		return name, false, nil
	}
	p, r, e := split(name)
	if e != nil {
		return "", false, e
	}
	if r.Selected() && !r.Append {
		return name, false, nil
	}
	if r.Selected() || r.Version != "" {
		return "", false, syscall.EINVAL
	}
	return p, true, nil
}

// Symlink creates a link using a relative virtual target. No parent is created.
func (s *Store) Symlink(name, target string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fault != nil {
		return syscall.EIO
	}
	p, e := linkPath(name)
	if e != nil {
		return e
	}
	p, e = s.resolve(p, false)
	if e != nil {
		return e
	}
	if target == "" || path.IsAbs(target) {
		return syscall.EINVAL
	}
	normalized := path.Join(path.Dir(p), target)
	if normalized == ".." || strings.HasPrefix(normalized, "../") {
		return syscall.EACCES
	}
	backing, table, e := linkTarget(normalized)
	if e != nil {
		return e
	}
	// @ names always identify whole tables. Plain names may alias directories
	// or selected values, but cannot disguise a whole table.
	if !validDir(name) != table {
		return syscall.EINVAL
	}
	relative, e := filepath.Rel(path.Dir(p), backing)
	if e != nil {
		return e
	}
	if e = s.root.Symlink(relative, p); e != nil {
		return e
	}
	return s.durable(path.Dir(p))
}

// LinkInfo reports link metadata without following the final link. Non-links
// return EINVAL so callers can fall back to ordinary synthetic-file lookup.
func (s *Store) LinkInfo(name string) (Attr, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, e := linkPath(name)
	if e != nil {
		return Attr{}, "", e
	}
	p, e = s.resolve(p, false)
	if e != nil {
		return Attr{}, "", e
	}
	info, e := s.root.Lstat(p)
	if e != nil {
		return Attr{}, "", e
	}
	if info.Mode()&os.ModeSymlink == 0 {
		return Attr{}, "", syscall.EINVAL
	}
	target, e := s.root.Readlink(p)
	if e != nil {
		return Attr{}, "", e
	}
	if filepath.IsAbs(target) {
		target, e = filepath.Rel(s.rootPath, target)
		if e != nil {
			return Attr{}, "", e
		}
	} else {
		target = path.Join(path.Dir(p), target)
	}
	if target == ".." || strings.HasPrefix(target, "../") {
		return Attr{}, "", syscall.EACCES
	}
	virtual := target
	if strings.HasSuffix(virtual, ".jsonl") {
		candidate := strings.TrimSuffix(virtual, ".jsonl")
		if _, r, err := split(candidate); err == nil && !r.Selected() && r.Version == "" {
			virtual = candidate
		}
	}
	_, table, e := linkTarget(virtual)
	if e != nil {
		return Attr{}, "", e
	}
	if !validDir(name) != table {
		return Attr{}, "", syscall.EINVAL
	}
	relative, e := filepath.Rel(path.Dir(p), virtual)
	if e != nil {
		return Attr{}, "", e
	}
	a := attr(info)
	a.Size = uint64(len(relative))
	return a, relative, nil
}
