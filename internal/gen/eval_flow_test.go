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
	t.Parallel()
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

// evalTypeKey is a field type with its context left out ("Ordering.Money"
// and "Money" are one key).
func evalTypeKey(ty string) string {
	parts := strings.Fields(ty)
	if len(parts) == 0 {
		return ty
	}
	last := parts[len(parts)-1]
	if i := strings.LastIndex(last, "."); i >= 0 {
		parts[len(parts)-1] = last[i+1:]
	}
	return strings.Join(parts, " ")
}

// evalFlowGen makes a fixture's random flow runs. Inputs are well typed
// by default: built from the fixture's own values by field type (its rule
// cases' payloads, small integers), and each kept only when DomainForge's
// conversion takes it. In about one call in seven one input is instead a
// raw mutation (which may not convert), so a whole-call failure is that
// input's. A coherent call gives every field of one type the same value
// (so an event's amount can equal an object's total).
type evalFlowGen struct {
	r    *model.Resolution
	sc   *model.Scope
	rnd  *rand.Rand
	pool map[string][]any
	// coherent is this call's one value per type key, or nil.
	coherent map[string]any
}

func newEvalFlowGen(or *evalOracle, rnd *rand.Rand) *evalFlowGen {
	g := &evalFlowGen{r: or.r, sc: or.sc, rnd: rnd, pool: map[string][]any{"integer": {int64(0), int64(1), int64(2), int64(3)}}}
	for _, c := range or.p.Contexts {
		for _, o := range c.Objects {
			for _, rl := range o.Rules {
				for _, tc := range rl.Tests {
					payload := model.PayloadOrEmpty(tc.Payload)
					for _, fl := range o.Fields {
						if v, ok := payload[fl.Name]; ok && v != nil {
							k := evalTypeKey(fl.Type)
							g.pool[k] = append(g.pool[k], model.ClonePayload(v))
						}
					}
				}
			}
		}
	}
	return g
}

// fill is base with some fields (every one, in a coherent call) set to a
// value of their type.
func (g *evalFlowGen) fill(o *model.Object, base map[string]any) map[string]any {
	m, _ := model.ClonePayload(base).(map[string]any)
	if m == nil {
		m = map[string]any{}
	}
	for _, fl := range o.Fields {
		k := evalTypeKey(fl.Type)
		if v, ok := g.coherent[k]; ok {
			m[fl.Name] = model.ClonePayload(v)
			continue
		}
		if vs := g.pool[k]; len(vs) > 0 && g.rnd.IntN(2) == 0 {
			m[fl.Name] = model.ClonePayload(vs[g.rnd.IntN(len(vs))])
		}
	}
	return m
}

// converts reports whether DomainForge converts v to o's fields.
func (g *evalFlowGen) converts(t *testing.T, o *model.Object, v map[string]any) bool {
	t.Helper()
	c := g.r.ContextOf(o)
	if c == nil || g.r.ImportOf(o) != nil {
		return true
	}
	_, err := g.sc.Coerce(model.ExprType{Kind: model.ExprObject, Object: c.Name + "." + o.Name}, evalWireModel(t, v), "x")
	return err == nil
}

// good is a well-typed value for o from its bases: one that converts, or
// {} (which always does).
func (g *evalFlowGen) good(t *testing.T, o *model.Object, bases []map[string]any) map[string]any {
	t.Helper()
	for range 8 {
		v := g.fill(o, bases[g.rnd.IntN(len(bases))])
		if g.converts(t, o, v) {
			return v
		}
	}
	return map[string]any{}
}

// hostile is a raw mutation of a value for o (nil o: of {}).
func (g *evalFlowGen) hostile(o *model.Object, bases []map[string]any) map[string]any {
	if o == nil {
		o = &model.Object{}
	}
	ms := evalMutations(o, bases[g.rnd.IntN(len(bases))], g.rnd, 2)
	return ms[1+g.rnd.IntN(len(ms)-1)]
}

// eventObject is the object a flow's event resolves to, or nil.
func (g *evalFlowGen) eventObject(f *model.Flow, event string) *model.Object {
	if event == "" {
		return nil
	}
	return g.r.FlowObject(f, event)
}

