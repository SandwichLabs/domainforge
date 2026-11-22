package core

import (
	"context"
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
	ctx := context.Background()
	_, d := checkoutDeps(t, nil)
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
		{[]string{"=1"}, contract.ExitUsage, CodeBadValue},
		{[]string{"total"}, contract.ExitUsage, CodeBadValue},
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
	out, err := RuleCheck().Run(ctx, d, RuleCheckIn{Object: "Ordering.Order", Event: "PaymentReceived", Field: "total", Expr: "event.amount"})
	require.NoError(t, err)
	assert.True(t, out.Data.Valid)
	out, err = RuleCheck().Run(ctx, d, RuleCheckIn{Object: "Ordering.Order", Field: "total", Expr: "1"})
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
	ctx := context.Background()
	_, d := checkoutDeps(t, nil)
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
	assert.Equal(t, map[string]any{"total": map[string]any{"amount": float64(5), "currency": "EUR"}, "status": "paid"}, sim.Data.Object)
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

// A rule that fails after every step is listed with each step, but said
// once as a problem: the problems stay bounded by the rules, not the
// events.
func TestSimulate_RuleProblemsOncePerRule(t *testing.T) {
	ctx := context.Background()
	_, d := checkoutDeps(t, nil)
	_, err := MachineTransitionAdd().Run(ctx, d, MachineTransitionAddIn{Machine: "Ordering.Order#lifecycle", From: "Draft", To: "Draft", Event: "OrderShipped"})
	require.NoError(t, err)
	events := make([]string, model.MaxSimEvents)
	for i := range events {
		events[i] = "OrderShipped"
	}
	res, err := MachineSimulate().Run(ctx, d, MachineSimulateIn{Machine: "Ordering.Order#lifecycle", Event: events})
	require.NoError(t, err)
	assert.Len(t, res.Data.Steps[len(events)-1].Rules, 2, "R-001 and R-002 cannot be evaluated on an empty object")
	n := 0
	for _, pr := range res.Problems {
		if pr.Code == CodeSimRuleFailed {
			n++
		}
	}
	assert.Equal(t, 2, n)
}
