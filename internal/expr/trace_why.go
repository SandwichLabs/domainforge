package expr

// A trace's text on one line and its why clauses.

import (
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/SandwichLabs/domainforge/internal/exprlex"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// oneLine is src[lo:hi] on one line, for the why and text output: a run
// of whitespace (or a comment's line break) outside string literals is
// one space; inside a string literal nothing is collapsed, and a line
// break or tab is written escaped (\n, \t), so two strings that differ
// only in their spaces never read alike.
func oneLine(src []rune, toks []exprlex.Token, lo, hi int) string {
	var b strings.Builder
	space := false
	i := lo
	flush := func() {
		if space && b.Len() > 0 {
			b.WriteByte(' ')
		}
		space = false
	}
	for _, t := range toks {
		if t.End <= lo || t.Start >= hi {
			continue
		}
		for ; i < t.Start; i++ { // between tokens: whitespace and comments
			if src[i] == ' ' || src[i] == '\t' || src[i] == '\n' || src[i] == '\r' || src[i] == '\f' || src[i] == '\v' {
				space = true
				continue
			}
			flush()
			b.WriteRune(src[i])
		}
		flush()
		for i = max(t.Start, lo); i < min(t.End, hi); i++ {
			switch c := src[i]; {
			case t.Kind == exprlex.TokString && c == '\n':
				b.WriteString(`\n`)
			case t.Kind == exprlex.TokString && c == '\r':
				b.WriteString(`\r`)
			case t.Kind == exprlex.TokString && c == '\t':
				b.WriteString(`\t`)
			default:
				b.WriteRune(c)
			}
		}
	}
	return b.String()
}

// comparisons are the operators a why clause names with their operands.
var comparisons = []string{"==", "!=", "<", "<=", ">", ">=", "in"}

// maxWhyOperand is the most code points of an operand's text in a clause.
const maxWhyOperand = 40

// why words what decided the result, in source order, at most
// MaxTraceWhy clauses of one line each, walking the decided tree from the
// root:
//   - an error nearest the leaves: "TEXT could not be evaluated: ERROR";
//   - a comparison with no decided comparison under it: "TEXT is VALUE
//     (OPERAND = VALUE, …)", constants (literals, calls on literals) left
//     out; a ! over one: "!(X) is VALUE (X is VALUE, OPERAND = VALUE)";
//   - a node whose decided children are all reads or constants: worded
//     as a comparison is;
//   - any other node names its decided reads ("a || n > 5 is false (a =
//     false)"), then each decided child that is not a read has its own.
func why(nodes []model.TraceNode) []string { //nolint:gocognit // one walk, one case per kind of clause
	kids := make([][]int, len(nodes))
	for i, n := range nodes {
		if n.Parent > 0 {
			kids[n.Parent-1] = append(kids[n.Parent-1], i)
		}
	}
	// constant: a literal, or a node whose children are all constants;
	// below: a decided comparison is under the node.
	constant := make([]bool, len(nodes))
	below := make([]bool, len(nodes))
	isCmp := func(i int) bool { return nodes[i].Decided && slices.Contains(comparisons, nodes[i].Op) }
	for i := len(nodes) - 1; i >= 0; i-- {
		constant[i] = nodes[i].Op == "literal" ||
			len(kids[i]) > 0 && !slices.ContainsFunc(kids[i], func(k int) bool { return !constant[k] })
		below[i] = slices.ContainsFunc(kids[i], func(k int) bool { return isCmp(k) || below[k] })
	}
	leaf := func(k int) bool { return len(kids[k]) == 0 || constant[k] }
	cmpClause := func(k int) bool { return isCmp(k) && !below[k] && !constant[k] }
	text := func(k int) string { return lineOf(nodes[k]) }
	operands := func(ks []int) []string {
		var parts []string
		for _, k := range ks {
			if !constant[k] && nodes[k].State == model.TraceValue {
				t, _ := cutMiddle([]rune(text(k)), maxWhyOperand)
				parts = append(parts, t+" = "+nodes[k].Shown)
			}
		}
		return parts
	}
	var out []string
	add := func(c string, parts []string) {
		if len(parts) > 0 {
			c += " (" + strings.Join(parts, ", ") + ")"
		}
		out = append(out, clipRunes(c, model.MaxTraceWhyText))
	}
	var emit func(i int)
	emit = func(i int) {
		if len(out) >= model.MaxTraceWhy {
			return
		}
		n := nodes[i]
		var decided []int
		for _, k := range kids[i] {
			if nodes[k].Decided {
				decided = append(decided, k)
			}
		}
		is := text(i) + " is " + n.Shown
		switch {
		case n.State == model.TraceError:
			errs := 0
			for _, k := range decided {
				if nodes[k].State == model.TraceError {
					errs++
					emit(k)
				}
			}
			if errs == 0 {
				add(text(i)+" could not be evaluated: "+strings.Join(strings.Fields(n.Error), " "), nil)
			}
			return
		case constant[i]:
			return
		case leaf(i):
			if i == 0 {
				add(is, nil) // the whole is a read
			}
			return
		case n.Op == "!" && len(decided) == 1 && cmpClause(decided[0]):
			k := decided[0]
			var ks []int
			for _, g := range kids[k] {
				if nodes[g].Decided {
					ks = append(ks, g)
				}
			}
			add(is, append([]string{text(k) + " is " + nodes[k].Shown}, operands(ks)...))
			return
		case cmpClause(i):
			add(is, operands(decided))
			return
		}
		var reads, others []int
		for _, k := range decided {
			if leaf(k) {
				reads = append(reads, k)
			} else {
				others = append(others, k)
			}
		}
		if len(others) == 0 {
			add(is, operands(decided))
			return
		}
		if parts := operands(reads); len(parts) > 0 {
			add(is, parts)
		}
		for _, k := range others {
			emit(k)
		}
	}
	if len(nodes) > 0 {
		emit(0)
	}
	return out
}

// lineOf is a node's text on one line (TextLine; Text when there is none).
func lineOf(n model.TraceNode) string {
	if n.TextLine != "" {
		return n.TextLine
	}
	return strings.Join(strings.Fields(n.Text), " ")
}

// cutMiddle is s, or, past n code points, its first n/2-1 and last n/2
// with … between.
func cutMiddle(s []rune, n int) (string, bool) {
	if len(s) <= n {
		return string(s), false
	}
	head, tail := n/2-1, n/2
	return string(s[:head]) + "…" + string(s[len(s)-tail:]), true
}

// clipRunes cuts s to n code points, the last one …
func clipRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n-1]) + "…"
}
