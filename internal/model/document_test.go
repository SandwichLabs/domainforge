package model

import (
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model/modeltest"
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
			ch, err := Plan(q, modeltest.NewMemFS(tree))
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
	// terms, requirements, contexts, objects, fields, two machines with
	// their states and transitions, rules, a flow and its steps
	assert.Len(t, res.Created, 3+2+2+12+24+2+10+9+2+1+3)
	fs := modeltest.NewMemFS(nil)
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

	fsys, ids := modeltest.NewMemFS(nil), testIDs()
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
			"apply.not_in_document contexts/ordering/objects/order-cancelled.yaml:1 (OrderCancelled)",
			"apply.not_in_document contexts/ordering/objects/order-delivered.yaml:1 (OrderDelivered)",
			"apply.not_in_document contexts/ordering/objects/order-line.yaml:1 (OrderLine)",
			"apply.not_in_document contexts/ordering/objects/order-placed.yaml:1 (OrderPlaced)",
			"apply.not_in_document contexts/ordering/objects/order-refunded.yaml:1 (OrderRefunded)",
			"apply.not_in_document contexts/ordering/objects/order-shipped.yaml:1 (OrderShipped)",
			"apply.not_in_document contexts/ordering/objects/payment-received.yaml:1 (PaymentReceived)",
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
			"apply.not_in_document contexts/payments/objects/payment.yaml:19 (Payment.status)",
			"apply.not_in_document contexts/payments/objects/payment-declined.yaml:1 (PaymentDeclined)", // the context's objects are listed too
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
				// Info with no hint: a partial document is a patch, and the
				// message says how to remove it if that was meant.
				assert.Equal(t, contract.SeverityInfo, pr.Severity)
				assert.Empty(t, pr.Hint)
				assert.Contains(t, pr.Message, "apply keeps it (list it in the document, or remove it with domainforge ")
				if !strings.Contains(pr.Location, "->") {
					assert.Contains(t, pr.Message, "df://com.example.checkout/")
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
	order := findObject(p, "Ordering", "Order")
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
	assert.Equal(t, "ref Client", findObject(p, "Ordering", "Order").Fields[1].Type, "Order.customer follows the rename")
	assert.Empty(t, res.Created)
	assert.Equal(t, []string{"object Ordering.Client", "field Ordering.Client.fullName"}, res.Updated)
	assert.False(t, HasErrors(validateNoCEL(p)))
}

func TestApply_FragmentOfAnotherElement(t *testing.T) {
	p, _ := loadExample(t)
	paymentID := findObject(p, "Payments", "Payment").ID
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
		{"no name", "contexts: [{description: x}]", "model.bad_name document:1"},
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
		"apply.not_in_document contexts/ordering/objects/order-cancelled.yaml:1 (OrderCancelled)",
		"apply.not_in_document contexts/ordering/objects/order-delivered.yaml:1 (OrderDelivered)",
		"apply.not_in_document contexts/ordering/objects/order-line.yaml:1 (OrderLine)",
		"apply.not_in_document contexts/ordering/objects/order-placed.yaml:1 (OrderPlaced)",
		"apply.not_in_document contexts/ordering/objects/order-refunded.yaml:1 (OrderRefunded)",
		"apply.not_in_document contexts/ordering/objects/order-shipped.yaml:1 (OrderShipped)",
		"apply.not_in_document contexts/ordering/objects/payment-received.yaml:1 (PaymentReceived)",
	}, codesAt(res.Problems))
	assert.Empty(t, res.Updated)
	require.NoError(t, AssignIDs(p, nil))
	ch, err := Plan(p, modeltest.NewMemFS(tree))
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
	order := findObject(p, "Ordering", "Order")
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
			findObject(p, "Ordering", "OrderLine").Refs = nil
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
			assert.Equal(t, "ref Client", objectNamed(ordering, "Order").Fields[1].Type)
			assert.Equal(t, "ref Ordering.Order", objectNamed(billing, "Payment").Fields[1].Type)
			probs := validateNoCEL(p)
			assert.False(t, HasErrors(probs), "%v", codesAt(probs))
			assert.NotContains(t, codesAt(probs), "meta.stale_name contexts/payments/context.yaml:1 (Billing)", "the apply's own renames are not stale (S6)")
			for _, pr := range probs {
				assert.NotEqual(t, CodeStaleName, pr.Code, "%+v", pr)
			}

			fsys := modeltest.NewMemFS(tree)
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
	probs := validateNoCEL(p)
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
	findObject(p, "Ordering", "Order").Refs = nil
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

