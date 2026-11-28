package model

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// The rune classes every check of names, values and paths draws from, so
// that two checks refusing "control characters" refuse the same ones.
//
//   - ControlRune: C0 (NUL to U+001F, \t \n \r included), DEL and C1
//     (U+0080 to U+009F, NEL U+0085 included): unicode.IsControl.
//   - LineBreakRune: what ends a line somewhere: \n, \v, \f, \r, NEL, and
//     the Unicode line and paragraph separators U+2028 and U+2029.
//   - HiddenRune: a control, U+2028 or U+2029, or a format character
//     (Cf: the byte order mark, bidirectional controls, zero-width
//     characters, the soft hyphen): anything that makes a text read
//     differently from what it is. A value that is shown back (a setting,
//     an echoed name) or written as a file name refuses these.

// ControlRune reports a C0 or C1 control character, or DEL.
func ControlRune(r rune) bool { return unicode.IsControl(r) }

// LineBreakRune reports a rune that breaks a line.
func LineBreakRune(r rune) bool {
	switch r {
	case '\n', '\v', '\f', '\r', 0x85, 0x2028, 0x2029:
		return true
	}
	return false
}

// HiddenRune reports a control character, a Unicode line or paragraph
// separator, or a format character (Cf).
func HiddenRune(r rune) bool {
	return unicode.IsControl(r) || r == 0x2028 || r == 0x2029 || unicode.Is(unicode.Cf, r)
}

// MaxPath caps the bytes of a project-relative path DomainForge writes or
// imports (what file systems take); MaxSegment one segment of it.
const (
	MaxPath    = 1024
	MaxSegment = 255
)

// PathFault is one thing that keeps a path from being a clean relative
// one (CleanRelPath). The whole-path faults come first, in the order an
// import reports them; then the segment faults.
type PathFault uint8

// The faults CleanRelPath reports.
const (
	PathOK           PathFault = iota
	PathEmpty                  // ""
	PathTooLong                // over MaxPath bytes
	PathNotUTF8                // not valid UTF-8
	PathBackslash              // a \ anywhere (a separator on Windows)
	PathAbsolute               // a leading /
	PathControl                // a ControlRune
	PathEmptySegment           // a//b, or a trailing / (unless allowed)
	PathDot                    // a . segment
	PathDotDot                 // a .. segment
	PathDrive                  // a segment that is a drive letter and ':' (C:, c:x)
)

// Segment reports a fault found in one segment.
func (f PathFault) Segment() bool { return f >= PathEmptySegment }

// PathFaults is every whole-path fault of a path and its first bad
// segment's, so each caller reports them in its own order (and keeps the
// message it gave before for a path breaking several rules).
type PathFaults struct {
	whole uint16    // 1 << fault, for the whole-path faults
	seg   PathFault // the first bad segment's fault, by position
}

// OK reports a path with no fault.
func (f PathFaults) OK() bool { return f.whole == 0 && f.seg == PathOK }

// Has reports fault x (a segment fault only when it is the first bad
// segment's).
func (f PathFaults) Has(x PathFault) bool {
	if x.Segment() {
		return f.seg == x
	}
	return x != PathOK && f.whole&(1<<x) != 0
}

// First is the fault an import reports: the first whole-path fault in
// PathFault order, else the first bad segment's, else PathOK.
func (f PathFaults) First() PathFault {
	for x := PathEmpty; x < PathEmptySegment; x++ {
		if f.Has(x) {
			return x
		}
	}
	return f.seg
}

// CleanRelPath checks the rules every project-relative path shares, on
// any disk: not empty, at most MaxPath bytes, UTF-8, no backslash, not
// absolute, no control character (ControlRune), and no empty, . or ..
// segment or drive letter segment (a letter and ':': C:, c:x). With
// dirSlash, one trailing / (a directory entry) is allowed. Each caller
// keeps its own extras (gen's output rules, bundle's printable-ASCII
// project names and depth) and its own messages.
func CleanRelPath(p string, dirSlash bool) PathFaults {
	var f PathFaults
	set := func(x PathFault, on bool) {
		if on {
			f.whole |= 1 << x
		}
	}
	set(PathEmpty, p == "")
	set(PathTooLong, len(p) > MaxPath)
	set(PathNotUTF8, !utf8.ValidString(p))
	set(PathBackslash, strings.ContainsRune(p, '\\'))
	set(PathAbsolute, strings.HasPrefix(p, "/"))
	set(PathControl, strings.ContainsFunc(p, ControlRune))
	if p == "" {
		return f
	}
	if dirSlash {
		p = strings.TrimSuffix(p, "/")
	}
	for _, s := range strings.Split(p, "/") {
		switch {
		case s == "":
			f.seg = PathEmptySegment
		case s == ".":
			f.seg = PathDot
		case s == "..":
			f.seg = PathDotDot
		case len(s) >= 2 && s[1] == ':' && (s[0] >= 'a' && s[0] <= 'z' || s[0] >= 'A' && s[0] <= 'Z'):
			f.seg = PathDrive
		}
		if f.seg != PathOK {
			return f
		}
	}
	return f
}

// QuoteArg quotes a shell argument that needs it: one made of letters,
// digits, '-', '_' and '.' stays as it is, anything else (the empty string
// included) is single-quoted.
func QuoteArg(s string) string {
	if s != "" && strings.IndexFunc(s, func(r rune) bool {
		return !(r == '-' || r == '_' || r == '.' || (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z'))
	}) < 0 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// A project tree's caps, wherever one is read whole: its entries (files
// and directories together), the directories along a path, and the bytes
// of its files together. The playground's store (store.MaxBrowser*), the
// files API (filesapi.MaxEntries, MaxDepth; its MaxTree is smaller on
// purpose) and an operation's imports (core.MaxImport*) are these.
const (
	MaxTreeEntries = 10000
	MaxTreeDepth   = 32
	MaxTreeBytes   = 256 << 20
)

// Problem codes shared with the front ends' stores and core.
const (
	// CodeProjectTooLarge is a project tree past its caps.
	CodeProjectTooLarge = "project.too_large"
	// CodeBadValue is a value outside its vocabulary (exit 2).
	CodeBadValue = "model.bad_value"
)
