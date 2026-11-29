package model

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/decimal/decimaltest"
	"github.com/SandwichLabs/domainforge/internal/model/modeltest"
)

// behaviourProject is the checkout example, which has an Order lifecycle,
// rules with cases, a field constraint and a flow, loaded from memory.
func behaviourProject(t *testing.T) (*Project, *modeltest.MemFS) {
	t.Helper()
	_, tree := loadExample(t)
	fsys := modeltest.NewMemFS(tree)
	p, err := Load(fsys)
	require.NoError(t, err)
	return p, fsys
}

func TestBehaviour_SavesAndLoadsBack(t *testing.T) {
	p, fsys := behaviourProject(t)
	order := findObject(p, "Ordering", "Order")
	require.Len(t, order.Machines, 1)
	m := order.Machines[0]
	assert.Equal(t, "status", m.Field)
	assert.Len(t, m.States, 7)
	assert.Len(t, m.Transitions, 8)
	for _, s := range m.States {
		assert.True(t, IsULID(s.ID), s.Name)
	}
	assert.Equal(t, "event.amount == total", m.Transitions[1].Guard)
	require.Len(t, order.Rules, 2)
	assert.True(t, IsULID(order.Rules[0].UID))
	assert.Equal(t, map[string]any{"amount": int64(25), "currency": "EUR"}, order.Rules[0].Tests[0].Payload["total"])
	assert.Equal(t, decimaltest.MustParse("10.5"), dig(t, order.Rules[0].Tests[1].Payload, "lines", 0, "price", "amount"))
	assert.Equal(t, int64(2), dig(t, order.Rules[0].Tests[0].Payload, "lines", 0, "quantity"))
	q := findObject(p, "Ordering", "OrderLine").Fields[2]
	require.NotNil(t, q.Min)
	assert.Equal(t, 1.0, *q.Min)
	assert.Equal(t, 99.0, *q.Max)
	require.Len(t, p.Contexts[0].Flows, 1)
	f := p.Contexts[0].Flows[0]
	assert.Equal(t, "contexts/ordering/flows/place-order.yaml", f.Pos.File)
	assert.Equal(t, []string{"payment", "order"}, f.Steps[1].Instances)
	assert.Equal(t, "Payments.PaymentDeclined", f.Steps[1].Failures[0].Event)
	assert.Equal(t, []string{"order", "payment"}, f.Steps[1].Failures[0].Instances)
	assert.Equal(t, "Payments.PaymentDeclined", m.Transitions[7].Event)
	pay := findObject(p, "Payments", "Payment")
	require.Len(t, pay.Machines, 1)
	assert.Equal(t, "event.amount == amount", pay.Machines[0].Transitions[0].Guard)
	assert.Equal(t, "Ordering.PaymentReceived", pay.Machines[0].Transitions[0].Event)
	assert.Equal(t, "size(lines) > 0", m.Transitions[0].Guard)

	orderFile := string(fsys.Files["contexts/ordering/objects/order.yaml"])
	for _, want := range []string{
		"machines:\n  - name: lifecycle\n    field: status\n",
		"      - from: Placed\n        to: Paid\n        event: PaymentReceived\n        command: pay\n        guard: event.amount == total\n",
		"  machines:\n    lifecycle:\n      uri: df://com.example.checkout/ordering/Order/machine:lifecycle#",
		"        Draft: df://com.example.checkout/ordering/Order/machine:lifecycle/Draft#",
		"        Draft:OrderPlaced:Placed: df://com.example.checkout/ordering/Order/machine:lifecycle/Draft:OrderPlaced:Placed#",
		"  rules:\n    R-001: df://com.example.checkout/ordering/Order/rule:R-001#",
		"    PaymentReceived: df://com.example.checkout/ordering/PaymentReceived#",
		"          lines:\n            - price: {amount: 10, currency: EUR}\n              quantity: 2\n",
		"          total: {amount: 25, currency: EUR}\n",
	} {
		assert.Contains(t, orderFile, want)
	}
	flowFile := string(fsys.Files["contexts/ordering/flows/place-order.yaml"])
	assert.Contains(t, flowFile, "  uri: df://com.example.checkout/ordering/flow:PlaceOrder#")
	assert.Contains(t, flowFile, "    CapturePayment: df://com.example.checkout/ordering/flow:PlaceOrder/CapturePayment#")
	assert.Contains(t, flowFile, "    Payments.Payment: df://com.example.checkout/payments/Payment#")
	assert.Contains(t, string(fsys.Files["contexts/ordering/objects/order-line.yaml"]), "    min: 1\n    max: 99\n")

	// A second save writes nothing.
	ch, err := Save(p, fsys, testIDs())
	require.NoError(t, err)
	assert.True(t, ch.Empty(), "%v", ops(ch))
}

