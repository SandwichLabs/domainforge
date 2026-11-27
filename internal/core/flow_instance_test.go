package core

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/model/modeltest"
)

// Flow instances and interruptions through the commands (REQ-039, G1).

func placeOrder(t *testing.T, d Deps) *model.Flow {
	t.Helper()
	p, _, err := loadProject(d)
	require.NoError(t, err)
	return model.FlowNamed(model.ContextNamed(p, "Ordering"), "PlaceOrder")
}

func TestFlowInstance_Ops(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	str := func(s string) *string { return &s }
	_, d := checkoutDepsG2(t)

	_, err := FlowInstanceAdd().Run(ctx, d, FlowInstanceAddIn{Flow: "Ordering.PlaceOrder", Name: " second ", Aggregate: " Order ", Start: " Placed "})
	require.NoError(t, err)
	f := placeOrder(t, d)
	require.Len(t, f.Instances, 1)
	assert.Equal(t, model.Instance{Name: "second", Aggregate: "Order", Start: "Placed"}, *f.Instances[0], "trimmed")

	_, err = FlowInstanceAdd().Run(ctx, d, FlowInstanceAddIn{Flow: "Ordering.PlaceOrder", Name: "second", Aggregate: "Order"})
	assert.Equal(t, contract.ExitConflict, contract.ExitCode(err))
	_, err = FlowInstanceAdd().Run(ctx, d, FlowInstanceAddIn{Flow: "Ordering.PlaceOrder", Name: "second", Aggregate: "Order", IfNotExists: true})
	require.NoError(t, err)
	_, err = FlowInstanceAdd().Run(ctx, d, FlowInstanceAddIn{Flow: "Ordering.PlaceOrder", Name: "bad name", Aggregate: "Order"})
	assert.Equal(t, contract.ExitInvalid, contract.ExitCode(err), "a name that is no identifier is structural")
	_, err = FlowInstanceAdd().Run(ctx, d, FlowInstanceAddIn{Flow: "Ordering.PlaceOrder", Name: "x"})
	assert.Equal(t, contract.ExitUsage, contract.ExitCode(err), "an instance needs its object")

	// Naming one of aggregate and instance clears the other.
	_, err = FlowStepEdit().Run(ctx, d, FlowStepEditIn{Step: "Ordering.PlaceOrder/MarkPaid", Instance: str("second")})
	require.NoError(t, err)
	s := model.StepNamed(placeOrder(t, d), "MarkPaid")
	assert.Equal(t, "second", s.Instance)
	assert.Empty(t, s.Aggregate)
	_, err = FlowStepEdit().Run(ctx, d, FlowStepEditIn{Step: "Ordering.PlaceOrder/MarkPaid", Aggregate: str("Order")})
	require.NoError(t, err)
	s = model.StepNamed(placeOrder(t, d), "MarkPaid")
	assert.Equal(t, "Order", s.Aggregate)
	assert.Empty(t, s.Instance)
	_, err = FlowStepEdit().Run(ctx, d, FlowStepEditIn{Step: "Ordering.PlaceOrder/MarkPaid", Aggregate: str("Order"), Instance: str("second")})
	assert.Equal(t, contract.ExitUsage, contract.ExitCode(err))
	_, err = FlowStepAdd().Run(ctx, d, FlowStepAddIn{Flow: "Ordering.PlaceOrder", Command: "Ship", Instance: "second", Event: "OrderShipped"})
	require.NoError(t, err)

	// Edit, then rm, which lists the step that named it.
	_, err = FlowInstanceEdit().Run(ctx, d, FlowInstanceEditIn{Flow: "Ordering.PlaceOrder", Name: "second", Start: str("")})
	require.NoError(t, err)
	assert.Empty(t, placeOrder(t, d).Instances[0].Start)
	_, err = FlowInstanceEdit().Run(ctx, d, FlowInstanceEditIn{Flow: "Ordering.PlaceOrder", Name: "nobody", Start: str("")})
	assert.Equal(t, contract.ExitNotFound, contract.ExitCode(err))
	_, err = FlowInstanceRm().Run(ctx, d, FlowInstanceRmIn{Flow: "Ordering.PlaceOrder", Name: "second"})
	assert.True(t, isProblem(err, CodeConfirmRequired), "%v", err)
	res, err := FlowInstanceRm().Run(ctx, d, FlowInstanceRmIn{Flow: "Ordering.PlaceOrder", Name: "second", Yes: true})
	require.NoError(t, err)
	require.Len(t, res.Data.AlsoRefs, 1)
	assert.Equal(t, ElementRef{Kind: "step", Label: "step Ordering.PlaceOrder/Ship", URI: res.Data.AlsoRefs[0].URI,
		Paths: []string{"contexts/ordering/flows/place-order.yaml"}, Relation: RelBroken}, res.Data.AlsoRefs[0])
	var codes []string
	for _, pr := range res.Problems {
		codes = append(codes, pr.Code)
	}
	assert.Contains(t, codes, model.CodeFlowUnknownInst)
}

