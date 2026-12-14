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
	"github.com/ayode-institute/sassaby/internal/reference"
	"github.com/ayode-institute/sassaby/internal/tablemeta"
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
	// buffer holds staged input. For a whole-file write it is the replacement
	// content; for an append it is the delta to publish at commit.
	buffer []byte
	// snapshot holds what a reader sees. For a whole table it is the data only,
	// because the metadata record is synthesized from version and readable past
	// the reported size; for a selected reference it is the rendered value and
	// its record.
	snapshot []byte
	// version is the recorded version this handle serves and checks against.
	version string
	// size is the table's data length, which is what stat reports.
	size       int64
	whole      bool
	sequential bool
	writeErr   error
}

func (s *Store) Open(name string, flags int, mode, dirMode os.FileMode) (*Handle, error) {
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
		// A boundary selector needs a nonempty table, which the recorded count
		// answers without parsing it.
		meta, e := s.check(p, r.Version)
		if e != nil {
			return nil, e
		}
		if meta.Count == 0 {
			return nil, syscall.ENOENT
		}
	}
	if r.Append && !writing {
		if r.Version != "" {
			if _, e = s.check(p, r.Version); e != nil {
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
	h := &Handle{s: s, p: p, r: r, flags: flags, mode: mode, dirMode: dirMode, epoch: s.epoch(p), existed: exists, whole: !r.Selected()}
	if exists {
		// One open yields the recorded state and, for a readable handle, the
		// bytes it describes, so a version and its content always come from the
		// same generation.
		var meta tablemeta.Meta
		switch {
		case writing && flags&os.O_TRUNC != 0:
			_, meta, e = s.tableState(p)
		case h.whole && flags&os.O_WRONLY != 0:
			// A write-only append handle never reads the table.
			_, meta, e = s.tableState(p)
		case h.whole:
			var data []byte
			data, meta, e = s.readTable(p)
			if e == nil {
				h.snapshot = data
			}
		default:
			// A selected reference renders one value; the whole-table path
			// deliberately does not, so a table's reported size stays its data.
			h.snapshot, meta, e = s.read(name)
		}
		if e != nil {
			return nil, e
		}
		if r.Version != "" && r.Version != meta.Version {
			return nil, syscall.ESTALE
		}
		h.version, h.size = meta.Version, meta.Length
		if !h.whole && h.snapshot != nil {
			h.size = int64(len(h.snapshot))
		}
	}
	if writing && flags&os.O_TRUNC != 0 {
		h.size = 0
		// Truncation discards the recorded version: the staged content replaces it.
		h.version = ""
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
	n := 0
	if off < int64(len(data)) {
		n = copy(b, data[off:])
	}
	if h.whole && h.version != "" && n < len(b) {
		// The metadata record follows the data and is readable past the
		// reported size, carrying the version this handle serves.
		trailer := metadata(h.version)
		at := off + int64(n) - int64(len(data))
		if at >= 0 && at < int64(len(trailer)) {
			n += copy(b[n:], trailer[at:])
		}
	}
	return n, nil
}
func (h *Handle) Size() int64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.whole && h.version != "" {
		// A whole table reads as data plus the system metadata record.
		return h.size + int64(len(metadata(h.version)))
	}
	return h.size
}
func (h *Handle) WriteAt(b []byte, off int64) (int, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed || h.flags&(os.O_WRONLY|os.O_RDWR) == 0 {
		return 0, syscall.EBADF
	}
	appending := h.r.Append || h.flags&os.O_APPEND != 0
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
	if !appending {
		// An append stages only the delta; the table's size changes at commit.
		h.size = int64(len(h.buffer))
	}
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
	if !h.r.Append && h.flags&os.O_APPEND == 0 {
		h.size = int64(size)
	}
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
	// A commit is a read-modify-write of one table: it excludes mutations of
	// that table, and namespace operations that could rename it, but nothing
	// else.
	s.ns.RLock()
	defer s.ns.RUnlock()
	unlock := s.lockTables(h.p)
	defer unlock()
	if s.poisoned() != nil {
		return syscall.EIO
	}
	if h.existed && s.epoch(h.p) != h.epoch {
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
	var data []byte
	var meta tablemeta.Meta
	// Only a commit that needs the current content reads it. A plain whole-file
	// replacement does not: it is about to replace everything, so reading the
	// table first would add a full read to a write-only path.
	needData := h.r.Version != "" || h.r.Selected() || h.r.Append || h.flags&os.O_APPEND != 0
	if exists && needData {
		if data, meta, e = s.readTable(h.p); e != nil {
			return e
		}
	}
	if h.r.Version != "" {
		if !exists {
			return syscall.ESTALE
		}
		if h.r.Version != meta.Version {
			return syscall.ESTALE
		}
	}
	var result []byte
	var steps []reference.Step
	var replaced any
	switch {
	case h.r.Append:
		// One canonical record at the current end; the store mutex covers
		// resolution and persistence.
		result = append(result, data...)
		result = append(result, jsonvalue.Canonical(values[0])...)
		result = append(result, '\n')
	case h.flags&os.O_APPEND != 0:
		result = append(result, data...)
		for _, v := range values {
			result = append(result, jsonvalue.Canonical(v)...)
			result = append(result, '\n')
		}
	case h.r.Selected():
		current, e := jsonvalue.Parse(data)
		if e != nil {
			return syscall.EIO
		}
		steps, e = h.r.ResolveSteps(len(current))
		if e != nil {
			return e
		}
		budget := s.opts.Padding
		v, e := replace(current, steps, values[0], &budget)
		if e != nil {
			return e
		}
		replaced = v
		result = jsonvalue.Lines(v.([]any))
	default:
		result = jsonvalue.Lines(values)
	}
	if needData && exists && bytes.Equal(result, data) {
		// A commit that changes nothing must not publish a new version. This is
		// only decidable when the current content was read above.
		if appending := h.r.Append || h.flags&os.O_APPEND != 0; appending {
			h.buffer = nil
		}
		h.dirty = false
		return nil
	}
	next := metaFor(result)
	if s.testPersistHook != nil {
		s.testPersistHook()
	}
	if e = s.persist(h.p, result, next, h.mode, h.dirMode); e != nil {
		if errors.Is(e, ErrDeclaredSecret) {
			return syscall.EACCES
		}
		return e
	}
	h.version, h.size = next.Version, next.Length
	h.dirty = false
	h.existed = true
	h.epoch = s.epoch(h.p)
	if h.r.Version != "" {
		h.r.Version = next.Version
	}
	if h.r.Append || h.flags&os.O_APPEND != 0 {
		h.buffer = nil
	}
	switch {
	case h.whole:
		h.snapshot = result
	case replaced != nil:
		selected, e := selectValue(replaced, steps)
		if e != nil {
			return e
		}
		h.snapshot = append(append(jsonvalue.Canonical(selected), '\n'), metadata(next.Version)...)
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
