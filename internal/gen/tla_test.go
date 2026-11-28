package gen

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/goldentest"
	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/model/modeltest"
	"github.com/SandwichLabs/domainforge/internal/tlacheck"
)

const tlaDoc = `
project: {name: TLA, namespace: com.example.tla}
contexts:
  - name: Shop
    objects:
      - name: Thing
        kind: aggregate
        fields:
          - {name: id, type: uuid, identity: true}
          - {name: n, type: integer, min: 0, max: 5, required: true}
          - {name: d, type: decimal, required: true}
          - {name: s, type: string, required: true}
          - {name: e, type: string, enum: [a, b], required: true}
          - {name: b, type: boolean, required: true}
          - {name: at, type: datetime, required: true}
          - {name: xs, type: list integer, required: true}
          - {name: items, type: list Item, required: true}
          - {name: item, type: Item, required: true}
          - {name: tag, type: Tag, required: true}
          - {name: other, type: ref Other, required: true}
          - {name: status, type: string, required: true}
          - {name: opt, type: integer}
        machines:
          - name: lifecycle
            field: status
            states: [{name: Open, initial: true}, {name: Done, terminal: true}]
            transitions:
              - {from: Open, to: Done, event: Closed, guard: "event.k > n"}
      - name: Item
        kind: value_object
        fields:
          - {name: q, type: integer, required: true}
          - {name: price, type: decimal, required: true}
      - name: Tag
        kind: value_object
        fields:
          - {name: label, type: string, required: true}
          - {name: on, type: boolean, required: true}
      - name: Node
        kind: value_object
        fields:
          - {name: next, type: Node, required: true}
          - {name: v, type: integer, required: true}
      - {name: Other, kind: aggregate, fields: [{name: id, type: uuid, identity: true}]}
      - name: Closed
        kind: event
        fields: [{name: k, type: integer, required: true}]
`

// translator returns a function translating a rule of Shop.Thing, with
// decimal_scale scale (-1: off).
func translator(t *testing.T, scale int) (func(string) tlaResult, *tlaModule) {
	t.Helper()
	p := projectFrom(t, tlaDoc)
	g := newGenerator(p)
	g.tla()
	b := tlaBounds{intMin: -2, intMax: 3, strs: 2, listMax: 2, scale: scale, witnesses: true}
	m := g.newTLAModule(b)
	c := p.Contexts[0]
	o := c.Objects[0]
	return func(src string) tlaResult {
		return m.translate(model.RuleVars(g.r, c, o), src, tlaEnv{self: o, selfVar: "o", selfText: "o"})
	}, m
}

// Each construct that maps to TLA+ is translated, with no finding.
func TestTLA_TranslatesTheCleanSubset(t *testing.T) {
	t.Parallel()
	tr, m := translator(t, -1)
	for _, tc := range []struct{ cel, tla string }{
		{"b", "o.b"},
		{"!b", "(~o.b)"},
		{"n > 1 && b", "((o.n > 1) /\\ o.b)"},
		{"n < 1 || n >= 3", "((o.n < 1) \\/ (o.n >= 3))"},
		{"n + 2 * 3 == 7", "((o.n + (2 * 3)) = 7)"},
		{"n - 1 != 2", "((o.n - 1) /= 2)"},
		{"n / 2 == 1", "(TDiv(o.n, 2) = 1)"},
		{"n % 2 == 1", "(TMod(o.n, 2) = 1)"},
		{"-n <= -1", "((-o.n) <= (-1))"},
		{`s == "x"`, `(o.s = "x")`},
		{`e == "a"`, `(o.e = "a")`},
		{`e in ["a", "b"]`, `(o.e \in {"a", "b"})`},
		{"n in xs", "InSeq(o.n, o.xs)"},
		{"size(xs) <= 2", "(Len(o.xs) <= 2)"},
		{"xs.size() == 0", "(Len(o.xs) = 0)"},
		{"xs.all(v, v > 0)", "(\\A v \\in Range(o.xs) : (v > 0))"},
		{"xs.exists(v, v == 1)", "(\\E v_2 \\in Range(o.xs) : (v_2 = 1))"},
		{"xs.exists_one(v, v == 1)", "(LET rs == o.xs IN (Cardinality({i_2 \\in DOMAIN rs : LET v_3 == rs[i_2] IN (v_3 = 1)}) = 1))"},
		{"xs.map(v, v * 2).sum() > 3", "(SumSeq((LET rs_2 == o.xs IN [i_3 \\in DOMAIN rs_2 |-> LET v_4 == rs_2[i_3] IN (v_4 * 2)])) > 3)"},
		{"xs.filter(v, v > 1).size() == 1", "(Len(SelectSeq(o.xs, LAMBDA v_5 : (v_5 > 1))) = 1)"},
		{"items.all(i, i.q > 0)", "(\\A i_4 \\in Range(o.items) : (i_4.q > 0))"},
		{"item.q == 1", "(o.item.q = 1)"},
		{"tag == tag", "(o.tag = o.tag)"},
		{"n > 1 ? b : false", "(IF (o.n > 1) THEN o.b ELSE FALSE)"},
		{"self.n == 1", "(o.n = 1)"},
		{"xs + [1] == [1]", "((o.xs \\o <<1>>) = <<1>>)"},
		{"other == id", "(o.other = o.id)"},
		{"status == 'Open'", `(o.status = "Open")`},
	} {
		res := tr(tc.cel)
		assert.Equal(t, tc.tla, res.text, tc.cel)
		assert.Empty(t, res.reasons, tc.cel)
		assert.Empty(t, res.unknowns, tc.cel)
	}
	assert.Contains(t, m.vals.order, `"x"`, "string literals join the Strings pool")
	assert.ElementsMatch(t, []string{"label", "on"}, m.used[m.g.tla().byName["Shop.Tag"]], "a whole-object comparison reads every field")
}

// Decimals and doubles translate as scaled integers when decimal_scale is
// set, exactly: a result that could be finer than the scale is an
// unknown, decided on the literal's decimal text.
func TestTLA_ScaledDecimals(t *testing.T) {
	t.Parallel()
	tr, _ := translator(t, 2)
	for _, tc := range []struct{ cel, tla, why string }{
		{"d > 1.5", "(o.d > 150)", ""},
		{"n > 1.5", "((o.n * Scale) > 150)", ""},
		{"d * 2.0 == 3.0", "u_1", whyRounding}, // d has no declared scale: explored on the grid only
		{"decimal(n) * 2 == d", "(((o.n * 2) * Scale) = o.d)", ""},
		{"decimal(n) == d", "((o.n * Scale) = o.d)", ""},
		{"int(d) == 1", "(TDiv(o.d, Scale) = 1)", ""},
		{"d > 0.001", "u_2", whyRounding}, // finer than the grid d is explored on
		{"d * d > 1.0", "u_3", whyRounding},
		{"d > 0.1 + 0.2", "(o.d > (10 + 20))", ""}, // decimals: 0.3, exactly
		{"-d < 0.5", "((-o.d) < 50)", ""},
		{"item == item", "(o.item = o.item)", ""},
		{"items.map(i, i.price).sum() == d", "u_4", whyRounding},
	} {
		res := tr(tc.cel)
		assert.Equal(t, tc.tla, res.text, tc.cel)
		if tc.why == "" {
			assert.Empty(t, res.reasons, tc.cel)
		} else {
			assert.Equal(t, []string{tc.why}, res.reasons, tc.cel)
		}
	}
}

