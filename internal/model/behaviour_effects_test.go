package model

import (
	"maps"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/model/modeltest"
)

// Effects and with: values threaded through the model: files, clones,
// apply documents, renames, readers and the checks that need no engine.

const orderObjectFile = "contexts/ordering/objects/order.yaml"

// withEffects is the checkout example with effects on Placed -> Paid
// (keys written out of order) and an instance that starts with values.
func withEffects(t *testing.T) (*Project, *modeltest.MemFS) {
	t.Helper()
	_, tree := loadExample(t)
	src := tree[orderObjectFile]
	src = strings.Replace(src, "        guard: event.amount == total\n", "        guard: event.amount == total\n        effects:\n          total: event.amount\n          placedAt: placedAt\n", 1)
	tree[orderObjectFile] = src
	flow := modeltest.PlaceOrderG2
	flow = strings.Replace(flow, "steps:\n", "instances:\n  - name: second\n    aggregate: Order\n    start: Placed\n    with: {total: {currency: EUR, amount: 5}, lines: []}\nsteps:\n", 1)
	tree[placeOrderFile] = flow
	fsys := modeltest.NewMemFS(tree)
	p, err := Load(fsys)
	require.NoError(t, err)
	return p, fsys
}

func paidTransition(p *Project) *Transition {
	return TransitionKeyed(findObject(p, "Ordering", "Order").Machines[0], "Placed:PaymentReceived:Paid")
}

func TestEffects_LoadSaveRoundTrip(t *testing.T) {
	p, fsys := withEffects(t)
	tr := paidTransition(p)
	assert.Equal(t, map[string]string{"total": "event.amount", "placedAt": "placedAt"}, tr.Effects)
	assert.Equal(t, []string{"placedAt", "total"}, tr.EffectFields())
	in := p.Contexts[0].Flows[0].Instances[0]
	assert.Equal(t, map[string]any{"total": map[string]any{"currency": "EUR", "amount": int64(5)}, "lines": []any{}}, in.With)

	_, err := Save(p, fsys, testIDs())
	require.NoError(t, err)
	assert.Contains(t, string(fsys.Files[orderObjectFile]), "        guard: event.amount == total\n        effects:\n          placedAt: placedAt\n          total: event.amount\n",
		"keys are written sorted")
	assert.Contains(t, string(fsys.Files[placeOrderFile]), "    start: Placed\n    with:\n      lines: []\n      total: {amount: 5, currency: EUR}\n")
	ch, err := Plan(p, fsys)
	require.NoError(t, err)
	assert.True(t, ch.Empty(), "a second save changes nothing: %v", ops(ch))

	// A clone is deep.
	c := Clone(p)
	paidTransition(c).Effects["total"] = "x"
	c.Contexts[0].Flows[0].Instances[0].With["lines"] = "x"
	assert.Equal(t, "event.amount", tr.Effects["total"])
	assert.Equal(t, []any{}, in.With["lines"])
}

func TestEffects_ExportApplyRoundTrips(t *testing.T) {
	p, _ := withEffects(t)
	data, err := EncodeDocument(Export(p))
	require.NoError(t, err)
	text := string(data)
	assert.Contains(t, text, "effects:")
	assert.Contains(t, text, "with:")

	// Into the same project: a no-op; into an empty one: the same values.
	res := applyDoc(t, Clone(p), text)
	assert.Empty(t, res.Updated)
	assert.Empty(t, res.Created)
	empty := &Project{Name: p.Name, Namespace: p.Namespace, ID: p.ID, SchemaorgVersion: p.SchemaorgVersion}
	applyDoc(t, empty, text)
	assert.Equal(t, paidTransition(p).Effects, paidTransition(empty).Effects)
	assert.Equal(t, p.Contexts[0].Flows[0].Instances, empty.Contexts[0].Flows[0].Instances)

	doc := func(effects string) string {
		return "contexts:\n  - name: Ordering\n    objects:\n      - name: Order\n        machines:\n          - name: lifecycle\n            transitions:\n" +
			"              - {from: Placed, to: Paid, event: PaymentReceived" + effects + "}\n"
	}
	// Absent and null keep; a present mapping replaces; a null value inside
	// is a key left out; {} clears.
	q := Clone(p)
	applyDoc(t, q, doc(""))
	applyDoc(t, q, doc(", effects: ~"))
	assert.Len(t, paidTransition(q).Effects, 2)
	res = applyDoc(t, q, doc(", effects: {total: event.amount, placedAt: null}"))
	assert.Equal(t, map[string]string{"total": "event.amount"}, paidTransition(q).Effects)
	assert.NotEmpty(t, res.Updated, "the transition changed")
	applyDoc(t, q, doc(", effects: {}"))
	assert.Nil(t, paidTransition(q).Effects)

	// An instance written without with has none (the list replaces);
	// a null value is a key left out.
	applyDoc(t, q, "contexts:\n  - name: Ordering\n    flows:\n      - name: PlaceOrder\n        instances:\n          - {name: second, aggregate: Order, with: {lines: [], total: null}}\n")
	assert.Equal(t, map[string]any{"lines": []any{}}, q.Contexts[0].Flows[0].Instances[0].With)
	applyDoc(t, q, "contexts:\n  - name: Ordering\n    flows:\n      - name: PlaceOrder\n        instances:\n          - {name: second, aggregate: Order}\n")
	assert.Nil(t, q.Contexts[0].Flows[0].Instances[0].With)
}

