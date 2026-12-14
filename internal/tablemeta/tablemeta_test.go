// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package tablemeta

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const token = "b16b38b10b4375626f08294c7668c7366f74689fc45a4bc7473f088c1f4f8f3a"

func TestEncodeDecodeRoundTrip(t *testing.T) {
	want := Meta{Version: token, Length: 5171062, Count: 9145}
	encoded := want.Encode()
	if string(encoded) != "v1:"+token+":5171062:9145" {
		t.Fatalf("encoded %q", encoded)
	}
	got, e := Decode(encoded)
	if e != nil {
		t.Fatal(e)
	}
	if got != want {
		t.Fatalf("decoded %+v", got)
	}
}

func TestDecodeRejectsMalformedValues(t *testing.T) {
	for _, value := range []string{
		"",
		"v1",
		"v2:" + token + ":1:1",
		"v1:" + token + ":1",
		"v1:" + token + ":1:1:1",
		"v1:" + strings.ToUpper(token) + ":1:1",
		"v1:" + token[:63] + ":1:1",
		"v1:" + token + ":-1:1",
		"v1:" + token + ":x:1",
		"v1:" + token + ":1:",
	} {
		if _, e := Decode([]byte(value)); e == nil {
			t.Fatalf("accepted %q", value)
		}
	}
}

func TestVersionAndCount(t *testing.T) {
	if got := Version(nil); got != "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855" {
		t.Fatalf("empty version %q", got)
	}
	data := []byte("null\n{\"a\":1}\n")
	if got := Count(data); got != 2 {
		t.Fatalf("count %d", got)
	}
	if got := Count(nil); got != 0 {
		t.Fatalf("empty count %d", got)
	}
}

func TestGetAndSet(t *testing.T) {
	path := filepath.Join(t.TempDir(), "@pets.jsonl")
	f, e := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	if _, e = Get(f); !errors.Is(e, ErrAbsent) {
		t.Fatalf("expected ErrAbsent, got %v", e)
	}
	want := Meta{Version: token, Length: 0, Count: 0}
	if e = Set(f, want); e != nil {
		t.Fatal(e)
	}
	got, e := Get(f)
	if e != nil {
		t.Fatal(e)
	}
	if got != want {
		t.Fatalf("read back %+v", got)
	}
	if e = Set(f, Meta{Version: "short"}); e == nil {
		t.Fatal("accepted an invalid version")
	}
}

func TestSetRejectsInvalidLength(t *testing.T) {
	path := filepath.Join(t.TempDir(), "@pets.jsonl")
	f, e := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	if e = Set(f, Meta{Version: token, Length: -1}); e == nil {
		t.Fatal("accepted a negative length")
	}
}

func TestValidVersion(t *testing.T) {
	if !ValidVersion(token) {
		t.Fatal("rejected a valid token")
	}
	for _, value := range []string{"", token[:63], token + "0", strings.ToUpper(token), token[:63] + "g"} {
		if ValidVersion(value) {
			t.Fatalf("accepted %q", value)
		}
	}
}

func TestEncodedValueFitsAttribute(t *testing.T) {
	// The reader allocates 128 bytes; the encoding must stay well inside it.
	longest := Meta{Version: token, Length: 9_223_372_036_854_775_807, Count: 9_223_372_036_854_775_807}
	if len(longest.Encode()) >= 128 {
		t.Fatalf("encoding %d bytes", len(longest.Encode()))
	}
	if bytes.Contains(longest.Encode(), []byte{0}) {
		t.Fatal("encoding contains a NUL byte")
	}
}
