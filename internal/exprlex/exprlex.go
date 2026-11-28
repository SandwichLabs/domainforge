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

// Roles gives each rune of s its role, from the scanner's tokens: an
// identifier is a literal keyword (Number), the in operator (Op), a
// function before "(" (Func) or an Ident; numbers and strings (with their
// prefixes) keep theirs; every other token is an Op; whitespace and //
// comments are Plain.
func Roles(s []rune) []uint8 {
	roles, _ := lex(s, -1)
	return roles
}

// lex is Roles and, for pos >= 0 (a rune index), whether the cursor at
// pos is inside a string literal or a // comment (InLiteral of s[:pos]),
// in one pass over s that allocates only the roles.
func lex(s []rune, pos int) ([]uint8, bool) {
	roles := make([]uint8, len(s))
	paint := func(t Token, role uint8) {
		for k := t.Start; k < t.End; k++ {
			roles[k] = role
		}
	}
	// An identifier's role waits for the next token that is not a
	// comment: a function's is "(".
	var ident Token
	pending, quiet := false, false
	flush := func(paren bool) {
		if pending {
			paint(ident, identRole(s[ident.Start:ident.End], paren))
			pending = false
		}
	}
	sc := scanner{src: s}
	for {
		t, ok := sc.next()
		if !ok {
			flush(false)
			return roles, quiet
		}
		if t.Start < pos && pos <= t.End {
			quiet = quietIn(s, t, pos)
		}
		switch t.Kind {
		case tokComment:
			continue
		case TokIdent:
			flush(false)
			ident, pending = t, true
			continue
		}
		flush(t.Kind == TokOpen && s[t.Start] == '(')
		role := Op
		switch t.Kind {
		case TokNumber:
			role = Number
		case TokString:
			role = String
		}
		paint(t, role)
	}
}

// quietIn reports whether the cursor at pos, inside or at the end of
// token t of s, is inside a string literal or a comment as s[:pos] reads:
// a comment once its // is typed; a string as InString reads s[t.Start:pos]
// (the tokens before t are the same in s[:pos]).
func quietIn(s []rune, t Token, pos int) bool {
	switch t.Kind {
	case tokComment:
		return pos >= t.Start+2
	case TokString:
		return InString(s[t.Start:pos])
	}
	return false
}

// identRole is the role of the identifier w: a literal keyword, the in
// operator, a function (paren: the next token is "("), else an
// identifier.
func identRole(w []rune, paren bool) uint8 {
	switch {
	case word(w, "true"), word(w, "false"), word(w, "null"):
		return Number
	case word(w, "in"):
		return Op
	case paren:
		return Func
	}
	return Ident
}

// word reports whether w is the ASCII word k.
func word(w []rune, k string) bool {
	if len(w) != len(k) {
		return false
	}
	for i := range w {
		if w[i] != rune(k[i]) {
			return false
		}
	}
	return true
}

// last is r's last token, comments included, or false for none.
func last(r []rune) (Token, bool) {
	sc := scanner{src: r}
	var t Token
	found := false
	for {
		n, ok := sc.next()
		if !ok {
			return t, found
		}
		t, found = n, true
	}
}

// InString reports whether the end of r (the cursor) is inside a string
// literal, as CEL reads them: the last token is a string still open at
// the end, so "it's", 'a\'b' and r"\" are closed, and a triple quote
// opens a string that only the same triple closes.
func InString(r []rune) bool {
	t, ok := last(r)
	return ok && t.Kind == TokString && t.Unclosed && t.End == len(r)
}

// InLiteral reports whether the end of r (the cursor) is inside a string
// literal or a // comment: where completion offers nothing.
func InLiteral(r []rune) bool {
	t, ok := last(r)
	return ok && t.End == len(r) && (t.Kind == tokComment || t.Kind == TokString && t.Unclosed)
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
// the cursor (a UTF-16 index) whether it is inside a string literal or a
// // comment (InLiteral: in_string keeps its wire name), and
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
	pos, units := len(r), 0 // the cursor as a rune index
	for i, c := range r {
		if units >= cursor {
			pos = i
			break
		}
		units += max(utf16.RuneLen(c), 1)
	}
	roles, quiet := lex(r, pos)
	var b strings.Builder
	b.Grow(len(r))
	for i, c := range r {
		for range max(utf16.RuneLen(c), 1) {
			b.WriteByte('0' + roles[i])
		}
	}
	start := TokenStart(r, pos)
	startUnits := 0
	for _, c := range r[:start] {
		startUnits += max(utf16.RuneLen(c), 1)
	}
	return Lexed{Roles: b.String(), InString: quiet, TokenStart: startUnits, Token: string(r[start:pos])}
}
