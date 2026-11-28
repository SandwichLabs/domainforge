package textsafe

import (
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEcho(t *testing.T) {
	for _, c := range []struct {
		in   string
		max  int
		want string
	}{
		{"plain", 40, `"plain"`},
		{"", 40, `""`},
		{`say "hi" \ there`, 40, `"say \"hi\" \\ there"`},
		{"abcdef", 3, `"abc…"`},
		{"abcdef", 0, `"…"`},
		{"abcdef", -1, `"…"`},
		{"abc", 3, `"abc"`},
		// A cut never splits a rune: é is two bytes, € three.
		{"aé", 2, `"a…"`},
		{"aéb", 3, `"aé…"`},
		{"a€b", 2, `"a…"`},
		{"a€b", 3, `"a…"`},
		{"a€b", 4, `"a€…"`},
		{"😀😀", 5, `"😀…"`},
		// Controls, format characters and invalid bytes read as escapes.
		{"esc\x1b[31mred", 40, `"esc\x1b[31mred"`},
		{"bidi\u202eevil", 40, `"bidi\u202eevil"`},
		{"zero\u200bwidth", 40, `"zero\u200bwidth"`},
		{"nl\nx\ty", 40, `"nl\nx\ty"`},
		{"bad\xc3", 40, `"bad\xc3"`},
		{"\xc3\xa9\xc3", 2, `"é…"`},
		{"ab\x80\x80\x80\x80\x80", 4, `"ab\x80\x80…"`},
	} {
		assert.Equal(t, c.want, Echo(c.in, c.max), "Echo(%q, %d)", c.in, c.max)
	}
}

// FuzzEcho: valid UTF-8 or not, bidirectional controls or not, the echo
// is valid printable UTF-8 that unquotes to the text itself when it fits,
// else to its longest prefix within max bytes that splits no rune, then
// "…".
func FuzzEcho(f *testing.F) {
	for _, s := range []string{"", "plain", "aé", "a€b", "😀😀", "bidi\u202eevil", "\x1b[2J", "bad\xc3", "\xff\xfe", "\x80\x80\x80\x80", "a\u2028b", `"\`} {
		for _, n := range []int{0, 1, 2, 3, 40} {
			f.Add(s, n)
		}
	}
	f.Fuzz(func(t *testing.T, s string, n int) {
		n %= 300
		got := Echo(s, n)
		require.True(t, utf8.ValidString(got), "%q", got)
		for _, r := range got {
			require.True(t, strconv.IsPrint(r), "%q holds %U", got, r)
		}
		u, err := strconv.Unquote(got)
		require.NoError(t, err, got)
		if len(s) <= max(n, 0) {
			require.Equal(t, s, u)
			return
		}
		head, ok := strings.CutSuffix(u, "…")
		require.True(t, ok, "a cut text ends in …: %q", u)
		require.True(t, strings.HasPrefix(s, head), "%q is a prefix of %q", head, s)
		require.LessOrEqual(t, len(head), max(n, 0))
		require.Greater(t, len(head), max(n, 0)-utf8.UTFMax, "the cut backs up less than a rune")
		if utf8.ValidString(s) {
			require.True(t, utf8.ValidString(head), "a valid text is cut on a rune boundary")
		}
	})
}

func TestClipRunes(t *testing.T) {
	assert.Equal(t, "abc", ClipRunes("abc", 3))
	assert.Equal(t, "ab…", ClipRunes("abcd", 3))
	assert.Equal(t, "éé…", ClipRunes("éééé", 3), "code points, not bytes")
	assert.Equal(t, "…", ClipRunes("abc", 0), "n is at least 1")
	assert.Equal(t, "…", ClipRunes("abc", -5))
}
