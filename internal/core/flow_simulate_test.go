package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// flow simulate (issue #47, REQ-043): the checkout example's PlaceOrder
// run end to end, by What a flow means.

// Checkout's sample payloads.
const (
	runOrder10   = `Order={"lines": [{"quantity": 1, "price": {"amount": 10, "currency": "EUR"}}], "total": {"amount": 10, "currency": "EUR"}}`
	runPayment10 = `Payments.Payment={"amount": {"amount": 10, "currency": "EUR"}}`
)

// sp is a pointer to s: an input given.
func sp(s string) *string { return &s }

func eur(n int) string { return fmt.Sprintf(`{"amount": {"amount": %d, "currency": "EUR"}}`, n) }

// runEnd is a run's end as end@step (done alone).
func runEnd(out model.FlowRunOutput) string {
	if out.At == 0 {
		return out.End
	}
	return fmt.Sprintf("%s@%d", out.End, out.At)
}

// finalStates are each instance's machines' final states: instance=state.
func finalStates(out model.FlowRunOutput) []string {
	var got []string
	for _, fo := range out.Final {
		for _, m := range fo.Machines {
			got = append(got, fo.Instance+"="+m.State)
		}
	}
	return got
}

// The happy path and each failure path of PlaceOrder: CapturePayment
// delivers one payment to the payment and the order together (all or
// none), and its failure path declines the payment and cancels the order
// (instances: [order, payment]).
func TestFlowSimulate_CheckoutEnds(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, d := checkoutDeps(t, nil)
	order10 := `order={"lines": [{"quantity": 1, "price": {"amount": 10, "currency": "EUR"}}], "total": {"amount": 10, "currency": "EUR"}}`
	pay := func(n int) string { return fmt.Sprintf(`payment={"amount": {"amount": %d, "currency": "EUR"}}`, n) }
	cases := []struct {
		name    string
		in      FlowSimulateIn
		end     string
		states  []string
		failure string // the failure path taken
	}{
		{"happy path", FlowSimulateIn{InstancePayload: []string{order10, pay(10)}, Payload: []string{"CapturePayment=" + eur(10)}},
			"done", []string{"order=Paid", "payment=Captured"}, ""},
		{"no lines: the guard fails", FlowSimulateIn{InstancePayload: []string{`order={"lines": []}`}},
			"failed@1", []string{"order=Draft", "payment=Pending"}, "The order has no lines"},
		{"no lines given: the guard errs, which blocks too", FlowSimulateIn{},
			"failed@1", []string{"order=Draft", "payment=Pending"}, "The order has no lines"},
		{"the amount is neither's: both compensated", FlowSimulateIn{InstancePayload: []string{order10, pay(10)}, Payload: []string{"2=" + eur(9)}},
			"failed@2", []string{"order=Cancelled", "payment=Declined"}, "The amount received is not the payment's amount or the order's total"},
		{"the order would take it, the payment not: none moves, both compensated", FlowSimulateIn{InstancePayload: []string{order10, pay(9)}, Payload: []string{"CapturePayment=" + eur(10)}},
			"failed@2", []string{"order=Cancelled", "payment=Declined"}, "The amount received is not the payment's amount or the order's total"},
		{"the payment would take it, the order not", FlowSimulateIn{InstancePayload: []string{`order={"lines": [{"quantity": 1, "price": {"amount": 9, "currency": "EUR"}}], "total": {"amount": 9, "currency": "EUR"}}`, pay(10)}, Payload: []string{"CapturePayment=" + eur(10)}},
			"failed@2", []string{"order=Cancelled", "payment=Declined"}, "The amount received is not the payment's amount or the order's total"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			c.in.Flow = "PlaceOrder"
			res, err := FlowSimulate().Run(ctx, d, c.in)
			require.NoError(t, err)
			out := res.Data
			assert.Equal(t, c.end, runEnd(out))
			assert.Equal(t, c.states, finalStates(out))
			last := out.Steps[len(out.Steps)-1]
			if c.failure == "" {
				assert.Nil(t, last.Failure)
				assert.Len(t, out.Steps, 2)
				require.Len(t, last.Instances, 2, "CapturePayment reports each of its instances")
				assert.Equal(t, "payment", last.Instances[0].Instance)
				assert.Equal(t, "order", last.Instances[1].Instance)
				return
			}
			require.NotNil(t, last.Failure)
			assert.Equal(t, c.failure, last.Failure.When)
			assert.Equal(t, model.FlowStepBlocked, last.Outcome)
			assert.True(t, hasProblemCode(res.Problems, CodeFlowStepBlocked))
			if last.Step == 2 {
				require.Len(t, last.Failure.Deliveries, 2, "its event goes to both instances it names")
				assert.Equal(t, "order", last.Failure.Deliveries[0].Instance)
				assert.Equal(t, "payment", last.Failure.Deliveries[1].Instance)
				for _, si := range last.Instances {
					for _, m := range si.Machines {
						assert.NotEqual(t, model.SimFired, m.Outcome, "all or none: %s", si.Instance)
					}
				}
			}

			// The same run as a check: the end it had passes, another fails.
			in := c.in
			in.Expect = sp(c.end)
			_, err = FlowSimulate().Run(ctx, d, in)
			require.NoError(t, err)
			in.Expect = sp("done")
			_, err = FlowSimulate().Run(ctx, d, in)
			assert.Equal(t, contract.ExitInvalid, contract.ExitCode(err))
		})
	}
}

