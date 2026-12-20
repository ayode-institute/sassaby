// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package store

import (
	"encoding/json"
	"errors"
	"syscall"

	"github.com/ayode-institute/sassaby/internal/jsonvalue"
	"github.com/ayode-institute/sassaby/internal/predicate"
)

// resolveTable resolves a whole-table name for a predicate operation. Selectors,
// append helpers and an embedded version token are refused: the caller supplies
// the version separately and the operation always applies to the whole table.
func (s *Store) resolveTable(name string) (string, error) {
	p, r, e := split(name)
	if e != nil {
		return "", e
	}
	if r.Selected() || r.Position || r.Boundary != "" || r.Version != "" {
		return "", syscall.EINVAL
	}
	return s.resolve(p, true)
}

// SelectWhere returns the canonical JSON records that satisfy p, together with
// the version of the snapshot they came from. The read is one open of the table,
// so the records and the version describe the same generation.
func (s *Store) SelectWhere(name string, p predicate.Predicate) ([]json.RawMessage, string, error) {
	path, e := s.resolveTable(name)
	if e != nil {
		return nil, "", e
	}
	data, meta, e := s.readTable(path)
	if e != nil {
		return nil, "", e
	}
	values, e := jsonvalue.Parse(data)
	if e != nil {
		return nil, "", syscall.EIO
	}
	var records []json.RawMessage
	for _, value := range values {
		if p.Match(value) {
			records = append(records, jsonvalue.Canonical(value))
		}
	}
	return records, meta.Version, nil
}

// DeleteWhere removes the records that satisfy p and returns exactly those
// records and the new table version. The read, predicate evaluation and commit
// happen under the table mutation lock, so a concurrent append cannot slip
// between them. ifVersion, when non-empty, requires the table to still be the
// snapshot the caller selected; otherwise the operation returns ESTALE and
// changes nothing.
func (s *Store) DeleteWhere(name string, p predicate.Predicate, ifVersion string) ([]json.RawMessage, string, error) {
	path, e := s.resolveTable(name)
	if e != nil {
		return nil, "", e
	}
	s.ns.RLock()
	defer s.ns.RUnlock()
	unlock := s.lockTables(path)
	defer unlock()
	if e := s.poisoned(); e != nil {
		return nil, "", syscall.EIO
	}
	data, meta, e := s.readTable(path)
	if e != nil {
		if ifVersion != "" && errors.Is(e, syscall.ENOENT) {
			return nil, "", syscall.ESTALE
		}
		return nil, "", e
	}
	if ifVersion != "" && ifVersion != meta.Version {
		return nil, "", syscall.ESTALE
	}
	values, e := jsonvalue.Parse(data)
	if e != nil {
		return nil, "", syscall.EIO
	}
	kept := make([]any, 0, len(values))
	var deleted []json.RawMessage
	for _, value := range values {
		if p.Match(value) {
			deleted = append(deleted, jsonvalue.Canonical(value))
			continue
		}
		kept = append(kept, value)
	}
	if len(deleted) == 0 {
		return nil, meta.Version, nil
	}
	result := jsonvalue.Lines(kept)
	next := metaFor(result)
	if s.testFilterHook != nil {
		s.testFilterHook()
	}
	if e := s.persist(path, result, next, 0666, 0777); e != nil {
		if errors.Is(e, ErrDeclaredSecret) {
			return nil, "", syscall.EACCES
		}
		return nil, "", e
	}
	return deleted, next.Version, nil
}
