package expr

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract/contracttest"
	"github.com/SandwichLabs/domainforge/internal/decimal/decimaltest"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// Effects (docs/project-behaviour.md, Effects), checked and evaluated with CEL.

func TestCompileValue_Assignable(t *testing.T) {
	money := []model.ExprField{{Name: "amount", Type: model.ExprType{Kind: model.ExprDouble}}, {Name: "currency", Type: model.ExprType{Kind: model.ExprString}}}
	sc, err := New().NewScope(map[string][]model.ExprField{"Ordering.Money": money})
	require.NoError(t, err)
	vc, ok := sc.(model.ValueCompiler)
	require.True(t, ok)
	vars := []model.ExprVar{
		{Name: "n", Type: model.ExprType{Kind: model.ExprInt}},
		{Name: "d", Type: model.ExprType{Kind: model.ExprDouble}},
		{Name: "s", Type: model.ExprType{Kind: model.ExprString}},
		{Name: "m", Type: model.ExprType{Kind: model.ExprObject, Object: "Ordering.Money"}},
		{Name: "xs", Type: model.ExprType{Kind: model.ExprList, Elem: &model.ExprType{Kind: model.ExprInt}}},
	}
	dbl := model.ExprType{Kind: model.ExprDouble}
	cases := []struct {
		want model.ExprType
		src  string
		ok   bool
	}{
		{model.ExprType{Kind: model.ExprInt}, "n + 1", true},
		{model.ExprType{Kind: model.ExprInt}, "d", false}, // never a double into an int
		{dbl, "n * 2", true}, // an int into a double
		{dbl, "d / 2.0", true},
		{model.ExprType{Kind: model.ExprString}, "n", false},
		{model.ExprType{Kind: model.ExprBool}, "n > 1", true},
		{model.ExprType{Kind: model.ExprObject, Object: "Ordering.Money"}, "m", true},
		{model.ExprType{Kind: model.ExprObject, Object: "Ordering.Money"}, "{'amount': 1.0, 'currency': 'EUR'}", true},
		{model.ExprType{Kind: model.ExprObject, Object: "Ordering.Money"}, "{1: 2}", false},
		{model.ExprType{Kind: model.ExprList, Elem: &dbl}, "xs", true},
		{model.ExprType{Kind: model.ExprList, Elem: &dbl}, "[s]", false},
		{model.ExprType{Kind: model.ExprTimestamp}, "timestamp('2026-01-01T00:00:00Z')", true},
		{model.ExprType{Kind: model.ExprString}, "s.replace('a', 'b')", false}, // grows: refused like in a rule
	}
	for _, c := range cases {
		t.Run(c.src, func(t *testing.T) {
			_, iss := vc.CompileValue(vars, c.src, c.want)
			assert.Equal(t, c.ok, len(iss) == 0, "%v", iss)
		})
	}
}

func TestEvalValue_Native(t *testing.T) {
	sc, err := New().NewScope(map[string][]model.ExprField{})
	require.NoError(t, err)
	vc, ok := sc.(model.ValueCompiler)
	require.True(t, ok)
	dyn := model.ExprType{Kind: model.ExprDyn}
	ts := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for src, want := range map[string]any{
		"[1, 2.5, 'x', true, null]":         []any{int64(1), decimaltest.MustParse("2.5"), "x", true, nil},
		"{'a': [1], 'b': {'c': 'd'}}":       map[string]any{"a": []any{int64(1)}, "b": map[string]any{"c": "d"}},
		"timestamp('2026-01-02T03:04:05Z')": ts,
		"duration('90m')":                   90 * time.Minute,
	} {
		e, iss := vc.CompileValue(nil, src, dyn)
		require.Empty(t, iss, src)
		got, err := e.EvalValue(context.Background(), map[string]any{})
		require.NoError(t, err, src)
		assert.Equal(t, want, got, src)
	}
	e, _ := vc.CompileValue(nil, "{1: 'a'}", dyn)
	_, err = e.EvalValue(context.Background(), map[string]any{})
	assert.ErrorContains(t, err, "not a string", "a map key must be a string: a field holds a mapping of names")
	k, _ := vc.CompileValue(nil, "'paid'", dyn)
	v, ok := k.Constant()
	assert.True(t, ok)
	assert.Equal(t, "paid", v)
}

