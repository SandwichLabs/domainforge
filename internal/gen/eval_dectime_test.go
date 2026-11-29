package gen

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/decimal"
	"github.com/SandwichLabs/domainforge/internal/decimal/decimaltest"
	"github.com/SandwichLabs/domainforge/internal/expr"
	"github.com/SandwichLabs/domainforge/internal/gen/evalrt"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// Decimals, timestamps and durations (eval.md, Decimals
// and Timestamps and durations), fuzzed against CEL over an object with
// every such field, and the edges the doc names one by one.

const evalDecTimeObject = `
contexts:
  - name: Fz
    objects:
      - name: Money
        kind: value_object
        fields:
          - {name: amount, type: decimal, scale: 2}
          - {name: cur, type: string}
      - name: Thing
        kind: aggregate
        fields:
          - {name: q, type: integer}
          - {name: n, type: number}
          - {name: s, type: string}
          - {name: b, type: boolean}
          - {name: xs, type: list integer}
          - {name: ss, type: list string}
          - {name: total, type: Money}
          - {name: d, type: decimal}
          - {name: e, type: decimal, scale: 2}
          - {name: ds, type: list decimal}
          - {name: t, type: datetime}
          - {name: day, type: date}
          - {name: du, type: duration}
          - {name: tl, type: list datetime}
          - {name: dl, type: list duration}
`

// evalDecTimeGen writes random typed CEL over evalDecTimeObject: decimals,
// timestamps and durations, mixed with the core kinds at their leaves.
type evalDecTimeGen struct {
	evalExprGen
}

var evalDecTimeDecimals = []string{"1.5", "0.1", "-2.25", "0.0", "1e-30", "3", "decimal('99999999999999999999999999999999999999')",
	"decimal('-0.000000000000000000000000000000000001')", "decimal('1e37')", "12345678901234567890.123456789"}

var evalDecTimeTimes = []string{"'2024-01-02T03:04:05.5+05:30'", "'2024-03-09T12:00:00-06:00'", "'0001-01-01T00:00:00Z'",
	"'9999-12-31T23:59:59.999999999Z'", "'1970-01-01T00:00:00Z'", "'2024-02-29T23:59:59-23:59'", "'2024-01-01t00:00:00Z'", "'2024-01-01T00:00:60Z'"}

var evalDecTimeDurations = []string{"'1h30m'", "'-1.5s'", "'9223372036854775807ns'", "'-9223372036854775808ns'", "'0'", "'1ns'", "'2562047h'", "'1x'"}

var evalDecTimeZones = []string{"'+05:30'", "'-08:00'", "'5:30'", "'-00:30'", "'+05:+30'", "'UTC'", "''", "'+24:00'", "'+23:59'", "'-23:59'"}

var evalDecTimeGetters = []string{"getFullYear", "getMonth", "getDayOfYear", "getDayOfMonth", "getDate", "getDayOfWeek", "getHours", "getMinutes", "getSeconds", "getMilliseconds"}

func (g evalDecTimeGen) of(kind string, d int) string {
	if d <= 0 || g.r.IntN(3) == 0 {
		return g.leafDecTime(kind)
	}
	switch kind {
	case "dec":
		x := func() string { return g.of("dec", d-1) }
		switch g.r.IntN(12) {
		case 0, 1:
			return "(" + x() + " " + g.pick("+", "-", "*") + " " + x() + ")"
		case 2:
			return "(" + x() + " " + g.pick("+", "-", "*") + " " + g.of("int", d-1) + ")"
		case 3:
			return "(" + g.of("int", d-1) + " " + g.pick("+", "*") + " " + x() + ")"
		case 4:
			return "-" + x()
		case 5:
			return "decimals.round(" + g.pick(x(), g.of("int", d-1)) + ", " + g.pick("0", "2", "18") + g.pick("", ", 'half_even'", ", 'half_up'") + ")"
		case 6:
			a, b := g.pick(x(), g.of("int", d-1)), g.pick(x(), g.of("int", d-1))
			return "decimals.divide(" + a + ", " + b + ", " + g.pick("0", "2", "18") + g.pick("", ", 'half_even'") + ")"
		case 7:
			return "math." + g.pick("abs", "sign") + "(" + x() + ")"
		case 8:
			return "decimal(" + g.of(g.pick("int", "double", "string"), d-1) + ")"
		case 9:
			return g.pick("ds", "[d, e]", "["+x()+", "+g.of("int", d-1)+"]", "ds.map(x, x * 2)", "ds.filter(x, x > 0.5)") + ".sum()"
		case 10:
			return "(" + g.of("bool", d-1) + " ? " + x() + " : " + x() + ")"
		}
		return "(" + x() + " * " + g.of("double", d-1) + ")"
	case "ts":
		switch g.r.IntN(5) {
		case 0, 1:
			return "(" + g.of("ts", d-1) + " " + g.pick("+", "-") + " " + g.of("dur", d-1) + ")"
		case 2:
			return "(" + g.of("dur", d-1) + " + " + g.of("ts", d-1) + ")"
		case 3:
			// A random string is rarely a timestamp: mostly one that is.
			return "timestamp(" + g.pick(g.of("string", d-1), "string("+g.of("ts", d-1)+")", g.of("int", d-1), g.of("ts", d-1)) + ")"
		}
		return "(" + g.of("bool", d-1) + " ? " + g.of("ts", d-1) + " : " + g.of("ts", d-1) + ")"
	case "dur":
		switch g.r.IntN(5) {
		case 0, 1:
			return "(" + g.of("dur", d-1) + " " + g.pick("+", "-") + " " + g.of("dur", d-1) + ")"
		case 2:
			return "(" + g.of("ts", d-1) + " - " + g.of("ts", d-1) + ")"
		case 3:
			return "duration(" + g.pick(g.of("string", d-1), "string("+g.of("dur", d-1)+")", g.of("dur", d-1)) + ")"
		}
		return "(" + g.of("bool", d-1) + " ? " + g.of("dur", d-1) + " : " + g.of("dur", d-1) + ")"
	case "int":
		switch g.r.IntN(5) {
		case 0:
			return "int(" + g.of(g.pick("dec", "ts", "dur"), d-1) + ")"
		case 1:
			return g.of("ts", d-1) + "." + g.pick(evalDecTimeGetters...) + "(" + g.pick("", g.pick(evalDecTimeZones...)) + ")"
		case 2:
			return g.of("dur", d-1) + "." + g.pick("getHours", "getMinutes", "getSeconds", "getMilliseconds") + "()"
		}
		return g.evalExprGen.of("int", d)
	case "double":
		if g.r.IntN(3) == 0 {
			return "double(" + g.of("dec", d-1) + ")"
		}
		return g.evalExprGen.of("double", d)
	case "string":
		if g.r.IntN(3) == 0 {
			return "string(" + g.of(g.pick("dec", "ts", "dur"), d-1) + ")"
		}
		return g.evalExprGen.of("string", d)
	case "bool":
		return g.boolDecTime(d)
	}
	return g.evalExprGen.of(kind, d)
}

