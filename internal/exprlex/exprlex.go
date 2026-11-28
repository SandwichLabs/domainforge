// Package exprlex is the expression editor's lexer, shared by the TUI and
// the browser playground (through the wasm bridge): it gives each rune of a
// CEL expression a highlight role and finds the field path before a cursor
// for completion. It is pure and exact about tokens (Scan reads them as CEL
// does: // comments, raw and byte strings, triple quotes, ASCII
// identifiers) but never parses: identifiers, functions and macros (an
// identifier before "("), operators and punctuation, string and number
// literals and the literal keywords. The spans of a trace's nodes
// (internal/expr) come from the same scanner. Plain Go; builds for js.
package exprlex

import (
	"strings"
	"unicode/utf16"
)

// Highlight roles of an expression's runes.
const (
	Plain uint8 = iota
	Ident
	Func
	Op
	String
	Number
)

// IsIdentStart and IsIdentPart are the runes a CEL identifier starts with
// and continues with: ASCII letters and _, then digits too.
func IsIdentStart(r rune) bool { return r == '_' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' }
func IsIdentPart(r rune) bool  { return IsIdentStart(r) || isDigit(r) }

// Roles gives each rune of s its role, from Scan's tokens: an identifier
// is a literal keyword (Number), the in operator (Op), a function before
// "(" (Func) or an Ident; numbers and strings (with their prefixes) keep
// theirs; every other token is an Op; whitespace and // comments are
// Plain.
func Roles(s []rune) []uint8 {
	roles := make([]uint8, len(s))
	toks := Scan(s)
	for i, t := range toks {
		role := Op
		switch t.Kind {
		case TokIdent:
			role = identRole(s, toks, i)
		case TokNumber:
			role = Number
		case TokString:
			role = String
		}
		for k := t.Start; k < t.End; k++ {
			roles[k] = role
		}
	}
	return roles
}

// identRole is the role of identifier token i: a literal keyword, the in
// operator, a function (the next token is "("), else an identifier.
func identRole(s []rune, toks []Token, i int) uint8 {
	switch string(s[toks[i].Start:toks[i].End]) {
	case "true", "false", "null":
		return Number
	case "in":
		return Op
	}
	if i+1 < len(toks) && toks[i+1].Kind == TokOpen && s[toks[i+1].Start] == '(' {
		return Func
	}
	return Ident
}

// InString reports whether the end of r (the cursor) is inside a string
// literal, as CEL reads them (Scan): the last token is a string still
// open at the end, so "it's", 'a\'b' and r"\" are closed, and a triple quote
// opens a string that only the same triple closes.
func InString(r []rune) bool {
	toks := Scan(r)
	if len(toks) == 0 {
		return false
	}
	last := toks[len(toks)-1]
	return last.Kind == TokString && last.Unclosed && last.End == len(r)
}

// TokenStart is where the field path that ends at pos starts (letters,
// digits, _ and .), for completion.
func TokenStart(r []rune, pos int) int {
	i := min(max(pos, 0), len(r))
	for i > 0 && (IsIdentPart(r[i-1]) || r[i-1] == '.') {
		i--
	}
	return i
}

// Lexed is an expression lexed for an editor that counts in UTF-16 units
// (the browser's input.value): the role of each unit as a digit, and for
// the cursor (a UTF-16 index) whether it is inside a string literal and
// where the field path before it starts (a UTF-16 index) with its text.
type Lexed struct {
	Roles      string `json:"roles"`
	InString   bool   `json:"in_string"`
	TokenStart int    `json:"token_start"`
	Token      string `json:"token"`
}

// LexUTF16 lexes s with the cursor at cursor UTF-16 units. A rune past the
// Basic Multilingual Plane takes two units and both get its role; a lone
// surrogate, which reaches Go as U+FFFD, takes one.
func LexUTF16(s string, cursor int) Lexed {
	r := []rune(s)
	roles := Roles(r)
	var b strings.Builder
	b.Grow(len(r))
	units := 0
	pos := len(r) // the cursor as a rune index
	for i, c := range r {
		if units >= cursor && pos == len(r) {
			pos = i
		}
		n := utf16.RuneLen(c)
		if n < 1 {
			n = 1
		}
		for range n {
			b.WriteByte('0' + roles[i])
		}
		units += n
	}
	start := TokenStart(r, pos)
	startUnits := 0
	for _, c := range r[:start] {
		startUnits += max(utf16.RuneLen(c), 1)
	}
	return Lexed{Roles: b.String(), InString: InString(r[:pos]), TokenStart: startUnits, Token: string(r[start:pos])}
}