func TestFlowInterruption_Ops(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, d := checkoutDepsG2(t)
	_, err := FlowInterruptionAdd().Run(ctx, d, FlowInterruptionAddIn{Flow: "Ordering.PlaceOrder", When: "  The customer leaves ", Event: "OrderCancelled"})
	require.NoError(t, err)
	_, err = FlowInterruptionAdd().Run(ctx, d, FlowInterruptionAddIn{Flow: "Ordering.PlaceOrder", When: "The customer leaves"})
	assert.Equal(t, contract.ExitConflict, contract.ExitCode(err))
	_, err = FlowInterruptionAdd().Run(ctx, d, FlowInterruptionAddIn{Flow: "Ordering.PlaceOrder", When: " "})
	assert.Equal(t, contract.ExitUsage, contract.ExitCode(err))
	_, err = FlowInterruptionAdd().Run(ctx, d, FlowInterruptionAddIn{Flow: "Ordering.PlaceOrder", When: "Gone", Event: "Customer"})
	assert.Equal(t, contract.ExitInvalid, contract.ExitCode(err), "not an event: refused like a failure's")
	_, err = FlowInterruptionAdd().Run(ctx, d, FlowInterruptionAddIn{Flow: "Ordering.PlaceOrder", When: "2"})
	require.NoError(t, err)
	f := placeOrder(t, d)
	require.Len(t, f.Interruptions, 2)
	assert.Equal(t, "The customer leaves", f.Interruptions[0].When)

	// A when that reads as a number is named by its text first.
	_, err = FlowInterruptionRm().Run(ctx, d, FlowInterruptionRmIn{Flow: "Ordering.PlaceOrder", Interruption: "2", Yes: true})
	require.NoError(t, err)
	f = placeOrder(t, d)
	require.Len(t, f.Interruptions, 1)
	assert.Equal(t, "The customer leaves", f.Interruptions[0].When)
	_, err = FlowInterruptionRm().Run(ctx, d, FlowInterruptionRmIn{Flow: "Ordering.PlaceOrder", Interruption: "9", Yes: true})
	assert.Equal(t, contract.ExitNotFound, contract.ExitCode(err))
	_, err = FlowInterruptionRm().Run(ctx, d, FlowInterruptionRmIn{Flow: "Ordering.PlaceOrder", Interruption: " The customer leaves", Yes: true})
	require.NoError(t, err)
	assert.Empty(t, placeOrder(t, d).Interruptions)
}

