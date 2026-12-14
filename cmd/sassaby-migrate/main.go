// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

// Command sassaby-migrate converts a Sassaby backing tree to the table
// metadata attribute format in a single pass.
//
// The conversion removes the trailing system metadata record from every JSONL
// table and records the table's version, committed byte length and record count
// in the extended attribute named by tablemeta.Attr. Existing versions are
// preserved: the attribute value is byte-identical to the version the metadata
// record carried, so a client holding a version can still use it as a
// precondition after the conversion. Sassaby no longer reads the metadata
// record, so a converted tree cannot be served by an older build and an
// unconverted tree cannot be served by the new one.
package main

import (
	"errors"
	"flag"
	"fmt"
	"github.com/ayode-institute/sassaby/internal/store"
	"io"
	"os"
)

func main() {
	code, e := run(os.Args[1:], os.Stdout, os.Stderr)
	if e != nil {
		fmt.Fprintln(os.Stderr, "sassaby-migrate:", e)
		os.Exit(2)
	}
	os.Exit(code)
}

func run(args []string, stdout, stderr io.Writer) (int, error) {
	f := flag.NewFlagSet("sassaby-migrate", flag.ContinueOnError)
	f.SetOutput(stderr)
	apply := f.Bool("apply", false, "write the conversion; without it the run only reports")
	limit := f.Int64("max-bytes", store.DefaultMaxBytes, "maximum backing file bytes")
	quiet := f.Bool("quiet", false, "report only refusals and the summary")
	f.Usage = func() {
		fmt.Fprint(stderr, usage)
		f.PrintDefaults()
	}
	if e := f.Parse(args); e != nil {
		if errors.Is(e, flag.ErrHelp) {
			return 0, nil
		}
		return 2, e
	}
	if f.NArg() != 1 {
		fmt.Fprint(stderr, usage)
		return 2, errors.New("exactly one directory is required")
	}
	if *limit <= 0 {
		return 2, errors.New("--max-bytes must be positive")
	}
	opts := Options{Dir: f.Arg(0), Apply: *apply, MaxBytes: *limit, Quiet: *quiet, Out: stdout}
	sum, e := Run(opts)
	if e != nil {
		return 2, e
	}
	fmt.Fprintf(stdout, "sassaby-migrate: %d migrated, %d already converted, %d refused, %d ignored, %d temporary file(s) removed, %d bytes\n",
		sum.Migrated, sum.Already, sum.Refused, sum.Ignored, sum.Removed, sum.Bytes)
	if !*apply {
		fmt.Fprintln(stdout, "sassaby-migrate: dry run; rerun with --apply to convert the tree")
	}
	if sum.Refused > 0 {
		return 1, nil
	}
	return 0, nil
}

const usage = `Usage: sassaby-migrate [--apply] [--max-bytes N] [--quiet] DIRECTORY

Converts a Sassaby backing tree to the table metadata attribute format. The
trailing system metadata record is removed from every JSONL table and the
table's version, byte length and record count are stored in the
` + `user.sassaby.table` + ` extended attribute. The version of each converted
table is unchanged.

The run takes the store's exclusive lock, so stop any Sassaby instance serving
the tree first. The filesystem must support user extended attributes; a tree
that cannot record the attribute is refused rather than converted.

Without --apply nothing is written. A run that refuses any file exits 1.
`
