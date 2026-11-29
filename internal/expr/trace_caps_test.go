package expr

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
	"cel.dev/cel-go/common/types/traits"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/model"
)

// Spans are built from cel-go's anchors and a CEL token scanner: each
// node's text, for leading parens, global, namespaced and member calls,
// unary operators, ?:, has(), strings holding brackets (quoted, triple,
// raw, bytes, escaped), comments, tabs, several lines and astral
// characters.
func TestTrace_Spans(t *testing.T) {
	cases := map[string][]string{
		"(n + 1) * 2 > 9": {"(n + 1) * 2 > 9", "(n + 1) * 2", "n + 1", "n", "1", "2", "9"},
		"size(name) == 3": {"size(name) == 3", "size(name)", "name", "3"},
		"math.greatest(n, 2) == 2 && math.abs(n) == 2": {"math.greatest(n, 2) == 2 && math.abs(n) == 2",
			"math.greatest(n, 2) == 2", "math.greatest(n, 2)", "n", "2", "2", "math.abs(n) == 2", "math.abs(n)", "n", "2"},
		`name.startsWith("é") && n > 0`:  {`name.startsWith("é") && n > 0`, `name.startsWith("é")`, "name", `"é"`, "n > 0", "n", "0"},
		"!(n > 5) && -n < 0":             {"!(n > 5) && -n < 0", "!(n > 5)", "n > 5", "n", "5", "-n < 0", "-n", "n", "0"},
		"b ? n > 1 : a":                  {"b ? n > 1 : a", "b", "n > 1", "n", "1", "a"},
		"has(order.when) || has(self.n)": {"has(order.when) || has(self.n)", "has(order.when)", "has(self.n)"},
		`size("a(b") == n`:               {`size("a(b") == n`, `size("a(b")`, `"a(b"`, "n"},
		"n > 1 &&\n  n < 9":              {"n > 1 &&\n  n < 9", "n > 1", "n", "1", "n < 9", "n", "9"},
		`name == "é𝄞x" && n > 1`:         {`name == "é𝄞x" && n > 1`, `name == "é𝄞x"`, "name", `"é𝄞x"`, "n > 1", "n", "1"},
		"n > 1 // why (\n && b":          {"n > 1 // why (\n && b", "n > 1", "n", "1", "b"},
		`name != '''a"b(''' && n > 0`:    {`name != '''a"b(''' && n > 0`, `name != '''a"b('''`, "name", `'''a"b('''`, "n > 0", "n", "0"},
		`name != r"\d(" && n > 0`:        {`name != r"\d(" && n > 0`, `name != r"\d("`, "name", `r"\d("`, "n > 0", "n", "0"},
		`size(b"ab(") == 3`:              {`size(b"ab(") == 3`, `size(b"ab(")`, `b"ab("`, "3"},
		`name != "a\"(" && n > 0`:        {`name != "a\"(" && n > 0`, `name != "a\"("`, "name", `"a\"("`, "n > 0", "n", "0"},
		"n\t>\t1":                        {"n\t>\t1", "n", "1"},
		"((n)) > 1":                      {"((n)) > 1", "n", "1"},
		"[1, 2][0] == 1":                 {"[1, 2][0] == 1", "[1, 2][0]", "[1, 2]", "1", "2", "1"},
		"-1.5 < amount":                  {"-1.5 < amount", "-1.5", "amount"},
		"xs.all(x, x > 0) && items.exists(i, i.qty == 0)": {"xs.all(x, x > 0) && items.exists(i, i.qty == 0)",
			"xs.all(x, x > 0)", "xs", "items.exists(i, i.qty == 0)", "items"},
		"order.items[0].qty == 1":   {"order.items[0].qty == 1", "order.items[0].qty", "order.items[0]", "order.items", "1"},
		`{'a': n}['a'] == 2`:        {`{'a': n}['a'] == 2`, `{'a': n}['a']`, `{'a': n}`, `'a'`, "n", "2"},
		"int(amount * 4.0) == 2":    {"int(amount * 4.0) == 2", "int(amount * 4.0)", "amount * 4.0", "amount", "4.0", "2"},
		"self.n == 2":               {"self.n == 2", "self.n", "2"},
		"0x10 > 2u && 1e3 > amount": {"0x10 > 2u && 1e3 > amount", "0x10 > 2u", "0x10", "2u", "1e3 > amount", "1e3", "amount"},
	}
	sc := traceScopeT(t)
	for src, want := range cases {
		t.Run(src, func(t *testing.T) {
			tr, _ := traceRun(t, sc, src, tracePayload)
			require.Empty(t, tr.Omitted)
			var texts []string
			for _, n := range tr.Nodes {
				texts = append(texts, n.Text)
			}
			assert.Equal(t, want, texts)
			assertWellFormed(t, tr)
		})
	}
	// Code points: after an astral character, a span counts it as one.
	tr, _ := traceRun(t, sc, `name == "é𝄞x" && n > 1`, tracePayload)
	assert.Equal(t, 17, tr.Nodes[4].Start, "n > 1 starts at code point 17")
}