func TestMachineSimulate_InAFlow(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, d := checkoutDepsG2(t)
	_, err := FlowInstanceAdd().Run(ctx, d, FlowInstanceAddIn{Flow: "Ordering.PlaceOrder", Name: "second", Aggregate: "Order", Start: "Placed"})
	require.NoError(t, err)
	_, err = FlowInterruptionAdd().Run(ctx, d, FlowInterruptionAddIn{Flow: "Ordering.PlaceOrder", When: "The customer leaves", Event: "OrderCancelled"})
	require.NoError(t, err)
	_, err = FlowInterruptionAdd().Run(ctx, d, FlowInterruptionAddIn{Flow: "Ordering.PlaceOrder", When: "Nothing happens"})
	require.NoError(t, err)
	const m = "Ordering.Order#lifecycle"
	for _, c := range []struct {
		name        string
		in          MachineSimulateIn
		start, end  string
		interrupted bool
		outcome     string
		code        int
	}{
		{"the instance's start", MachineSimulateIn{Machine: m, Flow: "PlaceOrder", Instance: "second"}, "Placed", "Placed", false, "", 0},
		{"--from wins", MachineSimulateIn{Machine: m, Flow: "PlaceOrder", Instance: "second", From: "Paid"}, "Paid", "Paid", false, "", 0},
		{"the implicit instance starts initial", MachineSimulateIn{Machine: m, Flow: "PlaceOrder"}, "Draft", "Draft", false, "", 0},
		{"an interruption the machine takes", MachineSimulateIn{Machine: m, Flow: "PlaceOrder", Instance: "second", Interrupt: "The customer leaves"},
			"Placed", "Cancelled", true, model.SimFired, 0},
		{"an interruption it cannot take stays", MachineSimulateIn{Machine: m, Flow: "PlaceOrder", Instance: "second", Event: []string{`PaymentReceived={"amount": {"amount": 1, "currency": "EUR"}}`},
			Object: `{"total": {"amount": 1, "currency": "EUR"}}`, Interrupt: "1"}, "Placed", "Paid", true, model.SimRejected, 0},
		{"an interruption without an event", MachineSimulateIn{Machine: m, Flow: "PlaceOrder", Interrupt: "Nothing happens"}, "Draft", "Draft", true, "", 0},
		{"an unknown interruption", MachineSimulateIn{Machine: m, Flow: "PlaceOrder", Interrupt: "Fire"}, "", "", false, "", contract.ExitNotFound},
		{"an interruption needs the flow", MachineSimulateIn{Machine: m, Interrupt: "1"}, "", "", false, "", contract.ExitUsage},
		{"an unknown instance", MachineSimulateIn{Machine: m, Flow: "PlaceOrder", Instance: "nobody"}, "", "", false, "", contract.ExitNotFound},
	} {
		t.Run(c.name, func(t *testing.T) {
			res, err := MachineSimulate().Run(ctx, d, c.in)
			if c.code != 0 {
				assert.Equal(t, c.code, contract.ExitCode(err), "%v", err)
				return
			}
			require.NoError(t, err)
			out := res.Data
			assert.Equal(t, c.start, out.Start)
			assert.Equal(t, c.end, out.Final)
			assert.Equal(t, c.interrupted, out.Interrupted)
			if c.interrupted {
				require.NotNil(t, out.Interruption)
				if c.outcome == "" {
					assert.Nil(t, out.Interruption.Step)
				} else {
					require.NotNil(t, out.Interruption.Step)
					assert.Equal(t, c.outcome, out.Interruption.Step.Outcome)
				}
			} else {
				assert.Nil(t, out.Interruption)
			}
		})
	}
}

// The same event given twice carries its own payload each time (issue
// #47): "invalid payload blocked, then valid payload accepted" in one run.
func TestMachineSimulate_RepeatedEventPayloads(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, d := checkoutDepsG2(t)
	paid := func(n int) string {
		return fmt.Sprintf(`PaymentReceived={"amount": {"amount": %d, "currency": "EUR"}}`, n)
	}
	const order = `{"total": {"amount": 10, "currency": "EUR"}, "lines": [{"quantity": 1, "price": {"amount": 10, "currency": "EUR"}}]}`
	for _, c := range []struct {
		name     string
		events   []string
		outcomes []string
		final    string
	}{
		{"short then full", []string{"OrderPlaced", paid(5), paid(10)}, []string{model.SimFired, model.SimBlocked, model.SimFired}, "Paid"},
		{"full then short", []string{"OrderPlaced", paid(10), paid(5)}, []string{model.SimFired, model.SimFired, model.SimRejected}, "Paid"},
		{"full alone", []string{"OrderPlaced", paid(10)}, []string{model.SimFired, model.SimFired}, "Paid"},
		{"short twice", []string{"OrderPlaced", paid(5), paid(5)}, []string{model.SimFired, model.SimBlocked, model.SimBlocked}, "Placed"},
		{"short, full, then cancel is rejected", []string{"OrderPlaced", paid(5), paid(10), "OrderCancelled"},
			[]string{model.SimFired, model.SimBlocked, model.SimFired, model.SimRejected}, "Paid"},
	} {
		t.Run(c.name, func(t *testing.T) {
			res, err := MachineSimulate().Run(ctx, d, MachineSimulateIn{Machine: "Ordering.Order#lifecycle", Object: order, Event: c.events})
			require.NoError(t, err)
			var got []string
			for _, s := range res.Data.Steps {
				got = append(got, s.Outcome)
			}
			assert.Equal(t, c.outcomes, got)
			assert.Equal(t, c.final, res.Data.Final)
		})
	}
}

