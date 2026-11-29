// Package textsafetest holds the echo sites' shared fuzz check: what a
// message repeats of hostile text is valid, printable UTF-8 of bounded
// size. Test-only.
package textsafetest

import (
	"strconv"
	"testing"
	"unicode/utf8"
)

// Seeds are hostile texts for an echo site's fuzz corpus: invalid UTF-8,
// a rune cut by a byte cap, bidirectional and zero-width controls,
// terminal escapes, line breaks, quotes and backslashes, and long text.
func Seeds() []string {
	long := ""
	for range 100 {
		long += "é€"
	}
	return []string{"", "plain", "a b", "it's", `"q" \ x`, "bad\xc3", "\xff\xfe\xfd", "\x80\x80\x80\x80",
		"bidi\u202eevil", "zero\u200bwidth", "bom\ufeff", "esc\x1b[2Jx", "nl\nx\r\ty", "a\u2028b", "c1\u0085x",
		long, long + "\xc3", "😀" + long}
}

// CheckEcho fails t unless out, what a site echoed of in, is valid UTF-8
// with only printable runes (no control, format or invalid byte reads as
// anything but an escape) and at most limit bytes.
func CheckEcho(t *testing.T, in, out string, limit int) {
	t.Helper()
	if !utf8.ValidString(out) {
		t.Fatalf("echo of %q is not UTF-8: %q", in, out)
	}
	for _, r := range out {
		if !strconv.IsPrint(r) {
			t.Fatalf("echo of %q holds %U: %q", in, r, out)
		}
	}
	if len(out) > limit {
		t.Fatalf("echo of %q is %d bytes, over %d: %q", in, len(out), limit, out)
	}
	// A cut on valid text keeps whole runes: no \xc3 escape of half an é.
	if u, err := strconv.Unquote(out); err == nil && utf8.ValidString(in) && !utf8.ValidString(u) {
		t.Fatalf("echo of %q splits a rune: %q", in, out)
	}
}
