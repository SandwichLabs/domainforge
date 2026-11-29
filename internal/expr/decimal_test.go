package expr

import (
	"context"
	"strings"
	"testing"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/ext"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/decimal/decimaltest"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// decScope has an object with decimal, int, double and list fields, as a
// rule over Pricing.Item sees them.
func decScope(t *testing.T) (*model.Scope, []model.ExprVar) {
	t.Helper()
	two := 2
	sc, err := model.NewScopeFor(New(), map[string][]model.ExprField{
		"Pricing.Money": {{Name: "amount", Type: model.ExprType{Kind: model.ExprDecimal, Scale: &two}}, {Name: "currency", Type: ty(model.ExprString)}},
		"Pricing.Line":  {{Name: "price", Type: obj("Pricing.Money")}, {Name: "quantity", Type: ty(model.ExprInt)}},
	})
	require.NoError(t, err)
	return sc, []model.ExprVar{
		{Name: "d", Type: ty(model.ExprDecimal)}, {Name: "e", Type: ty(model.ExprDecimal)},
		{Name: "i", Type: ty(model.ExprInt)}, {Name: "x", Type: ty(model.ExprDouble)},
		{Name: "b", Type: ty(model.ExprBool)}, {Name: "v", Type: ty(model.ExprDyn)},
		{Name: "ds", Type: list(ty(model.ExprDecimal))}, {Name: "xs", Type: list(ty(model.ExprDouble))},
		{Name: "lines", Type: list(obj("Pricing.Line"))}, {Name: "total", Type: obj("Pricing.Money")},
	}
}

func decVars() map[string]any {
	return map[string]any{
		"d": decimaltest.MustParse("0.2"), "e": decimaltest.MustParse("0.1"), "i": int64(3), "x": 0.5, "b": true, "v": decimaltest.MustParse("0.5"),
		"ds": []any{decimaltest.MustParse("0.1"), decimaltest.MustParse("0.2")}, "xs": []any{0.5, 1.5},
		"lines": []any{
			map[string]any{"price": map[string]any{"amount": decimaltest.MustParse("0.10"), "currency": "EUR"}, "quantity": int64(3)},
			map[string]any{"price": map[string]any{"amount": decimaltest.MustParse("0.20"), "currency": "EUR"}, "quantity": int64(1)},
		},
		"total": map[string]any{"amount": decimaltest.MustParse("0.5"), "currency": "EUR"},
	}
}

// The decision table of project-behaviour.md, Exact decimals: each row as a
// rule (d = 0.2, e = 0.1, i = 3, x = 0.5).
func TestDecimal_DecisionTable(t *testing.T) {
	sc, vars := decScope(t)
	for src, want := range map[string]bool{
		"0.1 + 0.2 == 0.3":              true,
		"1.00 == 1.0":                   true,
		"1.5 in [1.50, 2.0]":            true,
		"d + e == 0.3":                  true,
		"d * 3.0 == 0.6":                true,
		"d * i == 0.6":                  true,
		"i * d == 0.6":                  true,
		"d - e == 0.1":                  true,
		"-d == -0.2":                    true,
		"d < i && i >= d":               true,
		"d * x == 0.1":                  true, // x is 0.5 by its shortest text
		"d < x":                         true,
		"x == 0.5":                      true, // a literal beside a double is a double
		"x in [0.5, 1.5]":               true,
		"(b ? 0.5 : x) == x":            true,
		"math.greatest(x, 0.25) == 0.5": true,
		"math.sqrt(1.0 + 3.0) == 2.0":   true,
		"0.1 + 0.2 == x + 0.1 - 0.3":    false,
		"d == decimal(i) - 2.8":         true,
		"decimals.divide(10.0, 3.0, 4) == 3.3333":                                 true,
		"decimals.divide(1, 8, 2) == 0.13":                                        true,
		"decimals.divide(1, 8, 2, 'half_even') == 0.12":                           true,
		"decimals.round(2.5, 0) == 3.0":                                           true,
		"decimals.round(-2.5, 0, 'half_even') == -2.0":                            true,
		"decimals.round(2.345, 2) == 2.35":                                        true,
		"int(-2.7) == -2":                                                         true,
		"double(d) == 0.2":                                                        true,
		"decimal('1.25') == 1.25":                                                 true,
		"decimal(0.1) == 0.1":                                                     true,
		"string(1.50) == '1.5'":                                                   true,
		"ds.sum() == 0.3":                                                         true,
		"math.abs(-d) == d && math.sign(-d) == -1.0":                              true,
		"total.amount == lines.map(l, l.price.amount * l.quantity).sum()":         true,
		"total.amount == lines.map(l, l.price.amount * double(l.quantity)).sum()": true,
		"dyn(d) == 0.2":                                                           true,
		"d in [0.2, 0.3]":                                                         true,
		"1e3 == 1000.0":                                                           true,
	} {
		c, iss := sc.Compile(vars, src)
		require.Empty(t, iss, src)
		got, err := c.Eval(context.Background(), decVars())
		require.NoError(t, err, src)
		assert.Equal(t, want, got, src)
	}
}

func TestDecimal_Refused(t *testing.T) {
	sc, vars := decScope(t)
	for src, want := range map[string]string{
		"d / e > 1.0":                            "decimals.divide",
		"10.0 / 3.0 > 3.0":                       "decimals.divide",
		"d % e == 0.0":                           "decimals.divide",
		"d == i":                                 "decimal equals only a decimal",
		"d == x":                                 "decimal equals only a decimal",
		"d in [1, 2]":                            "decimal equals only a decimal",
		"dyn(d) == x":                            "also under dyn()",
		"decimals.round(d, i) > 0.0":             "int literal",
		"decimals.round(d, 19) > 0.0":            "int literal",
		"decimals.round(d, 2, 'up') > 0.0":       "rounding mode",
		"d > 1" + strings.Repeat("0", 39) + ".0": "decimal",
	} {
		_, iss := sc.Compile(vars, src)
		require.NotEmpty(t, iss, src)
		assert.Contains(t, iss[0].Message, want, src)
	}
}

func TestDecimal_RuntimeErrors(t *testing.T) {
	sc, vars := decScope(t)
	for src, want := range map[string]string{
		"decimals.divide(d, 0, 2) > 0.0": "division by zero",
		"d * 1e37 * 1e37 > 0.0":          "overflow",
		"v == x":                         "compares only with a decimal",
		"x == v":                         "compares only with a decimal",
		"v in xs":                        "compares only with a decimal",
	} {
		c, iss := sc.Compile(vars, src)
		require.Empty(t, iss, src)
		_, err := c.Eval(context.Background(), decVars())
		require.Error(t, err, src)
		assert.Contains(t, err.Error(), want, src)
	}
}

// Payload values reach a decimal exactly; a value finer than the field's
// scale is refused, never rounded.
func TestDecimal_PayloadScale(t *testing.T) {
	sc, vars := decScope(t)
	c, iss := sc.Compile(vars, "total.amount > 0.0")
	require.Empty(t, iss)
	for _, amount := range []any{decimaltest.MustParse("0.5"), "0.50", int64(1), 0.25} {
		ok, err := c.Eval(context.Background(), map[string]any{"total": map[string]any{"amount": amount, "currency": "EUR"}})
		require.NoError(t, err, amount)
		assert.True(t, ok)
	}
	_, err := c.Eval(context.Background(), map[string]any{"total": map[string]any{"amount": "0.005", "currency": "EUR"}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "scale is 2")
	_, err = c.Eval(context.Background(), map[string]any{"total": map[string]any{"amount": "1,5", "currency": "EUR"}})
	require.Error(t, err)
}

// An effect's value is exact and its type follows the field: a literal
// into a number field is a double, into a decimal field a decimal.
func TestDecimal_EffectTypes(t *testing.T) {
	tenth := 0.1
	sc, err := New().NewScope(map[string][]model.ExprField{})
	require.NoError(t, err)
	vc, ok := sc.(model.ValueCompiler)
	require.True(t, ok)
	vars := []model.ExprVar{{Name: "d", Type: ty(model.ExprDecimal)}, {Name: "x", Type: ty(model.ExprDouble)}}
	for _, c := range []struct {
		src  string
		want model.ExprType
		out  any
	}{
		{"0.1 + 0.2", ty(model.ExprDecimal), decimaltest.MustParse("0.3")},
		{"0.1 + 0.2", ty(model.ExprDouble), tenth + 0.2},
		{"d * 2", ty(model.ExprDecimal), decimaltest.MustParse("0.4")},
		{"x * 2.0", ty(model.ExprDouble), 1.0},
		{"d", ty(model.ExprDouble), decimaltest.MustParse("0.2")},
	} {
		e, iss := vc.CompileValue(vars, c.src, c.want)
		require.Empty(t, iss, c.src)
		got, err := e.EvalValue(context.Background(), map[string]any{"d": decimaltest.MustParse("0.2"), "x": 0.5})
		require.NoError(t, err, c.src)
		assert.Equal(t, c.out, got, c.src)
	}
}

// A decimal operation costs one unit, and a long chain stays within the
// limits: values are bounded at 38 digits, so each is bounded work.
func TestDecimal_Cost(t *testing.T) {
	sc, vars := decScope(t)
	src := "ds.map(v, v * 1.5 + d).sum() > 0.0"
	c, iss := sc.Compile(vars, src)
	require.Empty(t, iss)
	ds := make([]any, model.MaxPayloadItems)
	for i := range ds {
		ds[i] = decimaltest.MustParse("12345678901234567890.123456789")
	}
	ok, err := c.Eval(context.Background(), map[string]any{"ds": ds, "d": decimaltest.MustParse("0.1")})
	require.NoError(t, err)
	assert.True(t, ok)
}

// An effect that grows a value's places (balance * 1.5 at scale 2)
// compounds: 1 → 1.5 → 2.25 → 3.375, and the third step errs, blocking
// the event, rather than rounding the balance (project-behaviour.md, Exact
// decimals). A date field holds a UTC midnight only.
func TestDecimal_PlacesGrowthErrs(t *testing.T) {
	doc := `
project: {name: Acc, namespace: com.example.acc}
contexts:
  - name: A
    objects:
      - name: Account
        kind: aggregate
        fields:
          - {name: balance, type: decimal, scale: 2, required: true}
          - {name: opened, type: date}
          - {name: status, type: string, required: true}
        machines:
          - name: lifecycle
            field: status
            states: [{name: Open, initial: true}, {name: Closed, terminal: true}]
            transitions:
              - {from: Open, to: Open, event: Grew, effects: {balance: balance * 1.5}}
              - {from: Open, to: Closed, event: Closed}
      - {name: Grew, kind: event}
      - {name: Closed, kind: event}
`
	parsed, err := model.ParseDocument([]byte(doc))
	require.NoError(t, err)
	p := &model.Project{Name: "Acc", Namespace: "com.example.acc"}
	_, err = model.ApplyDocument(p, parsed)
	require.NoError(t, err)
	c, acc := object(p, "A", "Account")
	sc, err := model.NewScope(New(), p, model.Resolve(p))
	require.NoError(t, err)
	out, err := model.Simulate(context.Background(), p, sc, c, acc, acc.Machines[0], model.SimInput{
		Object: map[string]any{"balance": int64(1)},
		Events: []model.SimEvent{{Name: "Grew"}, {Name: "Grew"}, {Name: "Grew"}},
	})
	require.NoError(t, err)
	require.Len(t, out.Steps, 3)
	assert.Equal(t, model.SimFired, out.Steps[0].Outcome)
	assert.Equal(t, model.SimFired, out.Steps[1].Outcome)
	assert.Equal(t, "2.25", out.Steps[1].Changes[0].After, "exact, written as its text")
	assert.Equal(t, model.SimBlocked, out.Steps[2].Outcome, "3.375 has more places than the scale: the effect errs")
	assert.Equal(t, map[string]any{"balance": "2.25", "status": "Open"}, out.Object)

	_, err = model.Simulate(context.Background(), p, sc, c, acc, acc.Machines[0], model.SimInput{
		Object: map[string]any{"balance": int64(1), "opened": "2024-02-29T12:00:00Z"},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not a date")
}

// An expression in which no decimal appears and which reads a double
// checks and evaluates as it did before decimals (every literal a
// double), whatever its shape: the first pass's placeholders must not
// hide a double behind ?:, a comprehension, math.abs, sum, list + or dyn.
// Each is compared with plain CEL over the same variables as doubles.
func TestDecimal_NumberRulesUnchanged(t *testing.T) {
	sc, vars := decScope(t)
	plain, err := cel.NewEnv(cel.Variable("x", cel.DoubleType), cel.Variable("xs", cel.ListType(cel.DoubleType)),
		cel.Variable("i", cel.IntType), cel.Variable("b", cel.BoolType), cel.CrossTypeNumericComparisons(true), ext.Math(), sumFunction())
	require.NoError(t, err)
	in := map[string]any{"x": 0.5, "xs": []float64{0.5, 1.5}, "i": int64(3), "b": true}
	for _, src := range []string{
		"(b ? 0.5 : x) == 0.5",
		"xs.map(a, a * 2.0).sum() == 4.0",
		"xs.map(a, a + 0.5).exists(a, a == 1.0)",
		"math.abs(x - 0.25) == 0.25",
		"xs + [2.5] == [0.5, 1.5, 2.5]",
		"xs + [2.5] == [1.5, 2.5]",
		"dyn(x) == 0.5",
		"uint(i) > 0.5",
		"xs.map(a, a * 0.1).sum() == 0.2",
		"(b ? 0.1 : x) + 0.2 == 0.3",
		"x > 0.25 && 0.1 + 0.2 == 0.3",
		"xs.filter(a, a > 1.0).map(a, a * 0.1).exists(a, a == 0.15)",
	} {
		c, iss := sc.Compile(vars, src)
		require.Empty(t, iss, src)
		got, err := c.Eval(context.Background(), decVars())
		require.NoError(t, err, src)
		ast, iss2 := plain.Compile(src)
		require.NoError(t, iss2.Err(), src)
		prg, err := plain.Program(ast)
		require.NoError(t, err)
		want, _, err := prg.Eval(in)
		require.NoError(t, err, src)
		assert.Equal(t, want.Value(), got, src)
	}
	// With a decimal in it, a literal still meets the double it is beside.
	for src, want := range map[string]bool{
		"d > 0.1 && (b ? 0.5 : x) == 0.5":                   true,
		"d > 0.1 && xs.map(a, a * 2.0).sum() == 4.0":        true,
		"d > 0.1 && xs.map(a, a + 0.5).exists(a, a == 1.0)": true,
		"d > 0.1 && math.abs(x - 0.25) == 0.25":             true,
		"d > 0.1 && xs + [2.5] == [0.5, 1.5, 2.5]":          true,
		"d > 0.1 && uint(i) > 0.5":                          true,
		"d > 0.1 && dyn(x) == 0.5":                          true,
		"v == 0.5 && x > 0.25":                              true, // v may hold a decimal: decimals
		"[v] == [0.5] && x > 0.25":                          true,
		"0.1 + 0.2 == 0.3 && i > 0":                         true, // no double: decimals
	} {
		c, iss := sc.Compile(vars, src)
		require.Empty(t, iss, src)
		got, err := c.Eval(context.Background(), decVars())
		require.NoError(t, err, src)
		assert.Equal(t, want, got, src)
	}
}

// A first pass that fails reports the expression's own error, not one
// the literal typing would make.
func TestDecimal_FirstErrorIsReported(t *testing.T) {
	sc, vars := decScope(t)
	_, iss := sc.Compile(vars, "d / 2.0 > 1.0")
	require.NotEmpty(t, iss)
	assert.Contains(t, iss[0].Message, "(decimal, decimal)", "one error, worded with the literal's type")
	for _, src := range []string{"x == 0.5 && typo", "d == 0.5 && typo", "typo > 0.5"} {
		_, iss := sc.Compile(vars, src)
		require.NotEmpty(t, iss, src)
		assert.Contains(t, iss[0].Message, "undeclared reference to 'typo'", src)
		for _, is := range iss {
			assert.NotContains(t, is.Message, "@dec", src)
		}
	}
}

// A literal's text is read from the source by code points, whatever comes
// before it, and a folded minus keeps its digits.
func TestDecimal_LiteralTextAfterMultibyte(t *testing.T) {
	sc, vars := decScope(t)
	sv := []model.ExprVar{{Name: "s", Type: ty(model.ExprString)}}
	sv = append(sv, vars...)
	in := decVars()
	in["s"] = "é"
	for src, want := range map[string]bool{
		`"é" == s && d == 0.20000000000000000001`:                false,
		`"é€😀" == s || d == 0.20000000000000000001`:              false,
		`"é" == s && d < 0.20000000000000000001`:                 true,
		`"日本" != s && ds.exists(v, v == 0.10000000000000000001)`: false,
		`"日本" != s && ds.exists(v, v < 0.10000000000000000001)`:  true,
		"d > - 0.20000000000000000001":                           true,
		"-d == - 0.20000000000000000001":                         false,
		"-d < -\t0.19999999999999999999":                         true,
		"-d == -\n0.2":                                           true,
		"-d == - // c\n 0.20000000000000000001":                  false,
	} {
		c, iss := sc.Compile(sv, src)
		require.Empty(t, iss, src)
		got, err := c.Eval(context.Background(), in)
		require.NoError(t, err, src)
		assert.Equal(t, want, got, src)
	}
}

// Equality of lists and maps with decimal elements beside doubles is an
// error in both orders, never a silent true or false.
func TestDecimal_ContainerEqualityErrs(t *testing.T) {
	sc, vars := decScope(t)
	mv := append([]model.ExprVar{{Name: "m", Type: ty(model.ExprDyn)}}, vars...)
	in := decVars()
	in["m"] = map[string]any{"a": 0.5}
	for _, src := range []string{
		"[d, e] == dyn(xs)", "dyn(xs) == [d, e]", "[d, e] != dyn(xs)", "dyn(xs) != [d, e]",
		"{'a': d} == m", "m == {'a': d}", "[[d, e]] == dyn([xs])", "dyn([xs]) == [[d, e]]",
		"[{'a': d}] == dyn([m])", "dyn([m]) == [{'a': d}]",
		"dyn(xs) in [ds]", "ds in [dyn(xs)]",
	} {
		c, iss := sc.Compile(mv, src)
		require.Empty(t, iss, src)
		_, err := c.Eval(context.Background(), in)
		require.Error(t, err, src)
		assert.Contains(t, err.Error(), "compares only with a decimal", src)
	}
	for src, want := range map[string]bool{
		"[d, e] == [0.2, 0.1]": true, "[d, e] == dyn([0.2, 0.1])": true, "dyn([0.2, 0.1]) == [d, e]": true,
		"{'a': d} == {'a': 0.2}": true, "[d] == dyn([3])": false, "dyn([2]) == [d]": false, "[d, e] == dyn(ds)": false,
	} {
		c, iss := sc.Compile(mv, src)
		require.Empty(t, iss, src)
		got, err := c.Eval(context.Background(), in)
		require.NoError(t, err, src)
		assert.Equal(t, want, got, src)
	}
}

// sum(), in and == cost in proportion to the items they walk (counted,
// not timed), so the cost limit stops a nested one over the largest
// payload lists.
func TestDecimal_CostGrowsWithSize(t *testing.T) {
	sc, vars := decScope(t)
	es, err := New().NewScope(map[string][]model.ExprField{})
	require.NoError(t, err)
	s, ok := es.(*scope)
	require.True(t, ok)
	env, err := s.env(vars)
	require.NoError(t, err)
	n := model.MaxPayloadItems
	ds, xs := make([]any, n), make([]any, n)
	for i := range ds {
		ds[i], xs[i] = decVal{decimaltest.MustParse("1.5")}, int64(i)
	}
	cost := func(src string) uint64 {
		checked, iss := compileSrc(env, src, nil)
		require.Empty(t, iss, src)
		prg, err := env.Program(checked, cel.CostTrackerOptions(decimalCostTrackers()...), cel.CostLimit(CostLimit))
		require.NoError(t, err)
		_, det, err := prg.Eval(map[string]any{"ds": ds, "d": decVal{decimaltest.MustParse("2.5")}})
		require.NoError(t, err, src)
		return *det.ActualCost()
	}
	for _, src := range []string{"ds.sum() > 0.0", "d in ds", "ds == ds", "ds != [d]", "[ds] == [ds]"} {
		assert.GreaterOrEqual(t, cost(src), uint64(n), src)
	}
	assert.Less(t, cost("d > 0.0"), uint64(16))
	c, iss := sc.Compile(vars, "ds.all(a, a in ds && ds.sum() > 0.0)")
	require.Empty(t, iss)
	_, err = c.Eval(context.Background(), map[string]any{"ds": ds})
	require.Error(t, err, "about a million items walked: stopped")
}

// A double outside the decimal range beside a decimal says so.
func TestDecimal_DoubleOutOfRange(t *testing.T) {
	sc, vars := decScope(t)
	c, iss := sc.Compile(vars, "d < x")
	require.Empty(t, iss)
	for _, x := range []float64{1e-300, 1e300} {
		in := decVars()
		in["x"] = x
		_, err := c.Eval(context.Background(), in)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "outside the decimal range", x)
		assert.NotContains(t, err.Error(), "overflow", x)
	}
}