// The value writer: payload forms, the fallbacks, null kept, and a value
// over 256 bytes cut and marked.
func TestTrace_Values(t *testing.T) {
	sc := traceScopeT(t)
	value := func(tr *model.Trace, text string) model.TraceNode {
		for _, n := range tr.Nodes {
			if n.Text == text {
				return n
			}
		}
		t.Fatalf("no node %q in %v", text, shape(tr))
		return model.TraceNode{}
	}
	raw := func(n model.TraceNode) string {
		require.NotNil(t, n.Value, n.Text)
		b, err := json.Marshal(*n.Value)
		require.NoError(t, err)
		return string(b)
	}
	tr, _ := traceRun(t, sc, `amount / 0.0 > 1.0 && -amount / 0.0 < 1.0 && math.isNaN(0.0 / 0.0)`, tracePayload)
	assert.Equal(t, `"+Inf"`, raw(value(tr, "amount / 0.0")))
	assert.Equal(t, `"-Inf"`, raw(value(tr, "-amount / 0.0")))
	assert.Equal(t, `"NaN"`, raw(value(tr, "0.0 / 0.0")))
	assert.Equal(t, "+Inf", value(tr, "amount / 0.0").Shown)

	tr, _ = traceRun(t, sc, `size(b"ab") == 2 && type(n) == type(1)`, tracePayload)
	n := value(tr, `b"ab"`)
	assert.Equal(t, "<bytes>", n.Shown)
	rawValue, ok := (*n.Value).(json.RawMessage)
	require.True(t, ok)
	assert.Equal(t, `"<bytes>"`, string(rawValue), "written without HTML escapes")
	assert.True(t, n.Opaque)
	assert.True(t, value(tr, "type(n)").Opaque)

	tr, _ = traceRun(t, sc, `{"k": null}.k == null`, tracePayload)
	b, err := json.Marshal(value(tr, `{"k": null}.k`))
	require.NoError(t, err)
	assert.Contains(t, string(b), `"value":null`, "a null value is kept")

	tr, _ = traceRun(t, sc, `total == 7.50 && name != ""`, tracePayload)
	assert.Equal(t, `"7.5"`, raw(value(tr, "total")))
	assert.Equal(t, "7.5", value(tr, "total").Shown, "a decimal reads as its text")
	assert.Equal(t, `"é𝄞x"`, value(tr, "name").Shown, "a string reads quoted")

	long := `{"name": "` + strings.Repeat("é", 400) + `", "tags": ["` + strings.Repeat("y", 300) + `"]}`
	tr, _ = traceRun(t, sc, `name == "x" || tags == []`, long)
	for _, text := range []string{"name", "tags"} {
		n := value(tr, text)
		assert.True(t, n.ValueCut, text)
		assert.LessOrEqual(t, len(raw(n)), model.MaxSimValue+64, text)
		assert.True(t, utf8.ValidString(n.Shown), "never a split code point")
		assert.Contains(t, n.Shown, "(truncated: over 256 bytes)")
	}
}

// countingList counts the elements a walk takes from it.
type countingList struct {
	traits.Lister
	taken *int
}

func (l countingList) Iterator() traits.Iterator { return countingIter{l.Lister.Iterator(), l.taken} }

