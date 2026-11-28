package gen

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/buildinfo"
	"github.com/SandwichLabs/domainforge/internal/gen/evalrt"
	"github.com/SandwichLabs/domainforge/internal/model"
)

const evalLimitsObject = `
contexts:
  - name: Fz
    objects:
      - name: Money
        kind: value_object
        fields:
          - {name: amount, type: integer}
          - {name: d, type: decimal}
      - name: Thing
        kind: aggregate
        fields:
          - {name: q, type: integer}
          - {name: s, type: string}
          - {name: ms, type: list Money}
          - {name: bs, type: list boolean}
        rules:
          - {id: R-001, expression: "q > 0 || size(s) >= 0"}
`

// The payload limits are model.CheckPayload's, to the byte: a payload at
// 64 KiB binds, one byte more is too_large, in both.
func TestEval_PayloadLimitIsCheckPayloads(t *testing.T) {
	t.Parallel()
	p := projectFrom(t, evalLimitsObject)
	ev, _ := evalBundle(t, p)
	for _, n := range []int{model.MaxPayloadBytes - 9, model.MaxPayloadBytes - 8, model.MaxPayloadBytes} {
		// 8 for the mapping, 1 for the key s.
		pl := map[string]any{"s": strings.Repeat("a", n)}
		over := model.CheckPayload(pl, "the payload") != nil
		got, err := ev.TestRule("R-001", pl)
		require.NoError(t, err)
		if over {
			require.NotNil(t, got.Error, "%d", n)
			assert.Equal(t, evalrt.KindTooLarge, got.Error.Kind, "%d", n)
		} else {
			assert.Equal(t, evalrt.ResultPass, got.Result, "%d: %v", n, got.Error)
		}
		_, cerr := ev.CheckObject("Fz.Thing", pl)
		assert.Equal(t, over, cerr != nil, "%d: %v", n, cerr)
	}
	// Items and depth.
	for _, pl := range []map[string]any{
		{"bs": make([]any, model.MaxPayloadItems+1)},
		{"zz": nest(33)},
		{"zz": nest(32)},
	} {
		over := model.CheckPayload(pl, "the payload") != nil
		_, cerr := ev.CheckObject("Fz.Thing", pl)
		assert.Equal(t, over, cerr != nil, "%v", cerr)
	}
}

func nest(levels int) any {
	var v any = "x"
	for range levels - 1 {
		v = []any{v}
	}
	return v
}

// The reviewer's rule: 511 comparisons of five maps of 1024 keys, a rule
// of 4094 bytes. Each comparison walks 5,136 pairs, so the evaluation is
// past the step budget and errs too_costly, rather than running for as
// long as the maps make it.
func TestEval_LargeEqualityIsTooCostly(t *testing.T) {
	t.Parallel()
	p := projectFrom(t, evalLimitsObject)
	src := strings.TrimSuffix(strings.Repeat("ms==ms&&", 4096/8), "&&")
	require.Len(t, src, 4094)
	o := p.Contexts[0].Objects[1]
	o.Rules = append(o.Rules, &model.Rule{ID: "R-002", Expression: src})
	ev, _ := evalBundle(t, p)
	var ms []any
	for range 5 {
		m := map[string]any{}
		for i := range 1024 {
			m[fmt.Sprintf("k%03x", i)] = int64(1)
		}
		ms = append(ms, map[string]any{"amount": int64(1), "zz": m})
	}
	got, err := ev.TestRule("R-002", map[string]any{"ms": ms})
	require.NoError(t, err)
	require.NotNil(t, got.Error, got.Result)
	assert.Equal(t, evalrt.KindTooCostly, got.Error.Kind)

	// One comparison is well below it, and agrees with DomainForge.
	or := newEvalOracle(t, p)
	o.Rules = append(o.Rules, &model.Rule{ID: "R-003", Expression: "ms == ms"})
	ev, _ = evalBundle(t, p)
	got, err = ev.TestRule("R-003", map[string]any{"ms": ms})
	require.NoError(t, err)
	chk, iss := or.sc.Compile(model.RuleVars(or.r, p.Contexts[0], o), "ms == ms")
	require.Empty(t, iss)
	want := model.Evaluate(context.Background(), chk, model.ObjectVars(map[string]any{"ms": ms}))
	assert.Equal(t, want.Result, got.Result, "%v / %v", want.Error, got.Error)
}

