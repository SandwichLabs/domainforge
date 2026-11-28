package gen

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/gen/evalrt"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// The table of docs/project-behaviour.md, A rule on an object: each rule
// on its state through InstanceRules (object check) and CheckObject (both
// the same result, and unchecked with the same missing field), plus the
// fields dropped for a type issue (unchecked, never evaluated).
const evalAbsentObject = `
contexts:
  - name: Ab
    objects:
      - name: Money
        kind: value_object
        fields:
          - {name: amount, type: decimal}
      - name: Addr
        kind: value_object
        fields:
          - {name: country, type: string}
      - name: Ticket
        kind: aggregate
        fields:
          - {name: returnedOn, type: date}
          - {name: borrowedOn, type: date}
          - {name: status, type: string}
          - {name: assignee, type: string}
          - {name: resolution, type: integer}
          - {name: x, type: integer}
          - {name: y, type: integer}
          - {name: a, type: integer}
          - {name: zero, type: integer}
          - {name: d, type: decimal}
          - {name: xs, type: list integer}
          - {name: total, type: Money}
          - {name: country, type: string}
          - {name: shipping, type: Addr}
          - {name: k, type: string}
          - {name: z, type: string}
        rules:
          - {id: R-001, expression: "!has(self.returnedOn) || returnedOn >= borrowedOn"}
          - {id: R-002, expression: "returnedOn >= borrowedOn || !has(self.returnedOn)"}
          - {id: R-003, expression: "!(status in ['in_progress', 'resolved']) || has(self.assignee)"}
          - {id: R-004, expression: "status != 'resolved' || resolution > 0"}
          - {id: R-005, expression: "x > 0 && y > 0"}
          - {id: R-006, expression: "1 / zero > 0 || x > 0"}
          - {id: R-007, expression: "d > 1.5"}
          - {id: R-008, expression: "total.amount > 1.0"}
          - {id: R-009, expression: "xs[0] > 0"}
          - {id: R-010, expression: "xs.filter(v, v > a).size() > 0"}
          - {id: R-011, expression: "has(self.total.amount)"}
          - {id: R-012, expression: "self.y > 0 || x > 0"}
          # A fused conditional: only the branch taken counts, so a key the
          # embedded value lacks is no absent top-level field of its name.
          - {id: R-013, expression: "(has(self.shipping) ? shipping.country : self.country) == 'US'"}
          - {id: R-014, expression: "(x > 0 ? (y > 0 ? self.k : self.z) : self.k) == ''"}
`

// evalAbsentCases are the table's states, with what each rule gives
// (unchecked:FIELD for unchecked, missing FIELD).
var evalAbsentCases = []struct {
	state map[string]any
	want  map[string]string
}{
	{map[string]any{"borrowedOn": "2026-03-02", "status": "open", "zero": 0}, map[string]string{
		"R-001": "pass", "R-002": "pass", "R-003": "pass", "R-004": "pass", "R-005": "unchecked:x", "R-006": "error",
		"R-007": "unchecked:d", "R-008": "unchecked:total", "R-009": "unchecked:xs", "R-011": "unchecked:total", "R-012": "unchecked:y",
		"R-013": "unchecked:country", "R-014": "unchecked:x"}},
	{map[string]any{"status": "resolved", "d": nil, "total": map[string]any{}, "xs": []any{1, 2}, "x": 1, "shipping": map[string]any{}}, map[string]string{
		"R-003": "fail", "R-004": "unchecked:resolution", "R-005": "unchecked:y", "R-007": "error", "R-008": "error",
		"R-009": "pass", "R-010": "unchecked:a", "R-011": "fail", "R-012": "pass", "R-013": "error"}},
	{map[string]any{"xs": []any{}, "total": nil, "shipping": map[string]any{"country": "US"}, "x": 1, "y": 0, "k": ""}, map[string]string{
		"R-009": "error", "R-011": "fail", "R-013": "pass", "R-014": "unchecked:z"}},
	// A field that does not convert is dropped: a rule that reads it is
	// unchecked without evaluating it, has() guard or not.
	{map[string]any{"returnedOn": "not a date", "borrowedOn": "2026-03-02"}, map[string]string{"R-001": "unchecked:returnedOn", "R-002": "unchecked:returnedOn"}},
}

