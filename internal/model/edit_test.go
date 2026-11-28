package model

import (
	"strings"
	"testing"

	"github.com/SandwichLabs/domainforge/internal/contract/contracttest"
	"github.com/SandwichLabs/domainforge/internal/model/modeltest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Moving an object rewrites references to it and from it into the form its
// new place needs, keeps its identity and moves its file.
func TestMoveObject_RewritesReferencesBothWays(t *testing.T) {
	fsys := handWritten()
	p, err := Load(fsys)
	require.NoError(t, err)
	_, err = Save(p, fsys, testIDs())
	require.NoError(t, err)
	p, err = Load(fsys)
	require.NoError(t, err)

	money := findObject(p, "Ordering", "Money")
	id := money.ID
	payments := ContextNamed(p, "Payments")
	require.NoError(t, MoveObject(p, money, payments, "Money"))

	assert.Equal(t, "Payments.Money", findObject(p, "Ordering", "Order").Fields[2].Type, "a bare reference becomes qualified")
	assert.Equal(t, "Money", findObject(p, "Payments", "Payment").Fields[1].Type, "a qualified one becomes bare")
	assert.Equal(t, id, money.ID)
	RefreshURIs(p)
	probs := validateNoCEL(p)
	assert.False(t, HasErrors(probs), "%v", probs)
	assert.NotContains(t, contracttest.CodesOf(probs), CodeStaleName)
	assert.NotContains(t, contracttest.CodesOf(probs), CodeDangling)

	ch, err := Save(p, fsys, testIDs())
	require.NoError(t, err)
	assert.Contains(t, ops(ch), "move contexts/payments/objects/money.yaml <- contexts/ordering/objects/money.yaml")

	// The moved object's own references follow it: Order moves out, and its
	// bare OrderLine and Money become qualified.
	p, err = Load(fsys)
	require.NoError(t, err)
	order := findObject(p, "Ordering", "Order")
	require.NoError(t, MoveObject(p, order, ContextNamed(p, "Payments"), "Purchase"))
	assert.Equal(t, "list Ordering.OrderLine", order.Fields[1].Type)
	assert.Equal(t, "Money", order.Fields[2].Type, "Money is in Payments now")
	assert.Equal(t, "ref Purchase", findObject(p, "Payments", "Payment").Fields[0].Type)
	assert.Equal(t, "Payments.Purchase", findObject(p, "Ordering", "OrderLine").Aggregate)
	assert.Contains(t, contracttest.CodesOf(validateNoCEL(p)), CodeEntityWithoutAggregate,
		"an entity left behind by its aggregate is reported")
}

func TestMoveObject_RefusesATakenName(t *testing.T) {
	p, _ := loadExample(t)
	money := findObject(p, "Ordering", "Money")
	err := MoveObject(p, money, ContextNamed(p, "Payments"), "Payment")
	assert.Equal(t, CodeDuplicateName, problemCode(t, err))
	assert.Equal(t, "Money", money.Name)
	assert.Contains(t, ContextNamed(p, "Ordering").Objects, money)
}

// Removal leaves references in place (validation reports them) and drops
// the meta.refs entries that pointed at the removed elements, so they are
// reported as unknown, not as dangling fragments.
func TestRemove_LeavesReferencesForValidation(t *testing.T) {
	p, _ := loadExample(t)
	customer := findObject(p, "Ordering", "Customer")
	assert.Len(t, ReferencesTo(p, customer), 1)
	require.NoError(t, RemoveObject(p, customer))
	order := findObject(p, "Ordering", "Order")
	assert.Equal(t, "ref Customer", order.Fields[1].Type)
	assert.NotContains(t, order.Refs, "Customer")
	got := contracttest.CodesOf(validateNoCEL(p))
	assert.Contains(t, got, CodeUnknownType)
	assert.NotContains(t, got, CodeDangling)

	p, _ = loadExample(t)
	ordering := ContextNamed(p, "Ordering")
	refs := ReferencesToContext(p, ordering)
	var from []string
	for _, r := range refs {
		from = append(from, r.From)
	}
	assert.Equal(t, []string{"relation Payments -> Ordering", "field Payments.Payment.orderId", "field Payments.Payment.amount", "transition Payments.Payment#lifecycle/Pending:Ordering.PaymentReceived:Captured"}, from)
	require.NoError(t, RemoveContext(p, ordering))
	got = contracttest.CodesOf(validateNoCEL(p))
	assert.Contains(t, got, CodeUnknownContext)
	assert.NotContains(t, got, CodeDangling)
}

func TestRemoveRequirement_UnlinksObjects(t *testing.T) {
	p, _ := loadExample(t)
	assert.Len(t, RequirementLinks(p, "REQ-002"), 3) // OrderPlaced, the PlaceOrder flow, Payment
	objs, err := RemoveRequirement(p, RequirementWithID(p, "REQ-002"))
	require.NoError(t, err)
	assert.Len(t, objs, 2)
	assert.Empty(t, findObject(p, "Payments", "Payment").Requirements)
	assert.Equal(t, []string{"REQ-001"}, p.Contexts[0].Flows[0].Requirements)
	assert.Equal(t, "REQ-002", NextRequirementID(p), "one more than the highest in use")
	p.Requirements = append(p.Requirements, &Requirement{ID: "REQ-1234"})
	assert.Equal(t, "REQ-1235", NextRequirementID(p))
	assert.Equal(t, "REQ-001", NextRequirementID(&Project{}))
}

func TestMoveField(t *testing.T) {
	p, _ := loadExample(t)
	order := findObject(p, "Ordering", "Order")
	names := func() []string {
		var out []string
		for _, f := range order.Fields {
			out = append(out, f.Name)
		}
		return out
	}
	require.NoError(t, MoveField(order, FieldNamed(order, "placedAt"), FieldNamed(order, "id"), false))
	assert.Equal(t, []string{"placedAt", "id", "customer", "lines", "total", "status"}, names())
	require.NoError(t, MoveField(order, FieldNamed(order, "placedAt"), FieldNamed(order, "status"), true))
	assert.Equal(t, []string{"id", "customer", "lines", "total", "status", "placedAt"}, names())
	require.NoError(t, MoveField(order, order.Fields[0], order.Fields[0], true))
	assert.Equal(t, CodeNotFound, problemCode(t, MoveField(order, &Field{Name: "x"}, order.Fields[0], true)))
}

func TestLocate_ContextObjectFieldTerm(t *testing.T) {
	p, _ := loadExample(t)
	order := findObject(p, "Ordering", "Order")
	l, ok := Locate(p, order.Fields[1].ID)
	require.True(t, ok)
	assert.Equal(t, "field", l.Kind)
	assert.Equal(t, "Ordering", l.Context.Name)
	assert.Equal(t, order, l.Object)
	assert.Equal(t, "customer", l.Field.Name)
	assert.Nil(t, l.Term)
	l, ok = Locate(p, p.Glossary[0].ID)
	require.True(t, ok)
	assert.Equal(t, "Order", l.Term.Name)
	_, ok = Locate(p, "")
	assert.False(t, ok)
}

// Narrow narrows only content-only normalisation; a pending hand rename
// (a move in the base plan) makes it return the whole plan. Simulate loads
// what a plan would leave on disk.
func TestNarrow_OnlyContentOnlyNormalisation(t *testing.T) {
	plans := func(t *testing.T, tree map[string]string, add string) (*Changes, *Changes, *modeltest.MemFS) {
		fsys := modeltest.NewMemFS(tree)
		p, err := Load(fsys)
		require.NoError(t, err)
		RefreshURIs(p)
		require.NoError(t, AssignIDs(p, testIDs()))
		base, err := Plan(Clone(p), fsys)
		require.NoError(t, err)
		ordering := ContextNamed(p, "Ordering")
		ordering.Objects = append(ordering.Objects, &Object{Name: add, Kind: KindValueObject})
		require.NoError(t, AssignIDs(p, testIDs()))
		full, err := Plan(p, fsys)
		require.NoError(t, err)
		return full, base, fsys
	}

	_, tree := loadExample(t)
	tree["contexts/ordering/objects/money.yaml"] = strings.Replace(tree["contexts/ordering/objects/money.yaml"], "name: Money\n", "name: Cash\n", 1)
	full, base, fsys := plans(t, tree, "Money")
	out, incidental, narrowed := Narrow(full, base)
	assert.False(t, narrowed, "a hand rename moves a file")
	assert.Same(t, full, out)
	assert.Contains(t, incidental, "contexts/ordering/objects/cash.yaml")
	sim, err := out.Simulate(fsys)
	require.NoError(t, err)
	assert.NotNil(t, findObject(sim, "Ordering", "Cash"))
	assert.NotNil(t, findObject(sim, "Ordering", "Money"))

	_, tree = loadExample(t)
	tree["contexts/ordering/objects/customer.yaml"] = "# by hand\n" + tree["contexts/ordering/objects/customer.yaml"]
	full, base, _ = plans(t, tree, "Refund")
	out, incidental, narrowed = Narrow(full, base)
	assert.True(t, narrowed, "a comment is content only")
	assert.Equal(t, []string{"contexts/ordering/objects/customer.yaml"}, incidental)
	assert.Equal(t, []string{"create contexts/ordering/objects/refund.yaml"}, ops(out))
}