func TestEffects_RenamesFollowKeys(t *testing.T) {
	p, fsys := withEffects(t)
	order := findObject(p, "Ordering", "Order")
	require.NoError(t, RenameField(p, order, FieldNamed(order, "total"), "amountDue"))
	assert.Equal(t, map[string]string{"amountDue": "event.amount", "placedAt": "placedAt"}, paidTransition(p).Effects,
		"the key follows; expressions are text and stay")
	assert.Contains(t, p.Contexts[0].Flows[0].Instances[0].With, "amountDue")
	assert.NotContains(t, p.Contexts[0].Flows[0].Instances[0].With, "total")
	_, err := Save(p, fsys, testIDs())
	require.NoError(t, err)
	assert.Contains(t, string(fsys.Files[placeOrderFile]), "amountDue: {amount: 5, currency: EUR}")

	// Readers: the transition setting a field, and the one reading it.
	p, _ = withEffects(t)
	order = findObject(p, "Ordering", "Order")
	var got []string
	for _, r := range ExpressionReaders(p, order, "placedAt") {
		if r.Transition != nil {
			got = append(got, r.Transition.Key())
		}
	}
	assert.Equal(t, []string{"Placed:PaymentReceived:Paid"}, got)
	assert.Len(t, WithUsers(p, order, "total"), 1)
	assert.Empty(t, WithUsers(p, order, "customer"))
}

func TestEffects_ValidateWithoutAnEngine(t *testing.T) {
	codesOf := func(p *Project) []string {
		var out []string
		for _, pr := range Validate(t.Context(), p, Options{}) {
			if strings.HasPrefix(pr.Code, "machine.effect") || strings.HasPrefix(pr.Code, "flow.with") {
				out = append(out, pr.Code+" "+pr.Field)
			}
		}
		return out
	}
	p, _ := withEffects(t)
	assert.Empty(t, codesOf(p))
	tr := paidTransition(p)
	tr.Effects["status"], tr.Effects["id"], tr.Effects["nope"] = "'x'", "'x'", "1"
	in := p.Contexts[0].Flows[0].Instances[0]
	in.With["status"], in.With["nope"], in.With["customer"] = "placed", 1, 7
	assert.ElementsMatch(t, []string{
		"machine.effect_identity effects/id", "machine.effect_unknown_field effects/nope", "machine.effect_status effects/status",
		"flow.with_status instances/0/with/status", "flow.with_unknown_field instances/0/with/nope", "flow.with_value instances/0/with/customer",
	}, codesOf(p))

	// Without an engine a with: value is checked as an instance's field
	// is, less its constraints (internal/expr's TestWith_AgreesWithCheckInstance
	// has them): a whole line breaking quantity's min is not refused here,
	// a line without its sku is (a given value is whole).
	p, _ = withEffects(t)
	FieldNamed(findObject(p, "Ordering", "OrderLine"), "quantity").Min = new(float64)
	in = p.Contexts[0].Flows[0].Instances[0]
	line := func(m map[string]any) []any {
		l := map[string]any{"id": "00000000-0000-4000-8000-0000000000a1", "sku": "S", "quantity": -1, "price": map[string]any{"amount": 1, "currency": "EUR"}}
		maps.Copy(l, m)
		maps.DeleteFunc(l, func(_ string, v any) bool { return v == "-" })
		return []any{l}
	}
	in.With["lines"] = line(nil)
	assert.Empty(t, codesOf(p), "constraints are not evaluated without an engine")
	in.With["lines"] = line(map[string]any{"sku": nil})
	assert.Equal(t, []string{"flow.with_value instances/0/with/lines"}, codesOf(p), "null is no value at any level")
	in.With["lines"] = line(map[string]any{"sku": "-"}) // left out
	assert.Equal(t, []string{"flow.with_value instances/0/with/lines"}, codesOf(p), "a nested value is whole")
	in.With["lines"] = line(nil)
	order := findObject(p, "Ordering", "Order")
	order.Fields = append(order.Fields, &Field{Name: "tries", Type: "integer", Max: ptrF(3)}, &Field{Name: "code", Type: "string", Enum: []string{"a"}})
	in.With["tries"], in.With["code"] = 4, "b"
	assert.Equal(t, []string{"flow.with_value instances/0/with/code"}, codesOf(p), "an enum is checked natively, a max is not")
	in.With["tries"], in.With["code"] = nil, "a"
	assert.Equal(t, []string{"flow.with_value instances/0/with/tries"}, codesOf(p), "null is no value")
}

