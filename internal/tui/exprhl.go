//go:build !js

package tui

// Expression editing: syntax highlighting by role and field-path
// completion for a CEL expression (a rule or a guard). The lexer is pure
// and approximate (it never parses): identifiers and the fields they
// name, functions and macros (an identifier before "("), operators and
// punctuation, string and number literals and the literal keywords. The
// completion offers the object's field paths, embedded objects included,
// and self (and event, for a guard), from the export document: what
// rule check type-checks against.

import (
	"slices"
	"strings"
	"unicode"

	"charm.land/lipgloss/v2"

	"github.com/SandwichLabs/domainforge/internal/model"
)

// Highlight roles of an expression's runes.
const (
	hlPlain uint8 = iota
	hlIdent
	hlFunc
	hlOp
	hlString
	hlNumber
)

func isIdentStart(r rune) bool { return r == '_' || unicode.IsLetter(r) }
func isIdentPart(r rune) bool  { return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) }

// exprRoles gives each rune of s its role.
func exprRoles(s []rune) []uint8 {
	roles := make([]uint8, len(s))
	for i := 0; i < len(s); {
		r := s[i]
		var j int
		var role uint8
		switch {
		case r == '"' || r == '\'':
			j, role = stringEnd(s, i), hlString
		case unicode.IsDigit(r) || (r == '.' && i+1 < len(s) && unicode.IsDigit(s[i+1]) && (i == 0 || !isIdentPart(s[i-1]))):
			j, role = numberEnd(s, i), hlNumber
		case isIdentStart(r):
			j, role = identEnd(s, i)
		case r == ' ':
			i++
			continue
		default:
			j, role = i+1, hlOp
		}
		fill(roles, i, j, role)
		i = j
	}
	return roles
}

// stringEnd is where the string literal at i ends (after its closing
// quote, or at the end of s).
func stringEnd(s []rune, i int) int {
	q, j := s[i], i+1
	for j < len(s) && s[j] != q {
		if s[j] == '\\' && j+1 < len(s) {
			j++
		}
		j++
	}
	return min(j+1, len(s))
}

// inString reports whether the end of r (the cursor) is inside a string
// literal, as the lexer reads them: a quote opens one that only the same
// quote closes, a backslash escapes the next rune, so "it's" and 'a\'b'
// are closed.
func inString(r []rune) bool {
	for i := 0; i < len(r); i++ {
		if r[i] != '"' && r[i] != '\'' {
			continue
		}
		q, j := r[i], i+1
		for j < len(r) && r[j] != q {
			if r[j] == '\\' {
				j++
			}
			j++
		}
		if j >= len(r) {
			return true // no closing quote before the cursor
		}
		i = j
	}
	return false
}

// numberEnd is where the number literal at i ends: digits, a point, an
// exponent with its sign, a u suffix, hex digits after 0x.
func numberEnd(s []rune, i int) int {
	j := i
	hex := false
	for j < len(s) {
		c := s[j]
		switch {
		case unicode.IsDigit(c) || c == '.' || c == 'u':
		case c == 'x' && j == i+1 && s[i] == '0':
			hex = true
		case c == 'e' || c == 'E':
		case (c == '+' || c == '-') && j > i && (s[j-1] == 'e' || s[j-1] == 'E') && !hex:
		case hex && strings.ContainsRune("abcdefABCDEF", c):
		default:
			return j
		}
		j++
	}
	return j
}

// identEnd is where the identifier at i ends, and its role: a literal
// keyword, the in operator, a function (before "("), else an identifier.
func identEnd(s []rune, i int) (int, uint8) {
	j := i
	for j < len(s) && isIdentPart(s[j]) {
		j++
	}
	k := j
	for k < len(s) && s[k] == ' ' {
		k++
	}
	switch word := string(s[i:j]); {
	case word == "true" || word == "false" || word == "null":
		return j, hlNumber
	case word == "in":
		return j, hlOp
	case k < len(s) && s[k] == '(':
		return j, hlFunc
	}
	return j, hlIdent
}

func fill(roles []uint8, from, to int, role uint8) {
	for k := from; k < to; k++ {
		roles[k] = role
	}
}

// hlStyle is a role's style.
func (st styles) hlStyle(role uint8) lipgloss.Style {
	switch role {
	case hlIdent:
		return st.accent
	case hlFunc:
		return st.success
	case hlString, hlNumber:
		return st.warning
	case hlOp:
		return st.text
	}
	return st.text
}

// runs draws runes by role; the rune at cursor (if ≥ 0) reversed.
func (st styles) runs(r []rune, roles []uint8, cursor int) string {
	var b strings.Builder
	for i := 0; i < len(r); {
		if i == cursor {
			b.WriteString(st.cursor.Reverse(true).Render(string(r[i])))
			i++
			continue
		}
		j := i
		for j < len(r) && roles[j] == roles[i] && j != cursor {
			j++
		}
		b.WriteString(st.hlStyle(roles[i]).Render(string(r[i:j])))
		i = j
	}
	return b.String()
}

