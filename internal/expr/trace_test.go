package expr

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/model"
)

// The trace tests' object: Shop.Order, with lines of Shop.Line.
func traceTypes() map[string][]model.ExprField {
	return map[string][]model.ExprField{
		"Shop.Line": {{Name: "qty", Type: ty(model.ExprInt)}, {Name: "price", Type: ty(model.ExprDecimal)}},
		"Shop.Order": {
			{Name: "n", Type: ty(model.ExprInt)},
			{Name: "xs", Type: list(ty(model.ExprInt))},
			{Name: "m", Type: ty(model.ExprDyn)},
			{Name: "name", Type: ty(model.ExprString)},
			{Name: "total", Type: ty(model.ExprDecimal)},
			{Name: "amount", Type: ty(model.ExprDouble)},
			{Name: "items", Type: list(obj("Shop.Line"))},
			{Name: "when", Type: ty(model.ExprTimestamp)},
			{Name: "ttl", Type: ty(model.ExprDuration)},
			{Name: "a", Type: ty(model.ExprBool)},
			{Name: "b", Type: ty(model.ExprBool)},
			{Name: "c", Type: ty(model.ExprBool)},
			{Name: "d", Type: ty(model.ExprBool)},
			{Name: "tags", Type: list(ty(model.ExprString))},
			{Name: "order", Type: obj("Shop.Order")},
		},
	}
}

func traceVars() []model.ExprVar {
	var vars []model.ExprVar
	for _, f := range traceTypes()["Shop.Order"] {
		vars = append(vars, model.ExprVar(f))
	}
	return append(vars, model.ExprVar{Name: model.VarSelf, Type: obj("Shop.Order")})
}

// tracePayload is the default payload: order is the same object nested.
const tracePayload = `{"n": 2, "xs": [3, 1], "m": {"a": 1, "z": 2}, "name": "é𝄞x", "total": "7.5", "amount": 0.5,
 "items": [{"qty": 1, "price": "2.50"}, {"qty": 0, "price": "5"}], "when": "2024-01-02T03:04:05Z", "ttl": "1h30m",
 "a": false, "b": true, "c": true, "d": true, "tags": ["x", "y"],
 "order": {"n": 3, "total": "7.5", "items": [{"qty": 1}], "name": "o"}}`

func traceScopeT(t testing.TB) *model.Scope {
	t.Helper()
	sc, err := model.NewScopeFor(New(), traceTypes())
	require.NoError(t, err)
	return sc
}

// traceRun compiles src, evaluates it on payload as rule test does and
// traces it.
func traceRun(t testing.TB, sc *model.Scope, src, payload string) (*model.Trace, model.TestResult) {
	t.Helper()
	e, issues := sc.Compile(traceVars(), src)
	require.Empty(t, issues, src)
	p, err := model.ParsePayload(payload, "payload")
	require.NoError(t, err)
	m, ok := p.(map[string]any)
	require.True(t, ok)
	vars := model.ObjectVars(m)
	res := model.Evaluate(context.Background(), e, vars)
	return model.TraceResult(context.Background(), e, vars, res), res
}

func traceJSON(t testing.TB, tr *model.Trace) string {
	t.Helper()
	b, err := json.Marshal(tr)
	require.NoError(t, err)
	return string(b)
}

// A trace node that reads a date field writes its day (2026-03-02), at any
// depth (an element of a list date, an object's date field); a computed
// timestamp and a datetime stay RFC 3339 (docs/contract.md, Dates and
// other values).
func TestTrace_DatesWrittenAsDays(t *testing.T) {
	t.Parallel()
	date := model.ExprType{Kind: model.ExprTimestamp, Date: true}
	types := map[string][]model.ExprField{
		"Lib.Loan": {
			{Name: "due", Type: date},
			{Name: "at", Type: ty(model.ExprTimestamp)},
			{Name: "dues", Type: list(date)},
			{Name: "inner", Type: obj("Lib.Loan")},
		},
	}
	sc, err := model.NewScopeFor(New(), types)
	require.NoError(t, err)
	vars := []model.ExprVar{{Name: model.VarSelf, Type: obj("Lib.Loan")}}
	for _, f := range types["Lib.Loan"] {
		vars = append(vars, model.ExprVar(f))
	}
	src := `due < at && dues[0] == inner.due && self.due + duration('24h') > at`
	e, issues := sc.Compile(vars, src)
	require.Empty(t, issues)
	p, err := model.ParsePayload(`{"due": "2026-03-02", "at": "2026-03-05T00:00:00Z", "dues": ["2026-03-02"], "inner": {"due": "2026-03-02T00:00:00Z"}}`, "payload")
	require.NoError(t, err)
	m, ok := p.(map[string]any)
	require.True(t, ok)
	vm := model.ObjectVars(m)
	res := model.Evaluate(context.Background(), e, vm)
	tr := model.TraceResult(context.Background(), e, vm, res)
	require.NotNil(t, tr)
	got := map[string]string{}
	for _, n := range tr.Nodes {
		if n.State == model.TraceValue && n.Value != nil {
			b, err := json.Marshal(*n.Value)
			require.NoError(t, err)
			var str string
			if json.Unmarshal(b, &str) == nil {
				got[n.Text] = str
			}
		}
	}
	assert.Equal(t, "2026-03-02", got["due"])
	assert.Equal(t, "2026-03-02", got["dues[0]"])
	assert.Equal(t, "2026-03-02", got["inner.due"])
	assert.Equal(t, "2026-03-05T00:00:00Z", got["at"])
	assert.Equal(t, "2026-03-03T00:00:00Z", got["self.due + duration('24h')"])
}
