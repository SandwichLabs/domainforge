package textsafe

import (
	"strconv"
	"strings"
	"unicode/utf8"
)

// Echo is user text as a message repeats it: double-quoted, every byte
// that would not read as itself shown as an escape (strconv.Quote:
// control and format characters such as bidirectional controls and
// zero-width spaces, other non-printing runes, invalid UTF-8 bytes; " and
// \ backslashed), so the result is valid, printable UTF-8 whatever s is.
//
// The truncation rule: s longer than maxBytes is cut first, to its
// longest prefix of at most maxBytes that ends on a rune boundary (a
// complete rune is never split; a cut inside invalid bytes is anywhere,
// they are escaped one by one), and "…" goes before the closing quote.
// So Echo(s, maxBytes) unquotes to s when len(s) <= maxBytes, else to a
// prefix of s plus "…". A negative maxBytes is 0.
func Echo(s string, maxBytes int) string {
	maxBytes = max(maxBytes, 0)
	if len(s) <= maxBytes {
		return strconv.Quote(s)
	}
	q := strconv.Quote(cut(s, maxBytes))
	return q[:len(q)-1] + "…\""
}

// Plain reports whether Echo(s, maxBytes) would show s as it is, only
// quoted: s fits in maxBytes and has nothing to escape. A message that
// shows plain text bare (or in its own quoting) and anything else
// through Echo uses it.
func Plain(s string, maxBytes int) bool {
	return len(s) <= maxBytes && strconv.Quote(s) == `"`+s+`"`
}

// Printable reports whether s fits in maxBytes and is valid UTF-8 of
// printable runes only (strconv.IsPrint: no control or format character),
// so it may be shown in another quoting (a shell word) unescaped; " and \
// may be in it, unlike Plain.
func Printable(s string, maxBytes int) bool {
	return len(s) <= maxBytes && utf8.ValidString(s) && !strings.ContainsFunc(s, func(r rune) bool { return !strconv.IsPrint(r) })
}

// cut is s's longest prefix of at most n bytes that does not end inside a
// rune: it backs up over at most utf8.UTFMax-1 continuation bytes, so a
// run of stray continuation bytes is cut where n falls.
func cut(s string, n int) string {
	n = max(n, 0)
	if len(s) <= n {
		return s
	}
	for back := 0; back < utf8.UTFMax && n-back >= 0; back++ {
		if !utf8.RuneStart(s[n-back]) {
			continue
		}
		r, size := utf8.DecodeRuneInString(s[n-back:])
		if (r != utf8.RuneError || size > 1) && size > back {
			return s[:n-back] // a valid rune spans the cut: keep it whole or not at all
		}
		break // invalid bytes at the cut: they are escaped one by one
	}
	return s[:n]
}

// ClipRunes cuts s to at most n code points, the last one "…" when it is
// cut (a trace's text, a cell; it neither quotes nor escapes). n is at
// least 1 (a smaller n is 1, so the result never exceeds it). It counts
// code points as range does: an invalid byte is one, and a cut text
// shows it as U+FFFD; text that fits is returned as it is.
func ClipRunes(s string, n int) string {
	n = max(n, 1)
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n-1]) + "…"
}
