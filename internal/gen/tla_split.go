package gen

import (
	"maps"
	"slices"

	"cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/common/operators"
	"cel.dev/cel-go/common/types"

	"github.com/SandwichLabs/domainforge/internal/model"
)

// The advice to split a rule (issue #128; docs/tla-checking.md, A rule to
// split). A rules module's parts are groups of rules over common
// top-level fields, so one rule `a == f(x) && b == g(y) && c == h(z)` is
// one part over all its fields. When its top-level && conjuncts read
// fields no other conjunct (or rule) joins, the same conjuncts as
// separate rules would be more parts. Only advice: the target, its text
// and every verdict are unchanged.

// tlaSplitTried caps the rules tried (each costs one regrouping).
const tlaSplitTried = 100

// markConjuncts numbers the top-level && conjuncts of root (two or more)
// and every node under each, for the atoms' conj.
func (t *tlaTr) markConjuncts(root ast.Expr) {
	var cs []ast.Expr
	var flat func(e ast.Expr)
	flat = func(e ast.Expr) {
		if e.Kind() == ast.CallKind && e.AsCall().FunctionName() == operators.LogicalAnd && len(e.AsCall().Args()) == 2 &&
			t.typeOf(e).Kind() == types.BoolKind {
			for _, a := range e.AsCall().Args() {
				flat(a)
			}
			return
		}
		cs = append(cs, e)
	}
	flat(root)
	if len(cs) < 2 {
		return
	}
	t.conjOf = map[int64]int{}
	for i, c := range cs {
		ast.PreOrderVisit(c, ast.NewExprVisitor(func(e ast.Expr) { t.conjOf[e.ID()] = i + 1 }))
	}
}

// splitAdvice are the rules which, split into their top-level conjuncts
// (those that read a top-level field of o), give more parts than the
// module's nParts: each rule alone is regrouped with the others as they
// are, so a rule another bridges is not named. top[i] is rule i's
// top-level fields.
func splitAdvice(o *model.Object, atoms [][]tlaAtom, top []map[string]bool, ids []string, nParts int) []TLASplit {
	var out []TLASplit
	tried := 0
	for i, as := range atoms {
		pieces := map[int]map[string]bool{}
		for _, a := range as {
			if a.conj == 0 {
				continue
			}
			for _, p := range a.reads {
				if p.o != o {
					continue
				}
				if pieces[a.conj] == nil {
					pieces[a.conj] = map[string]bool{}
				}
				pieces[a.conj][p.f] = true
			}
		}
		if len(pieces) < 2 {
			continue
		}
		if tried++; tried > tlaSplitTried {
			break
		}
		alt := make([]map[string]bool, 0, len(top)+len(pieces))
		alt = append(alt, top[:i]...)
		for _, k := range slices.Sorted(maps.Keys(pieces)) {
			alt = append(alt, pieces[k])
		}
		alt = append(alt, top[i+1:]...)
		if len(groupParts(alt)) > nParts {
			out = append(out, TLASplit{Rule: ids[i], Conjuncts: len(pieces)})
		}
	}
	return out
}
