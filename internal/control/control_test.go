// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package control

import (
	"bufio"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ayode-institute/sassaby/internal/mount"
	"github.com/ayode-institute/sassaby/internal/store"
)

const rows = `{"issue":"o/p#1","state":"queued","ticket":1}
{"issue":"o/p#1","state":"completed","ticket":2}
{"issue":"o/p#2","state":"failed","ticket":3}
`

func fixture(t *testing.T) (*store.Store, *Server, *Client) {
	t.Helper()
	root := t.TempDir()
	s, err := store.New(root, store.Options{Padding: store.DefaultPadding})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := s.Write("@leases", []byte(rows), false); err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(t.TempDir(), "control.sock")
	server, err := Serve(s, socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })
	client, err := NewClient(socket)
	if err != nil {
		t.Fatal(err)
	}
	return s, server, client
}

func TestSelectAndDelete(t *testing.T) {
	_, _, client := fixture(t)
	records, version, err := client.Select("@leases", `.issue = "o/p#1"`)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 2 || version == "" {
		t.Fatalf("select = %d records, version %q", len(records), version)
	}
	if got := string(records[0]); got != `{"issue":"o/p#1","state":"queued","ticket":1}` {
		t.Fatalf("first record = %q", got)
	}

	deleted, next, err := client.Delete("@leases", `.issue = "o/p#1"`, version)
	if err != nil {
		t.Fatal(err)
	}
	if len(deleted) != 2 || next == version {
		t.Fatalf("delete = %d records, version %q (was %q)", len(deleted), next, version)
	}
	records, _, err = client.Select("@leases", `.issue = "o/p#1"`)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 0 {
		t.Fatalf("deleted records remain: %q", records)
	}
}

func TestErrors(t *testing.T) {
	_, _, client := fixture(t)
	if _, _, err := client.Delete("@leases", `.issue = "o/p#1"`, "stale"); err == nil {
		t.Fatal("stale version succeeded")
	} else {
		var protoErr *Error
		if !errors.As(err, &protoErr) || protoErr.Errno != "ESTALE" {
			t.Fatalf("stale error = %v", err)
		}
	}
	if _, _, err := client.Select("@leases", `.issue =`); err == nil {
		t.Fatal("bad predicate succeeded")
	} else {
		var protoErr *Error
		if !errors.As(err, &protoErr) || protoErr.Errno != "EINVAL" {
			t.Fatalf("predicate error = %v", err)
		}
	}
	if _, _, err := client.Select("@missing", `.issue = "x"`); err == nil {
		t.Fatal("missing table succeeded")
	} else {
		var protoErr *Error
		if !errors.As(err, &protoErr) || protoErr.Errno != "ENOENT" {
			t.Fatalf("missing error = %v", err)
		}
	}
}

func TestProtocolErrors(t *testing.T) {
	_, server, client := fixture(t)
	cases := []string{
		`not json`,
		`{"v":99,"op":"select","path":"@leases","where":".issue=\"o/p#1\""}`,
		`{"v":1,"op":"unknown","path":"@leases"}`,
		`{"v":1,"op":"select","path":""}`,
	}
	for _, request := range cases {
		conn, err := net.Dial("unix", server.Path())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := conn.Write([]byte(request + "\n")); err != nil {
			t.Fatal(err)
		}
		var response Response
		if err := json.NewDecoder(bufio.NewReader(conn)).Decode(&response); err != nil {
			t.Fatalf("decode %q: %v", request, err)
		}
		_ = conn.Close()
		if response.Errno != "EINVAL" {
			t.Fatalf("%q: errno = %q", request, response.Errno)
		}
	}
	_ = client
}

func TestSocketModeAndCleanup(t *testing.T) {
	_, server, _ := fixture(t)
	info, err := os.Stat(server.Path())
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != SocketMode {
		t.Fatalf("socket mode = %04o, want %04o", got, SocketMode)
	}
	if _, err := Serve(nil, server.Path()); err == nil {
		t.Fatal("Serve accepted a nil store")
	}
	if err := server.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(server.Path()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("socket remains after close: %v", err)
	}
}

