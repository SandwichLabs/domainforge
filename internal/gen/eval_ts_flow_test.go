package gen

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/gen/evalrt"
	"github.com/SandwichLabs/domainforge/internal/model"
)

func evalLocksFixture(t *testing.T) *model.Project {
	t.Helper()
	data, err := os.ReadFile("testdata/tla/locks.yaml")
	require.NoError(t, err)
	return projectFrom(t, string(data))
}

// runFlowLine writes a runFlow line: the input in the typed form (each
// payload's), Go's result on goIn projected.
func (c *tsCorpus) runFlowLine(id string, typedIn map[string]any, goIn evalrt.FlowInput) {
	c.t.Helper()
	res, err := c.evs[id].RunFlow(goIn)
	var want any
	if err != nil {
		want = projThrow(err)
	} else {
		want = evalProjMachine(c.t, res)
	}
	c.line(map[string]any{"b": id, "call": "runFlow", "name": goIn.Flow, "in": typedIn, "want": want})
}

// typed is a payload in the typed form, and the Go value it stands for.
func (c *tsCorpus) typed(v map[string]any) (any, any) {
	c.t.Helper()
	tv := roundTrip(c.t, c.enc(model.PayloadOrEmpty(v)))
	return tv, goInput(c.t, tv)
}

// flows writes n random runs of every flow of p (bundle id).
func (c *tsCorpus) flows(id string, p *model.Project, n int) {
	c.t.Helper()
	g := newEvalFlowGen(newEvalOracle(c.t, p), c.rnd)
	for _, cx := range p.Contexts {
		for _, f := range cx.Flows {
			for range n {
				fc := g.flow(c.t, cx, f, evalFlowOpt{interrupt: -1})
				goIn := evalrt.FlowInput{Flow: fc.in.Flow, Objects: map[string]any{}, Payloads: map[string]any{}, Failures: fc.in.Failures,
					FailurePayloads: map[string]any{}, Held: fc.in.Held}
				in := map[string]any{"flow": fc.in.Flow}
				typedMap := func(raw map[string]map[string]any, into map[string]any) map[string]any {
					out := map[string]any{}
					for _, k := range sortedKeysOf(anyMap(raw)) {
						out[k], into[k] = c.typed(raw[k])
					}
					return out
				}
				in["objects"] = typedMap(fc.raw.objects, goIn.Objects)
				in["payloads"] = typedMap(fc.raw.payloads, goIn.Payloads)
				in["failurePayloads"] = typedMap(fc.raw.fpayloads, goIn.FailurePayloads)
				in["failures"] = fc.in.Failures
				if len(fc.in.Held) > 0 {
					in["held"] = fc.in.Held
				}
				if it := fc.in.Interrupt; it != nil {
					goIn.Interrupt = &evalrt.FlowInterrupt{When: it.When, At: it.At}
					ti := map[string]any{"when": it.When, "at": it.At}
					if fc.raw.interrupt != nil {
						ti["payload"], goIn.Interrupt.Payload = c.typed(fc.raw.interrupt)
					}
					in["interrupt"] = ti
				}
				c.runFlowLine(id, in, goIn)
			}
		}
	}
}

