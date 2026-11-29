package core

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// Effects and with: values through the commands (REQ-039, G2).

func paidOf(t *testing.T, d Deps) *model.Transition {
	t.Helper()
	p, _, err := loadProject(d)
	require.NoError(t, err)
	o := model.ObjectNamed(model.ContextNamed(p, "Ordering"), "Order")
	return model.TransitionKeyed(o.Machines[0], "Placed:PaymentReceived:Paid")
}

func TestEffects_Ops(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, d := checkoutDepsG2(t)
	const tr = "Ordering.Order#lifecycle/Placed:Paid"
	edit := func(in MachineTransitionEditIn) (Result[EditOut], error) {
		in.Transition = tr
		return MachineTransitionEdit().Run(ctx, d, in)
	}
	// Set two, split at the first =; a type error is semantic: written.
	res, err := edit(MachineTransitionEditIn{Effect: []string{"total = event.amount", "placedAt=placedAt == placedAt"}})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"total": "event.amount", "placedAt": "placedAt == placedAt"}, paidOf(t, d).Effects)
	assert.True(t, hasProblemCode(res.Problems, model.CodeEffectType), "%v", res.Problems)
	// FIELD= removes one; clear and set replaces them all.
	_, err = edit(MachineTransitionEditIn{Effect: []string{"placedAt="}})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"total": "event.amount"}, paidOf(t, d).Effects)
	_, err = edit(MachineTransitionEditIn{EffectsClear: true, Effect: []string{"placedAt=placedAt"}})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"placedAt": "placedAt"}, paidOf(t, d).Effects)
	_, err = edit(MachineTransitionEditIn{EffectsClear: true})
	require.NoError(t, err)
	assert.Nil(t, paidOf(t, d).Effects)

	// Refused, nothing written: a target no effect may have, a malformed
	// argument, too many, too large.
	for _, c := range []struct {
		args []string
		exit int
		code string
	}{
		{[]string{"status='paid'"}, contract.ExitInvalid, model.CodeEffectStatus},
		{[]string{"id='x'"}, contract.ExitInvalid, model.CodeEffectIdentity},
		{[]string{"nope=1"}, contract.ExitInvalid, model.CodeEffectUnknownField},
		{[]string{"=1"}, contract.ExitUsage, model.CodeBadValue},
		{[]string{"total"}, contract.ExitUsage, model.CodeBadValue},
		{[]string{"total=" + strings.Repeat("x", MaxCheckExpr+1)}, contract.ExitUsage, model.CodeTooLarge},
		{manyEffects(model.MaxEffects + 1), contract.ExitUsage, model.CodeTooLarge},
	} {
		_, err := edit(MachineTransitionEditIn{Effect: c.args})
		assert.Equal(t, c.exit, contract.ExitCode(err), "%.40v", c.args)
		assert.True(t, isProblem(err, c.code), "%.40v: %v", c.args, err)
		assert.Nil(t, paidOf(t, d).Effects)
	}

	// add takes effects too.
	_, err = MachineTransitionAdd().Run(ctx, d, MachineTransitionAddIn{Machine: "Ordering.Order#lifecycle", From: "Shipped", To: "Refunded", Event: "OrderRefunded",
		Effect: []string{"total={'amount': 0.0, 'currency': total.currency}"}})
	require.NoError(t, err)
	p, _, err := loadProject(d)
	require.NoError(t, err)
	o := model.ObjectNamed(model.ContextNamed(p, "Ordering"), "Order")
	assert.Equal(t, map[string]string{"total": "{'amount': 0.0, 'currency': total.currency}"}, model.TransitionKeyed(o.Machines[0], "Shipped:OrderRefunded:Refunded").Effects)

	// rule check --field checks a value of the field's type.
	out, err := RuleTypecheck().Run(ctx, d, RuleCheckIn{Object: "Ordering.Order", Event: "PaymentReceived", Field: "total", Expression: "event.amount"})
	require.NoError(t, err)
	assert.True(t, out.Data.Valid)
	out, err = RuleTypecheck().Run(ctx, d, RuleCheckIn{Object: "Ordering.Order", Field: "total", Expression: "1"})
	require.NoError(t, err)
	assert.False(t, out.Data.Valid)
	assert.Equal(t, model.CodeEffectType, out.Problems[0].Code)
}

func manyEffects(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("f%d=1", i)
	}
	return out
}

func hasProblemCode(ps []contract.Problem, code string) bool {
	for _, p := range ps {
		if p.Code == code {
			return true
		}
	}
	return false
}