// A real mount and the control socket must see the same store: writes through
// the mount are selectable and deletable through the socket.
func TestMountedControlSocket(t *testing.T) {
	if os.Getenv("SASSABY_FUSE_TEST") != "1" {
		t.Skip("set SASSABY_FUSE_TEST=1 on a host with /dev/fuse")
	}
	if _, err := os.Stat("/dev/fuse"); err != nil {
		t.Fatal(err)
	}
	source := t.TempDir()
	point := t.TempDir()
	s, err := store.New(source, store.Options{Padding: store.DefaultPadding})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	mounted, err := mount.Start(point, s, 0o022, false)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := mounted.Unmount(); err != nil {
			t.Error(err)
		}
		mounted.Wait()
	}()
	socket := filepath.Join(t.TempDir(), "control.sock")
	server, err := Serve(s, socket)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()

	if err := os.MkdirAll(filepath.Join(point, "_index"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(point, "_index", "@leases"), []byte(rows), 0o600); err != nil {
		t.Fatal(err)
	}
	client, err := NewClient(socket)
	if err != nil {
		t.Fatal(err)
	}
	records, version, err := client.Select("_index/@leases", `.issue = "o/p#1"`)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 2 || version == "" {
		t.Fatalf("select = %d records, version %q", len(records), version)
	}
	deleted, _, err := client.Delete("_index/@leases", `.issue = "o/p#1"`, version)
	if err != nil {
		t.Fatal(err)
	}
	if len(deleted) != 2 {
		t.Fatalf("deleted = %d records", len(deleted))
	}
	body, err := os.ReadFile(filepath.Join(point, "_index", "@leases"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), `"ticket":3`) || strings.Contains(string(body), `"o/p#1"`) {
		t.Fatalf("mounted table = %q", body)
	}
	if _, err := client.Transact([]store.TransactionOp{
		{Op: "append", Path: "_index/@leases", Records: txnRecords(`{"issue":"o/p#9","state":"done","ticket":9}`)},
		{Op: "create", Path: "_index/@archive", Records: txnRecords(`{"ticket":9}`)},
	}); err != nil {
		t.Fatal(err)
	}
	leaseBody, err := os.ReadFile(filepath.Join(point, "_index", "@leases"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(leaseBody), `"o/p#9"`) {
		t.Fatalf("mounted table after transact = %q", leaseBody)
	}
	archiveBody, err := os.ReadFile(filepath.Join(point, "_index", "@archive"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(archiveBody), "{\"ticket\":9}\n") || !strings.Contains(string(archiveBody), "_metadata") {
		t.Fatalf("mounted archive after transact = %q", archiveBody)
	}
}

func TestInfoReportsRoots(t *testing.T) {
	s, err := store.New(t.TempDir(), store.Options{Padding: store.DefaultPadding})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	socket := filepath.Join(t.TempDir(), "control.sock")
	server, err := Serve(s, socket, "/one", "/two")
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	client, err := NewClient(socket)
	if err != nil {
		t.Fatal(err)
	}
	roots, err := client.Info()
	if err != nil {
		t.Fatal(err)
	}
	if len(roots) != 2 || roots[0] != "/one" || roots[1] != "/two" {
		t.Fatalf("roots = %q", roots)
	}
}

func txnRecords(values ...string) *[]json.RawMessage {
	records := make([]json.RawMessage, len(values))
	for i, value := range values {
		records[i] = json.RawMessage(value)
	}
	return &records
}

func expectControlErrno(t *testing.T, err error, want string) {
	t.Helper()
	var protoErr *Error
	if !errors.As(err, &protoErr) || protoErr.Errno != want {
		t.Fatalf("error = %v, want errno %s", err, want)
	}
}

func TestTransactBatchAndRollback(t *testing.T) {
	s, _, client := fixture(t)
	before, beforeVersion, err := client.Select("@leases", `.state = "queued"`)
	if err != nil {
		t.Fatal(err)
	}
	if len(before) != 1 || beforeVersion == "" {
		t.Fatalf("initial queued = %d, %q", len(before), beforeVersion)
	}
	results, err := client.Transact([]store.TransactionOp{
		{Op: "get", Path: "@leases"},
		{Op: "append", Path: "@leases", Records: txnRecords(`{"issue":"o/p#3","state":"queued","ticket":4}`)},
		{Op: "get", Path: "@leases"},
		{Op: "create", Path: "@archive", Records: txnRecords(`{"ticket":1}`)},
		{Op: "append", Path: "@archive", Records: txnRecords(`{"ticket":2}`)},
		{Op: "delete", Path: "@leases"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 6 {
		t.Fatalf("results = %d", len(results))
	}
	if results[0].Op != "get" || results[0].Path != "@leases" || results[0].Version != beforeVersion || results[0].Count != 3 {
		t.Fatalf("initial get = %+v", results[0])
	}
	if len(results[0].Records) != 3 {
		t.Fatalf("initial records = %d", len(results[0].Records))
	}
	if results[1].Op != "append" || results[1].Count != 4 || results[1].Version == beforeVersion {
		t.Fatalf("append = %+v", results[1])
	}
	if results[2].Version != results[1].Version || results[2].Count != 4 {
		t.Fatalf("read-your-writes get = %+v", results[2])
	}
	if got := string(results[2].Records[3]); got != `{"issue":"o/p#3","state":"queued","ticket":4}` {
		t.Fatalf("appended record = %q", got)
	}
	if results[3].Op != "create" || results[3].Count != 1 || results[3].Version == "" {
		t.Fatalf("create = %+v", results[3])
	}
	if results[4].Op != "append" || results[4].Count != 2 {
		t.Fatalf("archive append = %+v", results[4])
	}
	if results[5].Op != "delete" || results[5].Count != 4 || results[5].Version != results[2].Version {
		t.Fatalf("delete = %+v", results[5])
	}
	if _, err := s.Read("@leases"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("@leases remained: %v", err)
	}
	archive, err := s.Read("@archive")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(archive), `{"ticket":1}`) || !strings.Contains(string(archive), `{"ticket":2}`) {
		t.Fatalf("@archive = %q", archive)
	}

	versioned, err := client.Transact([]store.TransactionOp{
		{Op: "append", Path: "@archive", Records: txnRecords(`{"ticket":3}`), IfVersion: results[4].Version},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(versioned) != 1 || versioned[0].Count != 3 {
		t.Fatalf("versioned append = %+v", versioned)
	}

	// A version conflict in a batch must publish none of its operations.
	_, err = client.Transact([]store.TransactionOp{
		{Op: "put", Path: "@archive", Records: txnRecords(`{"changed":true}`), IfVersion: "stale"},
		{Op: "create", Path: "@mustNotExist", Records: txnRecords(`1`)},
	})
	expectControlErrno(t, err, "ESTALE")
	if _, err := s.Read("@mustNotExist"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale transaction created table: %v", err)
	}
	records, _, err := client.Select("@archive", `.ticket = 1`)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 {
		t.Fatalf("stale transaction changed @archive: %q", records)
	}
}

func TestTransactErrorsAndBounds(t *testing.T) {
	s, _, client := fixture(t)
	_, err := client.Transact(nil)
	expectControlErrno(t, err, "EINVAL")
	_, err = client.Transact([]store.TransactionOp{{Op: "get", Path: "@leases"}, {Op: "delete", Path: "@missing"}})
	expectControlErrno(t, err, "ENOENT")
	_, err = client.Transact([]store.TransactionOp{{Op: "create", Path: "@leases", Records: txnRecords(`1`)}})
	expectControlErrno(t, err, "EEXIST")
	_, err = client.Transact([]store.TransactionOp{{Op: "get", Path: "@missing", IfVersion: "stale"}})
	expectControlErrno(t, err, "ESTALE")
	_, err = client.Transact([]store.TransactionOp{{Op: "get", Path: "@leases", Records: txnRecords(`1`)}})
	expectControlErrno(t, err, "EINVAL")
	_, err = client.Transact([]store.TransactionOp{{Op: "put", Path: "@leases"}})
	expectControlErrno(t, err, "EINVAL")

	tooMany := make([]store.TransactionOp, maxTransactionOps+1)
	for i := range tooMany {
		tooMany[i] = store.TransactionOp{Op: "get", Path: "@leases"}
	}
	_, err = client.Transact(tooMany)
	expectControlErrno(t, err, "EFBIG")
	_, err = client.Transact([]store.TransactionOp{{Op: "bogus", Path: "@leases"}})
	expectControlErrno(t, err, "EINVAL")

	// The response must be checked before the commit can publish anything.
	large := `{"x":"` + strings.Repeat("a", maxResponseBytes) + `"}`
	if err := s.Write("@large", []byte(large), false); err != nil {
		t.Fatal(err)
	}
	_, err = client.Transact([]store.TransactionOp{
		{Op: "create", Path: "@shouldNotExist", Records: txnRecords(`1`)},
		{Op: "get", Path: "@large"},
	})
	expectControlErrno(t, err, "EFBIG")
	if _, err := s.Read("@shouldNotExist"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("oversized response still published a write: %v", err)
	}

	conn, err := net.Dial("unix", client.path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Write([]byte(strings.Repeat("a", maxRequestBytes+1) + "\n")); err != nil {
		t.Fatal(err)
	}
	var response Response
	if err := json.NewDecoder(bufio.NewReader(conn)).Decode(&response); err != nil {
		t.Fatal(err)
	}
	_ = conn.Close()
	if response.Errno != "EINVAL" {
		t.Fatalf("oversized request errno = %q", response.Errno)
	}
}
