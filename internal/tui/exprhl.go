//go:build !js

package tui

// Expression editing: syntax highlighting by role and field-path
// completion for a CEL expression (a rule or a guard). The lexer is pure
// and approximate (it never parses): identifiers and the fields they
// name, functions and macros (an identifier before "("), operators and
// punctuation, string and number literals and the literal keywords. The
// completion offers the object's field paths, embedded objects included,
// and self (and event, for a guard), from the export document: what
// rule typecheck type-checks against.

import (
	"slices"
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/SandwichLabs/domainforge/internal/exprlex"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// Highlight roles of an expression's runes: the shared lexer's
// (internal/exprlex, which the browser playground uses through the bridge).
const (
	hlPlain  = exprlex.Plain
	hlIdent  = exprlex.Ident
	hlFunc   = exprlex.Func
	hlOp     = exprlex.Op
	hlString = exprlex.String
	hlNumber = exprlex.Number
)

func isIdentStart(r rune) bool { return exprlex.IsIdentStart(r) }
func isIdentPart(r rune) bool  { return exprlex.IsIdentPart(r) }

// exprRoles gives each rune of s its role.
func exprRoles(s []rune) []uint8 { return exprlex.Roles(s) }

// exprLineRoles is s on one line (oneLine) with each rune's role, lexed
// from s as written: a line break still ends a // comment, and the \n
// shown for it takes the break's role.
func exprLineRoles(s string) ([]rune, []uint8) {
	src := []rune(strings.ReplaceAll(s, "\r\n", "\n"))
	roles := exprRoles(src)
	out, outRoles := make([]rune, 0, len(src)), make([]uint8, 0, len(src))
	for i, c := range src {
		for _, x := range oneLine(string(c)) { // oneLine works rune by rune
			out, outRoles = append(out, x), append(outRoles, roles[i])
		}
	}
	return out, outRoles
}

// inLiteral reports whether the end of r (the cursor) is inside a string
// literal or a // comment, where completion offers nothing.
func inLiteral(r []rune) bool { return exprlex.InLiteral(r) }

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
	start, end := in.span(focused, w)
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
func (in *input) tokenStart() int { return exprlex.TokenStart(in.val, in.pos) }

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
	if inLiteral(r) {
		return nil // inside a string literal or a comment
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
