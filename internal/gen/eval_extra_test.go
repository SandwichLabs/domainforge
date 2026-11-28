package gen

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"math"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/expr"
	"github.com/SandwichLabs/domainforge/internal/gen/evalrt"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// The lowering takes an effect's want type: the value is checked as
// CompileValue checks it, and its node lowered from CheckValue's AST.
func TestEval_LowerTakesAWantType(t *testing.T) {
	t.Parallel()
	p := projectFrom(t, evalFuzzObject)
	g := newGenerator(p)
	objects := model.ExprObjects(p, g.r)
	b := &evalBuild{g: g}
	var err error
	b.ck, err = expr.NewChecker(objects)
	require.NoError(t, err)
	b.sc, err = model.NewScopeFor(expr.New(), objects)
	require.NoError(t, err)
	es, err := expr.New().NewScope(objects)
	require.NoError(t, err)
	b.vc = es.(model.ValueCompiler) //nolint:errcheck // CEL's scope compiles values
	o := p.Contexts[0].Objects[1]
	vars := model.RuleVars(g.r, p.Contexts[0], o)
	intT, dblT, decT := model.ExprType{Kind: model.ExprInt}, model.ExprType{Kind: model.ExprDouble}, model.ExprType{Kind: model.ExprDecimal}
	ex := b.lower(vars, "q + 1", &intT, true, o)
	require.NotNil(t, ex.Node, "%+v", ex)
	assert.Equal(t, []string{"q"}, ex.Reads)
	assert.Equal(t, "call", ex.Node.K)
	assert.NotEmpty(t, b.lower(vars, "s", &intT, false, o).TypeError, "a string is no int")
	assert.NotNil(t, b.lower(vars, "q", &dblT, false, o).Node, "an int is assignable to a double")
	dec := b.lower(vars, "1.50", &decT, false, o)
	require.NotNil(t, dec.Node, "a decimal literal: %+v", dec)
	assert.Equal(t, "decimal", dec.Node.T)
	assert.JSONEq(t, `"1.5"`, string(dec.Node.V))
	dbl := b.lower(vars, "1.5", &dblT, false, o)
	require.NotNil(t, dbl.Node, "%+v", dbl)
	assert.Equal(t, "double", dbl.Node.T, "a literal a number field takes is a double (rootWant)")
	assert.NotEmpty(t, b.lower(vars, "q + 1", nil, false, o).TypeError, "not a bool")
}

// A null state is refused, as object check refuses --payload null.
func TestEval_NullStateIsRefused(t *testing.T) {
	t.Parallel()
	ev, _ := evalBundle(t, evalFixtureProject(t))
	_, err := ev.CheckObject("Ev.Thing", nil)
	var e *evalrt.Error
	require.ErrorAs(t, err, &e)
	assert.Equal(t, evalrt.KindBadValue, e.Kind)
	got, err := ev.CheckObject("Ev.Thing", map[string]any{})
	require.NoError(t, err)
	assert.Equal(t, []evalrt.FieldIssue{{Path: "id", Kind: "required", Message: "id is an identity field and absent"}}, got.Fields)
}

// Go doubles (plain json.Unmarshal gives nothing else) into integer,
// number and decimal fields, the same Go values to both sides.
func TestEval_FloatInputsAgree(t *testing.T) {
	t.Parallel()
	p := evalFixtureProject(t)
	ev, _ := evalBundle(t, p)
	or := newEvalOracle(t, p)
	c, o := p.Contexts[0], p.Contexts[0].Objects[2]
	floats := []float64{2.0, 2.5, math.Copysign(0, -1), 1e30, math.NaN(), math.Inf(1), math.Inf(-1), 9.3e18, -9.3e18, 1.505, 0.5, 1e3}
	compared := 0
	for _, f := range floats {
		for _, key := range []string{"q", "n", "d", "k", "f", "xs"} {
			v := any(f)
			if key == "xs" {
				v = []any{f}
			}
			pl := map[string]any{key: v}
			got, gerr := ev.CheckObject("Ev.Thing", pl)
			fields, werr := model.CheckInstance(context.Background(), p, or.sc, o, pl)
			require.Equal(t, werr != nil, gerr != nil, "%v", pl)
			if werr != nil {
				continue
			}
			var mine, theirs []evalIssue
			for _, is := range got.Fields {
				mine = append(mine, evalIssue{is.Path, is.Kind})
			}
			for _, is := range fields.Issues {
				theirs = append(theirs, evalIssue{is.Path, is.Kind})
			}
			assert.Equal(t, theirs, mine, "%v", pl)
			for _, id := range []string{"R-100", "R-101", "R-110", "R-113"} {
				rl := ruleNamed(o, id)
				chk, iss := or.sc.Compile(model.RuleVars(or.r, c, o), rl.Expression)
				require.Empty(t, iss)
				want := model.Evaluate(context.Background(), chk, model.ObjectVars(pl))
				res, err := ev.TestRule(id, pl)
				require.NoError(t, err)
				if !skipped(want.Error) {
					compared++
					assert.Equal(t, want.Result, res.Result, "%s %v: %s / %v", id, pl, want.Error, res.Error)
				}
			}
		}
	}
	assert.Positive(t, compared)
}