type countingIter struct {
	traits.Iterator
	taken *int
}

func (it countingIter) Next() ref.Val { *it.taken++; return it.Iterator.Next() }

// The writer stops at its budget: a 1024-item list gives up at the 256
// bytes, far short of its elements; a map past 1024 keys is not sorted.
func TestTrace_ValueWriterIsBounded(t *testing.T) {
	items := make([]any, 1024)
	for i := range items {
		items[i] = int64(i)
	}
	taken := 0
	l := countingList{types.NewDynamicList(types.DefaultTypeAdapter, items), &taken}
	raw, _, cut, _ := writeValue(l, model.MaxSimValue, nil, nil)
	assert.True(t, cut)
	assert.LessOrEqual(t, taken, model.MaxSimValue, "elements walked")
	assert.Less(t, len(raw), model.MaxSimValue+64)

	big := map[string]any{}
	for i := range maxTraceMapKeys + 1 {
		big[strings.Repeat("k", 1+i%7)+string(rune('a'+i%26))+strings.Repeat("z", i/26)] = int64(i)
	}
	raw, _, cut, _ = writeValue(types.NewStringInterfaceMap(types.DefaultTypeAdapter, big), model.MaxSimValue, nil, nil)
	assert.True(t, cut)
	assert.Contains(t, string(raw), "a map of 1025 keys")
}

// traceBytes is what MaxTraceBytes bounds: the text, values and errors.
func traceBytes(tr *model.Trace) int {
	n := 0
	for _, x := range tr.Nodes {
		n += len(x.Text) + len(x.Error)
		if x.Value != nil {
			b, _ := json.Marshal(*x.Value)
			n += len(b)
		}
	}
	return n
}

// The caps: past 256 nodes the decided ones are kept first; past 32 KiB
// the nodes stop; a long text is cut in the middle.
func TestTrace_Caps(t *testing.T) {
	sc := traceScopeT(t)
	many := strings.TrimSuffix(strings.Repeat("n, ", 300), ", ")
	tr, res := traceRun(t, sc, "size(["+many+"]) > 0 && a", tracePayload)
	require.Equal(t, model.ResultFail, res.Result)
	require.Empty(t, tr.Omitted)
	assert.Equal(t, model.TraceCutNodes, tr.Truncated)
	assert.Len(t, tr.Nodes, model.MaxTraceNodes)
	last := tr.Nodes[len(tr.Nodes)-1]
	assert.Equal(t, "a", last.Text, "the decided a is kept though it comes last")
	assert.True(t, last.Decided)
	assert.Contains(t, tr.Why[0], "is false (a = false)")
	assertWellFormed(t, tr)
	root := tr.Nodes[0]
	assert.True(t, root.TextCut)
	assert.Equal(t, model.MaxTraceText, utf8.RuneCountInString(root.Text))
	assert.Contains(t, root.Text, "…")

	long := `{"name": "` + strings.Repeat("x", 2000) + `"}`
	tr, _ = traceRun(t, sc, strings.TrimSuffix(strings.Repeat("name == name && ", 150), " && "), long)
	require.Empty(t, tr.Omitted)
	assert.Equal(t, model.TraceCutBytes, tr.Truncated)
	assert.LessOrEqual(t, traceBytes(tr), model.MaxTraceBytes)
	assert.NotEmpty(t, tr.Why)
	assertWellFormed(t, tr)
}

// A bomb: an expression of over 1000 nodes at the size limit, on a
// payload near its limit, gives a capped trace with its why.
func TestTrace_Bomb(t *testing.T) {
	sc := traceScopeT(t)
	head, tail := `name != "" && size([`, `n]) > 0`
	src := head + strings.Repeat("name, ", (MaxSize-len(head)-len(tail))/6) + tail
	require.LessOrEqual(t, len(src), MaxSize)
	payload := `{"n": 1, "name": "` + strings.Repeat("x", model.MaxPayloadBytes-200) + `"}`
	tr, res := traceRun(t, sc, src, payload)
	require.Equal(t, model.ResultPass, res.Result)
	require.Empty(t, tr.Omitted)
	assert.NotEmpty(t, tr.Truncated)
	assert.LessOrEqual(t, len(tr.Nodes), model.MaxTraceNodes)
	assert.LessOrEqual(t, traceBytes(tr), model.MaxTraceBytes)
	assert.NotEmpty(t, tr.Why)
	b, err := json.Marshal(tr)
	require.NoError(t, err)
	assert.Less(t, len(b), model.MaxTraceBytes+model.MaxTraceNodes*256+2*MaxSize, "the JSON stays near the cap")
	assertWellFormed(t, tr)
}