// billionLaughs is a small document whose collection aliases would expand
// to 300 contexts x 300 objects x 300 fields.
func billionLaughs() string {
	var b strings.Builder
	b.WriteString("contexts:\n  - name: C0\n    objects: &objs\n      - name: O0\n        fields: &fields\n")
	for i := range 300 {
		fmt.Fprintf(&b, "          - {name: f%d, type: string}\n", i)
	}
	for i := 1; i < 300; i++ {
		fmt.Fprintf(&b, "      - {name: O%d, fields: *fields}\n", i)
	}
	for i := 1; i < 300; i++ {
		fmt.Fprintf(&b, "  - {name: C%d, objects: *objs}\n", i)
	}
	return b.String()
}

// N1: aliases of lists and mappings are refused before anything expands
// them, in apply documents and project files alike; scalar aliases work.
func TestAliasesOfCollectionsAreRefused(t *testing.T) {
	doc := billionLaughs()
	require.Less(t, len(doc), 40_000)
	// Expanded, the aliases would be 27 million fields: refused first,
	// parsing allocates a bounded amount.
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	_, err := ParseDocument([]byte(doc))
	runtime.ReadMemStats(&after)
	assert.Less(t, after.TotalAlloc-before.TotalAlloc, uint64(64<<20), "allocated")
	ps := contract.ProblemsOf(err)
	require.NotEmpty(t, ps)
	assert.Equal(t, CodeParseError, ps[0].Code)
	assert.Contains(t, ps[0].Message, "only plain values may be aliased")

	_, tree := loadExample(t)
	tree["contexts/ordering/objects/money.yaml"] = "name: Money\nkind: value_object\nfields:\n  - &f {name: amount, type: decimal}\n  - *f\n"
	_, err = Load(modeltest.NewMemFS(tree))
	assert.Equal(t, []string{"model.parse_error contexts/ordering/objects/money.yaml:5"}, codesAt(contract.ProblemsOf(err)))
}

// N3: a YAML flow mapping that starts with '{' is not JSON, and is read
// as YAML.
func TestParseDocument_YAMLFlowMapping(t *testing.T) {
	doc, err := ParseDocument([]byte("{contexts: [{name: Ordering, description: x}]}"))
	require.NoError(t, err)
	assert.Equal(t, "Ordering", doc.Contexts[0].Name)
}

// N4: a project that has an identity and content keeps it.
func TestApply_KeepsAnExistingProjectIdentity(t *testing.T) {
	p, _ := loadExample(t)
	id := p.ID
	res := applyDoc(t, p, "meta: {uri: 'df://x#01M7N59SS6AAAAAAAAAAAAAAAA'}\n")
	assert.Equal(t, id, p.ID)
	assert.Equal(t, []string{"apply.id_in_use document (project)"}, codesAt(res.Problems))
}

// metaOf is an element's meta line for a document.
func metaOf(uri string) string { return "meta: {uri: '" + uri + "'}" }