// REQ-039 G3 through the commands: a step's several instances, where a
// failure path's and an interruption's event goes, shared instances; one
// name is written as instance:, several as instances:, never both.
func TestFlowTargets_Ops(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	str := func(s string) *string { return &s }
	list := func(s ...string) *[]string { return &s }
	_, d := checkoutDeps(t, nil)
	f := func() *model.Flow { return placeOrder(t, d) }

	// A step: several instances clear the aggregate and the instance; one
	// is written as instance:.
	_, err := FlowStepEdit().Run(ctx, d, FlowStepEditIn{Step: "Ordering.PlaceOrder/PlaceOrder", Instances: list("order", "payment")})
	require.NoError(t, err)
	assert.Equal(t, []string{"order", "payment"}, f().Steps[0].Instances)
	assert.Empty(t, f().Steps[0].Instance)
	_, err = FlowStepEdit().Run(ctx, d, FlowStepEditIn{Step: "Ordering.PlaceOrder/PlaceOrder", Instances: list(" order ")})
	require.NoError(t, err)
	assert.Equal(t, "order", f().Steps[0].Instance)
	assert.Empty(t, f().Steps[0].Instances)
	_, err = FlowStepEdit().Run(ctx, d, FlowStepEditIn{Step: "Ordering.PlaceOrder/CapturePayment", Aggregate: str("Order")})
	require.NoError(t, err)
	assert.Empty(t, f().Steps[1].Instances, "an aggregate clears the instances")
	for _, bad := range []FlowStepEditIn{
		{Step: "Ordering.PlaceOrder/PlaceOrder", Instances: list("order", "order")},
		{Step: "Ordering.PlaceOrder/PlaceOrder", Instance: str("order"), Instances: list("order", "payment")},
		{Step: "Ordering.PlaceOrder/PlaceOrder", Aggregate: str("Order"), Instances: list("order", "payment")},
	} {
		_, err = FlowStepEdit().Run(ctx, d, bad)
		assert.Equal(t, contract.ExitUsage, contract.ExitCode(err), "%+v", bad)
	}
	_, err = FlowStepAdd().Run(ctx, d, FlowStepAddIn{Flow: "Ordering.PlaceOrder", Command: "Both", Instances: []string{"order", "payment"}, Event: "PaymentReceived"})
	require.NoError(t, err)
	assert.Equal(t, []string{"order", "payment"}, f().Steps[2].Instances)

	// A failure path: edit its event and targets; its when renames it.
	_, err = FlowFailureEdit().Run(ctx, d, FlowFailureEditIn{Step: "Ordering.PlaceOrder/PlaceOrder", Failure: "1", Event: str("OrderCancelled"), Instances: list("order", "payment")})
	require.NoError(t, err)
	fl := f().Steps[0].Failures[0]
	assert.Equal(t, "OrderCancelled", fl.Event)
	assert.Equal(t, []string{"order", "payment"}, fl.Instances)
	_, err = FlowFailureEdit().Run(ctx, d, FlowFailureEditIn{Step: "Ordering.PlaceOrder/PlaceOrder", Failure: "The order has no lines", Instance: str("order"), When: str("Empty")})
	require.NoError(t, err)
	fl = f().Steps[0].Failures[0]
	assert.Equal(t, "Empty", fl.When)
	assert.Equal(t, "order", fl.Instance)
	assert.Empty(t, fl.Instances)
	_, err = FlowFailureEdit().Run(ctx, d, FlowFailureEditIn{Step: "Ordering.PlaceOrder/PlaceOrder", Failure: "Empty", Instance: str("")})
	require.NoError(t, err)
	assert.Nil(t, f().Steps[0].Failures[0].Targets(), "cleared: the step's instances")
	_, err = FlowFailureEdit().Run(ctx, d, FlowFailureEditIn{Step: "Ordering.PlaceOrder/PlaceOrder", Failure: "9", Instance: str("order")})
	assert.Equal(t, contract.ExitNotFound, contract.ExitCode(err))
	_, err = FlowFailureEdit().Run(ctx, d, FlowFailureEditIn{Step: "Ordering.PlaceOrder/PlaceOrder", Failure: "1"})
	assert.Equal(t, contract.ExitUsage, contract.ExitCode(err), "nothing to change")
	_, err = FlowFailureAdd().Run(ctx, d, FlowFailureAddIn{Step: "Ordering.PlaceOrder/PlaceOrder", When: "Second", Instances: []string{"payment"}})
	require.NoError(t, err)
	assert.Equal(t, "payment", f().Steps[0].Failures[1].Instance, "one name is instance:")

	// An interruption: added with targets, edited.
	_, err = FlowInterruptionAdd().Run(ctx, d, FlowInterruptionAddIn{Flow: "Ordering.PlaceOrder", When: "The customer leaves", Event: "OrderCancelled", Instance: "order"})
	require.NoError(t, err)
	assert.Equal(t, []string{"order"}, f().Interruptions[0].Targets())
	_, err = FlowInterruptionEdit().Run(ctx, d, FlowInterruptionEditIn{Flow: "Ordering.PlaceOrder", Interruption: "1", Instances: list("order", "payment"), Compensation: str("Cancel")})
	require.NoError(t, err)
	it := f().Interruptions[0]
	assert.Equal(t, []string{"order", "payment"}, it.Instances)
	assert.Empty(t, it.Instance)
	assert.Equal(t, "Cancel", it.Compensation)
	_, err = FlowInterruptionEdit().Run(ctx, d, FlowInterruptionEditIn{Flow: "Ordering.PlaceOrder", Interruption: "1", Instances: list()})
	require.NoError(t, err)
	assert.Nil(t, f().Interruptions[0].Targets(), "cleared: every instance")

	// Shared.
	_, err = FlowInstanceEdit().Run(ctx, d, FlowInstanceEditIn{Flow: "Ordering.PlaceOrder", Name: "order", Shared: new(true)})
	require.NoError(t, err)
	assert.True(t, f().Instances[0].Shared)
	_, err = FlowInstanceAdd().Run(ctx, d, FlowInstanceAddIn{Flow: "Ordering.PlaceOrder", Name: "third", Aggregate: "Order", Shared: true})
	require.NoError(t, err)
	assert.True(t, f().Instances[2].Shared)

	// Removing an instance lists every step, failure path and
	// interruption that names it.
	_, err = FlowFailureEdit().Run(ctx, d, FlowFailureEditIn{Step: "Ordering.PlaceOrder/PlaceOrder", Failure: "Empty", Instance: str("payment")})
	require.NoError(t, err)
	_, err = FlowInterruptionEdit().Run(ctx, d, FlowInterruptionEditIn{Flow: "Ordering.PlaceOrder", Interruption: "1", Instance: str("payment")})
	require.NoError(t, err)
	res, err := FlowInstanceRm().Run(ctx, d, FlowInstanceRmIn{Flow: "Ordering.PlaceOrder", Name: "payment", Yes: true})
	require.NoError(t, err)
	var labels []string
	for _, r := range res.Data.AlsoRefs {
		labels = append(labels, r.Label)
	}
	assert.Contains(t, labels, "step Ordering.PlaceOrder/Both")
	assert.Contains(t, labels, "flow Ordering.PlaceOrder: the instance payment is still named by step PlaceOrder failure 1 (Empty), step PlaceOrder failure 2 (Second), step CapturePayment failure 1 (The amount received is not the payment's amount or the order's total), interruption 1 (The customer leaves)")
	assert.True(t, hasProblemCode(res.Problems, model.CodeFlowUnknownInst))
}

