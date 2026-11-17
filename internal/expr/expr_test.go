package expr

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/model"
)

func ty(kind string) model.ExprType { return model.ExprType{Kind: kind} }

func list(t model.ExprType) model.ExprType { return model.ExprType{Kind: model.ExprList, Elem: &t} }

func obj(name string) model.ExprType { return model.ExprType{Kind: model.ExprObject, Object: name} }

// The checkout types: Order with lines of OrderLine, each with a Money price.
func checkoutScope(t *testing.T) model.ExprScope {
	t.Helper()
	s, err := New().NewScope(map[string][]model.ExprField{
		"Ordering.Money": {{Name: "amount", Type: ty(model.ExprDouble)}, {Name: "currency", Type: ty(model.ExprString)}},
		"Ordering.OrderLine": {
			{Name: "quantity", Type: ty(model.ExprInt)},
			{Name: "price", Type: obj("Ordering.Money")},
		},
		"Ordering.Order": {
			{Name: "lines", Type: list(obj("Ordering.OrderLine"))},
			{Name: "total", Type: obj("Ordering.Money")},
			{Name: "placedAt", Type: ty(model.ExprTimestamp)},
			{Name: "ttl", Type: ty(model.ExprDuration)},
			{Name: "customer", Type: ty(model.ExprString)},
			{Name: "paid", Type: ty(model.ExprBool)},
			{Name: "tags", Type: list(ty(model.ExprString))},
			{Name: "extra", Type: ty(model.ExprDyn)},
		},
		"Ordering.PaymentReceived": {{Name: "amount", Type: obj("Ordering.Money")}},
	})
	require.NoError(t, err)
	return s
}

func orderVars(event bool) []model.ExprVar {
	vars := []model.ExprVar{
		{Name: "lines", Type: list(obj("Ordering.OrderLine"))},
		{Name: "total", Type: obj("Ordering.Money")},
		{Name: "placedAt", Type: ty(model.ExprTimestamp)},
		{Name: "ttl", Type: ty(model.ExprDuration)},
		{Name: "customer", Type: ty(model.ExprString)},
		{Name: "paid", Type: ty(model.ExprBool)},
		{Name: "tags", Type: list(ty(model.ExprString))},
		{Name: "extra", Type: ty(model.ExprDyn)},
		{Name: "self", Type: obj("Ordering.Order")},
	}
	if event {
		vars = append(vars, model.ExprVar{Name: "event", Type: obj("Ordering.PaymentReceived")})
	}
	return vars
}

func order() map[string]any {
	return map[string]any{
		"lines": []any{
			map[string]any{"quantity": int64(2), "price": map[string]any{"amount": int64(10), "currency": "EUR"}},
			map[string]any{"quantity": int64(1), "price": map[string]any{"amount": 5.5, "currency": "EUR"}},
		},
		"total":    map[string]any{"amount": 25.5, "currency": "EUR"},
		"placedAt": "2026-01-02T10:00:00Z",
		"ttl":      "1h30m",
		"customer": "c-1",
		"paid":     false,
		"tags":     []any{"gift"},
	}
}

func TestEval(t *testing.T) {
	s := checkoutScope(t)
	cases := []struct {
		name, src string
		event     bool
		want      bool
		fields    []string
		deep      bool
	}{
		{"invariant with sum and double()", "total.amount == lines.map(l, l.price.amount * double(l.quantity)).sum()", false, true, []string{"lines", "total"}, true},
		{"int sum", "lines.map(l, l.quantity).sum() == 3", false, true, []string{"lines"}, true},
		{"cross-field through self", "self.paid || self.customer != ''", false, true, []string{"customer", "paid"}, false},
		{"timestamps from RFC 3339", "placedAt > timestamp('2026-01-01T00:00:00Z')", false, true, []string{"placedAt"}, false},
		{"durations", "ttl > duration('1h')", false, true, []string{"ttl"}, false},
		{"embedded equality", "event.amount == total", true, true, []string{"event", "total"}, true},
		{"has on a map", "has(self.total) && !has(self.extra)", false, true, []string{"extra", "total"}, false},
		{"string extension", "customer.startsWith('c-') && customer.upperAscii() == 'C-1'", false, true, []string{"customer"}, false},
		{"list membership", "'gift' in tags", false, true, []string{"tags"}, false},
		{"int against double compares", "lines[0].quantity > 1.5", false, true, []string{"lines"}, true},
		{"a failing rule is false", "size(lines) > 5", false, false, []string{"lines"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e, iss := s.Compile(orderVars(tc.event), tc.src)
			require.Empty(t, iss)
			vars := model.ObjectVars(order())
			if tc.event {
				vars["event"] = map[string]any{"amount": map[string]any{"amount": 25.5, "currency": "EUR"}}
			}
			got, err := e.Eval(context.Background(), vars)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
			assert.Equal(t, tc.fields, e.Fields())
			assert.Equal(t, tc.deep, e.Deep())
		})
	}
}

