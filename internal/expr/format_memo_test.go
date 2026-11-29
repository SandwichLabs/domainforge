package expr

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// withValues counts the flow.with_value problems of a validation that
// shares memo with the ones before it.
func withValues(p *model.Project, memo *model.CaseMemo) []contract.Problem {
	var out []contract.Problem
	for _, pr := range model.Validate(context.Background(), p, model.Options{Expressions: New(), Cases: memo}) {
		if pr.Code == model.CodeWithValue {
			out = append(out, pr)
		}
	}
	return out
}

// The case memo keys a with: value's check on the field's formats and, for
// a ref, on those of its target's identity: a change of either between two
// validations sharing a memo (an edit's before and after) is a new answer.
func TestCaseMemo_KeysOnFormats(t *testing.T) {
	t.Run("a field's format", func(t *testing.T) {
		p := example(t)
		c, o := object(p, "Ordering", "Order")
		note := &model.Field{Name: "note", Type: "string"}
		o.Fields = append(o.Fields, note)
		flow := c.Flows[0]
		flow.Instances = append(flow.Instances, &model.Instance{Name: "second", Aggregate: "Order", With: map[string]any{"note": "nobody"}})
		memo := model.NewCaseMemo()
		require.Empty(t, withValues(p, memo))
		note.Format = "email"
		got := withValues(p, memo)
		require.Len(t, got, 1, "a stale valid is not reused")
		assert.Contains(t, got[0].Message, "not a valid email")
		note.Format = ""
		assert.Empty(t, withValues(p, memo), "and back")
	})

	t.Run("a ref target's identity", func(t *testing.T) {
		p := example(t)
		c, o := object(p, "Ordering", "Order")
		_, cust := object(p, "Ordering", "Customer")
		id := model.FirstIdentity(cust)
		id.Type = "string"
		flow := c.Flows[0]
		flow.Instances = append(flow.Instances, &model.Instance{Name: "second", Aggregate: o.Name, With: map[string]any{"customer": "nobody"}})
		memo := model.NewCaseMemo()
		require.Empty(t, withValues(p, memo))
		id.Type = "uuid"
		got := withValues(p, memo)
		require.Len(t, got, 1, "a stale valid is not reused")
		assert.Contains(t, got[0].Message, "not a valid uuid, the format of Customer's identity")
		// Another target with the same format is not the same check.
		id.Type = "string"
		id.Format = "email"
		got = withValues(p, memo)
		require.Len(t, got, 1)
		assert.Contains(t, got[0].Message, "valid email")
	})

	t.Run("one validation, same-named fields", func(t *testing.T) {
		// Customer.note has no format and Order.note an email format; the
		// instance of Customer, checked first, must not answer for Order's.
		p := example(t)
		c, order := object(p, "Ordering", "Order")
		_, cust := object(p, "Ordering", "Customer")
		cust.Fields = append(cust.Fields, &model.Field{Name: "note", Type: "string"})
		order.Fields = append(order.Fields, &model.Field{Name: "note", Type: "string", Format: "email"})
		flow := c.Flows[0]
		flow.Instances = append(flow.Instances,
			&model.Instance{Name: "first", Aggregate: "Customer", With: map[string]any{"note": "nobody"}},
			&model.Instance{Name: "second", Aggregate: "Order", With: map[string]any{"note": "nobody"}})
		got := withValues(p, model.NewCaseMemo())
		require.Len(t, got, 1)
		assert.Contains(t, got[0].Message, "the instance second")
	})
}
