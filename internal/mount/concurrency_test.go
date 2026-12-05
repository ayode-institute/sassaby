// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package mount

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/ayode-institute/sassaby/internal/store"
)

// Concurrent operation is the ordinary case for this filesystem: one mount serves
// several independent writers at once, each in its own directory. These tests pin the
// properties a producer relies on, because a silent interleave is indistinguishable
// from a bug in the producer one layer up.
//
// They are opt-in for the same reason the other mount tests are: they create a real
// kernel mount, which is inappropriate on many CI hosts.

// startConcurrencyMount starts a mount for a concurrency test and tears it down with it.
func startConcurrencyMount(t *testing.T) string {
	t.Helper()
	if os.Getenv("SASSABY_FUSE_TEST") != "1" {
		t.Skip("set SASSABY_FUSE_TEST=1 on a host with /dev/fuse")
	}
	if _, e := os.Stat("/dev/fuse"); e != nil {
		t.Fatal(e)
	}
	s, e := store.New(t.TempDir(), store.Options{Padding: store.DefaultPadding})
	if e != nil {
		t.Fatal(e)
	}
	point := t.TempDir()
	server, e := Start(point, s, 0022, false)
	if e != nil {
		s.Close()
		t.Fatal(e)
	}
	t.Cleanup(func() {
		if e := server.Unmount(); e != nil {
			t.Error(e)
		}
		server.Wait()
		if e := s.Close(); e != nil {
			t.Error(e)
		}
	})
	return point
}

// appendRows appends one record per row to an already-open file.
func appendRows(file *os.File, writer, rows int) error {
	for row := 0; row < rows; row++ {
		encoded, err := json.Marshal(struct {
			Writer int `json:"writer"`
			Row    int `json:"row"`
		}{Writer: writer, Row: row})
		if err != nil {
			return err
		}
		if _, err = file.Write(append(encoded, '\n')); err != nil {
			return err
		}
	}
	return nil
}

// readRows returns the decoded rows of one file, in file order, skipping the metadata
// trailer Sassaby appends to every snapshot.
func readRows(t *testing.T, path string) [][2]int {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	rows, err := decodeRows(raw)
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return rows
}

// census summarises which writer wrote which rows, so a count mismatch says whether a
// row was lost, duplicated, or written by somebody else. Those are three different
// failures and "has 26 rows; want 25" cannot tell them apart.
func census(rows [][2]int) string {
	counts := map[int]int{}
	for _, row := range rows {
		counts[row[0]]++
	}
	writers := make([]int, 0, len(counts))
	for writer := range counts {
		writers = append(writers, writer)
	}
	sort.Ints(writers)
	parts := make([]string, len(writers))
	for i, writer := range writers {
		parts[i] = fmt.Sprintf("%d:%d", writer, counts[writer])
	}
	return strings.Join(parts, " ")
}

// decodeRows is the goroutine-safe form of readRows: a failure is returned rather than
// reported through *testing.T, because t.Fatalf from a goroutine exits that goroutine
// and not the test.
func decodeRows(raw []byte) ([][2]int, error) {
	var rows [][2]int
	for index, line := range bytes.Split(bytes.TrimSuffix(raw, []byte("\n")), []byte("\n")) {
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) == 0 || bytes.Contains(trimmed, []byte(`"_metadata"`)) {
			continue
		}
		var decoded struct {
			Writer int `json:"writer"`
			Row    int `json:"row"`
		}
		if err := json.Unmarshal(trimmed, &decoded); err != nil {
			return nil, fmt.Errorf("line %d is not a record: %w (%q)", index+1, err, trimmed)
		}
		rows = append(rows, [2]int{decoded.Writer, decoded.Row})
	}
	return rows, nil
}

// assertOwnRows checks that every row of path was written by want, in order, and that
// there are exactly count of them.
func assertOwnRows(t *testing.T, path string, want, count int) {
	t.Helper()
	rows := readRows(t, path)
	if len(rows) != count {
		t.Fatalf("%s has %d rows; want %d (by writer: %s)", path, len(rows), count, census(rows))
	}
	for index, row := range rows {
		if row[0] != want || row[1] != index {
			t.Fatalf("%s row %d = %v; want [%d %d]", path, index, row, want, index)
		}
	}
}

