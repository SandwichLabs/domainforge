package model

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
)

// applyDoc parses src and applies it to p, failing the test on an error.
func applyDoc(t *testing.T, p *Project, src string) ApplyResult {
	t.Helper()
	doc, err := ParseDocument([]byte(src))
	require.NoError(t, err)
	res, err := ApplyDocument(p, doc)
	require.NoError(t, err)
	return res
}

func codesAt(ps []contract.Problem) []string {
	out := []string{}
	for _, p := range ps {
		out = append(out, p.Code+" "+p.Location)
	}
	return out
}

// Phase 2's exit property: export, then apply of its output, changes
// nothing and reports nothing; in YAML and in JSON.
func TestExport_ApplyRoundTripsTheExample(t *testing.T) {
	p, tree := loadExample(t)
	y, err := EncodeDocument(Export(p))
	require.NoError(t, err)
	j, err := json.Marshal(Export(p))
	require.NoError(t, err)

	for name, src := range map[string][]byte{"yaml": y, "json": j} {
		t.Run(name, func(t *testing.T) {
			q, _ := loadExample(t)
			res := applyDoc(t, q, string(src))
			assert.Empty(t, res.Created)
			assert.Empty(t, res.Updated)
			assert.Empty(t, res.Problems)
			require.NoError(t, AssignIDs(q, nil), "every element keeps its identity")
			ch, err := Plan(q, newMemFS(tree))
			require.NoError(t, err)
			assert.True(t, ch.Empty(), "%v", ops(ch))
		})
	}
}

// The export document carries every identity, so applying it to an empty
// project rebuilds the example with the same fragments.
func TestExport_ApplyIntoAnEmptyProjectKeepsIdentities(t *testing.T) {
	p, tree := loadExample(t)
	y, err := EncodeDocument(Export(p))
	require.NoError(t, err)

	fresh := &Project{Name: "Checkout", Namespace: "com.example.checkout", SchemaorgVersion: "30.1", ID: p.ID}
	res := applyDoc(t, fresh, string(y))
	assert.Len(t, res.Created, 3+2+2+6+21) // terms, requirements, contexts, objects, fields
	fs := newMemFS(nil)
	_, err = Save(fresh, fs, nil) // nil: nothing may need a new identity
	require.NoError(t, err)
	assert.Equal(t, tree, readTree(t, fs))
}

func TestEncodeDocument_IsTheFilesStyle(t *testing.T) {
	p, _ := loadExample(t)
	y, err := EncodeDocument(Export(p))
	require.NoError(t, err)
	s := string(y)
	assert.True(t, strings.HasPrefix(s, "project:\n  name: Checkout\n  namespace: com.example.checkout\n  schemaorg_version: \"30.1\"\nmeta:\n  uri: df://com.example.checkout#"), s)
	assert.Contains(t, s, "    synonyms: [Purchase]\n")
	assert.Contains(t, s, "          - name: customer\n            type: ref Customer\n            required: true\n            schema: schema:customer\n            meta:\n              uri: df://com.example.checkout/ordering/Order/customer#")
}

// examples/checkout/model.yaml (no meta:) applied to a new project gives
// the example's model, and applying it again changes nothing.
func TestApply_ModelYAMLBuildsTheExample(t *testing.T) {
	want, _ := loadExample(t)
	data, err := os.ReadFile(exampleDir + "/model.yaml")
	require.NoError(t, err)

	fsys, ids := newMemFS(nil), testIDs()
	p := &Project{Name: "Checkout", Namespace: "com.example.checkout", SchemaorgVersion: "30.1"}
	_, err = Save(p, fsys, ids)
	require.NoError(t, err)
	p, err = Load(fsys)
	require.NoError(t, err)

	res := applyDoc(t, p, string(data))
	assert.Empty(t, res.Problems)
	assert.Empty(t, res.Updated)
	assert.Contains(t, res.Created, "object Ordering.OrderPlaced")
	_, err = Save(p, fsys, ids)
	require.NoError(t, err)

	got, err := Load(fsys)
	require.NoError(t, err)
	assert.Equal(t, stripIdentity(want), stripIdentity(got))

	again, err := Load(fsys)
	require.NoError(t, err)
	res = applyDoc(t, again, string(data))
	assert.Empty(t, res.Created)
	assert.Empty(t, res.Updated)
	ch, err := Save(again, fsys, ids)
	require.NoError(t, err)
	assert.True(t, ch.Empty(), "%v", ops(ch))
}

