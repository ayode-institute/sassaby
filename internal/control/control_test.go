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