// A failure path's event goes to the step's instance only; with no
// failure path the flow is stuck; another failure path can be chosen.
func TestFlowSimulate_FailurePaths(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, d := checkoutDepsG2(t)
	res, err := FlowSimulate().Run(ctx, d, FlowSimulateIn{Flow: "PlaceOrder", InstancePayload: []string{runOrder10, runPayment10}, Payload: []string{"CapturePayment=" + eur(9)}})
	require.NoError(t, err)
	f := res.Data.Steps[1].Failure
	require.NotNil(t, f)
	require.NotNil(t, f.Delivery)
	assert.Equal(t, "Payments.Payment", f.Delivery.Instance)
	assert.Equal(t, "PaymentDeclined", f.Delivery.Event, "spelt as the payment's context reads it")
	require.Len(t, f.Delivery.Machines, 1)
	assert.Equal(t, "Pending:PaymentDeclined:Declined", f.Delivery.Machines[0].Fired)

	// A second failure path, chosen by its when or number.
	_, err = FlowFailureAdd().Run(ctx, d, FlowFailureAddIn{Step: "Ordering.PlaceOrder/MarkPaid", When: "Fraud", Compensation: "Hold it"})
	require.NoError(t, err)
	mark := []string{runOrder10, runPayment10}
	pay := []string{"CapturePayment=" + eur(10), "MarkPaid=" + eur(1)}
	for _, ref := range []string{"Fraud", "2", " Fraud "} {
		res, err = FlowSimulate().Run(ctx, d, FlowSimulateIn{Flow: "PlaceOrder", InstancePayload: mark, Payload: pay, Failure: []string{"MarkPaid=" + ref}})
		require.NoError(t, err)
		f = res.Data.Steps[2].Failure
		require.NotNil(t, f)
		assert.Equal(t, "Fraud", f.When)
		assert.Equal(t, 2, f.Number)
		assert.Nil(t, f.Delivery, "it has no event")
		assert.Equal(t, []string{"Ordering.Order=Placed", "Payments.Payment=Captured"}, finalStates(res.Data))
	}
	_, err = FlowSimulate().Run(ctx, d, FlowSimulateIn{Flow: "PlaceOrder", Failure: []string{"MarkPaid=3"}})
	assert.Equal(t, contract.ExitNotFound, contract.ExitCode(err))

	// With no failure path the blocked step is a dead end: stuck.
	_, err = FlowFailureRm().Run(ctx, d, FlowFailureRmIn{Step: "Ordering.PlaceOrder/PlaceOrder", Failure: "1", Yes: true})
	require.NoError(t, err)
	res, err = FlowSimulate().Run(ctx, d, FlowSimulateIn{Flow: "PlaceOrder", Expect: sp("stuck@PlaceOrder")})
	require.NoError(t, err)
	assert.Equal(t, "stuck@1", runEnd(res.Data))
	assert.Nil(t, res.Data.Steps[0].Failure)
}

// An interruption in place of each step: its event goes to every
// instance as compensation, each machine on its own.
func TestFlowSimulate_InterruptionAtEachStep(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, d := checkoutDepsG2(t)
	_, err := FlowInterruptionAdd().Run(ctx, d, FlowInterruptionAddIn{Flow: "Ordering.PlaceOrder", When: "The customer leaves", Event: "OrderCancelled", Compensation: "Cancel"})
	require.NoError(t, err)
	_, err = FlowInterruptionAdd().Run(ctx, d, FlowInterruptionAddIn{Flow: "Ordering.PlaceOrder", When: "The lights go out"})
	require.NoError(t, err)
	happy := FlowSimulateIn{Flow: "PlaceOrder", InstancePayload: []string{runOrder10, runPayment10}, Payload: []string{"CapturePayment=" + eur(10), "MarkPaid=" + eur(10)}}
	cases := []struct {
		at     string
		steps  int
		states []string
	}{
		{"1", 0, []string{"Ordering.Order=Cancelled", "Payments.Payment=Pending"}},
		{"CapturePayment", 1, []string{"Ordering.Order=Cancelled", "Payments.Payment=Pending"}},
		{"3", 2, []string{"Ordering.Order=Cancelled", "Payments.Payment=Captured"}},
	}
	for _, c := range cases {
		in := happy
		in.Interrupt, in.InterruptAt, in.Expect = "The customer leaves", c.at, sp("interrupted")
		res, err := FlowSimulate().Run(ctx, d, in)
		require.NoError(t, err, c.at)
		out := res.Data
		assert.Len(t, out.Steps, c.steps, c.at)
		assert.Equal(t, c.steps+1, out.At)
		require.NotNil(t, out.Interruption)
		require.Len(t, out.Interruption.Deliveries, 1, "only the order's machine has a transition on OrderCancelled")
		assert.Equal(t, "Ordering.Order", out.Interruption.Deliveries[0].Instance)
		assert.Equal(t, c.states, finalStates(out), c.at)
	}

	// One without an event moves nothing.
	in := happy
	in.Interrupt, in.InterruptAt = "2", "2"
	res, err := FlowSimulate().Run(ctx, d, in)
	require.NoError(t, err)
	assert.Equal(t, "interrupted@2", runEnd(res.Data))
	assert.Empty(t, res.Data.Interruption.Deliveries)
	assert.Equal(t, []string{"Ordering.Order=Placed", "Payments.Payment=Pending"}, finalStates(res.Data))

	// A flow that ends before the interruption's step never reaches it.
	in = FlowSimulateIn{Flow: "PlaceOrder", Interrupt: "1", InterruptAt: "3"}
	res, err = FlowSimulate().Run(ctx, d, in)
	require.NoError(t, err)
	assert.Equal(t, "failed@1", runEnd(res.Data))
	assert.Nil(t, res.Data.Interruption)
	assert.Contains(t, res.Data.Note, "before the interruption at step 3")

	// The interruption needs its step; a step or payload needs the interruption.
	for _, bad := range []FlowSimulateIn{
		{Flow: "PlaceOrder", Interrupt: "1"},
		{Flow: "PlaceOrder", InterruptAt: "1"},
		{Flow: "PlaceOrder", InterruptPayload: "{}"},
		{Flow: "PlaceOrder", Interrupt: "2", InterruptAt: "1", InterruptPayload: "{}"},
	} {
		_, err := FlowSimulate().Run(ctx, d, bad)
		assert.Equal(t, contract.ExitUsage, contract.ExitCode(err), "%+v", bad)
	}
	_, err = FlowSimulate().Run(ctx, d, FlowSimulateIn{Flow: "PlaceOrder", Interrupt: "1", InterruptAt: "4"})
	assert.Equal(t, contract.ExitNotFound, contract.ExitCode(err))
}

