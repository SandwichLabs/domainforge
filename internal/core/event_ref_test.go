package core

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// The event a transition or a flow step names follows one rule in every
// front end: a bare identifier is created when new, Context.Event must
// exist, anything else is a usage error, a non-event or an unknown context
// is refused (never written), and nothing is written when refused.
func TestEventRef_OneRule(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, c := range []struct {
		event string
		exit  int
		code  string
		made  bool
	}{
		{"PaymentReceived", 0, "", false},
		{"Ordering.PaymentReceived", 0, "", false}, // own context: written bare
		{"CustomerLeft", 0, "", true},
		{"Customer Left", contract.ExitUsage, CodeBadEvent, false},
		{"a.b.c", contract.ExitUsage, CodeBadEvent, false},
		{"<img>", contract.ExitUsage, CodeBadEvent, false},
		{".Placed", contract.ExitUsage, CodeBadEvent, false},
		{"Money", contract.ExitInvalid, model.CodeNotAnEvent, false},
		{"Payments.Payment", contract.ExitInvalid, model.CodeNotAnEvent, false},
		{"Nowhere.Thing", contract.ExitInvalid, model.CodeUnknownEvent, false},
		{"Payments.Refunded", contract.ExitInvalid, model.CodeUnknownEvent, false}, // never created in another context
	} {
		t.Run(c.event, func(t *testing.T) {
			_, d := checkoutDeps(t, nil)
			res, err := MachineTransitionAdd().Run(ctx, d, MachineTransitionAddIn{Machine: "Ordering.Order#lifecycle", From: "Shipped", To: "Refunded", Event: c.event})
			if c.exit != 0 {
				require.Error(t, err)
				assert.Equal(t, c.exit, contract.ExitCode(err))
				assert.Equal(t, c.code, contract.ProblemsOf(err)[0].Code)
				// The edit op refuses the same names.
				ev := c.event
				_, err = MachineTransitionEdit().Run(ctx, d, MachineTransitionEditIn{Transition: "Ordering.Order#lifecycle/Placed:PaymentReceived:Paid", Event: &ev})
				require.Error(t, err)
				assert.Equal(t, c.code, contract.ProblemsOf(err)[0].Code)
				// So does the new-transition form's check (rule check --new-event).
				_, err = RuleTypecheck().Run(ctx, d, RuleCheckIn{Object: "Ordering.Order", Expression: "true", Event: c.event, NewEvent: true})
				require.Error(t, err)
				assert.Equal(t, c.code, contract.ProblemsOf(err)[0].Code)
				return
			}
			require.NoError(t, err)
			assert.NotContains(t, res.Data.Element, "Ordering.PaymentReceived", "an own-context name is written bare")
			created := false
			for _, a := range res.Data.AlsoRefs {
				created = created || a.Relation == RelCreated
			}
			assert.Equal(t, c.made, created)
		})
	}
}

// A flow step or failure names an existing event; it is never created.
func TestEventRef_Flows(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, d := checkoutDeps(t, nil)
	_, err := FlowStepAdd().Run(ctx, d, FlowStepAddIn{Flow: "Ordering.PlaceOrder", Command: "Ship", Event: "OrderShipped"})
	require.NoError(t, err)
	for ev, code := range map[string]string{"NoSuchEvent": model.CodeUnknownEvent, "Money": model.CodeNotAnEvent, "two words": CodeBadEvent} {
		_, err = FlowStepAdd().Run(ctx, d, FlowStepAddIn{Flow: "Ordering.PlaceOrder", Command: "Refund", Event: ev})
		require.Error(t, err, ev)
		assert.Equal(t, code, contract.ProblemsOf(err)[0].Code, ev)
		_, err = FlowFailureAdd().Run(ctx, d, FlowFailureAddIn{Step: "Ordering.PlaceOrder/Ship", When: "lost", Event: ev})
		require.Error(t, err, ev)
		e := ev
		_, err = FlowStepEdit().Run(ctx, d, FlowStepEditIn{Step: "Ordering.PlaceOrder/Ship", Event: &e})
		require.Error(t, err, ev)
	}
	empty := ""
	_, err = FlowStepEdit().Run(ctx, d, FlowStepEditIn{Step: "Ordering.PlaceOrder/Ship", Event: &empty})
	require.NoError(t, err, "empty clears")
}
