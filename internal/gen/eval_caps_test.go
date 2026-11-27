package gen

import (
	"fmt"
	"strings"
	"testing"

	"cel.dev/cel-go/common/ast"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/expr"
	"github.com/SandwichLabs/domainforge/internal/gen/evalrt"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// evalASTSize is a checked AST's depth and node count, as the lowering
// mirrors it (one node per AST node).
func evalASTSize(e ast.Expr) (depth, nodes int) {
	var kids []ast.Expr
	switch e.Kind() {
	case ast.CallKind:
		c := e.AsCall()
		if c.IsMemberFunction() {
			kids = append(kids, c.Target())
		}
		kids = append(kids, c.Args()...)
	case ast.ListKind:
		kids = e.AsList().Elements()
	case ast.MapKind:
		for _, en := range e.AsMap().Entries() {
			kids = append(kids, en.AsMapEntry().Key(), en.AsMapEntry().Value())
		}
	case ast.SelectKind:
		kids = []ast.Expr{e.AsSelect().Operand()}
	case ast.ComprehensionKind:
		c := e.AsComprehension()
		kids = []ast.Expr{c.IterRange(), c.AccuInit(), c.LoopCondition(), c.LoopStep(), c.Result()}
	}
	nodes = 1
	for _, k := range kids {
		d, n := evalASTSize(k)
		depth = max(depth, d)
		nodes += n
	}
	return depth + 1, nodes
}

// The caps on one expression (evalrt.MaxDepth, MaxNodes) fit the deepest
// and largest expressions validate accepts, with room: nested
// comprehensions (60 deep), parentheses to the parser's limit, the
// longest chains and lists the size limit allows.
func TestEval_CapsFitTheWorstCase(t *testing.T) {
	var nested strings.Builder
	for i := range 60 {
		fmt.Fprintf(&nested, "xs.all(a%d, ", i)
	}
	nested.WriteString("q > 0" + strings.Repeat(")", 60))
	long := func(unit, sep string) string {
		var b strings.Builder
		b.WriteString(unit)
		for b.Len()+len(sep)+len(unit) <= expr.MaxSize-16 {
			b.WriteString(sep + unit)
		}
		return b.String()
	}
	cases := map[string]string{
		"60 nested comprehensions": nested.String(),
		"nested calls":             strings.Repeat("-(", 60) + "q" + strings.Repeat(")", 60) + " > 0",
		"nested sums":              strings.Repeat("(q + ", 30) + "q" + strings.Repeat(")", 30) + " > 0",
		"nested conditions":        strings.Repeat("(b ? ", 30) + "q" + strings.Repeat(" : q)", 30) + " > 0",
		"a chain of +":             long("q", "+") + " > 0",
		"a chain of &&":            long("b", "&&"),
		"a list":                   "[" + long("1", ",") + "] == []",
		"macros":                   long("xs.all(a,b)", "&&"),
		"nested macros":            long("xs.all(a,xs.exists(c,b))", "||"),
		"31 nested sortBys":        strings.Repeat("xs.sortBy(a, ", 31) + "q" + strings.Repeat(")[0]", 31) + " == 0",
		"62 nested maps":           strings.Repeat("xs.map(a, ", 62) + "q" + strings.Repeat(")", 62) + " == []",
	}
	p := projectFrom(t, evalFuzzObject)
	r := model.Resolve(p)
	ck, err := expr.NewChecker(model.ExprObjects(p, r))
	require.NoError(t, err)
	vars := model.RuleVars(r, p.Contexts[0], p.Contexts[0].Objects[1])
	maxDepth, maxNodes := 0, 0
	for name, src := range cases {
		a, iss := ck.Check(vars, src)
		if len(iss) > 0 {
			t.Logf("%s: validate refuses it (%s)", name, iss[0].Message)
			continue
		}
		d, n := evalASTSize(a.Expr())
		_, why := lowerEval(a)
		t.Logf("%s: depth %d, %d nodes, lowered: %q", name, d, n, why)
		assert.Empty(t, why, "%s lowers", name)
		maxDepth, maxNodes = max(maxDepth, d), max(maxNodes, n)
	}
	assert.Positive(t, maxDepth)
	// The deepest validate accepts, with comprehensions lowered (62 nested
	// maps, 31 nested sortBys: about 188 levels, its recursion limit), fits
	// the depth cap; each case above lowers whole.
	assert.Less(t, maxDepth, evalrt.MaxDepth, "the depth cap holds the deepest")
	assert.LessOrEqual(t, 2*maxNodes, evalrt.MaxNodes, "the node cap leaves room")
	assert.GreaterOrEqual(t, evalrt.MaxDepth, 256)
}