// Effects carry across steps: a later step's guard reads what an earlier
// effect wrote. Instances start from with:, under --object.
func TestFlowSimulate_EffectsAndInstances(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, d := checkoutDepsG2(t)
	_, err := MachineTransitionEdit().Run(ctx, d, MachineTransitionEditIn{Transition: "Ordering.Order#lifecycle/Draft:OrderPlaced:Placed",
		Effect: []string{"total={'amount': 7.0, 'currency': 'EUR'}"}})
	require.NoError(t, err)
	in := FlowSimulateIn{Flow: "PlaceOrder", InstancePayload: []string{runOrder10, runPayment10}, Payload: []string{"CapturePayment=" + eur(10), "MarkPaid=" + eur(7)}}
	res, err := FlowSimulate().Run(ctx, d, in)
	require.NoError(t, err)
	assert.Equal(t, "done", runEnd(res.Data), "MarkPaid's guard read the total step 1's effect set")
	require.Len(t, res.Data.Steps[0].Changes, 1)
	assert.Equal(t, "total.amount", res.Data.Steps[0].Changes[0].Path)
	require.NotEmpty(t, res.Data.Steps[0].Rules, "R-001 fails once the total no longer adds up")
	assert.Equal(t, "R-001", res.Data.Steps[0].Rules[0].Rule)
	assert.True(t, hasProblemCode(res.Problems, CodeSimRuleFailed))

	// A declared instance: its start and with:, then --object over it.
	_, err = FlowInstanceAdd().Run(ctx, d, FlowInstanceAddIn{Flow: "Ordering.PlaceOrder", Name: "second", Aggregate: "Order", Start: "Placed",
		With: []string{`total={"amount": 5, "currency": "EUR"}`}})
	require.NoError(t, err)
	_, err = FlowStepAdd().Run(ctx, d, FlowStepAddIn{Flow: "Ordering.PlaceOrder", Command: "PaySecond", Instance: "second", Event: "PaymentReceived"})
	require.NoError(t, err)
	in.Payload = append(in.Payload, "PaySecond="+eur(5))
	res, err = FlowSimulate().Run(ctx, d, in)
	require.NoError(t, err)
	assert.Equal(t, "done", runEnd(res.Data))
	assert.Equal(t, []string{"second=Paid", "Ordering.Order=Paid", "Payments.Payment=Captured"}, finalStates(res.Data),
		"the declared instance first; the implicit order is another order")
	in.InstancePayload = append(in.InstancePayload, `second={"total": {"amount": 6, "currency": "EUR"}}`)
	res, err = FlowSimulate().Run(ctx, d, in)
	require.NoError(t, err)
	assert.Equal(t, "stuck@4", runEnd(res.Data), "--object's total wins over with:'s")
	assert.Equal(t, map[string]any{"total": map[string]any{"amount": "6", "currency": "EUR"}, "status": "placed"}, res.Data.Final[0].Object)

	// The implicit order by its qualified name; an unknown instance.
	in.InstancePayload[0] = strings.Replace(runOrder10, "Order=", "Ordering.Order=", 1)
	_, err = FlowSimulate().Run(ctx, d, in)
	require.NoError(t, err)
	_, err = FlowSimulate().Run(ctx, d, FlowSimulateIn{Flow: "PlaceOrder", InstancePayload: []string{"nope={}"}})
	assert.Equal(t, contract.ExitNotFound, contract.ExitCode(err))
}

