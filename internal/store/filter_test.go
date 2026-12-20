// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package store

import (
	"encoding/json"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/ayode-institute/sassaby/internal/predicate"
)

func filter(t *testing.T, expression string) predicate.Predicate {
	t.Helper()
	p, err := predicate.Parse(expression)
	if err != nil {
		t.Fatalf("parse predicate: %v", err)
	}
	return p
}

func raw(records []json.RawMessage) []string {
	out := make([]string, len(records))
	for i, record := range records {
		out[i] = string(record)
	}
	return out
}

const leaseRows = `{"issue":"o/p#1","ticket":1,"state":"queued"}
{"issue":"o/p#1","ticket":2,"state":"completed"}
{"issue":"o/p#2","ticket":3,"state":"failed"}
`

func TestSelectWhere(t *testing.T) {
	s, _ := fixture(t)
	write(t, s, "@leases", leaseRows)

	records, version, err := s.SelectWhere("@leases", filter(t, `.issue = "o/p#1"`))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		`{"issue":"o/p#1","state":"queued","ticket":1}`,
		`{"issue":"o/p#1","state":"completed","ticket":2}`,
	}
	if got := raw(records); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("records = %q, want %q", got, want)
	}
	if version != token(t, s, "@leases") {
		t.Fatalf("version = %q, want the selected snapshot", version)
	}

	records, _, err = s.SelectWhere("@leases", filter(t, `.state = "failed"`))
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || !strings.Contains(string(records[0]), `"ticket":3`) {
		t.Fatalf("failed records = %q", raw(records))
	}

	records, _, err = s.SelectWhere("@leases", filter(t, `.state = "absent"`))
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 0 {
		t.Fatalf("absent match returned %q", raw(records))
	}

	_, _, err = s.SelectWhere("@leases[0]", filter(t, `.issue = "o/p#1"`))
	expect(t, err, syscall.EINVAL)
	_, _, err = s.SelectWhere("@leases=abc", filter(t, `.issue = "o/p#1"`))
	expect(t, err, syscall.EINVAL)
	_, _, err = s.SelectWhere("@missing", filter(t, `.issue = "o/p#1"`))
	expect(t, err, syscall.ENOENT)
}

func TestDeleteWhere(t *testing.T) {
	s, _ := fixture(t)
	write(t, s, "@leases", leaseRows)
	before := token(t, s, "@leases")

	deleted, version, err := s.DeleteWhere("@leases", filter(t, `.issue = "o/p#1"`), before)
	if err != nil {
		t.Fatal(err)
	}
	if len(deleted) != 2 || !strings.Contains(string(deleted[0]), `"ticket":1`) {
		t.Fatalf("deleted = %q", raw(deleted))
	}
	if version == before {
		t.Fatal("a deletion must publish a new version")
	}
	if got := data(t, s, "@leases"); got != `{"issue":"o/p#2","state":"failed","ticket":3}`+"\n" {
		t.Fatalf("remaining = %q", got)
	}
	if version != token(t, s, "@leases") {
		t.Fatalf("returned version %q != table version %q", version, token(t, s, "@leases"))
	}

	// The stale snapshot must be refused and change nothing.
	if _, _, err := s.DeleteWhere("@leases", filter(t, `.issue = "o/p#2"`), before); err == nil {
		t.Fatal("stale ifVersion succeeded")
	} else {
		expect(t, err, syscall.ESTALE)
	}
	if got := data(t, s, "@leases"); got != `{"issue":"o/p#2","state":"failed","ticket":3}`+"\n" {
		t.Fatalf("stale delete changed the table: %q", got)
	}

	// No match leaves the version alone.
	version = token(t, s, "@leases")
	deleted, same, err := s.DeleteWhere("@leases", filter(t, `.issue = "none"`), version)
	if err != nil {
		t.Fatal(err)
	}
	if len(deleted) != 0 || same != version {
		t.Fatalf("no-match delete = %q, version %q (want %q)", raw(deleted), same, version)
	}

	// A delete without a precondition still removes the current match.
	deleted, _, err = s.DeleteWhere("@leases", filter(t, `.issue = "o/p#2"`), "")
	if err != nil || len(deleted) != 1 {
		t.Fatalf("unconditional delete = %q, %v", raw(deleted), err)
	}
	if got := data(t, s, "@leases"); got != "" {
		t.Fatalf("remaining = %q, want an empty table", got)
	}

	_, _, err = s.DeleteWhere("@leases[0]", filter(t, `.issue = "o/p#1"`), "")
	expect(t, err, syscall.EINVAL)
	_, _, err = s.DeleteWhere("@leases=abc", filter(t, `.issue = "o/p#1"`), "")
	expect(t, err, syscall.EINVAL)
	_, _, err = s.DeleteWhere("@missing", filter(t, `.issue = "o/p#1"`), "version")
	expect(t, err, syscall.ESTALE)
}

// A delete holds the table mutation lock across read, filter and persist, so an
// append cannot slip between selection and deletion.
func TestDeleteWhereSerializesWithAppend(t *testing.T) {
	s, _ := fixture(t)
	write(t, s, "@leases", `{"issue":"o/p#1","state":"queued","ticket":1}`+"\n")

	entered := make(chan struct{})
	release := make(chan struct{})
	s.testFilterHook = func() {
		close(entered)
		<-release
	}

	deleted := make(chan error, 1)
	go func() {
		_, _, err := s.DeleteWhere("@leases", filter(t, `.issue = "o/p#1"`), "")
		deleted <- err
	}()
	<-entered

	appended := make(chan error, 1)
	go func() {
		appended <- s.Write("@leases", []byte(`{"issue":"o/p#2","state":"queued","ticket":2}`+"\n"), true)
	}()
	select {
	case err := <-appended:
		t.Fatalf("append completed while delete held the table lock: %v", err)
	case <-time.After(50 * time.Millisecond):
	}

	close(release)
	if err := <-deleted; err != nil {
		t.Fatal(err)
	}
	if err := <-appended; err != nil {
		t.Fatal(err)
	}
	if got := data(t, s, "@leases"); got != `{"issue":"o/p#2","state":"queued","ticket":2}`+"\n" {
		t.Fatalf("table = %q; the append must survive the delete", got)
	}
}

// The store's predicate methods must be safe for concurrent readers and writers.
func TestSelectWhereConcurrentRead(t *testing.T) {
	s, _ := fixture(t)
	write(t, s, "@leases", leaseRows)
	p := filter(t, `.issue = "o/p#1"`)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				if _, _, err := s.SelectWhere("@leases", p); err != nil {
					t.Error(err)
					return
				}
			}
		}()
	}
	wg.Wait()
}