func TestApply_NotInDocument(t *testing.T) {
	cases := []struct {
		name string
		doc  string
		want []string
	}{
		{"children are flagged only under a listed parent", `
contexts:
  - name: Ordering
    objects:
      - name: Order
      - name: Money
`, []string{
			"apply.not_in_document contexts/ordering/objects/customer.yaml:1 (Customer)",
			"apply.not_in_document contexts/ordering/objects/order-line.yaml:1 (OrderLine)",
			"apply.not_in_document contexts/ordering/objects/order-placed.yaml:1 (OrderPlaced)",
		}},
		{"a parent without that list of children flags nothing", `
contexts:
  - name: Ordering
    description: Taking orders.
`, []string{}},
		{"fields of a listed object", `
contexts:
  - name: Payments
    objects:
      - name: Payment
        fields:
          - name: id
`, []string{
			"apply.not_in_document contexts/payments/objects/payment.yaml:9 (Payment.orderId)",
			"apply.not_in_document contexts/payments/objects/payment.yaml:12 (Payment.amount)",
			"apply.not_in_document contexts/payments/objects/payment.yaml:15 (Payment.method)",
		}},
		{"relations of a listed context", `
contexts:
  - name: Payments
    relations: []
`, []string{"apply.not_in_document contexts/payments/context.yaml:4 (Payments -> Ordering)"}},
		{"a whole model flags contexts, terms and requirements", `
project: {name: Checkout}
glossary: [{name: Order}]
requirements: [{id: REQ-001}]
`, []string{
			"apply.not_in_document glossary.yaml:6 (Customer)",
			"apply.not_in_document glossary.yaml:8 (Payment)",
			"apply.not_in_document requirements.yaml:8 (REQ-002)",
			"apply.not_in_document contexts/ordering/context.yaml:1 (Ordering)",
			"apply.not_in_document contexts/payments/context.yaml:1 (Payments)",
		}},
		{"without project: top-level elements are not flagged", `
glossary: [{name: Order}]
`, []string{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p, _ := loadExample(t)
			res := applyDoc(t, p, tc.doc)
			assert.Equal(t, tc.want, codesAt(res.Problems))
			for _, pr := range res.Problems {
				assert.Equal(t, contract.SeverityWarning, pr.Severity)
				if !strings.Contains(pr.Location, "->") {
					assert.Contains(t, pr.Message, "df://com.example.checkout/")
					assert.True(t, strings.HasPrefix(pr.Hint, "domainforge "), pr.Hint)
				}
			}
		})
	}
}

func TestApply_AbsentKeepsPresentSets(t *testing.T) {
	p, _ := loadExample(t)
	res := applyDoc(t, p, `
contexts:
  - name: Ordering
    objects:
      - name: Order
        description: ""
        fields:
          - {name: status, enum: []}
          - {name: customer, required: false}
          - {name: note, type: text}
`)
	order := p.Contexts[0].Objects[4]
	require.Equal(t, "Order", order.Name)
	assert.Empty(t, order.Description)
	assert.Equal(t, "aggregate", order.Kind, "kind was not in the document")
	assert.Equal(t, "schema:Order", order.Schema)
	assert.Nil(t, order.Fields[4].Enum)
	assert.Equal(t, "schema:orderStatus", order.Fields[4].Schema)
	assert.False(t, order.Fields[1].Required)
	assert.Equal(t, "note", order.Fields[6].Name, "new fields are appended")
	assert.Equal(t, []string{"field Ordering.Order.note"}, res.Created)
	assert.Equal(t, []string{"object Ordering.Order", "field Ordering.Order.status", "field Ordering.Order.customer"}, res.Updated)
	assert.Equal(t, "Taking and tracking customer orders.", p.Contexts[0].Description)
}