// effectsProject is an aggregate with a counter, a swap and an optional
// field, its rule, and two events.
const effectsDoc = `
contexts:
  - name: Ops
    objects:
      - name: Ticket
        kind: aggregate
        fields:
          - {name: id, type: uuid, identity: true}
          - {name: status, type: string, required: true}
          - {name: attempts, type: integer, required: true}
          - {name: a, type: string, required: true}
          - {name: b, type: string, required: true}
          - {name: note, type: string}
          - {name: tags, type: list string, required: true}
        rules:
          - {id: R-001, expression: attempts <= 2, message: At most two attempts.}
        machines:
          - name: lifecycle
            field: status
            states:
              - {name: Open, initial: true}
              - {name: Done, terminal: true}
              - {name: Cancelled, terminal: true}
            transitions:
              - {from: Open, to: Open, event: Retried, guard: attempts < 3, effects: {attempts: attempts + 1, a: b, b: a}}
              - {from: Open, to: Done, event: Closed, guard: attempts >= 2, effects: {note: note + '!'}}
              - {from: Open, to: Cancelled, event: Closed}
              - {from: Open, to: Open, event: Tagged, effects: {tags: tags + tags}}
      - {name: Retried, kind: event}
      - {name: Closed, kind: event}
      - {name: Tagged, kind: event}
`

func effectsProject(t *testing.T) *model.Project {
	t.Helper()
	p := &model.Project{Name: "Effects", Namespace: "com.example.effects"}
	d, err := model.ParseDocument([]byte(effectsDoc))
	require.NoError(t, err)
	_, err = model.ApplyDocument(p, d)
	require.NoError(t, err)
	require.NoError(t, model.AssignIDs(p, model.SystemULIDs()))
	return p
}

func simulate(t *testing.T, p *model.Project, in model.SimInput) model.SimOutput {
	t.Helper()
	c, o := object(p, "Ops", "Ticket")
	sc, err := model.NewScope(New(), p, model.Resolve(p))
	require.NoError(t, err)
	out, err := model.Simulate(context.Background(), p, sc, c, o, o.Machines[0], in)
	require.NoError(t, err)
	return out
}

func TestSimulate_Effects(t *testing.T) {
	p := effectsProject(t)
	assert.Empty(t, slices.DeleteFunc(contracttest.CodesOf(validate(p)), func(c string) bool { return c == model.CodeMissingTerm || c == model.CodeOverlappingGuards }), "the fixture is valid (the unguarded Closed overlaps on purpose)")
	obj := map[string]any{"attempts": 0, "a": "x", "b": "y", "tags": []any{"t"}}
	out := simulate(t, p, model.SimInput{Object: obj, Events: []model.SimEvent{{Name: "Retried"}, {Name: "Retried"}, {Name: "Retried"}, {Name: "Closed"}}})
	require.Len(t, out.Steps, 4)
	// Simultaneous: a and b swap, from the values before.
	assert.Equal(t, []model.SimChange{{Path: "attempts", Before: int64(0), After: int64(1)}, {Path: "a", Before: "x", After: "y"}, {Path: "b", Before: "y", After: "x"}},
		out.Steps[0].Changes)
	assert.Equal(t, []string{model.SimFired, model.SimFired, model.SimFired}, []string{out.Steps[0].Outcome, out.Steps[1].Outcome, out.Steps[2].Outcome})
	// A rule the effects break is reported after the step, not a stop.
	assert.Empty(t, out.Steps[1].Rules)
	require.Len(t, out.Steps[2].Rules, 1)
	assert.Equal(t, model.SimRuleResult{Rule: "R-001", Result: model.ResultFail, Was: model.ResultPass, Message: "At most two attempts."}, out.Steps[2].Rules[0])
	// A later guard reads what the effects wrote: attempts is 3, so the
	// guarded Closed passes; its effect reads the optional note, absent:
	// it errs, which stops the event (the unguarded Closed is not tried).
	last := out.Steps[3]
	assert.Equal(t, model.SimBlocked, last.Outcome)
	require.Len(t, last.Candidates, 1)
	assert.Equal(t, model.ResultError, last.Candidates[0].Result)
	assert.Contains(t, last.Candidates[0].Error, "the effect on note")
	assert.Contains(t, last.Note, "an effect of Open:Closed:Done")
	assert.Equal(t, "Open", out.Final)
	assert.Equal(t, map[string]any{"attempts": int64(3), "a": "y", "b": "x", "tags": []any{"t"}, "status": "Open"}, out.Object)

	// With the note present the effect fires.
	obj["attempts"], obj["note"] = 2, "hi"
	out = simulate(t, p, model.SimInput{Object: obj, Events: []model.SimEvent{{Name: "Closed"}}})
	assert.Equal(t, "Done", out.Final)
	assert.Equal(t, []model.SimChange{{Path: "note", Before: "hi", After: "hi!"}}, out.Steps[0].Changes)
}