func TestWith_Ops(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, d := checkoutDepsG2(t)
	_, err := FlowInstanceAdd().Run(ctx, d, FlowInstanceAddIn{Flow: "Ordering.PlaceOrder", Name: "second", Aggregate: "Order", Start: "Placed",
		With: []string{`total={"amount": 5, "currency": "EUR"}`, "lines=[]"}})
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"total": map[string]any{"amount": int64(5), "currency": "EUR"}, "lines": []any{}}, placeOrder(t, d).Instances[0].With)

	edit := func(with []string, clear bool) error {
		_, err := FlowInstanceEdit().Run(ctx, d, FlowInstanceEditIn{Flow: "Ordering.PlaceOrder", Name: "second", With: with, WithClear: clear})
		return err
	}
	require.NoError(t, edit([]string{"lines="}, false))
	assert.Equal(t, []string{"total"}, keys(placeOrder(t, d).Instances[0].With))
	assert.Equal(t, contract.ExitInvalid, contract.ExitCode(edit([]string{"status=placed"}, false)), "start says where it starts")
	assert.Equal(t, contract.ExitInvalid, contract.ExitCode(edit([]string{"nope=1"}, false)))
	assert.Equal(t, contract.ExitUsage, contract.ExitCode(edit([]string{"total=null"}, false)))
	assert.Equal(t, contract.ExitUsage, contract.ExitCode(edit([]string{"total=[1"}, false)))
	big := `lines=[` + strings.Repeat(`"x",`, 2000) + `"x"]`
	assert.Equal(t, contract.ExitUsage, contract.ExitCode(edit([]string{big}, false)), "over the payload limits")
	require.NoError(t, edit(nil, true))
	assert.Nil(t, placeOrder(t, d).Instances[0].With)

	// simulate starts from the with: values, under --object's.
	require.NoError(t, edit([]string{`total={"amount": 5, "currency": "EUR"}`}, false))
	_, err = MachineTransitionEdit().Run(ctx, d, MachineTransitionEditIn{Transition: "Ordering.Order#lifecycle/Placed:Paid", Effect: []string{"total=event.amount"}})
	require.NoError(t, err)
	sim, err := MachineSimulate().Run(ctx, d, MachineSimulateIn{Machine: "Ordering.Order#lifecycle", Flow: "PlaceOrder", Instance: "second",
		Event: []string{`PaymentReceived={"amount": {"amount": 5, "currency": "EUR"}}`}})
	require.NoError(t, err)
	assert.Equal(t, "Paid", sim.Data.Final, "the guard read the with: total")
	assert.Equal(t, map[string]any{"total": map[string]any{"amount": "5", "currency": "EUR"}, "status": "paid"}, sim.Data.Object, "a decimal result is its exact text")
	sim, err = MachineSimulate().Run(ctx, d, MachineSimulateIn{Machine: "Ordering.Order#lifecycle", Flow: "PlaceOrder", Instance: "second",
		Object: `{"total": {"amount": 7, "currency": "EUR"}}`, Event: []string{`PaymentReceived={"amount": {"amount": 5, "currency": "EUR"}}`}})
	require.NoError(t, err)
	assert.Equal(t, "Placed", sim.Data.Final, "--object wins key by key")

	// Renaming the field renames the with: key and the effect key; rm lists
	// the flow and the transition.
	rn, err := Rename().Run(ctx, d, RenameIn{Ref: "Ordering.Order.total", NewName: "due"})
	require.NoError(t, err)
	assert.Equal(t, []string{"due"}, keys(placeOrder(t, d).Instances[0].With))
	assert.Equal(t, map[string]string{"due": "event.amount"}, paidOf(t, d).Effects)
	var labels []string
	for _, r := range rn.Data.AlsoRefs {
		labels = append(labels, r.Label)
	}
	assert.Contains(t, labels, "flow Ordering.PlaceOrder")
	assert.Contains(t, labels, "transition Ordering.Order#lifecycle/Placed:PaymentReceived:Paid")
}

func keys(m map[string]any) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