func TestBehaviour_ExportApplyRoundTrips(t *testing.T) {
	p, _ := behaviourProject(t)
	for _, asJSON := range []bool{false, true} {
		var src []byte
		var err error
		if asJSON {
			src, err = json.Marshal(Export(p))
		} else {
			src, err = EncodeDocument(Export(p))
		}
		require.NoError(t, err)
		q := Clone(p)
		res := applyDoc(t, q, string(src))
		assert.Empty(t, res.Created, "json=%v", asJSON)
		assert.Empty(t, res.Updated, "json=%v", asJSON)
		assert.Empty(t, res.Problems, "json=%v", asJSON)
		assert.True(t, sameJSON(p, q), "json=%v", asJSON)
	}
	// Into an empty project, the identities come along.
	empty := &Project{Name: "Checkout", Namespace: "com.example.checkout"}
	src, err := EncodeDocument(Export(p))
	require.NoError(t, err)
	applyDoc(t, empty, string(src))
	m := findObject(empty, "Ordering", "Order").Machines[0]
	assert.Equal(t, findObject(p, "Ordering", "Order").Machines[0].Transitions[3].ID, m.Transitions[3].ID)
	assert.Equal(t, p.Contexts[0].Flows[0].Steps[1].ID, empty.Contexts[0].Flows[0].Steps[1].ID)
}

func TestBehaviour_ApplyMatchesAndWarns(t *testing.T) {
	p, _ := behaviourProject(t)
	order := findObject(p, "Ordering", "Order")
	draft := order.Machines[0].States[0]
	require.Equal(t, "Draft", draft.Name)
	// Rename a state by fragment; transitions follow, and the document may
	// still write the old name.
	doc := `contexts:
  - name: Ordering
    objects:
      - name: Order
        machines:
          - name: lifecycle
            states:
              - {name: Open, meta: {uri: '` + draft.URI + `'}}
            transitions:
              - {from: Draft, to: Placed, event: OrderPlaced, description: Checkout}
`
	res := applyDoc(t, p, doc)
	order = findObject(p, "Ordering", "Order") // apply works on a copy
	assert.Equal(t, "Open", order.Machines[0].States[0].Name)
	tr := order.Machines[0].Transitions[0]
	assert.Equal(t, "Open:OrderPlaced:Placed", tr.Key())
	assert.Equal(t, "Checkout", tr.Description)
	assert.Contains(t, res.Updated, "state Ordering.Order#lifecycle/Open")
	assert.Contains(t, res.Updated, "transition Ordering.Order#lifecycle/Open:OrderPlaced:Placed")
	// The machine lists states and transitions, so the others are flagged.
	var flagged []string
	for _, pr := range res.Problems {
		if pr.Code == CodeNotInDocument {
			flagged = append(flagged, pr.Message[:strings.Index(pr.Message, " (")])
		}
	}
	assert.Contains(t, flagged, "state Ordering.Order#lifecycle/Placed")
	assert.Contains(t, flagged, "transition Ordering.Order#lifecycle/Placed:PaymentReceived:Paid")
	assert.NotContains(t, flagged, "rule R-001", "the object did not list rules")
	assert.Len(t, order.Machines[0].States, 7, "apply never deletes")

	// A partial rule keeps what it leaves out; tests are replaced whole.
	res = applyDoc(t, p, `contexts:
  - name: Ordering
    objects:
      - name: Order
        rules:
          - {id: R-001, severity: warning, tests: []}
          - {id: R-003, message: An order has at least one line., expression: size(lines) > 0}
`)
	order = findObject(p, "Ordering", "Order")
	r := order.Rules[0]
	assert.Equal(t, "warning", r.Severity)
	assert.NotEmpty(t, r.Expression)
	assert.Empty(t, r.Tests)
	assert.Equal(t, []string{"rule R-003"}, res.Created)
}