// The machines of one instance take a step's event together: a second
// machine that cannot take it blocks the step.
func TestFlowSimulate_MachinesMoveTogether(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, d := checkoutDepsG2(t)
	_, err := ObjectFieldAdd().Run(ctx, d, FieldAddIn{Object: "Ordering.Order", Name: "billing", Type: "string"})
	require.NoError(t, err)
	_, err = MachineAdd().Run(ctx, d, MachineAddIn{Machine: "Ordering.Order#billing", Field: "billing"})
	require.NoError(t, err)
	for _, s := range []string{"Open", "Billed"} {
		_, err = MachineStateAdd().Run(ctx, d, MachineStateAddIn{Machine: "Ordering.Order#billing", Name: s, Initial: s == "Open"})
		require.NoError(t, err)
	}
	_, err = MachineTransitionAdd().Run(ctx, d, MachineTransitionAddIn{Machine: "Ordering.Order#billing", From: "Billed", To: "Billed", Event: "OrderPlaced"})
	require.NoError(t, err)
	res, err := FlowSimulate().Run(ctx, d, FlowSimulateIn{Flow: "PlaceOrder", InstancePayload: []string{runOrder10}})
	require.NoError(t, err)
	step := res.Data.Steps[0]
	assert.Equal(t, model.FlowStepBlocked, step.Outcome)
	require.Len(t, step.Machines, 2)
	assert.Equal(t, model.SimBlocked, step.Machines[0].Outcome, "lifecycle could fire, but billing refuses")
	assert.Equal(t, model.SimRejected, step.Machines[1].Outcome)
	assert.Equal(t, "failed@1", runEnd(res.Data))

	_, err = MachineTransitionAdd().Run(ctx, d, MachineTransitionAddIn{Machine: "Ordering.Order#billing", From: "Open", To: "Billed", Event: "OrderPlaced"})
	require.NoError(t, err)
	res, err = FlowSimulate().Run(ctx, d, FlowSimulateIn{Flow: "PlaceOrder", InstancePayload: []string{runOrder10}})
	require.NoError(t, err)
	assert.Equal(t, model.FlowStepFired, res.Data.Steps[0].Outcome)
	assert.Equal(t, []string{"Ordering.Order=Placed", "Ordering.Order=Billed", "Payments.Payment=Declined"}, finalStates(res.Data))
}

// A step that drives nothing just completes.
func TestFlowSimulate_StepsThatJustComplete(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, d := checkoutDepsG2(t)
	_, err := FlowStepAdd().Run(ctx, d, FlowStepAddIn{Flow: "Ordering.PlaceOrder", Command: "Notify", Actor: "Mailer"})
	require.NoError(t, err)
	_, err = FlowStepAdd().Run(ctx, d, FlowStepAddIn{Flow: "Ordering.PlaceOrder", Command: "Archive", Aggregate: "Order"})
	require.NoError(t, err)
	_, err = FlowStepAdd().Run(ctx, d, FlowStepAddIn{Flow: "Ordering.PlaceOrder", Command: "Record", Aggregate: "Money", Event: "OrderShipped"})
	require.NoError(t, err)
	res, err := FlowSimulate().Run(ctx, d, FlowSimulateIn{Flow: "PlaceOrder", InstancePayload: []string{runOrder10, runPayment10},
		Payload: []string{"CapturePayment=" + eur(10), "MarkPaid=" + eur(10)}, Expect: sp("done")})
	require.NoError(t, err)
	for _, s := range res.Data.Steps[3:] {
		assert.Equal(t, model.FlowStepCompleted, s.Outcome, s.Command)
		assert.NotEmpty(t, s.Note, s.Command)
	}
	// A payload for a step with no event is refused.
	_, err = FlowSimulate().Run(ctx, d, FlowSimulateIn{Flow: "PlaceOrder", Payload: []string{"Notify={}"}})
	assert.Equal(t, contract.ExitUsage, contract.ExitCode(err))
}

// expect makes the run a check: exit 1 with the report kept for the CLI's
// text output, and its form is checked before the project loads.
func TestFlowSimulate_Expect(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, d := checkoutDepsG2(t)
	_, err := FlowSimulate().Run(ctx, d, FlowSimulateIn{Flow: "PlaceOrder", Expect: sp("done")})
	require.Error(t, err)
	var cf *CheckFailure
	require.True(t, errors.As(err, &cf))
	assert.Equal(t, contract.ExitInvalid, contract.ExitCode(err))
	report, ok := cf.Report.(model.FlowRunOutput)
	require.True(t, ok)
	assert.Equal(t, "failed", report.End)
	probs := contract.ProblemsOf(err)
	require.NotEmpty(t, probs)
	assert.Equal(t, CodeFlowUnexpectedEnd, probs[0].Code, "the verdict first")
	assert.Equal(t, "flow Ordering.PlaceOrder ended failed at step 1 (PlaceOrder), not done", probs[0].Message)

	for exp, code := range map[string]int{"failed": 0, "failed@1": 0, "failed@PlaceOrder": 0, "failed@2": contract.ExitInvalid, "stuck": contract.ExitInvalid,
		"done@1": contract.ExitUsage, "nope": contract.ExitUsage, "failed@": contract.ExitUsage, "failed@9": contract.ExitNotFound} {
		_, err := FlowSimulate().Run(ctx, d, FlowSimulateIn{Flow: "PlaceOrder", Expect: sp(exp)})
		assert.Equal(t, code, contract.ExitCode(err), exp)
	}
}

