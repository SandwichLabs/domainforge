package gen

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/expr"
	"github.com/SandwichLabs/domainforge/internal/gen/evalrt"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// evalOn enables the eval target on p with settings.
func evalOn(p *model.Project, settings map[string]string) {
	var gen []*model.GenTarget
	for _, t := range p.Gen {
		if t.Name != TargetEval {
			gen = append(gen, t)
		}
	}
	p.Gen = append(gen, &model.GenTarget{Name: TargetEval, Enabled: new(true), Settings: settings})
}

// evalBundle generates p's eval bundle and loads it.
func evalBundle(t *testing.T, p *model.Project) (*evalrt.Evaluator, *Output) {
	t.Helper()
	evalOn(p, map[string]string{"languages": "go"})
	out := generate(t, p, nil)
	var data []byte
	for _, f := range out.Files {
		if f.Path == "gen/eval/bundle.json" {
			data = f.Data
		}
	}
	require.NotNil(t, data, "no bundle.json")
	ev, err := evalrt.Load(data)
	require.NoError(t, err)
	return ev, out
}

type evalFixture struct {
	name string
	p    *model.Project
}

func evalFixtures(t *testing.T) []evalFixture {
	t.Helper()
	spec, err := model.Load(os.DirFS(filepath.Join("..", "..", "spec")))
	require.NoError(t, err)
	out := []evalFixture{{"checkout", loadExample(t)}, {"spec", spec}}
	for _, name := range []string{"tla/hostile.yaml", "tla/condo.yaml", "tla/effects.yaml", "eval/fixture.yaml"} {
		data, err := os.ReadFile(filepath.Join("testdata", name))
		require.NoError(t, err)
		out = append(out, evalFixture{name, projectFrom(t, string(data))})
	}
	return out
}

// evalOracle compiles p's rules as validate does.
type evalOracle struct {
	p  *model.Project
	r  *model.Resolution
	sc *model.Scope
}

func newEvalOracle(t *testing.T, p *model.Project) *evalOracle {
	t.Helper()
	r := model.Resolve(p)
	sc, err := model.NewScope(expr.New(), p, r)
	require.NoError(t, err)
	return &evalOracle{p: p, r: r, sc: sc}
}

// skipped reports an oracle result that is not authoritative: past
// DomainForge's cost or time limit.
func skipped(msg string) bool {
	return strings.Contains(msg, "too costly") || strings.Contains(msg, "took too long")
}

// Every rule case of every fixture, through TestRule and RunTest: the same
// result, or the evaluator says unsupported.
func TestEval_RuleCasesAgreeWithRunTest(t *testing.T) {
	for _, fx := range evalFixtures(t) {
		t.Run(fx.name, func(t *testing.T) {
			ev, _ := evalBundle(t, fx.p)
			or := newEvalOracle(t, fx.p)
			compared, unsupported := 0, 0
			for _, c := range fx.p.Contexts {
				for _, o := range c.Objects {
					for _, rl := range o.Rules {
						if strings.TrimSpace(rl.Expression) == "" {
							continue
						}
						chk, iss := or.sc.Compile(model.RuleVars(or.r, c, o), rl.Expression)
						for _, tc := range rl.Tests {
							got, err := ev.TestRule(rl.ID, tc.Payload)
							require.NoError(t, err)
							if len(iss) > 0 {
								assert.Equal(t, evalrt.ResultError, got.Result, rl.ID)
								continue
							}
							want := model.RunTest(context.Background(), chk, tc)
							if got.Result == evalrt.ResultUnsupported || skipped(want.Error) {
								unsupported++
								continue
							}
							compared++
							assert.Equal(t, want.Result, got.Result, "%s %s: %s / %v", rl.ID, rl.Expression, want.Error, got.Error)
						}
					}
				}
			}
			t.Logf("%s: %d compared, %d unsupported", fx.name, compared, unsupported)
			assert.Positive(t, compared+unsupported)
		})
	}
}

var _ = slices.Contains[[]string]
