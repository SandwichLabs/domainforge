package gen

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/gen/evalrt"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// evalFlowOf finds a flow by qualified name.
func evalFlowOf(t *testing.T, p *model.Project, name string) (*model.Context, *model.Flow) {
	t.Helper()
	for _, c := range p.Contexts {
		for _, f := range c.Flows {
			if c.Name+"."+f.Name == name {
				return c, f
			}
		}
	}
	t.Fatalf("no flow %s", name)
	return nil, nil
}

// evalFlowAgree runs one case through both and compares; it returns the
// evaluator's run.
func evalFlowAgree(t *testing.T, ev *evalrt.Evaluator, or *evalOracle, name string, fc evalFlowCase) evalrt.FlowRun {
	t.Helper()
	c, f := evalFlowOf(t, or.p, name)
	fc.in.Flow = name
	want, werr := evalOracleFlow(or, c, f, fc)
	require.NoError(t, werr)
	got, gerr := ev.RunFlow(fc.in)
	require.NoError(t, gerr)
	evalFlowCompare(t, want, got, name, fc.in)
	return got
}

func evalNewFlowCase() evalFlowCase {
	return evalFlowCase{
		in:  evalrt.FlowInput{Objects: map[string]any{}, Payloads: map[string]any{}, Failures: map[string]any{}, FailurePayloads: map[string]any{}},
		run: model.FlowRunInput{Objects: map[string]map[string]any{}, Payloads: map[int]map[string]any{}, Failures: map[int]int{}, FailurePayloads: map[int]map[string]any{}},
	}
}

// The checkout runs docs/project-behaviour.md lists (one per end), each
// against model.RunFlow.
func TestEval_RunFlowCheckout(t *testing.T) {
	t.Parallel()
	p := loadExample(t)
	ev, _ := evalBundle(t, p)
	or := newEvalOracle(t, p)
	money := func(n int64) map[string]any { return map[string]any{"amount": n, "currency": "EUR"} }
	order := map[string]any{"lines": []any{map[string]any{"quantity": int64(1), "price": money(10)}}, "total": money(10)}
	for _, tc := range []struct {
		order, payment, pay map[string]any
		status              string
		at                  int
	}{
		{order, map[string]any{"amount": money(10)}, map[string]any{"amount": money(10)}, "done", 0},
		{map[string]any{"lines": []any{}}, nil, nil, "failed", 1},
		{order, map[string]any{"amount": money(10)}, map[string]any{"amount": money(9)}, "failed", 2},
		{order, map[string]any{"amount": money(9)}, map[string]any{"amount": money(10)}, "failed", 2},
	} {
		fc := evalNewFlowCase()
		fc.in.Objects["order"], fc.run.Objects["order"] = evalWire(t, tc.order), evalWireModel(t, tc.order)
		if tc.payment != nil {
			fc.in.Objects["payment"], fc.run.Objects["payment"] = evalWire(t, tc.payment), evalWireModel(t, tc.payment)
		}
		if tc.pay != nil {
			fc.in.Payloads["CapturePayment"], fc.run.Payloads[1] = evalWire(t, tc.pay), evalWireModel(t, tc.pay)
		}
		got := evalFlowAgree(t, ev, or, "Ordering.PlaceOrder", fc)
		assert.Equal(t, []any{tc.status, tc.at}, []any{got.Status, got.At})
		if tc.at == 2 {
			st := got.Steps[1]
			assert.Equal(t, []string{"blocked", "instance_refused"}, []string{st.Outcome, st.Reason})
			require.Len(t, st.Instances, 2)
			require.NotNil(t, st.Failure)
			assert.Len(t, st.Failure.Deliveries, 2)
			for _, d := range st.Failure.Deliveries {
				assert.Equal(t, "taken", d.Reason)
			}
		}
	}
}

