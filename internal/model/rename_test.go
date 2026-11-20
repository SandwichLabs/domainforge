package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model/modeltest"
)

// A project written by hand, with no meta: at all.
func handWritten() *modeltest.MemFS {
	return modeltest.NewMemFS(map[string]string{
		ProjectFile:                      minimalProject,
		"contexts/ordering/context.yaml": "name: Ordering\n",
		"contexts/ordering/objects/order.yaml": "name: Order\nkind: aggregate\nfields:\n" +
			"  - {name: id, type: uuid, identity: true}\n  - {name: lines, type: list OrderLine}\n  - {name: total, type: Money}\n",
		"contexts/ordering/objects/order-line.yaml": "name: OrderLine\nkind: entity\naggregate: Order\n",
		"contexts/ordering/objects/money.yaml":      "name: Money\nkind: value_object\n",
		"contexts/payments/context.yaml":            "name: Payments\nrelations:\n  - {to: Ordering, kind: conformist}\n",
		"contexts/payments/objects/payment.yaml": "name: Payment\nkind: aggregate\nfields:\n" +
			"  - {name: order, type: ref Ordering.Order}\n  - {name: amount, type: Ordering.Money}\n",
	})
}

func TestRenameObject_WithoutMetaAndInMemory(t *testing.T) {
	fsys := handWritten()
	p, err := Load(fsys)
	require.NoError(t, err)
	// An object added in memory that refers to Order.
	p.Contexts[0].Objects = append(p.Contexts[0].Objects, &Object{
		Name: "OrderPlaced", Kind: KindEvent, Fields: []*Field{{Name: "order", Type: "ref Order"}},
	})
	order := findObject(p, "Ordering", "Order")
	require.NoError(t, RenameObject(p, order, "Purchase"))

	assert.Equal(t, "Purchase", findObject(p, "Ordering", "OrderLine").Aggregate)
	assert.Equal(t, "ref Purchase", findObject(p, "Ordering", "OrderPlaced").Fields[0].Type)
	assert.Equal(t, "ref Ordering.Purchase", findObject(p, "Payments", "Payment").Fields[0].Type)
	assert.Equal(t, "Ordering.Money", findObject(p, "Payments", "Payment").Fields[1].Type, "untouched")
	assert.False(t, HasErrors(validateNoCEL(p)))

	_, err = Save(p, fsys, testIDs())
	require.NoError(t, err)
	assert.NotContains(t, fsys.Paths(), "contexts/ordering/objects/order.yaml")
	assert.Contains(t, fsys.Paths(), "contexts/ordering/objects/purchase.yaml")
}

func TestRenameContext_RewritesQualifiedReferencesAndRelations(t *testing.T) {
	p, err := Load(handWritten())
	require.NoError(t, err)
	require.NoError(t, RenameContext(p, p.Contexts[0], "Sales"))
	payment := findObject(p, "Payments", "Payment")
	assert.Equal(t, "ref Sales.Order", payment.Fields[0].Type)
	assert.Equal(t, "Sales.Money", payment.Fields[1].Type)
	assert.Equal(t, "Sales", p.Contexts[1].Relations[0].To)
	assert.Equal(t, "Order", findObject(p, "Sales", "OrderLine").Aggregate, "bare names inside the context stay bare")
	assert.False(t, HasErrors(validateNoCEL(p)))
}

func TestRename_FieldAndTerm(t *testing.T) {
	p, _ := loadExample(t)
	order := findObject(p, "Ordering", "Order")
	id := order.Fields[5].ID
	require.NoError(t, RenameField(p, order, order.Fields[5], "orderedAt"))
	assert.Equal(t, "orderedAt", order.Fields[5].Name)
	assert.Equal(t, id, order.Fields[5].ID)
	require.NoError(t, RenameTerm(p, p.Glossary[0], "Purchase Order"))
	assert.Equal(t, "Purchase Order", p.Glossary[0].Name)
}

func TestRename_RefusesBadNames(t *testing.T) {
	p, _ := loadExample(t)
	order := findObject(p, "Ordering", "Order")
	cases := []struct {
		name string
		err  error
		code string
	}{
		{"object taken", RenameObject(p, order, "Money"), CodeDuplicateName},
		{"object same file", RenameObject(p, order, "Order_Line"), CodeDuplicateName},
		{"object reserved", RenameObject(p, order, "uuid"), CodeReservedName},
		{"object not an identifier", RenameObject(p, order, "Größe"), CodeInvalidName},
		{"context reserved", RenameContext(p, p.Contexts[0], "Glossary"), CodeReservedName},
		{"context taken", RenameContext(p, p.Contexts[0], "Payments"), CodeDuplicateName},
		{"field taken", RenameField(p, order, order.Fields[0], "total"), CodeDuplicateName},
		{"term taken", RenameTerm(p, p.Glossary[0], "Customer"), CodeDuplicateName},
		{"not in project", RenameObject(p, &Object{Name: "X"}, "Y"), CodeNotFound},
	}
	for _, c := range cases {
		assert.Equal(t, c.code, problemCode(t, c.err), c.name)
	}
	assert.Equal(t, contract.ExitInvalid, contract.ExitCode(cases[0].err))
	assert.Equal(t, "Order", order.Name, "nothing changed")
}