// Two failure paths of one step with one when: validate warns at the
// step, and the commands refuse the text as ambiguous (exit 2, listing
// their numbers) and take the number.
func TestFlowFailure_DuplicateWhen(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir, d := checkoutDeps(t, nil)
	path := filepath.Join(dir, filepath.FromSlash(modeltest.PlaceOrderFile))
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	src := strings.Replace(string(data), "        compensation: Keep the order in Draft\n",
		"        compensation: Keep the order in Draft\n      - when: The order has no lines\n        compensation: Again\n", 1)
	require.NotEqual(t, string(data), src)
	require.NoError(t, os.WriteFile(path, []byte(src), 0o644))

	res, err := FlowShow().Run(ctx, d, FlowShowIn{Flow: "Ordering.PlaceOrder"})
	require.NoError(t, err)
	var dup []string
	for _, pr := range res.Problems {
		if pr.Code == model.CodeFlowDupFailure {
			dup = append(dup, pr.Field)
		}
	}
	assert.Equal(t, []string{"failures/1/when"}, dup)

	_, err = FlowFailureEdit().Run(ctx, d, FlowFailureEditIn{Step: "Ordering.PlaceOrder/PlaceOrder", Failure: "The order has no lines", Compensation: new("x")})
	require.Equal(t, contract.ExitUsage, contract.ExitCode(err))
	assert.Contains(t, err.Error(), "names failures 1 and 2")
	_, err = FlowFailureRm().Run(ctx, d, FlowFailureRmIn{Step: "Ordering.PlaceOrder/PlaceOrder", Failure: " The order has no lines ", Yes: true})
	require.Equal(t, contract.ExitUsage, contract.ExitCode(err))
	_, err = FlowSimulate().Run(ctx, d, FlowSimulateIn{Flow: "PlaceOrder", Failure: []string{"PlaceOrder=The order has no lines"}})
	require.Equal(t, contract.ExitUsage, contract.ExitCode(err))

	_, err = FlowFailureEdit().Run(ctx, d, FlowFailureEditIn{Step: "Ordering.PlaceOrder/PlaceOrder", Failure: "2", When: new("Still none")})
	require.NoError(t, err)
	fs := placeOrder(t, d).Steps[0].Failures
	assert.Equal(t, "The order has no lines", fs[0].When)
	assert.Equal(t, "Still none", fs[1].When)
}