// A fragment match with another name is a rename: identity is kept and
// references follow.
func TestApply_RenameByFragment(t *testing.T) {
	p, _ := loadExample(t)
	customer := p.Contexts[0].Objects[0]
	require.Equal(t, "Customer", customer.Name)
	id, fieldID := customer.ID, customer.Fields[1].ID
	res := applyDoc(t, p, `
contexts:
  - name: Ordering
    objects:
      - name: Client
        fields:
          - name: fullName
            meta: {uri: df://x/ordering/Customer/name#`+fieldID+`}
        meta: {uri: df://x/ordering/Customer#`+id+`}
`)
	assert.Equal(t, "Client", customer.Name)
	assert.Equal(t, id, customer.ID)
	assert.Equal(t, "fullName", customer.Fields[1].Name)
	assert.Equal(t, fieldID, customer.Fields[1].ID)
	assert.Equal(t, "ref Client", p.Contexts[0].Objects[4].Fields[1].Type, "Order.customer follows the rename")
	assert.Empty(t, res.Created)
	assert.Equal(t, []string{"object Ordering.Client", "field Ordering.Client.fullName"}, res.Updated)
	assert.False(t, HasErrors(Validate(context.Background(), p, Options{})))
}

func TestApply_FragmentOfAnotherElement(t *testing.T) {
	p, _ := loadExample(t)
	paymentID := p.Contexts[1].Objects[0].ID
	res := applyDoc(t, p, `
contexts:
  - name: Ordering
    objects:
      - name: Refund
        kind: aggregate
        meta: {uri: df://x/payments/Payment#`+paymentID+`}
`)
	assert.Equal(t, []string{"apply.id_in_use document:5 (object Ordering.Refund)"}, codesAt(res.Problems)[:1])
	refund := p.Contexts[0].Objects[len(p.Contexts[0].Objects)-1]
	assert.Equal(t, "Refund", refund.Name)
	assert.Empty(t, refund.ID, "it gets a new identity on the next write")
}

func TestApply_NewElementsKeepTheDocumentsFragment(t *testing.T) {
	p, _ := loadExample(t)
	const id = "01M7N59SS6AAAAAAAAAAAAAAAA"
	applyDoc(t, p, `
glossary:
  - name: Refund
    meta: {uri: df://x/glossary/Refund#`+id+`}
`)
	assert.Equal(t, id, p.Glossary[3].ID)
}

func TestApply_RefusesBadDocuments(t *testing.T) {
	cases := []struct{ name, doc, want string }{
		{"two elements match one", "glossary: [{name: Order}, {name: Order}]", "model.duplicate_name document:1 (Order)"},
		{"two new elements share a name", "glossary: [{name: Refund}, {name: Refund}]", "model.duplicate_name document:1 (Refund)"},
		{"two new objects share a name", "contexts: [{name: Billing, objects: [{name: Invoice}, {name: Invoice}]}]", "model.duplicate_name document:1 (Invoice)"},
		{"two new requirements share an id", "requirements: [{id: REQ-009}, {id: REQ-009}]", "model.duplicate_name document:1 (REQ-009)"},
		{"no name", "contexts: [{description: x}]", "model.invalid_name document:1"},
		{"no requirement id", "requirements: [{title: x}]", "model.invalid document:1"},
		{"relation without to", "contexts: [{name: Ordering, relations: [{kind: conformist}]}]", "model.invalid document:1 (Ordering)"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p, _ := loadExample(t)
			doc, err := ParseDocument([]byte(tc.doc))
			require.NoError(t, err)
			_, err = ApplyDocument(p, doc)
			var ce *contract.Error
			require.ErrorAs(t, err, &ce)
			assert.Equal(t, contract.ExitInvalid, ce.Exit)
			assert.Equal(t, tc.want, codesAt(ce.Problems)[0])
		})
	}
}

func TestParseDocument_IsStrict(t *testing.T) {
	cases := []struct{ name, doc, want string }{
		{"unknown key", "contexts:\n  - name: A\n    objcts: []\n", "model.parse_error document:3"},
		{"wrong shape", "glossary: {name: x}\n", "model.parse_error document:1"},
		{"bad yaml", "contexts: [\n", "model.parse_error document:1"},
		{"bad json", `{"contexts": [}`, "model.parse_error document"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseDocument([]byte(tc.doc))
			var ce *contract.Error
			require.ErrorAs(t, err, &ce)
			assert.Equal(t, tc.want, codesAt(ce.Problems)[0])
		})
	}
	doc, err := ParseDocument([]byte(`{"contexts": [{"name": "A", "objects": []}]}`))
	require.NoError(t, err)
	assert.NotNil(t, doc.Contexts[0].Objects, "a present empty list is not absent")
	assert.Nil(t, doc.Contexts[0].Relations)
}
