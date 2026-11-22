package gen

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/model/modeltest"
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
          - {name: n, type: integer, min: 0, max: 5}
          - {name: d, type: decimal}
          - {name: s, type: string}
          - {name: e, type: string, enum: [a, b]}
          - {name: b, type: boolean}
          - {name: at, type: datetime}
          - {name: xs, type: list integer}
          - {name: items, type: list Item}
          - {name: item, type: Item}
          - {name: tag, type: Tag}
          - {name: other, type: ref Other}
          - {name: status, type: string}
        machines:
          - name: lifecycle
            field: status
            states: [{name: Open, initial: true}, {name: Done, terminal: true}]
            transitions:
              - {from: Open, to: Done, event: Closed, guard: "event.k > n"}
      - name: Item
        kind: value_object
        fields:
          - {name: q, type: integer}
          - {name: price, type: decimal}
      - name: Tag
        kind: value_object
        fields:
          - {name: label, type: string}
          - {name: on, type: boolean}
      - name: Node
        kind: value_object
        fields:
          - {name: next, type: Node}
          - {name: v, type: integer}
      - {name: Other, kind: aggregate, fields: [{name: id, type: uuid, identity: true}]}
      - name: Closed
        kind: event
        fields: [{name: k, type: integer}]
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
		{"has(item.q)", "TRUE"},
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
	assert.Contains(t, m.strs, `"x"`, "string literals join the Strings pool")
	assert.ElementsMatch(t, []string{"label", "on"}, m.used[m.g.tla().byName["Shop.Tag"]], "a whole-object comparison reads every field")
}

// Decimals and doubles translate as scaled integers when decimal_scale is
// set, with a rounding note where the result can be rounded.
func TestTLA_ScaledDecimals(t *testing.T) {
	tr, _ := translator(t, 2)
	for _, tc := range []struct {
		cel, tla string
		rounds   bool
	}{
		{"d > 1.5", "(o.d > 150)", false},
		{"n > 1.5", "((o.n * Scale) > 150)", false},
		{"d * 2.0 == 3.0", "(((o.d * 200) \\div Scale) = 300)", true},
		{"double(n) == d", "((o.n * Scale) = o.d)", false},
		{"int(d) == 1", "(TDiv(o.d, Scale) = 1)", false},
		{"d > 0.001", "(o.d > 0)", true},
		{"item == item", "(o.item = o.item)", false},
		{"items.map(i, i.price).sum() == d", "(SumSeq((LET rs == o.items IN [i_2 \\in DOMAIN rs |-> LET i_3 == rs[i_2] IN i_3.price])) = o.d)", false},
	} {
		res := tr(tc.cel)
		assert.Equal(t, tc.tla, res.text, tc.cel)
		assert.Empty(t, res.reasons, tc.cel)
		assert.Equal(t, tc.rounds, res.rounding, tc.cel)
	}
}

// What does not map becomes an unknown at the nearest boolean, with the
// reason.
func TestTLA_UntranslatedBecomesUnknown(t *testing.T) {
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
		{`"café" == s`, "u_11", whyLiteral},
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
	doc := strings.Replace(tlaDoc, "          - {name: other, type: ref Other}", "          - {name: other, type: ref Other}\n          - {name: node, type: Node}", 1)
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
	// Off by default: a project that does not enable it does not run it.
	q := model.Clone(p)
	q.Gen = nil
	cfgs, err := Resolve(q, nil)
	require.NoError(t, err)
	for _, c := range cfgs {
		assert.Equal(t, c.Target.Name != TargetTLA, c.Enabled, c.Target.Name)
	}
	views, _ := Inspect(q)
	for _, v := range views {
		assert.Equal(t, v.Target.Name != TargetTLA, v.Enabled, v.Target.Name)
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
	out := checkoutTLA(t)
	dir := filepath.Join("testdata", "tla", "checkout")
	if *update {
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
		if *update {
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
	assert.Equal(t, []string{"gen.tla_rounding contexts/ordering/objects/order.yaml:80 (R-001)"}, codes)
}

func TestTLA_Checkout(t *testing.T) {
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
	assert.Equal(t, "object Ordering.Money", at(mach, "D_Ordering_Money ==").Label)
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
	assert.Contains(t, guard, `  (\E ev \in D_Ordering_PaymentReceived : ((ev.amount = self.total))) /\`)
}

// Total: a model with errors still generates, every line traced.
func TestTLA_AwkwardModels(t *testing.T) {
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
	assert.False(t, entryPathOK(js, "gen/schemas/Order.tla"))
}

// The hostile fixture tla:check runs through TLC generates in Go too:
// every line traced, nothing but printable ASCII, no reserved word
// defined.
func TestTLA_HostileFixture(t *testing.T) {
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
	assert.Equal(t, 12, n, "TLC.IF#Next, TLC.Init, TLC.IF's and TLC.Bag's rules: .tla, .cfg, .witness.cfg each")
}

// Output stays linear in the model: many rules, and a guard nested as
// deep as CEL allows, make a module proportional to their size, with no
// expression duplicated per level.
func TestTLA_BombsStayLinear(t *testing.T) {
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