// Generation writes only what loads: models with more fields, cases,
// rules or enum values than the runtime once capped, or a long message,
// each get a bundle that Load reads; a model the runtime refuses (here a
// rule with no ID, which validate refuses but generation still meets)
// gets none, with gen.eval_unloadable.
func TestEval_WrittenBundlesLoad(t *testing.T) {
	t.Parallel()
	var cases, rules, fields, enum strings.Builder
	for i := range 1025 {
		cases.WriteString("{expect: pass, payload: {q: 1}},")
		fmt.Fprintf(&fields, "{name: f%d, type: integer},", i)
	}
	for i := range 4097 {
		fmt.Fprintf(&rules, "{id: R-%04d, expression: \"q > 0\"},", i)
		fmt.Fprintf(&enum, "%d,", i)
	}
	head := "contexts:\n  - name: C\n    objects:\n      - name: O\n        kind: aggregate\n"
	q := "        fields: [{name: q, type: integer}]\n"
	models := map[string]string{
		"enum4097":   head + "        fields: [{name: q, type: integer, enum: [" + enum.String() + "]}]\n",
		"cases1025":  head + q + "        rules: [{id: R-001, expression: \"q > 0\", tests: [" + cases.String() + "]}]\n",
		"rules4097":  head + q + "        rules: [" + rules.String() + "]\n",
		"fields1025": head + "        fields: [" + fields.String() + "]\n",
		"msg66000":   head + q + "        rules: [{id: R-001, message: \"" + strings.Repeat("m", 66000) + "\", expression: \"q > 0\"}]\n",
		"enumtext":   head + "        fields: [{name: q, type: string, enum: [\"" + strings.Repeat("m", 66000) + "\"]}]\n",
	}
	for name, doc := range models {
		t.Run(name, func(t *testing.T) {
			p := projectFrom(t, doc)
			ev, out := evalBundle(t, p) // requires the bundle, and that it loads
			assert.NotEmpty(t, ev.Objects())
			// The generated package's public metadata.
			assert.Equal(t, model.URIScheme+p.Namespace, ev.Model())
			assert.Equal(t, model.ImportFingerprint(p), ev.Fingerprint())
			assert.NotEmpty(t, ev.Fingerprint())
			assert.Equal(t, buildinfo.Get().Version, ev.Version())
			for _, f := range out.Findings {
				assert.NotEqual(t, CodeEvalUnloadable, f.Code, f.Message)
			}
		})
	}

	p := projectFrom(t, head+q+"        rules: [{id: R-001, expression: \"q > 0\"}]\n")
	p.Contexts[0].Objects[0].Rules[0].ID = ""
	evalOn(p, nil)
	out := generate(t, p, nil)
	assert.Empty(t, evalFiles(out))
	require.NotEmpty(t, out.Findings)
	last := out.Findings[len(out.Findings)-1]
	assert.Equal(t, CodeEvalUnloadable, last.Code)
	assert.Contains(t, last.Message, "a rule's ID")
}

// The embedded runtime is every non-test Go file of evalrt, and no test.
func TestEval_EmbedsEveryRuntimeFile(t *testing.T) {
	t.Parallel()
	entries, err := os.ReadDir("evalrt")
	require.NoError(t, err)
	var want []string
	for _, en := range entries {
		if n := en.Name(); strings.HasSuffix(n, ".go") && !strings.HasSuffix(n, "_test.go") {
			want = append(want, n)
		}
	}
	embedded, err := fs.ReadDir(evalRuntime, "evalrt")
	require.NoError(t, err)
	var got []string
	for _, en := range embedded {
		got = append(got, en.Name())
	}
	assert.Equal(t, want, got)
	var written []string
	for _, rf := range evalRuntimeFiles() {
		written = append(written, rf.name)
	}
	assert.Equal(t, want, written)
}

