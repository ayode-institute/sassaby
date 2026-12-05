// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"github.com/ayode-institute/sassaby/internal/jsonvalue"
	"github.com/ayode-institute/sassaby/internal/reference"
	"github.com/ayode-institute/sassaby/internal/store"
)

// writeCommand provides an explicit, checked commit for scripts. Shell builtins
// are not required to report close-time errors on redirected descriptors.
func writeCommand(args []string, input io.Reader) error {
	f := flag.NewFlagSet("write", flag.ContinueOnError)
	appendMode := f.Bool("append", false, "append JSON values to a whole file")
	limit := f.Int64("max-bytes", store.DefaultMaxBytes, "maximum stdin bytes")
	if e := f.Parse(args); e != nil {
		return e
	}
	if f.NArg() != 1 {
		return fmt.Errorf("usage: sassaby write [--append] [--max-bytes N] PATH < input.json")
	}
	if *limit < 1 || *limit == int64(^uint64(0)>>1) {
		return fmt.Errorf("--max-bytes must be positive and less than MaxInt64")
	}
	name := f.Arg(0)
	r, e := reference.Parse(filepath.Base(name))
	if e != nil {
		return fmt.Errorf("invalid Sassaby file reference %q: %w", name, e)
	}
	if r.ReadOnly() {
		return fmt.Errorf("%w: table metadata helpers are read-only", syscall.EROFS)
	}
	if *appendMode && r.Selected() {
		return fmt.Errorf("%w: append requires a whole-file path", syscall.EINVAL)
	}
	data, e := io.ReadAll(io.LimitReader(input, *limit+1))
	if e != nil {
		return fmt.Errorf("read stdin: %w", e)
	}
	if int64(len(data)) > *limit {
		return fmt.Errorf("%w: input exceeds %d bytes", syscall.EFBIG, *limit)
	}
	values, e := jsonvalue.Parse(data)
	if e != nil {
		return fmt.Errorf("%w: invalid JSON input: %v; strings must be double-quoted (for example, \"julia\")", syscall.EINVAL, e)
	}
	if r.Selected() && len(values) != 1 {
		return fmt.Errorf("%w: selector writes require exactly one JSON value; received %d", syscall.EINVAL, len(values))
	}
	flags := os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	if *appendMode {
		flags = os.O_WRONLY | os.O_CREATE | os.O_APPEND
	}
	target, e := os.OpenFile(name, flags, 0666)
	if e != nil {
		return writeFailure("open", name, e)
	}
	if _, e = target.Write(data); e != nil {
		_ = target.Close()
		return writeFailure("write", name, e)
	}
	if e = target.Sync(); e != nil {
		_ = target.Close()
		return writeFailure("commit", name, e)
	}
	if e = target.Close(); e != nil {
		return writeFailure("close", name, e)
	}
	return nil
}
func writeFailure(operation, name string, err error) error {
	advice := "see the Sassaby daemon's stderr for details"
	if errors.Is(err, syscall.ESTALE) {
		advice = "reread the file and retry with its current fileVersion"
	}
	if errors.Is(err, syscall.EINVAL) {
		advice = "check JSON, selector value count, and reserved object keys"
	}
	return fmt.Errorf("%s %q: %w; %s", operation, name, err, advice)
}
