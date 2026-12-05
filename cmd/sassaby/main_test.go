// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package main

import (
	"strings"
	"testing"
)

func TestArguments(t *testing.T) {
	for _, args := range [][]string{{"mount"}, {"mount", "/tmp/mount"}, {"mount", "--source", "/tmp/source"}, {"mount", "--unknown"}, {"unknown"}} {
		if e := run(args); e == nil {
			t.Fatal(args)
		}
	}
	if e := run([]string{"--help"}); e != nil {
		t.Fatal(e)
	}
	if e := run([]string{"mount", "/tmp/mount", "--source", "/tmp/store", "--max-bytes", "-1"}); e == nil || !strings.Contains(e.Error(), "max-bytes") {
		t.Fatal(e)
	}
}
