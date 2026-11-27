package expr

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/model"
)

// shape is a trace as lines: depth, op, text, state (=value, !error,
// -skipped) and * for decided.
func shape(tr *model.Trace) []string {
	var out []string
	for _, n := range tr.Nodes {
		st := "-"
		switch n.State {
		case model.TraceValue:
			b, _ := json.Marshal(*n.Value)
			st = "=" + string(b)
		case model.TraceError:
			st = "!"
		}
		mark := ""
		if n.Decided {
			mark = " *"
		}
		out = append(out, fmt.Sprintf("%d %s %q %s%s", n.Depth, n.Op, n.Text, st, mark))
	}
	return out
}

// assertWellFormed checks the flat list's structure: ids from 1 in
// pre-order, a parent before its children, depth one more than the
// parent's, a decided node's parent decided, spans that index source.
func assertWellFormed(t *testing.T, tr *model.Trace) {
	t.Helper()
	src := []rune(tr.Source)
	for i, n := range tr.Nodes {
		assert.Equal(t, i+1, n.ID)
		require.LessOrEqual(t, n.Start, n.End)
		require.LessOrEqual(t, n.End, len(src))
		if !n.TextCut {
			assert.Equal(t, string(src[n.Start:n.End]), n.Text, "the text is the span")
		}
		if i == 0 {
			assert.Zero(t, n.Parent)
			assert.Zero(t, n.Depth)
			assert.True(t, n.Decided, "the root is decided")
			continue
		}
		require.Less(t, n.Parent, n.ID, "a parent comes first")
		p := tr.Nodes[n.Parent-1]
		assert.Equal(t, p.Depth+1, n.Depth)
		if n.Decided {
			assert.True(t, p.Decided, "a decided node's parent is decided")
		}
		assert.NotEqual(t, model.TraceSkipped, p.State, "a skipped node's inside is not listed")
	}
}

// The why: the deepest decided comparisons with their operands' values,
// else the decided nodes over leaves; errors nearest the leaves; at most
// three, cut to one line.
func TestTrace_Why(t *testing.T) {
	sc := traceScopeT(t)
	cases := map[string][]string{
		"n + 1 == xs.size()": {"n + 1 == xs.size() is false (n + 1 = 3, xs.size() = 2)"},
		"!(n > 5) && -n < 0": {"!(n > 5) is true (n > 5 is false, n = 2)", "-n < 0 is true (-n = -2)"},
		"!(n == 2)":          {"!(n == 2) is false (n == 2 is true, n = 2)"},
		"a || items.all(i, i.qty > 0)": {"a || items.all(i, i.qty > 0) is false (a = false)",
			`items.all(i, i.qty > 0) is false (items = [{"price":"2.5","qty":1},{"price":"5","qty":0}])`},
		// A deciding operand that is no comparison is named too.
		"n > 1 ? a : true":      {"n > 1 ? a : true is false (a = false)", "n > 1 is true (n = 2)"},
		"(n > 1 && a) || n > 5": {"n > 1 && a is false (a = false)", "n > 5 is false (n = 2)"},
		"a || n > 5":            {"a || n > 5 is false (a = false)", "n > 5 is false (n = 2)"},
		// Whitespace is collapsed outside strings only: strings that
		// differ in their spaces (or an NBSP) never read alike, and a line
		// break in a string reads escaped.
		`name + "  " == "é𝄞x "`:             {`name + "  " == "é𝄞x " is false (name + "  " = "é𝄞x  ")`},
		"name + \" \" != \"é𝄞x \"":          {"name + \" \" != \"é𝄞x \" is true (name + \" \" = \"é𝄞x \")"},
		"name != '''é\n𝄞x''' &&\n\t  n > 1": {`name != '''é\n𝄞x''' is true (name = "é𝄞x")`, "n > 1 is true (n = 2)"},
		"n > 0 && n > 1 && n < 3 && n > 0":  {"n > 0 is true (n = 2)", "n > 1 is true (n = 2)", "n < 3 is true (n = 2)"},
		"size(name) == 3 && xs[7] == 1":     {"xs[7] could not be evaluated: CEL: index out of bounds: 7"},
		"total == 7.5":                      {"total == 7.5 is true (total = 7.5)"},
	}
	for src, want := range cases {
		tr, _ := traceRun(t, sc, src, tracePayload)
		require.Empty(t, tr.Omitted, src)
		assert.Equal(t, want, tr.Why, src)
	}
	long := `{"name": "` + strings.Repeat("é", 300) + `"}`
	tr, _ := traceRun(t, sc, `name == "x" || size(name) < 3`, long)
	require.Len(t, tr.Why, 2)
	for _, w := range tr.Why {
		assert.LessOrEqual(t, utf8.RuneCountInString(w), model.MaxTraceWhyText)
		assert.NotContains(t, w, "\n")
	}
}