// An unknown inside a comprehension would be one boolean for every
// element (under-approximating): the whole comprehension is the unknown,
// at the nearest boolean outside it. The reviewer's repros.
func TestTLA_UnknownsNeverInsideBinders(t *testing.T) {
	t.Parallel()
	tr, _ := translator(t, -1)
	for _, tc := range []struct{ cel, tla string }{
		{`xs.filter(v, string(v).startsWith("1")).size() == 1`, "u_1"},
		{`xs.exists_one(v, string(v).startsWith("1"))`, "u_2"},
		{`xs.all(v, string(v) != "")`, "u_3"},
		{`n > 0 && xs.exists(v, string(v) == "2")`, "((o.n > 0) /\\ u_4)"},
		{`xs.all(v, xs.exists(w, string(w) == string(v)))`, "u_5"},
		{`xs.map(v, v > 0 ? 1 : 0).sum() > 0`, "(SumSeq((LET rs_2 == o.xs IN [i_3 \\in DOMAIN rs_2 |-> LET v_6 == rs_2[i_3] IN (IF (v_6 > 0) THEN 1 ELSE 0)])) > 0)"},
		{`(s.startsWith("a") ? n : 0) > 1`, "u_6"}, // an erring condition errs, whatever the branches
		{`s.startsWith("a") ? b : n > 1`, "u_7"},
		{`n > 1 ? s.startsWith("a") : b`, "(IF (o.n > 1) THEN u_8 ELSE o.b)"}, // a branch may be one
	} {
		res := tr(tc.cel)
		assert.Equal(t, tc.tla, res.text, tc.cel)
		for _, u := range res.unknowns {
			assert.NotContains(t, strings.SplitN(res.text, u, 2)[0], "\\A", "no unknown under a quantifier: %s", tc.cel)
		}
	}
}

// A field that is not required may be left out: reading it is an error
// in CEL (a guard blocks, a rule fails), so the read, and has() of it,
// is an unknown with gen.tla_optional_field; has() of a required field is
// TRUE.
func TestTLA_OptionalFields(t *testing.T) {
	t.Parallel()
	tr, _ := translator(t, -1)
	for _, tc := range []struct{ cel, tla string }{
		{"opt > 1", "u_1"},
		{"has(self.opt)", "u_2"},
		{"has(self.n)", "TRUE"},
		{"has(item.q)", "TRUE"},
		{"n > 1 || opt > 1", "((o.n > 1) \\/ u_3)"},
	} {
		res := tr(tc.cel)
		assert.Equal(t, tc.tla, res.text, tc.cel)
		if tc.tla != "TRUE" {
			assert.Equal(t, []string{whyOptional}, res.reasons, tc.cel)
		}
	}
	p := projectFrom(t, tlaDoc)
	p.Contexts[0].Objects[0].Rules = []*model.Rule{{ID: "R-001", Expression: "opt > 1"}}
	p.Gen = []*model.GenTarget{{Name: TargetTLA, Enabled: new(true)}}
	out := generate(t, p, nil)
	assert.True(t, slices.ContainsFunc(out.Findings, func(f contract.Problem) bool { return f.Code == CodeTLAOptional }))
}

// What does not map becomes an unknown at the nearest boolean, with the
// reason.
func TestTLA_UntranslatedBecomesUnknown(t *testing.T) {
	t.Parallel()
	tr, _ := translator(t, -1)
	for _, tc := range []struct{ cel, tla, why string }{
		{"d > 1.5", "u_1", whyDecimal},
		{`s.startsWith("a")`, "u_2", whyString},
		{`s < "b"`, "u_3", whyString},
		{`size(s) > 1`, "u_4", whyString},
		{`s + "x" == "yx"`, "u_5", whyString},
		{`at > timestamp("2020-01-01T00:00:00Z")`, "u_6", whyTime},
		{"xs[0] == 1", "u_7", whyIndex},
		{"n / n == 1", "u_8", whyDivision},
		{"n / 0 == 1", "u_9", whyDivision},
		{"dyn(n) == 1", "u_10", whyDyn},
		{`"` + strings.Repeat("y", 65) + `" == s`, "u_11", whyLiteral},
		{"item == item", "u_12", whyDecimal},
		{`b && s.contains("x")`, "(o.b /\\ u_13)", whyString},
		{"nope > 1", "u_14", "it does not type-check"},
	} {
		res := tr(tc.cel)
		assert.Equal(t, tc.tla, res.text, tc.cel)
		assert.Equal(t, []string{tc.why}, res.reasons, tc.cel)
		assert.NotEmpty(t, res.unknowns, tc.cel)
	}
	// Past the cap on unknowns, the whole expression is one.
	var parts []string
	for i := range tlaMaxUnknowns + 1 {
		parts = append(parts, `s.contains("`+string(rune('a'+i))+`")`)
	}
	res := tr(strings.Join(parts, " || "))
	assert.Len(t, res.unknowns, 1)
	assert.Equal(t, res.unknowns[0], res.text)
}

// A recursive type has no finite domain: reading into one is unknown.
func TestTLA_RecursiveTypes(t *testing.T) {
	t.Parallel()
	doc := strings.Replace(tlaDoc, "          - {name: other, type: ref Other, required: true}", "          - {name: other, type: ref Other, required: true}\n          - {name: node, type: Node, required: true}", 1)
	p := projectFrom(t, doc)
	g := newGenerator(p)
	g.tla()
	node := g.tla().byName["Shop.Node"]
	assert.True(t, g.recursive[node])
	assert.False(t, g.recursive[g.tla().byName["Shop.Thing"]])
	m := g.newTLAModule(tlaBounds{intMin: -2, intMax: 3, strs: 2, listMax: 2, scale: -1})
	c := p.Contexts[0]
	res := m.translate(model.RuleVars(g.r, c, c.Objects[0]), "node.v == 1", tlaEnv{self: c.Objects[0], selfVar: "o", selfText: "o"})
	assert.Equal(t, []string{whyRecursive}, res.reasons)
}

var tlaIdentRE = regexp.MustCompile(`^[A-Za-z0-9_]*[A-Za-z][A-Za-z0-9_]*$`)

// Every name, however hostile, is a TLA+ identifier that is no keyword or
// standard operator, and names that escape alike are told apart.
func TestTLA_IdentifiersAreSafe(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"Draft": "Draft", "IF": "x_IF", "ENABLED": "x_ENABLED", "WF_vars": "x_WF_vars", "SF_x": "x_SF_x", "Nat": "x_Nat",
		"Seq": "x_Seq", "a-b": "a_b", "123": "x123", "": "x", "café": "caf__", "TLC": "x_TLC", "_": "x_",
	} {
		assert.Equal(t, want, tlaIdent(in), in)
	}
	corpus := append(modeltest.HostileNames(), "IF", "THEN", "LET", "Init", "Next", "vars", "Spec", "TypeOK", "WF_", "SF_", "Len",
		"UNCHANGED", "\\E", "'", "a'", "(*", "*)", "\\*", "====", "----", strings.Repeat("x", 4096))
	n := newTLANames(false, tlaFixed...)
	seen := map[string]bool{}
	for _, h := range corpus {
		id := n.take(h)
		assert.Regexp(t, tlaIdentRE, id, "%q", h)
		assert.False(t, tlaReserved[id], id)
		assert.False(t, strings.HasPrefix(id, "WF_") || strings.HasPrefix(id, "SF_"), id)
		assert.False(t, seen[id], "%q took %s twice", h, id)
		assert.LessOrEqual(t, len(id), 128)
		seen[id] = true
	}
	for _, f := range tlaFixed {
		assert.False(t, seen[f], "a model name took the fixed name %s", f)
	}
	// Module names compare ignoring case (file names on macOS).
	files := newTLANames(true)
	assert.Equal(t, "Shop_Order", files.take("Shop_Order"))
	assert.Equal(t, "shop_order_2", files.take("shop_order"))
	// Strings: printable ASCII with " and \ escaped, nothing else.
	s, ok := tlaString(`a"b\c`)
	assert.True(t, ok)
	assert.Equal(t, `"a\"b\\c"`, s)
	for _, bad := range []string{"a\nb", "café", "\x00", "‮"} {
		_, ok := tlaString(bad)
		assert.False(t, ok, "%q", bad)
	}
	c := tlaComment("a\nb (* c *) é")
	assert.NotContains(t, c, "\n")
	assert.NotContains(t, c, "(*")
	assert.NotContains(t, c, "*)")
	v := newTLAValues()
	assert.Equal(t, `"done"`, v.lit("done"))
	assert.NotEqual(t, v.lit("ca\x01"), v.lit("ca\x02"), "values that escape alike stay apart")
}