// payload is a well-typed payload for the event a flow names ({} for
// none).
func (g *evalFlowGen) payload(t *testing.T, f *model.Flow, event string) map[string]any {
	t.Helper()
	tg := g.eventObject(f, event)
	if tg == nil {
		return map[string]any{}
	}
	return g.good(t, tg, []map[string]any{{}})
}

// evalFlowOpt directs a run: coherent and well typed, with the
// interruption (its index, -1 none) and the held locks given; hostile,
// with one input that does not convert.
type evalFlowOpt struct {
	directed, hostile bool
	interrupt         int
	held              []string
}

// evalFlowSlot is one input a call gives, which a hostile call may
// replace by a mutation: an object (by instance), a step's payload or
// failure payload (by step index), or the interruption's payload.
type evalFlowSlot struct {
	kind string
	name string
	i    int
	o    *model.Object
}

// set gives slot s the value v, in each of the case's forms.
func (fc *evalFlowCase) set(t *testing.T, s evalFlowSlot, v map[string]any) {
	t.Helper()
	switch s.kind {
	case "object":
		fc.raw.objects[s.name] = v
		fc.in.Objects[s.name], fc.run.Objects[s.name] = evalWire(t, v), evalWireModel(t, v)
	case "payload":
		fc.raw.payloads[s.name] = v
		fc.in.Payloads[s.name], fc.run.Payloads[s.i] = evalWire(t, v), evalWireModel(t, v)
	case "fpayload":
		fc.raw.fpayloads[s.name] = v
		fc.in.FailurePayloads[s.name], fc.run.FailurePayloads[s.i] = evalWire(t, v), evalWireModel(t, v)
	case "interrupt":
		fc.raw.interrupt = v
		fc.in.Interrupt.Payload, fc.run.Interrupt.Payload = evalWire(t, v), evalWireModel(t, v)
	}
}

func (g *evalFlowGen) flow(t *testing.T, c *model.Context, f *model.Flow, opt evalFlowOpt) evalFlowCase {
	t.Helper()
	fc := evalFlowCase{
		in: evalrt.FlowInput{Flow: c.Name + "." + f.Name, Objects: map[string]any{}, Payloads: map[string]any{}, Failures: map[string]any{}, FailurePayloads: map[string]any{}},
		run: model.FlowRunInput{Objects: map[string]map[string]any{}, Payloads: map[int]map[string]any{}, Failures: map[int]int{},
			FailurePayloads: map[int]map[string]any{}},
	}
	fc.raw.objects, fc.raw.payloads, fc.raw.fpayloads = map[string]map[string]any{}, map[string]map[string]any{}, map[string]map[string]any{}
	g.coherent = nil
	if opt.directed || g.rnd.IntN(3) == 0 {
		g.coherent = map[string]any{}
		for k, vs := range g.pool {
			g.coherent[k] = vs[g.rnd.IntN(len(vs))]
		}
	}
	var slots []evalFlowSlot
	for _, ri := range model.FlowRunInstances(g.r, f) {
		if ri.Object == nil || (!opt.directed && g.rnd.IntN(4) == 0) {
			continue
		}
		s := evalFlowSlot{kind: "object", name: ri.Name, o: ri.Object}
		fc.set(t, s, g.good(t, ri.Object, evalBases(ri.Object)))
		slots = append(slots, s)
	}
	slots = append(slots, g.stepInputs(t, f, &fc, opt.directed)...)
	interrupt := -1
	if opt.directed {
		interrupt = opt.interrupt
	} else if n := len(f.Interruptions); n > 0 && g.rnd.IntN(3) == 0 {
		interrupt = g.rnd.IntN(n)
	}
	if interrupt >= 0 && len(f.Steps) > 0 {
		at := g.rnd.IntN(len(f.Steps))
		fc.in.Interrupt = &evalrt.FlowInterrupt{When: interrupt + 1, At: f.Steps[at].Command}
		fc.run.Interrupt = &model.FlowRunInterrupt{Index: interrupt, At: at}
		if ev := f.Interruptions[interrupt].Event; ev != "" && g.rnd.IntN(2) == 0 {
			s := evalFlowSlot{kind: "interrupt", o: g.eventObject(f, ev)}
			fc.set(t, s, g.payload(t, f, ev))
			slots = append(slots, s)
		}
	}
	if opt.directed {
		fc.in.Held, fc.run.Held = slices.Clone(opt.held), slices.Clone(opt.held)
	} else {
		for _, in := range model.Held(f) {
			if g.rnd.IntN(3) == 0 {
				fc.in.Held = append(fc.in.Held, in.Name)
				fc.run.Held = append(fc.run.Held, in.Name)
			}
		}
	}
	if opt.hostile || (!opt.directed && len(slots) > 0 && g.rnd.IntN(7) == 0) {
		g.mutate(t, &fc, slots, opt.hostile)
	}
	return fc
}