func (g evalDecTimeGen) boolDecTime(d int) string {
	x := func(k string) string { return g.of(k, d-1) }
	switch g.r.IntN(14) {
	case 0:
		return "(" + x("dec") + " " + g.pick("<", "<=", ">", ">=", "==", "!=") + " " + x("dec") + ")"
	case 1:
		other := g.pick("int", "double", "uint")
		return "(" + x("dec") + " " + g.pick("<", ">=") + " " + x(other) + ")"
	case 2:
		return "(" + x("dec") + " in " + g.pick("ds", "[1.5, 2.0]", "["+x("dec")+"]", "dyn([n])", "dyn([q, n])") + ")"
	case 3:
		return "(dyn(" + x("dec") + ") " + g.pick("==", "!=", "<", ">") + " dyn(" + x(g.pick("dec", "int", "double", "uint", "string")) + "))"
	case 4:
		return "(" + x("ts") + " " + g.pick("<", "<=", ">", ">=", "==", "!=") + " " + x("ts") + ")"
	case 5:
		return "(" + x("dur") + " " + g.pick("<", "<=", ">", ">=", "==", "!=") + " " + x("dur") + ")"
	case 6:
		return "(" + g.pick("tl", "["+x("ts")+", "+x("ts")+"]") + ".sort()[0] " + g.pick("<", "==") + " " + x("ts") + ")"
	case 7:
		return "(" + g.pick("dl", "["+x("dur")+", "+x("dur")+"]") + "." + g.pick("sort()", "sortBy(x, -dyn(x))", "distinct()") + ".size() == " + g.pick("0", "1", "2") + ")"
	case 8:
		return "ds." + g.pick("all", "exists") + "(x, x " + g.pick("<", ">", "==") + " " + x("dec") + ")"
	case 9:
		return "[dyn(" + x("dec") + "), dyn(" + x(g.pick("int", "double", "dec")) + ")]." + g.pick("distinct().size() == 1", "hasAll(["+x("dec")+"])", "hasExactly([dyn(q)])") + ""
	case 10:
		return "(dyn(" + x(g.pick("ts", "dur")) + ") " + g.pick("==", "<", "+", "-") + " dyn(" + x(g.pick("ts", "dur", "int")) + ")" + g.pick(" == dyn(du)", " != dyn(t)") + ")"
	case 11:
		return "math.least(dyn([" + x(g.pick("dec", "int", "double")) + ", " + x(g.pick("dec", "int")) + "])) == dyn(" + x("int") + ")"
	case 12:
		return "(" + x("string") + " == " + x("string") + ")"
	}
	return g.evalExprGen.of("bool", d)
}

// evalDecTimeSafeTimes and evalDecTimeSafeDurations are the literals well inside the
// limits: most leaves are one of them (or a field), so an expression
// reaches its operators instead of erring at a leaf; the edges above stay
// one leaf in four.
var (
	evalDecTimeSafeTimes     = []string{"'2024-01-02T03:04:05.5+05:30'", "'2024-03-09T12:00:00-06:00'", "'1970-01-01T00:00:00Z'", "'2024-02-29T23:59:59-23:59'"}
	evalDecTimeSafeDurations = []string{"'1h30m'", "'-1.5s'", "'0'", "'1ns'", "'24h'"}
)

func (g evalDecTimeGen) leafDecTime(kind string) string {
	edge := g.r.IntN(4) == 0
	switch kind {
	case "dec":
		if edge {
			return g.pick(evalDecTimeDecimals...)
		}
		return g.pick("d", "e", "self.d", "total.amount", "ds[0]", "decimal(q)", "1.5", "0.1", "-2.25", "3")
	case "ts":
		if edge {
			return g.pick("tl[0]", "timestamp("+g.pick(evalDecTimeTimes...)+")", "timestamp(253402300800)")
		}
		return g.pick("t", "day", "self.t", "timestamp("+g.pick(evalDecTimeSafeTimes...)+")", "timestamp(1700000000)")
	case "dur":
		if edge {
			return g.pick("dl[0]", "duration("+g.pick(evalDecTimeDurations...)+")")
		}
		return g.pick("du", "self.du", "duration("+g.pick(evalDecTimeSafeDurations...)+")", "duration('1h')")
	case "bool", "int", "double", "string", "uint", "list":
		return g.evalExprGen.leaf(kind)
	}
	return g.evalExprGen.leaf(kind)
}

