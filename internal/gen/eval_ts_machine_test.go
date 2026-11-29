package gen

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/gen/evalrt"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// evalProjMachine is a step's or a simulation's result as the corpus
// compares it: its JSON, every error's message left out (kinds only).
func evalProjMachine(t *testing.T, v any) any {
	t.Helper()
	data, err := json.Marshal(v)
	require.NoError(t, err)
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var out any
	require.NoError(t, dec.Decode(&out))
	var strip func(any) any
	strip = func(v any) any {
		switch x := v.(type) {
		case []any:
			for i, e := range x {
				x[i] = strip(e)
			}
		case map[string]any:
			if _, k := x["kind"]; k {
				if _, m := x["message"]; m && len(x) == 2 {
					delete(x, "message")
					return x
				}
			}
			for k, e := range x {
				x[k] = strip(e)
			}
		}
		return v
	}
	return strip(out)
}

// evalExampleUnsupported reports a machine example the emitted tests skip:
// the evaluator refuses the object, or something in the step.
func evalExampleUnsupported(ev *evalrt.Evaluator, x evalrt.MachineExample) bool {
	res, err := ev.Simulate(evalrt.SimInput{Object: x.Object, Machine: x.Machine, From: x.From, Events: []evalrt.SimEvent{{Name: x.Event}}})
	var xe *evalrt.Error
	if errors.As(err, &xe) && xe.Kind == evalrt.KindUnsupported {
		return true
	}
	if err != nil || len(res.Steps) == 0 {
		return false
	}
	for _, p := range res.Steps[0].Machines {
		if p.Reason == evalrt.ReasonUnsupported {
			return true
		}
	}
	return false
}

// simulate writes a simulate line (and a step line for its first event):
// the input in the typed form, Go's result projected.
func (c *tsCorpus) simulate(id, obj string, sc evalSimCase) {
	c.t.Helper()
	typedState := roundTrip(c.t, c.enc(model.PayloadOrEmpty(sc.state)))
	in := evalrt.SimInput{Object: obj, Machine: sc.machine, From: sc.from, States: sc.states, State: asMap(goInput(c.t, typedState))}
	var events []any
	for _, e := range sc.events {
		ev := map[string]any{"name": e.Name}
		var pl map[string]any
		if e.Payload != nil {
			typed := roundTrip(c.t, c.enc(e.Payload))
			ev["payload"] = typed
			pl = asMap(goInput(c.t, typed))
		}
		events = append(events, ev)
		in.Events = append(in.Events, evalrt.SimEvent{Name: e.Name, Payload: pl})
	}
	typedIn := map[string]any{"object": obj, "machine": sc.machine, "from": sc.from, "states": sc.states, "state": typedState, "events": events}
	res, err := c.evs[id].Simulate(in)
	var want any
	if err != nil {
		want = projThrow(err)
	} else {
		want = evalProjMachine(c.t, res)
		// What the steps hold, so the corpus is known to cover each
		// outcome, reason and rule changes.
		for _, st := range res.Steps {
			for _, p := range st.Machines {
				c.outcomes["simulate outcome="+p.Outcome]++
				c.outcomes["simulate reason="+p.Reason]++
			}
			if len(st.Rules) > 0 {
				c.outcomes["simulate rule changes"]++
			}
		}
	}
	c.line(map[string]any{"b": id, "call": "simulate", "name": obj, "in": typedIn, "want": want})
	if len(sc.events) == 0 {
		return
	}
	st, err := c.evs[id].Step(obj, in.State, in.Events[0].Name, in.Events[0].Payload, evalrt.StepOptions{Machine: sc.machine, States: sc.states})
	if err != nil {
		want = projThrow(err)
	} else {
		want = evalProjMachine(c.t, st)
	}
	stepIn := map[string]any{"object": obj, "machine": sc.machine, "states": sc.states, "state": typedState, "events": events[:1]}
	c.line(map[string]any{"b": id, "call": "step", "name": obj, "in": stepIn, "want": want})
}

// machines writes random simulations of every machine of p (bundle id).
func (c *tsCorpus) machines(id string, p *model.Project, n int) {
	c.t.Helper()
	r := model.Resolve(p)
	imported := evalImportedNames(p)
	for _, cx := range p.Contexts {
		for _, o := range cx.Objects {
			if len(o.Machines) == 0 {
				continue
			}
			bases := evalSimBases(o)
			for range n * len(o.Machines) {
				c.simulate(id, cx.Name+"."+o.Name, evalRandomSim(r, cx, o, bases, imported, c.rnd))
			}
		}
	}
}

