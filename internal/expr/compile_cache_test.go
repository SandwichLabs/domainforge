package expr

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"cel.dev/cel-go/common/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// recExprs is CEL that records what each compile it runs makes, by text
// and variables, so a test can reach the program behind a model.Check.
type recExprs struct {
	mu   *sync.Mutex
	made map[string]*compiled
	n    *int
}

func newRecExprs() recExprs {
	return recExprs{mu: &sync.Mutex{}, made: map[string]*compiled{}, n: new(int)}
}

type recScope struct {
	*scope
	rec recExprs
}

func (r recExprs) NewScope(objects map[string][]model.ExprField) (model.ExprScope, error) {
	sc, err := New().NewScope(objects)
	if err != nil {
		return nil, err
	}
	s, ok := sc.(*scope)
	if !ok {
		return nil, fmt.Errorf("the engine's scope is a %T", sc)
	}
	return recScope{s, r}, nil
}

func recKey(vars []model.ExprVar, src string) string {
	data, _ := json.Marshal(vars)
	return string(data) + "\x00" + src
}

func (s recScope) Compile(vars []model.ExprVar, src string) (model.Expression, []model.ExprIssue) {
	e, iss := s.scope.Compile(vars, src)
	s.rec.mu.Lock()
	defer s.rec.mu.Unlock()
	*s.rec.n++
	if c, ok := e.(*compiled); ok {
		s.rec.made[recKey(vars, src)] = c
	}
	return e, iss
}

// cacheCase is one expression over its variables with the payloads it is
// evaluated on.
type cacheCase struct {
	what     string
	vars     []model.ExprVar
	src      string
	payloads []map[string]any
}

// cacheFixtures are the projects the eval target's differential tests use
// (internal/gen's evalFixtures, less the two built in code there).
func cacheFixtures(t *testing.T) map[string]*model.Project {
	t.Helper()
	out := map[string]*model.Project{"checkout": example(t)}
	spec, err := model.Load(os.DirFS("../../spec"))
	require.NoError(t, err)
	out["spec"] = spec
	for _, name := range []string{"tla/hostile.yaml", "tla/condo.yaml", "tla/effects.yaml", "eval/fixture.yaml", "eval/machines.yaml"} {
		data, err := os.ReadFile(filepath.Join("..", "gen", "testdata", name))
		require.NoError(t, err)
		out[name] = docProject(t, string(data))
	}
	return out
}

func docProject(t *testing.T, doc string) *model.Project {
	t.Helper()
	parsed, err := model.ParseDocument([]byte(doc))
	require.NoError(t, err)
	p := &model.Project{Name: "Test", Namespace: "com.example.test"}
	_, err = model.ApplyDocument(p, parsed)
	require.NoError(t, err)
	return p
}

// cacheCases are every rule (over RuleVars), every constraint part (over
// the object's fields) and every guard (GuardVars) of p, each evaluated on
// every rule case payload of its object and an empty one.
func cacheCases(p *model.Project) []cacheCase {
	r := model.Resolve(p)
	var out []cacheCase
	for _, c := range p.Contexts {
		for _, o := range c.Objects {
			out = append(out, objectCacheCases(r, c, o)...)
		}
	}
	return out
}

func objectCacheCases(r *model.Resolution, c *model.Context, o *model.Object) []cacheCase {
	var out []cacheCase
	pls := []map[string]any{{}}
	for _, rl := range o.Rules {
		for _, tc := range rl.Tests {
			pls = append(pls, model.PayloadOrEmpty(tc.Payload))
		}
	}
	rvars := model.RuleVars(r, c, o)
	for _, rl := range o.Rules {
		if strings.TrimSpace(rl.Expression) != "" {
			out = append(out, cacheCase{"rule " + rl.ID, rvars, rl.Expression, pls})
		}
	}
	var fvars []model.ExprVar
	for _, f := range o.Fields {
		fvars = append(fvars, model.ExprVar{Name: f.Name, Type: model.FieldExpr(r, o, f)})
	}
	for _, f := range o.Fields {
		for _, part := range model.ConstraintParts(f) {
			out = append(out, cacheCase{"constraint " + o.Name + "." + f.Name, fvars, part.Expr, pls})
		}
	}
	for _, m := range o.Machines {
		for _, tr := range m.Transitions {
			if tr.Guard != "" {
				out = append(out, cacheCase{"guard " + m.Name + "/" + tr.Key(), model.GuardVars(r, c, o, tr), tr.Guard, pls})
			}
		}
	}
	return out
}

