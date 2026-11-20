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