func TestBehaviour_RenamesFollow(t *testing.T) {
	p, _ := behaviourProject(t)
	order := findObject(p, "Ordering", "Order")
	m := order.Machines[0]
	flow := p.Contexts[0].Flows[0]

	// Renaming an event rewrites transitions and flow steps.
	require.NoError(t, RenameObject(p, findObject(p, "Ordering", "OrderPlaced"), "OrderSubmitted"))
	assert.Equal(t, "OrderSubmitted", m.Transitions[0].Event)
	assert.Equal(t, "OrderSubmitted", flow.Steps[0].Event)

	// Renaming a context rewrites qualified references from flows.
	require.NoError(t, RenameContext(p, p.Contexts[1], "Billing"))
	assert.Equal(t, "Billing.Payment", flow.Instances[1].Aggregate)

	// Moving an event to another context qualifies the names that follow it.
	require.NoError(t, MoveObject(p, findObject(p, "Ordering", "OrderCancelled"), p.Contexts[1], "OrderCancelled"))
	assert.Equal(t, "Billing.OrderCancelled", m.Transitions[4].Event)
	assert.Equal(t, "Billing.OrderCancelled", m.Transitions[5].Event)
	assert.Equal(t, "Billing.PaymentDeclined", flow.Steps[1].Failures[0].Event, "the context rename rewrote it")

	// Renaming a state rewrites its machine's transitions.
	require.NoError(t, RenameState(p, order, m, m.States[1], "Submitted"))
	assert.Equal(t, "Draft:OrderSubmitted:Submitted", m.Transitions[0].Key())
	assert.Equal(t, "Submitted", m.Transitions[1].From)
	err := RenameState(p, order, m, m.States[1], "Paid")
	assert.Equal(t, CodeDuplicateName, problemCode(t, err))

	// Renaming the status field rebinds the machine.
	require.NoError(t, RenameField(p, order, FieldNamed(order, "status"), "state"))
	assert.Equal(t, "state", m.Field)

	require.NoError(t, RenameFlow(p, flow, "Checkout"))
	require.NoError(t, RenameStep(p, flow, flow.Steps[0], "SubmitOrder"))
	assert.Equal(t, CodeInvalidName, problemCode(t, RenameStep(p, flow, flow.Steps[0], "submit order")))

	probs := validateNoCEL(p)
	for _, pr := range probs {
		assert.NotEqual(t, contract.SeverityError, pr.Severity, "%+v", pr)
	}
}

func TestBehaviour_SavesRenamesAndMoves(t *testing.T) {
	p, fsys := behaviourProject(t)
	require.NoError(t, RenameFlow(p, p.Contexts[0].Flows[0], "Checkout"))
	ch, err := Save(p, fsys, testIDs())
	require.NoError(t, err)
	assert.Equal(t, []string{"move contexts/ordering/flows/checkout.yaml <- contexts/ordering/flows/place-order.yaml"}, ops(ch))
	q, err := Load(fsys)
	require.NoError(t, err)
	assert.Equal(t, p.Contexts[0].Flows[0].ID, q.Contexts[0].Flows[0].ID)
}

