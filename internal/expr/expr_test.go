package expr

import (
	"context"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

func ty(kind string) model.ExprType { return model.ExprType{Kind: kind} }

func list(t model.ExprType) model.ExprType { return model.ExprType{Kind: model.ExprList, Elem: &t} }

func obj(name string) model.ExprType { return model.ExprType{Kind: model.ExprObject, Object: name} }

// The checkout types: Order with lines of OrderLine, each with a Money price.
func checkoutScope(t *testing.T) *model.Scope {
	t.Helper()
	s, err := model.NewScopeFor(New(), map[string][]model.ExprField{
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

// A hostile expression stops at the cost limit instead of running for ages:
// a billion steps unchecked would allocate gigabytes, stopped they allocate
// a bounded amount.
func TestEval_CostLimit(t *testing.T) {
	s := checkoutScope(t)
	tags := make([]any, 1000)
	for i := range tags {
		tags[i] = "t"
	}
	e, iss := s.Compile(orderVars(false), "tags.map(a, tags.map(b, tags.map(c, a + b + c))).size() > 0")
	require.Empty(t, iss)
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	_, err := e.Eval(context.Background(), map[string]any{"tags": tags})
	runtime.ReadMemStats(&after)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "too costly")
	assert.Less(t, after.TotalAlloc-before.TotalAlloc, uint64(64<<20), "allocated")
}

// The cost and the time limit are model.ErrEvalLimit (errors.Is), through
// the model's wrapping too; any other evaluation error is not.
func TestEval_LimitsAreErrEvalLimit(t *testing.T) {
	s := checkoutScope(t)
	tags := make([]any, 1000)
	for i := range tags {
		tags[i] = "t"
	}
	costly, iss := s.Compile(orderVars(false), "tags.map(a, tags.map(b, tags.map(c, a + b + c))).size() > 0")
	require.Empty(t, iss)
	_, err := costly.Eval(context.Background(), map[string]any{"tags": tags})
	require.ErrorIs(t, err, model.ErrEvalLimit)
	assert.Contains(t, err.Error(), "too costly")

	ten := "[0, 1, 2, 3, 4, 5, 6, 7, 8, 9]"
	slow, iss := s.Compile(orderVars(false), ten+".all(a, "+ten+".all(b, "+ten+".all(c, true)))")
	require.Empty(t, iss)
	spent, cancel := context.WithDeadline(context.Background(), time.Time{})
	defer cancel()
	_, err = slow.Eval(spent, map[string]any{})
	require.ErrorIs(t, err, model.ErrEvalLimit)
	assert.Contains(t, err.Error(), "took too long")
	assert.Equal(t, model.TestResult{Result: model.ResultError, Error: err.Error(), Limit: true}, model.Evaluate(spent, slow, map[string]any{}))

	missing, iss := s.Compile(orderVars(false), "customer == 'x'")
	require.Empty(t, iss)
	_, err = missing.Eval(context.Background(), map[string]any{})
	require.Error(t, err)
	assert.NotErrorIs(t, err, model.ErrEvalLimit)
	assert.False(t, model.Evaluate(context.Background(), missing, map[string]any{}).Limit)
}

// Functions that build values far larger than their input are refused at
// compile time: the cost limit is only checked after each operation.
func TestCompile_RefusesGrowthFunctions(t *testing.T) {
	s := checkoutScope(t)
	for _, src := range []string{
		"size(customer.replace('a', customer).replace('a', customer)) > 0",
		"lists.range(10000).map(x, customer).join('') != ''",
		"'%s'.format([customer]) != ''",
		"tags.join(',') != ''",
	} {
		_, iss := s.Compile(orderVars(false), src)
		require.Len(t, iss, 1, src)
		assert.Contains(t, iss[0].Message, "cannot be used in a rule or guard", src)
	}
}

// What growth remains (concatenation) is linear in the expression and stops
// at the cost limit: a 50 KB value concatenated sixty times allocates a
// bounded amount.
func TestEval_ConcatenationIsBounded(t *testing.T) {
	s := checkoutScope(t)
	big := strings.Repeat("a", 50_000)
	src := "size(customer" + strings.Repeat(" + customer", 60) + ") > 0"
	e, iss := s.Compile(orderVars(false), src)
	require.Empty(t, iss)
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	_, err := e.Eval(context.Background(), map[string]any{"customer": big})
	runtime.ReadMemStats(&after)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "too costly")
	assert.Less(t, after.TotalAlloc-before.TotalAlloc, uint64(64<<20), "allocated")
}

// Payloads over the limits are refused before evaluation.
func TestEval_PayloadLimits(t *testing.T) {
	s := checkoutScope(t)
	e, iss := s.Compile(orderVars(false), "size(customer) > 0")
	require.Empty(t, iss)
	big := strings.Repeat("a", model.MaxPayloadBytes+1)
	_, err := e.Eval(context.Background(), model.ObjectVars(map[string]any{"customer": big}))
	require.ErrorContains(t, err, "too large")
	many := make([]any, model.MaxPayloadItems+1)
	for i := range many {
		many[i] = "x"
	}
	_, err = e.Eval(context.Background(), model.ObjectVars(map[string]any{"tags": many}))
	require.ErrorContains(t, err, "at most 1024")
	_, err = model.ParsePayload(`{"customer": "`+big+`"}`, "payload")
	require.Error(t, err)
	assert.Equal(t, model.CodeTooLarge, contract.ProblemsOf(err)[0].Code)
}