func anyMap(m map[string]map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// flowEdges writes the flow fixture's refusals and edges (bundle id: the
// fixture's), each input in the typed form and as Go takes it.
func (c *tsCorpus) flowEdges(t *testing.T, id string) {
	t.Helper()
	open := map[string]any{"map": map[string]any{"count": map[string]any{"int": "1"}, "note": "n"}}
	openGo := map[string]any{"count": int64(1), "note": "n"}
	go1 := map[string]any{"map": map[string]any{"n": map[string]any{"num": 1}}}
	go1Go := map[string]any{"n": int64(1)}
	many, manyGo := map[string]any{}, map[string]any{}
	for i := range 1001 {
		k := "s" + strings.Repeat("x", i)
		many[k], manyGo[k] = nil, nil
	}
	for _, tc := range []struct {
		in   map[string]any
		goIn evalrt.FlowInput
	}{
		{map[string]any{"objects": map[string]any{"t": open}, "payloads": map[string]any{"Both": go1}},
			evalrt.FlowInput{Objects: map[string]any{"t": openGo}, Payloads: map[string]any{"Both": go1Go}}},
		{map[string]any{"objects": map[string]any{"t": open}, "payloads": map[string]any{"Both": go1}, "held": []string{"w"}},
			evalrt.FlowInput{Objects: map[string]any{"t": openGo}, Payloads: map[string]any{"Both": go1Go}, Held: []string{"w"}}},
		{map[string]any{"objects": map[string]any{"t": open}, "failures": map[string]any{"Both": map[string]any{"int": "2"}}},
			evalrt.FlowInput{Objects: map[string]any{"t": openGo}, Failures: map[string]any{"Both": int64(2)}}},
		{map[string]any{"interrupt": map[string]any{"when": 1, "at": "Both", "payload": nil}},
			evalrt.FlowInput{Interrupt: &evalrt.FlowInterrupt{When: 1, At: "Both", Payload: evalrt.Null{}}}},
		{map[string]any{"interrupt": map[string]any{"when": 3, "at": "Begin"}}, evalrt.FlowInput{Interrupt: &evalrt.FlowInterrupt{When: 3, At: "Begin"}}},
		{map[string]any{"interrupt": map[string]any{"when": "nothing happens", "at": "Begin", "payload": nil}},
			evalrt.FlowInput{Interrupt: &evalrt.FlowInterrupt{When: "nothing happens", At: "Begin", Payload: evalrt.Null{}}}},
		{map[string]any{"interrupt": map[string]any{"when": "the tab closes", "at": "Begin"}}, evalrt.FlowInput{Interrupt: &evalrt.FlowInterrupt{When: "the tab closes", At: "Begin"}}},
		{map[string]any{"interrupt": map[string]any{"when": 1}}, evalrt.FlowInput{Interrupt: &evalrt.FlowInterrupt{When: 1}}},
		{map[string]any{"interrupt": map[string]any{"when": 1, "at": "Nope"}}, evalrt.FlowInput{Interrupt: &evalrt.FlowInterrupt{When: 1, At: "Nope"}}},
		{map[string]any{"objects": map[string]any{"Fl.Ticket": nil}}, evalrt.FlowInput{Objects: map[string]any{"Fl.Ticket": nil}}},
		{map[string]any{"payloads": map[string]any{"Nope": nil}}, evalrt.FlowInput{Payloads: map[string]any{"Nope": nil}}},
		{map[string]any{"payloads": map[string]any{"Plain": nil}}, evalrt.FlowInput{Payloads: map[string]any{"Plain": nil}}},
		{map[string]any{"payloads": map[string]any{"Both": "x"}}, evalrt.FlowInput{Payloads: map[string]any{"Both": "x"}}},
		{map[string]any{"payloads": map[string]any{"Both": map[string]any{"map": map[string]any{"n": "x"}}}}, evalrt.FlowInput{Payloads: map[string]any{"Both": map[string]any{"n": "x"}}}},
		{map[string]any{"objects": map[string]any{"t": map[string]any{"map": map[string]any{"status": map[string]any{"num": 5}}}}},
			evalrt.FlowInput{Objects: map[string]any{"t": map[string]any{"status": int64(5)}}}},
		{map[string]any{"objects": map[string]any{"t": map[string]any{"map": map[string]any{"status": "nope"}}}},
			evalrt.FlowInput{Objects: map[string]any{"t": map[string]any{"status": "nope"}}}},
		{map[string]any{"failures": map[string]any{"Both": "they disagree"}}, evalrt.FlowInput{Failures: map[string]any{"Both": "they disagree"}}},
		{map[string]any{"failures": map[string]any{"Both": 0}}, evalrt.FlowInput{Failures: map[string]any{"Both": 0}}},
		{map[string]any{"failures": map[string]any{"Both": "1"}}, evalrt.FlowInput{Failures: map[string]any{"Both": "1"}}},
		{map[string]any{"failures": map[string]any{"Begin": "the ticket is closed"}, "objects": map[string]any{"t": map[string]any{"map": map[string]any{"count": map[string]any{"int": "-1"}}}}},
			evalrt.FlowInput{Failures: map[string]any{"Begin": "the ticket is closed"}, Objects: map[string]any{"t": map[string]any{"count": int64(-1)}}}},
		{map[string]any{"failurePayloads": map[string]any{"Release": nil}}, evalrt.FlowInput{FailurePayloads: map[string]any{"Release": nil}}},
		{map[string]any{"held": []string{"zz"}}, evalrt.FlowInput{Held: []string{"zz"}}},
		{map[string]any{"held": []string{"t"}}, evalrt.FlowInput{Held: []string{"t"}}},
		{map[string]any{"held": []string{"w", "w"}}, evalrt.FlowInput{Held: []string{"w", "w"}}},
		{map[string]any{"objects": map[string]any{"t": map[string]any{"map": map[string]any{"zz": map[string]any{"double": "NaN"}}}}},
			evalrt.FlowInput{Objects: map[string]any{"t": map[string]any{"zz": math.NaN()}}}},
		{map[string]any{"payloads": many}, evalrt.FlowInput{Payloads: manyGo}},
		{map[string]any{"objects": map[string]any{"t": map[string]any{"map": map[string]any{"note": strings.Repeat("x", 70<<10)}}}},
			evalrt.FlowInput{Objects: map[string]any{"t": map[string]any{"note": strings.Repeat("x", 70<<10)}}}},
	} {
		tc.in["flow"], tc.goIn.Flow = "Fl.Main", "Fl.Main"
		c.runFlowLine(id, tc.in, tc.goIn)
	}
	c.runFlowLine(id, map[string]any{"flow": "Fl.Nope"}, evalrt.FlowInput{Flow: "Fl.Nope"})
	p := projectFrom(t, `contexts:
  - name: S
    objects:
      - {name: Go, kind: event}
      - name: Two
        kind: aggregate
        fields:
          - {name: id, type: uuid, identity: true}
          - {name: status, type: string}
        machines:
          - {name: a, field: status, states: [{name: X, initial: true}, {name: Y}], transitions: [{from: X, to: Y, event: Go}]}
          - {name: b, field: status, states: [{name: X, initial: true}, {name: Z}], transitions: [{from: X, to: Z, event: Go}]}
    flows:
      - name: F
        steps: [{command: Go, aggregate: Two, event: Go}]
`)
	c.bundle("shared", p)
	c.runFlowLine("shared", map[string]any{"flow": "S.F"}, evalrt.FlowInput{Flow: "S.F"})
	// Inputs as JSON text, which Go decodes into FlowInput (its keys, a
	// null interruption payload, numbers as float64) and TypeScript parses.
	for _, text := range []string{
		`{"flow":"Fl.Main","interrupt":{"when":"nothing happens","at":"Begin","payload":null}}`,
		`{"flow":"Fl.Main","interrupt":{"when":1,"at":"Both","payload":null}}`,
		`{"flow":"Fl.Main","interrupt":{"when":1.5,"at":"Both"}}`,
		`{"flow":"Fl.Main","failures":{"Both":2}}`,
		`{"flow":"Fl.Main","failures":{"Both":1.5}}`,
		`{"flow":"Fl.Main","failurePayloads":{"Release":null}}`,
		`{"flow":"Fl.Main","failurePayloads":{"Both":null}}`,
	} {
		var in map[string]any
		require.NoError(t, json.Unmarshal([]byte(text), &in))
		var goIn evalrt.FlowInput
		require.NoError(t, json.Unmarshal([]byte(text), &goIn))
		c.runFlowLine(id, in, goIn)
	}
	// A step naming 65 held instances loads and runs; a flow past a
	// loader's limit is refused alone.
	c.bundle("named-locks", projectFrom(t, evalNamedLocks()))
	c.runFlowLine("named-locks", map[string]any{"flow": "N.F"}, evalrt.FlowInput{Flow: "N.F"})
	c.runFlowLine("named-locks", map[string]any{"flow": "N.F", "held": []string{"x64"}}, evalrt.FlowInput{Flow: "N.F", Held: []string{"x64"}})
	c.bundle("bad-flow", projectFrom(t, `contexts:
  - name: Fl
    objects:
      - {name: Go, kind: event}
      - name: Worker
        kind: aggregate
        fields: [{name: id, type: uuid, identity: true}, {name: status, type: string}]
        machines: [{name: m, field: status, states: [{name: A, initial: true}, {name: B}], transitions: [{from: A, to: B, event: Go}]}]
    flows:
      - name: Good
        steps: [{command: Go, aggregate: Worker, event: Go}]
      - name: Bad
        instances: [{name: Fl.Worker, aggregate: Worker}]
        steps: [{command: Go, aggregate: Worker, event: Go}]
`))
	c.runFlowLine("bad-flow", map[string]any{"flow": "Fl.Bad"}, evalrt.FlowInput{Flow: "Fl.Bad"})
	c.runFlowLine("bad-flow", map[string]any{"flow": "Fl.Good"}, evalrt.FlowInput{Flow: "Fl.Good"})
}

// flowLoads writes load lines of the flow fixture's bundle, whole and
// edited by hand in each way TestEval_FlowDocumentsRefused refuses.
func (c *tsCorpus) flowLoads(t *testing.T) {
	t.Helper()
	data := string(evalBundleBytes(t, evalFlowsFixture(t)))
	docs := []string{data}
	for _, edit := range evalFlowDocEdits {
		docs = append(docs, strings.Replace(data, edit[0], edit[1], 1))
	}
	docs = append(docs, strings.Replace(data, `{"name":"Fl.Nothing"`, `{"name":"Fl.Nothing","unsupported":"why"},{"name":"Fl.Other"`, 1))
	for _, d := range docs {
		want := map[string]any{"ok": false}
		if ev, err := evalrt.Load([]byte(d)); err == nil {
			want = map[string]any{"ok": true, "objects": ev.Objects(), "cases": len(ev.Cases())}
		}
		c.line(map[string]any{"call": "load", "doc": d, "want": want})
	}
}

// evalFlowExampleUnsupported reports a flow example the emitted tests
// skip: the evaluator refuses the flow, or a guard or effect in the run.
func evalFlowExampleUnsupported(ev *evalrt.Evaluator, x evalrt.FlowExample) bool {
	in := evalrt.FlowInput{Flow: x.Flow}
	if x.Interrupt > 0 {
		in.Interrupt = &evalrt.FlowInterrupt{When: x.Interrupt, At: x.InterruptAt}
	}
	res, err := ev.RunFlow(in)
	var xe *evalrt.Error
	if errors.As(err, &xe) && xe.Kind == evalrt.KindUnsupported {
		return true
	}
	return err == nil && !evalOnlyRulesUnsupported(res)
}