// A value that doubles on each event is stopped at the payload limit, never
// by memory: the effect errs and the event is blocked.
func TestSimulate_EffectGrowthIsBounded(t *testing.T) {
	p := effectsProject(t)
	evs := make([]model.SimEvent, 40)
	for i := range evs {
		evs[i] = model.SimEvent{Name: "Tagged"}
	}
	out := simulate(t, p, model.SimInput{Object: map[string]any{"attempts": 0, "a": "", "b": "", "tags": []any{strings.Repeat("x", 100)}}, Events: evs})
	blocked := slices.IndexFunc(out.Steps, func(s model.SimStep) bool { return s.Outcome == model.SimBlocked })
	require.Positive(t, blocked, "past the limit the effect errs")
	assert.Contains(t, out.Steps[blocked].Note, "too large")
	assert.LessOrEqual(t, blocked, 11, "1024 items at most")
}

func TestValidate_Effects(t *testing.T) {
	cases := []struct {
		name string
		mut  func(o *model.Object, m *model.Machine)
		code string
		msg  string
	}{
		{"an unknown field", func(_ *model.Object, m *model.Machine) { m.Transitions[0].Effects["nope"] = "1" }, model.CodeEffectUnknownField, "no field nope"},
		{"the status field", func(_ *model.Object, m *model.Machine) { m.Transitions[0].Effects["status"] = "'Done'" }, model.CodeEffectStatus, "status field"},
		{"another machine's status field", func(o *model.Object, _ *model.Machine) {
			o.Fields = append(o.Fields, &model.Field{Name: "phase", Type: "string"})
			o.Machines = append(o.Machines, &model.Machine{Name: "phases", Field: "phase", States: []*model.State{{Name: "One", Initial: true}}})
			o.Machines[0].Transitions[0].Effects["phase"] = "'One'"
		}, model.CodeEffectStatus, "status field"},
		{"an identity", func(_ *model.Object, m *model.Machine) { m.Transitions[0].Effects["id"] = "a" }, model.CodeEffectIdentity, "identity"},
		{"a type that does not fit", func(_ *model.Object, m *model.Machine) { m.Transitions[0].Effects["attempts"] = "'many'" }, model.CodeEffectType, "; the field holds an int"},
		{"a double into an int", func(_ *model.Object, m *model.Machine) { m.Transitions[0].Effects["attempts"] = "1.5" }, model.CodeEffectType, "; the field holds an int"},
		{"no expression", func(_ *model.Object, m *model.Machine) { m.Transitions[0].Effects["note"] = " " }, model.CodeEffectType, "no expression"},
		{"an enum literal outside it", func(o *model.Object, m *model.Machine) {
			model.FieldNamed(o, "a").Enum = []string{"x", "y"}
			m.Transitions[0].Effects["a"] = "'z'"
		}, model.CodeEffectType, `"z" is not one of`},
		{"a number literal past the field's max", func(o *model.Object, m *model.Machine) {
			model.FieldNamed(o, "attempts").Max = new(float64)
			*model.FieldNamed(o, "attempts").Max = 2
			m.Transitions[0].Effects["attempts"] = "7"
		}, model.CodeEffectType, "attempts: it is above its max 2"},
		{"a list literal past the field's max_length", func(o *model.Object, m *model.Machine) {
			one := 1
			model.FieldNamed(o, "tags").MaxLength = &one
			m.Transitions[3].Effects["tags"] = "['a', 'b']"
		}, model.CodeEffectType, "tags: it is longer than its max_length 1"},
		{"two machines set one field on one event", func(o *model.Object, _ *model.Machine) {
			o.Fields = append(o.Fields, &model.Field{Name: "phase", Type: "string"})
			o.Machines = append(o.Machines, &model.Machine{Name: "phases", Field: "phase", States: []*model.State{{Name: "One", Initial: true}},
				Transitions: []*model.Transition{{From: "One", To: "One", Event: "Retried", Effects: map[string]string{"attempts": "0"}}}})
		}, model.CodeEffectConflict, "both set Ticket.attempts on Retried"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := effectsProject(t)
			_, o := object(p, "Ops", "Ticket")
			c.mut(o, o.Machines[0])
			var got []string
			for _, pr := range validate(p) {
				if pr.Code == c.code {
					got = append(got, pr.Message)
					assert.True(t, strings.HasPrefix(pr.Field, "effects/"), "the cell: %q", pr.Field)
				}
			}
			require.Len(t, got, 1, "%v", contracttest.CodesOf(validate(p)))
			assert.Contains(t, got[0], c.msg)
		})
	}
	// More than 64 effects is structural: a write refuses it.
	p := effectsProject(t)
	_, o := object(p, "Ops", "Ticket")
	for i := range model.MaxEffects + 1 {
		o.Machines[0].Transitions[3].Effects["f"+strconv.Itoa(i)] = "1"
	}
	assert.Contains(t, contracttest.CodesOf(validate(p)), model.CodeInvalid)
	assert.True(t, model.BlocksWrite(validate(p)))
}

