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

	fresh := &Project{Name: "Checkout", Namespace: "com.example.checkout", SchemaorgVersion: "30.1"}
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
	customer = p.Contexts[0].Objects[0] // apply replaces the project's contents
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
		{"bad json", `{"contexts": [}`, "model.parse_error document:1"},
		{"json on its second line", "{\n\t\"contexts\": [\n\t\t{\"nme\": \"A\"}]}", "model.parse_error document:3"},
		{"json repeats a key", `{"glossary": [], "glossary": []}`, "model.parse_error document:1"},
		{"json after json", `{} {}`, "model.parse_error document:1"},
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

// A null value is the same as an absent key (B1): nothing is cleared and
// nothing extra is flagged.
func TestApply_NullIsAbsent(t *testing.T) {
	p, tree := loadExample(t)
	res := applyDoc(t, p, `
project:
contexts:
  - name: Ordering
    description:
    relations: ~
    objects:
      - name: Order
        schema: null
        requirements:
        fields:
`)
	// Only objects: is a list here; the null fields:, relations: and
	// project: flag nothing.
	assert.Equal(t, []string{
		"apply.not_in_document contexts/ordering/objects/customer.yaml:1 (Customer)",
		"apply.not_in_document contexts/ordering/objects/money.yaml:1 (Money)",
		"apply.not_in_document contexts/ordering/objects/order-line.yaml:1 (OrderLine)",
		"apply.not_in_document contexts/ordering/objects/order-placed.yaml:1 (OrderPlaced)",
	}, codesAt(res.Problems))
	assert.Empty(t, res.Updated)
	require.NoError(t, AssignIDs(p, nil))
	ch, err := Plan(p, newMemFS(tree))
	require.NoError(t, err)
	assert.True(t, ch.Empty(), "%v", ops(ch))

	j := applyDoc(t, p, `{"contexts": [{"name": "Ordering", "description": null, "objects": null}]}`)
	assert.Empty(t, j.Problems)
	assert.Equal(t, "Taking and tracking customer orders.", p.Contexts[0].Description)
}

func TestParseDocument_JSON(t *testing.T) {
	doc, err := ParseDocument([]byte("{\n\t\"glossary\": [\n\t\t{\"name\": \"Smile \\ud83d\\ude00\", \"definition\": \"tab\\there\"}\n\t]\n}\n"))
	require.NoError(t, err)
	assert.Equal(t, "Smile 😀", doc.Glossary[0].Name)
	assert.Equal(t, "tab\there", *doc.Glossary[0].Definition)
	assert.Equal(t, 3, doc.Glossary[0].line)
}

func TestParseDocument_Aliases(t *testing.T) {
	doc, err := ParseDocument([]byte("glossary:\n  - {name: A, definition: &d Shared text}\n  - {name: B, definition: *d}\n"))
	require.NoError(t, err)
	assert.Equal(t, "Shared text", *doc.Glossary[1].Definition)
}

func TestParseDocument_CapsProblems(t *testing.T) {
	var b strings.Builder
	b.WriteString("glossary:\n")
	for range 150 {
		b.WriteString("  - {name: x, bogus: 1}\n")
	}
	_, err := ParseDocument([]byte(b.String()))
	ps := contract.ProblemsOf(err)
	require.Len(t, ps, MaxProblems+1)
	assert.Equal(t, "and 50 more problems", ps[MaxProblems].Message)
}

// renameDoc renames Payments to Billing and Customer to Client, keeping
// their meta; with updated, it also rewrites the references to them.
func renameDoc(t *testing.T, p *Project, updated bool) string {
	t.Helper()
	pay, cust := p.Contexts[1], p.Contexts[0].Objects[0]
	order := p.Contexts[0].Objects[4]
	custRef, payRel := "ref Customer", "Payments"
	if updated {
		custRef, payRel = "ref Client", "Billing"
	}
	return `
contexts:
  - name: Ordering
    relations:
      - {to: ` + payRel + `, kind: customer_supplier, role: downstream, note: Ordering asks Payments to charge an order.}
    objects:
      - name: Client
        meta: {uri: "` + cust.URI + `"}
      - name: Order
        fields:
          - {name: customer, type: ` + custRef + `}
        meta: {uri: "` + order.URI + `"}
    meta: {uri: "` + p.Contexts[0].URI + `"}
  - name: Billing
    meta: {uri: "` + pay.URI + `"}
`
}