// Hostile and oversized input fails fast with model.too_large or a usage
// error, never by running long.
func TestFlowSimulate_Caps(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, d := checkoutDepsG2(t)
	big := `MarkPaid={"x": "` + strings.Repeat("a", 70<<10) + `"}`
	deep := "MarkPaid=" + strings.Repeat("[", 40) + strings.Repeat("]", 40)
	many := make([]string, model.MaxSimEvents+1)
	for i := range many {
		many[i] = "MarkPaid={}"
	}
	cases := []struct {
		name string
		in   FlowSimulateIn
		code int
	}{
		{"a payload over 64 KiB", FlowSimulateIn{Payload: []string{big}}, contract.ExitUsage},
		{"a payload too deep", FlowSimulateIn{Payload: []string{deep}}, contract.ExitUsage},
		{"an object over 64 KiB", FlowSimulateIn{InstancePayload: []string{strings.Replace(big, "MarkPaid", "Order", 1)}}, contract.ExitUsage},
		{"too many payloads", FlowSimulateIn{Payload: many}, contract.ExitUsage},
		{"two payloads for a step", FlowSimulateIn{Payload: []string{"MarkPaid={}", "3={}"}}, contract.ExitUsage},
		{"two objects for an instance", FlowSimulateIn{InstancePayload: []string{"Order={}", "Ordering.Order={}"}}, contract.ExitUsage},
		{"a payload that is no mapping", FlowSimulateIn{Payload: []string{"MarkPaid=[1]"}}, contract.ExitUsage},
		{"a payload that does not read", FlowSimulateIn{Payload: []string{"MarkPaid={"}}, contract.ExitUsage},
		{"no =", FlowSimulateIn{Payload: []string{"MarkPaid"}}, contract.ExitUsage},
		{"an unknown step", FlowSimulateIn{Payload: []string{"Nope={}"}}, contract.ExitNotFound},
		{"step 0", FlowSimulateIn{Payload: []string{"0={}"}}, contract.ExitNotFound},
		{"an object of the wrong type", FlowSimulateIn{InstancePayload: []string{`Order={"total": "x"}`}}, contract.ExitUsage},
		{"an unknown flow", FlowSimulateIn{Flow: "Nope"}, contract.ExitNotFound},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if c.in.Flow == "" {
				c.in.Flow = "PlaceOrder"
			}
			_, err := FlowSimulate().Run(ctx, d, c.in)
			require.Error(t, err)
			assert.Equal(t, c.code, contract.ExitCode(err), err.Error())
		})
	}
}

// machine simulate with a flow and no machine is the same run (the MCP
// tool's flow-run mode), and refuses a machine's inputs in that mode.
func TestMachineSimulate_FlowRunMode(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, d := checkoutDepsG2(t)
	objs := []string{runOrder10, runPayment10}
	pays := []string{"CapturePayment=" + eur(10), "MarkPaid=" + eur(9)}
	fs, err := FlowSimulate().Run(ctx, d, FlowSimulateIn{Flow: "PlaceOrder", InstancePayload: objs, Payload: pays})
	require.NoError(t, err)
	ms, err := MachineSimulate().Run(ctx, d, MachineSimulateIn{Flow: "PlaceOrder", InstancePayload: objs, Payload: pays})
	require.NoError(t, err)
	require.NotNil(t, ms.Data.Run)
	assert.Equal(t, fs.Data, *ms.Data.Run)
	assert.Equal(t, fs.Problems, ms.Problems)
	assert.Empty(t, ms.Data.Steps)

	_, err = MachineSimulate().Run(ctx, d, MachineSimulateIn{Flow: "PlaceOrder", Expect: sp("done")})
	var cf *CheckFailure
	require.True(t, errors.As(err, &cf))
	so, ok := cf.Report.(model.SimOutput)
	require.True(t, ok, "the report is the op's own data type")
	require.NotNil(t, so.Run)

	for _, bad := range []MachineSimulateIn{
		{},
		{Flow: "PlaceOrder", Event: []string{"OrderPlaced"}},
		{Flow: "PlaceOrder", From: "Draft"},
		{Flow: "PlaceOrder", Object: "{}"},
		{Flow: "PlaceOrder", Instance: "x"},
		{Machine: "Ordering.Order#lifecycle", Payload: []string{"1={}"}},
		{Machine: "Ordering.Order#lifecycle", Flow: "PlaceOrder", Expect: sp("done")},
	} {
		_, err := MachineSimulate().Run(ctx, d, bad)
		assert.Equal(t, contract.ExitUsage, contract.ExitCode(err), "%+v", bad)
	}
}

// A run is read-only and deterministic: twice gives the same output.
func TestFlowSimulate_Deterministic(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, d := checkoutDepsG2(t)
	in := FlowSimulateIn{Flow: "PlaceOrder", InstancePayload: []string{runOrder10, runPayment10}, Payload: []string{"CapturePayment=" + eur(10), "MarkPaid=" + eur(9)}}
	a, err := FlowSimulate().Run(ctx, d, in)
	require.NoError(t, err)
	b, err := FlowSimulate().Run(ctx, d, in)
	require.NoError(t, err)
	assert.Equal(t, a, b)
}

// The round trip with the tla target: each end the checker reaches in
// PlaceOrder's module (its witnesses Reachable_done and Reachable_failed
// are violated, scripts/tla-expect.txt), flow simulate reaches with
// concrete payloads, by the same steps: done after PlaceOrder and
// CapturePayment (one payment to the payment and the order); failed at
// the first step, as the checker's
// shortest failure is.
func TestFlowSimulate_AgreesWithTheChecker(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, d := tlaDeps(t)
	res, err := GenCheck().Run(ctx, d, GenCheckIn{Modules: []string{"Ordering_PlaceOrder"}, Workers: 2})
	require.NoError(t, err)
	traces := map[string][]string{}
	for _, m := range res.Data.Modules {
		for _, c := range m.Checks {
			if c.Name == "Reachable_done" || c.Name == "Reachable_failed" {
				require.Equal(t, "violated", c.Verdict, c.Name)
				var actions []string
				for _, s := range c.Trace[1:] {
					actions = append(actions, s.Action)
				}
				traces[c.Name] = actions
			}
		}
	}
	require.Len(t, traces, 2)
	t.Logf("traces: %v", traces)

	happy, err := FlowSimulate().Run(ctx, d, FlowSimulateIn{Flow: "PlaceOrder", InstancePayload: []string{strings.Replace(runOrder10, "Order=", "order=", 1),
		strings.Replace(runPayment10, "Payments.Payment=", "payment=", 1)}, Payload: []string{"CapturePayment=" + eur(10)}, Expect: sp("done")})
	require.NoError(t, err)
	var fired []string
	for _, s := range happy.Data.Steps {
		fired = append(fired, s.Command)
	}
	assert.Equal(t, fired, stepsOf(traces["Reachable_done"]), "the checker's way to done takes the same steps")

	failed, err := FlowSimulate().Run(ctx, d, FlowSimulateIn{Flow: "PlaceOrder", InstancePayload: []string{`order={"lines": []}`}, Expect: sp("failed")})
	require.NoError(t, err)
	assert.Len(t, traces["Reachable_failed"], failed.Data.At, "the checker's shortest failure is at the same step")
}