// machineEdges writes the edge simulations of the machine fixture (the
// ones TestEval_SimulateEdges checks against model.Simulate) and the
// whole-call refusals.
func (c *tsCorpus) machineEdges(id string) {
	c.t.Helper()
	for _, sc := range evalClockCases() {
		c.simulate(id, "Mx.Clock", sc)
	}
	for _, sc := range evalDiaryCases() {
		c.simulate(id, "Mx.Diary", sc)
	}
	full := map[string]any{"balance": int64(5), "limit": int64(2), "a": "x", "b": "y", "tags": []any{"t"},
		"total": map[string]any{"amount": int64(5), "cur": "EUR"}, "big": int64(1) << 61, "x": 1.5}
	s := "éé<&> \x01\b" // Go's JSON escapes, and multi-byte text at the clip
	for range 4 {
		s += s
	}
	full["s"] = s
	ev := func(names ...string) []evalrt.SimEvent {
		var out []evalrt.SimEvent
		for _, n := range names {
			out = append(out, evalrt.SimEvent{Name: n})
		}
		return out
	}
	pay := func(n int64) evalrt.SimEvent {
		return evalrt.SimEvent{Name: "Pay", Payload: map[string]any{"amount": n}}
	}
	for _, sc := range []evalSimCase{
		{machine: "lifecycle", state: full, events: []evalrt.SimEvent{pay(10), pay(3), pay(-1), pay(0)}},
		{machine: "phases", state: full, events: ev("Tick", "Swap", "Swap")},
		{machine: "lifecycle", state: full, events: ev("Grow", "Grow", "Grow", "Grow", "Grow", "Grow", "Grow", "Grow", "Grow", "Grow", "Grow")},
		{machine: "lifecycle", state: map[string]any{"balance": int64(1), "limit": int64(0)}, events: ev("Bad")},
		{machine: "lifecycle", state: full, events: ev("Note", "Nan", "Big", "Big", "Big", "Nope", "Mx.Money", "Mx.Pay")},
		{machine: "lifecycle", state: map[string]any{"status": "On_Hold", "balance": int64(0)}, events: ev("Tick")},
		{machine: "lifecycle", state: map[string]any{"status": "OnHold"}, events: ev("Tick")},
		{machine: "lifecycle", state: map[string]any{"status": int64(1)}, events: ev("Tick")},
		{machine: "nope", events: ev("Tick")},
		{machine: "lifecycle", states: map[string]string{"nope": "A"}, events: ev("Tick")},
		{machine: "lifecycle", from: "Nowhere", events: ev("Tick")},
		{machine: "lifecycle", events: ev("")},
		{machine: "lifecycle", events: []evalrt.SimEvent{{Name: "Pay", Payload: map[string]any{"amount": "x"}}}},
		{machine: "lifecycle", state: map[string]any{"balance": "x"}, events: ev("Tick")},
	} {
		c.simulate(id, "Mx.Account", sc)
	}
	c.simulate(id, "Mx.Shared", evalSimCase{events: ev("Tick")})
	c.simulate(id, "Mx.Money", evalSimCase{events: ev("Tick")})
	c.simulate(id, "Mx.Nope", evalSimCase{events: ev("Tick")})
	c.simulate(id, "Mx.Project", evalSimCase{state: map[string]any{"unitCount": int64(10), "disclosureSummaryFiled": true, "propertyReportPrepared": true,
		"daysBeforeFirstOffering": int64(120), "waterCertObtained": false}, events: ev("Advance", "Advance", "Advance", "Advance")})
	many := make([]evalrt.SimEvent, 1001)
	for i := range many {
		many[i] = evalrt.SimEvent{Name: "Tick"}
	}
	c.simulate(id, "Mx.Account", evalSimCase{events: many})
	// A NaN or an infinity in a state or a payload, under any key and at
	// any depth, is bad_value; and the order of the whole-call refusals,
	// two faults a line.
	long70 := strings.Repeat("x", 70_000)
	for _, tc := range []struct {
		obj string
		sc  evalSimCase
	}{
		{"Mx.Account", evalSimCase{state: map[string]any{"x": math.NaN()}, events: ev("Tick")}},
		{"Mx.Account", evalSimCase{state: map[string]any{"zz": []any{map[string]any{"k": math.Inf(1)}}}, events: ev("Tick")}},
		{"Mx.Account", evalSimCase{events: []evalrt.SimEvent{{Name: "Nope", Payload: map[string]any{"q": math.Inf(-1)}}}}},
		{"Mx.Account", evalSimCase{events: []evalrt.SimEvent{{Name: "Pay", Payload: map[string]any{"amount": int64(1), "zz": []any{math.NaN()}}}}}},
		{"Mx.Shared", evalSimCase{events: many}},
		{"Mx.Account", evalSimCase{state: map[string]any{"x": math.NaN()}, events: many}},
		{"Mx.Account", evalSimCase{machine: "nope", events: many}},
		{"Mx.Account", evalSimCase{state: map[string]any{"s": long70}, events: ev("")}},
		{"Mx.Account", evalSimCase{events: []evalrt.SimEvent{{Name: ""}, {Name: "Note", Payload: map[string]any{"text": long70}}}}},
		{"Mx.Account", evalSimCase{events: []evalrt.SimEvent{{Name: "Note", Payload: map[string]any{"text": long70}}, {Name: ""}}}},
		{"Mx.Account", evalSimCase{machine: "nope", state: map[string]any{"x": math.Inf(1)}, events: ev("Tick")}},
	} {
		c.simulate(id, tc.obj, tc.sc)
	}
	// The call's budget: a guard that builds a long string, on every one
	// of 1000 events, passes 10,000,000 steps in all.
	heavy := make([]evalrt.SimEvent, 1000)
	for i := range heavy {
		heavy[i] = evalrt.SimEvent{Name: "Heavy"}
	}
	long := map[string]any{"balance": int64(1), "s": strings.Repeat("x", 30_000)}
	c.simulate(id, "Mx.Account", evalSimCase{machine: "lifecycle", state: long, events: heavy})
	c.simulate(id, "Mx.Account", evalSimCase{machine: "lifecycle", state: long, events: heavy[:100]})
}

