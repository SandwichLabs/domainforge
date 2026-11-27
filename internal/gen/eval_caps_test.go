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

// evalDeepest are the deepest expressions validate accepts of each
// nesting shape (one more level is past CEL's recursion limit): 63
// three-argument maps (four levels each, as cel-go expands them, the
// deepest: 254), 60 of them in a sortBy (249), 63 two-argument maps
// (191), 31 sortBys (188), 63 exists_ones (128).
var evalDeepest = map[string]string{
	"63 nested three-argument maps":      strings.Repeat("xs.map(a, b, ", 63) + "q" + strings.Repeat(")", 63) + " == []",
	"60 three-argument maps in a sortBy": "xs.sortBy(z, " + strings.Repeat("xs.map(a, b, ", 60) + "q" + strings.Repeat(")", 60) + ".size())[0] == 0",
	"63 nested maps":                     strings.Repeat("xs.map(a, ", 63) + "q" + strings.Repeat(")", 63) + " == []",
	"31 nested sortBys":                  strings.Repeat("xs.sortBy(a, ", 31) + "q" + strings.Repeat(")[0]", 31) + " == 0",
	"63 nested exists_ones":              strings.Repeat("xs.exists_one(a, ", 63) + "b" + strings.Repeat(")", 63),
}

// The caps on one expression (evalrt.MaxDepth, MaxNodes) fit the deepest
// and largest expressions validate accepts, with room: twice the deepest
// (the nesting shapes to CEL's recursion limit, one level more refused),
// nested comprehensions, parentheses to the parser's limit, the longest
// chains and lists the size limit allows; and the deepest loads and runs.
func TestEval_CapsFitTheWorstCase(t *testing.T) {
	t.Parallel()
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
	}
	for name, src := range evalDeepest {
		cases[name] = src
	}
	p := projectFrom(t, evalFuzzObject)
	r := model.Resolve(p)
	ck, err := expr.NewChecker(model.ExprObjects(p, r))
	require.NoError(t, err)
	vars := model.RuleVars(r, p.Contexts[0], p.Contexts[0].Objects[1])
	maxDepth, maxNodes := 0, 0
	for name, src := range cases {
		a, iss := ck.Check(vars, src)
		_, deepest := evalDeepest[name]
		if len(iss) > 0 {
			require.False(t, deepest, "%s: validate refuses it (%s)", name, iss[0].Message)
			t.Logf("%s: validate refuses it (%s)", name, iss[0].Message)
			continue
		}
		d, n := evalASTSize(a.Expr())
		_, why := lowerEval(a)
		t.Logf("%s: depth %d, %d nodes, lowered: %q", name, d, n, why)
		assert.Empty(t, why, "%s lowers", name)
		maxDepth, maxNodes = max(maxDepth, d), max(maxNodes, n)
	}
	// One level more of each deepest shape is refused, so none is deeper.
	more := map[string]string{
		"64 nested three-argument maps": strings.Repeat("xs.map(a, b, ", 64) + "q" + strings.Repeat(")", 64) + " == []",
		"32 nested sortBys":             strings.Repeat("xs.sortBy(a, ", 32) + "q" + strings.Repeat(")[0]", 32) + " == 0",
	}
	for name, src := range more {
		_, iss := ck.Check(vars, src)
		assert.NotEmpty(t, iss, "%s: validate refuses it", name)
	}
	assert.Equal(t, 254, maxDepth, "the deepest, 63 three-argument maps")
	assert.LessOrEqual(t, 2*maxDepth, evalrt.MaxDepth, "the depth cap is twice the deepest")
	assert.LessOrEqual(t, 2*maxNodes, evalrt.MaxNodes, "the node cap leaves room")
	// The deepest load and run.
	o := p.Contexts[0].Objects[1]
	var ids []string
	for name, src := range evalDeepest {
		ids = append(ids, name)
		o.Rules = append(o.Rules, &model.Rule{ID: fmt.Sprintf("D-%d", len(ids)), Expression: src})
	}
	ev, _ := evalBundle(t, p)
	for i, name := range ids {
		got, err := ev.TestRule(fmt.Sprintf("D-%d", i+1), map[string]any{"xs": []any{int64(1)}, "q": int64(1), "b": true})
		require.NoError(t, err)
		assert.Contains(t, []string{evalrt.ResultPass, evalrt.ResultFail}, got.Result, "%s: %v", name, got.Error)
	}
}

// deepest: the deepest expressions validate accepts, for the TypeScript
// runtime to load and run as Go does.
func (c *tsCorpus) deepest(t *testing.T) {
	p := projectFrom(t, evalFuzzObject)
	o := p.Contexts[0].Objects[1]
	var ids []string
	for _, src := range evalDeepest {
		ids = append(ids, fmt.Sprintf("D-%d", len(ids)+1))
		o.Rules = append(o.Rules, &model.Rule{ID: ids[len(ids)-1], Expression: src})
	}
	c.bundle("deepest", p)
	for _, id := range ids {
		for _, xs := range [][]any{{}, {int64(1)}, {int64(1), int64(2)}} {
			c.testRule("deepest", id, map[string]any{"xs": xs, "q": int64(1), "b": true})
		}
	}
}

// A call the evaluator refuses for an overload it lacks says why
// accurately: a call on a dyn value names the dyn cause and the overloads
// it lacks (not the first family among them), one on a timestamp says
// timestamps however cel-go names the overload.
func TestEval_OverloadReasons(t *testing.T) {
	t.Parallel()
	p := projectFrom(t, evalFuzzObject)
	r := model.Resolve(p)
	ck, err := expr.NewChecker(model.ExprObjects(p, r))
	require.NoError(t, err)
	vars := model.RuleVars(r, p.Contexts[0], p.Contexts[0].Objects[1])
	cases := map[string]string{
		"dyn(xs).sort() == []":            "sort of a dyn value, which could need overloads the evaluator lacks (list_bytes_sort)",
		"xs.sortBy(a, dyn(a)).size() > 0": "@sortByAssociatedKeys of a dyn value, which could need overloads the evaluator lacks (list_bytes_sortByAssociatedKeys)",
		"size(b'ab') == 2":                "bytes are not supported",
	}
	// E4: the decimal sum and the sorts of timestamps and durations lower.
	for _, src := range []string{"dyn(xs).sum() == 0", "[duration('1s')].sort().size() == 1", "[timestamp(1)].sortBy(x, x).size() == 1"} {
		a, iss := ck.Check(vars, src)
		require.Empty(t, iss, src)
		_, why := lowerEval(a)
		assert.Empty(t, why, src)
	}
	for src, want := range cases {
		a, iss := ck.Check(vars, src)
		require.Empty(t, iss, src)
		_, why := lowerEval(a)
		t.Logf("%s: %s", src, why)
		assert.Contains(t, why, want, src)
		if strings.Contains(want, "dyn value") {
			assert.NotContains(t, why, "not supported", src)
		}
	}
}
