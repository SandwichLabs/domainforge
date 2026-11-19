//go:build !js

package tui

import (
	"fmt"
	"strings"
	"unicode"
)

// Text from the model, the disk and the operations is drawn into fixed
// cells, so it must not carry line breaks or terminal controls: a newline
// would break the frame and an escape byte could restyle or move the
// cursor.

// oneLine makes s safe for a single-line cell: newlines become a visible
// \n, tabs a space, every other control character (C0, DEL, C1, escape)
// is dropped, and a format character (Cf: bidirectional controls,
// zero-width characters, a byte order mark) is shown escaped (\u202e), so
// a hand-written name never reads as something else.
func oneLine(s string) string {
	if !needsCleaning(s) {
		return s
	}
	var b strings.Builder
	s = strings.ReplaceAll(s, "\r\n", "\n")
	for _, r := range s {
		switch {
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\t':
			b.WriteByte(' ')
		case isControl(r):
		case isFormat(r):
			fmt.Fprintf(&b, `\u%04x`, r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// clean keeps line breaks (for text that wraps), drops every other
// control character and escapes format characters, as oneLine does.
func clean(s string) string {
	if !needsCleaning(s) {
		return s
	}
	var b strings.Builder
	s = strings.ReplaceAll(s, "\r\n", "\n")
	for _, r := range s {
		switch {
		case r == '\n':
			b.WriteByte('\n')
		case r == '\t':
			b.WriteString("    ")
		case isControl(r):
		case isFormat(r):
			fmt.Fprintf(&b, `\u%04x`, r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func isControl(r rune) bool { return r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) }

// isFormat reports a Unicode format character (Cf), the soft hyphen and
// the line and paragraph separators included.
func isFormat(r rune) bool {
	return r >= 0xad && (unicode.Is(unicode.Cf, r) || r == 0x2028 || r == 0x2029)
}

func needsCleaning(s string) bool {
	for _, r := range s {
		if isControl(r) || isFormat(r) {
			return true
		}
	}
	return false
}