// evalMachineDocs are machine documents a runtime must refuse or load as
// Go does: the checkout bundle with one machine part edited.
func evalMachineDocs(golden string) []string {
	r := func(old, new string) string { return strings.Replace(golden, old, new, 1) }
	return []string{
		r(`{"name":"Placed","value":"placed"}`, `{"name":"Draft","value":"placed"}`),
		r(`"from":"Draft","to":"Placed"`, `"from":"Nowhere","to":"Placed"`),
		r(`"from":"Draft","to":"Placed"`, `"from":"Draft","to":"Nowhere"`),
		r(`"target":"Ordering.OrderPlaced"`, `"target":"Ordering.Nope"`),
		r(`"target":"Ordering.OrderPlaced"`, `"target":"x:Ordering.OrderPlaced"`),
		r(`"target":"Ordering.OrderPlaced"`, `"target":null`),
		r(`"outcome":"blocked"`, `"outcome":"maybe"`),
		r(`"examples":[{"from":"Draft"`, `"examples":[{"from":"Nowhere"`),
		r(`"examples":[{"from":"Draft","event":"OrderPlaced"`, `"examples":[{"from":"Draft","event":""`),
		r(`"names":[{"name":"Customer","target":"Ordering.Customer"}`, `"names":[{"name":"Customer","target":"Ordering.Customer"},{"name":"Customer"}`),
		r(`"names":[{"name":"Customer","target":"Ordering.Customer"}`, `"names":[{"name":"Customer","target":"Ordering.Nope"}`),
		r(`"names":[{"name":"Customer","target":"Ordering.Customer"}`, `"names":[{"name":"","target":"Ordering.Customer"}`),
		r(`"names":[{"name":"Customer","target":"Ordering.Customer"}`, `"names":[{"NAME":"Customer","Target":"Ordering.Customer"}`),
		r(`"names":[{"name":"Customer","target":"Ordering.Customer"}`, `"names":{"Customer":"Ordering.Customer"}`),
		r(`"machines":[{"name":"lifecycle","field":"status"`, `"machines":[{"name":"lifecycle","field":"nope"`),
		r(`"machines":[{"name":"lifecycle","field":"status"`, `"machines":[{"name":"","field":"status"`),
		r(`"machines":[{"name":"lifecycle","field":"status"`, `"machines":[{"name":"lifecycle","field":"status","zz":1`),
		r(`"machines":[{"name":"lifecycle","field":"status"`, `"machines":null,"machines":[{"name":"lifecycle","field":"status"`),
		r(`"fingerprint"`, `"imported":["gov:A.B"],"fingerprint"`),
		r(`"fingerprint"`, `"imported":[""],"fingerprint"`),
		r(`"fingerprint"`, `"imported":"gov:A.B","fingerprint"`),
		r(`"names":[{"name":"Customer","target":"Ordering.Customer"}`, `"names":[{"name":"Customer","target":"gov:A.B"}`),
	}
}

// machineLoads writes load lines for the machine documents.
func (c *tsCorpus) machineLoads(t *testing.T) {
	t.Helper()
	golden, err := os.ReadFile(filepath.Join("testdata", "eval", "checkout", "bundle.json.golden"))
	require.NoError(t, err)
	docs := evalMachineDocs(string(golden))
	both := strings.Replace(strings.Replace(string(golden), `"fingerprint"`, `"imported":["gov:A.B"],"fingerprint"`, 1),
		`"names":[{"name":"Customer","target":"Ordering.Customer"}`, `"names":[{"name":"Customer","target":"gov:A.B"}`, 1)
	docs = append(docs, both)
	loaded := 0
	for _, d := range docs {
		want := map[string]any{"ok": false}
		if ev, err := evalrt.Load([]byte(d)); err == nil {
			loaded++
			want = map[string]any{"ok": true, "objects": ev.Objects(), "cases": len(ev.Cases())}
		}
		c.line(map[string]any{"call": "load", "doc": d, "want": want})
	}
	require.Positive(t, loaded)
	require.Less(t, loaded, len(docs))
}
