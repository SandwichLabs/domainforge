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

// ruleTop is the top-level fields of o a rule's atoms read, and each of its
// conjuncts' (by number; empty for a rule with one conjunct).
func ruleTop(o *model.Object, as []tlaAtom) (top map[string]bool, pieces map[int]map[string]bool) {
	top, pieces = map[string]bool{}, map[int]map[string]bool{}
	for _, a := range as {
		for _, p := range a.reads {
			if p.o != o {
				continue
			}
			top[p.f] = true
			if a.conj == 0 {
				continue
			}
			if pieces[a.conj] == nil {
				pieces[a.conj] = map[string]bool{}
			}
			pieces[a.conj][p.f] = true
		}
	}
	return top, pieces
}

// splitAdvice are the rules which, split into their top-level conjuncts
// (those that read a top-level field of o), would cut their own part of
// the final parts (after the over-cap fallback) in more than one: the
// part's other rules stay as they are, so a rule another bridges is not
// named. A part of one rule (a fallback's, or a lone rule's) splits when
// its conjuncts' fields are disjoint.
func splitAdvice(o *model.Object, atoms [][]tlaAtom, ids []string, parts []*rulesPart) []TLASplit {
	tops := make([]map[string]bool, len(atoms))
	pieces := make([]map[int]map[string]bool, len(atoms))
	for i, as := range atoms {
		tops[i], pieces[i] = ruleTop(o, as)
	}
	var out []TLASplit
	tried := 0
	for _, part := range parts {
		for _, i := range part.ops {
			if part.none || len(pieces[i]) < 2 {
				continue
			}
			if tried++; tried > tlaSplitTried {
				return sortSplits(out, ids)
			}
			if splitsPart(part, i, tops, pieces[i]) {
				out = append(out, TLASplit{Rule: ids[i], Conjuncts: len(pieces[i])})
			}
		}
	}
	return sortSplits(out, ids)
}

// splitsPart reports whether rule i's pieces, with the part's other rules
// as they are, are more than one group.
func splitsPart(part *rulesPart, i int, tops []map[string]bool, pieces map[int]map[string]bool) bool {
	var alt []map[string]bool
	for _, j := range part.ops {
		if j != i {
			alt = append(alt, tops[j])
		}
	}
	for _, k := range slices.Sorted(maps.Keys(pieces)) {
		alt = append(alt, pieces[k])
	}
	return len(groupParts(alt)) > 1
}

// sortSplits puts the rules in declaration order (the parts' order is not).
func sortSplits(out []TLASplit, ids []string) []TLASplit {
	pos := map[string]int{}
	for i, id := range ids {
		pos[id] = i
	}
	slices.SortFunc(out, func(a, b TLASplit) int { return pos[a.Rule] - pos[b.Rule] })
	return out
}