// Renaming an instance rewrites every instance: and instances: that names
// it, and lists them; a name another instance has is refused.
func TestFlowInstance_Rename(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, d := checkoutDeps(t, nil)
	_, err := FlowInterruptionAdd().Run(ctx, d, FlowInterruptionAddIn{Flow: "Ordering.PlaceOrder", When: "Gone", Event: "OrderCancelled", Instances: []string{"payment", "order"}})
	require.NoError(t, err)
	_, err = FlowInstanceEdit().Run(ctx, d, FlowInstanceEditIn{Flow: "Ordering.PlaceOrder", Name: "payment", NewName: new("order")})
	assert.Equal(t, contract.ExitConflict, contract.ExitCode(err))
	res, err := FlowInstanceEdit().Run(ctx, d, FlowInstanceEditIn{Flow: "Ordering.PlaceOrder", Name: "payment", NewName: new(" pay ")})
	require.NoError(t, err)
	f := placeOrder(t, d)
	assert.Equal(t, "pay", f.Instances[1].Name)
	assert.Equal(t, []string{"pay", "order"}, f.Steps[1].Instances)
	assert.Equal(t, []string{"order", "pay"}, f.Steps[1].Failures[0].Instances)
	assert.Equal(t, []string{"pay", "order"}, f.Interruptions[0].Instances)
	var labels []string
	for _, r := range res.Data.AlsoRefs {
		labels = append(labels, r.Label)
	}
	assert.Equal(t, []string{"step Ordering.PlaceOrder/CapturePayment",
		"flow Ordering.PlaceOrder: step CapturePayment failure 1 (The amount received is not the payment's amount or the order's total), interruption 1 (Gone) now name the instance pay (was payment)"}, labels)
	assert.False(t, hasProblemCode(res.Problems, model.CodeFlowUnknownInst))
}