// The node table: what is listed, folded, skipped and decided. It pins
// cel-go's recording (attribute fusion, macro calls), so an upgrade that
// changes it fails here.
func TestTrace_Nodes(t *testing.T) {
	cases := []struct {
		name, src string
		want      []string
		why       []string
	}{
		{"decimal comparison, && short-circuit", "order.total >= 10.0 && order.items.size() > 0", []string{
			`0 && "order.total >= 10.0 && order.items.size() > 0" =false *`,
			`1 >= "order.total >= 10.0" =false *`,
			`2  "order.total" ="7.5" *`,
			`2 literal "10.0" ="10" *`,
			`1 > "order.items.size() > 0" -`,
		}, []string{"order.total >= 10.0 is false (order.total = 7.5)"}},
		{"a balanced chain of 4", "a && b && c && d", []string{
			`0 && "a && b && c && d" =false *`, `1  "a" =false *`, `1  "b" -`, `1  "c" -`, `1  "d" -`,
		}, []string{"a && b && c && d is false (a = false)"}},
		{"a chain of 5", "b && c && d && a && b", []string{
			`0 && "b && c && d && a && b" =false *`, `1  "b" =true`, `1  "c" =true`, `1  "d" =true`, `1  "a" =false *`, `1  "b" -`,
		}, nil},
		{"a true ||", "a || b || c", []string{
			`0 || "a || b || c" =true *`, `1  "a" =false`, `1  "b" =true *`, `1  "c" -`,
		}, []string{"a || b || c is true (b = true)"}},
		{"a false || is decided by all", "a || n > 5", []string{
			`0 || "a || n > 5" =false *`, `1  "a" =false *`, `1 > "n > 5" =false *`, `2  "n" =2 *`, `2 literal "5" =5 *`,
		}, []string{"a || n > 5 is false (a = false)", "n > 5 is false (n = 2)"}},
		{"?: takes a branch", "b ? n > 1 : xs[9] > 0", []string{
			`0 ?: "b ? n > 1 : xs[9] > 0" =true *`, `1  "b" =true *`, `1 > "n > 1" =true *`, `2  "n" =2 *`, `2 literal "1" =1 *`, `1 > "xs[9] > 0" -`,
		}, nil},
		{"?: whose taken branch cel-go fuses", "(n > 5 ? xs[0] : n) == 2", []string{
			`0 == "(n > 5 ? xs[0] : n) == 2" =true *`, `1 ?: "n > 5 ? xs[0] : n" =2 *`, `2 > "n > 5" =false *`,
			`3  "n" =2 *`, `3 literal "5" =5 *`, `2 [] "xs[0]" -`, `2  "n" =2 *`, `1 literal "2" =2 *`,
		}, nil},
		{"an absorbed error", "xs[5] > 0 && a", []string{
			`0 && "xs[5] > 0 && a" =false *`, `1 > "xs[5] > 0" !`, `2 [] "xs[5]" !`, `1  "a" =false *`,
		}, []string{"xs[5] > 0 && a is false (a = false)"}},
		{"a decided error", "xs[5] > 0 && n > 0", []string{
			`0 && "xs[5] > 0 && n > 0" ! *`, `1 > "xs[5] > 0" ! *`, `2 [] "xs[5]" ! *`, `1 > "n > 0" =true`, `2  "n" =2`, `2 literal "0" =0`,
		}, []string{"xs[5] could not be evaluated: CEL: index out of bounds: 5"}},
		{"a comprehension over a list is one node", "items.all(i, i.qty > 0)", []string{
			`0 all "items.all(i, i.qty > 0)" =false *`, `1  "items" =[{"price":"2.5","qty":1},{"price":"5","qty":0}] *`,
		}, nil},
		{"a comprehension over a map is one node", "m.exists(k, m[k] > 5)", []string{
			`0 exists "m.exists(k, m[k] > 5)" =false *`, `1  "m" ={"a":1,"z":2} *`,
		}, nil},
		{"exists_one, map and filter", "items.exists_one(i, i.qty == 0) && xs.map(x, x * 2).filter(y, y > 2) == [6]", []string{
			`0 && "items.exists_one(i, i.qty == 0) && xs.map(x, x * 2).filter(y, y > 2) == [6]" =true *`,
			`1 exists_one "items.exists_one(i, i.qty == 0)" =true *`,
			`2  "items" =[{"price":"2.5","qty":1},{"price":"5","qty":0}] *`,
			`1 == "xs.map(x, x * 2).filter(y, y > 2) == [6]" =true *`,
			`2 filter "xs.map(x, x * 2).filter(y, y > 2)" =[6] *`,
			`3 map "xs.map(x, x * 2)" =[6,2] *`,
			`4  "xs" =[3,1] *`,
			`2 list "[6]" =[6] *`,
			`3 literal "6" =6 *`,
		}, nil},
		{"ext.Lists' sortBy is one node", "xs.sortBy(x, -x)[0] > 0", []string{
			`0 > "xs.sortBy(x, -x)[0] > 0" =true *`, `1 [] "xs.sortBy(x, -x)[0]" =3 *`,
			`2 sortBy "xs.sortBy(x, -x)" =[3,1] *`, `3  "xs" =[3,1] *`, `1 literal "0" =0 *`,
		}, nil},
		{"a math macro is a call", "math.greatest(n, 2) == 3", []string{
			`0 == "math.greatest(n, 2) == 3" =false *`, `1 math.greatest "math.greatest(n, 2)" =2 *`,
			`2  "n" =2 *`, `2 literal "2" =2 *`, `1 literal "3" =3 *`,
		}, nil},
		{"has", "has(order.when) || total > 10.0", []string{
			`0 || "has(order.when) || total > 10.0" =false *`, `1 has "has(order.when)" =false *`,
			`1 > "total > 10.0" =false *`, `2  "total" ="7.5" *`, `2 literal "10.0" ="10" *`,
		}, []string{"has(order.when) || total > 10.0 is false (has(order.when) = false)", "total > 10.0 is false (total = 7.5)"}},
		{"doubles", "amount * 2.0 > 1.5", []string{
			`0 > "amount * 2.0 > 1.5" =false *`, `1 * "amount * 2.0" =1 *`, `2  "amount" =0.5 *`, `2 literal "2.0" =2 *`, `1 literal "1.5" =1.5 *`,
		}, nil},
		{"timestamps and durations", `when < timestamp("2020-01-01T00:00:00Z") || ttl > duration("2h")`, []string{
			`0 || "when < timestamp(\"2020-01-01T00:00:00Z\") || ttl > duration(\"2h\")" =false *`,
			`1 < "when < timestamp(\"2020-01-01T00:00:00Z\")" =false *`, `2  "when" ="2024-01-02T03:04:05Z" *`,
			`2 timestamp "timestamp(\"2020-01-01T00:00:00Z\")" ="2020-01-01T00:00:00Z" *`, `3 literal "\"2020-01-01T00:00:00Z\"" ="2020-01-01T00:00:00Z" *`,
			`1 > "ttl > duration(\"2h\")" =false *`, `2  "ttl" ="1h30m0s" *`,
			`2 duration "duration(\"2h\")" ="2h0m0s" *`, `3 literal "\"2h\"" ="2h" *`,
		}, []string{`when < timestamp("2020-01-01T00:00:00Z") is false (when = 2024-01-02T03:04:05Z)`, `ttl > duration("2h") is false (ttl = 1h30m0s)`}},
		{"a fused field read and a fused index", "m.a > 0 && xs[1] == 1", []string{
			`0 && "m.a > 0 && xs[1] == 1" =true *`, `1 > "m.a > 0" =true *`, `2  "m.a" =1 *`, `2 literal "0" =0 *`,
			`1 == "xs[1] == 1" =true *`, `2 [] "xs[1]" =1 *`, `2 literal "1" =1 *`,
		}, nil},
		{"an index's computed operand is listed", "xs[n - 2] > 0", []string{
			`0 > "xs[n - 2] > 0" =true *`, `1 [] "xs[n - 2]" =3 *`, `2 - "n - 2" =0 *`, `3  "n" =2 *`, `3 literal "2" =2 *`, `1 literal "0" =0 *`,
		}, nil},
		{"in, lists and objects", `n in [1, 2] && {"k": n}.k == 2`, []string{
			`0 && "n in [1, 2] && {\"k\": n}.k == 2" =true *`, `1 in "n in [1, 2]" =true *`, `2  "n" =2 *`,
			`2 list "[1, 2]" =[1,2] *`, `3 literal "1" =1 *`, `3 literal "2" =2 *`,
			`1 == "{\"k\": n}.k == 2" =true *`, `2  "{\"k\": n}.k" =2 *`, `3 object "{\"k\": n}" ={"k":2} *`,
			`4 literal "\"k\"" ="k" *`, `4  "n" =2 *`, `2 literal "2" =2 *`,
		}, nil},
		{"a bare read", "a", []string{`0  "a" =false *`}, []string{"a is false"}},
	}
	sc := traceScopeT(t)
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tr, _ := traceRun(t, sc, c.src, tracePayload)
			require.Empty(t, tr.Omitted, "the trace agrees with the result")
			assert.Equal(t, c.want, shape(tr))
			if c.why != nil {
				assert.Equal(t, c.why, tr.Why)
			}
			assert.NotEmpty(t, tr.Why, "every trace says why")
			assertWellFormed(t, tr)
		})
	}
}
