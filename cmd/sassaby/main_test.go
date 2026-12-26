// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package main

import (
	"os"
	"path/filepath"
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
	if e := run([]string{"mount", "--no-fsync"}); e == nil || strings.Contains(e.Error(), "flag provided but not defined") {
		t.Fatalf("--no-fsync was not accepted: %v", e)
	}
}

// The control socket must sit outside both the mount point and the backing
// store; a socket inside either would become a store entry or a mount entry.
func TestControlSocketMustBeOutsideMountAndSource(t *testing.T) {
	base := t.TempDir()
	point := filepath.Join(base, "mount")
	source := filepath.Join(base, "store")
	if err := os.Mkdir(point, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(source, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, socket := range []string{
		filepath.Join(point, "control.sock"),
		filepath.Join(source, "control.sock"),
	} {
		err := run([]string{"mount", point, "--source", source, "--control-socket", socket})
		if err == nil || !strings.Contains(err.Error(), "outside") {
			t.Fatalf("run with socket %s = %v, want an outside refusal", socket, err)
		}
	}
	if err := run([]string{"mount", point, "--source", source, "--control-socket", "relative.sock"}); err == nil || !strings.Contains(err.Error(), "absolute") {
		t.Fatalf("relative socket = %v, want an absolute refusal", err)
	}
}
