package expr

import (
	"context"
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/model"
)

// instanceProject is the checkout example with an Order that has a field
// of every kind CheckInstance treats apart, and a prose rule.
func instanceProject(t *testing.T) (*model.Project, *model.Scope, *model.Context, *model.Object) {
	t.Helper()
	p := example(t)
	c, o := object(p, "Ordering", "Order")
	o.Fields = append(o.Fields,
		&model.Field{Name: "tags", Type: "list string", Enum: []string{"a", "b"}, MaxLength: new(2)},
		&model.Field{Name: "ratio", Type: "number", Enum: []string{"1.5", "2"}},
		&model.Field{Name: "amt", Type: "decimal", Enum: []string{"1.50"}, Scale: new(2)},
		&model.Field{Name: "flag", Type: "boolean", Enum: []string{"T"}},
		&model.Field{Name: "code", Type: "string", MinLength: new(2), MaxLength: new(4), Pattern: "^[A-Z]+$"},
		&model.Field{Name: "level", Type: "integer", Min: new(1.0), Max: new(5.0)},
		&model.Field{Name: "bad", Type: "string", Min: new(1.0)}, // rule.bad_constraint: min on text
		&model.Field{Name: "when", Type: "date", Enum: []string{"2024-02-29"}},
	)
	o.Rules = append(o.Rules, &model.Rule{ID: "R-900", Message: "in prose"},
		&model.Rule{ID: "R-901", Severity: "info", Expression: "level > 0", Message: "level"})
	sc, err := model.NewScope(New(), p, model.Resolve(p))
	require.NoError(t, err)
	return p, sc, c, o
}

func payload(t *testing.T, text string) map[string]any {
	t.Helper()
	v, err := model.ParsePayload(text, "payload")
	require.NoError(t, err)
	m, ok := v.(map[string]any)
	require.True(t, ok)
	return m
}

func issueKinds(fs model.InstanceFields) []string {
	out := []string{}
	for _, is := range fs.Issues {
		out = append(out, is.Path+":"+is.Kind)
	}
	return out
}

const validOrder = `{"id": "o1", "customer": "c1", "total": {"amount": 10, "currency": "EUR"},
  "lines": [{"id": "l1", "sku": "S", "quantity": 1, "price": {"amount": 10, "currency": "EUR"}}]}`

func TestCheckInstance(t *testing.T) {
	p, sc, c, o := instanceProject(t)
	ctx := context.Background()
	cases := []struct {
		name  string
		extra string // keys merged into validOrder's top level
		want  []string
		bad   []string
	}{
		{"valid", ``, []string{}, []string{}},
		{"required and identity, at every level", `"customer": null, "lines": [{"quantity": 1}]`,
			[]string{"customer:null", "lines[0].id:required", "lines[0].sku:required", "lines[0].price:required"}, []string{}},
		{"type, scale and null inside", `"lines": [{"id": "l1", "sku": "S", "quantity": 1.5, "price": {"amount": 10.005, "currency": null}}]`,
			[]string{"lines[0].quantity:type", "lines[0].price.amount:scale", "lines[0].price.currency:null"}, []string{"lines"}},
		{"not a list", `"tags": "a"`, []string{"tags:type"}, []string{"tags"}},
		{"enum per element, by value", `"tags": ["a", "c", null], "ratio": 1.50, "amt": 1.5, "flag": true, "when": "2024-02-29"`,
			[]string{"tags[1]:enum", "tags[2]:null", "tags:max_length"}, []string{}},
		{"enum misses", `"ratio": 1.4, "amt": "1.25", "flag": false, "when": "2024-03-01"`,
			[]string{"ratio:enum", "amt:enum", "flag:enum", "when:enum"}, []string{}},
		{"enum exact text", `"status": "Placed"`, []string{"status:enum"}, []string{}},
		{"constraints in order", `"code": "a", "level": 9`,
			[]string{"code:min_length", "code:pattern", "level:max"}, []string{}},
		{"constraint that does not type-check", `"bad": "x"`, []string{"bad:constraint"}, []string{}},
		{"date with a time", `"when": "2024-02-29T10:00:00Z"`, []string{"when:type"}, []string{"when"}},
	}
	for _, cs := range cases {
		t.Run(cs.name, func(t *testing.T) {
			m := payload(t, validOrder)
			for k, v := range payload(t, "{"+cs.extra+"}") {
				m[k] = v
			}
			got, err := model.CheckInstance(ctx, p, sc, c, o, m)
			require.NoError(t, err)
			assert.Equal(t, cs.want, issueKinds(got))
			assert.Equal(t, cs.bad, got.Unconverted)
			again, err := model.CheckInstance(ctx, p, sc, c, o, m)
			require.NoError(t, err)
			assert.Equal(t, got, again, "deterministic")
		})
	}
}