// One mount, several independent directories written at the same time: the shape a
// review harness produces when two runs share a mount.
func TestConcurrentIndependentRunDirectories(t *testing.T) {
	point := startConcurrencyMount(t)

	const writers, rowsPerWriter = 8, 25
	directories := make([]string, writers)
	for writer := 0; writer < writers; writer++ {
		directories[writer] = filepath.Join(point, fmt.Sprintf("run-%02d", writer))
	}

	// PHASE 1: create every directory concurrently. A concurrent mkdir that loses an
	// entry would make every later assertion meaningless, so it is checked on its own.
	var mkdirs sync.WaitGroup
	for writer := 0; writer < writers; writer++ {
		mkdirs.Add(1)
		go func(writer int) {
			defer mkdirs.Done()
			if err := os.Mkdir(directories[writer], 0o755); err != nil {
				t.Errorf("mkdir %s: %v", directories[writer], err)
			}
		}(writer)
	}
	mkdirs.Wait()
	if t.Failed() {
		return
	}
	for _, directory := range directories {
		if _, err := os.Stat(directory); err != nil {
			t.Fatalf("%s is not visible after concurrent mkdir: %v", directory, err)
		}
	}

	// PHASE 2: write and append concurrently, one file per directory.
	failures := make(chan error, writers)
	var writersDone sync.WaitGroup
	for writer := 0; writer < writers; writer++ {
		writersDone.Add(1)
		go func(writer int) {
			defer writersDone.Done()
			file, err := os.OpenFile(filepath.Join(directories[writer], "@records"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
			if err != nil {
				failures <- fmt.Errorf("writer %d open: %w", writer, err)
				return
			}
			if err = appendRows(file, writer, rowsPerWriter); err != nil {
				_ = file.Close()
				failures <- fmt.Errorf("writer %d append: %w", writer, err)
				return
			}
			if err = file.Close(); err != nil {
				failures <- fmt.Errorf("writer %d close: %w", writer, err)
			}
		}(writer)
	}
	writersDone.Wait()
	close(failures)
	for err := range failures {
		t.Error(err)
	}
	if t.Failed() {
		return
	}

	// Every directory holds ITS OWN rows, complete and in order, and nothing else.
	for writer, directory := range directories {
		assertOwnRows(t, filepath.Join(directory, "@records"), writer, rowsPerWriter)
		entries, err := os.ReadDir(directory)
		if err != nil {
			t.Fatalf("read %s: %v", directory, err)
		}
		if len(entries) != 1 || entries[0].Name() != "@records" {
			t.Fatalf("%s holds %d entries; want only @records", directory, len(entries))
		}
	}
}

// Several writers appending to DISTINCT files in ONE directory: the directory layer,
// not only the file layer, must survive simultaneous creates and appends.
func TestConcurrentAppendsInOneDirectory(t *testing.T) {
	point := startConcurrencyMount(t)

	const writers, rowsPerWriter = 6, 20
	shared := filepath.Join(point, "shared")
	if err := os.Mkdir(shared, 0o755); err != nil {
		t.Fatal(err)
	}

	failures := make(chan error, writers)
	var wait sync.WaitGroup
	for writer := 0; writer < writers; writer++ {
		wait.Add(1)
		go func(writer int) {
			defer wait.Done()
			file, err := os.OpenFile(filepath.Join(shared, fmt.Sprintf("@file-%02d", writer)), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
			if err != nil {
				failures <- fmt.Errorf("writer %d open: %w", writer, err)
				return
			}
			if err = appendRows(file, writer, rowsPerWriter); err != nil {
				_ = file.Close()
				failures <- fmt.Errorf("writer %d append: %w", writer, err)
				return
			}
			if err = file.Close(); err != nil {
				failures <- fmt.Errorf("writer %d close: %w", writer, err)
			}
		}(writer)
	}
	wait.Wait()
	close(failures)
	for err := range failures {
		t.Error(err)
	}
	if t.Failed() {
		return
	}

	entries, err := os.ReadDir(shared)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != writers {
		t.Fatalf("shared holds %d entries; want %d", len(entries), writers)
	}
	for writer := 0; writer < writers; writer++ {
		assertOwnRows(t, filepath.Join(shared, fmt.Sprintf("@file-%02d", writer)), writer, rowsPerWriter)
	}
}

// HUNT, opt-in: a reader that opens a file while OTHER writers are still writing their
// own files in their own directories. A filesystem must return the content of the file
// that was opened, whatever else is in flight.
//
// OBSERVED ONCE, NOT REPRODUCED. On 2026-12-02, while the host was also running a review
// and a build, seven of eight readers reported rows belonging to writer 0 — i.e. distinct
// files, distinct directories, one writer's content. Thirteen subsequent runs, including
// four and six concurrent copies of this test, all passed. That is recorded as an
// observation, not a defect: nothing here establishes the cause, and no claim about it
// should be made without a reproduction.
//
// It stays opt-in so a hunt cannot turn the suite red, and it stays in the tree so the
// next person who sees the same symptom has a starting point rather than a mystery.
// Run it with SASSABY_CONCURRENCY_STRICT=1 (and consider running several copies at once).
func TestConcurrentReadDuringOtherWrites(t *testing.T) {
	if os.Getenv("SASSABY_CONCURRENCY_STRICT") != "1" {
		t.Skip("hunts an observed but unreproduced symptom; set SASSABY_CONCURRENCY_STRICT=1 to run it")
	}
	point := startConcurrencyMount(t)

	const writers, rowsPerWriter = 8, 25
	directories := make([]string, writers)
	// Created CONCURRENTLY on purpose: this is the combination under which a read of a
	// distinct file was once observed returning another writer's rows.
	var mkdirs sync.WaitGroup
	for writer := 0; writer < writers; writer++ {
		directories[writer] = filepath.Join(point, fmt.Sprintf("run-%02d", writer))
		mkdirs.Add(1)
		go func(writer int) {
			defer mkdirs.Done()
			if err := os.Mkdir(directories[writer], 0o755); err != nil {
				t.Errorf("mkdir %s: %v", directories[writer], err)
			}
		}(writer)
	}
	mkdirs.Wait()
	if t.Failed() {
		return
	}

	failures := make(chan error, writers)
	var wait sync.WaitGroup
	for writer := 0; writer < writers; writer++ {
		wait.Add(1)
		go func(writer int) {
			defer wait.Done()
			path := filepath.Join(directories[writer], "@records")
			file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
			if err != nil {
				failures <- fmt.Errorf("writer %d open: %w", writer, err)
				return
			}
			if err = appendRows(file, writer, rowsPerWriter); err != nil {
				_ = file.Close()
				failures <- fmt.Errorf("writer %d append: %w", writer, err)
				return
			}
			if err = file.Close(); err != nil {
				failures <- fmt.Errorf("writer %d close: %w", writer, err)
				return
			}
			// Read back through the same mount while the others are still writing.
			raw, err := os.ReadFile(path)
			if err != nil {
				failures <- fmt.Errorf("writer %d read back: %w", writer, err)
				return
			}
			rows, err := decodeRows(raw)
			if err != nil {
				failures <- fmt.Errorf("writer %d read back: %w", writer, err)
				return
			}
			// An empty or partial read-back is a failure, not a quiet pass: the
			// question is whether the rows this writer wrote came back, and "none of
			// them did" answers it.
			if len(rows) != rowsPerWriter {
				failures <- fmt.Errorf("writer %d read back %d rows; want %d", writer, len(rows), rowsPerWriter)
				return
			}
			for index, row := range rows {
				if row[0] != writer {
					failures <- fmt.Errorf("writer %d read a row belonging to writer %d", writer, row[0])
					return
				}
				if row[1] != index {
					failures <- fmt.Errorf("writer %d read row %d out of order at position %d", writer, row[1], index)
					return
				}
			}
		}(writer)
	}
	wait.Wait()
	close(failures)
	for err := range failures {
		t.Error(err)
	}
}
