// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

// Package reference parses Sassaby's synthetic file names.
package reference

import (
	"github.com/ayode-institute/sassaby/internal/jsonvalue"
	"strconv"
	"strings"
	"syscall"
)

type Step struct {
	Key     string
	Index   uint64
	IsIndex bool
}
type Ref struct {
	Base    string
	Steps   []Step
	Version string
	Count   bool
	Append  bool
	// Boundary selects a record at the current edge of the table. Position
	// distinguishes read-only dot helpers from bracket record selectors.
	Boundary string
	Position bool
}

// Selected includes synthetic helpers, which are never whole-file references.
func (r Ref) Selected() bool { return len(r.Steps) > 0 || r.Count || r.Append }

func (r Ref) ReadOnly() bool { return r.Count || r.Position }

// ResolveSteps resolves a boundary against one locked table snapshot without
// changing the reference retained by an open writer.
func (r Ref) ResolveSteps(count int) ([]Step, error) {
	if r.Boundary == "" {
		return r.Steps, nil
	}
	if count == 0 {
		return nil, syscall.ENOENT
	}
	steps := append([]Step(nil), r.Steps...)
	if r.Boundary == "_last" {
		steps[0].Index = uint64(count - 1)
	}
	return steps, nil
}

func Directory(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}
func Parse(s string) (Ref, error) {
	var r Ref
	if !strings.HasPrefix(s, "@") {
		return r, syscall.EINVAL
	}
	i := 1
	for i < len(s) && (s[i] >= 'a' && s[i] <= 'z' || s[i] >= 'A' && s[i] <= 'Z' || s[i] >= '0' && s[i] <= '9' || s[i] == '-') {
		i++
	}
	if i == 1 || s[1] == '-' || s[i-1] == '-' {
		return r, syscall.EINVAL
	}
	r.Base = s[:i]
	for _, helper := range []string{"._count", "[_count]", "._first", "._last", "[_first]", "[_last]"} {
		if strings.HasPrefix(s[i:], helper) {
			i += len(helper)
			composable := helper == "[_first]" || helper == "[_last]"
			if !composable && i < len(s) && s[i] != '=' {
				return r, syscall.EINVAL
			}
			r.Count = helper == "._count"
			r.Append = helper == "[_count]"
			if !r.Count && !r.Append {
				r.Boundary = strings.Trim(helper, ".[]")
				r.Position = !composable
				r.Steps = append(r.Steps, Step{IsIndex: true})
			}
			break
		}
	}
	for i < len(s) {
		switch s[i] {
		case '=':
			if len(r.Steps) > 0 && !r.Steps[0].IsIndex {
				return r, syscall.EINVAL
			}
			r.Version = s[i+1:]
			if r.Version == "" {
				return r, syscall.EINVAL
			}
			for _, c := range r.Version {
				if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
					return r, syscall.EINVAL
				}
			}
			return r, nil
		case '.':
			i++
			start := i
			if i >= len(s) || !letter(s[i]) {
				return r, syscall.EINVAL
			}
			for i < len(s) && (letter(s[i]) || s[i] >= '0' && s[i] <= '9' || s[i] == '_') {
				i++
			}
			r.Steps = append(r.Steps, Step{Key: s[start:i]})
		case '[':
			i++
			if i < len(s) && s[i] == '"' {
				start := i
				i++
				for i < len(s) {
					if s[i] == '\\' {
						i += 2
						continue
					}
					if s[i] == '"' {
						break
					}
					i++
				}
				if i >= len(s) {
					return r, syscall.EINVAL
				}
				key, e := jsonvalue.String(s[start : i+1])
				if e != nil || !jsonvalue.ValidKey(key) {
					return r, syscall.EINVAL
				}
				i++
				if i >= len(s) || s[i] != ']' {
					return r, syscall.EINVAL
				}
				i++
				r.Steps = append(r.Steps, Step{Key: key})
			} else {
				start := i
				neg := i < len(s) && s[i] == '-'
				if neg {
					i++
				}
				digits := i
				for i < len(s) && s[i] >= '0' && s[i] <= '9' {
					i++
				}
				if i == digits || i >= len(s) || s[i] != ']' {
					return r, syscall.EINVAL
				}
				if neg {
					return r, syscall.ENOENT
				}
				n, e := strconv.ParseUint(s[start:i], 10, 64)
				if e != nil {
					return r, syscall.EFBIG
				}
				i++
				r.Steps = append(r.Steps, Step{Index: n, IsIndex: true})
			}
		default:
			return r, syscall.EINVAL
		}
	}
	if len(r.Steps) > 0 && !r.Steps[0].IsIndex {
		return r, syscall.EINVAL
	}
	return r, nil
}

func letter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }
