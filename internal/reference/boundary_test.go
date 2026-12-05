// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package reference

import (
	"errors"
	"syscall"
	"testing"
)

func TestBoundaryReferences(t *testing.T) {
	for _, boundary := range []string{"_first", "_last"} {
		for _, form := range []string{"." + boundary, "[" + boundary + "]"} {
			for _, version := range []string{"", "=abc123"} {
				r, err := Parse("@table" + form + version)
				if err != nil || r.Boundary != boundary || r.Position != (form[0] == '.') || !r.Selected() {
					t.Fatalf("%s%s: %+v %v", form, version, r, err)
				}
				steps, err := r.ResolveSteps(3)
				want := uint64(0)
				if boundary == "_last" {
					want = 2
				}
				if err != nil || steps[0].Index != want || r.Steps[0].Index != 0 {
					t.Fatalf("resolve: %v %v; reference changed: %+v", steps, err, r)
				}
				if _, err := r.ResolveSteps(0); !errors.Is(err, syscall.ENOENT) {
					t.Fatal(err)
				}
			}
		}
		for _, suffix := range []string{".dataValue", ".DataValue", ".DATA_2", "[0].name", `["full name"]`, ".dataValue=abc123"} {
			if _, err := Parse("@table[" + boundary + "]" + suffix); err != nil {
				t.Fatal(suffix, err)
			}
		}
	}
	for _, name := range []string{
		"@table._first.dataValue", "@table._last[0]", "@table._firsts", "@table[_lasts]",
		"@table[0]._first", "@table[0][_last]", "@table[_last][_first]", "@table[_first]._last",
		"@table[_last].1field", "@table[_last]._private", `@table["_last"]`, "@table._last=",
	} {
		if _, err := Parse(name); !errors.Is(err, syscall.EINVAL) {
			t.Fatal(name, err)
		}
	}
}
