package expr

// A trace node's span in the source, from the scanner's tokens.

import (
	"cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/common/operators"
	"github.com/SandwichLabs/domainforge/internal/exprlex"
)

// span is e's text in the source, [start, end) in code points: built from
// the tokens at the anchors cel-go records (a token's start, never its
// stop), then widened over brackets the text opens or closes.
func (w *walker) span(e ast.Expr) (int, int) {
	lo, hi := w.tokSpan(e)
	if lo < 0 {
		if r, ok := w.info.GetOffsetRange(e.ID()); ok && int(r.Start) <= len(w.tp.src) {
			return int(r.Start), int(r.Start)
		}
		return 0, 0
	}
	return w.tp.toks[lo].Start, w.tp.toks[hi].End
}

// anchor is the index of the token at e's recorded offset, or -1.
func (w *walker) anchor(id int64) int {
	r, ok := w.info.GetOffsetRange(id)
	if !ok {
		return -1
	}
	return exprlex.TokenAt(w.tp.toks, int(r.Start))
}

func (w *walker) tokSpan(e ast.Expr) (int, int) { //nolint:gocognit // one flat case per kind of expression
	if s, ok := w.spans[e.ID()]; ok {
		return s[0], s[1]
	}
	lo, hi := -1, -1
	join := func(a, b int) {
		if a < 0 || b < 0 {
			return
		}
		if lo < 0 || a < lo {
			lo = a
		}
		if b > hi {
			hi = b
		}
	}
	toks := w.tp.toks
	a := w.anchor(e.ID())
	closer := func(i int) int {
		if i >= 0 && toks[i].Kind == exprlex.TokOpen && toks[i].Match >= 0 {
			return toks[i].Match
		}
		return i
	}
	if mc, ok := w.info.GetMacroCall(e.ID()); ok {
		call := mc.AsCall()
		if call.IsMemberFunction() {
			join(w.tokSpan(call.Target()))
			join(a, closer(a))
		} else {
			join(w.nameStart(a), closer(a))
		}
	} else {
		switch e.Kind() {
		case ast.IdentKind:
			join(a, a)
		case ast.LiteralKind:
			join(a, a)
			if a >= 0 && toks[a].Kind == exprlex.TokMinus && a+1 < len(toks) && toks[a+1].Kind == exprlex.TokNumber {
				join(a+1, a+1) // -1: one literal
			}
		case ast.SelectKind:
			join(w.tokSpan(e.AsSelect().Operand()))
			join(a, a)
			if a >= 0 && toks[a].Kind == exprlex.TokDot && a+1 < len(toks) && toks[a+1].Kind == exprlex.TokIdent {
				join(a+1, a+1)
			}
		case ast.CallKind:
			for _, c := range children(e) {
				join(w.tokSpan(c))
			}
			call := e.AsCall()
			switch {
			case a >= 0 && toks[a].Kind == exprlex.TokOpen && !call.IsMemberFunction() && call.FunctionName() != operators.Index:
				join(w.nameStart(a), closer(a)) // size(…), math.abs(…)
			default:
				join(a, closer(a))
			}
		case ast.ListKind, ast.MapKind:
			for _, c := range children(e) {
				join(w.tokSpan(c))
			}
			join(a, closer(a))
		case ast.StructKind:
			for _, c := range children(e) {
				join(w.tokSpan(c))
			}
			join(w.nameStart(a), closer(a))
		case ast.ComprehensionKind:
			join(w.tokSpan(e.AsComprehension().IterRange()))
			join(a, closer(a))
		}
	}
	lo, hi = balance(toks, lo, hi)
	w.spans[e.ID()] = [2]int{lo, hi}
	return lo, hi
}

// nameStart moves a global call's start from its ( back over its name
// (size, math.greatest); the ( itself when no name precedes it.
func (w *walker) nameStart(a int) int {
	toks := w.tp.toks
	if a < 0 {
		return a
	}
	j := a
	for j-1 >= 0 && toks[j-1].Kind == exprlex.TokIdent {
		j--
		if j-2 >= 0 && toks[j-1].Kind == exprlex.TokDot && toks[j-2].Kind == exprlex.TokIdent {
			j--
			continue
		}
		break
	}
	return j
}

// balance widens [lo, hi] until every bracket in it has its match in it:
// a closer whose opener is before lo ((a + b) * c) pulls lo back, an
// opener whose closer is after hi pushes hi on.
func balance(toks []exprlex.Token, lo, hi int) (int, int) {
	if lo < 0 {
		return lo, hi
	}
	for changed := true; changed; {
		changed = false
		for i := lo; i <= hi; i++ {
			m := toks[i].Match
			switch {
			case m < 0:
			case m < lo:
				lo, changed = m, true
			case m > hi:
				hi, changed = m, true
			}
		}
	}
	return lo, hi
}