func TestBehaviour_RemovalLeavesReferences(t *testing.T) {
	p, _ := behaviourProject(t)
	ev := findObject(p, "Ordering", "OrderCancelled")
	refs := ReferencesTo(p, ev)
	var from []string
	for _, r := range refs {
		from = append(from, r.From)
	}
	assert.Equal(t, []string{
		"transition Ordering.Order#lifecycle/Draft:OrderCancelled:Cancelled",
		"transition Ordering.Order#lifecycle/Placed:OrderCancelled:Cancelled",
	}, from)
	require.NoError(t, RemoveObject(p, ev))
	order := findObject(p, "Ordering", "Order")
	assert.Equal(t, "OrderCancelled", order.Machines[0].Transitions[4].Event)
	probs := validateNoCEL(p)
	assert.Contains(t, codesAt(probs), CodeUnknownEvent+" contexts/ordering/objects/order.yaml:67 (Order#lifecycle/Draft:OrderCancelled:Cancelled)")

	// A requirement's removal unlinks its rules and flows too.
	_, err := RemoveRequirement(p, RequirementWithID(p, "REQ-001"))
	require.NoError(t, err)
	assert.Empty(t, order.Rules[0].Requirements)
	assert.Equal(t, []string{"REQ-002"}, p.Contexts[0].Flows[0].Requirements)

	m := order.Machines[0]
	require.NoError(t, RemoveState(m, m.States[0]))
	assert.Contains(t, codesAt(validateNoCEL(p)), CodeNoInitial+" contexts/ordering/objects/order.yaml:30 (Order#lifecycle)")
}

