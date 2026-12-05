// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package redact

import (
	"encoding/base64"
	"net/url"
	"strings"
	"testing"
)

const value = "tok_123456789+/="

func TestReplaceCoversTheFormsATranscriptContains(t *testing.T) {
	set := New(map[string]string{"github-token": value})
	for _, form := range []string{value, url.QueryEscape(value), base64.StdEncoding.EncodeToString([]byte(value))} {
		got := set.Replace("prefix " + form + " suffix")
		if strings.Contains(got, form) {
			t.Fatalf("form %q survived: %q", form, got)
		}
	}
	if got := set.Replace("the token is " + value); !strings.Contains(got, Placeholder("github-token")) {
		t.Fatalf("replacement did not name the secret: %q", got)
	}
}

func TestFindReportsTheLabel(t *testing.T) {
	set := New(map[string]string{"github-token": value})
	if label, ok := set.Find([]byte("body contains " + value)); !ok || label != Placeholder("github-token") {
		t.Fatalf("Find = %q %v", label, ok)
	}
	if _, ok := set.Find([]byte("nothing secret here")); ok {
		t.Fatal("Find reported a secret in clean text")
	}
}

func TestShortAndEmptyValuesAreIgnored(t *testing.T) {
	set := New(map[string]string{"short": "abc", "empty": ""})
	if !set.Empty() {
		t.Fatal("short values must not be treated as secrets")
	}
}