func evalDecTimePayload(r *rand.Rand) map[string]any {
	dec := decimaltest.MustParse
	vals := map[string][]any{
		"q":     {int64(0), int64(1), int64(-1), int64(2), int64(9223372036854775807), int64(-9223372036854775808), nil},
		"n":     {int64(0), dec("0.5"), dec("-1.25"), dec("1e30"), dec("0.1"), nil},
		"s":     {"", "1.5", "2024-01-01T00:00:00Z", "1h", "UTC", "-0", "1e38", "abc", nil},
		"b":     {true, false, nil},
		"xs":    {[]any{}, []any{int64(1)}, nil},
		"ss":    {[]any{}, []any{"a"}, nil},
		"total": {map[string]any{"amount": dec("2.5"), "cur": "EUR"}, map[string]any{"amount": "1.25"}, map[string]any{}, map[string]any{"amount": dec("1.234")}, nil},
		"d":     {int64(0), int64(3), dec("1.5"), dec("-2.25"), dec("0.1"), dec("1e37"), dec("99999999999999999999999999999999999999"), "10.50", nil},
		"e":     {dec("1.5"), dec("2.25"), dec("0.125"), int64(7), "3.10", nil},
		"ds":    {[]any{}, []any{dec("1.5"), dec("2.5")}, []any{int64(1), dec("0.5")}, []any{nil}, nil},
		"t":     {"2024-01-02T03:04:05.5+05:30", "2024-03-09T12:00:00-06:00", "0001-01-01T00:00:00Z", "9999-12-31T23:59:59.999999999Z", "2024-02-29", "2024-01-01T10:11:12", "2024-01-01T1:00:00Z", "0000-01-01T00:00:00Z", nil},
		"day":   {"2024-02-29", "2024-01-01T05:30:00+05:30", "2024-01-01T01:00:00Z", "1970-01-01", nil},
		"du":    {"1h30m", "-1.5s", "9223372036854775807ns", "-9223372036854775808ns", "0", "2000001h", "1x", nil},
		"tl":    {[]any{}, []any{"2024-01-01T00:00:00Z", "2023-12-31T19:00:00-05:00"}, []any{"2024-01-01T00:00:00Z", nil}, nil},
		"dl":    {[]any{}, []any{"1h", "30m"}, []any{"1s"}, nil},
	}
	// Most payloads are clean (every field present, converting and within
	// its scale, every list non-empty), so expressions get past the bind
	// and reach their operators; the rest hold nulls, absent fields, empty
	// lists and values the strict shapes or a field's scale refuse.
	bad := func(k string, v any) bool {
		switch x := v.(type) {
		case nil:
			return true
		case string:
			return x == "2024-01-01T1:00:00Z" || x == "0000-01-01T00:00:00Z" || x == "1x" || (k == "day" && x == "2024-01-01T01:00:00Z") || (k == "e" && x == "3.10")
		case decimal.Decimal:
			return k == "e" && x.Places() > 2
		case []any:
			return len(x) == 0 || slices.Contains(x, nil)
		case map[string]any:
			a, isDec := x["amount"].(decimal.Decimal)
			return len(x) < 2 || (isDec && a.Places() > 2)
		}
		return false
	}
	clean := r.IntN(10) < 8
	out := map[string]any{}
	keys := make([]string, 0, len(vals))
	for k := range vals {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		if !clean && r.IntN(8) == 0 {
			continue
		}
		vs := vals[k]
		v := vs[r.IntN(len(vs))]
		for clean && bad(k, v) {
			v = vs[r.IntN(len(vs))]
		}
		out[k] = model.ClonePayload(v)
	}
	return out
}

// evalDecTimeCompare runs each rule of p over the payloads through the
// evaluator and DomainForge: the same result, or the evaluator says
// unsupported (counted, and none may be once the expression lowered).
func evalDecTimeCompare(t *testing.T, p *model.Project, payloads func() []map[string]any, refused map[string]int) (compared int, results map[string]int) {
	t.Helper()
	c, o := p.Contexts[0], p.Contexts[0].Objects[1]
	ev, _ := evalBundle(t, p)
	or := newEvalOracle(t, p)
	vars := model.RuleVars(or.r, c, o)
	results = map[string]int{}
	for _, rl := range o.Rules {
		chk, iss := or.sc.Compile(vars, rl.Expression)
		if len(iss) > 0 {
			continue
		}
		for _, pl := range payloads() {
			got, err := ev.TestRule(rl.ID, evalWire(t, pl))
			require.NoError(t, err)
			want := model.Evaluate(context.Background(), chk, model.ObjectVars(evalWireModel(t, pl)))
			if want.Limit {
				continue
			}
			if refused != nil && got.Result == evalrt.ResultUnsupported {
				refused[got.Error.Message]++
				continue
			}
			require.NotEqual(t, evalrt.ResultUnsupported, got.Result, "%s\npayload %v: %v", rl.Expression, pl, got.Error)
			compared++
			results[want.Result]++
			require.Equal(t, want.Result, got.Result, "%s\npayload %v\nDomainForge: %s\nevaluator: %v", rl.Expression, pl, want.Error, got.Error)
		}
	}
	return compared, results
}

// evalDecTimeRounds is how many rounds of random expressions run: a few in task
// test, more under DF_PROPERTY=full (task test:eval:full).
func evalDecTimeRounds() int {
	if os.Getenv("DF_PROPERTY") == "full" {
		return 12
	}
	return 3
}

// Random decimal, timestamp and duration expressions over random payloads
// (nulls, absent fields, values past the limits and the strict shapes):
// every one that type-checks lowers, and gives DomainForge's result.
func TestEval_DecimalTimeFuzzAgreesWithCEL(t *testing.T) {
	t.Parallel()
	rnd := rand.New(rand.NewPCG(54, 2028))
	g := evalDecTimeGen{evalExprGen{r: rnd}}
	total, typeErrors, valued := 0, 0, 0
	results, refused := map[string]int{}, map[string]int{}
	for round := range evalDecTimeRounds() {
		p := projectFrom(t, evalDecTimeObject)
		c, o := p.Contexts[0], p.Contexts[0].Objects[1]
		or := newEvalOracle(t, p)
		vars := model.RuleVars(or.r, c, o)
		for i := 0; len(o.Rules) < 120 && i < 2000; i++ {
			src := g.of("bool", 4)
			if _, iss := or.sc.Compile(vars, src); len(iss) > 0 {
				typeErrors++
				continue
			}
			o.Rules = append(o.Rules, &model.Rule{ID: fmt.Sprintf("R-%d-%d", round, i), Expression: src})
		}
		values := evalDecTimeValueRules(t, p, g, rnd, 60, strconv.Itoa(round))
		n, res := evalDecTimeCompare(t, p, func() []map[string]any {
			out := make([]map[string]any, 10)
			for i := range out {
				out[i] = evalDecTimePayload(rnd)
			}
			return out
		}, refused)
		total += n
		for k, v := range res {
			results[k] += v
		}
		ev, _ := evalBundle(t, p)
		valued += evalDecTimeCheckValues(t, p, ev, values)
	}
	t.Logf("%d compared %v, %d values compared, %d generated expressions did not type-check, refused %v", total, results, valued, typeErrors, refused)
	// Most comparisons reach an operator's result (pass or fail), not an
	// error at the bind or a leaf; and the values themselves are compared.
	assert.GreaterOrEqual(t, 2*(results[model.ResultPass]+results[model.ResultFail]), total, "at least half pass or fail: %v", results)
	assert.GreaterOrEqual(t, valued, 150, "value rules")
	for why := range refused {
		assert.NotContains(t, why, "not implemented by this runtime", "only generation refuses")
	}
	for _, r := range []string{model.ResultPass, model.ResultFail, model.ResultError} {
		assert.Positive(t, results[r], r)
	}
}