// The flow fixture's edges, each against model.RunFlow, with the reasons
// and notes the evaluator gives.
func TestEval_RunFlowEdges(t *testing.T) {
	t.Parallel()
	p := evalFlowsFixture(t)
	ev, _ := evalBundle(t, p)
	or := newEvalOracle(t, p)
	open := map[string]any{"count": int64(1), "note": "n"}
	t.Run("done, then the lock held elsewhere", func(t *testing.T) {
		fc := evalNewFlowCase()
		fc.in.Objects["t"], fc.run.Objects["t"] = evalWire(t, open), evalWireModel(t, open)
		go1 := map[string]any{"n": int64(1)}
		fc.in.Payloads["Both"], fc.run.Payloads[1] = evalWire(t, go1), evalWireModel(t, go1)
		got := evalFlowAgree(t, ev, or, "Fl.Main", fc)
		require.Equal(t, "done", got.Status)
		reasons := []string{}
		for _, s := range got.Steps {
			reasons = append(reasons, s.Reason)
		}
		assert.Equal(t, []string{"fired", "fired", "no_machine", "fired", "no_target", "fired"}, reasons)
		assert.Equal(t, []string{"w"}, got.Steps[3].Holding)
		assert.Equal(t, []string{"w"}, got.Steps[4].Holding)
		assert.Empty(t, got.Steps[5].Holding)
		assert.Equal(t, "Fl.Go", got.Steps[1].Instances[2].Event, "spelt for Ot.Box")
		assert.Equal(t, "Go", got.Steps[1].Instances[0].Event)

		fc.in.Held, fc.run.Held = []string{"w"}, []string{"w"}
		got = evalFlowAgree(t, ev, or, "Fl.Main", fc)
		require.Equal(t, []any{"failed", 4}, []any{got.Status, got.At})
		lock := got.Steps[3]
		assert.Equal(t, []string{"blocked", "locked", "w", "another run holds the lock of w"}, []string{lock.Outcome, lock.Reason, lock.Locked, lock.Note})
		assert.Empty(t, lock.Holding, "a blocked step holds nothing")
		require.Len(t, lock.Failure.Deliveries, 2)
		assert.Equal(t, []string{"t", "taken", ""}, []string{lock.Failure.Deliveries[0].Instance, lock.Failure.Deliveries[0].Reason, lock.Failure.Deliveries[0].Skipped})
		assert.Equal(t, []string{"w", "locked", "locked"}, []string{lock.Failure.Deliveries[1].Instance, lock.Failure.Deliveries[1].Reason, lock.Failure.Deliveries[1].Skipped})
	})
	t.Run("a step on several instances refused by one", func(t *testing.T) {
		fc := evalNewFlowCase()
		fc.in.Objects["t"], fc.run.Objects["t"] = evalWire(t, open), evalWireModel(t, open)
		go2 := map[string]any{"n": int64(2)}
		fc.in.Payloads["Both"], fc.run.Payloads[1] = evalWire(t, go2), evalWireModel(t, go2)
		fc.in.Failures["Both"], fc.run.Failures[1] = 2, 1 // by number: two share one when
		got := evalFlowAgree(t, ev, or, "Fl.Main", fc)
		require.Equal(t, []any{"failed", 2}, []any{got.Status, got.At})
		st := got.Steps[1]
		assert.Equal(t, []string{"instance_refused", "t", "the instance t does not take Go, so none moves"}, []string{st.Reason, st.RefusedBy, st.Note})
		assert.Equal(t, []string{"no_guard_passed", "instance_refused", "instance_refused"}, []string{st.Instances[0].Reason, st.Instances[1].Reason, st.Instances[2].Reason})
		assert.Equal(t, "machine lifecycle is blocked: no_guard_passed", st.Instances[0].Note)
		require.Len(t, st.Failure.Deliveries, 1)
		assert.Equal(t, []any{"l", 2, "Stop", "not_taken"}, []any{st.Failure.Deliveries[0].Instance, st.Failure.Number, st.Failure.Event, st.Failure.Deliveries[0].Reason}, "Off cannot take Stop")
	})
	t.Run("a compensation to an object with no machine", func(t *testing.T) {
		fc := evalNewFlowCase()
		fc.in.Objects["t"], fc.run.Objects["t"] = evalWire(t, map[string]any{"count": int64(-1)}), evalWireModel(t, map[string]any{"count": int64(-1)})
		got := evalFlowAgree(t, ev, or, "Fl.Main", fc)
		require.Equal(t, []any{"failed", 1}, []any{got.Status, got.At})
		var rs []string
		for _, d := range got.Steps[0].Failure.Deliveries {
			rs = append(rs, d.Instance+":"+d.Reason)
		}
		assert.Equal(t, []string{"t:taken", "l:not_taken", "m:no_listener"}, rs)
	})
	t.Run("interruptions at every step", func(t *testing.T) {
		_, f := evalFlowOf(t, p, "Fl.Main")
		n := 0
		for ii := range f.Interruptions {
			for at := range f.Steps {
				for _, held := range [][]string{nil, {"w"}} {
					fc := evalNewFlowCase()
					fc.in.Objects["t"], fc.run.Objects["t"] = evalWire(t, open), evalWireModel(t, open)
					go1 := map[string]any{"n": int64(1)}
					fc.in.Payloads["Both"], fc.run.Payloads[1] = evalWire(t, go1), evalWireModel(t, go1)
					fc.in.Interrupt = &evalrt.FlowInterrupt{When: ii + 1, At: f.Steps[at].Command}
					fc.run.Interrupt = &model.FlowRunInterrupt{Index: ii, At: at}
					fc.in.Held, fc.run.Held = held, held
					got := evalFlowAgree(t, ev, or, "Fl.Main", fc)
					if got.Status == "interrupted" {
						n++
						assert.Equal(t, at+1, got.At)
					} else {
						assert.Equal(t, "interruption_not_reached", got.Reason)
					}
				}
			}
		}
		assert.GreaterOrEqual(t, n, 2*3*3)
	})
	t.Run("implicit instances and a start", func(t *testing.T) {
		got := evalFlowAgree(t, ev, or, "Fl.Implicit", evalNewFlowCase())
		var names []string
		for _, in := range got.Instances {
			names = append(names, in.Instance)
		}
		assert.Equal(t, []string{"Fl.Ticket", "Fl.Lamp", "Ot.Box"}, names)
		fc := evalNewFlowCase()
		pl := map[string]any{"n": int64(2)}
		fc.in.Payloads["Go"], fc.run.Payloads[0] = evalWire(t, pl), evalWireModel(t, pl)
		got = evalFlowAgree(t, ev, or, "Fl.Started", fc)
		assert.Equal(t, "Open", got.Instances[0].Machines[0].State)
		assert.Equal(t, []any{"stuck", 2, "no_transition"}, []any{got.Status, got.At, got.Steps[1].Reason}, "Done takes no Cancel")
		got = evalFlowAgree(t, ev, or, "Fl.Nothing", evalNewFlowCase())
		assert.Equal(t, "done", got.Status)
	})
	t.Run("a null in an object replaces the with: value", func(t *testing.T) {
		fc := evalNewFlowCase()
		obj := map[string]any{"count": nil}
		fc.in.Objects["t"], fc.run.Objects["t"] = evalWire(t, obj), evalWireModel(t, obj)
		got := evalFlowAgree(t, ev, or, "Fl.Main", fc)
		_, has := got.Final[0].State["count"]
		assert.True(t, has)
	})
}