// An event goes to every machine of the object, as in a flow: they take it
// together (each one with a transition on it must), and every fired
// transition's effects apply at once, from the values before.
func TestSimulate_EveryMachineTakesTheEvent(t *testing.T) {
	doc := `
contexts:
  - name: Ops
    objects:
      - name: Pair
        kind: aggregate
        fields:
          - {name: id, type: uuid, identity: true}
          - {name: sa, type: string}
          - {name: sb, type: string}
          - {name: x, type: integer, required: true}
          - {name: y, type: integer, required: true}
        machines:
          - name: a
            field: sa
            states: [{name: A0, initial: true}, {name: A1, terminal: true}]
            transitions: [{from: A0, to: A1, event: Go, effects: {x: y + 1}}]
          - name: b
            field: sb
            states: [{name: B0, initial: true}, {name: B1, terminal: true}]
            transitions: [{from: B0, to: B1, event: Go, guard: x < 5, effects: {y: x + 1}}]
      - {name: Go, kind: event}
`
	p := &model.Project{Name: "Pair", Namespace: "com.example.pair"}
	d, err := model.ParseDocument([]byte(doc))
	require.NoError(t, err)
	_, err = model.ApplyDocument(p, d)
	require.NoError(t, err)
	c, o := object(p, "Ops", "Pair")
	sc, err := model.NewScope(New(), p, model.Resolve(p))
	require.NoError(t, err)
	run := func(obj map[string]any) model.SimOutput {
		out, err := model.Simulate(context.Background(), p, sc, c, o, o.Machines[0], model.SimInput{Object: obj, Events: []model.SimEvent{{Name: "Go"}}})
		require.NoError(t, err)
		return out
	}
	out := run(map[string]any{"x": 1, "y": 2})
	step := out.Steps[0]
	assert.Equal(t, model.SimFired, step.Outcome)
	require.Len(t, step.Others, 1)
	assert.Equal(t, model.SimOther{Machine: "Ops.Pair#b", From: "B0", To: "B1", Outcome: model.SimFired, Fired: "B0:Go:B1", Note: "B1 is terminal"}, step.Others[0])
	assert.Equal(t, map[string]any{"x": int64(3), "y": int64(2), "sa": "A1", "sb": "B1"}, out.Object, "both from the values before: x = 2+1, y = 1+1")

	// b's guard fails: neither moves.
	out = run(map[string]any{"x": 7, "y": 2})
	step = out.Steps[0]
	assert.Equal(t, model.SimBlocked, step.Outcome)
	assert.Contains(t, step.Note, "Pair#b does not take Go")
	assert.Equal(t, model.SimBlocked, step.Others[0].Outcome)
	assert.Equal(t, map[string]any{"x": int64(7), "y": int64(2), "sa": "A0", "sb": "B0"}, out.Object)
}

