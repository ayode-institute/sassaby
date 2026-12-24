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
	"log"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/hanwen/go-fuse/v2/fs"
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

func TestRejectionLogAggregatesRepeatedErrorsWithinMinute(t *testing.T) {
	var output bytes.Buffer
	now := time.Date(2026, 12, 24, 12, 0, 5, 0, time.UTC)
	rl := newRejectionLog(log.New(&output, "", 0))
	rl.now = func() time.Time { return now }
	rl.after = func(time.Duration, func()) *time.Timer { return nil }
	message := `operation=fsync path="/mnt/sassaby/agentlog-fleet/_leases/@state=abc" pid=7 errno=116 error="stale file handle"`

	rl.record(message)
	if lines := strings.Count(output.String(), "\n"); lines != 1 {
		t.Fatalf("first occurrence lines = %d, want 1: %q", lines, output.String())
	}
	rl.record(message)
	rl.record(message)
	if lines := strings.Count(output.String(), "\n"); lines != 1 {
		t.Fatalf("repeats logged immediately lines = %d, want 1 before minute close: %q", lines, output.String())
	}
	rl.flushMinute(now)
	got := output.String()
	if lines := strings.Count(got, "\n"); lines != 2 {
		t.Fatalf("lines after minute close = %d, want 2: %q", lines, got)
	}
	if !strings.Contains(got, "(x 3)") {
		t.Fatalf("aggregated line missing (x 3): %q", got)
	}
}

func TestRejectionLogResetsEachMinuteAndKeepsDistinctErrors(t *testing.T) {
	var output bytes.Buffer
	now := time.Date(2026, 12, 24, 12, 0, 5, 0, time.UTC)
	rl := newRejectionLog(log.New(&output, "", 0))
	rl.now = func() time.Time { return now }
	rl.after = func(time.Duration, func()) *time.Timer { return nil }
	first := `operation=fsync path="/mnt/sassaby/a" pid=1 errno=116 error="stale file handle"`
	second := `operation=fsync path="/mnt/sassaby/b" pid=2 errno=116 error="stale file handle"`

	rl.record(first)
	rl.record(first)
	rl.record(second)
	rl.flushMinute(now)
	got := output.String()
	if strings.Count(got, "\n") != 3 || strings.Count(got, "(x 2)") != 1 {
		t.Fatalf("first minute = %q, want 3 lines with one (x 2)", got)
	}
	if !strings.Contains(got, second) || strings.Contains(got, second+" (x") {
		t.Fatalf("distinct error was merged or marked repeated: %q", got)
	}

	now = now.Add(time.Minute)
	rl.record(first)
	got = output.String()
	if strings.Count(got, "\n") != 4 || strings.Contains(got[strings.LastIndex(got, first):], "(x 2)") {
		t.Fatalf("new minute did not reset the count: %q", got)
	}
	rl.record(first)
	rl.flushMinute(now)
	if !strings.Contains(output.String(), "(x 2)") {
		t.Fatalf("new minute did not aggregate its own repeats: %q", output.String())
	}
}

func TestRejectionLogConcurrentIdenticalErrors(t *testing.T) {
	var output bytes.Buffer
	now := time.Date(2026, 12, 24, 12, 0, 5, 0, time.UTC)
	rl := newRejectionLog(log.New(&output, "", 0))
	rl.now = func() time.Time { return now }
	rl.after = func(time.Duration, func()) *time.Timer { return nil }
	message := `operation=fsync path="/mnt/sassaby/a" pid=1 errno=116 error="stale file handle"`

	const n = 32
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rl.record(message)
		}()
	}
	wg.Wait()
	rl.flushMinute(now)
	got := output.String()
	if strings.Count(got, "\n") != 2 || !strings.Contains(got, "(x 32)") {
		t.Fatalf("concurrent aggregation = %q, want first line plus (x 32)", got)
	}
}

func TestNodeRejectionUsesSharedMinuteAggregator(t *testing.T) {
	var output bytes.Buffer
	now := time.Date(2026, 12, 24, 12, 0, 5, 0, time.UTC)
	logger := log.New(&output, "", 0)
	rl := newRejectionLog(logger)
	rl.now = func() time.Time { return now }
	rl.after = func(time.Duration, func()) *time.Timer { return nil }
	node := &Node{Mountpoint: "/mnt/sassaby", Errors: logger, rejections: rl}
	err := fmt.Errorf("%w: stale file handle", syscall.ESTALE)

	node.rejection(context.Background(), "fsync", "a", err)
	node.rejection(context.Background(), "fsync", "a", err)
	rl.flushMinute(now)
	got := output.String()
	if strings.Count(got, "\n") != 2 || !strings.Contains(got, "(x 2)") {
		t.Fatalf("node rejection aggregation = %q, want first line plus (x 2)", got)
	}
}