// The inputs the evaluator refuses, each with its kind; DomainForge's op
// refuses each in its own way.
func TestEval_RunFlowRefusals(t *testing.T) {
	t.Parallel()
	p := evalFlowsFixture(t)
	ev, _ := evalBundle(t, p)
	many := map[string]any{}
	for i := range 1001 {
		many["s"+string(rune('a'+i%26))+strings.Repeat("x", i/26)] = map[string]any{}
	}
	for _, tc := range []struct {
		name string
		in   evalrt.FlowInput
		kind string
	}{
		{"unknown object key", evalrt.FlowInput{Objects: map[string]any{"Fl.Ticket": nil}}, "bad_value"},
		{"unknown step", evalrt.FlowInput{Payloads: map[string]any{"Nope": nil}}, "bad_value"},
		{"a null payload for a step with no event", evalrt.FlowInput{Payloads: map[string]any{"Plain": nil}}, "bad_value"},
		{"an ambiguous when", evalrt.FlowInput{Failures: map[string]any{"Both": "they disagree"}}, "bad_value"},
		{"no such when", evalrt.FlowInput{Failures: map[string]any{"Both": "nope"}}, "bad_value"},
		{"number 0", evalrt.FlowInput{Failures: map[string]any{"Both": 0}}, "bad_value"},
		{"number 3", evalrt.FlowInput{Failures: map[string]any{"Both": 3}}, "bad_value"},
		{"a numeric string", evalrt.FlowInput{Failures: map[string]any{"Both": "1"}}, "bad_value"},
		{"a fraction", evalrt.FlowInput{Failures: map[string]any{"Both": json.Number("1.5")}}, "bad_value"},
		{"a step with no failure path", evalrt.FlowInput{Failures: map[string]any{"Jot": 1}}, "bad_value"},
		{"a failure payload for an eventless failure", evalrt.FlowInput{FailurePayloads: map[string]any{"Release": nil}}, "bad_value"},
		{"a failure payload for a step with none", evalrt.FlowInput{FailurePayloads: map[string]any{"Jot": map[string]any{}}}, "bad_value"},
		{"an ambiguous interruption", evalrt.FlowInput{Interrupt: &evalrt.FlowInterrupt{When: "the tab closes", At: "Begin"}}, "bad_value"},
		{"an interruption with no step", evalrt.FlowInput{Interrupt: &evalrt.FlowInterrupt{When: 1}}, "bad_value"},
		{"an interruption at no step", evalrt.FlowInput{Interrupt: &evalrt.FlowInterrupt{When: 1, At: "Nope"}}, "bad_value"},
		{"a null payload for an eventless interruption", evalrt.FlowInput{Interrupt: &evalrt.FlowInterrupt{When: "nothing happens", At: "Begin", Payload: evalrt.Null{}}}, "bad_value"},
		{"held: no instance", evalrt.FlowInput{Held: []string{"zz"}}, "bad_value"},
		{"held: no lock", evalrt.FlowInput{Held: []string{"t"}}, "bad_value"},
		{"held twice", evalrt.FlowInput{Held: []string{"w", "w"}}, "bad_value"},
		{"a payload that is not a mapping", evalrt.FlowInput{Payloads: map[string]any{"Both": "x"}}, "bad_value"},
		{"a payload that does not convert", evalrt.FlowInput{Payloads: map[string]any{"Both": map[string]any{"n": "x"}}}, "bad_value"},
		{"an object that does not convert", evalrt.FlowInput{Objects: map[string]any{"t": map[string]any{"count": "x"}}}, "bad_value"},
		{"a status value that is not a string", evalrt.FlowInput{Objects: map[string]any{"t": map[string]any{"status": int64(5)}}}, "bad_value"},
		{"a NaN in an object", evalrt.FlowInput{Objects: map[string]any{"t": map[string]any{"zz": math.NaN()}}}, "bad_value"},
		{"an infinity in a payload", evalrt.FlowInput{Payloads: map[string]any{"Both": map[string]any{"zz": []any{math.Inf(1)}}}}, "bad_value"},
		{"too many entries", evalrt.FlowInput{Payloads: many}, "too_large"},
		{"an object over the limits", evalrt.FlowInput{Objects: map[string]any{"t": map[string]any{"note": strings.Repeat("x", 70<<10)}}}, "too_large"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.in.Flow = "Fl.Main"
			_, err := ev.RunFlow(tc.in)
			var xe *evalrt.Error
			require.True(t, errors.As(err, &xe), "%v", err)
			assert.Equal(t, tc.kind, xe.Kind, xe.Message)
		})
	}
	_, err := ev.RunFlow(evalrt.FlowInput{Flow: "Fl.Nope"})
	var xe *evalrt.Error
	require.Error(t, err)
	assert.False(t, errors.As(err, &xe), "an unknown flow is a plain error")
	// A status value is converted, then replaced: never read.
	got, err := ev.RunFlow(evalrt.FlowInput{Flow: "Fl.Main", Objects: map[string]any{"t": map[string]any{"status": "nope"}}})
	require.NoError(t, err)
	assert.Equal(t, "New", got.Instances[0].Machines[0].State)
	// A when given by its text, when only one has it.
	got, err = ev.RunFlow(evalrt.FlowInput{Flow: "Fl.Main", Objects: map[string]any{"t": map[string]any{"count": int64(-1)}},
		Failures: map[string]any{"Begin": "the ticket is closed"}})
	require.NoError(t, err)
	assert.Equal(t, 1, got.Steps[0].Failure.Number)
}

