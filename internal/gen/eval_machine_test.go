package gen

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/expr"
	"github.com/SandwichLabs/domainforge/internal/gen/evalrt"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// evalSimRuns is how many random simulations each machine gets: a few in
// task check, many more under the eval-ts gate or the property tests.
func evalSimRuns() int {
	if os.Getenv("DOMAINFORGE_EVAL_TS") == "1" || os.Getenv("DF_PROPERTY") == "full" {
		return 1500
	}
	return 120
}

// evalSimCase is one random simulation: its inputs for the evaluator and
// for model.Simulate.
type evalSimCase struct {
	machine string
	from    string
	states  map[string]string
	state   map[string]any
	events  []evalrt.SimEvent
}

// evalEventNames are the names a random event takes: each transition's
// event as written and as qualified, another object's name, a name that
// resolves to nothing, and the imported objects' names (imported).
func evalEventNames(r *model.Resolution, c *model.Context, o *model.Object, imported []string) []string {
	names := append([]string{"Nope", c.Name + ".Nope", o.Name}, imported...)
	for _, m := range o.Machines {
		for _, t := range m.Transitions {
			names = append(names, t.Event)
			if tg := r.Object(o, t.Event); tg != nil {
				names = append(names, r.ExprName(tg))
			}
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// evalSimBases are the objects a random simulation starts from: empty,
// each rule case's payload, every case's keys in one (the first passing
// case's value of each) thrice; then that one with each string field an
// effect sets at 40,000 bytes, one at a time and thrice each, so an
// effect that doubles it passes the payload limits (too_large).
func evalSimBases(o *model.Object) []map[string]any {
	bases := []map[string]any{{}}
	merged := map[string]any{}
	for _, rl := range o.Rules {
		for _, tc := range rl.Tests {
			bases = append(bases, model.PayloadOrEmpty(tc.Payload))
			for k, v := range model.PayloadOrEmpty(tc.Payload) {
				if _, ok := merged[k]; !ok && tc.Expect == "pass" {
					merged[k] = v
				}
			}
		}
	}
	bases = append(bases, merged, merged, merged)
	var grown []string
	for _, m := range o.Machines {
		for _, t := range m.Transitions {
			for _, name := range t.EffectFields() {
				if f := model.FieldNamed(o, name); f != nil && f.Type == "string" && name != m.Field {
					grown = append(grown, name)
				}
			}
		}
	}
	slices.Sort(grown)
	for _, name := range slices.Compact(grown) {
		big, _ := model.ClonePayload(merged).(map[string]any)
		big[name] = strings.Repeat("x", 40_000)
		bases = append(bases, big, big, big)
	}
	return bases
}

func evalRandomSim(r *model.Resolution, c *model.Context, o *model.Object, bases []map[string]any, imported []string, rnd *rand.Rand) evalSimCase {
	m := o.Machines[rnd.IntN(len(o.Machines))]
	sc := evalSimCase{machine: m.Name, states: map[string]string{}}
	for _, mm := range o.Machines {
		if rnd.IntN(3) != 0 || len(mm.States) == 0 {
			continue // its initial state
		}
		st := mm.States[rnd.IntN(len(mm.States))].Name
		if mm == m && rnd.IntN(2) == 0 {
			sc.from = st
			continue
		}
		sc.states[mm.Name] = st
	}
	base := bases[rnd.IntN(len(bases))]
	muts := evalMutations(o, base, rnd, 1)
	sc.state = muts[rnd.IntN(len(muts))]
	if rnd.IntN(4) == 0 {
		sc.state = base
	}
	names := evalEventNames(r, c, o, imported)
	for range 1 + rnd.IntN(6) {
		name := names[rnd.IntN(len(names))]
		var payload map[string]any
		if tg := r.Object(o, name); tg != nil && rnd.IntN(4) != 0 {
			ms := evalMutations(tg, map[string]any{}, rnd, 2)
			payload = ms[rnd.IntN(len(ms))]
		}
		sc.events = append(sc.events, evalrt.SimEvent{Name: name, Payload: payload})
	}
	return sc
}

// errEvaluatorOnly is an input only the evaluator refuses (a status value
// that names no state, or several): model.Simulate never reads one.
var errEvaluatorOnly = errors.New("refused by the evaluator only")

// evalOracleSim is machine simulate's answer: the op's payload checks,
// then model.Simulate with the states as From and Starts.
func evalOracleSim(t *testing.T, or *evalOracle, c *model.Context, o *model.Object, sc evalSimCase) (model.SimOutput, error) {
	t.Helper()
	m := model.MachineNamed(o, sc.machine)
	in := model.SimInput{From: sc.from, Starts: sc.states, Object: evalWireModel(t, sc.state)}
	if in.From == "" {
		in.From = sc.states[sc.machine] // Simulate reads the followed machine's state from From only
	}
	// A status value names a state (the evaluator's reading, which
	// model.Simulate has not): given to Simulate as From or in Starts.
	starts := map[string]string{}
	for k, v := range sc.states {
		starts[k] = v
	}
	in.Starts = starts
	for _, mm := range o.Machines {
		given := starts[mm.Name]
		if mm == m {
			given = in.From
		}
		v, has := in.Object[mm.Field]
		if given != "" || mm.Field == "" || !has {
			continue
		}
		s, _ := v.(string)
		var named []string
		for _, st := range mm.States {
			if _, isStr := v.(string); isStr && model.StateValue(o, mm, st.Name) == s {
				named = append(named, st.Name)
			}
		}
		if len(named) != 1 {
			return model.SimOutput{}, errEvaluatorOnly
		}
		if mm == m {
			in.From = named[0]
		} else {
			starts[mm.Name] = named[0]
		}
	}
	for _, ev := range sc.events {
		var pl map[string]any
		if ev.Payload != nil {
			pl = evalWireModel(t, ev.Payload)
		}
		in.Events = append(in.Events, model.SimEvent{Name: ev.Name, Payload: pl})
	}
	for _, ev := range in.Events {
		if err := model.CheckPayload(ev.Payload, "event"); err != nil {
			return model.SimOutput{}, err
		}
		tg := or.r.Object(o, ev.Name)
		if tg == nil || ev.Payload == nil || or.r.ImportOf(tg) != nil || or.r.ContextOf(tg) == nil {
			continue
		}
		if _, err := or.sc.Coerce(model.ExprType{Kind: model.ExprObject, Object: or.r.ContextOf(tg).Name + "." + tg.Name}, ev.Payload, "event"); err != nil {
			return model.SimOutput{}, err
		}
	}
	return model.Simulate(context.Background(), or.p, or.sc, c, o, m, in)
}

// evalWireOf is a DomainForge output value in the evaluator's wire form
// (an int past ±(2^53 − 1) as its digits), as JSON.
func evalWireOf(t *testing.T, v any) string {
	t.Helper()
	var conv func(any) any
	conv = func(v any) any {
		switch x := v.(type) {
		case int64:
			if x > 1<<53-1 || x < -(1<<53-1) {
				b, _ := json.Marshal(x)
				return string(b)
			}
		case []any:
			out := make([]any, len(x))
			for i, e := range x {
				out[i] = conv(e)
			}
			return out
		case map[string]any:
			out := map[string]any{}
			for k, e := range x {
				out[k] = conv(e)
			}
			return out
		}
		return v
	}
	b, err := json.Marshal(conv(v))
	require.NoError(t, err)
	return string(b)
}

func evalJSONOf(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return string(b)
}

// evalStepUnsure reports a step the comparison stops at: the evaluator
// refused something in it, or either side ran past a limit.
func evalStepUnsure(ws model.SimStep, gs evalrt.StepResult) bool {
	for _, p := range gs.Machines {
		for _, c := range p.Candidates {
			if c.Error != nil && (c.Error.Kind == evalrt.KindUnsupported || c.Error.Kind == evalrt.KindTooCostly) {
				return true
			}
		}
	}
	for _, r := range gs.Rules {
		if r.Result == evalrt.ResultUnsupported || r.Was == evalrt.ResultUnsupported || (r.Error != nil && r.Error.Kind == evalrt.KindTooCostly) {
			return true
		}
	}
	for _, c := range ws.Candidates {
		if skipped(c.Error) {
			return true
		}
	}
	for _, r := range ws.Rules {
		if skipped(r.Error) {
			return true
		}
	}
	return false
}

// T1: Simulate against model.Simulate on every machine of every fixture,
// over random states, start states and event sequences with random
// payloads (absent fields, nulls, wrong types): the same whole-call
// failures, and the same steps, changes, rules and end, through the
// projection of docs/project-behaviour.md, Machines outside DomainForge.
// Across the fixtures the runs reach every outcome and reason, and rule
// changes in several fixtures.
func TestEval_SimulateAgreesWithModel(t *testing.T) {
	t.Parallel()
	totals := map[string]int{}
	for _, fx := range evalFixtures(t) {
		t.Run(fx.name, func(t *testing.T) {
			ev, _ := evalBundle(t, fx.p)
			or := newEvalOracle(t, fx.p)
			imported := evalImportedNames(fx.p)
			rnd := rand.New(rand.NewPCG(5, 7))
			runs, failed, steps, unsure, changes, ruleChanges, evalOnly := 0, 0, 0, 0, 0, 0, 0
			seen := map[string]int{}
			for _, c := range fx.p.Contexts {
				for _, o := range c.Objects {
					if len(o.Machines) == 0 {
						continue
					}
					bases := evalSimBases(o)
					for range evalSimRuns() * len(o.Machines) {
						sc := evalRandomSim(or.r, c, o, bases, imported, rnd)
						want, werr := evalOracleSim(t, or, c, o, sc)
						in := evalrt.SimInput{Object: c.Name + "." + o.Name, Machine: sc.machine, From: sc.from, States: sc.states, State: evalWire(t, sc.state)}
						for _, e := range sc.events {
							var pl map[string]any
							if e.Payload != nil {
								pl = evalWire(t, e.Payload)
							}
							in.Events = append(in.Events, evalrt.SimEvent{Name: e.Name, Payload: pl})
						}
						got, gerr := ev.Simulate(in)
						var xe *evalrt.Error
						if errors.As(gerr, &xe) && (xe.Kind == evalrt.KindUnsupported || xe.Kind == evalrt.KindTooCostly) {
							unsure++
							continue
						}
						if errors.Is(werr, errEvaluatorOnly) {
							require.Error(t, gerr, "%s %+v", o.Name, sc)
							evalOnly++
							continue
						}
						if werr != nil && skipped(werr.Error()) {
							unsure++
							continue
						}
						runs++
						require.Equal(t, werr != nil, gerr != nil, "%s %+v: %v / %v", o.Name, sc, werr, gerr)
						if werr != nil {
							failed++
							continue
						}
						evalCompareSim(t, o, sc, want, got, &steps, &unsure, &changes, &ruleChanges)
						for _, s := range got.Steps {
							for _, p := range s.Machines {
								seen["outcome "+p.Outcome]++
								seen["reason "+p.Reason]++
							}
						}
					}
				}
			}
			t.Logf("%s: %d runs (%d failed whole, %d refused by the evaluator only), %d steps compared, %d changes, %d rule changes, %d unsure", fx.name, runs, failed, evalOnly, steps, changes, ruleChanges, unsure)
			t.Logf("%s: %v", fx.name, seen)
			for k, n := range seen {
				totals[k] += n
			}
			totals["steps"] += steps
			totals["rule changes"] += ruleChanges
			if ruleChanges > 0 {
				totals["fixtures with rule changes"]++
			}
		})
	}
	t.Logf("totals %v", totals)
	// Minimums at the default 120 runs a machine (more under the gates).
	for k, least := range map[string]int{
		"steps": 5000, "rule changes": 30, "fixtures with rule changes": 3,
		"outcome fired": 500, "outcome rejected": 500, "outcome blocked": 500, "outcome unknown": 500,
		"reason fired": 500, "reason no_transition": 500, "reason unknown_event": 500, "reason no_guard_passed": 10,
		"reason guard_error": 100, "reason effect_error": 100, "reason machine_refused": 50,
		"reason unsupported": 10, "reason too_large": 5,
	} {
		assert.GreaterOrEqual(t, totals[k], least, "the random runs reach %s", k)
	}
}

// evalRuleRow is a rule result as the comparison sees it.
type evalRuleRow struct{ id, result, was string }

func evalWantRules(rs []model.SimRuleResult, unsup map[string]bool) []evalRuleRow {
	var out []evalRuleRow
	for _, r := range rs {
		if !unsup[r.Rule] {
			out = append(out, evalRuleRow{r.Rule, r.Result, r.Was})
		}
	}
	return out
}

func evalGotRules(rs []evalrt.RuleChange, unsup map[string]bool) []evalRuleRow {
	var out []evalRuleRow
	for _, r := range rs {
		was := r.Was
		if was == evalrt.ResultUnchecked {
			was = "" // machine simulate leaves was out
		}
		if !unsup[r.ID] {
			out = append(out, evalRuleRow{r.ID, r.Result, was})
		}
	}
	return out
}

// evalCompareStep compares one step's machines and changes.
func evalCompareStep(t *testing.T, sc evalSimCase, w model.SimStep, g evalrt.StepResult, msg []any) {
	t.Helper()
	require.NotEmpty(t, g.Machines)
	f := g.Machines[0]
	require.Equal(t, sc.machine, f.Machine)
	require.Equal(t, []string{w.Outcome, w.From, w.To, w.Fired}, []string{g.Outcome, f.From, f.To, f.Fired}, msg...)
	require.Len(t, f.Candidates, len(w.Candidates), msg...)
	for j, wc := range w.Candidates {
		gc := f.Candidates[j]
		require.Equal(t, []string{wc.Transition, wc.To, wc.Result}, []string{gc.Transition, gc.To, gc.Result}, msg...)
	}
	require.Len(t, g.Machines[1:], len(w.Others), msg...)
	for j, wo := range w.Others {
		gm := g.Machines[j+1]
		require.Equal(t, []string{wo.Machine, wo.From, wo.To, wo.Outcome, wo.Fired},
			[]string{strings.SplitN(wo.Machine, "#", 2)[0] + "#" + gm.Machine, gm.From, gm.To, gm.Outcome, gm.Fired}, msg...)
	}
	taken := w.Outcome == model.SimFired || slices.ContainsFunc(w.Others, func(x model.SimOther) bool { return x.Outcome == model.SimFired })
	require.Equal(t, taken, g.Taken, msg...)
	require.Len(t, g.Changes, len(w.Changes), msg...)
	for j, wc := range w.Changes {
		gc := g.Changes[j]
		before, after := evalJSONOf(t, gc.Before), evalJSONOf(t, gc.After)
		if gc.Clipped != nil && gc.Clipped.Before != nil {
			before = evalJSONOf(t, *gc.Clipped.Before)
		}
		if gc.Clipped != nil && gc.Clipped.After != nil {
			after = evalJSONOf(t, *gc.Clipped.After)
		}
		require.Equal(t, []any{wc.Path, evalWireOf(t, wc.Before), evalWireOf(t, wc.After), wc.Truncated}, []any{gc.Path, before, after, gc.Truncated}, msg...)
	}
}

func evalCompareSim(t *testing.T, o *model.Object, sc evalSimCase, want model.SimOutput, got evalrt.SimResult, steps, unsure, nChanges, nRules *int) {
	t.Helper()
	msg := func(i int) []any { return []any{"%s %+v step %d", o.Name, sc, i} }
	require.Len(t, got.Steps, len(want.Steps))
	assert.Equal(t, want.Start, got.Start, msg(-1)...)
	unsup := map[string]bool{} // rules the evaluator refuses
	for _, r := range got.StartRules {
		if r.Result == evalrt.ResultUnsupported {
			unsup[r.ID] = true
		}
	}
	require.Equal(t, evalWantRules(want.StartRules, unsup), evalGotRules(got.StartRules, unsup), msg(-1)...)
	for i, w := range want.Steps {
		g := got.Steps[i]
		if evalStepUnsure(w, g) {
			*unsure++
			return // what follows may build on a refused value
		}
		*steps++
		*nChanges += len(w.Changes)
		evalCompareStep(t, sc, w, g, msg(i))
		wr := evalWantRules(w.Rules, unsup)
		*nRules += len(wr)
		require.Equal(t, wr, evalGotRules(g.Rules, unsup), msg(i)...)
	}
	assert.Equal(t, []any{want.Final, want.Terminal, want.Completed}, []any{got.Final, got.Terminal, got.Completed}, msg(-1)...)
	require.Equal(t, evalWireOf(t, want.Object), evalJSONOf(t, got.State), msg(-1)...)
	var wu, gu []string
	for _, u := range want.Unchecked {
		wu = append(wu, u.Rule+":"+strings.Join(u.Missing, ","))
	}
	for _, u := range got.Unchecked {
		gu = append(gu, u.ID+":"+strings.Join(u.Missing, ","))
	}
	require.Equal(t, wu, gu, msg(-1)...)
}

func evalMachinesFixture(t *testing.T) *model.Project {
	t.Helper()
	data, err := os.ReadFile("testdata/eval/machines.yaml")
	require.NoError(t, err)
	return projectFrom(t, string(data))
}

// The machine fixture is a valid model (no errors), so a bundle is
// written for it.
func TestEval_MachinesFixtureIsValid(t *testing.T) {
	t.Parallel()
	for _, pr := range model.Validate(context.Background(), evalMachinesFixture(t), model.Options{Expressions: expr.New()}) {
		assert.NotEqual(t, "error", string(pr.Severity), "%s %s", pr.Code, pr.Message)
	}
}

// The edges the semantics doc names, each against model.Simulate and
// with the reason the evaluator gives.
func TestEval_SimulateEdges(t *testing.T) {
	t.Parallel()
	p := evalMachinesFixture(t)
	ev, _ := evalBundle(t, p)
	or := newEvalOracle(t, p)
	c := p.Contexts[0]
	acct := model.ObjectNamed(c, "Account")
	full := map[string]any{"balance": int64(5), "limit": int64(2), "a": "x", "b": "y", "tags": []any{"t"},
		"total": map[string]any{"amount": int64(5), "cur": "EUR"}, "big": int64(1) << 61, "x": 1.5, "s": strings.Repeat("é", 60)}
	pay := func(n int64) evalrt.SimEvent {
		return evalrt.SimEvent{Name: "Pay", Payload: map[string]any{"amount": n}}
	}
	ev0 := func(name string) evalrt.SimEvent { return evalrt.SimEvent{Name: name} }
	cases := []struct {
		name    string
		obj     *model.Object
		machine string
		state   map[string]any
		events  []evalrt.SimEvent
		reasons []string // the followed machine's, per step
	}{
		{"both machines take Pay", acct, "lifecycle", full, []evalrt.SimEvent{pay(10)}, []string{"fired"}},
		{"phases refuses: none moves", acct, "lifecycle", full, []evalrt.SimEvent{pay(3)}, []string{"machine_refused"}},
		{"the second candidate fires", acct, "lifecycle", full, []evalrt.SimEvent{pay(-1)}, []string{"machine_refused"}},
		{"a rejecting machine refuses", acct, "phases", full, []evalrt.SimEvent{ev0("Tick")}, []string{"machine_refused"}},
		{"swap", acct, "lifecycle", full, []evalrt.SimEvent{ev0("Swap"), ev0("Swap")}, []string{"fired", "fired"}},
		{"clipped and grown past the limits", acct, "lifecycle", full, []evalrt.SimEvent{ev0("Grow"), ev0("Grow"), ev0("Grow"), ev0("Grow"), ev0("Grow"), ev0("Grow"), ev0("Grow"), ev0("Grow"), ev0("Grow"), ev0("Grow"), ev0("Grow")},
			[]string{"fired", "fired", "fired", "fired", "fired", "fired", "fired", "fired", "fired", "too_large", "too_large"}},
		{"an erring guard stops the event", acct, "lifecycle", map[string]any{"balance": int64(1), "limit": int64(0)}, []evalrt.SimEvent{ev0("Bad")}, []string{"guard_error"}},
		{"an erring effect", acct, "lifecycle", full, []evalrt.SimEvent{ev0("Note")}, []string{"effect_error"}},
		{"a note sets a field a rule reads", acct, "lifecycle", full, []evalrt.SimEvent{{Name: "Note", Payload: map[string]any{"text": ""}}}, []string{"fired"}},
		{"NaN", acct, "lifecycle", full, []evalrt.SimEvent{ev0("Nan")}, []string{"effect_error"}},
		{"overflow", acct, "lifecycle", full, []evalrt.SimEvent{ev0("Big"), ev0("Big"), ev0("Big")}, []string{"fired", "effect_error", "effect_error"}},
		{"an unknown event", acct, "lifecycle", full, []evalrt.SimEvent{ev0("Nope"), ev0("Mx.Money")}, []string{"unknown_event", "no_transition"}},
		{"condo: the first guard that passes", model.ObjectNamed(c, "Project"), "lifecycle",
			map[string]any{"unitCount": int64(10), "disclosureSummaryFiled": true, "propertyReportPrepared": true, "daysBeforeFirstOffering": int64(30), "waterCertObtained": false},
			[]evalrt.SimEvent{ev0("Advance"), ev0("Advance"), ev0("Advance"), ev0("Advance")}, []string{"fired", "no_guard_passed", "no_guard_passed", "no_guard_passed"}},
		{"condo: straight to offering", model.ObjectNamed(c, "Project"), "lifecycle",
			map[string]any{"unitCount": int64(10), "disclosureSummaryFiled": true, "propertyReportPrepared": true, "daysBeforeFirstOffering": int64(120), "waterCertObtained": false},
			[]evalrt.SimEvent{ev0("Advance"), ev0("Advance"), ev0("Advance")}, []string{"fired", "fired", "no_transition"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sc := evalSimCase{machine: tc.machine, state: tc.state, events: tc.events}
			want, werr := evalOracleSim(t, or, c, tc.obj, sc)
			require.NoError(t, werr)
			in := evalrt.SimInput{Object: "Mx." + tc.obj.Name, Machine: tc.machine, State: evalWire(t, tc.state)}
			for _, e := range tc.events {
				var pl map[string]any
				if e.Payload != nil {
					pl = evalWire(t, e.Payload)
				}
				in.Events = append(in.Events, evalrt.SimEvent{Name: e.Name, Payload: pl})
			}
			got, err := ev.Simulate(in)
			require.NoError(t, err)
			var reasons []string
			for _, s := range got.Steps {
				reasons = append(reasons, s.Machines[0].Reason)
			}
			assert.Equal(t, tc.reasons, reasons)
			var n1, n2, n3, n4 int
			evalCompareSim(t, tc.obj, sc, want, got, &n1, &n2, &n3, &n4)
			assert.Zero(t, n2, "nothing unsure")
		})
	}

	// The clip: a long value is shown cut, as DomainForge cuts it, beside
	// the full value.
	got, err := ev.Simulate(evalrt.SimInput{Object: "Mx.Account", State: evalWire(t, full), Events: []evalrt.SimEvent{ev0("Grow"), ev0("Grow")}})
	require.NoError(t, err)
	var clipped *evalrt.Change
	for i, ch := range got.Steps[1].Changes {
		if ch.Path == "s" {
			clipped = &got.Steps[1].Changes[i]
		}
	}
	require.NotNil(t, clipped)
	require.True(t, clipped.Truncated)
	require.NotNil(t, clipped.Clipped.After)
	assert.Contains(t, *clipped.Clipped.After, "… (truncated: 482 bytes)")
	assert.Equal(t, strings.Repeat("é", 240), clipped.After)

	// A status value names its state by StateValue: On_Hold is OnHold.
	st, err := ev.Step("Mx.Account", evalWire(t, map[string]any{"status": "On_Hold", "balance": int64(0)}), "Tick", nil, evalrt.StepOptions{})
	require.NoError(t, err)
	assert.Equal(t, "Open", st.States["lifecycle"])
	assert.Equal(t, "open", st.State["status"])
	for _, bad := range []any{"OnHold", "on_hold", int64(1), nil} {
		_, err = ev.Step("Mx.Account", map[string]any{"status": bad}, "Tick", nil, evalrt.StepOptions{})
		var xe *evalrt.Error
		require.ErrorAs(t, err, &xe, "%v", bad)
		assert.Equal(t, evalrt.KindBadValue, xe.Kind)
	}
	// Whole-call refusals; the call's budget (a guard building a 60 KB
	// string on each of 1000 events).
	heavy := func(n int) []evalrt.SimEvent {
		out := make([]evalrt.SimEvent, n)
		for i := range out {
			out[i] = ev0("Heavy")
		}
		return out
	}
	_, err = ev.Simulate(evalrt.SimInput{Object: "Mx.Account", State: map[string]any{"balance": int64(1), "s": strings.Repeat("x", 30_000)}, Events: heavy(100)})
	require.NoError(t, err, "6,000,000 steps in all is within the budget")
	for _, tc := range []struct {
		in   evalrt.SimInput
		kind string
	}{
		{evalrt.SimInput{Object: "Mx.Shared", Events: []evalrt.SimEvent{ev0("Tick")}}, evalrt.KindUnsupported},
		{evalrt.SimInput{Object: "Mx.Money"}, evalrt.KindUnsupported},
		{evalrt.SimInput{Object: "Mx.Account", Events: make([]evalrt.SimEvent, 1001)}, evalrt.KindTooLarge},
		{evalrt.SimInput{Object: "Mx.Account", Events: []evalrt.SimEvent{ev0("")}}, evalrt.KindBadValue},
		{evalrt.SimInput{Object: "Mx.Account", Machine: "nope"}, evalrt.KindBadValue},
		{evalrt.SimInput{Object: "Mx.Account", States: map[string]string{"nope": "A"}}, evalrt.KindBadValue},
		{evalrt.SimInput{Object: "Mx.Account", From: "Nowhere"}, evalrt.KindBadValue},
		{evalrt.SimInput{Object: "Mx.Account", Events: []evalrt.SimEvent{{Name: "Pay", Payload: map[string]any{"amount": "x"}}}}, evalrt.KindBadValue},
		{evalrt.SimInput{Object: "Mx.Account", State: map[string]any{"balance": "x"}}, evalrt.KindBadValue},
		{evalrt.SimInput{Object: "Mx.Account", State: map[string]any{"s": strings.Repeat("x", 70_000)}}, evalrt.KindTooLarge},
		{evalrt.SimInput{Object: "Mx.Account", State: map[string]any{"balance": int64(1), "s": strings.Repeat("x", 30_000)}, Events: heavy(1000)}, evalrt.KindTooCostly},
		// No JSON holds a NaN or an infinity, so no state or payload
		// DomainForge reads does: refused under any key, at any depth.
		{evalrt.SimInput{Object: "Mx.Account", State: map[string]any{"x": math.NaN()}, Events: []evalrt.SimEvent{ev0("Tick")}}, evalrt.KindBadValue},
		{evalrt.SimInput{Object: "Mx.Account", State: map[string]any{"zz": []any{map[string]any{"k": math.Inf(1)}}}}, evalrt.KindBadValue},
		{evalrt.SimInput{Object: "Mx.Account", Events: []evalrt.SimEvent{{Name: "Nope", Payload: map[string]any{"q": math.Inf(-1)}}}}, evalrt.KindBadValue},
		{evalrt.SimInput{Object: "Mx.Account", Events: []evalrt.SimEvent{{Name: "Pay", Payload: map[string]any{"amount": int64(1), "zz": []any{float32(math.NaN())}}}}}, evalrt.KindBadValue},
		// The order of the whole-call refusals (docs/project-behaviour.md,
		// Machines outside DomainForge): each pair below is two faults.
		{evalrt.SimInput{Object: "Mx.Shared", Events: make([]evalrt.SimEvent, 1001)}, evalrt.KindUnsupported},
		{evalrt.SimInput{Object: "Mx.Account", State: map[string]any{"x": math.NaN()}, Events: make([]evalrt.SimEvent, 1001)}, evalrt.KindTooLarge},
		{evalrt.SimInput{Object: "Mx.Account", Machine: "nope", Events: make([]evalrt.SimEvent, 1001)}, evalrt.KindTooLarge},
		{evalrt.SimInput{Object: "Mx.Account", State: map[string]any{"s": strings.Repeat("x", 70_000)}, Events: []evalrt.SimEvent{ev0("")}}, evalrt.KindTooLarge},
		{evalrt.SimInput{Object: "Mx.Account", Events: []evalrt.SimEvent{ev0(""), {Name: "Note", Payload: map[string]any{"text": strings.Repeat("x", 70_000)}}}}, evalrt.KindBadValue},
		{evalrt.SimInput{Object: "Mx.Account", Events: []evalrt.SimEvent{{Name: "Note", Payload: map[string]any{"text": strings.Repeat("x", 70_000)}}, ev0("")}}, evalrt.KindTooLarge},
		{evalrt.SimInput{Object: "Mx.Account", Machine: "nope", Events: []evalrt.SimEvent{ev0("")}}, evalrt.KindBadValue},
		{evalrt.SimInput{Object: "Mx.Account", Machine: "nope", State: map[string]any{"x": math.Inf(1)}}, evalrt.KindBadValue},
	} {
		_, err := ev.Simulate(tc.in)
		var xe *evalrt.Error
		require.ErrorAs(t, err, &xe, "%+v", tc.in)
		assert.Equal(t, tc.kind, xe.Kind, "%+v: %v", tc.in, err)
	}
	_, err = ev.Simulate(evalrt.SimInput{Object: "Mx.Nope"})
	require.Error(t, err)
}

// Step and Simulate never change their inputs.
func TestEval_SimulateLeavesInputs(t *testing.T) {
	t.Parallel()
	ev, _ := evalBundle(t, evalMachinesFixture(t))
	state := map[string]any{"balance": int64(5), "tags": []any{"t"}, "total": map[string]any{"amount": int64(5), "cur": "EUR"}}
	payload := map[string]any{"amount": int64(10)}
	before := evalJSONOf(t, []any{state, payload})
	st, err := ev.Step("Mx.Account", state, "Pay", payload, evalrt.StepOptions{})
	require.NoError(t, err)
	require.True(t, st.Taken)
	_, err = ev.Step("Mx.Account", state, "Grow", nil, evalrt.StepOptions{})
	require.NoError(t, err)
	assert.Equal(t, before, evalJSONOf(t, []any{state, payload}))
	// A second step from the first's state and states continues from
	// there: phases is in P1, which has no Pay, so it refuses and none
	// moves.
	st2, err := ev.Step("Mx.Account", st.State, "Pay", payload, evalrt.StepOptions{States: st.States})
	require.NoError(t, err)
	assert.False(t, st2.Taken)
	assert.Equal(t, "rejected", st2.Machines[1].Outcome)
	assert.Equal(t, int64(15), st2.State["balance"])
}

// An example is emitted only when DomainForge's step is authoritative:
// not when the machine followed, or another machine that takes part in
// the event, has a candidate DomainForge decided past its cost or time
// limit (the others' notes never carry the error).
func TestEval_ExamplesSkipCostlyOthers(t *testing.T) {
	t.Parallel()
	ten := "[0, 1, 2, 3, 4, 5, 6, 7, 8, 9]"
	costly := "true"
	for _, v := range []string{"a", "b", "c", "d", "e", "f"} {
		costly = ten + ".all(" + v + ", " + costly + ")"
	}
	p := projectFrom(t, `contexts:
  - name: Cx
    objects:
      - {name: Tick, kind: event}
      - {name: Tock, kind: event}
      - name: Thing
        kind: aggregate
        fields:
          - {name: id, type: uuid, identity: true}
          - {name: sa, type: string}
          - {name: sb, type: string}
        machines:
          - name: a
            field: sa
            states: [{name: A0, initial: true}, {name: A1}]
            transitions:
              - {from: A0, to: A1, event: Tick}
              - {from: A0, to: A1, event: Tock}
          - name: b
            field: sb
            states: [{name: B0, initial: true}, {name: B1}]
            transitions:
              - {from: B0, to: B1, event: Tick, guard: "`+costly+`"}
`)
	ev, _ := evalBundle(t, p)
	var got []string
	for _, x := range ev.MachineExamples() {
		got = append(got, x.Machine+" "+x.From+" "+x.Event)
	}
	// a on Tick is decided by b's costly guard; b's own is costly; a on
	// Tock is DomainForge's own answer.
	assert.Equal(t, []string{"a A0 Tock"}, got)
}
