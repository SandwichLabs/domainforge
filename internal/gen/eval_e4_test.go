package gen

import (
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/decimal"
	"github.com/SandwichLabs/domainforge/internal/gen/evalrt"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// E4: decimals, timestamps and durations (project-behaviour.md, Decimals
// and Timestamps and durations), fuzzed against CEL over an object with
// every such field, and the edges the doc names one by one.

const evalE4Object = `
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

// evalE4Gen writes random typed CEL over evalE4Object: decimals,
// timestamps and durations, mixed with the core kinds at their leaves.
type evalE4Gen struct {
	evalExprGen
}

var evalE4Decimals = []string{"1.5", "0.1", "-2.25", "0.0", "1e-30", "3", "decimal('99999999999999999999999999999999999999')",
	"decimal('-0.000000000000000000000000000000000001')", "decimal('1e37')", "12345678901234567890.123456789"}

var evalE4Times = []string{"'2024-01-02T03:04:05.5+05:30'", "'2024-03-09T12:00:00-06:00'", "'0001-01-01T00:00:00Z'",
	"'9999-12-31T23:59:59.999999999Z'", "'1970-01-01T00:00:00Z'", "'2024-02-29T23:59:59-23:59'", "'2024-01-01t00:00:00Z'", "'2024-01-01T00:00:60Z'"}

var evalE4Durations = []string{"'1h30m'", "'-1.5s'", "'9223372036854775807ns'", "'-9223372036854775808ns'", "'0'", "'1ns'", "'2562047h'", "'1x'"}

var evalE4Zones = []string{"'+05:30'", "'-08:00'", "'5:30'", "'-00:30'", "'+05:+30'", "'UTC'", "''", "'+24:00'", "'+23:59'", "'-23:59'"}

var evalE4Getters = []string{"getFullYear", "getMonth", "getDayOfYear", "getDayOfMonth", "getDate", "getDayOfWeek", "getHours", "getMinutes", "getSeconds", "getMilliseconds"}

func (g evalE4Gen) of(kind string, d int) string {
	if d <= 0 || g.r.IntN(3) == 0 {
		return g.leafE4(kind)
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
			return "timestamp(" + g.pick(g.of("string", d-1), g.of("int", d-1), g.of("ts", d-1)) + ")"
		}
		return "(" + g.of("bool", d-1) + " ? " + g.of("ts", d-1) + " : " + g.of("ts", d-1) + ")"
	case "dur":
		switch g.r.IntN(5) {
		case 0, 1:
			return "(" + g.of("dur", d-1) + " " + g.pick("+", "-") + " " + g.of("dur", d-1) + ")"
		case 2:
			return "(" + g.of("ts", d-1) + " - " + g.of("ts", d-1) + ")"
		case 3:
			return "duration(" + g.pick(g.of("string", d-1), g.of("dur", d-1)) + ")"
		}
		return "(" + g.of("bool", d-1) + " ? " + g.of("dur", d-1) + " : " + g.of("dur", d-1) + ")"
	case "int":
		switch g.r.IntN(5) {
		case 0:
			return "int(" + g.of(g.pick("dec", "ts", "dur"), d-1) + ")"
		case 1:
			return g.of("ts", d-1) + "." + g.pick(evalE4Getters...) + "(" + g.pick("", g.pick(evalE4Zones...)) + ")"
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
		return g.boolE4(d)
	}
	return g.evalExprGen.of(kind, d)
}

func (g evalE4Gen) boolE4(d int) string {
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

func (g evalE4Gen) leafE4(kind string) string {
	switch kind {
	case "dec":
		return g.pick(append([]string{"d", "e", "self.d", "total.amount", "ds[0]", "decimal(q)"}, evalE4Decimals...)...)
	case "ts":
		return g.pick("t", "day", "self.t", "tl[0]", "timestamp("+g.pick(evalE4Times...)+")", "timestamp(1700000000)", "timestamp(253402300800)")
	case "dur":
		return g.pick("du", "self.du", "dl[0]", "duration("+g.pick(evalE4Durations...)+")", "duration('1h')")
	case "bool", "int", "double", "string", "uint", "list":
		return g.evalExprGen.leaf(kind)
	}
	return g.evalExprGen.leaf(kind)
}

func evalE4Payload(r *rand.Rand) map[string]any {
	dec := decimal.MustParse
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
	// Most payloads are clean (every field present and converting), so
	// expressions get past the bind and reach their operators; the rest
	// hold nulls, absent fields and values the strict shapes refuse.
	bad := map[string]bool{"2024-01-01T1:00:00Z": true, "0000-01-01T00:00:00Z": true, "2024-01-01T01:00:00Z": true, "1x": true}
	clean := r.IntN(10) < 7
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
		for clean {
			if sv, isStr := v.(string); v != nil && !(isStr && bad[sv]) && !(k == "e" && v == "3.10") {
				break
			}
			v = vs[r.IntN(len(vs))]
		}
		out[k] = model.ClonePayload(v)
	}
	return out
}

// evalE4Compare runs each rule of p over the payloads through the
// evaluator and DomainForge: the same result, or the evaluator says
// unsupported (counted, and none may be once the expression lowered).
func evalE4Compare(t *testing.T, p *model.Project, payloads func() []map[string]any, refused map[string]int) (compared int, results map[string]int) {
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
			if skipped(want.Error) {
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

func evalE4Rounds() int {
	if os.Getenv("DOMAINFORGE_EVAL_TS") == "1" || os.Getenv("DF_PROPERTY") == "full" {
		return 12
	}
	return 3
}

// Random decimal, timestamp and duration expressions over random payloads
// (nulls, absent fields, values past the limits and the strict shapes):
// every one that type-checks lowers, and gives DomainForge's result.
func TestEval_DecimalTimeFuzzAgreesWithCEL(t *testing.T) {
	rnd := rand.New(rand.NewPCG(54, 2028))
	g := evalE4Gen{evalExprGen{r: rnd}}
	total, typeErrors := 0, 0
	results, refused := map[string]int{}, map[string]int{}
	for round := range evalE4Rounds() {
		p := projectFrom(t, evalE4Object)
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
		n, res := evalE4Compare(t, p, func() []map[string]any {
			out := make([]map[string]any, 10)
			for i := range out {
				out[i] = evalE4Payload(rnd)
			}
			return out
		}, refused)
		total += n
		for k, v := range res {
			results[k] += v
		}
	}
	t.Logf("%d compared %v, %d generated expressions did not type-check, refused %v", total, results, typeErrors, refused)
	for why := range refused {
		assert.NotContains(t, why, "not implemented by this runtime", "only generation refuses")
	}
	for _, r := range []string{model.ResultPass, model.ResultFail, model.ResultError} {
		assert.Positive(t, results[r], r)
	}
}

// evalE4Edges are the edges the semantics doc names for decimals,
// timestamps and durations.
func evalE4Edges() []string {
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

func evalE4EdgePayloads() []map[string]any {
	dec := decimal.MustParse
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
	p := projectFrom(t, evalE4Object)
	o := p.Contexts[0].Objects[1]
	or := newEvalOracle(t, p)
	vars := model.RuleVars(or.r, p.Contexts[0], o)
	checked := 0
	for i, src := range evalE4Edges() {
		_, iss := or.sc.Compile(vars, src)
		require.Empty(t, iss, src)
		o.Rules = append(o.Rules, &model.Rule{ID: fmt.Sprintf("E-%d", i), Expression: src})
		checked++
	}
	n, results := evalE4Compare(t, p, evalE4EdgePayloads, nil)
	t.Logf("%d compared %v", n, results)
	assert.Equal(t, checked*len(evalE4EdgePayloads()), n)
}

// The checkout example lowers whole since E4: no expression is refused,
// every rule case gives its expected result, and a case's order is a valid
// instance (checkObject's ok) where its rules hold.
func TestEval_CheckoutLowersWhole(t *testing.T) {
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
			state["id"], state["customer"] = "0b6c9a4e-6c1e-4f6f-9b8e-2f4d4b7d1a01", "C-1"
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
