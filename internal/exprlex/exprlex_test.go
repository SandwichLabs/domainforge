package exprlex

import (
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/stretchr/testify/assert"
)

func TestRoles(t *testing.T) {
	src := `size(name) > 0 && total == 1.5e2 || x == "a\"b" in ['x']`
	roles := Roles([]rune(src))
	at := func(sub string) uint8 { return roles[len([]rune(src[:strings.Index(src, sub)]))] }
	assert.Equal(t, Func, at("size"))
	assert.Equal(t, Ident, at("name"))
	assert.Equal(t, Op, at(">"))
	assert.Equal(t, Number, at("0 &&"))
	assert.Equal(t, Number, at("1.5e2"))
	assert.Equal(t, String, at(`"a\"b"`))
	assert.Equal(t, String, at(`b" in`), "an escaped quote stays in the string")
	assert.Equal(t, Op, at("in ["))
	assert.Empty(t, Roles(nil))
	assert.Equal(t, []uint8{String, String}, Roles([]rune(`"a`)), "an open string runs to the end")
}

func TestInStringAndToken(t *testing.T) {
	assert.True(t, InString([]rune(`status == 'dr`)))
	assert.False(t, InString([]rune(`"it's" && x`)))
	assert.False(t, InString([]rune(`'a\'b' && x`)))
	r := []rune("x && self.to")
	assert.Equal(t, 5, TokenStart(r, len(r)))
	assert.Equal(t, 0, TokenStart(r, -3))
}

// The cases where the editors' lexer used to differ from CEL (and from
// the trace's scanner): the roles, as one digit per rune, and InString at
// the end of the text.
func TestExactRules(t *testing.T) {
	roles := func(s string) string {
		var b strings.Builder
		for _, r := range Roles([]rune(s)) {
			b.WriteByte('0' + r)
		}
		return b.String()
	}
	for _, c := range []struct {
		name, src, roles string
		in               bool
	}{
		{"a raw string's backslash escapes nothing", `r"\" + x`, "44440301", false},
		{"a raw string closes at its quote", `r"\"`, "4444", false},
		{"a backslash escapes outside raw strings", `"\" + x`, "4444444", true},
		{"a triple quote holds single quotes", `'''a'b''' == x`, "44444444403301", false},
		{"an open triple quote is a string", `'''a'`, "44444", true},
		{"a // comment is plain", `x // "y`, "1000000", false},
		{"a quote after a comment's line ends opens a string", "x // c\n'y", "100000044", true},
		{"byte and raw-byte prefixes are part of the string", `b"x" + rb'y'`, "444403044444", false},
		{"a backquoted name is one identifier", "a.`b-c`", "1311111", false},
		{"identifiers are ASCII", "é == 1", "303305", false},
		{"a function name with a space before (", "size (x)", "22220313", false},
		{"a dot after a closer selects", "(x).5", "31335", false},
		{"tabs and line breaks are plain", "a\tb\nc", "10101", false},
		{"an exponent needs its digits", "1e", "51", false},
		{"an exponent with its digits", "1e5 + 2E-3", "5550305555", false},
		{"a second point selects", "1.5.6", "55535", false},
		{"a comment ends at its line", "x // c\ny", "10000001", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.roles, roles(c.src))
			assert.Equal(t, c.in, InString([]rune(c.src)))
		})
	}
	r := []rune("x && é")
	assert.Equal(t, len(r), TokenStart(r, len(r)), "é is not an identifier rune")
}

// The scanner's tokens: spans in code points, brackets paired, an unclosed
// string marked.
func TestScan(t *testing.T) {
	toks := Scan([]rune(`f(a[0], "é) // x`))
	kinds := make([]Kind, len(toks))
	for i, tk := range toks {
		kinds[i] = tk.Kind
	}
	assert.Equal(t, []Kind{TokIdent, TokOpen, TokIdent, TokOpen, TokNumber, TokClose, TokOther, TokString}, kinds)
	assert.Equal(t, -1, toks[1].Match, "the ( is never closed")
	assert.Equal(t, 5, toks[3].Match)
	assert.Equal(t, 3, toks[5].Match)
	assert.True(t, toks[7].Unclosed)
	assert.Equal(t, Token{Start: 8, End: 16, Kind: TokString, Match: -1, Unclosed: true}, toks[7])
	assert.Equal(t, 2, TokenAt(toks, 2))
	assert.Equal(t, -1, TokenAt(toks, 7), "between tokens")
	assert.Empty(t, Scan(nil))
}

