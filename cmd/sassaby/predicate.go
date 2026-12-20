// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/ayode-institute/sassaby/internal/control"
	"github.com/ayode-institute/sassaby/internal/predicate"
)

// recordEnvelope is the --json shape for select and delete.
type recordEnvelope struct {
	Version string            `json:"version"`
	Count   int               `json:"count"`
	Records []json.RawMessage `json:"records"`
}

// transferEnvelope is the --json shape for transfer.
type transferEnvelope struct {
	Version     string `json:"version"`
	Count       int    `json:"count"`
	Transferred int    `json:"transferred"`
	Destination string `json:"destination"`
}

func controlFlags(f *flag.FlagSet) *string {
	return f.String("socket", os.Getenv("SASSABY_SOCKET"),
		"control socket path (default: $SASSABY_SOCKET)")
}

func newControlClient(socket string) (*control.Client, error) {
	if strings.TrimSpace(socket) == "" {
		return nil, fmt.Errorf("--socket or SASSABY_SOCKET is required")
	}
	return control.NewClient(socket)
}

func parseWhere(where string) (predicate.Predicate, error) {
	if strings.TrimSpace(where) == "" {
		return predicate.Predicate{}, fmt.Errorf("--where is required")
	}
	return predicate.Parse(where)
}

func writeRecordLines(w io.Writer, records []json.RawMessage) error {
	for _, record := range records {
		if _, err := w.Write(append(append([]byte(nil), record...), '\n')); err != nil {
			return err
		}
	}
	return nil
}

func writeEnvelope(w io.Writer, envelope any) error {
	encoder := json.NewEncoder(w)
	encoder.SetEscapeHTML(false)
	return encoder.Encode(envelope)
}

func selectCommand(args []string, stdout, stderr io.Writer) error {
	f := flag.NewFlagSet("select", flag.ContinueOnError)
	f.SetOutput(stderr)
	socket := controlFlags(f)
	where := f.String("where", "", "predicate expression")
	jsonOut := f.Bool("json", false, "emit one JSON envelope with the source version")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 1 {
		return fmt.Errorf("usage: sassaby select --socket PATH --where EXPR [--json] PATH")
	}
	if _, err := parseWhere(*where); err != nil {
		return err
	}
	client, err := newControlClient(*socket)
	if err != nil {
		return err
	}
	records, version, err := client.Select(f.Arg(0), *where)
	if err != nil {
		return err
	}
	if *jsonOut {
		return writeEnvelope(stdout, recordEnvelope{Version: version, Count: len(records), Records: records})
	}
	return writeRecordLines(stdout, records)
}

func deleteCommand(args []string, stdout, stderr io.Writer) error {
	f := flag.NewFlagSet("delete", flag.ContinueOnError)
	f.SetOutput(stderr)
	socket := controlFlags(f)
	where := f.String("where", "", "predicate expression")
	ifVersion := f.String("if-version", "", "delete only if the table is still this version")
	jsonOut := f.Bool("json", false, "emit one JSON envelope")
	quiet := f.Bool("quiet", false, "suppress the summary on stderr")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 1 {
		return fmt.Errorf("usage: sassaby delete --socket PATH --where EXPR [--if-version TOKEN] [--json] PATH")
	}
	if _, err := parseWhere(*where); err != nil {
		return err
	}
	client, err := newControlClient(*socket)
	if err != nil {
		return err
	}
	records, version, err := client.Delete(f.Arg(0), *where, *ifVersion)
	if err != nil {
		return err
	}
	if *jsonOut {
		if err := writeEnvelope(stdout, recordEnvelope{Version: version, Count: len(records), Records: records}); err != nil {
			return err
		}
	} else if err := writeRecordLines(stdout, records); err != nil {
		return err
	}
	if !*quiet {
		fmt.Fprintf(stderr, "deleted %d record(s)\n", len(records))
	}
	return nil
}

