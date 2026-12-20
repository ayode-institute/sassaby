// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ayode-institute/sassaby/internal/control"
	"github.com/ayode-institute/sassaby/internal/store"
)

const leaseRows = `{"issue":"o/p#1","state":"queued","ticket":1}
{"issue":"o/p#1","state":"completed","ticket":2}
{"issue":"o/p#2","state":"failed","ticket":3}
`

func cliFixture(t *testing.T) (string, *store.Store) {
	t.Helper()
	s, err := store.New(t.TempDir(), store.Options{Padding: store.DefaultPadding})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := s.Write("@leases", []byte(leaseRows), false); err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(t.TempDir(), "control.sock")
	server, err := control.Serve(s, socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })
	return socket, s
}

func data(t *testing.T, s *store.Store, name string) string {
	t.Helper()
	body, err := s.Read(name)
	if err != nil {
		t.Fatal(err)
	}
	trimmed := strings.TrimSuffix(string(body), "\n")
	index := strings.LastIndexByte(trimmed, '\n')
	if index < 0 {
		return ""
	}
	return trimmed[:index] + "\n"
}

func TestSelectCommand(t *testing.T) {
	socket, _ := cliFixture(t)
	var stdout, stderr bytes.Buffer
	err := selectCommand([]string{"--socket", socket, "--where", `.issue = "o/p#1"`, "@leases"}, &stdout, &stderr)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"issue":"o/p#1","state":"queued","ticket":1}` + "\n" +
		`{"issue":"o/p#1","state":"completed","ticket":2}` + "\n"
	if stdout.String() != want {
		t.Fatalf("stdout = %q, want %q", stdout.String(), want)
	}

	stdout.Reset()
	err = selectCommand([]string{"--socket", socket, "--where", `.issue = "o/p#2"`, "--json", "@leases"}, &stdout, &stderr)
	if err != nil {
		t.Fatal(err)
	}
	var envelope recordEnvelope
	if err := json.Unmarshal(stdout.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Count != 1 || envelope.Version == "" || len(envelope.Records) != 1 {
		t.Fatalf("envelope = %+v", envelope)
	}
	if !strings.Contains(string(envelope.Records[0]), `"ticket":3`) {
		t.Fatalf("record = %q", envelope.Records[0])
	}
}

func TestDeleteCommand(t *testing.T) {
	socket, s := cliFixture(t)
	var stdout, stderr bytes.Buffer
	err := deleteCommand([]string{"--socket", socket, "--where", `.issue = "o/p#1"`, "--quiet", "@leases"}, &stdout, &stderr)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout.String(), `"ticket":1`) || !strings.Contains(stdout.String(), `"ticket":2`) {
		t.Fatalf("deleted = %q", stdout.String())
	}
	if stderr.Len() != 0 {
		t.Fatalf("quiet delete wrote %q", stderr.String())
	}
	if got := data(t, s, "@leases"); got != `{"issue":"o/p#2","state":"failed","ticket":3}`+"\n" {
		t.Fatalf("table = %q", got)
	}
}

func TestTransferCommand(t *testing.T) {
	socket, s := cliFixture(t)
	log := filepath.Join(t.TempDir(), "leases.jsonl")
	var stdout, stderr bytes.Buffer
	err := transferCommand([]string{"--socket", socket, "--where", `.issue = "o/p#1"`, "--to", log, "@leases"}, &stdout, &stderr)
	if err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"issue":"o/p#1","state":"queued","ticket":1}` + "\n" +
		`{"issue":"o/p#1","state":"completed","ticket":2}` + "\n"
	if string(body) != want {
		t.Fatalf("log = %q, want %q", body, want)
	}
	if got := data(t, s, "@leases"); got != `{"issue":"o/p#2","state":"failed","ticket":3}`+"\n" {
		t.Fatalf("table = %q", got)
	}
	if !strings.Contains(stderr.String(), "transferred 2 record(s)") {
		t.Fatalf("summary = %q", stderr.String())
	}
}