func ruleNamed(o *model.Object, id string) *model.Rule {
	for _, r := range o.Rules {
		if r.ID == id {
			return r
		}
	}
	return nil
}

// Past the cap the bundle is not written, with gen.eval_too_large.
func TestEval_TooLargeWritesNothing(t *testing.T) {
	t.Parallel()
	p := evalFixtureProject(t)
	evalOn(p, nil)
	cfgs, err := Resolve(p, nil)
	require.NoError(t, err)
	g := newGenerator(p)
	g.evalCap = 1024
	var cfg *Config
	for _, c := range cfgs {
		if c.Target.Name == TargetEval {
			cfg = c
		}
	}
	assert.Empty(t, genEval(g, cfg))
	require.Len(t, g.findings, 7, "the refusals and the cap")
	last := g.findings[len(g.findings)-1]
	assert.Equal(t, CodeEvalTooLarge, last.Code)
	assert.Equal(t, contract.SeverityWarning, last.Severity)
}

// Names a Go identifier cannot hold, names that collide once cleaned and
// names the runtime already has: bundle.go still parses, every constant
// distinct.
func TestEval_HostileNamesMakeValidGo(t *testing.T) {
	t.Parallel()
	p := projectFrom(t, `
contexts:
  - name: Ev
    objects:
      - name: Check
        kind: aggregate
        fields: [{name: q, type: integer}]
        rules:
          - {id: Result, expression: "q > 0"}
          - {id: R-1, expression: "q > 1"}
          - {id: R_1, expression: "q > 2"}
          - {id: "R 1", expression: "q > 3"}
          - {id: résumé, expression: "q > 4"}
          - {id: "1", expression: "q > 5"}
  - name: E
    objects:
      - name: vCheck
        kind: value_object
        fields: [{name: q, type: integer}]
`)
	files := map[string][]byte{}
	for _, fx := range append(evalFixtures(t), evalFixture{"names", p}) {
		evalOn(fx.p, nil)
		for path, data := range evalFiles(generate(t, fx.p, nil)) {
			files[fx.name+":"+path] = data
		}
	}
	n := 0
	for path, data := range files {
		if !strings.HasSuffix(path, "/bundle.go") {
			continue
		}
		n++
		f, err := parser.ParseFile(token.NewFileSet(), path, data, 0)
		require.NoError(t, err, "%s\n%s", path, data)
		seen := map[string]bool{}
		for name := range evalReserved() {
			seen[name] = true
		}
		for _, d := range f.Decls {
			if gd, ok := d.(*ast.GenDecl); ok && gd.Tok == token.CONST {
				for _, sp := range gd.Specs {
					for _, id := range sp.(*ast.ValueSpec).Names { //nolint:errcheck // a const spec
						assert.False(t, seen[id.Name], "%s: %s twice", path, id.Name)
						seen[id.Name] = true
					}
				}
			}
		}
	}
	assert.Equal(t, len(evalFixtures(t))+1, n)
}

// The cap holds for every file the target writes, not the bundle alone:
// one file past it (bundle.ts is larger than bundle.json, a runtime file
// may be larger than both) and nothing is written.
func TestEval_EveryFileIsCapped(t *testing.T) {
	t.Parallel()
	p := evalFixtureProject(t)
	evalOn(p, nil)
	cfgs, err := Resolve(p, nil)
	require.NoError(t, err)
	var cfg *Config
	for _, c := range cfgs {
		if c.Target.Name == TargetEval {
			cfg = c
		}
	}
	files := genEval(newGenerator(p), cfg)
	require.NotEmpty(t, files)
	largest, name := 0, ""
	sizes := map[string]int{}
	for _, f := range files {
		sizes[f.Path] = len(f.Data)
		if len(f.Data) > largest {
			largest, name = len(f.Data), f.Path
		}
	}
	assert.Greater(t, sizes["gen/eval/ts/bundle.ts"], sizes["gen/eval/bundle.json"])
	g := newGenerator(p)
	g.evalCap = largest - 1
	assert.Empty(t, genEval(g, cfg))
	last := g.findings[len(g.findings)-1]
	assert.Equal(t, CodeEvalTooLarge, last.Code)
	assert.Contains(t, last.Message, name)
	g = newGenerator(p)
	g.evalCap = largest
	assert.Len(t, genEval(g, cfg), len(files))
}