// Tracing twice gives the same JSON: map keys sorted, comprehensions over
// a map shown as one node, ids renumbered.
func TestTrace_IsDeterministic(t *testing.T) {
	sc := traceScopeT(t)
	for _, src := range []string{"m.all(k, m[k] > 0) && m != {}", "m.exists_one(k, m[k] == 1) || items.all(i, i.qty > 0)",
		"xs.map(x, x * 2).size() == 2 && m.map(k, k).size() == 2", "self.m.z == 2 && has(self.m.a)"} {
		first, _ := traceRun(t, sc, src, tracePayload)
		require.Empty(t, first.Omitted, src)
		want := traceJSON(t, first)
		for range 50 {
			again, _ := traceRun(t, sc, src, tracePayload)
			require.Equal(t, want, traceJSON(t, again), src)
		}
	}
}

// costs runs src's production program and its trace program on payload,
// and gives each one's actual cost and result.
func costs(t *testing.T, objects map[string][]model.ExprField, vars []model.ExprVar, src string, bound map[string]any) (prod, traced uint64, same bool) {
	t.Helper()
	sc, err := New().NewScope(objects)
	require.NoError(t, err)
	e, issues := sc.Compile(vars, src)
	require.Empty(t, issues)
	c, ok := e.(*compiled)
	require.True(t, ok)
	ctx := context.Background()
	out1, d1, err1 := c.prg.ContextEval(ctx, bound)
	c.trace.once.Do(c.trace.make)
	require.NoError(t, c.trace.err)
	out2, d2, err2 := c.trace.prg.ContextEval(ctx, bound)
	same = (err1 == nil) == (err2 == nil)
	if err1 == nil && err2 == nil {
		same = out1.Equal(out2) == types.True
	}
	return *d1.ActualCost(), *d2.ActualCost(), same
}

// The trace program costs what the production one does, and gives its
// result, on the eval target's T1 corpus (the fixture's rules and cases)
// and the trace table; a trace agrees with every case's result.
func TestTrace_CostAndResultMatchProduction(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "gen", "testdata", "eval", "fixture.yaml"))
	require.NoError(t, err)
	doc, err := model.ParseDocument(data)
	require.NoError(t, err)
	p := &model.Project{Name: "Test", Namespace: "com.example.test"}
	_, err = model.ApplyDocument(p, doc)
	require.NoError(t, err)
	r := model.Resolve(p)
	objects := model.ExprObjects(p, r)
	msc, err := model.NewScope(New(), p, r)
	require.NoError(t, err)
	ctx := context.Background()
	ran := 0
	for _, c := range p.Contexts {
		for _, o := range c.Objects {
			vars := model.RuleVars(r, c, o)
			for _, rl := range o.Rules {
				if rl.Expression == "" {
					continue
				}
				chk, issues := msc.Compile(vars, rl.Expression)
				if len(issues) > 0 {
					continue
				}
				for _, tc := range rl.Tests {
					in := model.ObjectVars(tc.Payload)
					res := model.RunTest(ctx, chk, tc)
					tr := model.TraceResult(ctx, chk, in, res)
					assert.Empty(t, tr.Omitted, "%s %s: %s", rl.ID, tc.Name, rl.Expression)
					bound, err := chk.Bind(in)
					if err != nil {
						continue
					}
					prod, traced, same := costs(t, objects, vars, rl.Expression, bound)
					assert.Equal(t, prod, traced, "%s: %s", rl.ID, rl.Expression)
					assert.True(t, same, "%s: %s", rl.ID, rl.Expression)
					ran++
				}
			}
		}
	}
	assert.Greater(t, ran, 20, "the corpus's cases ran")
}

