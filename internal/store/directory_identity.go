// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package store

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

// Directory identity follows the backing object, not its pathname or mutable
// ctime. Birth time distinguishes an inode recycled after deletion. Unsupported
// backing filesystems refuse rather than silently alias a replacement object.
func directoryIdentity(st unix.Statx_t) (uint64, uint64, error) {
	if st.Mask&(unix.STATX_INO|unix.STATX_BTIME) != unix.STATX_INO|unix.STATX_BTIME || st.Btime.Nsec >= 1000000000 {
		return 0, 0, syscall.EOPNOTSUPP
	}
	var wire [40]byte
	for i, v := range []uint64{uint64(st.Dev_major), uint64(st.Dev_minor), st.Ino, uint64(st.Btime.Sec), uint64(st.Btime.Nsec)} {
		binary.LittleEndian.PutUint64(wire[i*8:], v)
	}
	sum := sha256.Sum256(append([]byte("sassaby-directory-identity/v1\n"), wire[:]...))
	// Keep directory identities below the automatically allocated virtual-file
	// range (2^63), and exclude go-fuse's reserved inode numbers zero and one.
	ino := binary.LittleEndian.Uint64(sum[:8]) & ((uint64(1) << 63) - 1)
	if ino < 2 {
		ino += 2
	}
	gen := binary.LittleEndian.Uint64(sum[8:16])
	if gen == 0 {
		gen = 1
	}
	return ino, gen, nil
}

func (s *Store) directoryAttr(name string) (Attr, error) {
	f, err := s.root.OpenFile(name, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return Attr{}, err
	}
	info, err := f.Stat()
	var st unix.Statx_t
	if err == nil {
		err = unix.Statx(int(f.Fd()), "", unix.AT_EMPTY_PATH|unix.AT_SYMLINK_NOFOLLOW, unix.STATX_INO|unix.STATX_BTIME, &st)
	}
	err = errors.Join(err, f.Close())
	if err != nil {
		return Attr{}, err
	}
	ino, gen, err := directoryIdentity(st)
	if err != nil {
		return Attr{}, err
	}
	a := attr(info)
	a.DirectoryIno, a.DirectoryGen = ino, gen
	return a, nil
}
