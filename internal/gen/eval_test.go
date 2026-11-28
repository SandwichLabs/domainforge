package gen

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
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

// evalFixtureMemo holds the fixtures loaded once for the test binary;
// evalFixtures hands out copies (callers edit them: evalOn sets p.Gen).
var evalFixtureMemo struct {
	mu sync.Mutex
	fx []evalFixture
}

// evalFixtures are the eval target's differential fixtures, each a fresh
// copy (model.Clone) of the projects loaded on the first call.
func evalFixtures(t *testing.T) []evalFixture {
	t.Helper()
	evalFixtureMemo.mu.Lock()
	defer evalFixtureMemo.mu.Unlock()
	if evalFixtureMemo.fx == nil {
		evalFixtureMemo.fx = loadEvalFixtures(t)
	}
	out := make([]evalFixture, len(evalFixtureMemo.fx))
	for i, fx := range evalFixtureMemo.fx {
		out[i] = evalFixture{fx.name, model.Clone(fx.p)}
	}
	return out
}

func loadEvalFixtures(t *testing.T) []evalFixture {
	t.Helper()
	spec, err := model.Load(os.DirFS(filepath.Join("..", "..", "spec")))
	require.NoError(t, err)
	out := []evalFixture{{"checkout", loadExample(t)}, {"spec", spec}}
	for _, name := range []string{"tla/hostile.yaml", "tla/condo.yaml", "tla/effects.yaml", "eval/fixture.yaml", "eval/machines.yaml"} {
		data, err := os.ReadFile(filepath.Join("testdata", name))
		require.NoError(t, err)
		out = append(out, evalFixture{name, projectFrom(t, string(data))})
	}
	return append(out, evalFixture{"eval/imports", evalMachineImportProject(t)}, evalFixture{"eval/stale-refs", evalStaleRefsProject(t)})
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

// skipped reports an oracle error that is not authoritative: an
// evaluation past DomainForge's cost or time limit (model.ErrEvalLimit;
// the results carry it as Limit).
func skipped(err error) bool { return errors.Is(err, model.ErrEvalLimit) }

// Every rule case of every fixture, through TestRule and RunTest: the same
// result, or the evaluator says unsupported.
func TestEval_RuleCasesAgreeWithRunTest(t *testing.T) {
	t.Parallel()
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
							got, err := ev.TestRule(rl.ID, evalWire(t, tc.Payload))
							require.NoError(t, err)
							if len(iss) > 0 {
								assert.Equal(t, evalrt.ResultError, got.Result, rl.ID)
								continue
							}
							want := model.RunTest(context.Background(), chk, tc)
							if got.Result == evalrt.ResultUnsupported || want.Limit {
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
			if fx.name == "spec" || fx.name == "eval/fixture.yaml" {
				assert.Positive(t, compared)
			}
		})
	}
}

var _ = slices.Contains[[]string]

// evalWire is a payload as a caller hands it over: JSON read with
// UseNumber, so numbers keep their digits.
func evalWire(t *testing.T, v any) map[string]any {
	t.Helper()
	m, _ := v.(map[string]any)
	data, err := json.Marshal(model.PayloadOrEmpty(m))
	require.NoError(t, err)
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var out map[string]any
	require.NoError(t, dec.Decode(&out))
	return out
}

func evalFixtureProject(t *testing.T) *model.Project {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "eval", "fixture.yaml"))
	require.NoError(t, err)
	return projectFrom(t, string(data))
}

// The fixture is a valid model: every case gives what it expects in
// DomainForge (so the emitted eval_test.go passes on it).
func TestEval_FixtureIsValid(t *testing.T) {
	t.Parallel()
	p := evalFixtureProject(t)
	for _, pr := range model.Validate(context.Background(), p, model.Options{Expressions: expr.New()}) {
		assert.NotEqual(t, "error", string(pr.Severity), "%s %s", pr.Code, pr.Message)
	}
}
