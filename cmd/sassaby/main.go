// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

// Command sassaby mounts exact, versioned JSONL storage as a Linux FUSE filesystem.
package main

import (
	"flag"
	"fmt"
	"github.com/ayode-institute/sassaby"
	"github.com/ayode-institute/sassaby/internal/control"
	"github.com/ayode-institute/sassaby/internal/mount"
	"github.com/ayode-institute/sassaby/internal/store"
	"github.com/ayode-institute/sassaby/redact"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
)

func main() {
	if e := run(os.Args[1:]); e != nil {
		fmt.Fprintln(os.Stderr, "sassaby:", e)
		os.Exit(1)
	}
}
func run(args []string) error {
	if len(args) == 1 && args[0] == "--license" {
		fmt.Print(sassaby.LicenseText())
		return nil
	}
	if len(args) == 0 || args[0] == "--help" || args[0] == "help" {
		fmt.Println("Usage: sassaby --license (show project and dependency licenses)\n       sassaby mount MOUNTPOINT --source DIRECTORY [--control-socket PATH] [--max-padding 1048576] [--max-bytes 67108864] [--no-fsync] [--debug]\nRuns in the foreground. Unmount with fusermount3 -u MOUNTPOINT.\n       sassaby write [--append] PATH < input.json (validates input and checks commit errors)\n       sassaby select --socket PATH --where EXPR [--json] PATH\n       sassaby delete --socket PATH --where EXPR [--if-version TOKEN] [--json] PATH\n       sassaby transfer --socket PATH --where EXPR --to LOG [--mkdir] [--if-version TOKEN] [--json] PATH")
		return nil
	}
	switch args[0] {
	case "write":
		return writeCommand(args[1:], os.Stdin)
	case "select":
		return selectCommand(args[1:], os.Stdout, os.Stderr)
	case "delete":
		return deleteCommand(args[1:], os.Stdout, os.Stderr)
	case "transfer":
		return transferCommand(args[1:], os.Stdout, os.Stderr)
	case "mount":
	default:
		return fmt.Errorf("unknown command %q", args[0])
	}
	f := flag.NewFlagSet("mount", flag.ContinueOnError)
	source := f.String("source", "", "required backing directory")
	padding := f.Uint64("max-padding", store.DefaultPadding, "maximum aggregate padding entries per commit")
	limit := f.Int64("max-bytes", store.DefaultMaxBytes, "maximum input/backing file bytes")
	debug := f.Bool("debug", false, "trace FUSE requests")
	noFSync := f.Bool("no-fsync", false, "skip all store fsync calls (process-crash durability only)")
	controlSocket := f.String("control-socket", "", "absolute Unix socket for predicate and transaction control clients")
	var redactEnv, redactPairs stringList
	f.Var(&redactEnv, "redact-env", "environment name whose value must never be persisted (repeatable)")
	f.Var(&redactPairs, "redact-value", "LABEL=VALUE that must never be persisted (repeatable; prefer --redact-env)")
	// Permit the documented positional mount point before flags, or after flags.
	rest := args[1:]
	point := ""
	if len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
		point = rest[0]
		rest = rest[1:]
	}
	if e := f.Parse(rest); e != nil {
		return e
	}
	if point == "" && f.NArg() == 1 {
		point = f.Arg(0)
	} else if f.NArg() != 0 {
		return fmt.Errorf("unexpected arguments")
	}
	if point == "" || *source == "" {
		return fmt.Errorf("mount point and --source are required")
	}
	if *limit < 1024 {
		return fmt.Errorf("--max-bytes must be at least 1024")
	}
	if _, e := os.Stat("/dev/fuse"); e != nil {
		return fmt.Errorf("FUSE device unavailable: %w; run ./install.sh --check and enable /dev/fuse on the host", e)
	}
	sourceAbs, e := filepath.Abs(*source)
	if e != nil {
		return e
	}
	if e = os.MkdirAll(sourceAbs, 0700); e != nil {
		return e
	}
	sourceAbs, e = filepath.EvalSymlinks(sourceAbs)
	if e != nil {
		return e
	}
	point, e = filepath.Abs(point)
	if e != nil {
		return e
	}
	if e = os.MkdirAll(point, 0755); e != nil {
		return e
	}
	point, e = filepath.EvalSymlinks(point)
	if e != nil {
		return e
	}
	if point == sourceAbs || strings.HasPrefix(sourceAbs, point+"/") || strings.HasPrefix(point, sourceAbs+"/") {
		return fmt.Errorf("mount point and backing store must not contain each other")
	}
	entries, e := os.ReadDir(point)
	if e != nil {
		return e
	}
	if len(entries) != 0 {
		return fmt.Errorf("mount point must be empty")
	}
	mask := syscall.Umask(0)
	syscall.Umask(mask)
	secrets := map[string]string{}
	for _, name := range redactEnv {
		if value := os.Getenv(name); value != "" {
			secrets[name] = value
		}
	}
	for _, pair := range redactPairs {
		label, value, ok := strings.Cut(pair, "=")
		if !ok || label == "" || value == "" {
			return fmt.Errorf("--redact-value needs LABEL=VALUE")
		}
		secrets[label] = value
	}
	if *controlSocket != "" {
		if !filepath.IsAbs(*controlSocket) || filepath.Clean(*controlSocket) != *controlSocket {
			return fmt.Errorf("--control-socket must be a clean absolute path")
		}
		socketParent, e := filepath.EvalSymlinks(filepath.Dir(*controlSocket))
		if e != nil {
			return fmt.Errorf("--control-socket parent: %w", e)
		}
		resolvedSocket := filepath.Join(socketParent, filepath.Base(*controlSocket))
		if under(point, resolvedSocket) || under(sourceAbs, resolvedSocket) {
			return fmt.Errorf("--control-socket must be outside the mount point and backing store")
		}
	}
	s, e := store.New(sourceAbs, store.Options{Padding: *padding, MaxBytes: *limit,
		NoFSync: *noFSync, Redactions: redact.New(secrets)})
	if e != nil {
		return e
	}
	defer s.Close()
	if *controlSocket != "" {
		controlServer, e := control.Serve(s, *controlSocket, sourceAbs, point)
		if e != nil {
			return e
		}
		defer controlServer.Close()
		fmt.Fprintf(os.Stderr, "Sassaby control socket at %s\n", *controlSocket)
	}
	server, e := mount.Start(point, s, uint32(mask), *debug)
	if e != nil {
		return e
	}
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(signals)
	done := make(chan struct{})
	go func() {
		select {
		case <-signals:
			if e := server.Unmount(); e != nil {
				fmt.Fprintln(os.Stderr, "unmount:", e)
			}
		case <-done:
		}
	}()
	fmt.Fprintf(os.Stderr, "Sassaby mounted at %s (backing %s)\n", point, sourceAbs)
	server.Wait()
	close(done)
	return nil
}

// under reports whether child is inside parent.
func under(parent, child string) bool {
	if parent == child {
		return true
	}
	rel, err := filepath.Rel(parent, child)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// stringList collects a repeatable flag.
type stringList []string

func (l *stringList) String() string { return strings.Join(*l, ",") }

func (l *stringList) Set(value string) error {
	*l = append(*l, value)
	return nil
}