// Renames (B2): with or without the references updated, a rename keeps
// identities, every reference follows (including one with no meta.refs
// entry), relations are not duplicated, and applying again is a no-op.
func TestApply_RenamesAreConsistentAndIdempotent(t *testing.T) {
	for _, updated := range []bool{true, false} {
		t.Run(map[bool]string{true: "references updated", false: "references not updated"}[updated], func(t *testing.T) {
			p, tree := loadExample(t)
			// OrderPlaced refers to Order by hand, with no meta.refs entry.
			p.Contexts[0].Objects[2].Refs = nil
			doc := renameDoc(t, p, updated)
			payID, custID := p.Contexts[1].ID, p.Contexts[0].Objects[0].ID

			res := applyDoc(t, p, doc)
			assert.Empty(t, withoutCode(res.Problems, CodeNotInDocument))
			assert.Equal(t, []string{"context Ordering", "object Ordering.Client", "field Ordering.Order.customer", "context Billing"}, res.Updated)
			ordering, billing := p.Contexts[0], p.Contexts[1]
			assert.Equal(t, "Billing", billing.Name)
			assert.Equal(t, payID, billing.ID)
			assert.Equal(t, custID, ordering.Objects[0].ID)
			require.Len(t, ordering.Relations, 1, "the relation is renamed, not duplicated")
			assert.Equal(t, "Billing", ordering.Relations[0].To)
			assert.Equal(t, "Ordering", billing.Relations[0].To)
			assert.Equal(t, "ref Client", ordering.Objects[4].Fields[1].Type)
			assert.Equal(t, "ref Ordering.Order", billing.Objects[0].Fields[1].Type)
			probs := Validate(context.Background(), p, Options{})
			assert.False(t, HasErrors(probs), "%v", codesAt(probs))
			assert.NotContains(t, codesAt(probs), "meta.stale_name contexts/payments/context.yaml:1 (Billing)", "the apply's own renames are not stale (S6)")
			for _, pr := range probs {
				assert.NotEqual(t, CodeStaleName, pr.Code, "%+v", pr)
			}

			fsys := newMemFS(tree)
			_, err := Save(p, fsys, testIDs())
			require.NoError(t, err)
			again, err := Load(fsys)
			require.NoError(t, err)
			res = applyDoc(t, again, doc)
			assert.Empty(t, withoutCode(res.Problems, CodeNotInDocument))
			assert.Empty(t, res.Created)
			assert.Empty(t, res.Updated)
			ch, err := Save(again, fsys, testIDs())
			require.NoError(t, err)
			assert.True(t, ch.Empty(), "%v", ops(ch))
		})
	}
}

func TestValidate_DuplicateRelation(t *testing.T) {
	p, _ := loadExample(t)
	c := p.Contexts[0]
	c.Relations = append(c.Relations, &Relation{To: "Payments", Kind: "conformist"})
	probs := Validate(context.Background(), p, Options{})
	assert.Contains(t, codesAt(probs), "model.duplicate_relation contexts/ordering/context.yaml (Ordering -> Payments)")
	assert.True(t, BlocksWrite(probs))
}

func TestApply_ErrorLeavesTheProjectAlone(t *testing.T) {
	p, _ := loadExample(t)
	before, _ := json.Marshal(p)
	doc, err := ParseDocument([]byte("glossary: [{name: Refund}]\ncontexts: [{name: Ordering, description: changed}, {description: no name}]\n"))
	require.NoError(t, err)
	_, err = ApplyDocument(p, doc)
	require.Error(t, err)
	after, _ := json.Marshal(p)
	assert.JSONEq(t, string(before), string(after))
}

func TestApply_ProblemsCarryURIs(t *testing.T) {
	p, _ := loadExample(t)
	res := applyDoc(t, p, "contexts: [{name: Ordering, objects: [{name: Order}]}]")
	require.NotEmpty(t, res.Problems)
	assert.Equal(t, p.Contexts[0].Objects[0].URI, res.Problems[0].URI)
}

// Refreshed meta.refs alone is not an update.
func TestApply_RefsAloneAreNotAnUpdate(t *testing.T) {
	p, _ := loadExample(t)
	p.Contexts[0].Objects[4].Refs = nil
	res := applyDoc(t, p, "contexts: [{name: Ordering, objects: [{name: Order, kind: aggregate}]}]")
	assert.Empty(t, res.Updated)
}

func TestApply_AdoptsTheProjectIdentity(t *testing.T) {
	p, _ := loadExample(t)
	y, err := EncodeDocument(Export(p))
	require.NoError(t, err)
	fresh := &Project{Name: "Checkout", Namespace: "com.example.checkout"}
	applyDoc(t, fresh, string(y))
	assert.Equal(t, p.ID, fresh.ID)
}

func withoutCode(ps []contract.Problem, code string) []contract.Problem {
	out := []contract.Problem{}
	for _, p := range ps {
		if p.Code != code {
			out = append(out, p)
		}
	}
	return out
}

func TestExport_EmptyListsAreArrays(t *testing.T) {
	b, err := json.Marshal(Export(&Project{Name: "Shop", Namespace: "com.example.shop"}))
	require.NoError(t, err)
	assert.Contains(t, string(b), `"glossary":[],"requirements":[],"contexts":[]`)
}