func TestEval_EvalRuleTableAgrees(t *testing.T) {
	t.Parallel()
	p := projectFrom(t, evalAbsentObject)
	ev, _ := evalBundle(t, p)
	or := newEvalOracle(t, p)
	c := p.Contexts[0]
	var o *model.Object
	for _, x := range c.Objects {
		if x.Name == "Ticket" {
			o = x
		}
	}
	require.NotNil(t, o)
	ctx := context.Background()
	for _, tc := range evalAbsentCases {
		mp := evalWireModel(t, tc.state)
		fields, err := model.CheckInstance(ctx, p, or.sc, o, mp)
		require.NoError(t, err)
		rules, err := model.InstanceRules(ctx, p, or.sc, c, o, mp, fields.Unconverted)
		require.NoError(t, err)
		got, err := ev.CheckObject(c.Name+"."+o.Name, evalWire(t, tc.state))
		require.NoError(t, err)
		for i, r := range rules {
			g := got.Rules[i]
			assert.Equal(t, r.Result, g.Result, "%s %v: %s / %v", r.ID, tc.state, r.Error, g.Error)
			assert.Equal(t, r.Missing, g.Missing, "%s %v", r.ID, tc.state)
			want, ok := tc.want[r.ID]
			if !ok {
				continue
			}
			res := r.Result
			if res == model.ResultUnchecked {
				require.Len(t, r.Missing, 1, r.ID)
				res += ":" + r.Missing[0]
			}
			assert.Equal(t, want, res, "%s %v: %s", r.ID, tc.state, r.Error)
		}
	}
}

// A rule's result in a simulation, evaluated dynamically: pass, then
// unchecked when a step's status makes it need a field the object leaves
// out (listed, with was and missing), then "now holds" (was unchecked)
// once an effect sets it; the same through model.Simulate and the
// evaluator's Simulate.
const evalAbsentMachine = `
contexts:
  - name: Ab
    objects:
      - {name: Resolve, kind: event}
      - {name: Fix, kind: event}
      - name: Ticket
        kind: aggregate
        fields:
          - {name: status, type: string}
          - {name: resolution, type: integer}
        machines:
          - name: lifecycle
            field: status
            states:
              - {name: open, initial: true}
              - {name: resolved}
            transitions:
              - {from: open, to: resolved, event: Resolve}
              - {from: resolved, to: resolved, event: Fix, effects: {resolution: "1"}}
        rules:
          - {id: R-001, expression: "status != 'resolved' || resolution > 0"}
          - {id: R-002, expression: "!has(self.resolution) || resolution > 0"}
`

func TestEval_SimulateUncheckedChanges(t *testing.T) {
	t.Parallel()
	p := projectFrom(t, evalAbsentMachine)
	ev, _ := evalBundle(t, p)
	or := newEvalOracle(t, p)
	c := p.Contexts[0]
	o := c.Objects[2]
	want, err := model.Simulate(context.Background(), p, or.sc, c, o, o.Machines[0], model.SimInput{Events: []model.SimEvent{{Name: "Resolve"}, {Name: "Fix"}}})
	require.NoError(t, err)
	require.Len(t, want.Steps, 2)
	assert.Empty(t, want.StartRules)
	assert.Equal(t, []model.SimRuleResult{{Rule: "R-001", Result: model.ResultUnchecked, Was: model.ResultPass, Missing: []string{"resolution"}}}, want.Steps[0].Rules)
	assert.Equal(t, []model.SimRuleResult{{Rule: "R-001", Result: model.ResultPass, Was: model.ResultUnchecked}}, want.Steps[1].Rules, "R-002 held throughout")
	assert.Empty(t, want.Unchecked)

	got, err := ev.Simulate(evalrt.SimInput{Object: "Ab.Ticket", Events: []evalrt.SimEvent{{Name: "Resolve"}, {Name: "Fix"}}})
	require.NoError(t, err)
	require.Len(t, got.Steps, 2)
	assert.Equal(t, []evalrt.RuleChange{{ID: "R-001", Result: evalrt.ResultUnchecked, Was: evalrt.ResultPass, Missing: []string{"resolution"}}}, got.Steps[0].Rules)
	assert.Equal(t, []evalrt.RuleChange{{ID: "R-001", Result: evalrt.ResultPass, Was: evalrt.ResultUnchecked}}, got.Steps[1].Rules)
	assert.Empty(t, got.Unchecked)

	// Stopped after Resolve, the rule is unchecked at the end.
	want, err = model.Simulate(context.Background(), p, or.sc, c, o, o.Machines[0], model.SimInput{Events: []model.SimEvent{{Name: "Resolve"}}})
	require.NoError(t, err)
	assert.Equal(t, []model.SimRuleUnchecked{{Rule: "R-001", Missing: []string{"resolution"}}}, want.Unchecked)
}
