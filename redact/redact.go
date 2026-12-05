// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

// Package redact is the one implementation of value redaction in the fleet.
//
// A caller supplies the values that must never be persisted — resolved from its
// own declaration — and this package answers two questions about any bytes:
// "does this contain one?" (for enforcement at the write boundary) and "replace
// them" (for writers that redact before sealing). Both consider the forms a
// transcript actually contains, not only the raw value.
//
// The package carries no vocabulary: names are labels the caller chooses, and a
// value with no label is not a secret worth a placeholder.
package redact

import (
	"encoding/base64"
	"net/url"
	"sort"
	"strings"
)

// Placeholder renders a redacted value, naming the secret without revealing it.
func Placeholder(label string) string { return "[REDACTED:" + label + "]" }

// MinLength is the shortest value this package will look for. Shorter values
// produce false positives in unrelated text, and a redactor that mangles innocent
// content is one that gets switched off.
const MinLength = 8

// Set is a redaction set: labels and their values.
type Set struct {
	forms    map[string]string // an encoded form of a value -> placeholder
	shortest int
}

// New builds a set from label -> value. Empty and very short values are ignored.
func New(values map[string]string) *Set {
	set := &Set{forms: map[string]string{}}
	for label, value := range values {
		if len(value) < MinLength {
			continue
		}
		for _, form := range encodings(value) {
			if _, taken := set.forms[form]; !taken {
				set.forms[form] = Placeholder(label)
			}
		}
	}
	return set
}

// Empty reports whether the set can redact anything.
func (s *Set) Empty() bool { return s == nil || len(s.forms) == 0 }

// Find reports the placeholder naming the first declared value the bytes contain,
// considering every encoding that value appears in. The placeholder names the
// secret without revealing it, so the result is safe to place in an error message.
func (s *Set) Find(text []byte) (string, bool) {
	if s.Empty() {
		return "", false
	}
	haystack := string(text)
	for _, form := range s.ordered() {
		if strings.Contains(haystack, form) {
			return s.forms[form], true
		}
	}
	return "", false
}

// Replace returns text with every declared value replaced, longest form first so a
// shorter encoding cannot leave a fragment of a longer value behind.
func (s *Set) Replace(text string) string {
	if s.Empty() {
		return text
	}
	for _, form := range s.ordered() {
		text = strings.ReplaceAll(text, form, s.forms[form])
	}
	return text
}

func (s *Set) ordered() []string {
	forms := make([]string, 0, len(s.forms))
	for form := range s.forms {
		forms = append(forms, form)
	}
	sort.Slice(forms, func(i, j int) bool {
		if len(forms[i]) != len(forms[j]) {
			return len(forms[i]) > len(forms[j])
		}
		return forms[i] < forms[j]
	})
	return forms
}

// encodings returns the forms in which a value appears in captured text.
func encodings(value string) []string {
	forms := []string{value}
	if escaped := url.QueryEscape(value); escaped != value {
		forms = append(forms, escaped)
	}
	if encoded := base64.StdEncoding.EncodeToString([]byte(value)); encoded != value {
		forms = append(forms, encoded)
	}
	if encoded := base64.RawURLEncoding.EncodeToString([]byte(value)); encoded != value {
		forms = append(forms, encoded)
	}
	return forms
}