// A flow with an instance whose machines share a status field is
// refused whole (unsupported), and so is one the bundle marks
// unsupported.
func TestEval_RunFlowUnsupported(t *testing.T) {
	t.Parallel()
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
	ev, out := evalBundle(t, p)
	_ = out
	_, err := ev.RunFlow(evalrt.FlowInput{Flow: "S.F"})
	var xe *evalrt.Error
	require.True(t, errors.As(err, &xe))
	assert.Equal(t, evalrt.KindUnsupported, xe.Kind)
	data := evalBundleBytes(t, p)
	text := strings.Replace(string(data), `{"name":"S.F","instances"`, `{"name":"S.F","unsupported":"why","x":`, 1)
	require.NotEqual(t, string(data), text)
	start := strings.Index(text, `{"name":"S.F","unsupported"`)
	end := strings.Index(text[start:], "\n")
	text = text[:start] + `{"name":"S.F","unsupported":"why"}` + text[start+end:]
	ev2, err := evalrt.Load([]byte(text))
	require.NoError(t, err)
	_, err = ev2.RunFlow(evalrt.FlowInput{Flow: "S.F"})
	require.True(t, errors.As(err, &xe))
	assert.Equal(t, evalrt.KindUnsupported, xe.Kind)
}

// evalBundleBytes is p's bundle.json.
func evalBundleBytes(t *testing.T, p *model.Project) []byte {
	t.Helper()
	evalOn(p, map[string]string{"languages": "go"})
	for _, f := range generate(t, p, nil).Files {
		if f.Path == "gen/eval/bundle.json" {
			return f.Data
		}
	}
	t.Fatal("no bundle.json")
	return nil
}

