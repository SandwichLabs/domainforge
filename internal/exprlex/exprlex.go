// Package exprlex is the expression editor's lexer, shared by the TUI and
// the browser playground (through the wasm bridge): it gives each rune of a
// CEL expression a highlight role and finds the field path before a cursor
// for completion. It is pure and approximate (it never parses):
// identifiers, functions and macros (an identifier before "("), operators
// and punctuation, string and number literals and the literal keywords.
// Plain Go; builds for js.
package exprlex

import (
	"strings"
	"unicode"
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

// IsIdentStart and IsIdentPart are the runes an identifier starts with
// and continues with.
func IsIdentStart(r rune) bool { return r == '_' || unicode.IsLetter(r) }
func IsIdentPart(r rune) bool  { return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) }

// Roles gives each rune of s its role.
func Roles(s []rune) []uint8 {
	roles := make([]uint8, len(s))
	for i := 0; i < len(s); {
		r := s[i]
		var j int
		var role uint8
		switch {
		case r == '"' || r == '\'':
			j, role = stringEnd(s, i), String
		case unicode.IsDigit(r) || (r == '.' && i+1 < len(s) && unicode.IsDigit(s[i+1]) && (i == 0 || !IsIdentPart(s[i-1]))):
			j, role = numberEnd(s, i), Number
		case IsIdentStart(r):
			j, role = identEnd(s, i)
		case r == ' ':
			i++
			continue
		default:
			j, role = i+1, Op
		}
		for k := i; k < j; k++ {
			roles[k] = role
		}
		i = j
	}
	return roles
}

// stringEnd is where the string literal at i ends (after its closing
// quote, or at the end of s).
func stringEnd(s []rune, i int) int {
	q, j := s[i], i+1
	for j < len(s) && s[j] != q {
		if s[j] == '\\' && j+1 < len(s) {
			j++
		}
		j++
	}
	return min(j+1, len(s))
}

// InString reports whether the end of r (the cursor) is inside a string
// literal, as the lexer reads them: a quote opens one that only the same
// quote closes, a backslash escapes the next rune, so "it's" and 'a\'b'
// are closed.
func InString(r []rune) bool {
	for i := 0; i < len(r); i++ {
		if r[i] != '"' && r[i] != '\'' {
			continue
		}
		q, j := r[i], i+1
		for j < len(r) && r[j] != q {
			if r[j] == '\\' {
				j++
			}
			j++
		}
		if j >= len(r) {
			return true // no closing quote before the cursor
		}
		i = j
	}
	return false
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

// numberEnd is where the number literal at i ends: digits, a point, an
// exponent with its sign, a u suffix, hex digits after 0x.
func numberEnd(s []rune, i int) int {
	j := i
	hex := false
	for j < len(s) {
		c := s[j]
		switch {
		case unicode.IsDigit(c) || c == '.' || c == 'u':
		case c == 'x' && j == i+1 && s[i] == '0':
			hex = true
		case c == 'e' || c == 'E':
		case (c == '+' || c == '-') && j > i && (s[j-1] == 'e' || s[j-1] == 'E') && !hex:
		case hex && strings.ContainsRune("abcdefABCDEF", c):
		default:
			return j
		}
		j++
	}
	return j
}

// identEnd is where the identifier at i ends, and its role: a literal
// keyword, the in operator, a function (before "("), else an identifier.
func identEnd(s []rune, i int) (int, uint8) {
	j := i
	for j < len(s) && IsIdentPart(s[j]) {
		j++
	}
	k := j
	for k < len(s) && s[k] == ' ' {
		k++
	}
	switch word := string(s[i:j]); {
	case word == "true" || word == "false" || word == "null":
		return j, Number
	case word == "in":
		return j, Op
	case k < len(s) && s[k] == '(':
		return j, Func
	}
	return j, Ident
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