// Each case breaks the behaviour in one way and expects one new problem.
func TestBehaviour_Validate(t *testing.T) {
	order := func(p *Project) *Object { return findObject(p, "Ordering", "Order") }
	machine := func(p *Project) *Machine { return order(p).Machines[0] }
	cases := []struct {
		name     string
		mut      func(p *Project)
		code     string
		severity contract.Severity
		contains string
	}{
		{"two machines named alike", func(p *Project) {
			m := cloneMachine(machine(p))
			m.ID = ""
			for _, s := range m.States {
				s.ID = ""
			}
			for _, t := range m.Transitions {
				t.ID = ""
			}
			order(p).Machines = append(order(p).Machines, m)
		}, CodeDuplicateName, contract.SeverityError, "two machines named lifecycle"},
		{"state not an identifier", func(p *Project) {
			machine(p).States = append(machine(p).States, &State{Name: "On Hold", Terminal: true})
		},
			CodeInvalidName, contract.SeverityError, `"On Hold" is not an identifier`},
		{"two transitions with one key", func(p *Project) {
			machine(p).Transitions = append(machine(p).Transitions, &Transition{From: "Draft", To: "Placed", Event: "OrderPlaced"})
		}, CodeDuplicateName, contract.SeverityError, "two transitions from Draft to Placed on OrderPlaced"},
		{"rule IDs repeat in an object", func(p *Project) {
			order(p).Rules = append(order(p).Rules, &Rule{ID: "R-001", Expression: "size(lines) > 0"})
		}, CodeDuplicateName, contract.SeverityError, "Order has two rules with the ID R-001"},
		{"rule IDs repeat across objects", func(p *Project) {
			o := findObject(p, "Ordering", "OrderLine")
			o.Rules = append(o.Rules, &Rule{ID: "R-001", Expression: "quantity > 0"})
		}, CodeRuleDuplicateID, contract.SeverityError, "Ordering.Order and Ordering.OrderLine both have a rule R-001"},
		{"bad rule ID", func(p *Project) { order(p).Rules[0].ID = "R1" }, CodeInvalid, contract.SeverityError, `"R1" must have the form R-001`},
		{"bad severity", func(p *Project) { order(p).Rules[0].Severity = "fatal" }, CodeInvalid, contract.SeverityError, `severity "fatal"`},
		{"bad expectation", func(p *Project) { order(p).Rules[0].Tests[0].Expect = "ok" }, CodeInvalid, contract.SeverityError, "a case expects pass or fail"},
		{"two steps with one command", func(p *Project) {
			f := p.Contexts[0].Flows[0]
			f.Steps = append(f.Steps, &Step{Command: "PlaceOrder"})
		}, CodeDuplicateName, contract.SeverityError, "two steps with the command PlaceOrder"},
		{"no initial state", func(p *Project) { machine(p).States[0].Initial = false }, CodeNoInitial, contract.SeverityError, "has no initial state"},
		{"two initial states", func(p *Project) { machine(p).States[1].Initial = true }, CodeMultipleInitial, contract.SeverityError, "2 initial states (Draft, Placed)"},
		{"unknown state", func(p *Project) { machine(p).Transitions[2].To = "Sent" }, CodeUnknownState, contract.SeverityError, "the to state Sent"},
		{"unbound machine", func(p *Project) { machine(p).Field = "phase" }, CodeUnknownField, contract.SeverityError, "the field phase"},
		{"enum and states differ", func(p *Project) { FieldNamed(order(p), "status").Enum = []string{"draft", "placed"} },
			CodeStateMismatch, contract.SeverityWarning, "states not in its enum: Paid"},
		{"unknown event", func(p *Project) { machine(p).Transitions[2].Event = "OrderSent" }, CodeUnknownEvent, contract.SeverityError, "fired by OrderSent"},
		{"no event", func(p *Project) { machine(p).Transitions[2].Event = "" }, CodeUnknownEvent, contract.SeverityError, "has no event"},
		{"event is not an event", func(p *Project) { machine(p).Transitions[2].Event = "Customer" }, CodeNotAnEvent, contract.SeverityWarning, "an aggregate, not an event"},
		{"unreachable state", func(p *Project) {
			machine(p).States = append(machine(p).States, &State{Name: "Lost", Terminal: true})
			FieldNamed(order(p), "status").Enum = append(FieldNamed(order(p), "status").Enum, "lost")
		}, CodeUnreachableState, contract.SeverityWarning, "Lost cannot be reached"},
		{"dead end", func(p *Project) { machine(p).States[4].Terminal = false }, CodeDeadEnd, contract.SeverityWarning, "Delivered has no way out"},
		{"terminal with exits", func(p *Project) { machine(p).States[2].Terminal = true }, CodeTerminalExit, contract.SeverityWarning, "Paid is terminal but has 2 transitions"},
		{"overlapping guards", func(p *Project) {
			machine(p).Transitions = append(machine(p).Transitions, &Transition{From: "Placed", To: "Cancelled", Event: "PaymentReceived"})
		}, CodeOverlappingGuards, contract.SeverityWarning, "one has no guard"},
		{"identical guards", func(p *Project) {
			machine(p).Transitions = append(machine(p).Transitions, &Transition{From: "Placed", To: "Cancelled", Event: "PaymentReceived", Guard: " event.amount == total "})
		}, CodeOverlappingGuards, contract.SeverityWarning, "the same guard"},
		{"the same event spelt two ways", func(p *Project) {
			machine(p).Transitions = append(machine(p).Transitions, &Transition{From: "Draft", To: "Placed", Event: "Ordering.OrderPlaced"})
		}, CodeDuplicateName, contract.SeverityError, "has the transition Draft:Ordering.OrderPlaced:Placed twice (also as Draft:OrderPlaced:Placed)"},
		{"a state only loops to itself", func(p *Project) {
			m := machine(p)
			m.States = append(m.States, &State{Name: "OnHold"})
			m.Transitions = append(m.Transitions, &Transition{From: "Placed", To: "OnHold", Event: "OrderShipped"},
				&Transition{From: "OnHold", To: "OnHold", Event: "OrderShipped"})
		}, CodeDeadEnd, contract.SeverityWarning, "OnHold has no way out"},
		{"two states are one enum value", func(p *Project) {
			m := machine(p)
			m.States = append(m.States, &State{Name: "PLACED", Terminal: true})
			m.Transitions = append(m.Transitions, &Transition{From: "Draft", To: "PLACED", Event: "OrderShipped"})
		}, CodeStateMismatch, contract.SeverityWarning, "the states Placed and PLACED are the same value"},
		{"two machines on one field", func(p *Project) {
			order(p).Machines = append(order(p).Machines, &Machine{Name: "billing", Field: "status",
				States: []*State{{Name: "Draft", Initial: true, Terminal: true}}})
		}, CodeMachineSharedField, contract.SeverityWarning, "are both bound to Order.status"},
		{"a status field that is not text", func(p *Project) { machine(p).Field = "placedAt" },
			CodeMachineFieldType, contract.SeverityWarning, "which is a datetime"},
		{"a fractional bound on an integer", func(p *Project) { half := 1.5; findObject(p, "Ordering", "OrderLine").Fields[2].Min = &half },
			CodeBadConstraint, contract.SeverityError, "its bounds must be whole numbers"},
		{"machine on a value object", func(p *Project) {
			o := findObject(p, "Ordering", "Money")
			o.Machines = append(o.Machines, &Machine{Name: "m", Field: "currency", States: []*State{{Name: "A", Initial: true, Terminal: true}}})
		}, CodeMachineWrongKind, contract.SeverityWarning, "is a value_object"},
		{"min on text", func(p *Project) { one := 1.0; FieldNamed(order(p), "status").Min = &one }, CodeBadConstraint, contract.SeverityError, "min and max bound numbers"},
		{"min above max", func(p *Project) { big := 100.0; findObject(p, "Ordering", "OrderLine").Fields[2].Min = &big },
			CodeBadConstraint, contract.SeverityError, "min 100 is greater than max 99"},
		{"bad pattern", func(p *Project) { findObject(p, "Ordering", "OrderLine").Fields[1].Pattern = "[a-" }, CodeBadConstraint, contract.SeverityError, "not a regular expression"},
		{"unknown format", func(p *Project) { findObject(p, "Ordering", "OrderLine").Fields[1].Format = "sku" }, CodeBadConstraint, contract.SeverityWarning, "not a JSON Schema format"},
		{"length on a number", func(p *Project) { n := 2; findObject(p, "Ordering", "OrderLine").Fields[2].MaxLength = &n },
			CodeBadConstraint, contract.SeverityError, "bound text and lists"},
		{"empty enum value", func(p *Project) { FieldNamed(order(p), "status").Enum = []string{"Draft", ""} },
			CodeInvalid, contract.SeverityError, "has an empty enum value"},
		{"duplicate enum value", func(p *Project) { FieldNamed(order(p), "status").Enum = []string{"Draft", "Placed", "Draft"} },
			CodeInvalid, contract.SeverityError, `lists the enum value "Draft" twice`},
		{"enum duplicate by integer value", func(p *Project) { findObject(p, "Ordering", "OrderLine").Fields[2].Enum = []string{"7", "07"} },
			CodeInvalid, contract.SeverityError, `lists the enum value "07" twice (as "7")`},
		{"enum duplicate -0 and 0 on a number", func(p *Project) {
			f := findObject(p, "Ordering", "OrderLine").Fields[2]
			f.Type, f.Enum = "number", []string{"0", "-0"}
		}, CodeInvalid, contract.SeverityError, `lists the enum value "-0" twice (as "0")`},
		{"enum duplicate by decimal value", func(p *Project) {
			f := findObject(p, "Ordering", "OrderLine").Fields[2]
			f.Type, f.Enum = "decimal", []string{"1.0", "1.00"}
		}, CodeInvalid, contract.SeverityError, `lists the enum value "1.00" twice (as "1.0")`},
		{"flow names a missing object", func(p *Project) { p.Contexts[0].Flows[0].Steps[0].Aggregate = "Basket" },
			CodeFlowUnknownObject, contract.SeverityError, "the aggregate Basket is not an object in Ordering"},
		{"flow event is not an event", func(p *Project) { p.Contexts[0].Flows[0].Steps[0].Event = "Money" },
			CodeFlowWrongKind, contract.SeverityWarning, "is a value_object, not event"},
		{"rule links a missing requirement", func(p *Project) { order(p).Rules[0].Requirements = []string{"REQ-404"} },
			CodeReqUnknown, contract.SeverityError, "rule R-001 links REQ-404"},
	}
	base, _ := behaviourProject(t)
	before := validateNoCEL(base)
	require.False(t, HasErrors(before), "%+v", before)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := Clone(base)
			tc.mut(p)
			var added []contract.Problem
			seen := map[string]int{}
			for _, pr := range before {
				seen[pr.Code+pr.Message]++
			}
			for _, pr := range validateNoCEL(p) {
				if seen[pr.Code+pr.Message] > 0 {
					seen[pr.Code+pr.Message]--
					continue
				}
				added = append(added, pr)
			}
			// One problem with the code; a broken name may also make the
			// state unreachable and so on.
			i := slices.IndexFunc(added, func(pr contract.Problem) bool { return pr.Code == tc.code })
			require.GreaterOrEqual(t, i, 0, "%+v", added)
			assert.Equal(t, 1, len(slices.DeleteFunc(slices.Clone(added), func(pr contract.Problem) bool { return pr.Code != tc.code })), "%+v", added)
			assert.Equal(t, tc.severity, added[i].Severity)
			assert.Contains(t, added[i].Message, tc.contains)
			assert.NotEmpty(t, added[i].Location)

			if Structural(tc.code) {
				_, err := Plan(p, modeltest.NewMemFS(nil))
				assert.Error(t, err, "a structural problem blocks the write")
			}
		})
	}
}

