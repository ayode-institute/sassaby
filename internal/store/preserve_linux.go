// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package store

import (
	"github.com/ayode-institute/sassaby/internal/tablemeta"
	"golang.org/x/sys/unix"
	"os"
	"strings"
	"sync/atomic"
)

var serial atomic.Uint64

func tempCounter() uint64 { return serial.Add(1) }
func preserve(old, next *os.File, info os.FileInfo) error {
	var st unix.Stat_t
	if e := unix.Fstat(int(old.Fd()), &st); e != nil {
		return e
	}
	if e := next.Chown(int(st.Uid), int(st.Gid)); e != nil {
		return e
	}
	if e := next.Chmod(info.Mode()); e != nil {
		return e
	}
	n, e := unix.Flistxattr(int(old.Fd()), nil)
	if e == unix.ENOTSUP {
		return nil
	}
	if e != nil {
		return e
	}
	names := make([]byte, n)
	n, e = unix.Flistxattr(int(old.Fd()), names)
	if e != nil {
		return e
	}
	for _, name := range strings.Split(string(names[:n]), "\x00") {
		// The version belongs to the replacement, not to the file it replaces,
		// so it is never copied; persist sets it after this copy.
		if name == "" || name == tablemeta.Attr {
			continue
		}
		n, e := unix.Fgetxattr(int(old.Fd()), name, nil)
		if e != nil {
			return e
		}
		v := make([]byte, n)
		n, e = unix.Fgetxattr(int(old.Fd()), name, v)
		if e != nil {
			return e
		}
		if e = unix.Fsetxattr(int(next.Fd()), name, v[:n], 0); e != nil {
			return e
		}
	}
	return nil
}
