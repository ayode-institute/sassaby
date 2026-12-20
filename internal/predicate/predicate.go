// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

// Package predicate parses the constrained selection language Sassaby uses for
// predicate reads and deletes.
//
// The language is deliberately smaller than jq: a comparison is a dotted field
// path, an equality or inequality operator, and a string, number, boolean or
// null literal. Comparisons combine with "and", "or" and parentheses, and an
// optional outer select(...) wrapper is accepted for familiarity. There are no
// functions, arithmetic, regular expressions, pipes or code execution.
package predicate

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/ayode-institute/sassaby/internal/jsonvalue"
)

// Predicate is one parsed selection expression. A zero Predicate matches
// nothing; Parse never returns a usable zero value with an error.
type Predicate struct {
	root expression
}

// Match reports whether a decoded record satisfies the predicate.
func (p Predicate) Match(value any) bool {
	if p.root == nil {
		return false
	}
	return p.root.match(value)
}

// ParseError names the byte at which an expression was refused.
type ParseError struct {
	Pos     int
	Message string
}

func (e *ParseError) Error() string {
	return fmt.Sprintf("predicate at byte %d: %s", e.Pos, e.Message)
}

// Parse parses one selection expression.
func Parse(input string) (Predicate, error) {
	p := &parser{text: input, pos: 0}
	p.skip()
	if p.tryKeyword("select") {
		p.skip()
		if !p.consume('(') {
			return Predicate{}, p.errorf("select must be followed by '('")
		}
		root, err := p.parseOr()
		if err != nil {
			return Predicate{}, err
		}
		p.skip()
		if !p.consume(')') {
			return Predicate{}, p.errorf("missing ')' after select")
		}
		p.skip()
		if !p.eof() {
			return Predicate{}, p.errorf("unexpected trailing input")
		}
		return Predicate{root: root}, nil
	}
	root, err := p.parseOr()
	if err != nil {
		return Predicate{}, err
	}
	p.skip()
	if !p.eof() {
		return Predicate{}, p.errorf("unexpected trailing input")
	}
	return Predicate{root: root}, nil
}

type expression interface {
	match(any) bool
}

type binary struct {
	op          string
	left, right expression
}

func (b binary) match(value any) bool {
	if b.op == "or" {
		return b.left.match(value) || b.right.match(value)
	}
	return b.left.match(value) && b.right.match(value)
}

type comparison struct {
	path    []string
	negate  bool
	literal literal
}

func (c comparison) match(value any) bool {
	got, ok := lookup(value, c.path)
	equal := ok && c.literal.equal(got)
	if c.negate {
		return !equal
	}
	return equal
}

type literalKind uint8

const (
	literalString literalKind = iota
	literalNumber
	literalBool
	literalNull
)

type literal struct {
	kind   literalKind
	text   string
	canon  string
	truthy bool
}

func (l literal) equal(value any) bool {
	switch l.kind {
	case literalString:
		got, ok := value.(string)
		return ok && got == l.text
	case literalNumber:
		got, ok := value.(json.Number)
		return ok && canonicalNumber(string(got)) == l.canon
	case literalBool:
		got, ok := value.(bool)
		return ok && got == l.truthy
	case literalNull:
		return value == nil
	default:
		return false
	}
}

// canonicalNumber normalises a JSON number with the same exact-decimal rules the
// store uses, so 11, 11.0 and 1.1e1 compare equal.
func canonicalNumber(number string) string {
	return string(jsonvalue.Canonical(json.Number(number)))
}

func lookup(value any, path []string) (any, bool) {
	current := value
	for _, name := range path {
		object, ok := current.(map[string]any)
		if !ok {
			return nil, false
		}
		current, ok = object[name]
		if !ok {
			return nil, false
		}
	}
	return current, true
}

type parser struct {
	text string
	pos  int
}

func (p *parser) errorf(format string, args ...any) error {
	return &ParseError{Pos: p.pos, Message: fmt.Sprintf(format, args...)}
}

func (p *parser) eof() bool { return p.pos >= len(p.text) }

func (p *parser) peek() byte {
	if p.eof() {
		return 0
	}
	return p.text[p.pos]
}

func (p *parser) consume(want byte) bool {
	if p.peek() != want {
		return false
	}
	p.pos++
	return true
}

func (p *parser) skip() {
	for !p.eof() {
		switch p.text[p.pos] {
		case ' ', '\t', '\r', '\n':
			p.pos++
		default:
			return
		}
	}
}

// tryKeyword consumes an exact lower-case keyword when it ends at a word
// boundary. It is used where a path cannot start, so "and" and "or" cannot be
// confused with field names.
func (p *parser) tryKeyword(word string) bool {
	if !strings.HasPrefix(p.text[p.pos:], word) {
		return false
	}
	end := p.pos + len(word)
	if end < len(p.text) && isNameByte(p.text[end]) {
		return false
	}
	p.pos = end
	return true
}

func isNameByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-'
}

func (p *parser) parseOr() (expression, error) {
	left, err := p.parseAnd()
	if err != nil {
		return nil, err
	}
	for {
		p.skip()
		if !p.tryKeyword("or") {
			return left, nil
		}
		right, err := p.parseAnd()
		if err != nil {
			return nil, err
		}
		left = binary{op: "or", left: left, right: right}
	}
}

func (p *parser) parseAnd() (expression, error) {
	left, err := p.parseUnary()
	if err != nil {
		return nil, err
	}
	for {
		p.skip()
		if !p.tryKeyword("and") {
			return left, nil
		}
		right, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		left = binary{op: "and", left: left, right: right}
	}
}

