package gen

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/decimal/decimaltest"
	"github.com/SandwichLabs/domainforge/internal/gen/evalrt"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// The edges the semantics doc names, each through the evaluator and CEL
// on several payloads: overflow at the int and uint limits, division and
// conversion edges, NaN and infinities, mixed numbers past 2^53, string(
// double) formatting, code points, nulls, absent fields, indexes and
// keys. Every one must lower (none unsupported) and agree.
func TestEval_EdgeCasesAgreeWithCEL(t *testing.T) {
	t.Parallel()
	exprs, payloads := evalEdgeExprs(), evalEdgePayloads()
	p := projectFrom(t, evalFuzzObject)
	c, o := p.Contexts[0], p.Contexts[0].Objects[1]
	for i, src := range exprs {
		o.Rules = append(o.Rules, &model.Rule{ID: fmt.Sprintf("E-%d", i), Expression: src})
	}
	ev, _ := evalBundle(t, p)
	or := newEvalOracle(t, p)
	vars := model.RuleVars(or.r, c, o)
	compared := 0
	for i, src := range exprs {
		chk, iss := or.sc.Compile(vars, src)
		require.Empty(t, iss, src)
		for _, pl := range payloads {
			got, err := ev.TestRule(fmt.Sprintf("E-%d", i), evalWire(t, pl))
			require.NoError(t, err)
			require.NotEqual(t, evalrt.ResultUnsupported, got.Result, "%s: %v", src, got.Error)
			want := model.Evaluate(context.Background(), chk, model.ObjectVars(evalWireModel(t, pl)))
			compared++
			assert.Equal(t, want.Result, got.Result, "%s\npayload %v\nDomainForge: %s\nevaluator: %v", src, pl, want.Error, got.Error)
		}
	}
	assert.Equal(t, len(exprs)*len(payloads), compared)
}