// viewExpr draws an input holding an expression in w cells, highlighted;
// focused, its cursor reversed and kept in view. It windows by display
// width, so wide runes (CJK, emoji) never push the cursor out of view.
func (in *input) viewExpr(st styles, focused bool, w int) string {
	if w <= 0 {
		return ""
	}
	roles := exprRoles(in.val)
	cw := func(r rune) int { return max(width(string(r)), 1) }
	start := 0
	if focused {
		// Back from the cursor until the text before it and the cursor's
		// cell fill w.
		used := 1
		if in.pos < len(in.val) {
			used = cw(in.val[in.pos])
		}
		start = in.pos
		for start > 0 && used+cw(in.val[start-1]) <= w {
			start--
			used += cw(in.val[start])
		}
	}
	end, used := start, 0
	for end < len(in.val) && used+cw(in.val[end]) <= w {
		used += cw(in.val[end])
		end++
	}
	vis, vr := in.val[start:end], roles[start:end]
	if !focused {
		return fit(st.runs(vis, vr, -1), w, "")
	}
	c := in.pos - start
	if c >= len(vis) {
		return fit(st.runs(vis, vr, -1)+st.cursor.Reverse(true).Render(" "), w, "")
	}
	return fit(st.runs(vis, vr, c), w, "")
}

// tokenStart is where the field path before the cursor starts (letters,
// digits, _ and .), for completion.
func (in *input) tokenStart() int {
	i := in.pos
	for i > 0 && (isIdentPart(in.val[i-1]) || in.val[i-1] == '.') {
		i--
	}
	return i
}

// replaceToken puts s in place of the path before the cursor.
func (in *input) replaceToken(s string) {
	i := in.tokenStart()
	r := []rune(s)
	in.val = append(append(slices.Clone(in.val[:i]), r...), in.val[in.pos:]...)
	in.pos = i + len(r)
}

// exprScope is what an expression can name: the object's fields (and
// self), and for a guard the event's payload as event.
type exprScope struct {
	doc   *model.Document
	ctx   *model.DocContext
	obj   *model.DocObject
	event *model.DocObject // a guard's event object, if it resolves
	guard bool
}

// maxCompletions caps the suggestions shown; completeDepth how deeply a
// path is followed into embedded objects.
const (
	maxCompletions = 12
	completeDepth  = 8
)

// complete lists the field paths that extend the path before the cursor
// in text (what the input holds up to its cursor): fields by name, self
// and event at the top, an embedded object's fields after a dot. Lists
// and references end a path (a list's elements are named by a macro's
// variable, which the completion does not follow).
func (sc exprScope) complete(text string) []string {
	r := []rune(text)
	if inString(r) {
		return nil // inside a string literal
	}
	i := len(r)
	for i > 0 && (isIdentPart(r[i-1]) || r[i-1] == '.') {
		i--
	}
	tok := string(r[i:])
	if tok == "" || !isIdentStart([]rune(tok)[0]) {
		return nil
	}
	parts := strings.Split(tok, ".")
	if len(parts) > completeDepth {
		return nil
	}
	head, last := parts[:len(parts)-1], parts[len(parts)-1]
	var names []string
	if len(head) == 0 {
		for _, f := range sc.obj.Fields {
			names = append(names, f.Name)
		}
		names = append(names, model.VarSelf)
		if sc.guard {
			names = append(names, model.VarEvent)
		}
	} else {
		o, c := sc.root(head[0])
		for _, seg := range head[1:] {
			if o == nil {
				break
			}
			o, c = sc.embedded(c, o, seg)
		}
		if o == nil {
			return nil
		}
		for _, f := range o.Fields {
			names = append(names, f.Name)
		}
	}
	prefix := strings.Join(head, ".")
	if prefix != "" {
		prefix += "."
	}
	var out []string
	for _, n := range names {
		if strings.HasPrefix(n, last) && n != last && !slices.Contains(out, prefix+n) {
			out = append(out, prefix+n)
		}
		if len(out) == maxCompletions {
			break
		}
	}
	return out
}

// root is the object a path's first segment names: self, event, or an
// embedded object field.
func (sc exprScope) root(name string) (*model.DocObject, *model.DocContext) {
	switch {
	case name == model.VarSelf && !hasField(sc.obj, name):
		return sc.obj, sc.ctx
	case name == model.VarEvent && sc.guard && !hasField(sc.obj, name):
		return sc.event, sc.ctx
	}
	return sc.embedded(sc.ctx, sc.obj, name)
}

func hasField(o *model.DocObject, name string) bool {
	return slices.ContainsFunc(o.Fields, func(f *model.DocField) bool { return f.Name == name })
}

// embedded is the object a field of o embeds (not a list or a
// reference), with its context.
func (sc exprScope) embedded(c *model.DocContext, o *model.DocObject, field string) (*model.DocObject, *model.DocContext) {
	for _, f := range o.Fields {
		if f.Name != field {
			continue
		}
		t, err := model.ParseType(deref(f.Type))
		if err != nil || t.List || t.Ref || t.Primitive != "" {
			return nil, nil
		}
		return docObject(sc.doc, c, t.Context, t.Name)
	}
	return nil, nil
}

// docObject finds an object by name, in ctx unless qualified.
func docObject(doc *model.Document, c *model.DocContext, ctx, name string) (*model.DocObject, *model.DocContext) {
	for _, dc := range doc.Contexts {
		if (ctx == "" && dc != c) || (ctx != "" && dc.Name != ctx) {
			continue
		}
		for _, o := range dc.Objects {
			if o.Name == name {
				return o, dc
			}
		}
	}
	return nil, nil
}