// mutate replaces one of the slots' inputs by a mutation; sure, by one
// that does not convert, if some slot's object has fields to break.
func (g *evalFlowGen) mutate(t *testing.T, fc *evalFlowCase, slots []evalFlowSlot, sure bool) {
	t.Helper()
	if len(slots) == 0 {
		return
	}
	bases := func(s evalFlowSlot) []map[string]any {
		if s.kind == "object" {
			return evalBases(s.o)
		}
		return []map[string]any{{}}
	}
	if sure {
		for _, k := range g.rnd.Perm(len(slots)) {
			s := slots[k]
			if s.o == nil || len(s.o.Fields) == 0 {
				continue
			}
			for range 16 {
				if v := g.hostile(s.o, bases(s)); !g.converts(t, s.o, v) {
					fc.set(t, s, v)
					return
				}
			}
		}
	}
	s := slots[g.rnd.IntN(len(slots))]
	fc.set(t, s, g.hostile(s.o, bases(s)))
}

// stepInputs adds step payloads, failure choices (by when or number) and
// failure payloads to fc (directed: every step's payload): the slots they
// fill.
func (g *evalFlowGen) stepInputs(t *testing.T, f *model.Flow, fc *evalFlowCase, directed bool) []evalFlowSlot {
	t.Helper()
	var slots []evalFlowSlot
	rnd := g.rnd
	for i, s := range f.Steps {
		if s.Event != "" && (directed || rnd.IntN(5) != 0) {
			sl := evalFlowSlot{kind: "payload", name: s.Command, i: i, o: g.eventObject(f, s.Event)}
			fc.set(t, sl, g.payload(t, f, s.Event))
			slots = append(slots, sl)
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
			ev := s.Failures[fc.run.Failures[i]].Event
			sl := evalFlowSlot{kind: "fpayload", name: s.Command, i: i, o: g.eventObject(f, ev)}
			fc.set(t, sl, g.payload(t, f, ev))
			slots = append(slots, sl)
		}
	}
	return slots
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

// evalFlowRuns is how many random runs each flow gets: many more under
// DF_PROPERTY=full (task test:eval:full).
func evalFlowRuns() int {
	if os.Getenv("DF_PROPERTY") == "full" {
		return 1500
	}
	return 10 // task test stays lean; the directed runs come on top
}

// evalModelKind is the evaluator's kind for a DomainForge run's error: a
// limit too_large, a decimal past its field's scale scale, any other
// conversion bad_value.
func evalModelKind(err error) string {
	var le *model.LimitError
	switch {
	case errors.As(err, &le):
		return evalrt.KindTooLarge
	case strings.Contains(err.Error(), "the field's scale is"):
		return evalrt.KindScale
	}
	return evalrt.KindBadValue
}

// evalFlowTally is what a fixture's runs reached.
type evalFlowTally struct {
	runs, failed, steps, deliveries, unsure int
	ends                                    map[string]int
	locked, refused                         int
}

func (n *evalFlowTally) count(got evalrt.FlowRun) {
	n.ends[got.Status]++
	deliveries := func(f *evalrt.FlowFailure) {
		for _, d := range f.Deliveries {
			if d.Skipped == "locked" {
				n.locked++
			}
		}
	}
	for _, s := range got.Steps {
		switch s.Reason {
		case evalrt.ReasonLocked:
			n.locked++
		case evalrt.ReasonInstanceRefused:
			n.refused++
		}
		if s.Failure != nil {
			deliveries(s.Failure)
		}
	}
	if got.Interruption != nil {
		deliveries(got.Interruption)
	}
}

// evalFlowWants are the ends and outcomes each fixture's runs must reach
// (what its flows allow): checkout has no interruption and no step
// without a failure path, so done and failed.
var evalFlowWants = map[string]struct {
	ends            []string
	locked, refused bool
}{
	"checkout":         {ends: []string{"done", "failed"}, refused: true},
	"eval/flows.yaml":  {ends: []string{"done", "failed", "stuck", "interrupted"}, locked: true, refused: true},
	"tla/locks.yaml":   {ends: []string{"done", "failed", "interrupted"}, locked: true},
	"tla/locks3.yaml":  {ends: []string{"done", "failed", "interrupted"}, locked: true},
	"tla/effects.yaml": {ends: []string{"done", "stuck"}},
}

// evalDirected are a flow's directed runs: coherent and well typed, once
// plain, once with one input that does not convert, once with each held
// lock held elsewhere, and once with each interruption (at most 8).
func evalDirected(f *model.Flow) []evalFlowOpt {
	out := []evalFlowOpt{{directed: true, interrupt: -1}, {directed: true, hostile: true, interrupt: -1}}
	for _, in := range model.Held(f) {
		out = append(out, evalFlowOpt{directed: true, interrupt: -1, held: []string{in.Name}})
	}
	for i := range min(len(f.Interruptions), 8) {
		out = append(out, evalFlowOpt{directed: true, interrupt: i})
	}
	return out
}

// T1: RunFlow against model.RunFlow on every flow of every fixture, over
// random well-typed objects and payloads (one call in seven with one
// mutated input), failure choices (by when and by number), interruptions
// at every step and held locks, plus each flow's directed runs: the same
// whole-call failures with the same kind, and the same run through the
// projection. Each fixture fails under 20% of its calls whole, and
// reaches the ends and outcomes its flows allow.
func TestEval_RunFlowAgreesWithModel(t *testing.T) {
	t.Parallel()
	for _, fx := range evalFlowFixtures(t) {
		t.Run(fx.name, func(t *testing.T) {
			ev, _ := evalBundle(t, fx.p)
			or := newEvalOracle(t, fx.p)
			g := newEvalFlowGen(or, rand.New(rand.NewPCG(11, 13)))
			n := evalFlowTally{ends: map[string]int{}}
			for _, c := range fx.p.Contexts {
				for _, f := range c.Flows {
					var opts []evalFlowOpt
					for range evalFlowRuns() {
						opts = append(opts, evalFlowOpt{interrupt: -1})
					}
					for _, opt := range append(opts, evalDirected(f)...) {
						fc := g.flow(t, c, f, opt)
						want, werr := evalOracleFlow(or, c, f, fc)
						got, gerr := ev.RunFlow(fc.in)
						var xe *evalrt.Error
						if errors.As(gerr, &xe) && (xe.Kind == evalrt.KindUnsupported || xe.Kind == evalrt.KindTooCostly) {
							n.unsure++
							continue
						}
						if werr != nil && skipped(werr.Error()) {
							n.unsure++
							continue
						}
						n.runs++
						require.Equal(t, werr != nil, gerr != nil, "%s %+v: %v / %v", f.Name, fc.in, werr, gerr)
						if werr != nil {
							require.True(t, errors.As(gerr, &xe), "%s: %v", f.Name, gerr)
							require.Equal(t, evalModelKind(werr), xe.Kind, "%s %+v: %v / %v", f.Name, fc.in, werr, gerr)
							n.failed++
							continue
						}
						if evalRunUnsure(want, got) {
							n.unsure++
							continue
						}
						s, d := evalFlowCompare(t, want, got, f.Name, fc.in)
						n.steps, n.deliveries = n.steps+s, n.deliveries+d
						n.count(got)
					}
				}
			}
			t.Logf("%s: %d runs (%d failed whole), %d steps, %d deliveries compared, %d unsure; ends %v; %d locked, %d refused",
				fx.name, n.runs, n.failed, n.steps, n.deliveries, n.unsure, n.ends, n.locked, n.refused)
			assert.Less(t, n.failed*100, max(n.runs, 1)*20, "whole-call failures under 20%%")
			w, ok := evalFlowWants[fx.name]
			if !ok {
				return
			}
			assert.Positive(t, n.failed, "no call failed whole, so no kind was compared")
			for _, end := range w.ends {
				assert.Positive(t, n.ends[end], "no run ended %s", end)
			}
			if w.locked {
				assert.Positive(t, n.locked, "no step or delivery was locked")
			}
			if w.refused {
				assert.Positive(t, n.refused, "no step was refused by one of its instances")
			}
		})
	}
}
