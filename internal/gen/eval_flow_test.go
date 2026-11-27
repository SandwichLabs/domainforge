package gen

import (
	"context"
	"encoding/json"
	"errors"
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

func evalFlowsFixture(t *testing.T) *model.Project {
	t.Helper()
	data, err := os.ReadFile("testdata/eval/flows.yaml")
	require.NoError(t, err)
	return projectFrom(t, string(data))
}

// The flow fixture is a valid model (no errors), so a bundle is written
// for it.
func TestEval_FlowsFixtureIsValid(t *testing.T) {
	for _, pr := range model.Validate(context.Background(), evalFlowsFixture(t), model.Options{Expressions: expr.New()}) {
		assert.NotEqual(t, "error", string(pr.Severity), "%s %s", pr.Code, pr.Message)
	}
}

// evalFlowFixtures are the fixtures with flows: every eval fixture, the
// flow fixture and the lock fixtures.
func evalFlowFixtures(t *testing.T) []evalFixture {
	t.Helper()
	out := append(evalFixtures(t), evalFixture{"eval/flows.yaml", evalFlowsFixture(t)})
	for _, name := range []string{"tla/locks.yaml", "tla/locks3.yaml"} {
		data, err := os.ReadFile("testdata/" + name)
		require.NoError(t, err)
		out = append(out, evalFixture{name, projectFrom(t, string(data))})
	}
	return out
}

// evalFlowCase is one flow run's input, as the evaluator takes it (wire
// values, by name) and as model.RunFlow does.
type evalFlowCase struct {
	in  evalrt.FlowInput
	run model.FlowRunInput
	// raw are the payload values the case was made from (the T2 corpus
	// writes them in its typed form): objects, payloads and failure
	// payloads by name, and the interruption's.
	raw struct {
		objects, payloads, fpayloads map[string]map[string]any
		interrupt                    map[string]any
	}
}

// evalBases are an object's starting points: {}, its rule cases, and
// their passing cases' values merged.
func evalBases(o *model.Object) []map[string]any {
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
	return append(bases, merged, merged)
}

// evalPayloadFor is a random payload for the event a flow names (nil: none).
func evalPayloadFor(r *model.Resolution, f *model.Flow, event string, rnd *rand.Rand) map[string]any {
	tg := r.FlowObject(f, event)
	if tg == nil {
		return map[string]any{}
	}
	base := map[string]any{}
	for _, fl := range tg.Fields {
		if fl.Type == "integer" {
			base[fl.Name] = int64(rnd.IntN(4))
		}
	}
	ms := evalMutations(tg, base, rnd, 2)
	if rnd.IntN(3) == 0 {
		return base
	}
	return ms[rnd.IntN(len(ms))]
}

func evalRandomFlow(t *testing.T, r *model.Resolution, c *model.Context, f *model.Flow, rnd *rand.Rand) evalFlowCase {
	t.Helper()
	fc := evalFlowCase{
		in: evalrt.FlowInput{Flow: c.Name + "." + f.Name, Objects: map[string]any{}, Payloads: map[string]any{}, Failures: map[string]any{}, FailurePayloads: map[string]any{}},
		run: model.FlowRunInput{Objects: map[string]map[string]any{}, Payloads: map[int]map[string]any{}, Failures: map[int]int{},
			FailurePayloads: map[int]map[string]any{}},
	}
	fc.raw.objects, fc.raw.payloads, fc.raw.fpayloads = map[string]map[string]any{}, map[string]map[string]any{}, map[string]map[string]any{}
	for _, ri := range model.FlowRunInstances(r, f) {
		if ri.Object == nil || rnd.IntN(4) == 0 {
			continue
		}
		bases := evalBases(ri.Object)
		base := bases[rnd.IntN(len(bases))]
		muts := evalMutations(ri.Object, base, rnd, 1)
		obj := muts[rnd.IntN(len(muts))]
		if rnd.IntN(3) == 0 {
			obj = base
		}
		fc.raw.objects[ri.Name] = obj
		fc.in.Objects[ri.Name] = evalWire(t, obj)
		fc.run.Objects[ri.Name] = evalWireModel(t, obj)
	}
	evalRandomStepInputs(t, r, f, rnd, &fc)
	if n := len(f.Interruptions); n > 0 && len(f.Steps) > 0 && rnd.IntN(3) == 0 {
		ii, at := rnd.IntN(n), rnd.IntN(len(f.Steps))
		fc.in.Interrupt = &evalrt.FlowInterrupt{When: ii + 1, At: f.Steps[at].Command}
		fc.run.Interrupt = &model.FlowRunInterrupt{Index: ii, At: at}
		if f.Interruptions[ii].Event != "" && rnd.IntN(2) == 0 {
			p := evalPayloadFor(r, f, f.Interruptions[ii].Event, rnd)
			fc.raw.interrupt = p
			fc.in.Interrupt.Payload = evalWire(t, p)
			fc.run.Interrupt.Payload = evalWireModel(t, p)
		}
	}
	for _, in := range model.Held(f) {
		if rnd.IntN(3) == 0 {
			fc.in.Held = append(fc.in.Held, in.Name)
			fc.run.Held = append(fc.run.Held, in.Name)
		}
	}
	return fc
}

// evalRandomStepInputs adds random step payloads, failure choices (by
// when or number) and failure payloads to fc.
func evalRandomStepInputs(t *testing.T, r *model.Resolution, f *model.Flow, rnd *rand.Rand, fc *evalFlowCase) {
	t.Helper()
	for i, s := range f.Steps {
		if s.Event != "" && rnd.IntN(5) != 0 {
			p := evalPayloadFor(r, f, s.Event, rnd)
			fc.raw.payloads[s.Command] = p
			fc.in.Payloads[s.Command] = evalWire(t, p)
			fc.run.Payloads[i] = evalWireModel(t, p)
		}
		if n := len(s.Failures); n > 0 && rnd.IntN(2) == 0 {
			fi := rnd.IntN(n)
			fc.run.Failures[i] = fi
			n := 0
			for _, x := range s.Failures {
				if x.When == s.Failures[fi].When {
					n++
				}
			}
			unique := n == 1
			if unique && rnd.IntN(2) == 0 {
				fc.in.Failures[s.Command] = s.Failures[fi].When
			} else {
				fc.in.Failures[s.Command] = fi + 1
			}
		}
		if n := len(s.Failures); n > 0 && s.Failures[fc.run.Failures[i]].Event != "" && rnd.IntN(2) == 0 {
			p := evalPayloadFor(r, f, s.Failures[fc.run.Failures[i]].Event, rnd)
			fc.raw.fpayloads[s.Command] = p
			fc.in.FailurePayloads[s.Command] = evalWire(t, p)
			fc.run.FailurePayloads[i] = evalWireModel(t, p)
		}
	}
}

// evalOracleFlow is flow simulate's answer: the op's conversions of the
// payloads given (to the events the flow names), then model.RunFlow.
func evalOracleFlow(or *evalOracle, c *model.Context, f *model.Flow, fc evalFlowCase) (model.FlowRunOutput, error) {
	conv := func(event string, p map[string]any) error {
		tg := or.r.FlowObject(f, event)
		if tg == nil || p == nil || or.r.ContextOf(tg) == nil || or.r.ImportOf(tg) != nil {
			return nil
		}
		_, err := or.sc.Coerce(model.ExprType{Kind: model.ExprObject, Object: or.r.ContextOf(tg).Name + "." + tg.Name}, p, "event")
		return err
	}
	for i, s := range f.Steps {
		if p, ok := fc.run.Payloads[i]; ok {
			if err := conv(s.Event, p); err != nil {
				return model.FlowRunOutput{}, err
			}
		}
		if p, ok := fc.run.FailurePayloads[i]; ok {
			if err := conv(s.Failures[fc.run.Failures[i]].Event, p); err != nil {
				return model.FlowRunOutput{}, err
			}
		}
	}
	if it := fc.run.Interrupt; it != nil && it.Payload != nil {
		if err := conv(f.Interruptions[it.Index].Event, it.Payload); err != nil {
			return model.FlowRunOutput{}, err
		}
	}
	return model.RunFlow(context.Background(), or.p, or.sc, c, f, fc.run)
}

// evalRunUnsure reports a run the comparison skips: the evaluator refused
// a guard or an effect, or either side ran past a limit.
func evalRunUnsure(want model.FlowRunOutput, got evalrt.FlowRun) bool {
	data, _ := json.Marshal(got)
	if strings.Contains(string(data), `"kind":"unsupported"`) && !evalOnlyRulesUnsupported(got) {
		return true
	}
	if strings.Contains(string(data), `"kind":"too_costly"`) {
		return true
	}
	wd, _ := json.Marshal(want)
	return skipped(string(wd))
}

// evalOnlyRulesUnsupported reports that what the evaluator refused in a
// run is only rules (which the comparison leaves out), never a guard or
// an effect.
func evalOnlyRulesUnsupported(got evalrt.FlowRun) bool {
	ok := true
	machines := func(ms []evalrt.MachineStep) {
		for _, m := range ms {
			for _, c := range m.Candidates {
				if c.Error != nil && c.Error.Kind == evalrt.KindUnsupported {
					ok = false
				}
			}
		}
	}
	for _, s := range got.Steps {
		machines(s.Machines)
		for _, p := range s.Instances {
			machines(p.Machines)
		}
		if s.Failure != nil {
			for _, d := range s.Failure.Deliveries {
				machines(d.Machines)
			}
		}
	}
	if got.Interruption != nil {
		for _, d := range got.Interruption.Deliveries {
			machines(d.Machines)
		}
	}
	return ok
}

// evalUnsupportedRules are the rules the evaluator refused anywhere in a
// run, by instance and ID.
func evalUnsupportedRules(got evalrt.FlowRun) map[string]bool {
	out := map[string]bool{}
	add := func(inst string, rs []evalrt.RuleChange) {
		for _, r := range rs {
			if r.Result == evalrt.ResultUnsupported || r.Was == evalrt.ResultUnsupported {
				out[r.ID] = true
			}
		}
	}
	for _, in := range got.Instances {
		add(in.Instance, in.StartRules)
	}
	for _, s := range got.Steps {
		add(s.Instance, s.Rules)
		for _, p := range s.Instances {
			add(p.Instance, p.Rules)
		}
		if s.Failure != nil {
			for _, d := range s.Failure.Deliveries {
				add(d.Instance, d.Rules)
			}
		}
	}
	if got.Interruption != nil {
		for _, d := range got.Interruption.Deliveries {
			add(d.Instance, d.Rules)
		}
	}
	return out
}

// evalFlowCompare compares a run with DomainForge's, through the
// projection of docs/project-behaviour.md, Flows outside DomainForge.
func evalFlowCompare(t *testing.T, want model.FlowRunOutput, got evalrt.FlowRun, msg ...any) (nSteps, nDeliveries int) {
	t.Helper()
	unsup := evalUnsupportedRules(got)
	require.Equal(t, []any{want.End, want.At, want.AtStep}, []any{got.Status, got.At, got.AtStep}, msg...)
	require.Len(t, got.Instances, len(want.Instances), msg...)
	for i, wi := range want.Instances {
		gi := got.Instances[i]
		require.Equal(t, []any{wi.Instance, wi.Implicit, evalStates(wi.Machines)}, []any{gi.Instance, gi.Implicit, evalGotStates(gi.Machines)}, msg...)
		require.Equal(t, evalWantRules(wi.StartRules, unsup), evalGotRules(gi.StartRules, unsup), msg...)
	}
	require.Len(t, got.Steps, len(want.Steps), msg...)
	for i, ws := range want.Steps {
		gs := got.Steps[i]
		m := append(slices.Clone(msg), "step", ws.Command)
		require.Equal(t, []any{ws.Step, ws.Command, ws.Instance, ws.Event, ws.Outcome, ws.Locked, ws.Holding},
			[]any{gs.Step, gs.Command, gs.Instance, gs.Event, gs.Outcome, gs.Locked, gs.Holding}, m...)
		evalCompareMachines(t, ws.Machines, gs.Machines, m)
		evalCompareChanges(t, ws.Changes, gs.Changes, m)
		require.Equal(t, evalWantRules(ws.Rules, unsup), evalGotRules(gs.Rules, unsup), m...)
		require.Len(t, gs.Instances, len(ws.Instances), m...)
		for j, wp := range ws.Instances {
			gp := gs.Instances[j]
			require.Equal(t, []string{wp.Instance, wp.Event}, []string{gp.Instance, gp.Event}, m...)
			evalCompareMachines(t, wp.Machines, gp.Machines, m)
			evalCompareChanges(t, wp.Changes, gp.Changes, m)
			require.Equal(t, evalWantRules(wp.Rules, unsup), evalGotRules(gp.Rules, unsup), m...)
		}
		require.Equal(t, ws.Failure == nil, gs.Failure == nil, m...)
		if ws.Failure != nil {
			require.Equal(t, []any{ws.Failure.When, ws.Failure.Number, ws.Failure.Event}, []any{gs.Failure.When, gs.Failure.Number, gs.Failure.Event}, m...)
			ds := ws.Failure.Deliveries
			if len(ds) == 0 && ws.Failure.Delivery != nil {
				ds = []model.FlowRunDelivery{*ws.Failure.Delivery}
			}
			nDeliveries += len(ds)
			evalCompareDeliveries(t, ds, gs.Failure.Deliveries, unsup, m)
		}
		nSteps++
	}
	require.Equal(t, want.Interruption == nil, got.Interruption == nil, msg...)
	if want.Interruption != nil {
		wi, gi := want.Interruption, got.Interruption
		require.Equal(t, []any{wi.When, wi.Number, wi.Event}, []any{gi.When, gi.Number, gi.Event}, msg...)
		nDeliveries += len(wi.Deliveries)
		evalCompareDeliveries(t, wi.Deliveries, gi.Deliveries, unsup, msg)
	}
	require.Len(t, got.Final, len(want.Final), msg...)
	for i, wf := range want.Final {
		gf := got.Final[i]
		require.Equal(t, []any{wf.Instance, evalStates(wf.Machines)}, []any{gf.Instance, evalGotStates(gf.Machines)}, msg...)
		require.False(t, wf.Truncated, msg...)
		require.Equal(t, evalWireOf(t, wf.Object), evalJSONOf(t, gf.State), msg...)
		var wu, gu []string
		for _, u := range wf.Unchecked {
			wu = append(wu, u.Rule+":"+strings.Join(u.Missing, ","))
		}
		for _, u := range gf.Unchecked {
			gu = append(gu, u.ID+":"+strings.Join(u.Missing, ","))
		}
		require.Equal(t, wu, gu, msg...)
		for _, st := range gf.Machines {
			require.Equal(t, st.State, gf.States[st.Machine], msg...)
		}
		require.Len(t, gf.States, len(gf.Machines), msg...)
	}
	return nSteps, nDeliveries
}

func evalStates(ss []model.FlowRunState) []string {
	out := []string{}
	for _, s := range ss {
		out = append(out, model.MachineName(s.Machine)+"="+s.State+map[bool]string{true: "!", false: ""}[s.Terminal])
	}
	return out
}

func evalGotStates(ss []evalrt.FlowState) []string {
	out := []string{}
	for _, s := range ss {
		out = append(out, s.Machine+"="+s.State+map[bool]string{true: "!", false: ""}[s.Terminal])
	}
	return out
}

func evalCompareMachines(t *testing.T, want []model.FlowRunMachine, got []evalrt.MachineStep, msg []any) {
	t.Helper()
	require.Len(t, got, len(want), msg...)
	for i, w := range want {
		g := got[i]
		require.Equal(t, []string{model.MachineName(w.Machine), w.From, w.To, w.Outcome, w.Fired}, []string{g.Machine, g.From, g.To, g.Outcome, g.Fired}, msg...)
		require.Len(t, g.Candidates, len(w.Candidates), msg...)
		for j, wc := range w.Candidates {
			gc := g.Candidates[j]
			require.Equal(t, []string{wc.Transition, wc.To, wc.Result}, []string{gc.Transition, gc.To, gc.Result}, msg...)
		}
	}
}

func evalCompareChanges(t *testing.T, want []model.SimChange, got []evalrt.Change, msg []any) {
	t.Helper()
	require.Len(t, got, len(want), msg...)
	for j, wc := range want {
		gc := got[j]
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

func evalCompareDeliveries(t *testing.T, want []model.FlowRunDelivery, got []evalrt.FlowDelivery, unsup map[string]bool, msg []any) {
	t.Helper()
	require.Len(t, got, len(want), msg...)
	for i, w := range want {
		g := got[i]
		require.Equal(t, []string{w.Instance, w.Event, w.Skipped}, []string{g.Instance, g.Event, g.Skipped}, msg...)
		evalCompareMachines(t, w.Machines, g.Machines, msg)
		evalCompareChanges(t, w.Changes, g.Changes, msg)
		require.Equal(t, evalWantRules(w.Rules, unsup), evalGotRules(g.Rules, unsup), msg...)
	}
}

// evalFlowRuns is how many random runs each flow gets.
func evalFlowRuns() int {
	if os.Getenv("DOMAINFORGE_EVAL_TS") == "1" || os.Getenv("DF_PROPERTY") == "full" {
		return 1500
	}
	return 40 // task check stays lean
}

// T1: RunFlow against model.RunFlow on every flow of every fixture, over
// random objects, payloads, failure choices (by when and by number),
// interruptions at every step and held locks: the same whole-call
// failures, and the same run through the projection.
func TestEval_RunFlowAgreesWithModel(t *testing.T) {
	for _, fx := range evalFlowFixtures(t) {
		t.Run(fx.name, func(t *testing.T) {
			ev, _ := evalBundle(t, fx.p)
			or := newEvalOracle(t, fx.p)
			rnd := rand.New(rand.NewPCG(11, 13))
			runs, failed, steps, deliveries, unsure := 0, 0, 0, 0, 0
			ends := map[string]int{}
			for _, c := range fx.p.Contexts {
				for _, f := range c.Flows {
					for range evalFlowRuns() {
						fc := evalRandomFlow(t, or.r, c, f, rnd)
						want, werr := evalOracleFlow(or, c, f, fc)
						got, gerr := ev.RunFlow(fc.in)
						var xe *evalrt.Error
						if errors.As(gerr, &xe) && (xe.Kind == evalrt.KindUnsupported || xe.Kind == evalrt.KindTooCostly) {
							unsure++
							continue
						}
						if werr != nil && skipped(werr.Error()) {
							unsure++
							continue
						}
						runs++
						require.Equal(t, werr != nil, gerr != nil, "%s %+v: %v / %v", f.Name, fc.in, werr, gerr)
						if werr != nil {
							failed++
							continue
						}
						if evalRunUnsure(want, got) {
							unsure++
							continue
						}
						n, d := evalFlowCompare(t, want, got, f.Name, fc.in)
						steps, deliveries = steps+n, deliveries+d
						ends[got.Status]++
					}
				}
			}
			t.Logf("%s: %d runs (%d failed whole), %d steps, %d deliveries compared, %d unsure; ends %v", fx.name, runs, failed, steps, deliveries, unsure, ends)
		})
	}
}