// evalDecTimeEdges are the edges the semantics doc names for decimals,
// timestamps and durations.
func evalDecTimeEdges() []string {
	return []string{
		// decimals
		"q > 0.5", "uint(q) > 0.5", "d + n > 0.0", "n + d < 1.0", "d * 3 == 7.035", "0.5 * 0.2 == 0.1", "d - 2.345 == 0.0",
		"decimal('99999999999999999999999999999999999999') + 1 > 0.0", "decimal('1e37') * 100.0 > 0.0", "d > n / 0.0", "d < dyn(n * 0.0 / 0.0)",
		"decimal(n) == 0.5", "decimal(n / 0.0) > 0.0", "decimal('1e38') > 0.0", "decimal('1e-39') > 0.0", "decimal(' 1') > 0.0", "decimal('1_0') > 0.0",
		"decimal('+.5') == 0.5", "decimal('5.') == 5.0", "decimal('1E+5') == 100000.0", "decimal('1e+-5') > 0.0", "decimal('1e00005') > 0.0",
		"decimal('1e000005') > 0.0", "decimal('0e-200') == 0.0", "decimal(s) > 0.0", "int(d) == 2", "int(decimal('9223372036854775808')) > 0",
		"int(decimal('-9223372036854775808.9')) < 0", "string(d) == '2.345'", "string(-d) == '-2.345'", "string(decimal('-0')) == '0'",
		"double(d) == 2.345", "double(decimal('0.1000000000000000055511151231257827021')) == 0.1",
		"decimals.round(d, 2) == 2.35", "decimals.round(d, 2, 'half_even') == 2.34", "decimals.round(-2.5, 0) == -3.0",
		"decimals.round(-2.5, 0, 'half_even') == -2.0", "decimals.divide(1, 8, 2) == 0.13", "decimals.divide(-1, 8, 2, 'half_even') == -0.12",
		"decimals.divide(d, 0, 2) > 0.0", "decimals.divide(decimal('1e37'), decimal('0.001'), 2) > 0.0", "decimals.divide(10.0, 3.0, 4) == 3.3333",
		"math.sign(d) == 1.0", "math.abs(-d) == d", "math.sign(decimal(0)) == 0.0", "[d, 1].sum() > 0.0", "[d, n].sum() > 0.0",
		"dyn([2.5, 1]).sum() == dyn(3.5)", "dyn([1, 2.5]).sum() == dyn(3.5)", "ds.sum() > 0.0", "[dyn(d), dyn(s)].sum() == dyn(1)",
		"math.least(dyn([2.5, 1])) == dyn(1)", "math.least(dyn([1, 2.5])) == dyn(1)", "d in [dyn(n)]", "dyn(n) in [d]", "[d] == [dyn(n)]",
		"{'a': d} == {'a': dyn(n)}", "dyn(d) == dyn(q)", "dyn(decimal(1)) in {1: 'a'}", "dyn(decimal(1)) in {1u: 'a'}", "dyn(d) in {'a': 1}",
		"dyn(d) < dyn(1u)", "dyn(1u) < dyn(d)", "dyn(d) + dyn(s) == dyn(1)", "dyn(s) + dyn(d) == dyn(1)", "-dyn(d) < dyn(0)",
		"[dyn(3), dyn(decimal(3))].distinct().size() == 1", "[dyn(decimal(3)), dyn(3)].distinct().size() == 2",
		"[dyn(d), dyn(n)].distinct().size() == 2", "[dyn(n), dyn(d)].distinct().size() == 2", "[d].hasAll([dyn(n)])", "[dyn(n)].hasAll([d])",
		"[dyn(decimal(3))].hasExactly([dyn(3)])", "[dyn(3)].hasExactly([dyn(decimal(3))])",
		"dyn(decimal('18446744073709551615')) == dyn(18446744073709551615u)", "1.5 == 1.50", "0.1 + 0.2 == 0.3", "[1.5, 2.5] == [1.50, 2.5]",
		"total.amount + d > 0.0", "has(self.d) && d == d",
		// timestamps and durations
		"string(t) == '2024-03-09T12:00:00-06:00'", "string(t + duration('24h')) == '2024-03-10T12:00:00-06:00'",
		"string(timestamp('2024-03-09T12:00:00-06:00') + duration('24h')) == '2024-03-10T12:00:00-06:00'",
		"string(timestamp('2024-03-09T12:00:00+05:30')) == '2024-03-09T12:00:00+05:30'", "t.getHours() == 18", "t.getHours('+05:30') == 23",
		"t.getHours('5:30') == 23", "t.getHours('-00:30') == 17", "t.getMinutes('-00:30') == 30", "t.getHours('+5:3') == 23",
		"t.getHours('+05:+30') == 23", "t.getHours('UTC') == 18", "t.getHours('') == 18", "t.getHours('+24:00') == 0",
		"t.getHours('+23:60') == 0", "t.getHours('+05:30:00') == 0", "t.getHours('99999999999999999999:30') == 0",
		"t.getHours('00000000000000000000005:30') == 12", "t.getHours('-23:59') == 6",
		"-dyn(du) < dyn(du)", "-dyn(duration('-9223372036854775808ns')) == dyn(du)", "dyn(du) + dyn(t) > dyn(t)", "dyn(t) + dyn(du) > dyn(t)",
		"dyn(t) - dyn(t) == dyn(duration('0s'))", "dyn(du) * 2 == dyn(du)", "dyn(t) < dyn(du)", "dyn(t) == dyn(du)", "dyn(1) + dyn(t) == dyn(t)",
		"dyn(du) - dyn(t) == dyn(du)", "-dyn(t) == dyn(t)",
		"timestamp(1) == timestamp('1970-01-01T00:00:01Z')", "timestamp(253402300800) > t", "timestamp(-62135596801) < t",
		"timestamp('0000-01-01T00:00:00Z') < t", "timestamp('2024-01-01t00:00:00z') < t", "timestamp(' 2024-01-01T00:00:00Z') < t",
		"timestamp('1700000000') < t", "timestamp('2024-01-01T00:00:60Z') < t", "timestamp('2024-01-01T24:00:00Z') < t",
		"timestamp('2024-02-30T00:00:00Z') < t", "timestamp('2024-01-01T00:00:00,5Z') < t", "timestamp('0001-01-01T00:00:00+00:01') < t",
		"string(timestamp('2024-01-01T00:00:00.1234567891Z')) == '2024-01-01T00:00:00.123456789Z'",
		"string(timestamp('2024-01-01T00:00:00-00:00')) == '2024-01-01T00:00:00Z'",
		"string(duration('1.5s')) == '1.5s'", "string(duration('1ns')) == '0.000000001s'", "string(du) == '5400s'", "string(duration('-1.5s')) == '-1.5s'",
		"string(duration('9223372036854775807ns')) == '9223372036.854776s'", "string(duration('1e-7s')) == 'x'",
		"string(duration('0.000001s')) == '0.000001s'", "string(duration('123456789ns')) == '0.123456789s'",
		"int(du) == 5400000000000", "int(t) == 1710007200", "int(timestamp('1969-12-31T23:59:59.5Z')) == -1",
		"du.getHours() == 1", "du.getMilliseconds() == 5400000", "(duration('2000001h') - duration('1ns')).getHours() == 2000001",
		"(duration('2000000h') + duration('3599999999999ns')).getHours() == 2000001", "duration('-1h30m0.5s').getMinutes() == -90",
		"duration('-1h30m0.5s').getSeconds() == -5400", "duration('-1h30m0.5s').getMilliseconds() == -5400500",
		"duration('9223372036854775807ns').getSeconds() == 9223372036",
		"duration('9223372036854775807ns') + duration('1ns') > du", "timestamp('9999-12-31T23:59:59Z') + duration('1s') > t",
		"timestamp('9999-12-31T23:59:59Z') - timestamp('0001-01-01T00:00:00Z') > du", "t - duration('-9223372036854775808ns') > t",
		"t.getDayOfWeek() == 6", "t.getDayOfYear() == 68", "t.getMonth() == 2", "t.getDate() == 9", "t.getDayOfMonth() == 8",
		"t.getFullYear('-23:59') == 2024", "t.getMilliseconds() == 0", "t == timestamp('2024-03-09T18:00:00Z')",
		"tl.sort()[0] == tl[1]", "[t, day, timestamp('2024-03-09T06:30:00Z')].sort()[1] == t", "tl.sortBy(x, x.getHours())[0] == tl[0]",
		"tl[0] == tl[1]", "tl.distinct().size() == 1", "dl.sort()[0] == duration('1s')",
		"t < day", "t - day == duration('222h')", "day + duration('1h') > day", "string(day) == '2024-02-29T00:00:00Z'",
		"timestamp(day) == day", "duration(du) == du", "timestamp(s) > t", "duration(s) > du",
	}
}

