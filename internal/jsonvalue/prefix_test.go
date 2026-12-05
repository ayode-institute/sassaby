// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package jsonvalue

import "testing"

func TestValidPrefixes(t *testing.T) {
	for _, input := range []string{
		"\xef\xbb\xbf" + "{\"name\":\"julia\"}\n",
		"null\ntrue\nfalse\n1.25e-30\n",
		`{"nested":[null,{"name":"é😀","escape":"\uD83D\uDE00\n"}]}`,
	} {
		for i := 0; i <= len(input); i++ {
			if err := Prefix([]byte(input[:i])); err != nil {
				t.Fatalf("prefix %q: %v", input[:i], err)
			}
		}
	}
}
func TestInvalidPrefixes(t *testing.T) {
	for _, input := range []string{"julia\n", "null\njulia", `{"a":?}`, `{"a":1,"a":2}`, `{"_private":1}`} {
		if err := Prefix([]byte(input)); err == nil {
			t.Fatalf("accepted %q", input)
		}
	}
}
