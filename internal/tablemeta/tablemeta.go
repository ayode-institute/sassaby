// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

// Package tablemeta defines the extended attribute that carries a table's
// committed version, byte length and record count.
//
// The attribute lives on the backing inode rather than in the file's bytes so
// that a single rename publishes content and version together, so that a
// rename moves the version with the table, and so that the JSONL file itself
// stays canonical JSON Lines with no trailing metadata record.
package tablemeta

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"golang.org/x/sys/unix"
	"os"
	"strconv"
	"strings"
)

// Attr is the extended attribute holding a table's metadata.
const Attr = "user.sassaby.table"

// prefix versions the attribute encoding. A future encoding may add fields;
// readers of this version reject any other prefix rather than guess.
const prefix = "v1"

// ErrAbsent reports that the file carries no metadata attribute.
var ErrAbsent = errors.New("table metadata attribute is absent")

// Meta is the committed state of a table. Length is the byte length of the
// committed data and must equal the file size while publication is by
// replacement; it is recorded separately so an out-of-band edit is detectable
// without rereading the content. Count is the number of data records.
type Meta struct {
	Version string
	Length  int64
	Count   int64
}

// Encode renders the attribute value as "v1:VERSION:LENGTH:COUNT".
func (m Meta) Encode() []byte {
	b := make([]byte, 0, 3+1+len(m.Version)+1+20+1+20)
	b = append(b, prefix...)
	b = append(b, ':')
	b = append(b, m.Version...)
	b = append(b, ':')
	b = strconv.AppendInt(b, m.Length, 10)
	b = append(b, ':')
	b = strconv.AppendInt(b, m.Count, 10)
	return b
}

// Decode parses an attribute value, rejecting anything this encoding did not
// produce.
func Decode(b []byte) (Meta, error) {
	fields := strings.Split(string(b), ":")
	if len(fields) != 4 || fields[0] != prefix {
		return Meta{}, fmt.Errorf("malformed %s value", Attr)
	}
	if !ValidVersion(fields[1]) {
		return Meta{}, fmt.Errorf("malformed %s version", Attr)
	}
	length, e := strconv.ParseInt(fields[2], 10, 64)
	if e != nil || length < 0 {
		return Meta{}, fmt.Errorf("malformed %s length", Attr)
	}
	count, e := strconv.ParseInt(fields[3], 10, 64)
	if e != nil || count < 0 {
		return Meta{}, fmt.Errorf("malformed %s count", Attr)
	}
	return Meta{Version: fields[1], Length: length, Count: count}, nil
}

// Get reads the metadata attribute of an open table file.
func Get(f *os.File) (Meta, error) {
	buf := make([]byte, 128)
	n, e := unix.Fgetxattr(int(f.Fd()), Attr, buf)
	if e != nil {
		if errors.Is(e, unix.ENODATA) {
			return Meta{}, ErrAbsent
		}
		return Meta{}, fmt.Errorf("read %s: %w", Attr, e)
	}
	return Decode(buf[:n])
}

// Set writes the metadata attribute of an open table file. It is called on the
// temporary file before the rename that publishes it.
func Set(f *os.File, m Meta) error {
	if !ValidVersion(m.Version) {
		return fmt.Errorf("invalid version for %s", Attr)
	}
	if m.Length < 0 || m.Count < 0 {
		return fmt.Errorf("invalid length or count for %s", Attr)
	}
	if e := unix.Fsetxattr(int(f.Fd()), Attr, m.Encode(), 0); e != nil {
		return fmt.Errorf("write %s: %w", Attr, e)
	}
	return nil
}

// Version is the content token: the SHA-256 of the canonical data bytes.
func Version(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Count is the number of records in canonical data. Every record ends in a
// single LF and canonical serialization never emits a raw LF inside a value.
func Count(data []byte) int64 { return int64(bytes.Count(data, []byte{'\n'})) }

// ValidVersion accepts the 64-character lowercase hexadecimal tokens this
// implementation mints.
func ValidVersion(v string) bool {
	if len(v) != 64 {
		return false
	}
	for _, c := range v {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}