func evalDecTimeEdgePayloads() []map[string]any {
	dec := decimaltest.MustParse
	return []map[string]any{
		{}, {"q": int64(3), "n": dec("0.5"), "d": dec("2.345"), "t": "2024-03-09T12:00:00-06:00", "day": "2024-02-29", "du": "1h30m",
			"ds": []any{dec("1.5"), dec("2.25")}, "tl": []any{"2024-01-01T00:00:00Z", "2023-12-31T19:00:00-05:00"}, "dl": []any{"1h", "1s"},
			"s": "1.5", "total": map[string]any{"amount": dec("1.25")}},
		{"q": int64(-1), "n": dec("1e30"), "d": dec("-0.5"), "t": "2024-01-02T03:04:05.5+05:30", "du": "-9223372036854775808ns", "s": "2024-06-01T00:00:00Z"},
		{"q": int64(0), "n": nil, "d": nil, "t": nil, "day": nil, "du": nil, "ds": []any{nil}, "s": "1h"},
		{"d": dec("1e37"), "t": "9999-12-31T23:59:59.999999999Z", "du": "9223372036854775807ns", "ds": []any{int64(1), dec("0.5")}, "s": "x"},
		{"d": dec("99999999999999999999999999999999999999"), "t": "0001-01-01T00:00:00Z", "s": "1e38"},
	}
}

// Each edge through the evaluator and CEL on several payloads: every one
// lowers and agrees.
func TestEval_DecimalTimeEdgesAgreeWithCEL(t *testing.T) {
	t.Parallel()
	p := projectFrom(t, evalDecTimeObject)
	o := p.Contexts[0].Objects[1]
	or := newEvalOracle(t, p)
	vars := model.RuleVars(or.r, p.Contexts[0], o)
	checked := 0
	for i, src := range evalDecTimeEdges() {
		_, iss := or.sc.Compile(vars, src)
		require.Empty(t, iss, src)
		o.Rules = append(o.Rules, &model.Rule{ID: fmt.Sprintf("E-%d", i), Expression: src})
		checked++
	}
	n, results := evalDecTimeCompare(t, p, evalDecTimeEdgePayloads, nil)
	t.Logf("%d compared %v", n, results)
	assert.Equal(t, checked*len(evalDecTimeEdgePayloads()), n)
}