// A hand-edited flow that names what the bundle lacks is refused whole.
func TestEval_FlowDocumentsRefused(t *testing.T) {
	t.Parallel()
	data := string(evalBundleBytes(t, evalFlowsFixture(t)))
	for _, edit := range evalFlowDocEdits {
		require.Contains(t, data, edit[0])
		_, err := evalrt.Load([]byte(strings.Replace(data, edit[0], edit[1], 1)))
		assert.Error(t, err, "%s", edit[1])
	}
}

// RunFlow changes none of its inputs, and two runs give the same result.
func TestEval_RunFlowLeavesInputs(t *testing.T) {
	t.Parallel()
	ev, _ := evalBundle(t, evalFlowsFixture(t))
	mk := func() evalrt.FlowInput {
		return evalrt.FlowInput{Flow: "Fl.Main",
			Objects:  map[string]any{"t": map[string]any{"count": json.Number("1"), "note": "n", "tags": []any{"x"}}},
			Payloads: map[string]any{"Both": map[string]any{"n": json.Number("1")}}, Held: []string{"w"},
			FailurePayloads: map[string]any{"Lock": map[string]any{"reason": "r"}}}
	}
	in := mk()
	a, err := ev.RunFlow(in)
	require.NoError(t, err)
	b, err := ev.RunFlow(in)
	require.NoError(t, err)
	assert.Equal(t, mk(), in)
	assert.Equal(t, a, b)
	assert.True(t, slices.ContainsFunc(a.Steps, func(s evalrt.FlowStep) bool { return s.Failure != nil }))
	// Each final state and states go back to step as they are.
	objects := map[string]string{}
	for _, in := range a.Instances {
		objects[in.Instance] = in.Object
	}
	for _, fin := range a.Final {
		if len(fin.Machines) == 0 {
			continue
		}
		data, err := json.Marshal(fin.State)
		require.NoError(t, err)
		st, err := ev.Step(objects[fin.Instance], evalWire(t, evalDecodeMap(t, data)), "Nope", nil, evalrt.StepOptions{States: fin.States})
		require.NoError(t, err, fin.Instance)
		assert.Equal(t, fin.States, st.States, fin.Instance)
	}
}

func evalDecodeMap(t *testing.T, data []byte) map[string]any {
	t.Helper()
	var m map[string]any
	require.NoError(t, json.Unmarshal(data, &m))
	return m
}