// Every pair of writers is a conflict, not only each against the first.
func TestValidate_EffectConflictsEveryPair(t *testing.T) {
	p := effectsProject(t)
	_, o := object(p, "Ops", "Ticket")
	for _, n := range []string{"p", "q"} {
		o.Fields = append(o.Fields, &model.Field{Name: n, Type: "string"})
		o.Machines = append(o.Machines, &model.Machine{Name: n + "m", Field: n, States: []*model.State{{Name: "One", Initial: true}},
			Transitions: []*model.Transition{{From: "One", To: "One", Event: "Retried", Effects: map[string]string{"attempts": "0"}}}})
	}
	n := 0
	for _, pr := range validate(p) {
		if pr.Code == model.CodeEffectConflict {
			n++
		}
	}
	assert.Equal(t, 3, n, "lifecycle and pm, lifecycle and qm, pm and qm")
}

// An effect that gives a NaN or an infinity, whole or inside a list,
// errs and blocks the event: no payload can carry one, so the object and
// the output stay JSON (json.Marshal fails on a NaN).
func TestSimulate_EffectNonFiniteBlocks(t *testing.T) {
	for _, src := range []string{"x / 0.0 - x / 0.0", "x / 0.0", "-x / 0.0", "x * 1e308 * 10.0"} {
		t.Run(src, func(t *testing.T) {
			p := effectsProject(t)
			_, o := object(p, "Ops", "Ticket")
			o.Fields = append(o.Fields, &model.Field{Name: "x", Type: "number"}, &model.Field{Name: "xs", Type: "list number"})
			tr := o.Machines[0].Transitions[3] // Open:Tagged:Open
			tr.Effects = map[string]string{"x": src}
			out := simulate(t, p, model.SimInput{Object: map[string]any{"x": 1.0}, Events: []model.SimEvent{{Name: "Tagged"}}})
			require.Len(t, out.Steps, 1)
			assert.Equal(t, model.SimBlocked, out.Steps[0].Outcome)
			require.Len(t, out.Steps[0].Candidates, 1)
			assert.Contains(t, out.Steps[0].Candidates[0].Error, "NaN or an infinity")
			_, err := json.Marshal(out)
			require.NoError(t, err)

			tr.Effects = map[string]string{"xs": "[1.0, " + src + "]"}
			out = simulate(t, p, model.SimInput{Object: map[string]any{"x": 1.0}, Events: []model.SimEvent{{Name: "Tagged"}}})
			assert.Equal(t, model.SimBlocked, out.Steps[0].Outcome)
			_, err = json.Marshal(out)
			require.NoError(t, err)
		})
	}
	// A finite double still fires.
	p := effectsProject(t)
	_, o := object(p, "Ops", "Ticket")
	o.Fields = append(o.Fields, &model.Field{Name: "x", Type: "number"})
	o.Machines[0].Transitions[3].Effects = map[string]string{"x": "x / 4.0"}
	out := simulate(t, p, model.SimInput{Object: map[string]any{"x": 1.0}, Events: []model.SimEvent{{Name: "Tagged"}}})
	assert.Equal(t, model.SimFired, out.Steps[0].Outcome)
	_, err := json.Marshal(out)
	require.NoError(t, err)
}