// N2: swaps and chains, in any order, for every kind; then re-applying the
// same document is a no-op.
func TestApply_SwapsAndChains(t *testing.T) {
	p0, _ := loadExample(t)
	ord, pay := p0.Contexts[0], p0.Contexts[1]
	cust, money, order := ord.Objects[0], ord.Objects[1], objectNamed(ord, "Order")
	terms := p0.Glossary
	obj := func(name, uri string) string { return "      - {name: " + name + ", " + metaOf(uri) + "}\n" }
	cases := []struct {
		name  string
		doc   string
		check func(t *testing.T, p *Project)
	}{
		{"object swap", "contexts:\n  - name: Ordering\n    objects:\n" + obj("Money", cust.URI) + obj("Customer", money.URI),
			func(t *testing.T, p *Project) {
				c := p.Contexts[0]
				assert.Equal(t, cust.ID, objectNamed(c, "Money").ID)
				assert.Equal(t, money.ID, objectNamed(c, "Customer").ID)
				assert.Equal(t, "ref Money", objectNamed(c, "Order").Fields[1].Type, "Order.customer still points at the same element")
			}},
		{"context swap", "contexts:\n  - {name: Payments, " + metaOf(ord.URI) + "}\n  - {name: Ordering, " + metaOf(pay.URI) + "}\n",
			func(t *testing.T, p *Project) {
				for _, c := range p.Contexts {
					if c.ID == ord.ID {
						assert.Equal(t, "Payments", c.Name)
						assert.Equal(t, "Ordering", c.Relations[0].To)
					}
				}
			}},
		{"chain, first link first", "contexts:\n  - name: Ordering\n    objects:\n" + obj("Money", cust.URI) + obj("Amount", money.URI),
			func(t *testing.T, p *Project) {
				assert.Equal(t, cust.ID, objectNamed(p.Contexts[0], "Money").ID)
				assert.Equal(t, money.ID, objectNamed(p.Contexts[0], "Amount").ID)
			}},
		{"chain, last link first", "contexts:\n  - name: Ordering\n    objects:\n" + obj("Amount", money.URI) + obj("Money", cust.URI),
			func(t *testing.T, p *Project) {
				assert.Equal(t, cust.ID, objectNamed(p.Contexts[0], "Money").ID)
				assert.Equal(t, money.ID, objectNamed(p.Contexts[0], "Amount").ID)
			}},
		{"field swap", "contexts:\n  - name: Ordering\n    objects:\n      - name: Order\n        fields:\n" +
			"          - {name: total, " + metaOf(order.Fields[0].URI) + "}\n          - {name: id, " + metaOf(order.Fields[3].URI) + "}\n",
			func(t *testing.T, p *Project) {
				o := objectNamed(p.Contexts[0], "Order")
				assert.Equal(t, "total", o.Fields[0].Name)
				assert.Equal(t, "id", o.Fields[3].Name)
			}},
		{"term swap", "glossary:\n  - {name: Customer, " + metaOf(terms[0].URI) + "}\n  - {name: Order, " + metaOf(terms[1].URI) + "}\n",
			func(t *testing.T, p *Project) {
				assert.Equal(t, terms[0].ID, p.Glossary[0].ID)
				assert.Equal(t, "Customer", p.Glossary[0].Name)
			}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p, tree := loadExample(t)
			applyDoc(t, p, tc.doc)
			tc.check(t, p)
			assert.False(t, BlocksWrite(validateNoCEL(p)))
			fsys := modeltest.NewMemFS(tree)
			_, err := Save(p, fsys, testIDs())
			require.NoError(t, err)
			again, err := Load(fsys)
			require.NoError(t, err)
			res := applyDoc(t, again, tc.doc)
			assert.Empty(t, res.Updated)
			ch, err := Save(again, fsys, testIDs())
			require.NoError(t, err)
			assert.True(t, ch.Empty(), "%v", ops(ch))
		})
	}
}

func TestApply_RenameToATakenNameIsRefused(t *testing.T) {
	p, _ := loadExample(t)
	doc, err := ParseDocument([]byte("contexts:\n  - name: Ordering\n    objects:\n      - {name: Money, " + metaOf(p.Contexts[0].Objects[0].URI) + "}\n"))
	require.NoError(t, err)
	_, err = ApplyDocument(p, doc)
	assert.Equal(t, CodeDuplicateName, contract.ProblemsOf(err)[0].Code)
}

// A type that does not parse is structural: it blocks a write.
func TestValidate_InvalidTypeIsStructural(t *testing.T) {
	p, _ := loadExample(t)
	findObject(p, "Ordering", "Order").Fields[0].Type = "list<"
	probs := validateNoCEL(p)
	assert.Contains(t, codesAt(probs), "model.bad_type contexts/ordering/objects/order.yaml:7 (Order.id)")
	assert.True(t, BlocksWrite(probs))
}

func TestQuoteArg(t *testing.T) {
	for in, want := range map[string]string{
		"Checkout": "Checkout", "Ordering.Order": "Ordering.Order", "R-001": "R-001",
		"": "''", "My Shop": "'My Shop'", "it's": `'it'\''s'`, "a#b": "'a#b'",
	} {
		assert.Equal(t, want, QuoteArg(in), "%q", in)
	}
}

// A hand-written relation with an empty target, left out of a whole
// document: apply's hint quotes the empty argument, so the command it
// shows has the argument count it needs.
func TestApply_NotInDocumentHintQuotesAnEmptyName(t *testing.T) {
	p, _ := loadExample(t)
	doc := Export(p)
	p.Contexts[0].Relations = append(p.Contexts[0].Relations, &Relation{To: "", Kind: "partnership"})
	res, err := ApplyDocument(p, doc)
	require.NoError(t, err)
	var msgs []string
	for _, pr := range res.Problems {
		if pr.Code == CodeNotInDocument && strings.Contains(pr.Message, "relation") {
			msgs = append(msgs, pr.Message)
		}
	}
	require.Len(t, msgs, 1)
	assert.Contains(t, msgs[0], "remove it with domainforge context unrelate "+p.Contexts[0].Name+" '')")
}
