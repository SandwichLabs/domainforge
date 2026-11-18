//go:build !js

package tui

import "strings"

// Text from the model, the disk and the operations is drawn into fixed
// cells, so it must not carry line breaks or terminal controls: a newline
// would break the frame and an escape byte could restyle or move the
// cursor.

// oneLine makes s safe for a single-line cell: newlines become a visible
// \n, tabs a space, and every other control character (C0, DEL, C1,
// escape) is dropped.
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
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// clean keeps line breaks (for text that wraps) and drops every other
// control character.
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
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func isControl(r rune) bool { return r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) }

func needsCleaning(s string) bool {
	for _, r := range s {
		if isControl(r) {
			return true
		}
	}
	return false
}