func ptrF(v float64) *float64 { return &v }

// An effect can err (and so block the event), so a transition with
// effects settles nothing for flow.failure_unreachable, as a guard does.
func TestEffects_UnsettleFailureUnreachable(t *testing.T) {
	p, _ := loadExampleG2(t)
	unguarded(p)
	require.Equal(t, []string{"PlaceOrder/PlaceOrder", "PlaceOrder/CapturePayment"}, unreachableAt(p))
	findObject(p, "Ordering", "Order").Machines[0].Transitions[0].Effects = map[string]string{"placedAt": "placedAt"}
	assert.Equal(t, []string{"PlaceOrder/CapturePayment"}, unreachableAt(p))
}

// Renaming a field onto the name of a hand-written effect or with: key
// that names no field would drop one of the two: refused.
func TestEffects_RenameOntoADanglingKeyIsRefused(t *testing.T) {
	p, _ := withEffects(t)
	order := findObject(p, "Ordering", "Order")
	paidTransition(p).Effects["due"] = "total"
	assert.Error(t, RenameField(p, order, FieldNamed(order, "total"), "due"))
	assert.Equal(t, "event.amount", paidTransition(p).Effects["total"], "nothing renamed")
	delete(paidTransition(p).Effects, "due")
	p.Contexts[0].Flows[0].Instances[0].With["due"] = 1
	assert.Error(t, RenameField(p, order, FieldNamed(order, "total"), "due"))
}

// Effect keys must be field names: anything else is structural
// (model.invalid, so a write refuses it), and a validate hint never builds
// a command from one. A null value in a file is a key left out.
func TestEffects_KeysAreIdentifiers(t *testing.T) {
	for _, key := range []string{"a=b", "a b", "", "a.b", "a\nb"} {
		p, _ := withEffects(t)
		paidTransition(p).Effects[key] = "1"
		probs := Validate(t.Context(), p, Options{})
		assert.True(t, BlocksWrite(probs), "%q", key)
		for _, pr := range probs {
			assert.NotContains(t, pr.Hint, "--effect '"+key, "%q", key)
		}
	}
	_, tree := loadExample(t)
	tree[orderObjectFile] = strings.Replace(tree[orderObjectFile], "        guard: event.amount == total\n",
		"        guard: event.amount == total\n        effects:\n          total: event.amount\n          placedAt: null\n", 1)
	p, err := Load(modeltest.NewMemFS(tree))
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"total": "event.amount"}, paidTransition(p).Effects)
}

// A with: value's nested keys the model does not declare warn, as a rule
// case's do.
func TestWith_UnknownNestedKeys(t *testing.T) {
	p, _ := withEffects(t)
	p.Contexts[0].Flows[0].Instances[0].With["total"] = map[string]any{"amount": 5, "currency": "EUR", "amout": 1}
	var got []string
	for _, pr := range Validate(t.Context(), p, Options{}) {
		if pr.Code == CodeUnknownPayloadKey {
			got = append(got, pr.Message+" "+pr.Field)
		}
	}
	require.Len(t, got, 1)
	assert.Contains(t, got[0], "total.amout")
	assert.Contains(t, got[0], "instances/0/with/total")
}
