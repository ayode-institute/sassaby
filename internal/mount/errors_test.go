// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package mount

import (
	"bytes"
	"context"
	"fmt"
	"github.com/hanwen/go-fuse/v2/fs"
	"log"
	"strings"
	"syscall"
	"testing"
)

func TestRejectionDiagnostics(t *testing.T) {
	var output bytes.Buffer
	h := &Handle{n: &Node{Mountpoint: "/mnt/sassaby", Errors: log.New(&output, "", 0)}}
	fs.NewNodeFS(h.n, &fs.Options{})
	err := fmt.Errorf("%w: invalid JSON input", syscall.EINVAL)
	if got := h.rejection(context.Background(), "write", err); got != syscall.EINVAL {
		t.Fatal(got)
	}
	h.rejection(context.Background(), "flush", err)
	text := output.String()
	for _, field := range []string{"operation=write", "path=", "pid=", "errno=22", "invalid JSON input"} {
		if !strings.Contains(text, field) {
			t.Fatalf("missing %q in %s", field, text)
		}
	}
	if strings.Count(text, "\n") != 1 {
		t.Fatal("duplicate rejection", text)
	}
}
