// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package predicate

import (
	"testing"

	"github.com/ayode-institute/sassaby/internal/jsonvalue"
)

func record(t *testing.T, text string) any {
	t.Helper()
	values, err := jsonvalue.Parse([]byte(text))
	if err != nil {
		t.Fatalf("parse record: %v", err)
	}
	if len(values) != 1 {
		t.Fatalf("record has %d values", len(values))
	}
	return values[0]
}

func TestMatches(t *testing.T) {
	value := record(t, `{"issue":"ayode-institute/codermerlin.academy-backend#8591","ticket":11,"state":"failed","action":"failed","alive":false,"note":null,"nested":{"step":"deployed-1"},"ratio":1.10}`)
	for _, tc := range []struct {
		expr string
		want bool
	}{
		{`.issue = "ayode-institute/codermerlin.academy-backend#8591"`, true},
		{`.issue = 'ayode-institute/codermerlin.academy-backend#8591'`, true},
		{`.issue = "other"`, false},
		{`.issue != "other"`, true},
		{`.issue != "ayode-institute/codermerlin.academy-backend#8591"`, false},
		{`.ticket = 11`, true},
		{`.ticket = 11.0`, true},
		{`.ticket = 1.1e1`, true},
		{`.ticket = 12`, false},
		{`.ratio = 1.1`, true},
		{`.state = "failed" and .action = "failed"`, true},
		{`.state = "failed" and .action = "done"`, false},
		{`.state = "done" or .ticket = 11`, true},
		{`(.state = "done" or .ticket = 12) and .action = "failed"`, false},
		{`(.state = "failed" or .ticket = 12) and .action = "failed"`, true},
		{`.alive = false`, true},
		{`.note = null`, true},
		{`.missing = "x"`, false},
		{`.missing != "x"`, true},
		{`.nested.step = "deployed-1"`, true},
		{`.nested.step = "deployed-2"`, false},
		{`select(.ticket = 11)`, true},
		{`select(.ticket = 12)`, false},
	} {
		p, err := Parse(tc.expr)
		if err != nil {
			t.Errorf("Parse(%q): %v", tc.expr, err)
			continue
		}
		if got := p.Match(value); got != tc.want {
			t.Errorf("Match(%q) = %t, want %t", tc.expr, got, tc.want)
		}
	}
}

// A missing field is not an error and does not crash the evaluator.
func TestMissingPath(t *testing.T) {
	p, err := Parse(`.nested.missing = "x"`)
	if err != nil {
		t.Fatal(err)
	}
	if p.Match(record(t, `{"nested":{}}`)) {
		t.Fatal("a missing field matched")
	}
	if p.Match(record(t, `{}`)) {
		t.Fatal("an absent object matched")
	}
}

func TestParseErrors(t *testing.T) {
	for _, expr := range []string{
		``,
		`   `,
		`select`,
		`select(`,
		`select(.ticket = 1`,
		`.ticket`,
		`.ticket =`,
		`.ticket ==`,
		`.ticket ! 1`,
		`.ticket <> 1`,
		`.ticket = not-a-literal`,
		`.ticket = "unterminated`,
		`.ticket = 'unterminated`,
		`.ticket = 01`,
		`.ticket = 1.`,
		`.ticket = 1e`,
		`. = "x"`,
		`.ticket = 1 trailing`,
		`and`,
		`.ticket = 1 and`,
		`(.ticket = 1`,
		`.ticket = 1)`,
	} {
		if _, err := Parse(expr); err == nil {
			t.Errorf("Parse(%q) succeeded, want a refusal", expr)
		}
	}
}
