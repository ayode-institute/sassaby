// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

// Package jsonvalue implements exact-decimal canonical JSON and strict input validation.
package jsonvalue

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

func ValidKey(s string) bool { return !strings.HasPrefix(s, "_") && !strings.ContainsAny(s, "@=[]/") }

// Parse accepts a stream of JSON values. Only a final system metadata record is removed.
func Parse(b []byte) ([]any, error) {
	b = bytes.TrimPrefix(b, []byte{0xef, 0xbb, 0xbf})
	if !utf8.Valid(b) {
		return nil, fmt.Errorf("invalid UTF-8")
	}
	if err := checkStrings(b); err != nil {
		return nil, err
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	var values []any
	for {
		var raw json.RawMessage
		err := d.Decode(&raw)
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		item := json.NewDecoder(bytes.NewReader(raw))
		item.UseNumber()
		v, err := decode(item, 0)
		if err != nil {
			return nil, err
		}
		values = append(values, v)
	}

	if len(values) > 0 {
		if IsMetadata(values[len(values)-1]) {
			values = values[:len(values)-1]
		}
	}
	for _, v := range values {
		if err := validate(v); err != nil {
			return nil, err
		}
	}
	return values, nil
}
func IsMetadata(v any) bool {
	m, ok := v.(map[string]any)
	if !ok || len(m) != 1 {
		return false
	}
	_, ok = m["_metadata"]
	return ok
}
func Version(b []byte) string {
	var m struct {
		Metadata struct {
			Version string `json:"fileVersion"`
		} `json:"_metadata"`
	}
	if json.Unmarshal(b, &m) != nil {
		return ""
	}
	v := m.Metadata.Version
	// Tokens are SHA-256 hex in this implementation. Unknown/malformed trailers are repaired.
	if len(v) != 64 {
		return ""
	}
	for _, c := range v {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return ""
		}
	}
	return v
}
func decode(d *json.Decoder, depth int) (any, error) {
	if depth > 1024 {
		return nil, fmt.Errorf("nesting exceeds 1024")
	}
	t, e := d.Token()
	if e != nil {
		return nil, e
	}
	delim, ok := t.(json.Delim)
	if !ok {
		return t, nil
	}
	switch delim {
	case '{':
		m := map[string]any{}
		for d.More() {
			t, e := d.Token()
			if e != nil {
				return nil, e
			}
			k, ok := t.(string)
			if !ok {
				return nil, fmt.Errorf("invalid key")
			}
			if _, ok = m[k]; ok {
				return nil, fmt.Errorf("duplicate key %q", k)
			}
			v, e := decode(d, depth+1)
			if e != nil {
				return nil, e
			}
			m[k] = v
		}
		t, e = d.Token()
		if e != nil || t != json.Delim('}') {
			return nil, fmt.Errorf("incomplete object")
		}
		return m, nil
	case '[':
		a := []any{}
		for d.More() {
			v, e := decode(d, depth+1)
			if e != nil {
				return nil, e
			}
			a = append(a, v)
		}
		t, e = d.Token()
		if e != nil || t != json.Delim(']') {
			return nil, fmt.Errorf("incomplete array")
		}
		return a, nil
	}
	return nil, fmt.Errorf("unexpected delimiter")
}
func validate(v any) error {
	switch x := v.(type) {
	case map[string]any:
		for k, v := range x {
			if !ValidKey(k) {
				return fmt.Errorf("reserved key %q", k)
			}
			if e := validate(v); e != nil {
				return e
			}
		}
	case []any:
		for _, v := range x {
			if e := validate(v); e != nil {
				return e
			}
		}
	}
	return nil
}

