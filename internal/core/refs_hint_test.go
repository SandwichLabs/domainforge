package core

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// A reference's shape names its kind when --kind does not
// (docs/project-format.md, Hints: A reference that names nothing).
func TestShapeKind(t *testing.T) {
	for ref, want := range map[string]string{
		"df://com.example.checkout/ordering/Order#01X": "uri",
		"R-001":                         KindRule,
		"rule:R-001":                    KindRule,
		"REQ-001":                       KindRequirement,
		"Ordering -> Payments":          KindRelation,
		"Ordering.Order#lifecycle":      KindMachine,
		"Ordering.Order#lifecycle/Paid": KindState,
		"Ordering.Order#lifecycle/Placed:PaymentReceived:Paid": KindTransition,
		"Ordering.PlaceOrder/CapturePayment":                   KindStep,
		"flow:Ordering.PlaceOrder":                             KindFlow,
		"Ordering.Order":                                       KindObject,
		"Ordering.Order.total":                                 KindField,
		"Order":                                                "",
	} {
		assert.Equal(t, want, shapeKind(ref), ref)
	}
}

// nearIn suggests a sibling by its last segment, never a stranger.
func TestNearIn(t *testing.T) {
	names := []string{"Lending.Loan", "Lending.Copy"}
	assert.Equal(t, "Lending.Loan", nearIn("Lending.Lon", names))
	assert.Empty(t, nearIn("Lending.User", names))
	assert.Equal(t, "Ordering.Order#lifecycle/Paid", nearIn("Ordering.Order#lifecycle/Payd",
		[]string{"Ordering.Order#lifecycle/Placed", "Ordering.Order#lifecycle/Paid"}))
}