// A field's constraint issues are exactly rule test's verdict on it.
func TestCheckInstance_ConstraintsAreRuleTest(t *testing.T) {
	p, sc, c, o := instanceProject(t)
	ctx := context.Background()
	for _, name := range []string{"code", "level"} {
		f := model.FieldNamed(o, name)
		e, iss := model.FieldCheck(p, sc, c, o, f)
		require.Empty(t, iss)
		for _, v := range []string{`"A"`, `"AB"`, `"ABCDE"`, `"ab"`, `"ÄB"`, `0`, `1`, `5`, `6`, `-1`} {
			m := payload(t, fmt.Sprintf(`{%q: %s}`, name, v))
			got, err := model.CheckInstance(ctx, p, sc, c, o, m)
			require.NoError(t, err)
			typeIssue, constraintIssue := false, false
			for _, is := range got.Issues {
				if is.Path != name {
					continue
				}
				if is.Kind == model.IssueType {
					typeIssue = true
				} else {
					constraintIssue = true
				}
			}
			if typeIssue {
				continue
			}
			res := model.Evaluate(ctx, e, model.ObjectVars(m)).Result
			assert.Equal(t, res == model.ResultFail, constraintIssue, "%s = %s: rule test %s", name, v, res)
		}
	}
}

func TestCheckInstance_Limits(t *testing.T) {
	p, sc, c, o := instanceProject(t)
	ctx := context.Background()
	big := map[string]any{"code": strings.Repeat("x", model.MaxPayloadBytes+1)}
	_, err := model.CheckInstance(ctx, p, sc, c, o, big)
	var limit *model.LimitError
	require.ErrorAs(t, err, &limit)

	// Issues are capped: a list of 1024 bad elements, each three issues.
	lines := make([]any, model.MaxPayloadItems)
	for i := range lines {
		lines[i] = map[string]any{"quantity": "x"}
	}
	got, err := model.CheckInstance(ctx, p, sc, c, o, map[string]any{"lines": lines})
	require.NoError(t, err)
	assert.Len(t, got.Issues, model.MaxInstanceIssues)
	assert.True(t, got.Truncated)
	assert.Equal(t, []string{"lines"}, got.Unconverted)
}

func TestInstanceRules(t *testing.T) {
	p, sc, c, o := instanceProject(t)
	ctx := context.Background()
	results := func(text string, drop []string) map[string]string {
		rs, err := model.InstanceRules(ctx, p, sc, c, o, payload(t, text), drop)
		require.NoError(t, err)
		out := map[string]string{}
		for _, r := range rs {
			out[r.ID] = r.Result + strings.Join(r.Missing, ",")
		}
		return out
	}
	assert.Equal(t, map[string]string{"R-001": "pass", "R-002": "pass", "R-900": "prose", "R-901": "uncheckedlevel"},
		results(validOrder, nil))
	assert.Equal(t, map[string]string{"R-001": "uncheckedlines", "R-002": "uncheckedlines", "R-900": "prose", "R-901": "fail"},
		results(`{"lines": "x", "total": {"amount": 1, "currency": "EUR"}, "level": 0}`, []string{"lines"}))
	// A null stays in, as in a simulation: evaluated, and an error.
	assert.Equal(t, "error", results(`{"level": null}`, nil)["R-901"])
}

// object check's rules are machine simulate's baseline: the same rules
// fail or err, and the same are unchecked with the same missing fields.
func TestInstanceRules_AreTheSimulatorsBaseline(t *testing.T) {
	p := example(t)
	c, o := object(p, "Ordering", "Order")
	sc, err := model.NewScope(New(), p, model.Resolve(p))
	require.NoError(t, err)
	ctx := context.Background()
	for _, text := range []string{
		`{"status": "draft"}`,
		`{"status": "draft", "lines": []}`,
		`{"status": "draft", "lines": [], "total": {"amount": 1, "currency": "EUR"}}`,
		`{"status": "draft", "lines": [{"quantity": 2, "price": {"amount": 5, "currency": "USD"}}], "total": {"amount": 10, "currency": "EUR"}}`,
		`{"status": "draft", "lines": [{"quantity": null}], "total": {"amount": 10, "currency": "EUR"}}`,
		`{"status": "draft", "lines": [{"price": {}}], "total": {}}`,
	} {
		m := payload(t, text)
		sim, err := model.Simulate(ctx, p, sc, c, o, o.Machines[0], model.SimInput{Object: m})
		require.NoError(t, err, text)
		rs, err := model.InstanceRules(ctx, p, sc, c, o, m, nil)
		require.NoError(t, err, text)
		var failing []model.SimRuleResult
		var unchecked []model.SimRuleUnchecked
		for _, r := range rs {
			switch r.Result {
			case model.ResultFail, model.ResultError:
				failing = append(failing, model.SimRuleResult{Rule: r.ID, Result: r.Result, Message: r.Message, Error: r.Error})
			case model.ResultUnchecked:
				unchecked = append(unchecked, model.SimRuleUnchecked{Rule: r.ID, Missing: r.Missing})
			}
		}
		assert.Equal(t, sim.StartRules, failing, text)
		assert.Equal(t, sim.Unchecked, unchecked, text)
	}
}

// Coerce checks a double's range before converting it to an int64.
func TestCoerce_IntegerFromDouble(t *testing.T) {
	p := example(t)
	sc, err := model.NewScope(New(), p, model.Resolve(p))
	require.NoError(t, err)
	it := model.ExprType{Kind: model.ExprInt}
	for _, x := range []float64{0, -1, 1 << 53, -(1 << 63), math.Nextafter(1<<63, 0)} {
		v, err := sc.Coerce(it, x, "n")
		require.NoError(t, err, "%v", x)
		assert.Equal(t, int64(x), v)
	}
	for _, x := range []float64{1 << 63, 1 << 64, -(1 << 64), math.Inf(1), math.Inf(-1), math.NaN(), 0.5} {
		_, err := sc.Coerce(it, x, "n")
		assert.Error(t, err, "%v", x)
	}
}