// Check JSON escapes before encoding/json can replace unpaired surrogates with U+FFFD.
func checkStrings(b []byte) error {
	for i := 0; i < len(b); i++ {
		if b[i] != '"' {
			continue
		}
		i++
		for ; i < len(b) && b[i] != '"'; i++ {
			if b[i] != '\\' {
				continue
			}
			i++
			if i >= len(b) {
				break
			}
			if b[i] != 'u' {
				continue
			}
			if i+4 >= len(b) {
				return fmt.Errorf("incomplete unicode escape")
			}
			n, e := strconv.ParseUint(string(b[i+1:i+5]), 16, 16)
			if e != nil {
				return e
			}
			i += 4
			if n >= 0xdc00 && n <= 0xdfff {
				return fmt.Errorf("lone low surrogate")
			}
			if n >= 0xd800 && n <= 0xdbff {
				if i+6 >= len(b) || b[i+1] != '\\' || b[i+2] != 'u' {
					return fmt.Errorf("lone high surrogate")
				}
				v, e := strconv.ParseUint(string(b[i+3:i+7]), 16, 16)
				if e != nil || v < 0xdc00 || v > 0xdfff {
					return fmt.Errorf("invalid surrogate pair")
				}
				i += 6
			}
		}
	}
	return nil
}
func String(raw string) (string, error) {
	if !utf8.ValidString(raw) {
		return "", fmt.Errorf("invalid UTF-8")
	}
	if e := checkStrings([]byte(raw)); e != nil {
		return "", e
	}
	var s string
	e := json.Unmarshal([]byte(raw), &s)
	return s, e
}
func Canonical(v any) []byte { var b bytes.Buffer; write(&b, v); return b.Bytes() }
func Lines(v []any) []byte {
	var b bytes.Buffer
	for _, x := range v {
		write(&b, x)
		b.WriteByte('\n')
	}
	return b.Bytes()
}
func write(b *bytes.Buffer, v any) {
	switch x := v.(type) {
	case nil:
		b.WriteString("null")
	case bool:
		if x {
			b.WriteString("true")
		} else {
			b.WriteString("false")
		}
	case json.Number:
		b.WriteString(number(string(x)))
	case string:
		var s bytes.Buffer
		e := json.NewEncoder(&s)
		e.SetEscapeHTML(false)
		_ = e.Encode(x)
		b.Write(bytes.TrimSuffix(s.Bytes(), []byte{'\n'}))
	case []any:
		b.WriteByte('[')
		for i, v := range x {
			if i > 0 {
				b.WriteByte(',')
			}
			write(b, v)
		}
		b.WriteByte(']')
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		b.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				b.WriteByte(',')
			}
			write(b, k)
			b.WriteByte(':')
			write(b, x[k])
		}
		b.WriteByte('}')
	default:
		panic(fmt.Sprintf("unsupported JSON type %T", v))
	}
}
func number(s string) string {
	sign := ""
	if s[0] == '-' {
		sign = "-"
		s = s[1:]
	}
	exp := new(big.Int)
	if i := strings.IndexAny(s, "eE"); i >= 0 {
		exp.SetString(strings.TrimPrefix(s[i+1:], "+"), 10)
		s = s[:i]
	}
	if i := strings.IndexByte(s, '.'); i >= 0 {
		exp.Sub(exp, big.NewInt(int64(len(s)-i-1)))
		s = s[:i] + s[i+1:]
	}
	s = strings.TrimLeft(s, "0")
	if s == "" {
		return "0"
	}
	n := len(s)
	s = strings.TrimRight(s, "0")
	exp.Add(exp, big.NewInt(int64(n-len(s))))
	magnitude := new(big.Int).Add(exp, big.NewInt(int64(len(s)-1)))
	if magnitude.Cmp(big.NewInt(-6)) >= 0 && magnitude.Cmp(big.NewInt(21)) < 0 {
		point := int(magnitude.Int64()) + 1
		if point <= 0 {
			return sign + "0." + strings.Repeat("0", -point) + s
		}
		if point >= len(s) {
			return sign + s + strings.Repeat("0", point-len(s))
		}
		return sign + s[:point] + "." + s[point:]
	}
	mantissa := s[:1]
	if len(s) > 1 {
		mantissa += "." + s[1:]
	}
	return sign + mantissa + "e" + magnitude.String()
}
