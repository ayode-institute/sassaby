// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package store

import (
	"errors"
	"fmt"
	"github.com/ayode-institute/sassaby/internal/jsonvalue"
	"github.com/ayode-institute/sassaby/internal/reference"
	"os"
	"sync"
	"syscall"
)

type Handle struct {
	mu                     sync.Mutex
	s                      *Store
	p                      string
	r                      reference.Ref
	flags                  int
	mode, dirMode          os.FileMode
	epoch                  uint64
	existed, dirty, closed bool
	buffer, snapshot       []byte
	sequential             bool
	writeErr               error
}

func (s *Store) Open(name string, flags int, mode, dirMode os.FileMode) (*Handle, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, r, e := split(name)
	if e != nil {
		return nil, e
	}
	if r.ReadOnly() && flags&(os.O_WRONLY|os.O_RDWR) != 0 {
		return nil, syscall.EROFS
	}
	if flags&os.O_APPEND != 0 && r.Selected() {
		return nil, syscall.EINVAL
	}
	p, e = s.resolve(p, true)
	if e != nil {
		return nil, e
	}
	info, e := s.root.Stat(p)
	exists := e == nil
	if e != nil && !errors.Is(e, os.ErrNotExist) {
		return nil, e
	}
	writing := flags&(os.O_WRONLY|os.O_RDWR) != 0
	if !exists && r.Version != "" {
		return nil, syscall.ESTALE
	}
	if r.Boundary != "" {
		b, _, err := s.check(p, r.Version)
		if err != nil {
			return nil, err
		}
		values, err := jsonvalue.Parse(b)
		if err != nil {
			return nil, syscall.EIO
		}
		if _, err := r.ResolveSteps(len(values)); err != nil {
			return nil, err
		}
	}
	if r.Append && !writing {
		if r.Version != "" {
			if _, _, e = s.check(p, r.Version); e != nil {
				return nil, e
			}
		}
		return nil, syscall.ENOENT
	}
	if exists && flags&os.O_EXCL != 0 && flags&os.O_CREATE != 0 {
		return nil, syscall.EEXIST
	}
	if !exists && (!writing || flags&os.O_CREATE == 0) {
		return nil, syscall.ENOENT
	}
	if exists && writing {
		if e = writable(info); e != nil {
			return nil, e
		}
	}
	s.epochs[p] = s.epochs[p]
	h := &Handle{s: s, p: p, r: r, flags: flags, mode: mode, dirMode: dirMode, epoch: s.epochs[p], existed: exists}
	if exists {
		if r.Version != "" {
			if _, _, e = s.check(p, r.Version); e != nil {
				return nil, e
			}
		}
		if !writing || flags&os.O_TRUNC == 0 {
			h.snapshot, e = s.read(name)
			if e != nil {
				if !writing || !errors.Is(e, syscall.ENOENT) {
					return nil, e
				}
			}
			if writing && flags&os.O_APPEND == 0 {
				h.buffer = append([]byte{}, h.snapshot...)
			}
		}
	}
	h.dirty = writing && (flags&os.O_TRUNC != 0 || !exists)
	h.sequential = flags&(os.O_TRUNC|os.O_APPEND) != 0 || !exists
	return h, nil
}
func (h *Handle) ReadAt(b []byte, off int64) (int, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return 0, syscall.EBADF
	}
	if h.flags&os.O_WRONLY != 0 {
		return 0, syscall.EBADF
	}
	if h.r.Append {
		return 0, syscall.ENOENT
	}
	if off < 0 {
		return 0, syscall.EINVAL
	}
	data := h.snapshot
	if h.flags&os.O_RDWR != 0 && h.dirty {
		data = h.buffer
	}
	if off >= int64(len(data)) {
		return 0, nil
	}
	return copy(b, data[off:]), nil
}
func (h *Handle) Size() int64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.dirty {
		return int64(len(h.buffer))
	}
	return int64(len(h.snapshot))
}
func (h *Handle) WriteAt(b []byte, off int64) (int, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed || h.flags&(os.O_WRONLY|os.O_RDWR) == 0 {
		return 0, syscall.EBADF
	}
	if h.flags&os.O_APPEND != 0 {
		off = int64(len(h.buffer))
	}
	if off < 0 {
		return 0, syscall.EINVAL
	}
	if off > h.s.opts.MaxBytes-int64(len(b)) {
		h.writeErr = fmt.Errorf("%w: staged input exceeds %d bytes", syscall.EFBIG, h.s.opts.MaxBytes)
		return 0, h.writeErr
	}
	if off != int64(len(h.buffer)) {
		h.sequential = false
	}
	end := int(off) + len(b)
	if end > len(h.buffer) {
		h.buffer = append(h.buffer, make([]byte, end-len(h.buffer))...)
	}
	copy(h.buffer[off:], b)
	h.dirty = true
	if h.sequential {
		if e := jsonvalue.Prefix(h.buffer); e != nil {
			// Retain rejected staging so close cannot commit an earlier valid prefix.
			// The caller may explicitly correct it with truncate/overwrite and retry.
			h.writeErr = fmt.Errorf("%w: invalid JSON input: %v; strings must be double-quoted", syscall.EINVAL, e)
			return 0, h.writeErr
		}
	}
	h.writeErr = nil
	return len(b), nil
}
func (h *Handle) Truncate(size uint64) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed || h.flags&(os.O_WRONLY|os.O_RDWR) == 0 {
		return syscall.EBADF
	}
	if size > uint64(h.s.opts.MaxBytes) {
		return syscall.EFBIG
	}
	if int(size) > len(h.buffer) {
		h.buffer = append(h.buffer, make([]byte, int(size)-len(h.buffer))...)
	} else {
		h.buffer = h.buffer[:size]
	}
	h.dirty = true
	h.writeErr = nil
	if size == 0 {
		h.sequential = true
	} else {
		h.sequential = false
	}
	return nil
}
func (h *Handle) Commit() error { h.mu.Lock(); defer h.mu.Unlock(); return h.commit() }
func (h *Handle) commit() error {
	if h.closed {
		return syscall.EBADF
	}
	if h.writeErr != nil {
		return h.writeErr
	}
	if !h.dirty {
		return nil
	}
	values, e := jsonvalue.Parse(h.buffer)
	if e != nil {
		return fmt.Errorf("%w: invalid or incomplete JSON input: %v", syscall.EINVAL, e)
	}
	if h.r.Selected() && len(values) != 1 {
		return fmt.Errorf("%w: selector writes require exactly one JSON value; received %d", syscall.EINVAL, len(values))
	}
	s := h.s
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fault != nil {
		return syscall.EIO
	}
	if h.existed && s.epochs[h.p] != h.epoch {
		return syscall.ESTALE
	}
	_, e = s.root.Stat(h.p)
	exists := e == nil
	if e != nil && !errors.Is(e, os.ErrNotExist) {
		return e
	}
	if h.existed && !exists {
		return syscall.ESTALE
	}
	if !exists && h.r.Version != "" {
		return syscall.ESTALE
	}
	var current []any
	if exists && (h.r.Version != "" || h.r.Selected() || h.flags&os.O_APPEND != 0) {
		b, _, e := s.check(h.p, h.r.Version)
		if e != nil {
			return e
		}
		if h.r.Selected() || h.flags&os.O_APPEND != 0 {
			current, e = jsonvalue.Parse(b)
			if e != nil {
				return syscall.EIO
			}
		}
	}
	steps, e := h.r.ResolveSteps(len(current))
	if e != nil {
		return e
	}
	result := values
	if h.r.Append {
		// The store mutex covers count resolution and persistence.
		result = append(current, values[0])
	} else if h.r.Selected() {
		budget := s.opts.Padding
		v, e := replace(current, steps, values[0], &budget)
		if e != nil {
			return e
		}
		result = v.([]any)
	} else if h.flags&os.O_APPEND != 0 {
		result = append(current, values...)
	}
	b, v := versioned(result)
	if e = s.persist(h.p, b, h.mode, h.dirMode); e != nil {
		if errors.Is(e, ErrDeclaredSecret) {
			return syscall.EACCES
		}
		return e
	}
	h.snapshot = b
	if h.r.Append {
		h.snapshot = nil
	} else if h.r.Selected() {
		selected, err := selectValue(result, steps)
		if err != nil {
			return err
		}
		h.snapshot = append(append(jsonvalue.Canonical(selected), '\n'), metadata(v)...)
	}
	h.dirty = false
	h.existed = true
	h.epoch = s.epochs[h.p]
	if h.r.Version != "" {
		h.r.Version = v
	}
	if h.flags&os.O_APPEND != 0 {
		h.buffer = nil
	}
	return nil
}

// Release discards staging; errors must already have been reported by Flush/Commit.
func (h *Handle) Release() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closed = true
	h.buffer = nil
	h.snapshot = nil
}
func (s *Store) Write(name string, b []byte, appendMode bool) error {
	flags := os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	if appendMode {
		flags = os.O_WRONLY | os.O_CREATE | os.O_APPEND
	}
	h, e := s.Open(name, flags, 0666, 0777)
	if e != nil {
		return e
	}
	defer h.Release()
	if _, e = h.WriteAt(b, 0); e != nil {
		return e
	}
	return h.Commit()
}

// EmptyStaging reports whether a flush would publish only a pending truncation/create.
func (h *Handle) EmptyStaging() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.dirty && h.writeErr == nil && len(h.buffer) == 0
}