// stepsOf are the flow steps a trace's actions take, in order.
func stepsOf(actions []string) []string {
	var out []string
	for _, a := range actions {
		for _, s := range []string{"PlaceOrder", "CapturePayment", "MarkPaid"} {
			if strings.Contains(a, s) {
				out = append(out, s)
				break
			}
		}
	}
	return out
}

// Dogfood: spec/'s RenameProject (REQ-034, REQ-038) run end to end. Its
// happy path ends done with the old directory removed and the copy a
// complete project; a tab that closes before the copy's commit point
// (AdoptCopy: the marker removal, delivered to the copy and the rename
// together, REQ-039 G3) leaves the copy incomplete (the next list removes
// it), after it both directories complete and the rename BothComplete;
// locks not taken refuse the rename; a copy that cannot be written is
// removed, unmarked, and the rename abandoned (the failure path names
// both instances).
func TestFlowSimulate_SpecRenameProject(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	d := storeDeps(t, filepath.Join("..", "..", "spec"))
	locks := `TakeLocks={"nameFree": true, "sameIdent": true}`
	rename := `rename={"from": "a", "to": "b"}`
	cases := []struct {
		name   string
		in     FlowSimulateIn
		states []string
	}{
		{"renamed", FlowSimulateIn{InstancePayload: []string{rename}, Payload: []string{locks, `AdoptCopy={"written": true}`}, Expect: sp("done")},
			[]string{"rename=Done", "old=Removed", "new=Complete"}},
		{"the tab closes before the commit point", FlowSimulateIn{InstancePayload: []string{rename}, Payload: []string{locks}, Interrupt: "The tab closes", InterruptAt: "AdoptCopy", Expect: sp("interrupted@AdoptCopy")},
			[]string{"rename=CopyLeft", "old=Complete", "new=Incomplete"}},
		{"the tab closes after the commit point", FlowSimulateIn{InstancePayload: []string{rename}, Payload: []string{locks, `AdoptCopy={"written": true}`}, Interrupt: "The tab closes", InterruptAt: "MarkOld", Expect: sp("interrupted@MarkOld")},
			[]string{"rename=BothComplete", "old=Complete", "new=Complete"}},
		{"the tab closes after the old marker", FlowSimulateIn{InstancePayload: []string{rename}, Payload: []string{locks, `AdoptCopy={"written": true}`}, Interrupt: "The tab closes", InterruptAt: "RemoveOld", Expect: sp("interrupted@RemoveOld")},
			[]string{"rename=OldLeft", "old=Incomplete", "new=Complete"}},
		// REQ-044: the old lock is TakeLocks' holds now, not a payload.
		{"another tab holds the old lock", FlowSimulateIn{InstancePayload: []string{rename}, Payload: []string{locks}, Held: []string{"old"}, Expect: sp("failed@TakeLocks")},
			[]string{"rename=Refused", "old=Complete", "new=Claimed"}},
		{"the new name is taken", FlowSimulateIn{InstancePayload: []string{rename}, Payload: []string{`TakeLocks={"nameFree": false, "sameIdent": true}`}, Expect: sp("failed@TakeLocks")},
			[]string{"rename=Refused", "old=Complete", "new=Claimed"}},
		{"the copy cannot be written", FlowSimulateIn{InstancePayload: []string{rename}, Payload: []string{locks, `AdoptCopy={"written": false}`}, Expect: sp("failed@AdoptCopy")},
			[]string{"rename=Abandoned", "old=Complete", "new=Removed"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			c.in.Flow = "Tooling.RenameProject"
			res, err := FlowSimulate().Run(ctx, d, c.in)
			require.NoError(t, err)
			assert.Equal(t, c.states, finalStates(res.Data))
			for _, fo := range res.Data.Final {
				if obj, ok := fo.Object.(map[string]any); ok && fo.Instance != "rename" && obj["status"] == "removed" {
					assert.Equal(t, false, obj["marked"], "%s: a removed directory is unmarked", fo.Instance)
				}
			}
		})
	}
}

// writeFlow writes a hand-written flow file into the project copy dir.
func writeFlow(t *testing.T, dir, name, body string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "contexts", "ordering", "flows", name+".yaml"), []byte(body), 0o644))
}

