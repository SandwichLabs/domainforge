package gen

import (
	"bytes"
	"encoding/json"
	"errors"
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
	for _, cx := range p.Contexts {
		for _, o := range cx.Objects {
			if len(o.Machines) == 0 {
				continue
			}
			bases := []map[string]any{{}}
			for _, rl := range o.Rules {
				for _, tc := range rl.Tests {
					bases = append(bases, model.PayloadOrEmpty(tc.Payload))
				}
			}
			for range n * len(o.Machines) {
				c.simulate(id, cx.Name+"."+o.Name, evalRandomSim(r, cx, o, bases, c.rnd))
			}
		}
	}
}

// machineEdges writes the edge simulations of the machine fixture (the
// ones TestEval_SimulateEdges checks against model.Simulate) and the
// whole-call refusals.
func (c *tsCorpus) machineEdges(id string) {
	c.t.Helper()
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
	c.simulate(id, "Mx.Project", evalSimCase{state: map[string]any{"unitCount": int64(10), "disclosureSummaryFiled": true, "propertyReportPrepared": true,
		"daysBeforeFirstOffering": int64(120), "waterCertObtained": false}, events: ev("Advance", "Advance", "Advance", "Advance")})
	many := make([]evalrt.SimEvent, 1001)
	for i := range many {
		many[i] = evalrt.SimEvent{Name: "Tick"}
	}
	c.simulate(id, "Mx.Account", evalSimCase{events: many})
}