func (p *parser) parseUnary() (expression, error) {
	p.skip()
	if p.consume('(') {
		inner, err := p.parseOr()
		if err != nil {
			return nil, err
		}
		p.skip()
		if !p.consume(')') {
			return nil, p.errorf("missing ')'")
		}
		return inner, nil
	}
	return p.parseComparison()
}

func (p *parser) parseComparison() (expression, error) {
	path, err := p.parsePath()
	if err != nil {
		return nil, err
	}
	p.skip()
	negate := false
	switch {
	case p.consume('!'):
		if !p.consume('=') {
			return nil, p.errorf("expected '=' after '!'")
		}
		negate = true
	case p.peek() == '=':
		p.pos++
		// Accept jq's == spelling as well as the single =.
		p.consume('=')
	default:
		return nil, p.errorf("expected '=' or '!='")
	}
	p.skip()
	lit, err := p.parseLiteral()
	if err != nil {
		return nil, err
	}
	return comparison{path: path, negate: negate, literal: lit}, nil
}

func (p *parser) parsePath() ([]string, error) {
	p.skip()
	if !p.consume('.') {
		return nil, p.errorf("expected a field path beginning with '.'")
	}
	var path []string
	for {
		start := p.pos
		if p.eof() || !isNameByte(p.peek()) {
			return nil, p.errorf("expected a field name after '.'")
		}
		for !p.eof() && isNameByte(p.peek()) {
			p.pos++
		}
		path = append(path, p.text[start:p.pos])
		if p.peek() != '.' {
			return path, nil
		}
		p.pos++
	}
}

func (p *parser) parseLiteral() (literal, error) {
	if p.eof() {
		return literal{}, p.errorf("expected a string, number, boolean or null")
	}
	switch p.peek() {
	case '"':
		start := p.pos
		p.pos++
		escaped := false
		for !p.eof() {
			c := p.text[p.pos]
			p.pos++
			if escaped {
				escaped = false
				continue
			}
			switch c {
			case '\\':
				escaped = true
			case '"':
				raw := p.text[start:p.pos]
				var value string
				if err := json.Unmarshal([]byte(raw), &value); err != nil {
					return literal{}, p.errorf("invalid string literal: %v", err)
				}
				return literal{kind: literalString, text: value}, nil
			}
		}
		return literal{}, p.errorf("unterminated string literal")
	case '\'':
		p.pos++
		var value strings.Builder
		for !p.eof() {
			c := p.text[p.pos]
			p.pos++
			if c == '\\' && !p.eof() {
				next := p.text[p.pos]
				p.pos++
				value.WriteByte(next)
				continue
			}
			if c == '\'' {
				return literal{kind: literalString, text: value.String()}, nil
			}
			value.WriteByte(c)
		}
		return literal{}, p.errorf("unterminated string literal")
	}
	start := p.pos
	if p.peek() == '-' || p.peek() >= '0' && p.peek() <= '9' {
		p.scanNumber()
		text := p.text[start:p.pos]
		if !validNumber(text) {
			return literal{}, p.errorf("invalid number literal %q", text)
		}
		return literal{kind: literalNumber, text: text, canon: canonicalNumber(text)}, nil
	}
	for !p.eof() && isNameByte(p.peek()) {
		p.pos++
	}
	switch text := p.text[start:p.pos]; text {
	case "true":
		return literal{kind: literalBool, truthy: true}, nil
	case "false":
		return literal{kind: literalBool}, nil
	case "null":
		return literal{kind: literalNull}, nil
	case "":
		return literal{}, p.errorf("expected a string, number, boolean or null")
	default:
		return literal{}, p.errorf("unknown literal %q", text)
	}
}

func (p *parser) scanNumber() {
	p.consume('-')
	for !p.eof() && p.peek() >= '0' && p.peek() <= '9' {
		p.pos++
	}
	if p.consume('.') {
		for !p.eof() && p.peek() >= '0' && p.peek() <= '9' {
			p.pos++
		}
	}
	if p.consume('e') || p.consume('E') {
		p.consume('+')
		p.consume('-')
		for !p.eof() && p.peek() >= '0' && p.peek() <= '9' {
			p.pos++
		}
	}
}

// validNumber checks the scanner's token against JSON's number grammar without
// accepting a trailing character that belongs to the next token.
func validNumber(text string) bool {
	if text == "" {
		return false
	}
	if text[0] == '-' {
		text = text[1:]
	}
	if text == "" {
		return false
	}
	if text[0] == '0' {
		text = text[1:]
		if text != "" && text[0] >= '0' && text[0] <= '9' {
			return false
		}
	} else {
		for len(text) > 0 && text[0] >= '0' && text[0] <= '9' {
			text = text[1:]
		}
	}
	if strings.HasPrefix(text, ".") {
		text = text[1:]
		if text == "" || text[0] < '0' || text[0] > '9' {
			return false
		}
		for len(text) > 0 && text[0] >= '0' && text[0] <= '9' {
			text = text[1:]
		}
	}
	if len(text) > 0 && (text[0] == 'e' || text[0] == 'E') {
		text = text[1:]
		if len(text) > 0 && (text[0] == '+' || text[0] == '-') {
			text = text[1:]
		}
		if text == "" || text[0] < '0' || text[0] > '9' {
			return false
		}
		for len(text) > 0 && text[0] >= '0' && text[0] <= '9' {
			text = text[1:]
		}
	}
	return text == ""
}