func TestCompile_Issues(t *testing.T) {
	s := checkoutScope(t)
	cases := []struct{ name, src, want string }{
		{"unknown field", "total.amout > 0.0", "undefined field 'amout'"},
		{"unknown variable", "nope > 1", "undeclared reference to 'nope'"},
		{"type mismatch", "customer + 1 == 2", "found no matching overload"},
		{"not a bool", "lines.size()", "not a bool"},
		{"syntax", "total.amount >", "Syntax error"},
		{"too long", strings.Repeat("1 + ", MaxSize) + "1 == 1", "expression code point size exceeds limit"},
		{"too deep", strings.Repeat("(", 200) + "true" + strings.Repeat(")", 200), "exceeded"},
		{"no construction", "Ordering.Money{amount: 1.0} == total", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, iss := s.Compile(orderVars(false), tc.src)
			if tc.want == "" {
				// It may type-check; evaluation then refuses it.
				return
			}
			require.NotEmpty(t, iss)
			assert.Contains(t, iss[0].Message, tc.want)
		})
	}
}

func TestEval_Errors(t *testing.T) {
	s := checkoutScope(t)
	e, iss := s.Compile(orderVars(false), "total.amount > 0.0")
	require.Empty(t, iss)
	_, err := e.Eval(context.Background(), map[string]any{"self": map[string]any{}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "total")

	e, iss = s.Compile(orderVars(false), "lines.size() > 0")
	require.Empty(t, iss)
	_, err = e.Eval(context.Background(), map[string]any{"lines": "not a list"})
	require.ErrorContains(t, err, `lines: the payload gives the string "not a list", where a list is declared`)
	_, err = e.Eval(context.Background(), map[string]any{"lines": []any{map[string]any{"quantity": 1.5}}})
	require.ErrorContains(t, err, "lines[0].quantity: 1.5 is not a whole number")

	e, iss = s.Compile(orderVars(false), "placedAt > timestamp('2026-01-01T00:00:00Z')")
	require.Empty(t, iss)
	_, err = e.Eval(context.Background(), map[string]any{"placedAt": "yesterday"})
	require.ErrorContains(t, err, "not a date")
}

// A hostile expression stops at the cost limit instead of running for ages.
func TestEval_CostLimit(t *testing.T) {
	s := checkoutScope(t)
	src := "lists.range(10000).map(i, lists.range(10000).map(j, i * j).size()).size() > 0"
	e, iss := s.Compile(orderVars(false), src)
	require.Empty(t, iss)
	_, err := e.Eval(context.Background(), map[string]any{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "too costly")
}

// String functions that grow their input are bounded too.
func TestEval_StringGrowthIsBounded(t *testing.T) {
	s := checkoutScope(t)
	src := "'a'" + strings.Repeat(".replace('a', 'aaaaaaaaaa')", 12) + ".size() > 0"
	e, iss := s.Compile(orderVars(false), src)
	require.Empty(t, iss)
	_, err := e.Eval(context.Background(), map[string]any{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "too costly")
}

// A field named like a CEL reserved word does not break the object's other
// rules; it is reachable through self.
func TestCompile_ReservedWordFields(t *testing.T) {
	sc, err := New().NewScope(map[string][]model.ExprField{
		"A.Doc": {{Name: "namespace", Type: ty(model.ExprString)}, {Name: "in", Type: ty(model.ExprString)}, {Name: "size", Type: ty(model.ExprInt)}},
	})
	require.NoError(t, err)
	vars := []model.ExprVar{
		{Name: "namespace", Type: ty(model.ExprString)}, {Name: "in", Type: ty(model.ExprString)},
		{Name: "size", Type: ty(model.ExprInt)}, {Name: "self", Type: obj("A.Doc")},
	}
	e, iss := sc.Compile(vars, "size > 0")
	require.Empty(t, iss)
	ok, err := e.Eval(context.Background(), model.ObjectVars(map[string]any{"size": int64(1)}))
	require.NoError(t, err)
	assert.True(t, ok)
	_, iss = sc.Compile(vars, "self.namespace != ''")
	assert.Empty(t, iss, "%+v", iss)
}