// costCases are expressions at the edge of the cost limit (internal/gen's
// budgetExt corpus), on inputs either side of it, so a memo that changed a
// cost would flip a verdict.
func costCases() []cacheCase {
	vars := []model.ExprVar{{Name: "xs", Type: model.ExprType{Kind: model.ExprList, Elem: &model.ExprType{Kind: model.ExprInt}}}, {Name: "s", Type: model.ExprType{Kind: model.ExprString}}}
	srcs := []string{
		"xs.map(a, xs.filter(b, b < a).size()).size() >= 0",
		"xs.all(a, xs.exists(b, b == a))",
		"xs.sortBy(a, -a).distinct().size() >= 0",
		"[xs, xs].flatten().sort().reverse().slice(0, 1).size() == 1 && xs.hasAll(xs)",
		"s.split('').size() >= 0 && s.indexOf(s.substring(1)) >= -1 && s.upperAscii().size() >= 0",
		"s.matches('(a|é)+x') || s.lastIndexOf('\U0001F600') >= -1",
		"s.split('😀').map(p, p + s).sortBy(x, x).size() >= 0",
	}
	var pls []map[string]any
	for _, k := range []int{1, 8, 64, 200, 400, 700, 1000} {
		xs := make([]any, k)
		for i := range xs {
			xs[i] = int64((i * 7919) % (k + 1))
		}
		pls = append(pls, map[string]any{"xs": xs, "s": strings.Repeat("aé\U0001F600", k*2)})
	}
	var out []cacheCase
	for i, src := range srcs {
		out = append(out, cacheCase{fmt.Sprintf("cost C-%d", i+1), vars, src, pls})
	}
	return out
}

// evalCost evaluates c's production program on bound values: its value
// (as text), its error and its actual cost.
func evalCost(t *testing.T, c *compiled, bound map[string]any) (string, string, uint64) {
	t.Helper()
	out, det, err := c.prg.ContextEval(context.Background(), bound)
	var cost uint64
	if det != nil && det.ActualCost() != nil {
		cost = *det.ActualCost()
	}
	val, msg := "", ""
	if err != nil {
		msg = evalError(err).Error()
	} else if out != nil {
		val = fmt.Sprintf("%v %v", out.Type(), out.Value())
		if _, isErr := out.(*types.Err); isErr {
			msg = val
		}
	}
	return val, msg, cost
}