// REQ-044: a step's holds and releases through flow step add and edit;
// a dry run equals the real run, a second run changes nothing.
func TestFlowLocks_Ops(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	list := func(s ...string) *[]string { return &s }
	_, d := checkoutDeps(t, nil)
	f := func() *model.Flow { return placeOrder(t, d) }
	dry, err := FlowStepEdit().Run(ctx, d, FlowStepEditIn{Step: "Ordering.PlaceOrder/PlaceOrder", Holds: list(" order "), DryRun: true})
	require.NoError(t, err)
	assert.Empty(t, f().Steps[0].Holds, "a dry run writes nothing")
	real, err := FlowStepEdit().Run(ctx, d, FlowStepEditIn{Step: "Ordering.PlaceOrder/PlaceOrder", Holds: list(" order ")})
	require.NoError(t, err)
	require.NotEmpty(t, real.Data.Files)
	require.NotNil(t, dry.Data.Files[0].New)
	require.Len(t, real.Data.Files, len(dry.Data.Files))
	for i, fc := range real.Data.Files {
		assert.Equal(t, dry.Data.Files[i].New, fc.New, "the dry run is the real run")
	}
	assert.Equal(t, []string{"order"}, f().Steps[0].Holds)
	again, err := FlowStepEdit().Run(ctx, d, FlowStepEditIn{Step: "Ordering.PlaceOrder/PlaceOrder", Holds: list("order")})
	require.NoError(t, err)
	assert.Empty(t, again.Data.Files, "a second run changes nothing")
	_, err = FlowStepEdit().Run(ctx, d, FlowStepEditIn{Step: "Ordering.PlaceOrder/CapturePayment", Releases: list("order")})
	require.NoError(t, err)
	assert.Equal(t, []string{"order"}, f().Steps[1].Releases)
	_, err = FlowStepEdit().Run(ctx, d, FlowStepEditIn{Step: "Ordering.PlaceOrder/PlaceOrder", Holds: list("")})
	require.NoError(t, err)
	assert.Empty(t, f().Steps[0].Holds, "empty clears")
	_, err = FlowStepAdd().Run(ctx, d, FlowStepAddIn{Flow: "Ordering.PlaceOrder", Command: "Gate", Holds: []string{"order"}})
	require.NoError(t, err)
	assert.Equal(t, []string{"order"}, model.StepNamed(f(), "Gate").Holds)

	many := make([]string, model.MaxTargets+1)
	for i := range many {
		many[i] = fmt.Sprint("i", i)
	}
	for _, bad := range []struct {
		in   FlowStepEditIn
		code string
	}{
		{FlowStepEditIn{Step: "Ordering.PlaceOrder/PlaceOrder", Holds: list("order", "order")}, model.CodeFlowBadLock},
		{FlowStepEditIn{Step: "Ordering.PlaceOrder/PlaceOrder", Releases: &many}, model.CodeTooLarge},
	} {
		_, err := FlowStepEdit().Run(ctx, d, bad.in)
		assert.Equal(t, contract.ExitUsage, contract.ExitCode(err), "%+v", bad.in)
		var ce *contract.Error
		require.ErrorAs(t, err, &ce)
		assert.Equal(t, bad.code, ce.Problems[0].Code)
	}
	// A long name named twice is clipped in the message.
	long := strings.Repeat("n", 500)
	for _, in := range []FlowStepEditIn{
		{Step: "Ordering.PlaceOrder/PlaceOrder", Holds: list(long, long)},
		{Step: "Ordering.PlaceOrder/PlaceOrder", Instances: list(long, long)},
	} {
		_, err := FlowStepEdit().Run(ctx, d, in)
		var ce *contract.Error
		require.ErrorAs(t, err, &ce)
		assert.NotContains(t, ce.Problems[0].Message, long)
	}
}