// Decimal and time effects through Simulate and model.Simulate, directed
// (machines.yaml's Clock): a charge past the balance's scale and a date
// moved off midnight block, a decimal and a number swap, a stored offset
// timestamp is read by the next event's guard through string(), and an
// overflow blocks.
func TestEval_SimulateDecimalTime(t *testing.T) {
	t.Parallel()
	p := evalMachinesFixture(t)
	ev, _ := evalBundle(t, p)
	or := newEvalOracle(t, p)
	var c *model.Context
	var o *model.Object
	for _, cc := range p.Contexts {
		for _, oo := range cc.Objects {
			if oo.Name == "Clock" {
				c, o = cc, oo
			}
		}
	}
	require.NotNil(t, o)
	reasons := map[string]int{}
	steps, unsure, changes, rules := 0, 0, 0, 0
	for i, sc := range evalClockCases() {
		want, werr := evalOracleSim(t, or, c, o, sc)
		require.NoError(t, werr)
		in := evalrt.SimInput{Object: c.Name + "." + o.Name, Machine: sc.machine, State: evalWire(t, sc.state)}
		for _, e := range sc.events {
			var pl map[string]any
			if e.Payload != nil {
				pl = evalWire(t, e.Payload)
			}
			in.Events = append(in.Events, evalrt.SimEvent{Name: e.Name, Payload: pl})
		}
		got, gerr := ev.Simulate(in)
		require.NoError(t, gerr, "run %d", i)
		evalCompareSim(t, o, sc, want, got, &steps, &unsure, &changes, &rules)
		for _, s := range got.Steps {
			for _, m := range s.Machines {
				reasons[m.Reason]++
			}
		}
	}
	assert.Zero(t, unsure)
	assert.Positive(t, reasons[evalrt.ReasonFired])
	assert.Positive(t, reasons["effect_error"])
	assert.Positive(t, changes)
	t.Logf("%d steps, %d changes, %d rule changes, %v", steps, changes, rules, reasons)
}

// CheckObject against CheckInstance on the decimal and time object (a decimal of scale 2 in
// an embedded object, decimals, dates, datetimes, durations and their
// lists) over its random payloads and mutations of them: the same issues
// (path and kind).
func TestEval_CheckObjectDecimalTimeAgrees(t *testing.T) {
	t.Parallel()
	p := projectFrom(t, evalDecTimeObject)
	c, o := p.Contexts[0], p.Contexts[0].Objects[1]
	ev, _ := evalBundle(t, p)
	or := newEvalOracle(t, p)
	rnd := rand.New(rand.NewPCG(4, 4))
	compared, issues := 0, 0
	for range 200 {
		for _, pl := range evalMutations(o, evalDecTimePayload(rnd), rnd, 2) {
			got, gerr := ev.CheckObject(c.Name+"."+o.Name, evalWire(t, pl))
			fields, werr := model.CheckInstance(context.Background(), p, or.sc, o, evalWireModel(t, pl))
			require.Equal(t, werr != nil, gerr != nil, "%v: %v / %v", pl, werr, gerr)
			if werr != nil {
				continue
			}
			var mine, theirs []evalIssue
			for _, is := range got.Fields {
				require.NotEqual(t, "unsupported", is.Kind, "%v", pl)
				mine = append(mine, evalIssue{is.Path, is.Kind})
			}
			for _, is := range fields.Issues {
				theirs = append(theirs, evalIssue{is.Path, is.Kind})
			}
			require.Equal(t, theirs, mine, "%v", pl)
			compared++
			issues += len(theirs)
		}
	}
	t.Logf("%d states, %d issues", compared, issues)
	assert.Positive(t, issues)
}

// evalDecTimeBombs are string conversions of a long string (non-ASCII, so its
// UTF-8 bytes are what is charged) inside nested comprehensions, and a
// nest of decimal sums: each would scan or add far past the budget.
var evalDecTimeBombs = [][2]string{
	{"B-1", "ss.all(a, ss.all(b, duration(s) > duration('0s')))"},
	{"B-2", "ss.all(a, ss.all(b, timestamp(s) > timestamp(0)))"},
	{"B-3", "ss.all(a, ss.all(b, int(s) > 0 || double(s) > 0.0 || uint(s) > 0u))"},
	{"B-4", "ss.all(a, ss.all(b, decimal(s) > 0.0))"},
	{"B-5", "ds.map(a, ds.map(b, ds.map(c, [a, b, c].sum()).sum()).sum()).sum() > 0.0"},
}

// evalDecTimeBombPayload is a bomb's payload: a string of k copies of a
// multi-byte text, a list of k strings and a list of k decimals.
func evalDecTimeBombPayload(k int) map[string]any {
	ss, ds := make([]any, k), make([]any, k)
	for i := range ss {
		ss[i], ds[i] = "x", decimaltest.MustParse("1.5")
	}
	return map[string]any{"s": strings.Repeat("é😀", k), "ss": ss, "ds": ds}
}

// The decimal and time bombs are stopped by the step budget (too_costly).
func TestEval_DecimalTimeBombsAreCostly(t *testing.T) {
	t.Parallel()
	p := projectFrom(t, evalDecTimeObject)
	o := p.Contexts[0].Objects[1]
	for _, b := range evalDecTimeBombs {
		o.Rules = append(o.Rules, &model.Rule{ID: b[0], Expression: b[1]})
	}
	ev, _ := evalBundle(t, p)
	for _, b := range evalDecTimeBombs {
		res, err := ev.TestRule(b[0], evalWire(t, evalDecTimeBombPayload(1000)))
		require.NoError(t, err)
		require.NotNil(t, res.Error, b[1])
		assert.Equal(t, evalrt.KindTooCostly, res.Error.Kind, "%s: %s", b[1], res.Error.Message)
	}
}