// LexUTF16 counts in UTF-16 units: a rune past the BMP takes two, and the
// cursor and the token start are units too.
func TestLexUTF16(t *testing.T) {
	l := LexUTF16("😀 == ab", 8)
	assert.Equal(t, 8, len(l.Roles), "the emoji is two units")
	assert.Equal(t, "ab", l.Token)
	assert.Equal(t, 6, l.TokenStart)
	assert.False(t, l.InString)
	l = LexUTF16("x == 'self.t", 12)
	assert.True(t, l.InString)
	l = LexUTF16("self.to && y", 7)
	assert.Equal(t, "self.to", l.Token)
	assert.Equal(t, 0, l.TokenStart)
	assert.Equal(t, "", LexUTF16("", 0).Roles)
}

// LexUTF16 takes the page's input: any text and any cursor. The roles have
// one digit per UTF-16 unit, and the token is in range, before the cursor.
func FuzzLexUTF16(f *testing.F) {
	for _, s := range []string{"", "self.total", "😀😀 x", "'open", "\"a\\\"b\" in ['x']", "�.‮", strings.Repeat("a.", 300)} {
		for _, c := range []int{-5, 0, 1, 3, 1 << 30} {
			f.Add(s, c)
		}
	}
	f.Fuzz(func(t *testing.T, s string, cursor int) {
		l := LexUTF16(s, cursor)
		r := []rune(s)
		for pos := 0; pos <= len(r) && pos < 64; pos++ {
			if _, quiet := lex(r, pos); quiet != InLiteral(r[:pos]) {
				t.Fatalf("lex at %d of %q: %v, InLiteral %v", pos, s, quiet, !quiet)
			}
		}
		units := len(utf16.Encode([]rune(s)))
		if len(l.Roles) != units {
			t.Fatalf("%d roles for %d units", len(l.Roles), units)
		}
		for _, r := range l.Roles {
			if r < '0' || r > '5' {
				t.Fatalf("role %q", r)
			}
		}
		if l.TokenStart < 0 || l.TokenStart > units || len(utf16.Encode([]rune(l.Token)))+l.TokenStart > units {
			t.Fatalf("token %q at %d of %d units", l.Token, l.TokenStart, units)
		}
	})
}

// The cursor's place, from the one pass: inside a string or a // comment
// completion offers nothing.
func TestInLiteral(t *testing.T) {
	for _, c := range []struct {
		src string
		in  bool
	}{
		{"x // it's self.a", true},
		{"x // c\nself.a", false},
		{"x /", false},
		{"x //", true},
		{"'a' + self.a", false},
		{"'a + self.a", true},
		{"r'''a'", true},
		{"''", false},
	} {
		assert.Equal(t, c.in, InLiteral([]rune(c.src)), c.src)
		assert.Equal(t, c.in, LexUTF16(c.src, 1<<30).InString, c.src)
	}
	assert.False(t, InString([]rune("x // it's")), "a comment is not a string")
	assert.False(t, LexUTF16("x // it's self.a", 2).InString, "the cursor before the comment")
}

// lexSample is 4000 characters of every kind of token, comments too.
var lexSample = strings.Repeat(`self.total > 0 && size(name) == 3 || 'it\'s' in tags // c`+"\n", 70)[:4000]

// The editors lex on every keystroke (in wasm too): one pass, and a fixed
// number of allocations whatever the text's length (the runes, the roles,
// the roles' text, the token).
func TestLexUTF16Allocs(t *testing.T) {
	n := testing.AllocsPerRun(20, func() { _ = LexUTF16(lexSample, 2000) })
	assert.LessOrEqual(t, n, 4.0)
}

func BenchmarkLexUTF16(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		_ = LexUTF16(lexSample, 2000)
	}
}