func transferCommand(args []string, stdout, stderr io.Writer) error {
	f := flag.NewFlagSet("transfer", flag.ContinueOnError)
	f.SetOutput(stderr)
	socket := controlFlags(f)
	where := f.String("where", "", "predicate expression")
	to := f.String("to", "", "flat log to append matching records to")
	ifVersion := f.String("if-version", "", "delete only if the table is still this version")
	mkdir := f.Bool("mkdir", false, "create the destination's parent directory")
	jsonOut := f.Bool("json", false, "emit one JSON envelope")
	quiet := f.Bool("quiet", false, "suppress the summary on stderr")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 1 {
		return fmt.Errorf("usage: sassaby transfer --socket PATH --where EXPR --to LOG [--mkdir] PATH")
	}
	if strings.TrimSpace(*to) == "" {
		return fmt.Errorf("--to is required")
	}
	if _, err := parseWhere(*where); err != nil {
		return err
	}
	destination := *to
	client, err := newControlClient(*socket)
	if err != nil {
		return err
	}
	roots, err := client.Info()
	if err != nil {
		return err
	}
	destinationAbs, err := filepath.Abs(destination)
	if err != nil {
		return fmt.Errorf("resolve transfer destination: %w", err)
	}
	for _, root := range roots {
		if under(root, destinationAbs) {
			return fmt.Errorf("transfer destination %s is inside the Sassaby store or mount %s", destination, root)
		}
	}
	records, version, err := client.Select(f.Arg(0), *where)
	if err != nil {
		return err
	}
	if *ifVersion != "" && *ifVersion != version {
		return fmt.Errorf("if-version %s does not match the selected snapshot %s", *ifVersion, version)
	}
	parent := filepath.Dir(destination)
	if *mkdir {
		if err := os.MkdirAll(parent, 0o700); err != nil {
			return fmt.Errorf("create transfer destination directory: %w", err)
		}
	} else if info, err := os.Stat(parent); err != nil {
		return fmt.Errorf("transfer destination directory %s: %w", parent, err)
	} else if !info.IsDir() {
		return fmt.Errorf("transfer destination parent %s is not a directory", parent)
	}
	if len(records) == 0 {
		if *jsonOut {
			return writeEnvelope(stdout, transferEnvelope{Version: version, Count: 0, Transferred: 0, Destination: destination})
		}
		if !*quiet {
			fmt.Fprintf(stderr, "transferred 0 record(s) to %s; nothing to delete\n", destination)
		}
		return nil
	}

	seen := map[string]struct{}{}
	if existing, err := os.Open(destination); err == nil {
		scanner := bufio.NewScanner(existing)
		for scanner.Scan() {
			if line := scanner.Text(); line != "" {
				seen[line] = struct{}{}
			}
		}
		scanErr := scanner.Err()
		_ = existing.Close()
		if scanErr != nil {
			return fmt.Errorf("read transfer destination: %w", scanErr)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("read transfer destination: %w", err)
	}

	logFile, err := os.OpenFile(destination, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("open transfer destination: %w", err)
	}
	transferred := 0
	for _, record := range records {
		line := string(record)
		if _, known := seen[line]; known {
			continue
		}
		if _, err := logFile.WriteString(line + "\n"); err != nil {
			_ = logFile.Close()
			return fmt.Errorf("write transfer destination: %w", err)
		}
		seen[line] = struct{}{}
		transferred++
	}
	if err := logFile.Sync(); err != nil {
		_ = logFile.Close()
		return fmt.Errorf("sync transfer destination: %w", err)
	}
	if err := logFile.Close(); err != nil {
		return fmt.Errorf("close transfer destination: %w", err)
	}

	deleted, next, err := client.Delete(f.Arg(0), *where, version)
	if err != nil {
		var protoErr *control.Error
		if errors.As(err, &protoErr) && protoErr.Errno == "ESTALE" {
			return fmt.Errorf("the collection changed after the log was written; rerun transfer (the log is deduplicated): %w", err)
		}
		return err
	}
	if len(deleted) != len(records) {
		return fmt.Errorf("delete removed %d of %d selected records; inspect the table before rerunning", len(deleted), len(records))
	}
	if *jsonOut {
		return writeEnvelope(stdout, transferEnvelope{Version: next, Count: len(deleted), Transferred: transferred, Destination: destination})
	}
	if !*quiet {
		fmt.Fprintf(stderr, "transferred %d record(s) to %s; deleted %d record(s)\n", transferred, destination, len(deleted))
	}
	return nil
}
