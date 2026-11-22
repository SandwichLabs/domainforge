package core

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// Flow instances and interruptions through the commands (REQ-039, G1).

func placeOrder(t *testing.T, d Deps) *model.Flow {
	t.Helper()
	p, _, err := loadProject(d)
	require.NoError(t, err)
	return model.FlowNamed(model.ContextNamed(p, "Ordering"), "PlaceOrder")
}

func TestFlowInstance_Ops(t *testing.T) {
	ctx := context.Background()
	str := func(s string) *string { return &s }
	_, d := checkoutDeps(t, nil)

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
	ctx := context.Background()
	_, d := checkoutDeps(t, nil)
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
	ctx := context.Background()
	_, d := checkoutDeps(t, nil)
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
	ctx := context.Background()
	_, d := checkoutDeps(t, nil)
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