// The tla target's settings are checked one by one by gen set, and
// together by Resolve.
func TestTLA_Settings(t *testing.T) {
	t.Parallel()
	tt := TargetNamed(TargetTLA)
	require.NotNil(t, tt)
	assert.False(t, tt.EnabledByDefault())
	for key, bad := range map[string][]string{
		"int_max": {"foo", "1.5", "1001", ""}, "int_min": {"-1001", "x"}, "string_values": {"0", "9"},
		"list_max": {"5", "-1"}, "decimal_scale": {"7", "on", "-1"}, "flows": {"yes"}, "witnesses": {"1"}, "liveness": {"no"},
	} {
		for _, v := range bad {
			assert.NotEmpty(t, tt.Check(key, v), "%s %q", key, v)
		}
	}
	for key, good := range map[string]string{"int_max": "10", "int_min": "-5", "decimal_scale": "off", "list_max": "0", "string_values": "8"} {
		assert.Empty(t, tt.Check(key, good), key)
	}
	p := loadExample(t)
	for _, tc := range []struct {
		set  map[string]string
		want string
	}{
		{map[string]string{"int_min": "5", "int_max": "3"}, "tla setting int_min is 5, above int_max (3)"},
		{map[string]string{"int_min": "-40", "int_max": "40"}, "tla setting int_max is 40, more than 64 above int_min (-40)"},
	} {
		_, err := Resolve(p, map[string]Override{TargetTLA: {Set: tc.set}})
		require.Error(t, err)
		probs := contract.ProblemsOf(err)
		require.Len(t, probs, 1)
		assert.Equal(t, CodeBadConfig, probs[0].Code)
		assert.Contains(t, probs[0].Message, tc.want)
	}
	// Off by default (tla, docs and eval): a project that does not enable it does not run it.
	q := model.Clone(p)
	q.Gen = nil
	cfgs, err := Resolve(q, nil)
	require.NoError(t, err)
	for _, c := range cfgs {
		assert.Equal(t, c.Target.Name != TargetTLA && c.Target.Name != TargetDocs && c.Target.Name != TargetEval, c.Enabled, c.Target.Name)
	}
	views, _ := Inspect(q)
	for _, v := range views {
		assert.Equal(t, v.Target.Name != TargetTLA && v.Target.Name != TargetDocs && v.Target.Name != TargetEval, v.Enabled, v.Target.Name)
	}
	q.Gen = []*model.GenTarget{{Name: TargetTLA, Settings: map[string]string{"int_min": "4"}}}
	views, _ = Inspect(q)
	for _, v := range views {
		if v.Target.Name == TargetTLA {
			assert.Equal(t, "is 4, above int_max (3)", v.Keys[1].Problem)
		}
	}
}

// The checkout example's TLA+ output: its modules, what every action and
// operator says it comes from, the findings, and the trace.
// checkoutTLA generates the checkout example with tla enabled and
// decimal_scale 2, as scripts/tla-check.sh does.
func checkoutTLA(t *testing.T) *Output {
	p := loadExample(t)
	p.Gen = []*model.GenTarget{{Name: TargetTLA, Enabled: new(true), Settings: map[string]string{"decimal_scale": "2"}}}
	return generate(t, p, nil)
}

// The checkout example's TLA+ is a golden (go test ./internal/gen
// -update rewrites it): the reference output, byte for byte.
func TestTLA_CheckoutGolden(t *testing.T) {
	// Not parallel: with -update it rewrites a directory other tests read.
	out := checkoutTLA(t)
	dir := filepath.Join("testdata", "tla", "checkout")
	if goldentest.Update() {
		require.NoError(t, os.RemoveAll(dir))
		require.NoError(t, os.MkdirAll(dir, 0o755))
	}
	n := 0
	for _, f := range out.Files {
		if f.Target != TargetTLA {
			continue
		}
		n++
		path := filepath.Join(dir, filepath.Base(f.Path))
		if goldentest.Update() {
			require.NoError(t, os.WriteFile(path, f.Data, 0o644))
		}
		want, err := os.ReadFile(path)
		require.NoError(t, err, "run go test ./internal/gen -update")
		assert.Equal(t, string(want), string(f.Data), f.Path)
	}
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Len(t, entries, n, "a golden the target no longer writes")
	again := checkoutTLA(t)
	for i := range out.Files {
		assert.Equal(t, string(out.Files[i].Data), string(again.Files[i].Data), "deterministic")
	}
	var codes []string
	for _, f := range out.Findings {
		if strings.HasPrefix(f.Code, "gen.tla") {
			codes = append(codes, f.Code+" "+f.Location)
		}
	}
	// Order.total is required, so the guard and R-002 translate; R-001
	// computes with exact decimals (Money.amount has scale 2), so it does
	// too (issue #59 items 4-5).
	assert.Empty(t, codes)
}

