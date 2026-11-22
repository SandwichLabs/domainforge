package gen

import (
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/expr"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// The differential check: each translated construct, and the review's
// repros, evaluated by real CEL (internal/expr, the engine validate uses)
// on enumerated values, and written as a TLA+ module of ASSUMEs that the
// translation agrees: R(v) = what CEL says, or, for an expression with
// unknowns, that some value of them gives what CEL says (an unknown may
// only over-approximate). task tla:check runs TLC on the module (the
// golden in testdata/tla/differential, rewritten with -update), so Go
// tests stay free of Java.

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
          - {name: d, type: decimal, required: true}
          - {name: opt, type: integer}
`

var diffExprs = []string{
	"n > m", "n + m * 2 == 3", "n - m != 1", "n / 2 == m", "n % 2 == 1", "-n < m", "n / 3 == 0",
	"b && n >= 0", "!b || m < 1", "b ? n > 0 : m > 0", "(n > 0 ? n : m) == 1", "n <= 1.5",
	`s == "a"`, `s in ["a", "b"]`, `s != "c"`,
	"n in xs", "size(xs) == 2", "xs.size() < 2", "xs == [n, m]", "xs + [n] == [m, n]",
	"xs.all(v, v > n)", "xs.exists(v, v == m)", "xs.exists_one(v, v > 0)",
	"xs.map(v, v * 2).sum() == n", "xs.map(v, v > 0, v).sum() > 0", "xs.filter(v, v != n).size() == 1",
	"xs.all(v, xs.exists(w, w >= v))",
	"d > 0.5", "d <= 0.2", "double(n) == d", "int(d) == n", "double(n) * 2.0 > d",
	"d + 0.1 == 0.3", "d * 3.0 == 0.6", "-d < 0.0",
	// The review's repros: an unknown inside a comprehension.
	`xs.filter(v, string(v).startsWith("1")).size() == 1`,
	`xs.exists_one(v, string(v).startsWith("2"))`,
	`xs.all(v, string(v) != "1")`,
	`n > 0 || string(n) == "0"`,
	`xs.map(v, string(v)).size() == size(xs)`,
	// An erring ternary condition errs, whatever its branches.
	"xs[5] > 0 ? n > -5 : m > -5",
	`(string(n).startsWith("1") ? n : m) > 0`,
	// A field that is not required: absent in some values.
	"has(self.opt)", "opt > 0", "n > 0 || opt > 0", "opt > 0 ? n > 0 : m > 0", "!(opt > 0) || b",
}

// diffInputs are a fixed sample of the domain: every value exact at the
// scale (1), lists of up to 2.
func diffInputs() []map[string]any {
	ints := []int64{-1, 0, 1, 2}
	lists := [][]any{{}, {int64(0)}, {int64(1)}, {int64(1), int64(2)}, {int64(2), int64(-1)}, {int64(12), int64(1)}}
	decs := []float64{0, 0.2, 0.5, 2.9, -0.1}
	rng := rand.New(rand.NewPCG(1, 2))
	var out []map[string]any
	for range 60 {
		out = append(out, map[string]any{
			"n": ints[rng.IntN(len(ints))], "m": ints[rng.IntN(len(ints))],
			"s": []string{"a", "b", "c"}[rng.IntN(3)], "b": rng.IntN(2) == 1,
			"xs": lists[rng.IntN(len(lists))], "d": decs[rng.IntN(len(decs))],
		})
		if rng.IntN(2) == 1 {
			out[len(out)-1]["opt"] = ints[rng.IntN(len(ints))]
		}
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
	sc, err := model.NewScope(expr.New(), p, g.r)
	require.NoError(t, err)
	vars := model.RuleVars(g.r, c, o)
	inputs := diffInputs()
	src := g.src.object(c, o)
	for i, x := range diffExprs {
		res := m.translate(vars, x, tlaEnv{self: o, selfVar: "o", selfText: "o"})
		ck, iss := sc.Compile(vars, x)
		require.Empty(t, iss, x)
		op := "R" + strconv.Itoa(i+1)
		params := append([]string{"o"}, res.unknowns...)
		m.line(src, "")
		m.line(src, "\\* "+tlaComment(x))
		m.line(src, op+"("+strings.Join(params, ", ")+") == "+res.text)
		for _, in := range inputs {
			got, err := ck.Eval(context.Background(), model.ObjectVars(in))
			want := "TRUE"
			if err != nil || !got {
				want = "FALSE" // an error fails the rule
			}
			call := op + "(" + strings.Join(append([]string{diffRecord(m, o, in)}, res.unknowns...), ", ") + ")"
			m.line(src, "ASSUME "+quant(unknownBinds(res.unknowns), "("+call+" = "+want+")"))
		}
	}
	m.line(src, "")
	m.line(src, "VARIABLE x_v")
	m.line(src, "vars == x_v")
	m.line(src, "Init == x_v = 0")
	m.line(src, "Next == UNCHANGED x_v")
	m.line(src, "Spec == Init /\\ [][Next]_vars")
	return m.render("Differential", src), g.tlaCfg(b, src, nil, true)
}

// diffRecord writes a payload as the module's record of it.
func diffRecord(m *tlaModule, o *model.Object, in map[string]any) string {
	var parts []string
	for _, f := range o.Fields {
		if _, ok := in[f.Name]; !ok {
			continue // absent: a translation never reads it (gen.tla_optional_field)
		}
		var v string
		switch x := in[f.Name].(type) {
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
		case []any:
			var items []string
			for _, it := range x {
				n, _ := it.(int64)
				items = append(items, intLit(n))
			}
			v = "<<" + strings.Join(items, ", ") + ">>"
			if len(items) == 0 {
				v = "<< >>"
			}
		}
		parts = append(parts, m.recField(o, f.Name)+" |-> "+v)
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

func TestTLA_DifferentialGolden(t *testing.T) {
	mod, cfg := diffModule(t)
	dir := filepath.Join("testdata", "tla", "differential")
	files := map[string][]byte{"Differential.tla": mod.data, "Differential.cfg": cfg.data}
	for name, data := range files {
		path := filepath.Join(dir, name)
		if *update {
			require.NoError(t, os.MkdirAll(dir, 0o755))
			require.NoError(t, os.WriteFile(path, data, 0o644))
		}
		want, err := os.ReadFile(path)
		require.NoError(t, err, "run go test ./internal/gen -update")
		assert.Equal(t, string(want), string(data), "%s: run go test ./internal/gen -update (task tla:check runs it)", name)
	}
}