// Rules are a baseline at the start, then reported only when a step
// changes their result; a rule the object cannot be checked on (it leaves
// out a field the rule reads) is one summary, never a failure per step.
func TestSimulate_RuleChangesOnly(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, d := checkoutDepsG2(t)
	_, err := MachineTransitionAdd().Run(ctx, d, MachineTransitionAddIn{Machine: "Ordering.Order#lifecycle", From: "Draft", To: "Draft", Event: "OrderShipped"})
	require.NoError(t, err)
	events := make([]string, model.MaxSimEvents)
	for i := range events {
		events[i] = "OrderShipped"
	}
	count := func(res Result[model.SimOutput], code string) int {
		n := 0
		for _, pr := range res.Problems {
			if pr.Code == code {
				n++
			}
		}
		return n
	}
	res, err := MachineSimulate().Run(ctx, d, MachineSimulateIn{Machine: "Ordering.Order#lifecycle", Event: events})
	require.NoError(t, err)
	for _, s := range res.Data.Steps {
		require.Empty(t, s.Rules)
	}
	assert.Len(t, res.Data.Unchecked, 2, "R-001 and R-002 read lines and total, which the object leaves out")
	assert.Equal(t, 0, count(res, CodeSimRuleFailed))
	assert.Equal(t, 1, count(res, CodeSimRuleUnchecked))

	// A rule that fails from the start is the baseline, not a step's.
	obj := `{"total": {"amount": 5, "currency": "EUR"}, "lines": [{"quantity": 1, "price": {"amount": 4, "currency": "EUR"}}]}`
	res, err = MachineSimulate().Run(ctx, d, MachineSimulateIn{Machine: "Ordering.Order#lifecycle", Object: obj, Event: events[:3]})
	require.NoError(t, err)
	require.Len(t, res.Data.StartRules, 1)
	assert.Equal(t, "R-001", res.Data.StartRules[0].Rule)
	for _, s := range res.Data.Steps {
		assert.Empty(t, s.Rules, "nothing a rule reads changed")
	}

	// An effect that breaks it, then one that mends it: two changes.
	_, err = MachineTransitionEdit().Run(ctx, d, MachineTransitionEditIn{Transition: "Ordering.Order#lifecycle/Draft:OrderShipped:Draft",
		Effect: []string{"total={'amount': total.amount == 4.0 ? 9.0 : 4.0, 'currency': 'EUR'}"}})
	require.NoError(t, err)
	res, err = MachineSimulate().Run(ctx, d, MachineSimulateIn{Machine: "Ordering.Order#lifecycle", Object: obj, Event: events[:3]})
	require.NoError(t, err)
	var got []string
	for _, s := range res.Data.Steps {
		for _, r := range s.Rules {
			got = append(got, r.Rule+" "+r.Was+">"+r.Result)
		}
	}
	assert.Equal(t, []string{"R-001 fail>pass", "R-001 pass>fail", "R-001 fail>pass"}, got)
	assert.Equal(t, 1, count(res, CodeSimRuleFailed), "said once")
}

// A change's values are cut at 256 bytes, and a run's changes stop at
// 64 KiB, with a note.
func TestSimulate_ChangesAreBounded(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, d := checkoutDepsG2(t)
	_, err := MachineTransitionAdd().Run(ctx, d, MachineTransitionAddIn{Machine: "Ordering.Order#lifecycle", From: "Draft", To: "Draft", Event: "OrderShipped",
		Effect: []string{"lines=lines.size() > 1 ? [lines[1], lines[0]] : lines"}})
	require.NoError(t, err)
	line := func(n int) string {
		return fmt.Sprintf(`{"quantity": %d, "price": {"amount": 1, "currency": "%s"}}`, n, strings.Repeat("E", 300))
	}
	obj := `{"lines": [` + line(1) + "," + line(2) + `]}`
	events := make([]string, model.MaxSimEvents)
	for i := range events {
		events[i] = "OrderShipped"
	}
	res, err := MachineSimulate().Run(ctx, d, MachineSimulateIn{Machine: "Ordering.Order#lifecycle", Object: obj, Event: events})
	require.NoError(t, err)
	first := res.Data.Steps[0].Changes
	require.NotEmpty(t, first)
	assert.True(t, first[0].Truncated)
	s, ok := first[0].After.(string)
	require.True(t, ok)
	assert.Contains(t, s, "(truncated: ")
	assert.LessOrEqual(t, len(s), model.MaxSimValue+40)
	assert.True(t, res.Data.ChangesCut)
	assert.Contains(t, res.Data.Note, "64 KiB")
	assert.Empty(t, res.Data.Steps[len(events)-1].Changes)
	data, err := json.Marshal(res.Data)
	require.NoError(t, err)
	assert.Less(t, len(data), 2<<20, "the output stays bounded")
}

// A refused target names its cell; changing an instance's aggregate drops
// the with: values that are not fields of the new one, and says so.
func TestEffects_RefusalsAndForeignWith(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, d := checkoutDepsG2(t)
	_, err := MachineTransitionEdit().Run(ctx, d, MachineTransitionEditIn{Transition: "Ordering.Order#lifecycle/Placed:Paid", Effect: []string{"status='x'"}})
	require.Error(t, err)
	assert.Equal(t, "effects/status", contract.ProblemsOf(err)[0].Field)

	_, err = FlowInstanceAdd().Run(ctx, d, FlowInstanceAddIn{Flow: "Ordering.PlaceOrder", Name: "second", Aggregate: "Order",
		With: []string{`total={"amount": 5, "currency": "EUR"}`}})
	require.NoError(t, err)
	_, err = FlowInstanceEdit().Run(ctx, d, FlowInstanceEditIn{Flow: "Ordering.PlaceOrder", Name: "second", With: []string{"nope=1"}})
	assert.Equal(t, "with/nope", contract.ProblemsOf(err)[0].Field)
	agg := "Payments.Payment"
	res, err := FlowInstanceEdit().Run(ctx, d, FlowInstanceEditIn{Flow: "Ordering.PlaceOrder", Name: "second", Aggregate: &agg})
	require.NoError(t, err)
	assert.Nil(t, placeOrder(t, d).Instances[0].With, "Payment has no total")
	require.Len(t, res.Data.AlsoRefs, 1)
	assert.Equal(t, RelChanged, res.Data.AlsoRefs[0].Relation)
	assert.Contains(t, res.Data.AlsoRefs[0].Label, "no longer starts with total")
}