// Scope.Compile's memo against compiling afresh, over every rule,
// constraint and guard of the fixtures and the cost-edge corpus: a hit
// from another call (its own variables slice) is the Check the first call
// made, and it gives what a fresh scope's compile gives, in issues, Bind,
// result, error, what it reads, its trace and its evaluation's exact cost.
func TestScopeCompile_CachedEqualsFresh(t *testing.T) {
	ctx := context.Background()
	fixtures := cacheFixtures(t)
	names := slices.Sorted(func(yield func(string) bool) {
		for k := range fixtures {
			if !yield(k) {
				return
			}
		}
	})
	names = append(names, "cost")
	compared, costed, costly := 0, 0, 0
	for _, name := range names {
		var cases []cacheCase
		var objects map[string][]model.ExprField
		if name == "cost" {
			cases, objects = costCases(), map[string][]model.ExprField{}
		} else {
			p := fixtures[name]
			cases, objects = cacheCases(p), model.ExprObjects(p, model.Resolve(p))
		}
		t.Run(name, func(t *testing.T) {
			rec := newRecExprs()
			cached, err := model.NewScopeFor(rec, objects)
			require.NoError(t, err)
			for _, cc := range cases {
				first, iss1 := cached.Compile(cc.vars, cc.src)
				before := *rec.n
				hit, iss2 := cached.Compile(slices.Clone(cc.vars), cc.src)
				require.Equal(t, before, *rec.n, "%s: the second compile is a hit", cc.what)
				require.Same(t, first, hit, cc.what)
				require.Equal(t, iss1, iss2, cc.what)

				frec := newRecExprs()
				fsc, err := model.NewScopeFor(frec, objects)
				require.NoError(t, err)
				fresh, issF := fsc.Compile(cc.vars, cc.src)
				require.Equal(t, issF, iss2, cc.what)
				if fresh == nil {
					require.Nil(t, hit, cc.what)
					continue
				}
				assert.Equal(t, fresh.Fields(), hit.Fields(), cc.what)
				assert.Equal(t, fresh.Deep(), hit.Deep(), cc.what)
				assert.Equal(t, fresh.DoubleEquality(), hit.DoubleEquality(), cc.what)
				hc, fc := rec.made[recKey(cc.vars, cc.src)], frec.made[recKey(cc.vars, cc.src)]
				require.NotNil(t, hc, cc.what)
				require.NotNil(t, fc, cc.what)
				for _, pl := range cc.payloads {
					vars := map[string]any{model.VarSelf: pl}
					for k, v := range pl {
						vars[k] = v
					}
					hb, herr := hit.Bind(vars)
					fb, ferr := fresh.Bind(vars)
					require.Equal(t, fmt.Sprint(ferr), fmt.Sprint(herr), cc.what)
					if ferr != nil {
						continue
					}
					require.Equal(t, fb, hb, cc.what)
					hok, herr := hit.EvalBound(ctx, hb)
					fok, ferr := fresh.EvalBound(ctx, fb)
					assert.Equal(t, fok, hok, "%s %v", cc.what, pl)
					assert.Equal(t, fmt.Sprint(ferr), fmt.Sprint(herr), "%s %v", cc.what, pl)
					hv, hm, hcost := evalCost(t, hc, hb)
					fv, fm, fcost := evalCost(t, fc, fb)
					assert.Equal(t, fv, hv, "%s %v", cc.what, pl)
					assert.Equal(t, fm, hm, "%s %v", cc.what, pl)
					assert.Equal(t, fcost, hcost, "%s %v: the cost", cc.what, pl)
					if fcost > 0 {
						costed++
					}
					if strings.Contains(fm, "too costly") {
						costly++
					}
					res := model.TestResult{Result: model.ResultPass}
					if !fok || ferr != nil {
						res.Result = model.ResultFail
					}
					assert.Equal(t, model.TraceResult(ctx, fresh, vars, res), model.TraceResult(ctx, hit, vars, res), "%s %v: the trace", cc.what, pl)
					compared++
				}
			}
		})
	}
	t.Logf("%d evaluations compared, %d with a cost, %d too costly", compared, costed, costly)
	assert.Greater(t, compared, 1000)
	assert.Greater(t, costed, 1000)
	assert.Positive(t, costly, "the cost corpus reaches the limit")
}

// The case memo keys on a decimal's scale: a case remembered under scale
// 2 is not reused once the field's scale is 1 (where its value no longer
// converts), so a validation with the memo reports what one without it
// does.
func TestCaseMemo_KeysOnScale(t *testing.T) {
	doc := func(scale int) string {
		return fmt.Sprintf(`contexts:
  - name: M
    objects:
      - name: Thing
        kind: aggregate
        fields:
          - {name: amount, type: decimal, scale: %d}
        rules:
          - id: R-1
            expression: "amount > decimal('1')"
            tests:
              - {expect: pass, payload: {amount: 1.25}}
`, scale)
	}
	codes := func(probs []contract.Problem) []string {
		var out []string
		for _, p := range probs {
			if p.Code == model.CodeRuleTestFailed {
				out = append(out, p.Code+" "+p.Message)
			}
		}
		return out
	}
	memo := model.NewCaseMemo()
	opts := func(m *model.CaseMemo) model.Options { return model.Options{Expressions: New(), Cases: m} }
	p2 := docProject(t, doc(2))
	require.Empty(t, codes(model.Validate(context.Background(), p2, opts(memo))), "scale 2: 1.25 passes")
	p1 := docProject(t, doc(1))
	want := codes(model.Validate(context.Background(), p1, opts(nil)))
	require.NotEmpty(t, want, "scale 1: 1.25 does not convert")
	assert.Equal(t, want, codes(model.Validate(context.Background(), p1, opts(memo))))
}
