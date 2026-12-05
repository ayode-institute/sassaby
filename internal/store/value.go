// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package store

import (
	"github.com/ayode-institute/sassaby/internal/reference"
	"syscall"
)

func selectValue(v any, steps []reference.Step) (any, error) {
	for _, s := range steps {
		if s.IsIndex {
			a, ok := v.([]any)
			if !ok || s.Index >= uint64(len(a)) {
				return nil, syscall.ENOENT
			}
			v = a[s.Index]
		} else {
			m, ok := v.(map[string]any)
			if !ok {
				return nil, syscall.ENOENT
			}
			var exists bool
			v, exists = m[s.Key]
			if !exists {
				return nil, syscall.ENOENT
			}
		}
	}
	return v, nil
}
func replace(v any, steps []reference.Step, value any, budget *uint64) (any, error) {
	if len(steps) == 0 {
		return value, nil
	}
	s := steps[0]
	if s.IsIndex {
		a, _ := v.([]any)
		if s.Index >= uint64(len(a)) {
			gap := s.Index - uint64(len(a))
			if gap > *budget || s.Index >= uint64(int(^uint(0)>>1)) {
				return nil, syscall.EFBIG
			}
			*budget -= gap
			a = append(a, make([]any, int(gap)+1)...)
		}
		x, e := replace(a[s.Index], steps[1:], value, budget)
		if e != nil {
			return nil, e
		}
		a[s.Index] = x
		return a, nil
	}
	m, _ := v.(map[string]any)
	if m == nil {
		m = map[string]any{}
	}
	x, e := replace(m[s.Key], steps[1:], value, budget)
	if e != nil {
		return nil, e
	}
	m[s.Key] = x
	return m, nil
}
func removeValue(v any, steps []reference.Step) (any, error) {
	if len(steps) == 0 {
		return nil, syscall.EINVAL
	}
	s := steps[0]
	if s.IsIndex {
		a, ok := v.([]any)
		if !ok || s.Index >= uint64(len(a)) {
			return nil, syscall.ENOENT
		}
		if len(steps) == 1 {
			return append(a[:s.Index], a[s.Index+1:]...), nil
		}
		x, e := removeValue(a[s.Index], steps[1:])
		if e != nil {
			return nil, e
		}
		a[s.Index] = x
		return a, nil
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, syscall.ENOENT
	}
	x, ok := m[s.Key]
	if !ok {
		return nil, syscall.ENOENT
	}
	if len(steps) == 1 {
		delete(m, s.Key)
		return m, nil
	}
	x, e := removeValue(x, steps[1:])
	if e != nil {
		return nil, e
	}
	m[s.Key] = x
	return m, nil
}