// evalEdgeExprs are the edges the semantics doc names.
func evalEdgeExprs() []string {
	return []string{
		"q / -1 == 0", "q % -1 == 0", "-q < 0", "q + 1 > q", "q - 1 < q", "q * 2 != 0", "q * -1 != 0",
		"uint(q) > 0u", "1u - 2u == 0u", "18446744073709551615u + 1u > 0u", "18446744073709551615u * 2u > 0u", "1u / 0u == 0u", "1u % 0u == 0u",
		"q / 0 == 0", "q % 0 == 0", "q % 3 == -1", "q / 2 == -1",
		"int(n) == 0", "uint(n) == 0u", "int(n) < 0", "double(q) == n",
		"n < n", "n == n", "n != n", "n <= 1.0", "n >= -1.0", "(n / 0.0) > 0.0", "(n - n) < 1.0",
		"(n / n) < (n / n)", "(n / n) < total.amount", "total.amount > (n / n)",
		"9007199254740993 > n", "9007199254740993 == dyn(n)", "q > n", "q >= n", "q < n", "q == dyn(n)",
		"string(n) == '1e+06'", "string(n) == '100000'", "string(n) == '1e-05'", "string(n) == '0.0001'", "string(n) == '-0'",
		"string(n) == '+Inf'", "string(n) == 'NaN'", "string(n) == '1.234567e+06'", "string(q) == '-9223372036854775808'",
		"size(s) == 5", "s < 'é'", "s > 'z'", "s + s == s", "s.contains('')", "s.startsWith(s)",
		"int(s) == 1", "uint(s) == 1u", "double(s) > 0.0", "bool(s)", "double(s) == n",
		"s in ['a']", "[s].size() == 1", "q == q", "dyn(q) == null", "b == b", "!b", "b ? true : false", "b || true", "b && false",
		"has(self.total.amount)", "total.amount > 0", "has(self.total)", "self.q > 0", "has(self.q)",
		"xs[0] == 1", "xs[-1] == 1", "xs[q] == 1", "q in xs", "size(xs) == 0", "xs + xs == xs", "xs == [1]", "xs != [1]",
		"{'a': q}['a'] == q", "{'a': 1}[s] == 1", "s in {'a': 1}", "{1: 'x'}[q] == 'x'", "q in {1: 'x'}",
		"dyn(q) == 1u", "dyn(1u) == q", "dyn(q) in [n]", "dyn(n) in [1, 2]", "dyn(q) < n", "dyn(n) < 1", "dyn(s) == q",
		"dyn(q) + 1 == 2", "dyn(n) + 1.0 > 0.0", "dyn(s) + 'x' == 'ax'", "dyn([q]) == [1u]", "dyn([q]) == [n]", "dyn(xs) == dyn([1])",
		"dyn(q) > dyn(s)", "dyn(n) < dyn(n)", "dyn(n / n) < dyn(1.0)", "-dyn(q) < 0", "dyn(total) == dyn(total)",
		"total == total", "[1, 'a'] == [1, 'a']", "[1, 'a'] == [1, 'b']", "{'a': 1} == {'a': dyn(n)}",
		"{'a': 1, 'b': 2}.size() == 2", "size({'a': 1, 'a': 2}) == 1", "null == null", "[null] == [null]",
		"(q > 0 ? s : 'x') == 'a'", "dyn(n) in {1: 'x'}", "dyn(1u) in {1: 'x'}", "dyn(q) in {1u: 'x'}", "dyn({1: 'a'}) == dyn({1u: 'a'})",
		"{1: 'a'} == {1: 'a'}", "dyn({'a': 1}) == dyn({'a': 1u})", "(b ? dyn(q) : dyn(n)) > 0",
		// Comprehensions, the extensions, sum, matches.
		"xs.all(x, x > 0)", "xs.exists(x, 1 / x > 0)", "xs.exists_one(x, x / (x - 1) > 0)", "xs.map(x, 1 / x).size() == 1",
		"xs.filter(x, x > q).size() == 0", "[1, 0, 2].all(x, x > 0)", "{'a': q, 'b': 2}.all(k, k != s)", "xs.map(x, xs.map(x, x)).size() > 0",
		"s.charAt(5) == ''", "s.charAt(q) == 'h'", "s.indexOf('', 9) == 5", "s.indexOf('l', q) >= 0", "s.lastIndexOf('l', 9) == -1",
		"s.lastIndexOf('') == size(s)", "''.lastIndexOf('a') == -1", "s.split(',').size() == 1", "''.split('').size() == 0",
		"s.split('l', 0).size() == 0", "s.split('', 2).size() == 2", "s.substring(q) == s", "s.substring(3, 2) == ''",
		"(' \u00a0x\u0085 ').trim() == 'x'", "('\u200bx').trim() == 'x'", "'ÀB'.lowerAscii() == 'Àb'", "s.reverse() == 'olléh'",
		"strings.quote(s) == '\"a\"'", "math.round(n) == 0.0", "math.round(n * 0.0 - 2.5) == -3.0", "string(math.sign(n * -0.0)) == '0'",
		"math.sign(n) == 1.0", "math.abs(q) > 0", "math.bitShiftLeft(1, q) > 0", "math.bitShiftRight(q, 1) >= 0", "math.sqrt(q) > 1.0",
		"math.least(q, n) == q", "math.least(1, 1.0) == 1", "math.greatest(n, n / n) > 0.0", "math.least(xs) == 1", "math.isNaN(n / n)",
		"[n, n / n].sort()[0] == n", "[n, n / n, n / 2.0].sort()[2] == n / 2.0", "[n * -0.0, n * 0.0].sort().map(x, string(x))[0] == '-0'",
		"[0,1,2,3,4,5,6,7,8,9,10,11,12,13,14,15,16,17,18,19].sortBy(x, x % 2)[0] == 10", "xs.sortBy(x, -x) == xs", "xs.sort() == xs",
		"math.least(dyn([n, 1])) == 1", "xs.sum() == 1", "[n * -0.0].sum() == 0.0",
		"[1, [2]].flatten(0).size() == 2", "[1, [2, [3]]].flatten().size() == 3", "xs.flatten(-1) == xs", "xs.distinct() == xs",
		"[n, n].distinct().size() == 1", "xs.hasAll([1])", "[1].hasExactly([1, 1])", "xs.slice(0, 1) == xs", "xs.slice(1, 0) == xs",
		"s.matches('^h')", "''.matches('')", "'a'.matches('$')", "s.matches('(?i)HÉ')", "'\u212a'.matches('(?i)k')", "s.matches('(')",
		"'a\\nb'.matches('^b')", "'a\\nb'.matches('(?m)^b$')", "s.matches('\\\\bh')",
	}
}

// evalEdgePayloads are the payloads each edge runs on.
func evalEdgePayloads() []map[string]any {
	return []map[string]any{
		{}, {"q": int64(-9223372036854775808)}, {"q": int64(9223372036854775807)}, {"q": int64(-1), "n": decimaltest.MustParse("1e6")},
		{"q": int64(1), "n": int64(100000), "s": "héllo", "xs": []any{int64(1)}, "total": map[string]any{"amount": int64(3)}},
		{"n": decimaltest.MustParse("0.00001")}, {"n": decimaltest.MustParse("0.0001"), "s": "1"}, {"n": int64(1234567), "s": "-0"},
		{"n": decimaltest.MustParse("9007199254740992")}, {"q": int64(9007199254740993), "n": decimaltest.MustParse("9007199254740992")},
		{"n": decimaltest.MustParse("-9.3e18")}, {"n": decimaltest.MustParse("9.2233720368547758e18")}, {"n": decimaltest.MustParse("-0.5")},
		{"q": nil, "n": nil, "s": nil, "b": nil, "xs": nil, "total": nil},
		{"s": "TRUE", "b": true, "xs": []any{nil}, "total": map[string]any{"amount": nil}},
		{"s": "t", "q": int64(2), "xs": []any{int64(0), int64(2)}}, {"s": "1e400", "n": int64(0)}, {"s": " 1"}, {"s": "+1"}, {"s": "a"},
		{"q": int64(-7)}, {"q": int64(0), "n": int64(0)},
	}
}
