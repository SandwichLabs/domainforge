package gen

import (
	"context"
	"fmt"
	"math"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/decimal"
	"github.com/SandwichLabs/domainforge/internal/decimal/decimaltest"
	"github.com/SandwichLabs/domainforge/internal/gen/evalrt"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// evalExprGen writes random typed CEL over the fuzz object's fields: the
// operators, conversions and functions the evaluator supports, with
// overflows, NaN, nulls, absent fields and mixed numbers among them.
type evalExprGen struct{ r *rand.Rand }

func (g evalExprGen) pick(xs ...string) string { return xs[g.r.IntN(len(xs))] }

func (g evalExprGen) of(kind string, d int) string {
	if d <= 0 || g.r.IntN(3) == 0 {
		return g.leaf(kind)
	}
	switch kind {
	case "int":
		if g.r.IntN(4) == 0 {
			return g.extInt(d)
		}
		switch g.r.IntN(7) {
		case 0, 1:
			return "(" + g.of("int", d-1) + " " + g.pick("+", "-", "*", "/", "%") + " " + g.of("int", d-1) + ")"
		case 2:
			return "-" + g.of("int", d-1)
		case 3:
			return "int(" + g.of(g.pick("double", "uint", "string", "int"), d-1) + ")"
		case 4:
			return "(" + g.of("bool", d-1) + " ? " + g.of("int", d-1) + " : " + g.of("int", d-1) + ")"
		case 5:
			return "size(" + g.of(g.pick("string", "list"), d-1) + ")"
		}
		return g.of("list", d-1) + "[" + g.of("int", d-1) + "]"
	case "uint":
		if g.r.IntN(5) == 0 {
			return "math." + g.pick("bitAnd", "bitOr", "bitXor") + "(" + g.of("uint", d-1) + ", " + g.of("uint", d-1) + ")"
		}
		switch g.r.IntN(3) {
		case 0:
			return "(" + g.of("uint", d-1) + " " + g.pick("+", "-", "*", "/", "%") + " " + g.of("uint", d-1) + ")"
		case 1:
			return "uint(" + g.of(g.pick("int", "double", "string"), d-1) + ")"
		}
		return "(" + g.of("bool", d-1) + " ? " + g.of("uint", d-1) + " : " + g.of("uint", d-1) + ")"
	case "double":
		if g.r.IntN(4) == 0 {
			return g.extDouble(d)
		}
		switch g.r.IntN(4) {
		case 0, 1:
			return "(" + g.of("double", d-1) + " " + g.pick("+", "-", "*", "/") + " " + g.of("double", d-1) + ")"
		case 2:
			return "-" + g.of("double", d-1)
		}
		return "double(" + g.of(g.pick("int", "uint", "string"), d-1) + ")"
	case "string":
		if g.r.IntN(4) == 0 {
			return g.extString(d)
		}
		switch g.r.IntN(3) {
		case 0:
			return "(" + g.of("string", d-1) + " + " + g.of("string", d-1) + ")"
		case 1:
			return "string(" + g.of(g.pick("int", "uint", "double", "bool", "string"), d-1) + ")"
		}
		return "(" + g.of("bool", d-1) + " ? " + g.of("string", d-1) + " : " + g.of("string", d-1) + ")"
	case "list":
		if g.r.IntN(2) == 0 {
			return g.extList(d)
		}
		return "(" + g.of("list", d-1) + " + " + g.of("list", d-1) + ")"
	}
	if g.r.IntN(5) == 0 {
		return g.extBool(d)
	}
	// bool
	switch g.r.IntN(10) {
	case 8:
		return g.mapLit(d - 1)
	case 0, 1:
		return "(" + g.of("bool", d-1) + " " + g.pick("&&", "||") + " " + g.of("bool", d-1) + ")"
	case 2:
		return "!" + g.of("bool", d-1)
	case 3:
		k := g.pick("int", "uint", "double", "string", "bool", "list")
		op := g.pick("==", "!=")
		if k != "list" {
			op = g.pick("<", "<=", ">", ">=", "==", "!=")
		}
		if k == "bool" {
			op = g.pick("<", "==", "!=")
		}
		return "(" + g.of(k, d-1) + " " + op + " " + g.of(k, d-1) + ")"
	case 4:
		a, b := g.pick("int", "uint", "double"), g.pick("int", "uint", "double")
		return "(" + g.of(a, d-1) + " " + g.pick("<", "<=", ">", ">=") + " " + g.of(b, d-1) + ")"
	case 5:
		return "(" + g.of("int", d-1) + " in " + g.of("list", d-1) + ")"
	case 6:
		return g.of("string", d-1) + "." + g.pick("contains", "startsWith", "endsWith") + "(" + g.of("string", d-1) + ")"
	case 7:
		a, b := g.pick("int", "uint", "double", "string", "bool", "list"), g.pick("int", "uint", "double", "string", "list")
		return "(dyn(" + g.of(a, d-1) + ") " + g.pick("==", "!=", "<", ">=") + " dyn(" + g.of(b, d-1) + "))"
	}
	return "(" + g.of("bool", d-1) + " ? " + g.of("bool", d-1) + " : " + g.of("bool", d-1) + ")"
}

// mapLit is a bool over a map literal: keys of one type (string, int or
// bool, from fields as well as literals, so duplicates happen at run
// time), int values; indexed, tested with in, sized or compared.
func (g evalExprGen) mapLit(d int) string {
	kind := g.pick("string", "int", "bool")
	lit := func() string {
		var parts []string
		for range 1 + g.r.IntN(3) {
			parts = append(parts, g.of(kind, d)+": "+g.of("int", d))
		}
		return "{" + strings.Join(parts, ", ") + "}"
	}
	switch g.r.IntN(4) {
	case 0:
		return "(" + lit() + "[" + g.of(kind, d) + "] == " + g.of("int", d) + ")"
	case 1:
		return "(" + g.of(kind, d) + " in " + lit() + ")"
	case 2:
		return "(size(" + lit() + ") == " + g.pick("1", "2", "3") + ")"
	}
	return "(" + lit() + " " + g.pick("==", "!=") + " " + lit() + ")"
}

func (g evalExprGen) leaf(kind string) string {
	switch kind {
	case "int":
		return g.pick("q", "self.q", "0", "1", "-1", "2", "7", "9223372036854775807", "(-9223372036854775807 - 1)", "total.amount", "xs[0]", "size(xs)", "amount", "self.amount")
	case "uint":
		return g.pick("0u", "1u", "3u", "18446744073709551615u", "uint(q)")
	case "double":
		return g.pick("n", "self.n", "0.5", "2.0", "1e308", "-0.0", "double(q)", "double('NaN')", "double('-inf')", "(n / 0.0)")
	case "string":
		return g.pick("s", "self.s", "''", "'a'", "'héllo'", "'1'", "'-5'", "'1.5'", "'true'", "total.cur", "ss[0]", "cur", "self.cur")
	case "list":
		return g.pick("xs", "[1, 2]", "[]", "[q]", "self.xs")
	}
	return g.pick("b", "true", "false", "has(self.q)", "has(self.total.cur)", "has(self.total)")
}

const evalFuzzObject = `
contexts:
  - name: Fz
    objects:
      - name: Money
        kind: value_object
        fields:
          - {name: amount, type: integer}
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
          # Named as Money's keys: an absent top-level amount and a
          # missing total.amount give the same "no such key" text.
          - {name: amount, type: integer}
          - {name: cur, type: string}
`

func evalFuzzPayload(r *rand.Rand) map[string]any {
	vals := map[string][]any{
		"q":      {int64(0), int64(1), int64(-1), int64(2), int64(9223372036854775807), int64(-9223372036854775808), int64(3), nil},
		"n":      {int64(0), int64(2), decimaltest.MustParse("0.5"), decimaltest.MustParse("-1.25"), decimaltest.MustParse("1e30"), nil},
		"s":      {"", "a", "héllo", "1", "-5", "1.5", "true", "NaN", nil},
		"b":      {true, false, nil},
		"xs":     {[]any{}, []any{int64(1)}, []any{int64(0), int64(2)}, []any{nil}, nil},
		"ss":     {[]any{}, []any{"a"}, []any{nil, "b"}, nil},
		"total":  {map[string]any{"amount": int64(5), "cur": "EUR"}, map[string]any{"amount": nil}, map[string]any{}, nil},
		"amount": {int64(0), int64(4), nil},
		"cur":    {"EUR", "", nil},
	}
	out := map[string]any{}
	for _, k := range sortedKeysOf(map[string]any{"q": 0, "n": 0, "s": 0, "b": 0, "xs": 0, "ss": 0, "total": 0, "amount": 0, "cur": 0}) {
		if r.IntN(8) == 0 {
			continue // absent
		}
		vs := vals[k]
		v := vs[r.IntN(len(vs))]
		if r.IntN(60) == 0 {
			v = []any{"x", decimaltest.MustParse("2.5"), int64(3), map[string]any{}}[r.IntN(4)] // of the wrong type
		}
		out[k] = model.ClonePayload(v)
	}
	switch r.IntN(30) {
	case 0:
		out["self"] = map[string]any{"q": int64(1)} // self is this, not the payload
	case 1:
		out["self"] = int64(3)
	case 2:
		out["zz"] = []any{decimaltest.MustParse("0.5")} // undeclared: dropped, kept in self
	case 3:
		out["big"] = strings.Repeat("x", model.MaxPayloadBytes) // over the limits
	}
	return out
}

// evalNative is v as a Go caller might hand it over (native) and as the
// same values reach model.Check.Bind (oracle): an int64 as an int64, int,
// int32, uint8 or uint64 (int64 for the oracle unless int), a decimal as
// its nearest float64 on both sides.
func evalNative(r *rand.Rand, v any) (native, oracle any) {
	switch x := v.(type) {
	case int64:
		switch r.IntN(5) {
		case 0:
			return int(x), int(x)
		case 1:
			if x >= math.MinInt32 && x <= math.MaxInt32 {
				return int32(x), x
			}
		case 2:
			if x >= 0 && x <= math.MaxUint8 {
				return uint8(x), x
			}
		case 3:
			if x >= 0 {
				return uint64(x), x
			}
		}
		return x, x
	case decimal.Decimal:
		f := x.Float64()
		return f, f
	case []any:
		n, o := make([]any, len(x)), make([]any, len(x))
		for i, e := range x {
			n[i], o[i] = evalNative(r, e)
		}
		return n, o
	case map[string]any:
		n, o := make(map[string]any, len(x)), make(map[string]any, len(x))
		for _, k := range sortedKeysOf(x) {
			n[k], o[k] = evalNative(r, x[k])
		}
		return n, o
	}
	return v, v
}

// Random expressions over the supported overloads, times random payloads
// with nulls, absent fields and values of the wrong type, as JSON and as Go
// values, with map literals among the expressions: the evaluator
// gives DomainForge's result (pass, fail, or that it erred), or says
// unsupported. The expressions stay far below cel-go's cost limit.
func TestEval_ExpressionFuzzAgreesWithCEL(t *testing.T) {
	t.Parallel()
	rnd := rand.New(rand.NewPCG(54, 2026))
	g := evalExprGen{r: rnd}
	rounds := 6
	if testing.Short() {
		rounds = 2
	}
	compared, unsupported, typeErrors, natives := 0, 0, 0, 0
	results, why, baselines := map[string]int{}, map[string]int{}, map[string]int{}
	for round := range rounds {
		p := projectFrom(t, evalFuzzObject)
		c, o := p.Contexts[0], p.Contexts[0].Objects[1]
		for i := range 150 {
			o.Rules = append(o.Rules, &model.Rule{ID: fmt.Sprintf("R-%d-%d", round, i), Expression: g.of("bool", 4)})
		}
		ev, _ := evalBundle(t, p)
		or := newEvalOracle(t, p)
		vars := model.RuleVars(or.r, c, o)
		for _, rl := range o.Rules {
			chk, iss := or.sc.Compile(vars, rl.Expression)
			if len(iss) > 0 {
				typeErrors++
				continue
			}
			for i := range 12 {
				pl := evalFuzzPayload(rnd)
				in := evalWire(t, pl)
				mp := pl
				if _, big := pl["big"]; !big {
					mp = evalWireModel(t, pl)
				}
				if i%3 == 2 {
					// Go values, not JSON: Go's int kinds and doubles, each
					// side given the values it takes (model.Check.Bind takes
					// int and int64; evalrt takes every int kind as an int).
					nat, orc := evalNative(rnd, mp)
					in, _ = nat.(map[string]any)
					mp, _ = orc.(map[string]any)
					natives++
				}
				got, err := ev.TestRule(rl.ID, in)
				require.NoError(t, err)
				want := model.Evaluate(context.Background(), chk, model.ObjectVars(mp))
				if got.Result == evalrt.ResultUnsupported || want.Limit {
					if got.Error != nil {
						why[got.Error.Message]++
					}
					unsupported++
					continue
				}
				compared++
				results[want.Result]++
				require.Equal(t, want.Result, got.Result, "%s\npayload %v\nDomainForge: %s\nevaluator: %v", rl.Expression, pl, want.Error, got.Error)
			}
		}
		// The same rules through evalRule (checkObject against
		// InstanceRules): unchecked and its missing field agree, so an
		// absent-field error is told from any other identically.
		for range 24 {
			pl := evalFuzzPayload(rnd)
			if _, big := pl["big"]; big {
				continue
			}
			mp := evalWireModel(t, pl)
			got, gerr := ev.CheckObject(c.Name+"."+o.Name, evalWire(t, pl))
			fields, werr := model.CheckInstance(context.Background(), p, or.sc, o, mp)
			var rules []model.InstanceRule
			if werr == nil {
				rules, werr = model.InstanceRules(context.Background(), p, or.sc, c, o, mp, fields.Unconverted)
			}
			require.Equal(t, werr != nil, gerr != nil, "%v: %v / %v", pl, werr, gerr)
			if werr != nil {
				continue
			}
			for i, r := range rules {
				g := got.Rules[i]
				if g.Result == evalrt.ResultUnsupported || r.Limit || r.Result == model.ResultProse {
					continue
				}
				baselines[r.Result]++
				require.Equal(t, r.Result, g.Result, "%s\npayload %v\nDomainForge: %s\nevaluator: %v", o.Rules[i].Expression, pl, r.Error, g.Error)
				require.Equal(t, r.Missing, g.Missing, "%s\npayload %v", o.Rules[i].Expression, pl)
			}
		}
	}
	t.Logf("%d compared %v (%d of Go values), %d unsupported %v, %d expressions that do not type-check", compared, results, natives, unsupported, why, typeErrors)
	assert.Positive(t, natives)
	for _, r := range []string{model.ResultPass, model.ResultFail, model.ResultError} {
		assert.Positive(t, results[r], r)
	}
	assert.Greater(t, compared, unsupported, "most expressions lower")
	t.Logf("evalRule: %v", baselines)
	for _, r := range []string{model.ResultPass, model.ResultFail, model.ResultError, model.ResultUnchecked} {
		assert.Positive(t, baselines[r], "evalRule "+r)
	}
}

// The extensions and comprehensions: the strings, math and lists
// extensions, sum, matches with literal patterns, and every macro, with
// the iteration variable x (or y, k) in their bodies.

var evalFuzzPatterns = []string{"^h", "l+", "(?i)HÉ", "^$", "a|b", "[0-9]+", `\\d`, "(?m)^1$", `\\bx\\b`, "(?i)k", ".", "^.{2,3}$", "\\pL"}

func (g evalExprGen) extInt(d int) string {
	i, s := func() string { return g.of("int", d-1) }, func() string { return g.of("string", d-1) }
	switch g.r.IntN(12) {
	case 0:
		return s() + "." + g.pick("indexOf", "lastIndexOf") + "(" + s() + ")"
	case 1:
		return s() + "." + g.pick("indexOf", "lastIndexOf") + "(" + s() + ", " + i() + ")"
	case 2:
		return "math." + g.pick("least", "greatest") + "(" + i() + ", " + i() + ")"
	case 3:
		return "math." + g.pick("abs", "sign") + "(" + i() + ")"
	case 4:
		return "math." + g.pick("bitAnd", "bitOr", "bitXor", "bitShiftLeft", "bitShiftRight") + "(" + i() + ", " + i() + ")"
	case 5:
		return "math.bitNot(" + i() + ")"
	case 6:
		return g.of("list", d-1) + ".sum()"
	case 7:
		return "math." + g.pick("least", "greatest") + "(" + g.of("list", d-1) + ")"
	case 8:
		return s() + ".split(" + s() + g.pick("", ", "+i()) + ").size()"
	case 9:
		return "math." + g.pick("least", "greatest") + "(" + i() + ", " + i() + ", " + i() + ")"
	case 10:
		return "{'a': " + i() + ", 'b': " + i() + "}.exists_one(k, k " + g.pick("==", "!=") + " " + s() + ") ? 1 : 0"
	}
	return g.of("list", d-1) + ".filter(x, x " + g.pick("<", ">", "==") + " " + i() + ").size()"
}

func (g evalExprGen) extDouble(d int) string {
	x := func() string { return g.of("double", d-1) }
	switch g.r.IntN(5) {
	case 0:
		return "math." + g.pick("ceil", "floor", "round", "trunc", "abs", "sign", "sqrt") + "(" + x() + ")"
	case 1:
		return "math.sqrt(" + g.of(g.pick("int", "uint"), d-1) + ")"
	case 2:
		return "math." + g.pick("least", "greatest") + "(" + x() + ", " + x() + ")"
	case 3:
		return "[" + x() + ", " + x() + "].sum()"
	}
	return "math." + g.pick("least", "greatest") + "([" + x() + ", " + x() + ", " + x() + "])"
}

func (g evalExprGen) extString(d int) string {
	s, i := func() string { return g.of("string", d-1) }, func() string { return g.of("int", d-1) }
	switch g.r.IntN(6) {
	case 0:
		return s() + ".charAt(" + i() + ")"
	case 1:
		return s() + "." + g.pick("lowerAscii", "upperAscii", "trim", "reverse") + "()"
	case 2:
		return s() + ".substring(" + i() + ")"
	case 3:
		return s() + ".substring(" + i() + ", " + i() + ")"
	case 4:
		return "strings.quote(" + s() + ")"
	}
	return s() + ".split(" + s() + ")[" + i() + "]"
}

func (g evalExprGen) extList(d int) string {
	l, i := func() string { return g.of("list", d-1) }, func() string { return g.of("int", d-1) }
	switch g.r.IntN(9) {
	case 0:
		return l() + ".map(x, x " + g.pick("+", "*", "-") + " " + i() + ")"
	case 1:
		return l() + ".map(x, x " + g.pick("<", ">") + " " + i() + ", x)"
	case 2:
		return l() + ".filter(x, x " + g.pick("<", ">=", "!=") + " " + i() + ")"
	case 3:
		return l() + "." + g.pick("sort", "distinct", "reverse") + "()"
	case 4:
		return l() + ".slice(" + i() + ", " + i() + ")"
	case 5:
		return "[" + l() + ", " + l() + "].flatten()"
	case 6:
		return l() + ".sortBy(x, " + g.pick("-x", "x % 3", "x / 2", "0") + ")"
	case 7:
		return "[" + l() + ", [" + l() + "]].flatten(" + g.pick("0", "1", "2", "-1") + ").map(x, size([x]))"
	}
	return l() + ".map(x, " + l() + ".filter(y, y < x).size())"
}

func (g evalExprGen) extBool(d int) string {
	b, l, s := func() string { return g.of("bool", d-1) }, func() string { return g.of("list", d-1) }, func() string { return g.of("string", d-1) }
	switch g.r.IntN(8) {
	case 0:
		return s() + ".matches('" + g.pick(evalFuzzPatterns...) + "')"
	case 1:
		return "math." + g.pick("isNaN", "isInf", "isFinite") + "(" + g.of("double", d-1) + ")"
	case 2:
		return l() + "." + g.pick("hasAll", "hasAny", "hasOnly", "hasExactly") + "(" + l() + ")"
	case 3:
		return l() + "." + g.pick("all", "exists") + "(x, x " + g.pick("<", ">", "==", "!=") + " " + g.of("int", d-1) + " " + g.pick("&&", "||") + " " + b() + ")"
	case 4:
		return l() + ".exists_one(x, " + g.of("int", d-1) + " / x > 0)"
	case 5:
		return "ss." + g.pick("all", "exists") + "(y, y." + g.pick("contains", "startsWith") + "(" + s() + "))"
	case 6:
		return "{'a': " + g.of("int", d-1) + ", 'b': 2}." + g.pick("all", "exists") + "(k, k " + g.pick("==", "<") + " " + s() + ")"
	}
	return "[" + g.of("double", d-1) + ", " + g.of("double", d-1) + "].sort()[0] " + g.pick("<", "==") + " " + g.of("double", d-1)
}
