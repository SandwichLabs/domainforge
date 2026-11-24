package gen

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/textsafe"
)

// The docs target's escapers (docs/generation.md, The docs target): every
// model string reaches a page through exactly one of them, by where it
// goes. Model text is untrusted: it comes with a clone.

// oneLineText is s on one line: line breaks become spaces, control
// characters go and Unicode format characters are shown (‮).
func oneLineText(s string) string {
	s = strings.NewReplacer("\r\n", " ", "\r", " ", "\n", " ", " ", " ", " ", " ").Replace(s)
	return textsafe.OneLine(s)
}

// mdText is s as Markdown inline text, in a heading, a table cell, a list
// item or a line of prose: one line, no HTML, entity, link, emphasis,
// math or cell break, and nothing at its start that opens a block.
func mdText(s string) string {
	s = strings.TrimLeft(oneLineText(s), " ")
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if strings.IndexByte("\\`*_[]<>|#~&$!", c) >= 0 {
			b.WriteByte('\\')
		}
		b.WriteByte(c)
	}
	out := b.String()
	if out == "" {
		return ""
	}
	// A list marker or a setext underline at the start.
	if strings.IndexByte("+-=", out[0]) >= 0 {
		return "\\" + out
	}
	// An ordered list: digits, then . or ).
	d := 0
	for d < len(out) && out[d] >= '0' && out[d] <= '9' {
		d++
	}
	if d > 0 && d < len(out) && (out[d] == '.' || out[d] == ')') {
		return out[:d] + "\\" + out[d:]
	}
	return out
}

// mdBlock is multi-line prose (a description, a requirement's body) as
// Markdown: each line through mdText, blank lines kept as one paragraph
// break. Each returned string is one line of the page.
func mdBlock(s string) []string {
	s = strings.NewReplacer("\r\n", "\n", "\r", "\n", " ", "\n", " ", "\n").Replace(s)
	var out []string
	blank := false
	for _, l := range strings.Split(s, "\n") {
		t := mdText(l)
		if strings.TrimSpace(t) == "" {
			blank = len(out) > 0
			continue
		}
		if blank {
			out = append(out, "")
			blank = false
		}
		out = append(out, t)
	}
	return out
}

// mdCode is s as code: an expression, a type, a path, a symbol or an enum
// value. A backtick span would show the backslash of an escaped pipe, and
// GFM splits a table cell at an unescaped one even inside a span, so it is
// <code> around mdText's escape.
func mdCode(s string) string {
	return "<code>" + mdText(s) + "</code>"
}

// mdURL is a link target: a URL validate accepts, or one the generator
// builds, in <…> with what would end or break it percent-encoded.
func mdURL(u string) string {
	return "<" + strings.NewReplacer("<", "%3C", ">", "%3E", "\\", "%5C", " ", "%20", "|", "%7C", "`", "%60", "\n", "", "\r", "").Replace(u) + ">"
}

// mdLink is a link with text (mdText) to target (mdURL).
func mdLink(text, target string) string { return "[" + text + "](" + mdURL(target) + ")" }

// mmdMaxLabel caps a Mermaid label, before escaping.
const mmdMaxLabel = 160

// mmdText is s as a Mermaid label: an allowlist of characters stays,
// every other is an entity code (#62;), so no label ends its line, starts
// a comment, an arrow, a block, a directive or HTML. Cut at mmdMaxLabel
// bytes first.
func mmdText(s string) string {
	s = oneLineText(s)
	if len(s) > mmdMaxLabel {
		cut := mmdMaxLabel
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		s = s[:cut] + "…"
	}
	var b strings.Builder
	for _, r := range s {
		switch {
		case r < utf8.RuneSelf && (r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9'):
			b.WriteRune(r)
		case r < utf8.RuneSelf && strings.ContainsRune(" _.,()'+*/=!?", r):
			b.WriteRune(r)
		case r >= utf8.RuneSelf && (unicode.IsLetter(r) || unicode.IsDigit(r)):
			b.WriteRune(r)
		default:
			b.WriteString("#" + strconv.Itoa(int(r)) + ";")
		}
	}
	return strings.TrimSpace(b.String())
}

// slug is s as part of an anchor: lowercase ASCII letters and digits
// joined by -.
func slug(s string) string {
	var b strings.Builder
	dash := false
	for _, w := range strings.Split(model.Kebab(s), "-") {
		if w == "" {
			continue
		}
		if dash {
			b.WriteByte('-')
		}
		b.WriteString(w)
		dash = true
	}
	out := b.String()
	if len(out) > 120 {
		out = strings.TrimRight(out[:120], "-")
	}
	return out
}

// mdComment is s inside an HTML comment: one line, with no -- in it.
func mdComment(s string) string {
	s = oneLineText(s)
	for strings.Contains(s, "--") {
		s = strings.ReplaceAll(s, "--", "- -")
	}
	return strings.NewReplacer("<", "", ">", "").Replace(s)
}