func TestBehaviour_Locate(t *testing.T) {
	p, _ := behaviourProject(t)
	m := findObject(p, "Ordering", "Order").Machines[0]
	f := p.Contexts[0].Flows[0]
	for kind, id := range map[string]string{
		"machine": m.ID, "state": m.States[2].ID, "transition": m.Transitions[1].ID,
		"rule": findObject(p, "Ordering", "Order").Rules[0].UID, "flow": f.ID, "step": f.Steps[1].ID,
		"field": findObject(p, "Ordering", "Order").Fields[0].ID,
	} {
		l, ok := Locate(p, id)
		require.True(t, ok, kind)
		assert.Equal(t, kind, l.Kind)
	}
	_, ok := Locate(p, "01ARZ3NDEKTSV4RRFFQ69G5FAV")
	assert.False(t, ok)
}

func TestBehaviour_PayloadsReadStrictly(t *testing.T) {
	for _, tc := range []struct{ src, want string }{
		{"payload: [1]", "must be a mapping"},
		{"payload: {a: .nan}", "not a finite number"},
		{"payload: {a: 1, a: 2}", `sets "a" twice`},
		{"payload: {a: 0.250000000000000000000000000000000000000000001}", "cannot be kept exactly"},
		{"payload: {a: 1e-400}", "cannot be kept exactly"},
	} {
		fsys := withProject(map[string]string{
			"contexts/a/context.yaml":   "name: A\n",
			"contexts/a/objects/o.yaml": "name: O\nkind: aggregate\nrules:\n  - id: R-001\n    tests:\n      - expect: pass\n        " + tc.src + "\n",
		})
		probs := loadProblems(t, fsys)
		assert.Contains(t, probs[0].Message, tc.want, tc.src)
	}
	v, err := ParsePayload(`{"a": 1, "b": [true, null, 1.5], "c": {"d": "x"}}`, "payload")
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"a": int64(1), "b": []any{true, nil, decimaltest.MustParse("1.5")}, "c": map[string]any{"d": "x"}}, v)
	v, err = ParsePayload("a: 2026-01-02\nb: '7'\n", "payload")
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"a": "2026-01-02", "b": "7"}, v)
	_, err = ParsePayload("{a: [", "payload")
	assert.Equal(t, CodePayload, problemCode(t, err))
	// A number the decimal type cannot hold is refused, never rounded to a
	// double's value (0.25, 0), in YAML and JSON alike.
	for _, text := range []string{`{"a": 0.250000000000000000000000000000000000000000001}`, `{"a": 1e-400}`,
		"a: 0.250000000000000000000000000000000000000000001\n", "a: [1e-400]\n", `{"a": 123456789012345678901234567890123456789.5}`} {
		_, err = ParsePayload(text, "payload")
		require.Error(t, err, text)
		assert.Equal(t, CodePayload, problemCode(t, err), text)
		assert.Contains(t, err.Error(), "cannot be kept exactly", text)
	}
	v, err = ParsePayload(`{"a": 0.12345678901234567890123456789012345678}`, "payload")
	require.NoError(t, err, "38 places are kept")
	assert.Equal(t, map[string]any{"a": decimaltest.MustParse("0.12345678901234567890123456789012345678")}, v)
}