// evalFlowDocEdits are hand edits of the flow fixture's bundle that the
// loaders refuse.
var evalFlowDocEdits = [][2]string{
	{`"targets":["t"]`, `"targets":["zz"]`},
	{`"targets":["t","l","b"]`, `"targets":["t","t"]`},
	{`"object":"Fl.Lamp"`, `"object":"Fl.Nope"`},
	{`"target":"Fl.Open"`, `"target":"X:Fl.Open"`},
	{`"holds":["w"]`, `"holds":["t"]`},
	{`"held":["w"]`, `"held":["t","t"]`},
	{`"command":"Jot"`, `"command":"Begin"`},
	{`"starts":[{"machine":"lifecycle","state":"Open"}]`, `"starts":[{"machine":"lifecycle","state":"Nope"}]`},
	{`"name":"Fl.Main","instances"`, `"name":"","instances"`},
	{`"status":"done"`, `"status":"maybe"`},
}

// A flow of many instances and interruptions to every instance: the
// bundle grows with instances plus interruptions (never their product),
// generation records at most 8 interruption examples, and it loads and
// runs: every instance gets the interruption's event.
func TestEval_FlowManyInstancesIsBounded(t *testing.T) {
	t.Parallel()
	const insts, its = 300, 50
	var sb strings.Builder
	sb.WriteString("contexts:\n  - name: B\n    objects:\n      - {name: Go, kind: event}\n      - {name: Stop, kind: event}\n")
	sb.WriteString("      - name: Lamp\n        kind: aggregate\n        fields: [{name: id, type: uuid, identity: true}, {name: status, type: string}]\n")
	sb.WriteString("        machines: [{name: m, field: status, states: [{name: A, initial: true}, {name: B}], transitions: [{from: A, to: B, event: Go}, {from: B, to: A, event: Stop}]}]\n")
	sb.WriteString("    flows:\n      - name: F\n        instances:\n")
	for i := range insts {
		fmt.Fprintf(&sb, "          - {name: i%d, aggregate: Lamp}\n", i)
	}
	sb.WriteString("        steps: [{command: One, instance: i0, event: Go}, {command: Two, instance: i1, event: Go}]\n        interruptions:\n")
	for i := range its {
		fmt.Fprintf(&sb, "          - {when: w%d, event: Stop}\n", i)
	}
	data := evalBundleBytes(t, projectFrom(t, sb.String()))
	ev, err := evalrt.Load(data)
	require.NoError(t, err)
	assert.Less(t, len(data), 64<<10, "instances plus interruptions, not their product")
	assert.Len(t, ev.FlowExamples(), 1+8)
	run, err := ev.RunFlow(evalrt.FlowInput{Flow: "B.F", Interrupt: &evalrt.FlowInterrupt{When: its, At: "Two"}})
	require.NoError(t, err)
	require.NotNil(t, run.Interruption)
	assert.Len(t, run.Interruption.Deliveries, insts)
	taken := 0
	for _, d := range run.Interruption.Deliveries {
		if d.Reason == evalrt.ReasonTaken {
			taken++
		}
	}
	assert.Equal(t, 1, taken, "only i0 had moved to B")
}

// An event's payload binds to what the spelt name resolves to from the
// instance's object: a hand-edited bundle where that is another object
// than the flow's event makes each guard evaluated on it err with the
// conversion's error (bad_value), and blocks the step.
func TestEval_FlowEventBindsPerInstance(t *testing.T) {
	t.Parallel()
	data := string(evalBundleBytes(t, evalFlowsFixture(t)))
	from := `{"name":"Go","target":"Fl.Go"}`
	require.Contains(t, data, from)
	ev, err := evalrt.Load([]byte(strings.Replace(data, from, `{"name":"Go","target":"Fl.Cancel"}`, 1)))
	require.NoError(t, err)
	run, err := ev.RunFlow(evalrt.FlowInput{Flow: "Fl.Started", Payloads: map[string]any{"Go": map[string]any{"n": int64(2), "reason": int64(5)}}})
	require.NoError(t, err, "it converts to Fl.Go, the flow's event")
	st := run.Steps[0]
	require.Equal(t, evalrt.StepBlocked, st.Outcome)
	require.NotEmpty(t, st.Machines)
	c := st.Machines[0].Candidates
	require.NotEmpty(t, c)
	require.NotNil(t, c[0].Error)
	assert.Equal(t, []string{evalrt.ResultError, evalrt.KindBadValue, evalrt.ReasonGuardError}, []string{c[0].Result, c[0].Error.Kind, st.Machines[0].Reason})
}
