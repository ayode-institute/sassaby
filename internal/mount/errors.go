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
	"syscall"

	"github.com/hanwen/go-fuse/v2/fuse"
)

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
	logger.Printf("operation=%s path=%q pid=%d errno=%d error=%q", operation, filepath.Join(n.Mountpoint, name), pid, errno(err), err.Error())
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
