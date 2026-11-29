package core

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/expr"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// The before and after validations of an edit share one case memo: a
// change of format, or of the format of a ref's target identity, is a new
// answer for a with: value already checked, so the edit reports it as a
// fresh validate does (flow.with_value), never a stale "valid".
func TestEdit_FormatChangeReachesWithValues(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	withValue := func(probs []contract.Problem) (n int) {
		for _, pr := range probs {
			if pr.Code == model.CodeWithValue {
				n++
			}
		}
		return n
	}
	setup := func(t *testing.T, with ...string) Deps {
		d := storeDeps(t, copyTree(t))
		d.Expressions = expr.New()
		_, err := ObjectFieldAdd().Run(ctx, d, FieldAddIn{Object: "Ordering.Order", Name: "note", Type: "string"})
		require.NoError(t, err)
		_, err = FlowInstanceAdd().Run(ctx, d, FlowInstanceAddIn{Flow: "Ordering.PlaceOrder", Name: "second", Aggregate: "Order", With: with})
		require.NoError(t, err)
		return d
	}
	validated := func(t *testing.T, d Deps) int {
		res, err := Validate().Run(ctx, d, ValidateIn{})
		if err != nil { // errors fail the run, and are its problems
			return withValue(contract.ProblemsOf(err))
		}
		return withValue(res.Problems)
	}

	t.Run("a field's format", func(t *testing.T) {
		d := setup(t, "note=nobody")
		require.Zero(t, validated(t, d))
		format := "email"
		res, err := ObjectFieldEdit().Run(ctx, d, FieldEditIn{Field: "Ordering.Order.note", Format: &format})
		if err != nil {
			assert.Positive(t, withValue(contract.ProblemsOf(err)), "a refusal names it: %v", err)
			return
		}
		assert.Positive(t, withValue(res.Problems), "the edit reports what validate does")
		assert.Positive(t, validated(t, d))
	})

	t.Run("a ref target's identity type", func(t *testing.T) {
		// A string identity has no format: nothing to check yet.
		d := storeDeps(t, copyTree(t))
		d.Expressions = expr.New()
		str, uuid := "string", "uuid"
		_, err := ObjectFieldEdit().Run(ctx, d, FieldEditIn{Field: "Ordering.Customer.id", Type: &str})
		require.NoError(t, err)
		_, err = FlowInstanceAdd().Run(ctx, d, FlowInstanceAddIn{Flow: "Ordering.PlaceOrder", Name: "second", Aggregate: "Order", With: []string{"customer=nobody"}})
		require.NoError(t, err)
		require.Zero(t, validated(t, d))
		res, err := ObjectFieldEdit().Run(ctx, d, FieldEditIn{Field: "Ordering.Customer.id", Type: &uuid})
		if err != nil {
			assert.Positive(t, withValue(contract.ProblemsOf(err)), "a refusal names it: %v", err)
			return
		}
		assert.Positive(t, withValue(res.Problems), "the edit reports what validate does")
		assert.Positive(t, validated(t, d))
	})
}
