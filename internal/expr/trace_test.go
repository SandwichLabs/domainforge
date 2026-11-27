package expr

import (
	"context"
	"encoding/json"
	"testing"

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
		vars = append(vars, model.ExprVar{Name: f.Name, Type: f.Type})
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
	vars := model.ObjectVars(p.(map[string]any))
	res := model.Evaluate(context.Background(), e, vars)
	return model.TraceResult(context.Background(), e, vars, res), res
}

func traceOf(t testing.TB, src string) *model.Trace {
	t.Helper()
	tr, _ := traceRun(t, traceScopeT(t), src, tracePayload)
	return tr
}

func traceJSON(t testing.TB, tr *model.Trace) string {
	t.Helper()
	b, err := json.Marshal(tr)
	require.NoError(t, err)
	return string(b)
}
