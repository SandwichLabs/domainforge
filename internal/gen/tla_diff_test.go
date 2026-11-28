package gen

import (
	"context"
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/decimal"
	"github.com/SandwichLabs/domainforge/internal/decimal/decimaltest"
	"github.com/SandwichLabs/domainforge/internal/expr"
	"github.com/SandwichLabs/domainforge/internal/goldentest"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// The differential check: each translated construct, and the reviews'
// repros, evaluated by real CEL (internal/expr, the engine validate uses)
// on a fixed sample of values, and written as a TLA+ module of ASSUMEs
// that the translation agrees: R(v) = what CEL says, or, for an expression
// with unknowns, that some value of them gives what CEL says (an unknown
// may only over-approximate), and that the translation can give both
// TRUE and FALSE when CEL does (so a row of unknowns still says
// something). A CEL error counts as FALSE: a rule that errs fails, a
// guard that errs does not fire. task tla:check runs TLC on the module
// (the golden in testdata/tla/differential, rewritten with -update), so
// Go tests stay free of Java.

const diffDoc = `
project: {name: Diff, namespace: com.example.diff}
contexts:
  - name: D
    objects:
      - name: Thing
        kind: aggregate
        fields:
          - {name: n, type: integer, required: true}
          - {name: m, type: integer, required: true}
          - {name: s, type: string, required: true}
          - {name: b, type: boolean, required: true}
          - {name: xs, type: list integer, required: true}
          - {name: d, type: decimal, scale: 1, required: true}
          - {name: u, type: decimal, required: true}
          - {name: opt, type: integer}
          - {name: a, type: Addr, required: true}
          - {name: a2, type: Addr}
          - {name: status, type: string, required: true}
          - {name: us, type: list decimal, required: true}
          - {name: ds, type: list decimal, scale: 1, required: true}
          - {name: ps, type: list Pr, required: true}
        machines:
          - name: lifecycle
            field: status
            states: [{name: open, initial: true}, {name: shut, terminal: true}]
            transitions: [{from: open, to: shut, event: Ev}]
      - name: Addr
        kind: value_object
        fields:
          - {name: city, type: string}
          - {name: geo, type: Geo, required: true}
      - name: Pr
        kind: value_object
        fields: [{name: p, type: decimal, required: true}]
      - name: Geo
        kind: value_object
        fields: [{name: lat, type: integer, required: true}]
      - name: Ev
        kind: event
        fields:
          - {name: k, type: integer, required: true}
          - {name: j, type: integer}
          - {name: at, type: Addr}
`

// diffRow is one expression: a rule of Thing, or a guard of its
// transition on Ev.
type diffRow struct {
	src   string
	guard bool
}

func rules(srcs ...string) []diffRow {
	var out []diffRow
	for _, s := range srcs {
		out = append(out, diffRow{src: s})
	}
	return out
}

func guards(srcs ...string) []diffRow {
	var out []diffRow
	for _, s := range srcs {
		out = append(out, diffRow{src: s, guard: true})
	}
	return out
}

var diffRows = append(append(rules(
	"n > m", "n + m * 2 == 3", "n - m != 1", "n / 2 == m", "n % 2 == 1", "-n < m", "n / 3 == 0",
	"n / -2 == m", "n % -2 == 1", "-5 < n", "n > -1",
	"b && n >= 0", "!b || m < 1", "b ? n > 0 : m > 0", "(n > 0 ? n : m) == 1", "n <= 1.5",
	`s == "a"`, `s in ["a", "b"]`, `s != "c"`,
	"n in xs", "size(xs) == 2", "xs.size() < 2", "xs == [n, m]", "xs + [n] == [m, n]",
	"xs.all(v, v > n)", "xs.exists(v, v == m)", "xs.exists_one(v, v > 0)",
	"xs.map(v, v * 2).sum() == n", "xs.map(v, v > 0, v).sum() > 0", "xs.filter(v, v != n).size() == 1",
	"xs.all(v, xs.exists(w, w >= v))",
	"d > 0.5", "d <= 0.2", "decimal(n) == d", "int(d) == n", "double(n) * 2.0 > d", "int(d) == 2", "double(n) > 1.5",
	"d + 0.1 == 0.3", "d * 3.0 == 0.6", "-d < 0.0",
	// Exact decimals (d has scale 1; u has none, so it is explored only on
	// the grid: arithmetic on it, or a finer literal beside it, is an
	// unknown, never a trusted verdict).
	"0.1 + 0.2 == 0.3", "d * d == 0.04", "d * 2.0 == 0.05", "d * 2.0 > 0.05", "d * 2.0 >= -0.05", "d == 0.25",
	"d + n > 1.5", "n * d <= -0.2", "decimal(n) + d > 1.0", "int(d * 10) == 2", "-d * 2 < 0.0",
	"decimals.round(d, 0) == 1.0", "decimals.round(d, 0, 'half_even') == 0.0", "decimals.round(-d, 0) == -1.0",
	"decimals.round(d * 2.5, 1) == 1.3", "decimals.round(d * 2.5, 1, 'half_even') == 1.2",
	"decimals.divide(d, 2, 1) == 0.1", "decimals.divide(d, 3.0, 2) > 0.06", "decimals.divide(-d, 4, 1, 'half_even') == 0.0",
	"decimals.divide(1, d, 0) > 2.0", "decimals.divide(n, d, 1) == 5.0 || b",
	"d in [0.2, 0.25]", "(b ? d : 0.25) > 0.2", "xs.map(v, d * v).sum() > 0.5", "[d, d * 2].exists(v, v > 0.3)",
	"u > 0.5", "u == 0.25", "u * 2.0 > 0.5", "u + d > 0.5", "decimal(n) == u",
	// uint: sums and products cannot overflow in the bounds; a difference
	// below zero is an error.
	"1u + 2u == 3u", "2u * 2u > 3u", "2u - 3u > 0u", "uint(n) > 0u",
	// An unknown inside a comprehension.
	`xs.filter(v, string(v).startsWith("1")).size() == 1`,
	`xs.exists_one(v, string(v).startsWith("2"))`,
	`xs.all(v, string(v) != "1")`,
	`n > 0 || string(n) == "0"`,
	`xs.map(v, string(v)).size() == size(xs)`,
	// An erring ternary condition errs, whatever its branches.
	"xs[5] > 0 ? n > -5 : m > -5",
	`(string(n).startsWith("1") ? n : m) > 0`,
	// A failing boolean off the spine (a condition, an operand, a list
	// item): it errs as a whole.
	"(opt > 0 || b) == b", "(opt > 0 && b) ? n > 0 : m > 0", "[opt > 0 || b] == [true]",
	"(opt > 0 || b) in [true]", "!((opt > 0 || b) == true)", "(xs[5] > 0 || b) == b",
	// A field that is not required: absent in some values.
	"has(self.opt)", "opt > 0", "n > 0 || opt > 0", "opt > 0 ? n > 0 : m > 0", "!(opt > 0) || b",
	// Embedded objects: optional links, has() through them, whole values.
	"has(a.city)", "has(a.geo)", "has(a.geo.lat)", "has(a2.geo)", "a.geo.lat > 0", "a.geo == a.geo",
	"a == a", "a2.geo.lat > 0", "xs.exists(v, has(a2.geo))", `has(a.city) && a.city == "x"`,
), guards(
	// The guard environment: the event's payload and the machine's state.
	"event.k > n", "has(event.j)", "event.j > 0", `status == "open"`, "event.k > n && has(event.j)",
	"has(event.at.geo)", "event.k == 1 || event.j == 1",
)...), rules(
	// Lists of decimals: us has no declared scale (loose: its elements,
	// a comprehension's variable over it, a map's or filter's result, are
	// unknowns beside anything finer than the grid: CEL can hold 0.25),
	// ds has scale 1 (exact, rescaled to the finer side), ps's p is loose.
	"us.exists(a, a * 2.0 == 0.5)", "us.exists(a, a == 0.25)", "0.25 in us", "ps.map(l, l.p).exists(a, a * 2.0 == 0.5)",
	"us == [0.25]", "[u, 0.25].exists(v, v == 0.25)", "us.filter(a, a > 0.0).exists(a, a == 0.25)", "us + [0.25] == [0.25]",
	"us.exists(a, a > 0.3)", "0.5 in us", "us == [0.2]", "ps.map(l, l.p).exists(a, a == 0.2)",
	"0.25 in ds", "ds == [0.25]", "ds == [0.2]", "[d, 0.25].exists(v, v == 0.25)", "ds.map(v, v * 0.5).exists(w, w == 0.25)",
	"[0.05, 0.1].sum() == 0.15", "ds + [0.25] == [0.2, 0.25]", "(b ? ds : [0.25]) == [0.25]", "ds.map(v, v * 0.5) == [0.25]",
	"[0.05] + ds == [0.05, 0.2]", "d in ds", "decimal(n) in ds",
)...)

// presenceRows are guards that read Thing's optional field opt with a
// presence flag (docs/tla.md, presence of an optional field an
// effect sets): where the flag holds (opt known written, so there) the
// translation is exact for every value of its unknowns (\A u: they are
// unused); where it does not, some value of them gives what CEL gives.
var presenceRows = []string{
	"opt > 0", "has(self.opt)", "n > 0 || opt > 0", "opt > 0 ? n > 0 : m > 0", "!(opt > 0) || b",
	"has(self.opt) && opt == 1", "xs.all(v, v > opt)", "opt > 0 && xs.exists(v, v == opt)", "self.opt + n == 1",
	"!has(self.opt) || opt >= 0",
}

// effectRows are effects of Thing's transition: the field each sets and
// its expression. Each that translates exactly is checked against CEL's
// value on every sample (E(o, ev, st) = the value); one that does not
// takes any value of its domain, which over-approximates whatever CEL
// gives.
var effectRows = []struct{ field, src string }{
	{"n", "n + 1"}, {"n", "m * 2 - n"}, {"n", "n / 2"}, {"n", "-n"}, {"n", "b ? n : m"}, {"n", "size(xs)"},
	{"n", "xs.map(v, v * 2).sum()"}, {"n", "event.k + n"}, {"m", "n % 2"},
	{"d", "double(n)"}, {"d", "n"}, {"d", "d"}, {"d", "d + 0.1"}, {"d", "d * 2"}, {"d", "-d"},
	{"d", "decimals.round(d * 1.5, 1)"}, {"d", "d * 1.5"}, {"d", "decimals.divide(d, n, 1)"}, {"u", "u + 0.1"},
	{"xs", "xs + [n]"}, {"xs", "xs.filter(v, v > 0)"}, {"xs", "[m, n]"}, {"xs", "xs.map(v, v + event.k)"},
	{"s", `b ? "a" : s`}, {"b", "n > m && b"}, {"b", "!b"}, {"b", `status == "open"`},
	{"a", "a"}, {"a", "event.at"},
	// Lists of decimals: exact on the grid, or any value where CEL could
	// hold a finer one (or errs past ds's scale).
	{"ds", "[d, 0.2]"}, {"us", "us + [0.2]"}, {"ds", "ds.filter(v, v > 0.0)"}, {"ds", "[n]"}, {"us", "ds"},
	{"ds", "ds + [0.25]"}, {"ds", "ds.map(v, v * 0.5)"}, {"us", "[0.25]"}, {"ds", "us"},
}

// diffValue writes a value CEL computed as the module writes it.
func diffValue(m *tlaModule, o *model.Object, f *model.Field, v any) string {
	switch x := v.(type) {
	case map[string]any:
		return diffRecord(m, m.target(o, f), x)
	case []any:
		var items []string
		for _, it := range x {
			switch e := it.(type) {
			case decimal.Decimal:
				c, p := e.Parts()
				items = append(items, intLit(c.Mul(c, pow10(m.scale-p)).Int64()))
			default:
				n, _ := it.(int64)
				items = append(items, intLit(n))
			}
		}
		if len(items) == 0 {
			return "<< >>"
		}
		return "<<" + strings.Join(items, ", ") + ">>"
	}
	return strings.TrimPrefix(strings.TrimSuffix(diffRecord(m, o, map[string]any{f.Name: v}), "]"), "["+m.recField(o, f.Name)+" |-> ")
}

// diffInputs are a fixed sample of the domain: every value exact at the
// scale (1), lists of up to 2, optional fields left out at random.
func diffInputs() []map[string]any {
	ints := []int64{-1, 0, 1, 2}
	lists := [][]any{{}, {int64(0)}, {int64(1)}, {int64(1), int64(2)}, {int64(2), int64(-1)}, {int64(12), int64(1)}}
	decs := []float64{0, 0.2, 0.5, 2.9, -0.1, 0.3, -0.5}
	rng := rand.New(rand.NewPCG(1, 2))
	addr := func() map[string]any {
		a := map[string]any{"geo": map[string]any{"lat": ints[rng.IntN(len(ints))]}}
		if rng.IntN(2) == 1 {
			a["city"] = []string{"x", "y"}[rng.IntN(2)]
		}
		return a
	}
	// The lists of decimals draw from their own source, so the other
	// fields' samples stay as they were.
	dl := [][]any{{}, {decimaltest.MustParse("0.2")}, {decimaltest.MustParse("0.5"), decimaltest.MustParse("-0.1")}, {decimaltest.MustParse("2.9")},
		{decimaltest.MustParse("0.2"), decimaltest.MustParse("0.5")}}
	pl := [][]any{{}, {map[string]any{"p": decimaltest.MustParse("0.2")}}, {map[string]any{"p": decimaltest.MustParse("0.5")}, map[string]any{"p": decimaltest.MustParse("-0.1")}}}
	rl := rand.New(rand.NewPCG(3, 4))
	var out []map[string]any
	for range 48 {
		in := map[string]any{
			"n": ints[rng.IntN(len(ints))], "m": ints[rng.IntN(len(ints))],
			"s": []string{"a", "b", "c"}[rng.IntN(3)], "b": rng.IntN(2) == 1,
			"xs": lists[rng.IntN(len(lists))], "d": decs[rng.IntN(len(decs))], "u": decs[rng.IntN(len(decs))], "a": addr(),
			"status": []string{"open", "shut"}[rng.IntN(2)],
			"us":     dl[rl.IntN(len(dl))], "ds": dl[rl.IntN(len(dl))], "ps": pl[rl.IntN(len(pl))],
		}
		if rng.IntN(2) == 1 {
			in["opt"] = ints[rng.IntN(len(ints))]
		}
		if rng.IntN(2) == 1 {
			in["a2"] = addr()
		}
		ev := map[string]any{"k": ints[rng.IntN(len(ints))]}
		if rng.IntN(2) == 1 {
			ev["j"] = ints[rng.IntN(len(ints))]
		}
		if rng.IntN(2) == 1 {
			ev["at"] = addr()
		}
		in["$event"] = ev
		out = append(out, in)
	}
	return out
}

func diffModule(t *testing.T) (rendered, rendered) {
	t.Helper()
	p := projectFrom(t, diffDoc)
	g := newGenerator(p)
	g.tla()
	b := tlaBounds{intMin: -2, intMax: 3, strs: 2, listMax: 2, scale: 1}
	m := g.newTLAModule(b)
	c := p.Contexts[0]
	o := c.Objects[0]
	ev := g.tla().byName["D.Ev"]
	tr := o.Machines[0].Transitions[0]
	sc, err := model.NewScope(expr.New(), p, g.r)
	require.NoError(t, err)
	inputs := diffInputs()
	src := g.src.object(c, o)
	// Each input once, by name: In_k (Thing), Ev_k (its event).
	m.line(src, "")
	for k, in := range inputs {
		m.line(src, fmt.Sprintf("In_%d == %s", k+1, diffRecord(m, o, in)))
		evIn, _ := in["$event"].(map[string]any)
		m.line(src, fmt.Sprintf("Ev_%d == %s", k+1, diffRecord(m, ev, evIn)))
	}
	for i, row := range diffRows {
		vars, env := model.RuleVars(g.r, c, o), tlaEnv{self: o, selfVar: "o", selfText: "o"}
		formals := []string{"o"}
		if row.guard {
			vars = model.GuardVars(g.r, c, o, tr)
			env = tlaEnv{self: o, selfVar: "o", status: map[string]string{"status": "st"}, event: ev, eventText: "ev"}
			formals = append(formals, "ev", "st")
		}
		res := m.translate(vars, row.src, env)
		ck, iss := sc.Compile(vars, row.src)
		require.Empty(t, iss, row.src)
		op := "R" + strconv.Itoa(i+1)
		m.line(src, "")
		m.line(src, "\\* "+tlaComment(row.src))
		m.line(src, op+"("+strings.Join(append(formals, res.unknowns...), ", ")+") == "+res.text)
		seen := map[string]string{}
		for k, in := range inputs {
			vals := model.ObjectVars(withoutEvent(in))
			args := []string{fmt.Sprintf("In_%d", k+1)}
			if row.guard {
				vals[model.VarEvent] = in["$event"]
				status, _ := in["status"].(string)
				st, _ := tlaString(status)
				args = append(args, fmt.Sprintf("Ev_%d", k+1), st)
			}
			got, err := ck.Eval(context.Background(), vals)
			want := "TRUE"
			if err != nil || !got {
				want = "FALSE" // an error fails a rule and stops a guard
			}
			call := op + "(" + strings.Join(append(args, res.unknowns...), ", ") + ")"
			m.line(src, "ASSUME "+quant(unknownBinds(res.unknowns), "("+call+" = "+want+")"))
			seen[want] = strings.Join(args, ", ")
		}
		// Both outcomes CEL gives are ones the translation can give: a
		// row is never decided by its unknowns alone.
		if len(res.unknowns) > 0 && len(seen) == 2 {
			for _, want := range []string{"TRUE", "FALSE"} {
				call := op + "(" + strings.Join(append([]string{seen[want]}, res.unknowns...), ", ") + ")"
				m.line(src, "ASSUME "+quant(unknownBinds(res.unknowns), "("+call+" = "+want+")"))
			}
		}
	}
	diffPresence(t, m, sc, src, c, o, ev, tr, inputs)
	for i, row := range effectRows {
		f := model.FieldNamed(o, row.field)
		vars := model.GuardVars(g.r, c, o, tr)
		env := tlaEnv{self: o, selfVar: "o", status: map[string]string{"status": "st"}, event: ev, eventText: "ev"}
		res := m.translateValue(vars, row.src, env, o, f)
		eff, iss := model.CompileEffect(sc, g.r, c, o, tr, f, row.src)
		require.Empty(t, iss, row.src)
		m.line(src, "")
		m.line(src, "\\* effect on "+row.field+": "+tlaComment(row.src))
		if res.text == "" {
			m.line(src, "\\* not exactly TLA+: the field takes any value of its domain")
			continue
		}
		op := "E" + strconv.Itoa(i+1)
		m.line(src, op+"(o, ev, st) == "+res.text)
		for k, in := range inputs {
			vals := model.ObjectVars(withoutEvent(in))
			vals[model.VarEvent] = in["$event"]
			bound, err := eff.Bind(vals)
			require.NoError(t, err)
			got, err := eff.Eval(context.Background(), bound)
			if err != nil {
				continue // the event is blocked; an exact translation reads nothing that errs but these
			}
			status, _ := in["status"].(string)
			st, _ := tlaString(status)
			m.line(src, fmt.Sprintf("ASSUME %s(In_%d, Ev_%d, %s) = %s", op, k+1, k+1, st, diffValue(m, o, f, got)))
		}
	}
	m.line(src, "")
	m.line(src, "VARIABLE x_v")
	m.line(src, "vars == x_v")
	m.line(src, "Init == x_v = 0")
	m.line(src, "Next == UNCHANGED x_v")
	m.line(src, "Spec == Init /\\ [][Next]_vars")
	mod := m.render("Differential", src)
	return mod, g.tlaCfg(b, src, nil, m.notes(), false, false)
}

// diffPresence writes the presence rows (presenceRows): each input again
// with opt's flag, written when opt is there.
func diffPresence(t *testing.T, m *tlaModule, sc *model.Scope, src *Source, c *model.Context, o, ev *model.Object, tr *model.Transition, inputs []map[string]any) {
	t.Helper()
	g := m.g
	m.line(src, "")
	for k, in := range inputs {
		rec := diffRecord(m, o, in)
		_, has := in["opt"]
		flag := map[bool]string{true: "TRUE", false: "FALSE"}[has]
		if rec == `[x_none |-> "?"]` {
			rec = "[has_opt |-> " + flag + "]"
		} else {
			rec = strings.TrimSuffix(rec, "]") + ", has_opt |-> " + flag + "]"
		}
		m.line(src, fmt.Sprintf("InP_%d == %s", k+1, rec))
	}
	for i, row := range presenceRows {
		vars := model.GuardVars(g.r, c, o, tr)
		env := tlaEnv{self: o, selfVar: "o", status: map[string]string{"status": "st"}, event: ev, eventText: "ev",
			present: func(name string) string {
				if name == "opt" {
					return "o.has_opt"
				}
				return ""
			}}
		res := m.translate(vars, row, env)
		require.NotEmpty(t, res.presenceOnly(), "%s: every unknown stands for opt's read", row)
		ck, iss := sc.Compile(vars, row)
		require.Empty(t, iss, row)
		op := "P" + strconv.Itoa(i+1)
		m.line(src, "")
		m.line(src, "\\* with opt's presence flag: "+tlaComment(row))
		m.line(src, op+"("+strings.Join(append([]string{"o", "ev", "st"}, res.unknowns...), ", ")+") == "+res.text)
		for k, in := range inputs {
			vals := model.ObjectVars(withoutEvent(in))
			vals[model.VarEvent] = in["$event"]
			got, err := ck.Eval(context.Background(), vals)
			want := "TRUE"
			if err != nil || !got {
				want = "FALSE"
			}
			status, _ := in["status"].(string)
			st, _ := tlaString(status)
			call := op + "(" + strings.Join(append([]string{fmt.Sprintf("InP_%d, Ev_%d, %s", k+1, k+1, st)}, res.unknowns...), ", ") + ")"
			q := "\\E "
			if _, has := in["opt"]; has {
				q = "\\A " // known written: exact, whatever the unknowns
			}
			m.line(src, "ASSUME "+"("+q+strings.Join(unknownBinds(res.unknowns), ", ")+" : ("+call+" = "+want+"))")
		}
	}
}

func withoutEvent(in map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range in {
		if k != "$event" {
			out[k] = v
		}
	}
	return out
}

// diffRecord writes a payload as the module's record of it: the fields
// it has (an absent one is never read by a translation).
func diffRecord(m *tlaModule, o *model.Object, in map[string]any) string {
	var parts []string
	for _, f := range o.Fields {
		x, ok := in[f.Name]
		if !ok {
			continue
		}
		var v string
		switch x := x.(type) {
		case int64:
			v = intLit(x)
		case bool:
			v = map[bool]string{true: "TRUE", false: "FALSE"}[x]
		case string:
			v, _ = tlaString(x)
		case float64:
			n, _, why := m.scaleLiteral(x)
			if why != "" {
				panic(fmt.Sprintf("%v is not exact at the scale", x))
			}
			v = intLit(n)
		case decimal.Decimal:
			c, p := x.Parts()
			if p > m.scale {
				panic(fmt.Sprintf("%v is not exact at the scale", x))
			}
			v = intLit(c.Mul(c, pow10(m.scale-p)).Int64())
		case []any:
			var items []string
			for _, it := range x {
				switch e := it.(type) {
				case decimal.Decimal:
					c, p := e.Parts()
					if p > m.scale {
						panic(fmt.Sprintf("%v is not exact at the scale", e))
					}
					items = append(items, intLit(c.Mul(c, pow10(m.scale-p)).Int64()))
				case map[string]any:
					items = append(items, diffRecord(m, m.target(o, f), e))
				default:
					n, _ := it.(int64)
					items = append(items, intLit(n))
				}
			}
			v = "<<" + strings.Join(items, ", ") + ">>"
			if len(items) == 0 {
				v = "<< >>"
			}
		case map[string]any:
			v = diffRecord(m, m.target(o, f), x)
		}
		parts = append(parts, m.recField(o, f.Name)+" |-> "+v)
	}
	if len(parts) == 0 {
		return `[x_none |-> "?"]`
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

func TestTLA_DifferentialGolden(t *testing.T) {
	// Not parallel: with -update it rewrites a directory other tests read.
	mod, cfg := diffModule(t)
	dir := filepath.Join("testdata", "tla", "differential")
	files := map[string][]byte{"Differential.tla": mod.data, "Differential.cfg": cfg.data}
	for name, data := range files {
		goldentest.File(t, filepath.Join(dir, name), string(data), "go test ./internal/gen -update (task tla:check runs it)")
	}
	// The repository's blob cap is 512 KiB (scripts/check-blobs.sh warns at
	// 80 %). The module was 385,815 bytes (74 %) in cleanup pass 3, up from
	// 177,104 two days before: fail with the remedy while a construct still
	// fits, not at the cap.
	assert.Less(t, len(mod.data), 448<<10, "Differential.tla nears the 512 KiB blob cap: split the differential module by area (rules, flows, decimals), each its own golden that TestTLA_DifferentialGolden iterates, before adding a construct")
}

// A list of decimals with no declared scale is explored on the grid only,
// so a comprehension's variable over it, an in, an equality with it, and
// a map's or filter's result, beside anything finer than the grid, are
// unknowns, never a trusted verdict: CEL can hold an element off the
// grid (us = [0.25]) the module never explores, and there the verdict
// differs from every on-grid one.
func TestTLA_LooseListsNeverTrusted(t *testing.T) {
	t.Parallel()
	p := projectFrom(t, diffDoc)
	g := newGenerator(p)
	g.tla()
	m := g.newTLAModule(tlaBounds{intMin: -2, intMax: 3, strs: 2, listMax: 2, scale: 1})
	c, o := p.Contexts[0], p.Contexts[0].Objects[0]
	vars := model.RuleVars(g.r, c, o)
	sc, err := model.NewScope(expr.New(), p, g.r)
	require.NoError(t, err)
	off := map[string]any{"us": []any{decimaltest.MustParse("0.25")}, "ps": []any{map[string]any{"p": decimaltest.MustParse("0.25")}},
		"u": decimaltest.MustParse("0.25")}
	for _, src := range []string{
		"us.exists(a, a * 2.0 == 0.5)", "us.exists(a, a == 0.25)", "0.25 in us", "ps.map(l, l.p).exists(a, a * 2.0 == 0.5)",
		"us == [0.25]", "[u, 0.25].exists(v, v == 0.25)", "us.filter(a, a > 0.0).exists(a, a == 0.25)", "us + [0.25] == [0.25, 0.25]",
		"ps.map(l, l.p).filter(a, a > 0.0) == [0.25]", "us.map(a, a).exists(a, a == 0.25)", "0.25 in ps.map(l, l.p)",
	} {
		res := m.translate(vars, src, tlaEnv{self: o, selfVar: "o", selfText: "o"})
		assert.NotEmpty(t, res.unknowns, "%s: %s", src, res.text)
		assert.Contains(t, res.reasons, whyRounding, src)
		ck, iss := sc.Compile(vars, src)
		require.Empty(t, iss, src)
		got, err := ck.Eval(context.Background(), off)
		require.NoError(t, err, src)
		assert.True(t, got, "%s holds off the grid", src)
	}
}

// An effect that sets a list of decimals translates only what the field
// holds exactly: a finer item (where CEL errs past ds's scale, or us
// holds what the grid cannot) is any value, never a misscaled one; ints
// are rescaled into the field's units.
func TestTLA_DecimalListEffects(t *testing.T) {
	t.Parallel()
	p := projectFrom(t, diffDoc)
	g := newGenerator(p)
	g.tla()
	m := g.newTLAModule(tlaBounds{intMin: -2, intMax: 3, strs: 2, listMax: 2, scale: 1})
	c, o := p.Contexts[0], p.Contexts[0].Objects[0]
	tr := o.Machines[0].Transitions[0]
	env := tlaEnv{self: o, selfVar: "o", status: map[string]string{"status": "st"}, event: g.tla().byName["D.Ev"], eventText: "ev"}
	for _, tc := range []struct{ field, src, tla string }{
		{"ds", "ds + [0.25]", ""}, {"ds", "ds.map(v, v * 0.5)", ""}, {"ds", "[0.25]", ""}, {"us", "[0.25]", ""}, {"ds", "us", ""},
		{"ds", "[d, 0.2]", "<<o.d, 2>>"}, {"us", "us + [0.2]", "(o.us \\o <<2>>)"},
		{"ds", "[n]", `^\(LET (rs\w*) == <<o.n>> IN \[(i\w*) \\in DOMAIN rs\w* \|-> \(rs\w*\[i\w*\] \* Scale\)\]\)$`},
	} {
		res := m.translateValue(model.GuardVars(g.r, c, o, tr), tc.src, env, o, model.FieldNamed(o, tc.field))
		if strings.HasPrefix(tc.tla, "^") {
			assert.Regexp(t, tc.tla, res.text, "%s <- %s", tc.field, tc.src)
			continue
		}
		assert.Equal(t, tc.tla, res.text, "%s <- %s", tc.field, tc.src)
	}
}