// budgetDecTime: each decimal and time bomb at the sizes either side of where it turns
// too_costly, so both runtimes turn on the same input.
func (c *tsCorpus) budgetDecTime(t *testing.T) {
	p := projectFrom(t, evalDecTimeObject)
	o := p.Contexts[0].Objects[1]
	for _, b := range evalDecTimeBombs {
		o.Rules = append(o.Rules, &model.Rule{ID: b[0], Expression: b[1]})
	}
	ev := c.bundle("budget-e4", p)
	for _, b := range evalDecTimeBombs {
		costly := func(k int) bool {
			res, err := ev.TestRule(b[0], evalWire(t, evalDecTimeBombPayload(k)))
			require.NoError(t, err)
			require.NotEqual(t, evalrt.ResultUnsupported, res.Result, "%s: %v", b[0], res.Error)
			return res.Error != nil && res.Error.Kind == evalrt.KindTooCostly
		}
		lo, hi := 1, 1000
		require.False(t, costly(lo), b[0])
		require.True(t, costly(hi), b[0])
		for hi-lo > 1 {
			mid := (lo + hi) / 2
			if costly(mid) {
				hi = mid
			} else {
				lo = mid
			}
		}
		for _, k := range []int{lo - 1, lo, hi, hi + 1} {
			c.testRule("budget-e4", b[0], evalDecTimeBombPayload(k))
		}
	}
}

// evalClockCases are the directed runs of machines.yaml's Clock, each
// sequence from three durations (a day, an hour: off midnight, and one
// that overflows a timestamp).
func evalClockCases() []evalSimCase {
	dec := decimaltest.MustParse
	ev0 := func(name string) evalrt.SimEvent { return evalrt.SimEvent{Name: name} }
	charge := func(a string) evalrt.SimEvent {
		return evalrt.SimEvent{Name: "Charge", Payload: map[string]any{"amount": dec(a)}}
	}
	runs := [][]evalrt.SimEvent{
		{charge("0.125"), charge("0.5"), ev0("Rate"), ev0("Stamp"), ev0("Shift"), ev0("Zone"), ev0("Check")},
		{ev0("Zone"), ev0("Stamp"), ev0("Check")},
		{ev0("Far"), ev0("Rate"), ev0("Rate"), charge("-10")},
	}
	var out []evalSimCase
	for _, events := range runs {
		for _, du := range []string{"24h", "1h", "-2562047h"} {
			st := map[string]any{"bal": dec("1.25"), "rate": dec("2.5"), "at": "2024-01-01T00:00:00Z", "day": "2024-02-29", "dur": du}
			out = append(out, evalSimCase{machine: "clock", states: map[string]string{}, state: st, events: events})
		}
	}
	return out
}

// evalDiaryCases are the directed runs of machines.yaml's Diary: dates
// below the top level (a list date, an embedded object's date, a list of
// embedded objects), given in the state and set by effects, with a day
// and an hour (a date moved off midnight: blocked) as the step.
func evalDiaryCases() []evalSimCase {
	ev := func(names ...string) []evalrt.SimEvent {
		var out []evalrt.SimEvent
		for _, n := range names {
			out = append(out, evalrt.SimEvent{Name: n})
		}
		return out
	}
	runs := [][]evalrt.SimEvent{
		ev("Log", "Log", "Jot", "File", "Log", "Close"),
		ev("Jot", "File", "File", "Close"),
		ev("Close", "Log", "Log", "Log"),
	}
	var out []evalSimCase
	for _, events := range runs {
		for _, du := range []string{"24h", "1h"} {
			st := map[string]any{"day": "2024-02-28", "days": []any{"2024-02-27"}, "dur": du,
				"entry":   map[string]any{"on": "2024-02-27", "at": "2024-02-27T10:00:00Z", "note": "first"},
				"entries": []any{map[string]any{"on": "2024-02-26", "note": "zero"}}}
			out = append(out, evalSimCase{machine: "diary", states: map[string]string{}, state: st, events: events})
		}
	}
	return out
}

// Dates at depth (docs/contract.md, Dates and other values): a list
// date's elements and an embedded object's date, in a list or not, are
// written as their UTC day in the evaluator's state and changes, as
// model.Simulate writes them; the embedded datetime stays RFC 3339.
func TestEval_SimulateDatesAtDepth(t *testing.T) {
	t.Parallel()
	p := evalMachinesFixture(t)
	ev, _ := evalBundle(t, p)
	or := newEvalOracle(t, p)
	c, o := evalObjectNamed(t, p, "Diary")
	steps, unsure, changes, rules := 0, 0, 0, 0
	days := regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
	for i, sc := range evalDiaryCases() {
		want, werr := evalOracleSim(t, or, c, o, sc)
		require.NoError(t, werr)
		in := evalrt.SimInput{Object: c.Name + "." + o.Name, Machine: sc.machine, State: evalWire(t, sc.state)}
		in.Events = append(in.Events, sc.events...)
		got, gerr := ev.Simulate(in)
		require.NoError(t, gerr, "run %d", i)
		evalCompareSim(t, o, sc, want, got, &steps, &unsure, &changes, &rules)
		// The state's dates, at every depth, are days.
		var st struct {
			Day     string   `json:"day"`
			Days    []string `json:"days"`
			Entry   struct{ On, At string }
			Entries []struct{ On string } `json:"entries"`
		}
		require.NoError(t, json.Unmarshal([]byte(evalJSONOf(t, got.State)), &st))
		assert.Regexp(t, days, st.Day)
		require.NotEmpty(t, st.Days)
		for _, d := range st.Days {
			assert.Regexp(t, days, d, "a list date's element")
		}
		assert.Regexp(t, days, st.Entry.On, "an embedded object's date")
		assert.Regexp(t, `T.*(Z|[+-]\d{2}:\d{2})$`, st.Entry.At, "an embedded datetime stays RFC 3339")
		for _, e := range st.Entries {
			assert.Regexp(t, days, e.On, "an embedded date in a list")
		}
		for _, s := range got.Steps {
			for _, ch := range s.Changes {
				if b, err := json.Marshal(ch); err == nil {
					assert.NotContains(t, string(b), "T00:00:00Z", "a change's date is a day: %s", b)
				}
			}
		}
	}
	assert.Zero(t, unsure)
	assert.Positive(t, changes)
	t.Logf("%d steps, %d changes, %d rule changes", steps, changes, rules)
}