// The changes budget is the run's, across its instances: two instances
// whose changes each stay under 64 KiB pass it together, and the run says
// so. A flow over 1000 steps is not run.
func TestFlowSimulate_SharedBudgetAndStepCap(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir, d := checkoutDepsG2(t)
	_, err := MachineTransitionAdd().Run(ctx, d, MachineTransitionAddIn{Machine: "Ordering.Order#lifecycle", From: "Draft", To: "Draft", Event: "OrderShipped",
		Effect: []string{"lines=lines.size() > 1 ? [lines[1], lines[0]] : lines"}})
	require.NoError(t, err)
	var b strings.Builder
	b.WriteString("name: Churn\ninstances:\n  - name: a\n    aggregate: Order\n  - name: b\n    aggregate: Order\nsteps:\n")
	for i := range 160 {
		fmt.Fprintf(&b, "  - command: S%d\n    instance: %s\n    event: OrderShipped\n", i, []string{"a", "b"}[i%2])
	}
	writeFlow(t, dir, "churn", b.String())
	line := func(n int) string {
		return fmt.Sprintf(`{"quantity": %d, "price": {"amount": 1, "currency": "%s"}}`, n, strings.Repeat("E", 300))
	}
	obj := `{"lines": [` + line(1) + "," + line(2) + `]}`
	res, err := FlowSimulate().Run(ctx, d, FlowSimulateIn{Flow: "Ordering.Churn", InstancePayload: []string{"a=" + obj, "b=" + obj}})
	require.NoError(t, err)
	out := res.Data
	assert.Equal(t, "done", out.End)
	assert.True(t, out.ChangesCut, "80 changes per instance pass the run's 64 KiB together")
	assert.Contains(t, out.Note, "64 KiB")
	listed := 0
	for _, s := range out.Steps {
		listed += len(s.Changes)
	}
	assert.Less(t, listed, 160)
	assert.Greater(t, listed, 80, "more than one instance's worth were listed before the cut")

	b.Reset()
	b.WriteString("name: Huge\nsteps:\n")
	for i := range model.MaxSimEvents + 1 {
		fmt.Fprintf(&b, "  - command: S%d\n", i)
	}
	writeFlow(t, dir, "huge", b.String())
	_, err = FlowSimulate().Run(ctx, d, FlowSimulateIn{Flow: "Ordering.Huge"})
	require.Error(t, err)
	assert.Equal(t, contract.ExitUsage, contract.ExitCode(err))
	assert.Equal(t, model.CodeTooLarge, contract.ProblemsOf(err)[0].Code)
}

// A failure path's event carries --failure-payload: its guard reads it
// (erring without it, so the payment stays) and its effects set fields.
func TestFlowSimulate_FailurePayload(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, d := checkoutDepsG2(t)
	for _, in := range []FieldAddIn{{Object: "Payments.PaymentDeclined", Name: "reason", Type: "string"}, {Object: "Payments.Payment", Name: "declineReason", Type: "string"}} {
		_, err := ObjectFieldAdd().Run(ctx, d, in)
		require.NoError(t, err)
	}
	_, err := MachineTransitionEdit().Run(ctx, d, MachineTransitionEditIn{Transition: "Payments.Payment#lifecycle/Pending:Declined", Guard: sp("event.reason != ''"),
		Effect: []string{"declineReason=event.reason"}})
	require.NoError(t, err)
	in := FlowSimulateIn{Flow: "PlaceOrder", InstancePayload: []string{runOrder10, runPayment10}, Payload: []string{"CapturePayment=" + eur(9)}}
	res, err := FlowSimulate().Run(ctx, d, in)
	require.NoError(t, err)
	dl := res.Data.Steps[1].Failure.Delivery
	require.NotNil(t, dl)
	require.Len(t, dl.Machines, 1)
	assert.Equal(t, model.SimBlocked, dl.Machines[0].Outcome, "without a payload the guard errs: the payment stays")
	assert.Equal(t, "error", dl.Machines[0].Candidates[0].Result)
	assert.Equal(t, "Payments.Payment=Pending", finalStates(res.Data)[1])

	in.FailurePayload = []string{`CapturePayment={"reason": "card"}`}
	res, err = FlowSimulate().Run(ctx, d, in)
	require.NoError(t, err)
	dl = res.Data.Steps[1].Failure.Delivery
	assert.Equal(t, model.SimFired, dl.Machines[0].Outcome)
	require.Len(t, dl.Changes, 1)
	assert.Equal(t, "declineReason", dl.Changes[0].Path)
	assert.Equal(t, "card", dl.Changes[0].After)
	assert.Equal(t, "Payments.Payment=Declined", finalStates(res.Data)[1])

	// MCP's machine_simulate takes it too.
	ms, err := MachineSimulate().Run(ctx, d, MachineSimulateIn{Flow: "PlaceOrder", InstancePayload: in.InstancePayload, Payload: in.Payload, FailurePayload: in.FailurePayload})
	require.NoError(t, err)
	assert.Equal(t, res.Data, *ms.Data.Run)

	for name, bad := range map[string][]string{
		"a step whose failure path has no event": {"PlaceOrder={}"},
		"two for one step":                       {"2={}", "CapturePayment={}"},
		"a value that does not convert":          {`CapturePayment={"reason": [1]}`},
		"no =":                                   {"CapturePayment"},
	} {
		in.FailurePayload = bad
		_, err := FlowSimulate().Run(ctx, d, in)
		assert.Equal(t, contract.ExitUsage, contract.ExitCode(err), name)
	}
}