// validateNoCEL validates without an expression checker, leaving out the
// rule.unchecked warning that says so: the model's own tests check
// structure; internal/expr's tests check expressions.
func validateNoCEL(p *Project) []contract.Problem {
	return slices.DeleteFunc(Validate(context.Background(), p, Options{}), func(pr contract.Problem) bool {
		return pr.Code == CodeRuleUnchecked
	})
}

// dig follows keys (strings) and indexes (ints) into a payload.
func dig(t *testing.T, v any, path ...any) any {
	t.Helper()
	for _, step := range path {
		switch k := step.(type) {
		case string:
			m, ok := v.(map[string]any)
			require.True(t, ok, "%v is not a mapping", v)
			v = m[k]
		case int:
			l, ok := v.([]any)
			require.True(t, ok, "%v is not a list", v)
			v = l[k]
		}
	}
	return v
}

// Reading a long JSON document finds each node's line without recounting
// from the start (it was quadratic): the newlines are indexed once, on the
// first lookup, and every later one reads the index, not the data.
func TestParseDocument_LongJSONIsLinear(t *testing.T) {
	var b strings.Builder
	b.WriteString("{\"glossary\": [\n")
	for i := range 50_000 {
		if i > 0 {
			b.WriteString(",\n")
		}
		fmt.Fprintf(&b, "{\"name\": \"T%d\"}", i)
	}
	b.WriteString("\n]}\n")
	doc, err := ParseDocument([]byte(b.String()))
	require.NoError(t, err)
	assert.Len(t, doc.Glossary, 50_000)
	assert.Equal(t, 50_001, doc.Glossary[49_999].line)

	data := []byte(b.String())
	last := int64(bytes.LastIndex(data, []byte(`{"name": "T49999"}`)))
	j := &jsonReader{data: data}
	require.Equal(t, 50_001, j.line(last))
	require.Len(t, j.nl, 50_002, "every newline, indexed on the first lookup")
	// Blank the newlines: a lookup that counted them in the data again
	// would now answer 1.
	for i := range data {
		if data[i] == '\n' {
			data[i] = ' '
		}
	}
	assert.Equal(t, 50_001, j.line(last), "later lookups read the index")
}

// Space inside string literals is part of a guard: these two do not
// overlap, while two equal guards do.
func TestBehaviour_GuardsCompareLiterally(t *testing.T) {
	p, _ := behaviourProject(t)
	m := findObject(p, "Ordering", "Order").Machines[0]
	m.Transitions = append(m.Transitions,
		&Transition{From: "Shipped", To: "Cancelled", Event: "OrderCancelled", Guard: "status == 'a b'"},
		&Transition{From: "Shipped", To: "Refunded", Event: "OrderCancelled", Guard: "status == 'ab'"})
	for _, pr := range validateNoCEL(p) {
		assert.NotEqual(t, CodeOverlappingGuards, pr.Code, pr.Message)
	}
	// Writing an own-context event qualified is the same transition: fmt
	// and apply write it bare.
	m.Transitions[0].Event = "Ordering.OrderPlaced"
	assert.Equal(t, 1, CanonicalEvents(p))
	assert.Equal(t, "Draft:OrderPlaced:Placed", m.Transitions[0].Key())
}
