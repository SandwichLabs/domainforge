package textsafe

import "strings"

// ShellQuote returns s as one POSIX shell word: unchanged when it holds
// only characters no shell treats specially (letters, digits and
// -_./:,=@+%), else in single quotes (a single quote inside closes them,
// is escaped with a backslash and reopens them). The empty string and a
// leading = are quoted too (zsh expands =cmd to a path). It is the one
// quoter for a command line DomainForge shows: cliform's
// rendered commands, core's and model's hints, the TUI's log.
func ShellQuote(s string) string {
	if s != "" && !strings.HasPrefix(s, "=") && strings.IndexFunc(s, func(r rune) bool { return !shellSafe(r) }) < 0 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func shellSafe(r rune) bool {
	switch {
	case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		return true
	}
	return strings.ContainsRune("-_./:,=@+%", r)
}