// A Go string that is not UTF-8 is taken as it is, as model.Check.Bind
// takes it (DomainForge's own readers, JSON and YAML, never give one): the
// same results through CEL and the evaluator, each invalid byte one code
// point for size.
func TestEval_InvalidUTF8AgreesWithBind(t *testing.T) {
	t.Parallel()
	p := projectFrom(t, evalLimitsObject)
	c, o := p.Contexts[0], p.Contexts[0].Objects[1]
	exprs := []string{"size(s) == 1", "size(s) == 2", "size(s) == 3", "s < 'a'", "s > 'z'", "s == s", "s == '\\uFFFD'",
		"size(s + s) == 2", "s.contains('\\uFFFD')", "s.startsWith(s)", "s in {'a': 1}", "string(s) == s"}
	for i, src := range exprs {
		o.Rules = append(o.Rules, &model.Rule{ID: fmt.Sprintf("U-%d", i), Expression: src})
	}
	ev, _ := evalBundle(t, p)
	or := newEvalOracle(t, p)
	vars := model.RuleVars(or.r, c, o)
	for _, s := range []string{"\xff", "a\xffb", string([]byte{0xed, 0xa0, 0x80}), "\xc3", "é\x80"} {
		for i, src := range exprs {
			chk, iss := or.sc.Compile(vars, src)
			require.Empty(t, iss, src)
			pl := map[string]any{"s": s}
			got, err := ev.TestRule(fmt.Sprintf("U-%d", i), pl)
			require.NoError(t, err)
			want := model.Evaluate(context.Background(), chk, model.ObjectVars(map[string]any{"s": s}))
			assert.Equal(t, want.Result, got.Result, "%q %s: %s / %v", s, src, want.Error, got.Error)
		}
	}
}

// DomainForge's cost and time limits reach the generator as flags
// (model.ErrEvalLimit), never by their wording: a costly guard marks its
// candidate and the flow run it decides, a costly rule its result; a
// cheap run marks nothing.
func TestEval_LimitsAreFlagsNotText(t *testing.T) {
	t.Parallel()
	ten := "[0, 1, 2, 3, 4, 5, 6, 7, 8, 9]"
	costly := "true"
	for _, v := range []string{"a", "b", "c", "d", "e", "f"} {
		costly = ten + ".all(" + v + ", " + costly + ")"
	}
	doc := func(guard string) string {
		return `contexts:
  - name: Cx
    objects:
      - {name: Tick, kind: event}
      - name: Thing
        kind: aggregate
        fields:
          - {name: id, type: uuid, identity: true}
          - {name: s, type: string}
        rules:
          - {id: R-001, expression: "` + guard + `"}
        machines:
          - name: m
            field: s
            states: [{name: A, initial: true}, {name: B}]
            transitions:
              - {from: A, to: B, event: Tick, guard: "` + guard + `"}
    flows:
      - name: F
        steps: [{command: Go, aggregate: Thing, event: Tick}]
`
	}
	for _, c := range []struct {
		guard string
		limit bool
	}{{costly, true}, {"true", false}} {
		p := projectFrom(t, doc(c.guard))
		or := newEvalOracle(t, p)
		cx := p.Contexts[0]
		o := cx.Objects[1]
		sim, err := model.Simulate(context.Background(), p, or.sc, cx, o, o.Machines[0], model.SimInput{Events: []model.SimEvent{{Name: "Tick"}}})
		require.NoError(t, err)
		require.Len(t, sim.Steps, 1)
		assert.Equal(t, c.limit, evalCostly(sim.Steps[0].Candidates), "%+v", sim.Steps[0].Candidates)
		rules, err := model.InstanceRules(context.Background(), p, or.sc, cx, o, map[string]any{}, nil)
		require.NoError(t, err)
		assert.Equal(t, c.limit, rules[0].Limit, "%+v", rules[0])
		chk, iss := or.sc.Compile(model.RuleVars(or.r, cx, o), c.guard)
		require.Empty(t, iss)
		assert.Equal(t, c.limit, model.Evaluate(context.Background(), chk, map[string]any{}).Limit)
		fc, f := evalFlowOf(t, p, "Cx.F")
		run, err := model.RunFlow(context.Background(), p, or.sc, fc, f, model.FlowRunInput{})
		require.NoError(t, err)
		assert.Equal(t, c.limit, evalRunNotAuthoritative(run), "%+v", run)
	}
}
