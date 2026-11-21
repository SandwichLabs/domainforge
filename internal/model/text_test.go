package model

import (
	"strings"
	"testing"
	"unicode"

	"github.com/stretchr/testify/assert"
)

// needsDoubleQuotes's runes before quotedRune (frozen, verbatim): the
// same set, so no saved file changes.
func oldQuotedRune(r rune) bool {
	switch {
	case r == '\n':
	case r < 0x20, r == 0x7f, r == 0x85, r == 0x2028, r == 0x2029, r == 0xfeff:
		return true
	}
	return false
}

func TestQuotedRune_SameAsBefore(t *testing.T) {
	for r := rune(0); r <= 0x10ffff; r++ {
		if oldQuotedRune(r) != quotedRune(r) {
			t.Fatalf("U+%04X: before %v, now %v", r, oldQuotedRune(r), quotedRune(r))
		}
	}
}

func TestRuneClasses(t *testing.T) {
	for r := rune(0); r <= unicode.MaxRune; r++ {
		if ControlRune(r) && !HiddenRune(r) {
			t.Fatalf("U+%04X: a control is hidden", r)
		}
		if LineBreakRune(r) && !HiddenRune(r) {
			t.Fatalf("U+%04X: a line break is hidden", r)
		}
	}
	for _, r := range []rune{0, '\t', '\n', 0x1b, 0x7f, 0x85, 0x9b, 0xad, 0x200b, 0x200d, 0x202e, 0x2028, 0x2029, 0x2066, 0xfeff, 0xe0001} {
		assert.True(t, HiddenRune(r), "U+%04X", r)
	}
	for _, r := range []rune{' ', 'a', 0xa0, 0xe9, 0x645, 0xfffd, 0x1f468} {
		assert.False(t, HiddenRune(r), "U+%04X", r)
	}
}

func TestCleanRelPath(t *testing.T) {
	for _, tc := range []struct {
		p    string
		dir  bool
		want PathFault
	}{
		{"gen/openapi.yaml", false, PathOK},
		{"contexts/ordering/", true, PathOK},
		{"contexts/ordering/", false, PathEmptySegment},
		{"", false, PathEmpty},
		{strings.Repeat("a", MaxPath+1), false, PathTooLong},
		{"a\xffb", false, PathNotUTF8},
		{"a\\b", false, PathBackslash},
		{"/a", false, PathAbsolute},
		{"a\x1bb", false, PathControl},
		{"a\u0085b", false, PathControl},
		{"a//b", false, PathEmptySegment},
		{"./a", false, PathDot},
		{"a/../b", false, PathDotDot},
		{"C:/x", false, PathDrive},
		{"gen/c:x.yaml", false, PathDrive},
		{"gen/ab:c.yaml", false, PathOK},
		{"gen/\u202ex.yaml", false, PathOK}, // format characters are the callers' to refuse
		// Several at once: whole-path faults first, in order; then the
		// first bad segment by position.
		{"/a\\b", false, PathBackslash},
		{"C:x/../y", false, PathDrive},
		{"a/../C:x", false, PathDotDot},
		{"\x01/../x", false, PathControl},
	} {
		f := CleanRelPath(tc.p, tc.dir)
		assert.Equal(t, tc.want, f.First(), "%q", tc.p)
		assert.Equal(t, tc.want == PathOK, f.OK(), "%q", tc.p)
	}
	f := CleanRelPath("\x01a\\b/../c", false)
	for _, x := range []PathFault{PathControl, PathBackslash, PathDotDot} {
		assert.True(t, f.Has(x), "has %d", x)
	}
	assert.False(t, f.Has(PathOK))
	assert.False(t, f.Has(PathDrive))
}