// evalObjectNamed is p's object named name, with its context.
func evalObjectNamed(t *testing.T, p *model.Project, name string) (*model.Context, *model.Object) {
	t.Helper()
	for _, c := range p.Contexts {
		for _, o := range c.Objects {
			if o.Name == name {
				return c, o
			}
		}
	}
	require.Failf(t, "no object", "%s", name)
	return nil, nil
}

// The checkout example lowers whole: no expression is refused,
// every rule case gives its expected result, and a case's order is a valid
// instance (checkObject's ok) where its rules hold.
func TestEval_CheckoutLowersWhole(t *testing.T) {
	t.Parallel()
	p := loadExample(t)
	ev, out := evalBundle(t, p)
	for _, f := range out.Findings {
		assert.NotEqual(t, CodeEvalUnsupported, f.Code, f.Message)
	}
	oks := 0
	for _, c := range ev.Cases() {
		got, err := ev.TestRule(c.Rule, c.Payload)
		require.NoError(t, err)
		assert.Equal(t, c.Expect, got.Result, "%s %q: %v", c.Rule, c.Name, got.Error)
		if c.Rule == "R-001" && c.Expect == evalrt.ResultPass {
			// The case's order, with the identities and references it
			// leaves out filled in.
			state := model.ClonePayload(c.Payload).(map[string]any) //nolint:errcheck // a case's payload is a mapping
			state["id"], state["customer"] = "0b6c9a4e-6c1e-4f6f-9b8e-2f4d4b7d1a01", "0b6c9a4e-6c1e-4f6f-9b8e-2f4d4b7d1a02"
			for i, l := range state["lines"].([]any) { //nolint:errcheck // the case has lines
				line := l.(map[string]any) //nolint:errcheck // a line is a mapping
				line["id"], line["sku"] = fmt.Sprintf("0b6c9a4e-6c1e-4f6f-9b8e-2f4d4b7d1a1%d", i), "SKU-1"
			}
			res, err := ev.CheckObject("Ordering.Order", state)
			require.NoError(t, err)
			if !res.OK {
				t.Logf("%v %v", res.Fields, res.Rules)
			}
			if res.OK {
				oks++
			}
		}
	}
	assert.Positive(t, oks, "an order whose total adds up is ok")
}

// evalValueCase is a value rule (string(X) == "v", v DomainForge's value
// of string(X) on payload) and the payload it was computed on.
type evalValueCase struct {
	rule    string
	payload map[string]any
}

// evalDecTimeValueRules adds n value rules to evalDecTimeObject: random decimal,
// timestamp, duration and int expressions X whose string(X) DomainForge
// evaluates on a random payload without error, written as the rule
// string(X) == "v". The rule passes on its payload exactly when a runtime
// computes the value DomainForge does, so the comparison is of values,
// not only of pass, fail or error.
func evalDecTimeValueRules(t *testing.T, p *model.Project, g evalDecTimeGen, rnd *rand.Rand, n int, prefix string) []evalValueCase {
	t.Helper()
	c, o := p.Contexts[0], p.Contexts[0].Objects[1]
	r := model.Resolve(p)
	es, err := expr.New().NewScope(model.ExprObjects(p, r))
	require.NoError(t, err)
	vc, ok := es.(model.ValueCompiler)
	require.True(t, ok, "CEL's scope compiles values")
	sc, err := model.NewScope(expr.New(), p, r)
	require.NoError(t, err)
	vars := model.RuleVars(r, c, o)
	binder, iss := sc.Compile(vars, "true")
	require.Empty(t, iss)
	var out []evalValueCase
	for i := 0; len(out) < n && i < 50*n; i++ {
		src := "string(" + g.of(g.pick("dec", "ts", "dur", "int"), 3) + ")"
		ve, iss := vc.CompileValue(vars, src, model.ExprType{Kind: model.ExprString})
		if len(iss) > 0 {
			continue
		}
		pl := evalDecTimePayload(rnd)
		bound, err := binder.Bind(model.ObjectVars(evalWireModel(t, pl)))
		if err != nil {
			continue
		}
		v, err := ve.EvalValue(context.Background(), bound)
		s, isStr := v.(string)
		if err != nil || !isStr || len(s) > 200 || strings.ContainsFunc(s, func(r rune) bool { return r < ' ' || r > '~' }) {
			continue
		}
		id := fmt.Sprintf("V-%s-%d", prefix, len(out))
		o.Rules = append(o.Rules, &model.Rule{ID: id, Expression: src + " == " + strconv.Quote(s)})
		out = append(out, evalValueCase{rule: id, payload: pl})
	}
	return out
}

// evalDecTimeCheckValues runs each value rule on its payload through the
// evaluator and DomainForge: both pass (the same value), unless the
// evaluator refuses the expression at generation (a string() of a dyn,
// say). It returns the cases compared.
func evalDecTimeCheckValues(t *testing.T, p *model.Project, ev *evalrt.Evaluator, cases []evalValueCase) (compared int) {
	t.Helper()
	c, o := p.Contexts[0], p.Contexts[0].Objects[1]
	or := newEvalOracle(t, p)
	vars := model.RuleVars(or.r, c, o)
	byID := map[string]string{}
	for _, rl := range o.Rules {
		byID[rl.ID] = rl.Expression
	}
	for _, vc := range cases {
		chk, iss := or.sc.Compile(vars, byID[vc.rule])
		require.Empty(t, iss, byID[vc.rule])
		want := model.Evaluate(context.Background(), chk, model.ObjectVars(evalWireModel(t, vc.payload)))
		require.Equal(t, model.ResultPass, want.Result, "%s on %v: %s", byID[vc.rule], vc.payload, want.Error)
		got, err := ev.TestRule(vc.rule, evalWire(t, vc.payload))
		require.NoError(t, err)
		if got.Result == evalrt.ResultUnsupported {
			require.NotContains(t, got.Error.Message, "not implemented by this runtime", "only generation refuses")
			continue
		}
		require.Equal(t, evalrt.ResultPass, got.Result, "%s\npayload %v: %v", byID[vc.rule], vc.payload, got.Error)
		compared++
	}
	return compared
}
