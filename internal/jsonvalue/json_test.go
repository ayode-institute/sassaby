// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package jsonvalue

import (
	"strings"
	"testing"
)

func TestCanonical(t *testing.T) {
	cases := map[string]string{
		`{"z":1.00,"a":"\u0061"}`: `{"a":"a","z":1}`,
		`1e-6`:                    `0.000001`, `1e-7`: `1e-7`, `1e21`: `1e21`, `-0.000e99`: `0`,
		`123.4500e-8`: `0.0000012345`, `9007199254740993`: `9007199254740993`,
		`123456789012345678901234567890`:          `1.2345678901234567890123456789e29`,
		`0.0000000000000000001234567890123456789`: `1.234567890123456789e-19`,
		`1e9999999999999999999999999`:             `1e9999999999999999999999999`,
		`"\ud83d\ude00"`:                          `"😀"`,
		`{"é":0,"a":0,"A":0}`:                     `{"A":0,"a":0,"é":0}`,
	}
	for input, want := range cases {
		t.Run(input, func(t *testing.T) {
			v, e := Parse([]byte(input))
			if e != nil {
				t.Fatal(e)
			}
			if got := string(Canonical(v[0])); got != want {
				t.Fatalf("got %s want %s", got, want)
			}
		})
	}
}
func TestReject(t *testing.T) {
	for _, input := range []string{`{"x":1,"x":2}`, `{"a":{"x":1,"x":2}}`, `{"_x":1}`, `{"a":[{"_x":1}]}`, `{"a/b":0}`, `{"a\u002fb":0}`, `{"a=b":0}`, `{"a[b":0}`, `{"a@b":0}`, `"\uD800"`, `"\uDC00"`, `"\uD800x"`, `{"name":`, `[1,`, `"unterminated`, `true nonsense`, "\"bad\nstring\"", string([]byte{'"', 0xff, '"'})} {
		t.Run(input, func(t *testing.T) {
			if _, e := Parse([]byte(input)); e == nil {
				t.Fatal("accepted invalid input")
			}
		})
	}
}
func TestStreamAndMetadata(t *testing.T) {
	v, e := Parse([]byte("\xef\xbb\xbf{\r\n\"b\":2,\n\"a\":1}\n\ntrue\n{\"_metadata\":{\"fileVersion\":\"ignored\"}}\n"))
	if e != nil {
		t.Fatal(e)
	}
	if got := string(Lines(v)); got != "{\"a\":1,\"b\":2}\ntrue\n" {
		t.Fatal(got)
	}
	v, e = Parse([]byte("{\"_metadata\":{}}"))
	if e != nil || len(v) != 0 {
		t.Fatal(v, e)
	}
	for _, input := range []string{"", " \n\r\t"} {
		v, e = Parse([]byte(input))
		if e != nil || len(v) != 0 {
			t.Fatal(v, e)
		}
	}
}
func TestUnicodeNotNormalized(t *testing.T) {
	a, _ := Parse([]byte(`"\u00e9"`))
	b, _ := Parse([]byte(`"e\u0301"`))
	if string(Canonical(a[0])) == string(Canonical(b[0])) {
		t.Fatal("normalized Unicode")
	}
}
func TestDepthLimit(t *testing.T) {
	_, e := Parse([]byte(strings.Repeat("[", 1030) + "0" + strings.Repeat("]", 1030)))
	if e == nil {
		t.Fatal("no depth limit")
	}
}
func FuzzParse(f *testing.F) {
	for _, s := range []string{`null`, `{"x":[1,"a"]}`, `1e100`, `"\ud800"`, `{"a":`} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		v, e := Parse([]byte(s))
		if e != nil {
			return
		}
		b := Lines(v)
		again, e := Parse(b)
		if e != nil {
			t.Fatalf("canonical output invalid: %s %v", b, e)
		}
		if string(b) != string(Lines(again)) {
			t.Fatal("not idempotent")
		}
	})
}
