// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package mount

import (
	"context"
	"fmt"
	"log"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/hanwen/go-fuse/v2/fuse"
)

// rejectionBucket tracks one rendered error line within a UTC minute bucket.
type rejectionBucket struct {
	minute time.Time
	count  int
	timer  *time.Timer
}

// rejectionLog writes rejected-operation diagnostics to the mount's logger and
// aggregates identical lines within the same UTC minute. The first occurrence
// is logged immediately; when the minute closes, a repeated error is summarised
// once with its "(x N)" count so a busy mount cannot flood stderr with
// duplicates.
type rejectionLog struct {
	mu      sync.Mutex
	logger  *log.Logger
	now     func() time.Time
	after   func(time.Duration, func()) *time.Timer
	entries map[string]*rejectionBucket
}

func newRejectionLog(logger *log.Logger) *rejectionLog {
	return &rejectionLog{
		logger:  logger,
		now:     time.Now,
		after:   func(delay time.Duration, fn func()) *time.Timer { return time.AfterFunc(delay, fn) },
		entries: map[string]*rejectionBucket{},
	}
}

func (r *rejectionLog) record(message string) {
	r.recordAt(r.now(), message)
}

func (r *rejectionLog) recordAt(now time.Time, message string) {
	minute := now.UTC().Truncate(time.Minute)
	r.mu.Lock()
	defer r.mu.Unlock()

	// Flush stale buckets before looking up this message so a new minute always
	// starts from a clean count even when no timer callback has run yet.
	for key, bucket := range r.entries {
		if bucket.minute.Before(minute) {
			r.finishLocked(key, bucket)
		}
	}

	bucket, ok := r.entries[message]
	if !ok || !bucket.minute.Equal(minute) {
		r.entries[message] = &rejectionBucket{minute: minute, count: 1}
		r.logger.Printf("%s", message)
		return
	}
	bucket.count++
	if bucket.count == 2 && bucket.timer == nil {
		delay := minute.Add(time.Minute).Sub(now)
		if delay < 0 {
			delay = 0
		}
		bucket.timer = r.after(delay, func() { r.flushMinute(minute) })
	}
}

// flushMinute closes every bucket belonging to minute.
func (r *rejectionLog) flushMinute(minute time.Time) {
	minute = minute.UTC().Truncate(time.Minute)
	r.mu.Lock()
	defer r.mu.Unlock()
	for key, bucket := range r.entries {
		if bucket.minute.Equal(minute) {
			r.finishLocked(key, bucket)
		}
	}
}

func (r *rejectionLog) finishLocked(key string, bucket *rejectionBucket) {
	if bucket.timer != nil {
		bucket.timer.Stop()
	}
	if bucket.count > 1 {
		r.logger.Printf("%s (x %d)", key, bucket.count)
	}
	delete(r.entries, key)
}

// Rejections are always logged, not only when FUSE protocol debugging is enabled.
// Do not log write payloads: they may contain private data.
func (n *Node) rejection(ctx context.Context, operation, name string, err error) syscall.Errno {
	if err == nil {
		return 0
	}
	logger := n.Errors
	if logger == nil {
		logger = log.Default()
	}
	pid := uint32(0)
	if caller, ok := fuse.FromContext(ctx); ok {
		pid = caller.Pid
	}
	message := fmt.Sprintf("operation=%s path=%q pid=%d errno=%d error=%q", operation, filepath.Join(n.Mountpoint, name), pid, errno(err), err.Error())
	if n.rejections != nil {
		n.rejections.record(message)
	} else {
		logger.Printf("%s", message)
	}
	return errno(err)
}
func (h *Handle) rejection(ctx context.Context, operation string, err error) syscall.Errno {
	h.errorMu.Lock()
	defer h.errorMu.Unlock()
	if err == nil {
		h.lastError = ""
		return 0
	}
	// A failed write is commonly followed immediately by the same failed flush.
	key := fmt.Sprintf("%d:%s", errno(err), err.Error())
	if key != h.lastError {
		h.n.rejection(ctx, operation, h.n.name(), err)
		h.lastError = key
	}
	return errno(err)
}