func TestTLA_Checkout(t *testing.T) {
	t.Parallel()
	out := checkoutTLA(t)
	var paths []string
	byPath := map[string]*File{}
	for _, f := range out.Files {
		if f.Target == TargetTLA {
			paths = append(paths, f.Path)
			byPath[f.Path] = f
		}
	}
	assert.Equal(t, []string{
		"gen/tla/Ordering_Order_lifecycle.cfg", "gen/tla/Ordering_Order_lifecycle.tla", "gen/tla/Ordering_Order_lifecycle.witness.cfg",
		"gen/tla/Ordering_Order_rules.cfg", "gen/tla/Ordering_Order_rules.tla", "gen/tla/Ordering_Order_rules.witness.cfg",
		"gen/tla/Ordering_PlaceOrder.cfg", "gen/tla/Ordering_PlaceOrder.tla", "gen/tla/Ordering_PlaceOrder.witness.cfg",
		"gen/tla/Payments_Payment_lifecycle.cfg", "gen/tla/Payments_Payment_lifecycle.tla", "gen/tla/Payments_Payment_lifecycle.witness.cfg",
	}, paths)
	at := func(path, contains string) *Source {
		f := byPath[path]
		require.NotNil(t, f, path)
		for i, l := range strings.Split(string(f.Data), "\n") {
			if strings.HasPrefix(l, contains) {
				_, src, _ := f.Line(i + 1)
				return src
			}
		}
		t.Fatalf("%s has no line starting %q", path, contains)
		return nil
	}
	mach := "gen/tla/Ordering_Order_lifecycle.tla"
	assert.Equal(t, "transition Ordering.Order#lifecycle/Placed:PaymentReceived:Paid", at(mach, "Placed_PaymentReceived_Paid ==").Label)
	assert.Equal(t, "state Ordering.Order#lifecycle/Paid", at(mach, "Reachable_Paid ==").Label)
	assert.Equal(t, "project Checkout", at(mach, `\* Generated by DomainForge`).Label)
	assert.Equal(t, "machine Ordering.Order#lifecycle", at(mach, "---- MODULE Ordering_Order_lifecycle ----").Label)
	assert.Equal(t, "rule R-001", at("gen/tla/Ordering_Order_rules.tla", "R001(o) ==").Label)
	assert.Equal(t, "step Ordering.PlaceOrder/CapturePayment", at("gen/tla/Ordering_PlaceOrder.tla", "Step_CapturePayment ==").Label)
	assert.Equal(t, "state Ordering.Order#lifecycle/Draft", at("gen/tla/Ordering_Order_lifecycle.witness.cfg", "INVARIANT Reachable_Draft").Label)
	// Every action and operator is introduced by its element.
	for path, f := range byPath {
		if !strings.HasSuffix(path, ".tla") {
			continue
		}
		lines := strings.Split(string(f.Data), "\n")
		assert.True(t, strings.HasPrefix(lines[0], `\* Generated by DomainForge`), path)
		assert.Contains(t, string(f.Data), "Bounded check, not a proof", path)
		for i, l := range lines {
			if strings.HasPrefix(l, "Step_") || strings.HasPrefix(l, "Placed_") || strings.HasPrefix(l, "R00") {
				assert.True(t, strings.HasPrefix(lines[i-1], `\* @df `), "%s:%d %s", path, i+1, l)
			}
		}
	}
	guard := strings.Split(string(byPath[mach].Data), "\n")
	assert.Contains(t, guard, `  ((Len(self.lines) > 0)) /\`, "PlaceOrder's guard: an order with no lines stays in Draft")
	// The guards take their event's name from one used-set: Draft's takes
	// ev (it reads no event), PaymentReceived's ev_2.
	assert.Contains(t, guard, `  (\E ev_2 \in D_Ordering_PaymentReceived : ((ev_2.amount = self.total))) /\`, "total is required: the guard translates")
}

// Total: a model with errors still generates, every line traced.
func TestTLA_AwkwardModels(t *testing.T) {
	t.Parallel()
	doc := `
project: {name: Odd, namespace: com.example.odd}
contexts:
  - name: S
    objects:
      - name: IF
        kind: aggregate
        fields:
          - {name: DOMAIN, type: integer}
          - {name: state, type: string, enum: ['a"b', 'c\d', café]}
        machines:
          - name: Next
            field: state
            states: [{name: done}, {name: Init, terminal: true}, {name: CASE}]
            transitions:
              - {from: done, to: Gone, event: Nowhere, guard: "DOMAIN > 1 &&"}
              - {from: Missing, to: Init, event: E}
              - {from: done, to: done}
      - name: E
        kind: event
    flows:
      - name: done
        steps:
          - {command: done, aggregate: IF, event: E, failures: [{when: x, event: Nowhere}]}
          - {command: stuck, aggregate: Ghost, event: E}
          - {command: failed}
      - name: Empty
`
	parsed, err := model.ParseDocument([]byte(doc))
	require.NoError(t, err)
	p := &model.Project{Name: "Odd", Namespace: "com.example.odd"}
	_, err = model.ApplyDocument(p, parsed)
	require.NoError(t, err)
	p.Gen = []*model.GenTarget{{Name: TargetTLA, Settings: map[string]string{"decimal_scale": "1"}}}
	out := generate(t, p, nil)
	n := 0
	for _, f := range out.Files {
		if f.Target != TargetTLA {
			continue
		}
		n++
		for i := 1; i <= f.Lines(); i++ {
			_, src, ok := f.Line(i)
			require.True(t, ok)
			require.NotNil(t, src, "%s:%d", f.Path, i)
		}
		assert.NotContains(t, string(f.Data), "café", f.Path)
	}
	assert.Positive(t, n)
	again := generate(t, p, nil)
	require.Len(t, again.Files, len(out.Files))
	for i := range out.Files {
		assert.Equal(t, string(out.Files[i].Data), string(again.Files[i].Data), "deterministic")
	}
}

// Manifest entries of the tla target are its .tla and .cfg files in a
// directory that could be its output; anything else makes the manifest
// unreadable, as for the other targets.
func TestTLA_ManifestEntries(t *testing.T) {
	t.Parallel()
	tt := TargetNamed(TargetTLA)
	for p, ok := range map[string]bool{
		"gen/tla/X.tla": true, "gen/tla/X.cfg": true, "gen/tla/X.witness.cfg": true, "other/X.tla": true,
		"gen/tla/X.json": false, "gen/tla/.X.tla": false, "contexts/X.tla": false, "X.tla": false, "gen/.hidden/X.tla": false,
		"domainforge.yaml/X.tla": false, "gen/tla/ X.tla": false, "../X.tla": false,
	} {
		assert.Equal(t, ok, entryPathOK(tt, p), p)
	}
	js := TargetNamed(TargetJSONSchema)
	assert.True(t, entryPathOK(js, "gen/schemas/Order.json"))
	assert.True(t, entryPathOK(js, "gen/schemas/Order.yaml"), "the rule from before tla: any path an output file could be")
	assert.False(t, entryPathOK(js, "gen/.schemas/Order.json"))
}

// Whatever output gen set accepts, every file a run writes there reads
// back from the manifest, for a directory target old (jsonschema) and new
// (tla).
func TestManifest_EntriesRoundTripGenSet(t *testing.T) {
	t.Parallel()
	p := loadExample(t)
	p.Gen = []*model.GenTarget{{Name: TargetTLA, Enabled: new(true)}}
	outputs := append(hostileOutputs(), "gen/c:x", "a/b c", "x/\u00e9", "tla", strings.Repeat("d/", 100)+"t", "gen/tla.d", "gen/ a")
	tried := 0
	for _, target := range []string{TargetTLA, TargetJSONSchema} {
		tt := TargetNamed(target)
		for _, v := range outputs {
			if tt.Check(OutputKey, v) != "" {
				continue
			}
			cfgs, err := Resolve(p, map[string]Override{target: {Output: v}})
			if err != nil {
				continue // overlaps another target's output
			}
			out, err := Generate(p, cfgs)
			require.NoError(t, err)
			for _, f := range out.Files {
				if f.Target == target {
					tried++
					assert.True(t, entryPathOK(tt, f.Path), "%s output %q: %s", target, v, f.Path)
				}
			}
		}
	}
	assert.Positive(t, tried)
}

// The hostile fixture tla:check runs through TLC generates in Go too:
// every line traced, nothing but printable ASCII, no reserved word
// defined.
func TestTLA_HostileFixture(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile(filepath.Join("testdata", "tla", "hostile.yaml"))
	require.NoError(t, err)
	p := projectFrom(t, string(data))
	p.Gen = []*model.GenTarget{{Name: TargetTLA, Enabled: new(true), Settings: map[string]string{"decimal_scale": "1"}}}
	out := generate(t, p, nil)
	def := regexp.MustCompile(`^([A-Za-z0-9_]+)(\(.*\))? ==`)
	n := 0
	for _, f := range out.Files {
		if f.Target != TargetTLA {
			continue
		}
		n++
		for i, l := range strings.Split(strings.TrimSuffix(string(f.Data), "\n"), "\n") {
			_, src, ok := f.Line(i + 1)
			require.True(t, ok)
			require.NotNil(t, src, "%s:%d", f.Path, i+1)
			for _, c := range []byte(l) {
				require.True(t, c >= 0x20 && c < 0x7f, "%s:%d %q", f.Path, i+1, l)
			}
			if m := def.FindStringSubmatch(l); m != nil {
				assert.False(t, tlaReserved[m[1]], "%s:%d defines %s", f.Path, i+1, m[1])
			}
		}
	}
	assert.Equal(t, 54, n, "TLC.IF#Next, Many, Two, Trap, Mix, Five, Lots#a, Lots#b and Loose lifecycles, TLC.Init, TLC.Erring, TLC.Twins, TLC.Together, TLC.Collapsing, TLC.IF's, Bag's, Mix's and Vals' rules: .tla, .cfg, .witness.cfg each; Clash, Counted, Shared and Huge refused")
	var refused []string
	for _, f := range out.Findings {
		if f.Code == CodeTLAStateCollision || f.Code == CodeTLAOutOfRange {
			refused = append(refused, f.Message)
		}
	}
	all := strings.Join(refused, "\n")
	assert.Contains(t, all, "OnHold and On_Hold share the status value")
	assert.Contains(t, all, "not text")
	assert.Contains(t, all, "both bound to Shared.status")
	assert.Contains(t, all, "the literal 3000000000, past TLC's integers")
	// The 32-string cap: an enum value is never a literal past it.
	assert.False(t, slices.ContainsFunc(out.Findings, func(f contract.Problem) bool {
		return strings.HasPrefix(f.Code, "gen.tla") && strings.Contains(f.Message, "R-047")
	}), "R-047 translates whole")
	// Thirteen unknowns in one delivery: the whole delivery is one.
	assert.True(t, slices.ContainsFunc(out.Findings, func(f contract.Problem) bool {
		return f.Code == CodeTLAUntranslated && strings.Contains(f.Message, "delivering ELSE to Many takes more than 12 unknown booleans")
	}))
	// Every machine module checks NoTrap beside NoDeadEnd; their comment is
	// optimistic where the module has unknowns (Many's thirteen guards),
	// not where it has none (Trap: n > 3 translates).
	files := map[string]string{}
	for _, f := range out.Files {
		files[f.Path] = string(f.Data)
	}
	const noTrap = "NoTrap == (status \\in Terminal) \\/ ENABLED (Next /\\ status' /= status)"
	for _, mod := range []string{"TLC_Trap_lifecycle", "TLC_Many_lifecycle", "TLC_IF_Next"} {
		assert.Contains(t, files["gen/tla/"+mod+".cfg"], "INVARIANT NoDeadEnd\nINVARIANT NoTrap\n", mod)
	}
	assert.Contains(t, files["gen/tla/TLC_Trap_lifecycle.tla"], noTrap)
	assert.Contains(t, files["gen/tla/TLC_Many_lifecycle.tla"], "a self loop is no way out). (optimistic: this module has unknowns)")
	assert.NotContains(t, files["gen/tla/TLC_Trap_lifecycle.tla"], "(optimistic: this module has unknowns)")
	for _, f := range out.Files {
		if f.Path == "gen/tla/TLC_Init.tla" {
			text := string(f.Data)
			i := strings.Index(text, "Take_Many_ELSE_lifecycle(")
			require.Positive(t, i)
			head := text[i : i+strings.Index(text[i:], "\n")]
			assert.Equal(t, "Take_Many_ELSE_lifecycle(u_29, u_30) ==", head, "one unknown for the whole delivery, and whether it errs")
		}
	}
}

// A module over the cap is not written, and says so.
func TestTLA_TooLargeIsNotWritten(t *testing.T) {
	t.Parallel()
	p := loadExample(t)
	p.Gen = []*model.GenTarget{{Name: TargetTLA, Enabled: new(true)}}
	cfgs, err := Resolve(p, nil)
	require.NoError(t, err)
	g := newGenerator(p)
	g.tlaCap = 100
	var cfg *Config
	for _, c := range cfgs {
		if c.Target.Name == TargetTLA {
			cfg = c
		}
	}
	assert.Empty(t, genTLA(g, cfg))
	assert.True(t, slices.ContainsFunc(g.findings, func(f contract.Problem) bool { return f.Code == CodeTLATooLarge }))
}

// Output stays linear in the model: many rules, and a guard nested as
// deep as CEL allows, make a module proportional to their size, with no
// expression duplicated per level.
func TestTLA_BombsStayLinear(t *testing.T) {
	t.Parallel()
	var rules strings.Builder
	const many = 300
	for i := range many {
		fmt.Fprintf(&rules, "          - {id: R-%03d, expression: \"n > %d && xs.all(v, v < n)\"}\n", 100+i, i%5)
	}
	nested := "v0 > 0"
	for i := 1; i <= 20; i++ {
		nested = fmt.Sprintf("xs.exists_one(v%d, xs.map(w%d, w%d + v%d).sum() > 0 && %s)", i, i, i, i, strings.ReplaceAll(nested, "v0", "v"+strconv.Itoa(i)))
	}
	nested = strings.ReplaceAll(nested, "v0", "1")
	doc := fmt.Sprintf(`
project: {name: Bomb, namespace: com.example.bomb}
contexts:
  - name: B
    objects:
      - name: Thing
        kind: aggregate
        fields:
          - {name: n, type: integer}
          - {name: xs, type: list integer}
          - {name: status, type: string}
        machines:
          - name: lifecycle
            field: status
            states: [{name: A, initial: true}, {name: Z, terminal: true}]
            transitions:
              - {from: A, to: Z, event: E, guard: %q}
        rules:
%s      - {name: E, kind: event}
`, nested, rules.String())
	p := projectFrom(t, doc)
	p.Gen = []*model.GenTarget{{Name: TargetTLA, Enabled: new(true)}}
	out := generate(t, p, nil)
	size := map[string]int{}
	for _, f := range out.Files {
		size[filepath.Base(f.Path)] = len(f.Data)
	}
	assert.Less(t, size["B_Thing_rules.tla"], many*400, "about one line per rule")
	assert.Less(t, size["B_Thing_lifecycle.tla"], 40*len(nested)+8<<10, "the guard once, not once per level")
	for _, f := range out.Findings {
		assert.NotEqual(t, CodeTLAUntranslated, f.Code, f.Message)
	}
}

// A flow of 200 steps delivering one event that 200 transitions take:
// Take and Fire are defined once per object and event, so the module
// grows with steps plus transitions, not their product.
func TestTLA_FlowBombStaysLinear(t *testing.T) {
	t.Parallel()
	const n = 200
	var states, trans, steps strings.Builder
	for i := range n + 1 {
		fmt.Fprintf(&states, "              - {name: S%d%s}\n", i, map[bool]string{true: ", initial: true", false: ""}[i == 0])
	}
	for i := range n {
		fmt.Fprintf(&trans, "              - {from: S%d, to: S%d, event: E, guard: \"k > %d\"}\n", i, i+1, i%7)
		fmt.Fprintf(&steps, "          - {command: C%d, aggregate: Thing, event: E, failures: [{when: no, event: E}]}\n", i)
	}
	doc := fmt.Sprintf(`
project: {name: Bomb, namespace: com.example.bomb}
contexts:
  - name: B
    objects:
      - name: Thing
        kind: aggregate
        fields:
          - {name: k, type: integer, required: true}
          - {name: status, type: string, required: true}
        machines:
          - name: lifecycle
            field: status
            states:
%s            transitions:
%s      - {name: E, kind: event}
    flows:
      - name: Long
        steps:
%s`, states.String(), trans.String(), steps.String())
	p := projectFrom(t, doc)
	p.Gen = []*model.GenTarget{{Name: TargetTLA, Enabled: new(true)}}
	out := generate(t, p, nil)
	var flow *File
	for _, f := range out.Files {
		if f.Path == "gen/tla/B_Long.tla" {
			flow = f
		}
	}
	require.NotNil(t, flow)
	assert.Less(t, flow.Lines(), 20*n, "lines grow with steps plus transitions")
	assert.Equal(t, 1, strings.Count(string(flow.Data), "\nTake_Thing_E_lifecycle =="), "one Take per object and event")
}

// Empty sets are said at generation and refused by an ASSUME (TLC would
// explore nothing and every invariant would hold); bounds come from the
// decimal text, exactly; and the expressions' numeric literals (and their
// neighbours) join Ints.
func TestTLA_DomainsBoundsAndLiterals(t *testing.T) {
	t.Parallel()
	doc := `
project: {name: Dom, namespace: com.example.dom}
contexts:
  - name: D
    objects:
      - name: Thing
        kind: aggregate
        fields:
          - {name: big, type: integer, min: 10, max: 20, required: true}
          - {name: tenth, type: decimal, min: 0.1, max: 0.3, required: true}
          - {name: n, type: integer, required: true}
          - {name: xs, type: list integer, min_length: 3, required: true}
          - {name: status, type: string, required: true}
        machines:
          - name: lifecycle
            field: status
            states: [{name: A}, {name: B, terminal: true}]
            transitions: [{from: A, to: B, event: E, guard: "n > 5 && big > 0 && tenth > 0.1 && size(xs) > 0"}]
        rules:
          - {id: R-001, expression: "n > 5"}
      - {name: E, kind: event}
`
	p := projectFrom(t, doc)
	p.Gen = []*model.GenTarget{{Name: TargetTLA, Enabled: new(true), Settings: map[string]string{"decimal_scale": "1"}}}
	out := generate(t, p, nil)
	var empties []string
	for _, f := range out.Findings {
		if f.Code == CodeTLAEmptyDomain {
			empties = append(empties, f.Message)
		}
	}
	require.Len(t, empties, 3, "%v", empties)
	assert.Contains(t, empties[0]+empties[1]+empties[2], "no initial state")
	assert.Contains(t, empties[0]+empties[1]+empties[2], "field Thing.big")
	assert.Contains(t, empties[0]+empties[1]+empties[2], "field Thing.xs")
	var mach string
	for _, f := range out.Files {
		if f.Path == "gen/tla/D_Thing_lifecycle.tla" {
			mach = string(f.Data)
		}
	}
	assert.Contains(t, mach, "ASSUME Initial /= {}")
	assert.Contains(t, mach, "ASSUME Within(10, 20) /= {}", "each field's set, never the record product")
	assert.Contains(t, mach, "ASSUME Max2(0, 3) <= Min2(ListMax, 4)")
	assert.NotContains(t, mach, "ASSUME D_D_Thing")
	assert.Contains(t, mach, "tenth : Within(1, 3)", "0.1 at scale 1 is 1, not ceil(1.0000000000000002)")
	assert.Contains(t, mach, "Lits == {4, 5, 6}", "5 and its neighbours past int_max")
	assert.Contains(t, mach, "Ints == (IntMin..IntMax) \\cup Lits")
	assert.Contains(t, mach, "(-0.2 to 0.3), explored only on that grid: a finer value (0.05) is never tried", "the header states the decimal range and grid")
}

// Literals join Ints in the units of what they meet, after folding a
// minus; past the cap they are said (a warning, and the header); a part
// that became an unknown adds none.
func TestTLA_LiteralUnits(t *testing.T) {
	t.Parallel()
	tr, m := translator(t, 1)
	for _, x := range []string{"int(d) == 2", "n > 1.5", "n * 2 == 100", "-5 < n", `s.startsWith("a") && n == 77`, `size(s) == 88`} {
		tr(x)
	}
	for _, n := range []int64{2, 20, 1, 15, 50, 100, -5, 77} {
		assert.Contains(t, m.nums, n, "%d", n)
	}
	assert.NotContains(t, m.nums, int64(5), "-5 is the literal")
	assert.NotContains(t, m.nums, int64(88), "an expression that became one unknown adds none")
	for i := range 20 {
		tr(fmt.Sprintf("n == %d", 200+i))
	}
	assert.NotEmpty(t, m.dropped)
	assert.Contains(t, strings.Join(m.notes(), "\n"), "not in Ints")
}

// has() through a chain: TRUE only when every link is required.
func TestTLA_HasThroughChains(t *testing.T) {
	t.Parallel()
	doc := strings.Replace(tlaDoc, "          - {name: opt, type: integer}", "          - {name: opt, type: integer}\n          - {name: oi, type: Item}", 1)
	p := projectFrom(t, doc)
	g := newGenerator(p)
	g.tla()
	m := g.newTLAModule(tlaBounds{intMin: -2, intMax: 3, strs: 2, listMax: 2, scale: 1})
	c := p.Contexts[0]
	o := c.Objects[0]
	for x, want := range map[string]string{
		"has(item.q)": "TRUE", "has(oi.q)": "u", "has(self.oi)": "u", "items.all(i, has(i.q))": "(\\A",
		"xs.all(v, has(oi.q))": "u",
	} {
		res := m.translate(model.RuleVars(g.r, c, o), x, tlaEnv{self: o, selfVar: "o", selfText: "o"})
		assert.True(t, strings.HasPrefix(res.text, want), "%s: %s", x, res.text)
	}
}

// A flow with instances and interruptions (REQ-039, G1): two instances of
// one object have their own variables and operators, a start state is
// Init's, and an interruption delivers to every instance and ends the flow
// interrupted.
func TestTLA_InstancesAndInterruptions(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile(filepath.Join("testdata", "tla", "hostile.yaml"))
	require.NoError(t, err)
	p := projectFrom(t, string(data))
	p.Gen = []*model.GenTarget{{Name: TargetTLA, Enabled: new(true), Settings: map[string]string{"decimal_scale": "1"}}}
	out := generate(t, p, nil)
	var text, wit string
	for _, f := range out.Files {
		switch f.Path {
		case "gen/tla/TLC_Twins.tla":
			text = string(f.Data)
		case "gen/tla/TLC_Twins.witness.cfg":
			wit = string(f.Data)
		}
	}
	require.NotEmpty(t, text)
	for _, want := range []string{
		"VARIABLES pc, Init_lifecycle, b_lifecycle\n",
		"(Init_lifecycle \\in Initial_Init_lifecycle) /\\ (b_lifecycle = \"Z\")",
		"Labels == {\"interrupted~2\", \"second\", \"done\", \"failed\", \"stuck\", \"interrupted\"}",
		"Take_Init_Poke_lifecycle(", "Take_b_Poke_lifecycle(",
		"\\* @df machine TLC.Two#lifecycle (instance b)",
		"\\* @df step TLC.Twins/interrupted (instance Init)",
		"(Fire_Init_Poke_lifecycle(u_1_2, u_2_2) /\\ (pc' = \"second\") /\\ UNCHANGED b_lifecycle)",
		"Interrupt_the_tab_closes ==",
		"(pc \\notin {\"done\", \"failed\", \"stuck\", \"interrupted\"}) /\\",
		// Each instance's unknowns in its own \\E (none shared).
		"((\\E u_1_3 \\in BOOLEAN, u_2_3 \\in BOOLEAN : ((IF Take_Init_Poke_lifecycle(u_1_3, u_2_3) THEN Fire_Init_Poke_lifecycle(u_1_3, u_2_3) ELSE UNCHANGED Init_lifecycle))) /\\ (\\E u_3_3 \\in BOOLEAN, u_4_3 \\in BOOLEAN : ((IF Take_b_Poke_lifecycle(u_3_3, u_4_3)",
		"((pc' = \"interrupted\") /\\ UNCHANGED <<Init_lifecycle, b_lifecycle>>)",
		"Reachable_interrupted == ~(pc = \"interrupted\")",
		"  Interrupt_the_tab_closes \\/\n  Interrupt_the_power_fails_____at_once\n",
	} {
		assert.True(t, strings.Contains(text, want), "TLC_Twins.tla lacks %q", want)
	}
	assert.Contains(t, wit, "INVARIANT Reachable_interrupted")
}

// Hundreds of instances times hundreds of interruptions: generation stays
// bounded (the module is over the size cap and not written, with a
// finding), and finishes.
func TestTLA_InstancesTimesInterruptionsIsBounded(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	b.WriteString("contexts:\n  - name: B\n    objects:\n      - name: A\n        kind: aggregate\n        fields: [{name: status, type: string, required: true}]\n" +
		"        machines:\n          - name: lifecycle\n            field: status\n            states: [{name: X, initial: true}, {name: Y}]\n" +
		"            transitions: [{from: X, to: Y, event: E}, {from: Y, to: X, event: E}]\n      - {name: E, kind: event}\n    flows:\n      - name: F\n        instances:\n")
	for i := range 300 {
		fmt.Fprintf(&b, "          - {name: i%d, aggregate: A}\n", i)
	}
	b.WriteString("        steps:\n          - {command: s, instance: i0, event: E}\n        interruptions:\n")
	for i := range 300 {
		fmt.Fprintf(&b, "          - {when: w%d, event: E}\n", i)
	}
	p := projectFrom(t, b.String())
	p.Gen = []*model.GenTarget{{Name: TargetTLA, Enabled: new(true)}}
	out := generate(t, p, nil)
	for _, f := range out.Files {
		assert.NotEqual(t, "gen/tla/B_F.tla", f.Path, "over the cap: not written")
	}
	assert.True(t, slices.ContainsFunc(out.Findings, func(f contract.Problem) bool { return f.Code == CodeTLATooLarge }))
}

// Effects in TLA+ (docs/generation.md): exact ones update the record in
// the action, from the values before; one that is not TLA+ takes any value
// of its domain; one that may leave its domain bounds the module; a flow
// instance's with: fixes its record in Init; two machines with effects on
// one event take any value. tla:check runs TLC on the fixture.
func TestTLA_EffectsFixture(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile(filepath.Join("testdata", "tla", "effects.yaml"))
	require.NoError(t, err)
	p := projectFrom(t, string(data))
	p.Gen = []*model.GenTarget{{Name: TargetTLA, Enabled: new(true)}}
	out := generate(t, p, nil)
	again := generate(t, p, nil)
	files := map[string]string{}
	for i, f := range out.Files {
		files[f.Path] = string(f.Data)
		assert.Equal(t, string(f.Data), string(again.Files[i].Data), "deterministic")
	}
	counter := files["gen/tla/Fx_Counter_lifecycle.tla"]
	assert.Contains(t, counter, "Transitions change the state and the fields their effects set; other fields keep their first value.")
	assert.Contains(t, counter, `  ((self.count < 3) /\ (status' = "Open") /\ (self' = [self EXCEPT !.count = (self.count + 1), !.seen = TRUE]))`,
		"simultaneous, from the values before, in one action")
	assert.Contains(t, counter, `  (\E ev_3 \in D_Fx_GiveUp, n_tag \in F_Fx_Counter_tag : ((status' = "Gave") /\ (self' = [self EXCEPT !.code = ev_3.code, !.tag = n_tag])))`,
		"an effect that is not TLA+ takes any value of its domain, never a guess")
	assert.Contains(t, counter, "F_Fx_Counter_tag == Strings\n")
	assert.Contains(t, counter, "T_Fx_Counter == [count : Int, seen : BOOLEAN, code : Strings, tag : Strings]\n")
	assert.Contains(t, counter, "TypeOK == (status \\in States) /\\ (self \\in T_Fx_Counter)\n", "TypeOK checks what effects compute by type")
	assert.Contains(t, counter, "InBounds == self \\in D_Fx_Counter\n")
	assert.Contains(t, counter, "violated when reachable (optimistic: effects here take any value) (trustworthy only if InBounds holds)")
	assert.Contains(t, counter, "  (status' = \"Done\") /\\ UNCHANGED self", "a transition without effects leaves the record")
	for _, cfg := range []string{"gen/tla/Fx_Counter_lifecycle.cfg", "gen/tla/Fx_CountToTwo.cfg"} {
		assert.Contains(t, files[cfg], "SPECIFICATION Spec\nCONSTRAINT InBounds\nINVARIANT InBounds\n", cfg)
	}
	assert.Contains(t, files["gen/tla/Fx_Counter_lifecycle.witness.cfg"], "SPECIFICATION Spec\nCONSTRAINT InBounds\nINVARIANT Reachable_")
	assert.NotContains(t, files["gen/tla/Fx_Pair_b.cfg"], "CONSTRAINT", "a literal cannot leave its domain")

	flow := files["gen/tla/Fx_CountToTwo.tla"]
	assert.Contains(t, flow, "Init == (pc = \"First\") /\\ (c_lifecycle \\in Initial_c_lifecycle) /\\ (c \\in D_Fx_Counter) /\\ (c.count = 0) /\\ (c.seen = FALSE)\n")
	assert.Contains(t, flow, "Fire_c_Bump_lifecycle ==\n  ((c_lifecycle = \"Open\") /\\ ((c.count < 3)) /\\ (c_lifecycle' = \"Open\") /\\ (c' = [c EXCEPT !.count = (c.count + 1), !.seen = TRUE]))\n")
	assert.Contains(t, flow, "Take_c_Close_lifecycle ==\n  ((c_lifecycle = \"Open\") /\\ (((c.count = 2) /\\ c.seen)))\n", "the later guard reads what the effects wrote")
	assert.Contains(t, flow, "(Fire_c_Close_lifecycle /\\ (pc' = \"done\") /\\ UNCHANGED c)")

	pair := files["gen/tla/Fx_PairGo.tla"]
	assert.Contains(t, pair, `(Fire_Pair_Go_a /\ Fire_Pair_Go_b /\ (\E n_x \in F_Fx_Pair_x, n_y \in F_Fx_Pair_y : (Pair' = [Pair EXCEPT !.x = n_x, !.y = n_y])) /\ (pc' = "done"))`,
		"two machines with effects on one event: any value, one record update")

	// A sibling machine's effect: in machine a's module the field it sets
	// may change at any step, and the checks are about a's own moves.
	thing := files["gen/tla/Fx_Thing_a.tla"]
	assert.Contains(t, thing, "Havoc_n ==\n  (\\E v_n \\in F_Fx_Thing_n : self' = [self EXCEPT !.n = v_n]) /\\ UNCHANGED status\n")
	assert.Contains(t, thing, "Spec == Init /\\ [][Next]_vars /\\ WF_vars(Move)\n")
	assert.Contains(t, thing, "NoDeadEnd == (status \\in Terminal) \\/ (ENABLED Move)\n")
	assert.Contains(t, thing, "a field another machine of the object sets may change at any step")
	assert.Contains(t, files["gen/tla/Fx_Thing_b.tla"], "Havoc_n ==", "a's Arm sets n, which b's effect writes")
	// Guards collapsed past the cap: an effect reading the event keeps it a
	// formal.
	assert.Contains(t, files["gen/tla/Fx_SpreadOut.tla"], "Fire_Wide_Spread_lifecycle(ev, ")
	assert.Contains(t, files["gen/tla/Fx_SpreadOut.tla"], "(Wide' = [Wide EXCEPT !.n = ev.k])")

	var findings []string
	for _, f := range out.Findings {
		if f.Code == CodeTLABounds || f.Code == CodeTLAUntranslated {
			findings = append(findings, f.Code+" "+f.Location)
		}
	}
	assert.Subset(t, findings, []string{
		"gen.tla_bounds contexts/fx/objects/counter.yaml (Fx.Counter#lifecycle/Open:Bump:Open)",
		"gen.tla_bounds contexts/fx/objects/counter.yaml (Fx.Counter#lifecycle/Open:GiveUp:Gave)",
		"gen.tla_untranslated contexts/fx/objects/counter.yaml (Fx.Counter#lifecycle/Open:GiveUp:Gave)",
		"gen.tla_untranslated contexts/fx/objects/pair.yaml (Fx.Pair)",
	})
}

// An exact decimal expression whose value can pass TLC's integers within
// the bounds refuses the module (gen.tla_out_of_range), predicted from the
// bounds, rather than TLC stopping on an overflow.
func TestTLA_DecimalMagnitudeRefuses(t *testing.T) {
	t.Parallel()
	p := projectFrom(t, `
contexts:
  - name: M
    objects:
      - name: Big
        kind: aggregate
        fields:
          - {name: a, type: decimal, scale: 3, required: true}
          - {name: b, type: decimal, scale: 3, required: true}
        rules:
          - {id: R-001, expression: "a * b * 1000.0 > 1.0"}
          - {id: R-002, expression: "a + b > 1.5"}
`)
	g := newGenerator(p)
	g.tla()
	m := g.newTLAModule(tlaBounds{intMin: -2, intMax: 3, strs: 2, listMax: 2, scale: -1})
	c, o := p.Contexts[0], p.Contexts[0].Objects[0]
	vars := model.RuleVars(g.r, c, o)
	small := m.translate(vars, "a + b > 1.5", tlaEnv{self: o, selfVar: "o", selfText: "o"})
	assert.Empty(t, small.unknowns)
	assert.Empty(t, m.rangeProblem(g.src.object(c, o)), "1.5 at 3 places, 1500, fits")
	big := m.translate(vars, "a * b * 1000.0 > 1.0", tlaEnv{self: o, selfVar: "o", selfText: "o"})
	assert.Empty(t, big.unknowns)
	assert.Contains(t, m.rangeProblem(g.src.object(c, o)), "past TLC's integers", "a * b at 6 places times 1000.0 at 3: up to about 2e12, refused")
}

// A value rescaled to a finer unit (for a comparison, an in, a list or a
// conditional with a finer value) is checked against TLC's integers too:
// past them the module is refused at generation (gen.tla_out_of_range),
// never left for TLC to overflow on.
func TestTLA_RescaleMagnitudeRefuses(t *testing.T) {
	t.Parallel()
	p := projectFrom(t, `
contexts:
  - name: M
    objects:
      - name: Big
        kind: aggregate
        fields:
          - {name: d, type: decimal, scale: 1, required: true}
          - {name: ds, type: list decimal, scale: 1, required: true}
          - {name: b, type: boolean, required: true}
`)
	c, o := p.Contexts[0], p.Contexts[0].Objects[0]
	for _, tc := range []struct {
		src string
		big bool
	}{
		{"d - 30000.0 < 0.0000001", true},
		{"d - 3.0 < 0.0000001", false},
		{"(b ? 30000.0 : 0.0000001) > d", true},
		{"30000.0 in [0.0000001, d]", true},
		{"[30000.0, 0.0000001] == ds", true},
		{"ds == [0.0000001] || ds == [3.0]", false},
	} {
		g := newGenerator(p)
		g.tla()
		m := g.newTLAModule(tlaBounds{intMin: -2, intMax: 3, strs: 2, listMax: 2, scale: 1})
		res := m.translate(model.RuleVars(g.r, c, o), tc.src, tlaEnv{self: o, selfVar: "o", selfText: "o"})
		assert.Empty(t, res.unknowns, tc.src)
		if tc.big {
			assert.Contains(t, m.rangeProblem(g.src.object(c, o)), "past TLC's integers", tc.src)
		} else {
			assert.Empty(t, m.rangeProblem(g.src.object(c, o)), tc.src)
		}
	}
}

// A field whose declared scale is below the module's ranges over its own
// multiples within its bounds: at scale 2 a scale-1 field's values are
// tenths (-0.2 to 0.3 for Ints -2..3), not hundredths that are tenths
// (only 0).
func TestTLA_CoarserScaleRangesOverItsMultiples(t *testing.T) {
	t.Parallel()
	p := projectFrom(t, `
contexts:
  - name: M
    objects:
      - name: T
        kind: aggregate
        fields:
          - {name: d, type: decimal, scale: 1, required: true}
          - {name: b, type: decimal, scale: 1, min: 0.1, max: 0.2, required: true}
          - {name: e, type: decimal, scale: 2, required: true}
`)
	g := newGenerator(p)
	g.tla()
	m := g.newTLAModule(tlaBounds{intMin: -2, intMax: 3, strs: 2, listMax: 2, scale: 2})
	o := p.Contexts[0].Objects[0]
	assert.Equal(t, "{x \\in (Ints \\cup {x * 10 : x \\in IntMin..IntMax}) : x % 10 = 0}", m.fieldDom(o, model.FieldNamed(o, "d")))
	assert.Equal(t, "{x \\in (Within(10, 20) \\cup {x * 10 : x \\in Max2(IntMin, 1)..Min2(IntMax, 2)}) : x % 10 = 0}", m.fieldDom(o, model.FieldNamed(o, "b")))
	assert.Equal(t, "Ints", m.fieldDom(o, model.FieldNamed(o, "e")))
	assert.Empty(t, g.findings, "b's tenths 0.1 and 0.2 are values: no empty domain")
}

// The coarser field's tenths are values the checker explores: d > 0.2
// is reached at d = 0.3, which is neither an integer of hundredths in
// IntMin..IntMax nor a literal's neighbour.
func TestTLA_CoarserScaleIsExplored(t *testing.T) {
	t.Parallel()
	p := projectFrom(t, `
contexts:
  - name: M
    objects:
      - name: T
        kind: aggregate
        fields:
          - {name: d, type: decimal, scale: 1, required: true}
        rules:
          - {id: R-001, expression: "d > 0.2"}
`)
	p.Gen = []*model.GenTarget{{Name: TargetTLA, Enabled: new(true), Settings: map[string]string{"decimal_scale": "2"}}}
	files := rulesFiles(t, p, rulesOpts{})
	var mod, wit string
	for name := range files {
		if strings.HasSuffix(name, ".tla") {
			mod = strings.TrimSuffix(name, ".tla")
		}
		if strings.HasSuffix(name, ".witness.cfg") {
			wit = name
		}
	}
	require.NotEmpty(t, wit, "%v", slices.Collect(maps.Keys(files)))
	res, err := runCheck(t, files, mod, mod+".cfg", "TypeOK")
	require.NoError(t, err)
	assert.Equal(t, tlacheck.Holds, res.Verdict)
	sp, err := tlacheck.Load(mod, reader(files), tlacheck.Limits{})
	require.NoError(t, err)
	cfg, err := tlacheck.ParseConfig(wit, files[wit], tlacheck.Limits{})
	require.NoError(t, err)
	res, err = tlacheck.Check(sp, cfg, tlacheck.Options{})
	require.NoError(t, err)
	assert.Equal(t, tlacheck.Violated, res.Verdict, "the witness is reached: d = 0.3\n%s", files[mod+".tla"])
}
