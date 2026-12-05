// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package redact

import "fmt"

// A set is built from the values a caller resolved itself; it answers both the
// enforcement question (Find) and the rewriting one (Replace). Values shorter
// than MinLength are ignored, so a short label cannot mangle innocent text.
func ExampleNew() {
	set := New(map[string]string{
		"GH_TOKEN": "ghp_examplevalue123456",
		"SHORT":    "abc",
	})

	placeholder, found := set.Find([]byte("export GH_TOKEN=ghp_examplevalue123456"))
	fmt.Println(placeholder, found)
	fmt.Println(set.Replace("export GH_TOKEN=ghp_examplevalue123456"))
	fmt.Println(set.Replace("abc is not redacted"))
	// Output:
	// [REDACTED:GH_TOKEN] true
	// export GH_TOKEN=[REDACTED:GH_TOKEN]
	// abc is not redacted
}