// A payload whose values do not convert to the event's fields is refused
// before anything runs (model.bad_value, exit 2), in flow simulate and
// machine simulate alike; keys the event does not declare are warnings,
// as for an object.
func TestSimulate_PayloadsConvertBeforeRunning(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, d := checkoutDepsG2(t)
	bad := `{"amount": "ten"}`
	for name, in := range map[string]FlowSimulateIn{
		"a step's":          {Payload: []string{"MarkPaid=" + bad}},
		"an interruption's": {Interrupt: "1", InterruptAt: "1", InterruptPayload: `{"amount": "ten"}`},
	} {
		in.Flow = "PlaceOrder"
		if in.Interrupt != "" {
			_, err := FlowInterruptionAdd().Run(ctx, d, FlowInterruptionAddIn{Flow: "Ordering.PlaceOrder", When: "Paid twice", Event: "PaymentReceived"})
			require.NoError(t, err)
		}
		_, err := FlowSimulate().Run(ctx, d, in)
		require.Error(t, err, name)
		assert.Equal(t, contract.ExitUsage, contract.ExitCode(err), name)
		assert.Equal(t, model.CodeBadValue, contract.ProblemsOf(err)[0].Code, name)
	}
	_, err := MachineSimulate().Run(ctx, d, MachineSimulateIn{Machine: "Ordering.Order#lifecycle", From: "Placed", Event: []string{"PaymentReceived=" + bad}})
	assert.Equal(t, contract.ExitUsage, contract.ExitCode(err), "machine simulate too")
	_, err = MachineSimulate().Run(ctx, d, MachineSimulateIn{Machine: "Ordering.Order#lifecycle", Flow: "PlaceOrder", Interrupt: "Paid twice", InterruptPayload: bad})
	assert.Equal(t, contract.ExitUsage, contract.ExitCode(err), "and its interruption's payload")

	typo := `{"amount": {"amount": 10, "currency": "EUR"}, "amout": 1}`
	res, err := FlowSimulate().Run(ctx, d, FlowSimulateIn{Flow: "PlaceOrder", Payload: []string{"MarkPaid=" + typo}})
	require.NoError(t, err)
	assert.True(t, hasProblemCode(res.Problems, model.CodeUnknownPayloadKey))
	ms, err := MachineSimulate().Run(ctx, d, MachineSimulateIn{Machine: "Ordering.Order#lifecycle", From: "Placed", Event: []string{"PaymentReceived=" + typo}})
	require.NoError(t, err)
	assert.True(t, hasProblemCode(ms.Problems, model.CodeUnknownPayloadKey))
}

// expect given but blank is refused, not read as no check.
func TestFlowSimulate_BlankExpect(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, d := checkoutDepsG2(t)
	for _, e := range []string{"", "  "} {
		_, err := FlowSimulate().Run(ctx, d, FlowSimulateIn{Flow: "PlaceOrder", Expect: sp(e)})
		assert.Equal(t, contract.ExitUsage, contract.ExitCode(err), "%q", e)
		_, err = MachineSimulate().Run(ctx, d, MachineSimulateIn{Flow: "PlaceOrder", Expect: sp(e)})
		assert.Equal(t, contract.ExitUsage, contract.ExitCode(err), "%q", e)
	}
}

// Inputs the run did not use are said (info): a payload for a step that
// just completes, a failure path for a step that was not blocked, an
// object for an instance whose aggregate does not resolve.
func TestFlowSimulate_IgnoredInputs(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir, d := checkoutDepsG2(t)
	_, err := FlowStepAdd().Run(ctx, d, FlowStepAddIn{Flow: "Ordering.PlaceOrder", Command: "Record", Aggregate: "Money", Event: "OrderShipped"})
	require.NoError(t, err)
	res, err := FlowSimulate().Run(ctx, d, FlowSimulateIn{Flow: "PlaceOrder", InstancePayload: []string{runOrder10, runPayment10},
		Payload: []string{"CapturePayment=" + eur(10), "MarkPaid=" + eur(10), "Record={}"}, Failure: []string{"MarkPaid=1"}})
	require.NoError(t, err)
	var msgs []string
	for _, p := range res.Problems {
		if p.Code == CodeFlowInputIgnored {
			msgs = append(msgs, p.Message)
		}
	}
	require.Len(t, msgs, 2)
	assert.Contains(t, msgs[0], "step MarkPaid was not used: the step was not blocked")
	assert.Contains(t, msgs[1], "step Record was not used")

	writeFlow(t, dir, "ghost", "name: Ghost\ninstances:\n  - name: g\n    aggregate: Nope\nsteps:\n  - command: Boo\n    instance: g\n")
	res, err = FlowSimulate().Run(ctx, d, FlowSimulateIn{Flow: "Ordering.Ghost", InstancePayload: []string{"g={}"}})
	require.NoError(t, err)
	assert.True(t, hasProblemCode(res.Problems, CodeFlowInputIgnored))
	assert.Nil(t, res.Data.Final[0].Object, "an unresolved instance has no object")
}

// A run its caller cancels is a cancellation (run.cancelled), never a
// run over the limits.
func TestFlowSimulate_CancelledIsNotTooLarge(t *testing.T) {
	t.Parallel()
	_, d := checkoutDepsG2(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := FlowSimulate().Run(ctx, d, FlowSimulateIn{Flow: "PlaceOrder"})
	require.ErrorIs(t, err, context.Canceled)
	_, err = MachineSimulate().Run(ctx, d, MachineSimulateIn{Machine: "Ordering.Order#lifecycle", Event: []string{"OrderPlaced"}})
	require.ErrorIs(t, err, context.Canceled)
}