func TestTransferRetryDeduplicates(t *testing.T) {
	socket, s := cliFixture(t)
	log := filepath.Join(t.TempDir(), "leases.jsonl")
	want := `{"issue":"o/p#1","state":"queued","ticket":1}` + "\n" +
		`{"issue":"o/p#1","state":"completed","ticket":2}` + "\n"
	if err := os.WriteFile(log, []byte(want), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if err := transferCommand([]string{"--socket", socket, "--where", `.issue = "o/p#1"`, "--to", log, "@leases"}, &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != want {
		t.Fatalf("retry duplicated the log: %q", body)
	}
	if !strings.Contains(stderr.String(), "transferred 0 record(s)") {
		t.Fatalf("summary = %q", stderr.String())
	}
	if got := data(t, s, "@leases"); got != `{"issue":"o/p#2","state":"failed","ticket":3}`+"\n" {
		t.Fatalf("table = %q", got)
	}
}

func TestTransferMkdirAndVersion(t *testing.T) {
	socket, s := cliFixture(t)
	base := t.TempDir()
	missing := filepath.Join(base, "nested", "leases.jsonl")
	var stdout, stderr bytes.Buffer
	if err := transferCommand([]string{"--socket", socket, "--where", `.issue = "o/p#1"`, "--to", missing, "@leases"}, &stdout, &stderr); err == nil {
		t.Fatal("transfer created a missing parent without --mkdir")
	}
	if err := transferCommand([]string{"--socket", socket, "--where", `.issue = "o/p#1"`, "--to", missing, "--mkdir", "@leases"}, &stdout, &stderr); err != nil {
		t.Fatal(err)
	}

	// A stale explicit version must be refused before anything is written.
	other := filepath.Join(t.TempDir(), "leases.jsonl")
	if err := transferCommand([]string{"--socket", socket, "--where", `.issue = "o/p#2"`, "--to", other, "--if-version", "stale", "@leases"}, &stdout, &stderr); err == nil {
		t.Fatal("stale --if-version succeeded")
	}
	if _, err := os.Stat(other); !os.IsNotExist(err) {
		t.Fatalf("a refused transfer wrote the log: %v", err)
	}
	if got := data(t, s, "@leases"); got != `{"issue":"o/p#2","state":"failed","ticket":3}`+"\n" {
		t.Fatalf("table = %q", got)
	}
}

func TestCommandsRequireSocketAndWhere(t *testing.T) {
	t.Setenv("SASSABY_SOCKET", "")
	var stdout, stderr bytes.Buffer
	if err := selectCommand([]string{"--where", `.issue = "x"`, "@leases"}, &stdout, &stderr); err == nil {
		t.Fatal("select without a socket succeeded")
	}
	if err := selectCommand([]string{"--socket", "/tmp/no.sock", "@leases"}, &stdout, &stderr); err == nil {
		t.Fatal("select without a predicate succeeded")
	}
}

// A transfer destination inside the Sassaby store or mount is refused before
// anything is written: the flat log must not be a second table write.
func TestTransferRefusesDestinationInsideRoot(t *testing.T) {
	root := t.TempDir()
	s, err := store.New(root, store.Options{Padding: store.DefaultPadding})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := s.Write("@leases", []byte(leaseRows), false); err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(t.TempDir(), "control.sock")
	server, err := control.Serve(s, socket, root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })

	destination := filepath.Join(root, "leases.jsonl")
	var stdout, stderr bytes.Buffer
	err = transferCommand([]string{"--socket", socket, "--where", `.issue = "o/p#1"`, "--to", destination, "@leases"}, &stdout, &stderr)
	if err == nil || !strings.Contains(err.Error(), "inside the Sassaby store") {
		t.Fatalf("transfer = %v, want a destination refusal", err)
	}
	if _, statErr := os.Stat(destination); !os.IsNotExist(statErr) {
		t.Fatalf("refused transfer wrote %s: %v", destination, statErr)
	}
	if got := data(t, s, "@leases"); got != leaseRows {
		t.Fatalf("table = %q", got)
	}
}
