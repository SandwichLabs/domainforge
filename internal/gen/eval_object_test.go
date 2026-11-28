package gen

import (
	"context"
	"encoding/json"
	"math"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/decimal/decimaltest"
	"github.com/SandwichLabs/domainforge/internal/gen/evalrt"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// evalPool are the values the mutations put in a payload.
func evalPool() []any {
	return []any{nil, true, false, "", "x", "héllo", "AB", "EUR", "2024-01-01", "2024-01-01T10:00:00Z", "1h30m", "1.50", "NaN",
		int64(0), int64(1), int64(-1), int64(2), int64(7), int64(1000), int64(math.MaxInt64), int64(math.MinInt64),
		decimaltest.MustParse("0.5"), decimaltest.MustParse("1.505"), decimaltest.MustParse("1.5"), decimaltest.MustParse("12345678901234567890123"),
		[]any{}, []any{int64(1)}, []any{"a", "b"}, []any{nil}, map[string]any{},
		map[string]any{"amount": int64(1), "cur": "EUR"}, map[string]any{"amount": "x"},
		[]any{map[string]any{"qty": int64(2), "price": map[string]any{"amount": int64(3), "cur": "USD"}}}}
}

// evalMutations are payloads near base: a few keys (the object's fields,
// self, an undeclared one) each set to a pool value or removed, or a key
// one level down in a mapping set.
func evalMutations(o *model.Object, base map[string]any, rnd *rand.Rand, n int) []map[string]any {
	keys := []string{"self", "zz"}
	for _, f := range o.Fields {
		keys = append(keys, f.Name)
	}
	pool := evalPool()
	out := []map[string]any{base}
	for range n {
		m, _ := model.ClonePayload(base).(map[string]any)
		for range 1 + rnd.IntN(3) {
			k := keys[rnd.IntN(len(keys))]
			switch rnd.IntN(4) {
			case 0:
				delete(m, k)
			case 1:
				if inner, ok := m[k].(map[string]any); ok && len(inner) > 0 {
					ik := sortedKeysOf(inner)[rnd.IntN(len(inner))]
					inner[ik] = model.ClonePayload(pool[rnd.IntN(len(pool))])
					continue
				}
				m[k] = model.ClonePayload(pool[rnd.IntN(len(pool))])
			default:
				m[k] = model.ClonePayload(pool[rnd.IntN(len(pool))])
			}
		}
		out = append(out, m)
	}
	return out
}

func sortedKeysOf(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

type evalIssue struct{ path, kind string }

// evalWireModel is a payload as DomainForge reads the same JSON
// (ParsePayload).
func evalWireModel(t *testing.T, v map[string]any) map[string]any {
	t.Helper()
	data, err := json.Marshal(v)
	require.NoError(t, err)
	got, err := model.ParsePayload(string(data), "payload")
	require.NoError(t, err)
	m, _ := got.(map[string]any)
	return model.PayloadOrEmpty(m)
}

// CheckObject against CheckInstance and InstanceRules, over every rule
// case and mutations of it: the same issues (path and kind) and rule
// results, leaving out what the evaluator says it does not support and
// what is not authoritative (constraint_error, too costly).
func TestEval_CheckObjectAgreesWithCheckInstance(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, fx := range evalFixtures(t) {
		t.Run(fx.name, func(t *testing.T) {
			ev, _ := evalBundle(t, fx.p)
			or := newEvalOracle(t, fx.p)
			rnd := rand.New(rand.NewPCG(1, 2))
			compared, rulesCompared, skippedRules, issues, okCompared := 0, 0, 0, 0, 0
			for _, c := range fx.p.Contexts {
				for _, o := range c.Objects {
					bases := []map[string]any{{}}
					for _, rl := range o.Rules {
						for _, tc := range rl.Tests {
							bases = append(bases, model.PayloadOrEmpty(tc.Payload))
						}
					}
					var payloads []map[string]any
					for _, b := range bases {
						payloads = append(payloads, evalMutations(o, b, rnd, 30)...)
					}
					for _, pl := range payloads {
						mp := evalWireModel(t, pl)
						got, gerr := ev.CheckObject(c.Name+"."+o.Name, evalWire(t, pl))
						fields, werr := model.CheckInstance(ctx, fx.p, or.sc, o, mp)
						var rules []model.InstanceRule
						if werr == nil {
							rules, werr = model.InstanceRules(ctx, fx.p, or.sc, c, o, mp, fields.Unconverted)
						}
						require.Equal(t, werr != nil, gerr != nil, "%s %v: %v / %v", o.Name, pl, werr, gerr)
						if werr != nil {
							continue
						}
						compared++
						unsup := map[string]bool{}
						// excluded: something left out of the comparison, so
						// ok is not compared either.
						excluded := false
						var mine []evalIssue
						for _, is := range got.Fields {
							switch is.Kind {
							case "unsupported":
								unsup[is.Path+"\x00"+is.Constraint] = true
								excluded = true
							case model.IssueConstraintError:
								excluded = true
							default:
								mine = append(mine, evalIssue{is.Path, is.Kind})
							}
						}
						var theirs []evalIssue
						for _, is := range fields.Issues {
							if is.Kind == model.IssueConstraintError || unsup[is.Path+"\x00"+is.Kind] {
								excluded = true
								continue
							}
							theirs = append(theirs, evalIssue{is.Path, is.Kind})
						}
						issues += len(theirs)
						require.Equal(t, theirs, mine, "%s %v", o.Name, pl)
						assert.Equal(t, fields.Truncated, got.Truncated)
						require.Len(t, got.Rules, len(rules))
						// ok as object check computes it (core's ObjectCheck).
						ok := len(fields.Issues) == 0
						for i, r := range rules {
							if r.Severity == "error" && (r.Result == model.ResultFail || r.Result == model.ResultError) {
								ok = false
							}
							g := got.Rules[i]
							if g.Result == evalrt.ResultUnsupported || r.Limit {
								skippedRules++
								excluded = true
								continue
							}
							rulesCompared++
							require.Equal(t, r.Result, g.Result, "%s %s %v: %s / %v", o.Name, r.ID, pl, r.Error, g.Error)
							if r.Result == model.ResultUnchecked {
								require.Equal(t, r.Missing, g.Missing, r.ID)
							}
						}
						if !excluded {
							okCompared++
							require.Equal(t, ok, got.OK, "%s %v", o.Name, pl)
						}
					}
				}
			}
			t.Logf("%s: %d states (%d issues, %d ok compared), %d rule results compared, %d unsupported", fx.name, compared, issues, okCompared, rulesCompared, skippedRules)
			assert.Positive(t, compared)
			assert.Positive(t, okCompared)
		})
	}
}