// The trace's run is bounded as the verdict's: a costly expression errs
// the same way in both, and the trace says so.
func TestTrace_CostLimit(t *testing.T) {
	sc := traceScopeT(t)
	src := "items.all(i, items.all(j, items.all(k, items.all(l, items.all(m, items.all(o, i.qty + j.qty + k.qty + l.qty + m.qty + o.qty >= 0))))))"
	items := strings.TrimSuffix(strings.Repeat(`{"qty": 1}, `, 30), ", ")
	tr, res := traceRun(t, sc, src, `{"items": [`+items+`]}`)
	require.Equal(t, model.ResultError, res.Result)
	require.Empty(t, tr.Omitted)
	assert.Equal(t, model.TraceError, tr.Nodes[0].State)
	assert.Contains(t, tr.Nodes[0].Error, "too costly")
}

// FuzzTrace: any expression that compiles, on any payload that reads,
// traces without a panic, within the caps, agreeing with Evaluate, the
// same twice.
func FuzzTrace(f *testing.F) {
	seeds := []string{"order.total >= 10.0 && order.items.size() > 0", "a && b && c && d", "xs[5] > 0 && a",
		"(n > 5 ? xs[0] : n) == 2", "items.all(i, i.qty > 0)", "m.exists(k, m[k] > 5)", "xs.sortBy(x, -x)[0] > 0",
		"math.greatest(n, 2) == 3", "has(order.when) || total > 10.0", `when < timestamp("2020-01-01T00:00:00Z")`,
		"total * 2.5 == 18.75", "decimals.round(total / 3, 2) == 2.5", "amount / 0.0 > 1.0", `size(b"ab") == 2`,
		`name.matches("^é") && size(name) == 3`, "xs.map(x, x * 2).filter(y, y > 2) == [6]", "items.exists_one(i, i.qty == 0)"}
	for _, s := range seeds {
		f.Add(s, tracePayload)
	}
	f.Add("n > 0", `{"n": 1.5}`)
	f.Add("m.a > 0", `{"m": {"a": null}}`)
	sc := traceScopeT(f)
	rawScope, err := New().NewScope(traceTypes())
	require.NoError(f, err)
	f.Fuzz(func(t *testing.T, src, payload string) {
		if len(src) > MaxSize {
			return
		}
		e, issues := sc.Compile(traceVars(), src)
		if len(issues) > 0 {
			return
		}
		v, err := model.ParsePayload(payload, "payload")
		p, ok := v.(map[string]any)
		if err != nil || !ok {
			return
		}
		ctx := context.Background()
		vars := model.ObjectVars(p)
		res := model.Evaluate(ctx, e, vars)
		a := model.TraceResult(ctx, e, vars, res)
		assert.LessOrEqual(t, len(a.Nodes), model.MaxTraceNodes)
		assert.LessOrEqual(t, traceBytes(a), model.MaxTraceBytes)
		assert.LessOrEqual(t, len(a.Why), model.MaxTraceWhy)
		for _, w := range a.Why {
			assert.LessOrEqual(t, utf8.RuneCountInString(w), model.MaxTraceWhyText)
		}
		if a.Omitted != "" {
			assert.Empty(t, a.Nodes)
			return
		}
		assertWellFormed(t, a)
		// The trace is a function of the evaluation's state: built twice
		// from one run, it is the same. (Two runs can differ where CEL's
		// own values do: an error or a list that depends on a map's order;
		// TestTrace_IsDeterministic covers what a trace controls.)
		bound, err := e.Bind(vars)
		require.NoError(t, err)
		ce, issues := rawScope.Compile(traceVars(), src)
		require.Empty(t, issues)
		cc, ok := ce.(*compiled)
		require.True(t, ok)
		tp := cc.trace
		tp.once.Do(tp.make)
		require.NoError(t, tp.err)
		out, det, err := tp.prg.ContextEval(ctx, bound)
		root := out
		if err != nil {
			root = types.WrapErr(err)
		}
		x, y := buildTrace(tp, det.State(), root), buildTrace(tp, det.State(), root)
		assert.Equal(t, traceJSON(t, x), traceJSON(t, y))
	})
}
