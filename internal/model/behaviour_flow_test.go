package model

import (
	"context"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model/modeltest"
)

// Flow instances and interruptions (REQ-039, G1): docs/project-format.md,
// Instances and interruptions, and A failure path no guard can take.

const placeOrderFile = "contexts/ordering/flows/place-order.yaml"

// withInstances is the checkout example with PlaceOrder's file extended
// by hand: a second order starting Placed, MarkPaid on it, and an
// interruption.
func withInstances(t *testing.T, edit func(string) string) (*Project, *modeltest.MemFS) {
	t.Helper()
	_, tree := loadExample(t)
	src := modeltest.PlaceOrderG2
	src = strings.Replace(src, "steps:\n", "instances:\n  - name: second\n    aggregate: Order\n    start: Placed\n  - name: first\n    aggregate: Order\nsteps:\n", 1)
	src = strings.Replace(src, "  - command: PlaceOrder\n    actor: Customer\n    aggregate: Order\n", "  - command: PlaceOrder\n    actor: Customer\n    instance: first\n", 1)
	src = strings.Replace(src, "  - command: MarkPaid\n    actor: Ordering\n    aggregate: Order\n", "  - command: MarkPaid\n    actor: Ordering\n    instance: second\n", 1)
	src = strings.Replace(src, "meta: #", "interruptions:\n  - when: The customer leaves\n    event: OrderCancelled\n    compensation: Cancel the order\nmeta: #", 1)
	if edit != nil {
		src = edit(src)
	}
	tree[placeOrderFile] = src
	fsys := modeltest.NewMemFS(tree)
	p, err := Load(fsys)
	require.NoError(t, err)
	return p, fsys
}

func flowProblems(p *Project) []contract.Problem {
	var out []contract.Problem
	for _, pr := range Validate(context.Background(), p, Options{}) {
		if strings.HasPrefix(pr.Code, "flow.") {
			out = append(out, pr)
		}
	}
	return out
}

func TestFlowInstances_LoadSaveRoundTrip(t *testing.T) {
	p, fsys := withInstances(t, nil)
	f := p.Contexts[0].Flows[0]
	require.Len(t, f.Instances, 2)
	assert.Equal(t, Instance{Name: "second", Aggregate: "Order", Start: "Placed"}, *f.Instances[0])
	assert.Equal(t, "second", f.Steps[2].Instance)
	assert.Empty(t, f.Steps[2].Aggregate)
	require.Len(t, f.Interruptions, 1)
	assert.Equal(t, Interruption{When: "The customer leaves", Event: "OrderCancelled", Compensation: "Cancel the order"}, *f.Interruptions[0])

	_, err := Save(p, fsys, testIDs())
	require.NoError(t, err)
	got := string(fsys.Files[placeOrderFile])
	for _, want := range []string{
		"requirements: [REQ-001, REQ-002]\ninstances:\n  - name: second\n    aggregate: Order\n    start: Placed\n  - name: first\n    aggregate: Order\nsteps:\n",
		"  - command: MarkPaid\n    actor: Ordering\n    instance: second\n    event: PaymentReceived\n",
		"interruptions:\n  - when: The customer leaves\n    event: OrderCancelled\n    compensation: Cancel the order\nmeta: #",
	} {
		assert.Contains(t, got, want)
	}
	// A second save changes nothing; a clone is deep.
	ch, err := Plan(p, fsys)
	require.NoError(t, err)
	assert.True(t, ch.Empty(), ops(ch))
	c := Clone(p)
	c.Contexts[0].Flows[0].Instances[0].Start = "Paid"
	c.Contexts[0].Flows[0].Interruptions[0].When = "x"
	assert.Equal(t, "Placed", f.Instances[0].Start)
	assert.Equal(t, "The customer leaves", f.Interruptions[0].When)
}

func TestFlowInstances_ExportApplyRoundTrips(t *testing.T) {
	p, _ := withInstances(t, nil)
	doc := Export(p)
	data, err := EncodeDocument(doc)
	require.NoError(t, err)
	text := string(data)
	assert.Contains(t, text, "instances:\n")
	assert.Contains(t, text, "instance: second\n")
	assert.Contains(t, text, "interruptions:\n")

	// Into the same project: a no-op.
	res := applyDoc(t, p, text)
	assert.Empty(t, res.Updated)
	assert.Empty(t, res.Created)

	// Into an empty project: the same flow.
	empty := &Project{Name: p.Name, Namespace: p.Namespace, ID: p.ID, SchemaorgVersion: p.SchemaorgVersion}
	applyDoc(t, empty, text)
	f := empty.Contexts[0].Flows[0]
	assert.Equal(t, p.Contexts[0].Flows[0].Instances, f.Instances)
	assert.Equal(t, p.Contexts[0].Flows[0].Interruptions, f.Interruptions)
	assert.Equal(t, "second", f.Steps[2].Instance)

	// A present list replaces; [] clears; null keeps.
	applyDoc(t, p, "contexts:\n  - name: Ordering\n    flows:\n      - name: PlaceOrder\n        instances: ~\n        interruptions: []\n")
	assert.Len(t, p.Contexts[0].Flows[0].Instances, 2)
	assert.Empty(t, p.Contexts[0].Flows[0].Interruptions)
}

// A document that renames a state and writes an instance's start with the
// old name gets the new one, as a transition's states do.
func TestFlowInstances_ApplyReadsStartAfterStateRenames(t *testing.T) {
	p, _ := withInstances(t, nil)
	order := findObject(p, "Ordering", "Order")
	placed := StateNamed(order.Machines[0], "Placed")
	doc := "contexts:\n  - name: Ordering\n    objects:\n      - name: Order\n        machines:\n          - name: lifecycle\n            states:\n" +
		"              - name: Ordered\n                meta: {uri: " + placed.URI + "}\n" +
		"    flows:\n      - name: PlaceOrder\n        instances:\n          - {name: second, aggregate: Order, start: Placed}\n"
	applyDoc(t, p, doc)
	assert.NotNil(t, StateNamed(findObject(p, "Ordering", "Order").Machines[0], "Ordered"))
	assert.Equal(t, "Ordered", p.Contexts[0].Flows[0].Instances[0].Start)
}

// A start that names its machine follows the document's machine renames
// (by fragment) too, alone and with a state rename.
func TestFlowInstances_ApplyReadsStartAfterMachineRenames(t *testing.T) {
	for name, states := range map[string]string{"machine only": "", "machine and state": "            states:\n              - name: Ordered\n                meta: {uri: PLACED}\n"} {
		t.Run(name, func(t *testing.T) {
			p, _ := withInstances(t, nil)
			order := findObject(p, "Ordering", "Order")
			m := order.Machines[0]
			doc := "contexts:\n  - name: Ordering\n    objects:\n      - name: Order\n        machines:\n          - name: main\n            meta: {uri: " + m.URI + "}\n" +
				strings.ReplaceAll(states, "PLACED", StateNamed(m, "Placed").URI) +
				"    flows:\n      - name: PlaceOrder\n        instances:\n          - {name: second, aggregate: Order, start: lifecycle/Placed}\n"
			applyDoc(t, p, doc)
			want := "main/Placed"
			if states != "" {
				want = "main/Ordered"
			}
			assert.Equal(t, "main", findObject(p, "Ordering", "Order").Machines[0].Name)
			assert.Equal(t, want, p.Contexts[0].Flows[0].Instances[0].Start)
		})
	}
}

func TestFlowInstances_RenamesFollow(t *testing.T) {
	p, _ := withInstances(t, func(s string) string {
		return strings.Replace(s, "    start: Placed\n", "    start: lifecycle/Placed\n  - name: third\n    aggregate: Order\n    start: Placed\n", 1)
	})
	f := p.Contexts[0].Flows[0]
	order := findObject(p, "Ordering", "Order")
	m := order.Machines[0]
	require.NoError(t, RenameState(p, order, m, StateNamed(m, "Placed"), "Ordered"))
	assert.Equal(t, "lifecycle/Ordered", f.Instances[0].Start)
	assert.Equal(t, "Ordered", f.Instances[1].Start)
	require.NoError(t, RenameMachine(p, order, m, "main"))
	assert.Equal(t, "main/Ordered", f.Instances[0].Start)
	assert.Equal(t, "Ordered", f.Instances[1].Start, "a bare start names the only machine")

	// An object rename rewrites instance aggregates and interruption events.
	require.NoError(t, RenameObject(p, order, "Purchase"))
	assert.Equal(t, "Purchase", f.Instances[0].Aggregate)
	cancelled := findObject(p, "Ordering", "OrderCancelled")
	require.NoError(t, RenameObject(p, cancelled, "PurchaseCancelled"))
	assert.Equal(t, "PurchaseCancelled", f.Interruptions[0].Event)

	// References list them.
	var from []string
	for _, r := range ReferencesTo(p, order) {
		from = append(from, r.From)
	}
	assert.Contains(t, from, "instance Ordering.PlaceOrder/second")
	from = nil
	for _, r := range ReferencesTo(p, cancelled) {
		from = append(from, r.From)
	}
	assert.Contains(t, from, "interruption 1 (The customer leaves) of flow Ordering.PlaceOrder")
	starts := StartsIn(p, order, order.Machines[0], "Ordered")
	assert.Len(t, starts, 2)

	// Moving the object qualifies the references.
	require.NoError(t, MoveObject(p, order, p.Contexts[1], "Purchase"))
	assert.Equal(t, "Payments.Purchase", f.Instances[0].Aggregate)
}

func TestFlowInstances_Validate(t *testing.T) {
	cases := []struct {
		name     string
		edit     func(string) string
		code     string
		severity contract.Severity
		field    string
	}{
		{"a step names an unknown instance", func(s string) string { return strings.Replace(s, "instance: second\n", "instance: nobody\n", 1) },
			CodeFlowUnknownInst, contract.SeverityError, "instance"},
		{"a step names both", func(s string) string {
			return strings.Replace(s, "instance: second\n", "instance: second\n    aggregate: Payments.Payment\n", 1)
		}, CodeFlowBadStep, contract.SeverityError, "instance"},
		{"a step names an object the flow declares instances of", func(s string) string {
			return strings.Replace(s, "    instance: first\n", "    aggregate: Order\n", 1)
		}, CodeFlowBadStep, contract.SeverityWarning, "aggregate"},
		{"a step names neither", func(s string) string { return strings.Replace(s, "    instance: second\n", "", 1) },
			CodeFlowBadStep, contract.SeverityWarning, "aggregate"},
		{"an unknown start", func(s string) string { return strings.Replace(s, "start: Placed\n", "start: Nowhere\n", 1) },
			CodeFlowUnknownState, contract.SeverityError, "instances/0/start"},
		{"an unknown machine in the start", func(s string) string { return strings.Replace(s, "start: Placed\n", "start: other/Placed\n", 1) },
			CodeFlowUnknownState, contract.SeverityError, "instances/0/start"},
		{"an unknown aggregate", func(s string) string {
			return strings.Replace(s, "    aggregate: Order\n    start:", "    aggregate: Nope\n    start:", 1)
		},
			CodeFlowUnknownObject, contract.SeverityError, "instances/0/aggregate"},
		{"an aggregate that is an event", func(s string) string {
			return strings.Replace(s, "    aggregate: Order\n    start: Placed\n", "    aggregate: OrderPlaced\n", 1)
		}, CodeFlowWrongKind, contract.SeverityWarning, "instances/0/aggregate"},
		{"an unknown interruption event", func(s string) string {
			return strings.Replace(s, "    event: OrderCancelled\n    compensation: Cancel the order\nmeta", "    event: Gone\nmeta", 1)
		},
			CodeFlowUnknownObject, contract.SeverityError, "interruptions/0/event"},
		{"white space around an interruption's when", func(s string) string {
			return strings.Replace(s, "when: The customer leaves", "when: ' The customer leaves'", 1)
		},
			CodeFlowFailureSpace, contract.SeverityWarning, "interruptions/0/when"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p, _ := withInstances(t, c.edit)
			var got []contract.Problem
			for _, pr := range flowProblems(p) {
				if pr.Code != CodeFlowFailureUnreach {
					got = append(got, pr)
				}
			}
			require.Len(t, got, 1, "%+v", got)
			assert.Equal(t, c.code, got[0].Code)
			assert.Equal(t, c.severity, got[0].Severity)
			assert.Equal(t, c.field, got[0].Field)
			assert.NotEmpty(t, got[0].URI)
		})
	}
	// Clean otherwise.
	p, _ := withInstances(t, nil)
	for _, pr := range flowProblems(p) {
		assert.Equal(t, CodeFlowFailureUnreach, pr.Code, "%+v", pr)
	}
}

func TestFlowInstances_StructuralProblems(t *testing.T) {
	for name, edit := range map[string]func(string) string{
		"an instance name that is no identifier": func(s string) string { return strings.Replace(s, "name: second\n", "name: 'two words'\n", 1) },
		"two instances with one name": func(s string) string {
			return strings.Replace(s, "instances:\n", "instances:\n  - {name: second, aggregate: Order}\n", 1)
		},
		"an overlong start": func(s string) string {
			return strings.Replace(s, "start: Placed\n", "start: "+strings.Repeat("P", 200)+"\n", 1)
		},
	} {
		t.Run(name, func(t *testing.T) {
			p, _ := withInstances(t, edit)
			assert.True(t, BlocksWrite(Validate(context.Background(), p, Options{})), name)
		})
	}
}

func unreachableAt(p *Project) []string {
	var out []string
	for _, pr := range flowProblems(p) {
		if pr.Code == CodeFlowFailureUnreach {
			_, elem, _ := strings.Cut(pr.Location, "(")
			out = append(out, strings.TrimSuffix(elem, ")"))
		}
	}
	return out
}

// unguarded undoes what keeps checkout's failure paths reachable: it drops
// Draft:OrderPlaced:Placed's guard and Payment's machine (whose guarded
// PaymentReceived is what can block CapturePayment), the example as it was
// before both warnings were fixed.
func unguarded(p *Project) *Project {
	findObject(p, "Ordering", "Order").Machines[0].Transitions[0].Guard = ""
	findObject(p, "Payments", "Payment").Machines = nil
	return p
}

func TestFlowFailureUnreachable(t *testing.T) {
	t.Run("checkout: every failure path can be taken", func(t *testing.T) {
		p, _ := loadExample(t)
		assert.Empty(t, unreachableAt(p))
	})
	t.Run("an unguarded event, and an aggregate with no machine", func(t *testing.T) {
		p, _ := loadExampleG2(t)
		assert.Equal(t, []string{"PlaceOrder/PlaceOrder", "PlaceOrder/CapturePayment"}, unreachableAt(unguarded(p)))
	})
	t.Run("a guard makes it reachable", func(t *testing.T) {
		p, _ := loadExampleG2(t)
		unguarded(p)
		order := findObject(p, "Ordering", "Order")
		order.Machines[0].Transitions[0].Guard = "size(lines) > 0"
		assert.Equal(t, []string{"PlaceOrder/CapturePayment"}, unreachableAt(p))
	})
	t.Run("a start where the event is not taken", func(t *testing.T) {
		// second starts Paid: PaymentReceived leaves no Paid, so MarkPaid
		// can be blocked (its guard aside).
		p, _ := withInstances(t, func(s string) string { return strings.Replace(s, "start: Placed\n", "start: Paid\n", 1) })
		f := p.Contexts[0].Flows[0]
		f.Steps[2].Failures = append(f.Steps[2].Failures, &Failure{When: "x"})
		order := findObject(p, "Ordering", "Order")
		order.Machines[0].Transitions[1].Guard = ""
		assert.NotContains(t, unreachableAt(p), "PlaceOrder/MarkPaid")
		// Starting Placed, with the guard gone, it always succeeds.
		f.Instances[0].Start = "Placed"
		assert.Contains(t, unreachableAt(p), "PlaceOrder/MarkPaid")
	})
	t.Run("earlier steps on the same instance move it", func(t *testing.T) {
		p, _ := loadExampleG2(t)
		unguarded(p)
		order := findObject(p, "Ordering", "Order")
		order.Machines[0].Transitions[1].Guard = "" // Placed -> Paid on PaymentReceived, unguarded
		// MarkPaid runs after PlaceOrder moved the order to Placed.
		assert.Contains(t, unreachableAt(p), "PlaceOrder/MarkPaid")
	})
	t.Run("an earlier guarded step settles nothing", func(t *testing.T) {
		p, _ := loadExampleG2(t)
		order := findObject(p, "Ordering", "Order")
		m := order.Machines[0]
		m.Transitions[0].Guard = "size(lines) > 0"
		m.Transitions[1].Guard = ""
		assert.NotContains(t, unreachableAt(p), "PlaceOrder/MarkPaid", "indeterminate: no warning")
	})
	t.Run("a step with an unknown event or aggregate settles nothing", func(t *testing.T) {
		p, _ := loadExampleG2(t)
		unguarded(p)
		f := p.Contexts[0].Flows[0]
		f.Steps[1].Aggregate = "Nope"
		f.Steps[0].Event = "Nope"
		assert.Empty(t, unreachableAt(p))
	})
	t.Run("an unreached step says nothing", func(t *testing.T) {
		p, _ := loadExampleG2(t)
		f := p.Contexts[0].Flows[0]
		// PlaceOrder delivers OrderShipped, which Draft never takes: every
		// later step on Order is never reached.
		f.Steps[0].Event = "OrderShipped"
		order := findObject(p, "Ordering", "Order")
		order.Machines[0].Transitions[1].Guard = ""
		assert.NotContains(t, unreachableAt(p), "PlaceOrder/MarkPaid")
	})
	t.Run("an interruption changes nothing", func(t *testing.T) {
		p, _ := withInstances(t, nil)
		assert.Equal(t, []string{"PlaceOrder/PlaceOrder", "PlaceOrder/CapturePayment"}, unreachableAt(unguarded(p)))
	})
	t.Run("instances of one object are apart", func(t *testing.T) {
		// first takes Draft to Placed; second starts Draft too, so with
		// MarkPaid's guard gone it is blocked there (Draft takes no
		// PaymentReceived): no warning. On first, it always succeeds.
		p, _ := withInstances(t, func(s string) string { return strings.Replace(s, "    start: Placed\n", "", 1) })
		unguarded(p)
		findObject(p, "Ordering", "Order").Machines[0].Transitions[1].Guard = ""
		assert.NotContains(t, unreachableAt(p), "PlaceOrder/MarkPaid")
		p.Contexts[0].Flows[0].Steps[2].Instance = "first"
		assert.Contains(t, unreachableAt(p), "PlaceOrder/MarkPaid")
	})
}

// A flow with many instances and machines past the combination cap
// settles nothing, fast.
func TestFlowFailureUnreachable_ComboCap(t *testing.T) {
	p, _ := loadExample(t)
	order := findObject(p, "Ordering", "Order")
	base := order.Machines[0]
	// Thirteen machines with two initial states each: 8192 combinations.
	for i := range 13 {
		m := &Machine{Name: "m" + string(rune('a'+i)), States: []*State{{Name: "A", Initial: true}, {Name: "B", Initial: true}},
			Transitions: []*Transition{{From: "A", To: "B", Event: "OrderPlaced"}, {From: "B", To: "A", Event: "OrderPlaced"}}}
		order.Machines = append(order.Machines, m)
	}
	_ = base
	assert.NotContains(t, unreachableAt(p), "PlaceOrder/PlaceOrder")
}

// Thousands of steps with failure paths are one pass: every one is
// settled (an unguarded self loop takes the event from every state).
func TestFlowFailureUnreachable_ManySteps(t *testing.T) {
	p, _ := loadExample(t)
	order := findObject(p, "Ordering", "Order")
	m := order.Machines[0]
	for _, st := range m.States {
		m.Transitions = append(m.Transitions, &Transition{From: st.Name, To: st.Name, Event: "OrderShipped"})
	}
	f := p.Contexts[0].Flows[0]
	f.Steps = nil
	for i := range 3000 {
		f.Steps = append(f.Steps, &Step{Command: "S" + strconv.Itoa(i), Aggregate: "Order", Event: "OrderShipped",
			Failures: []*Failure{{When: "never"}}})
	}
	n := 0
	for _, pr := range flowProblems(p) {
		if pr.Code == CodeFlowFailureUnreach {
			n++
		}
	}
	assert.Equal(t, 3000, n)
}

// bombFlow is checkout with an aggregate Bomb of 24 machines, each A -E->
// B | C (2^24 combinations after one delivery), and PlaceOrder's steps
// replaced by steps on Bomb delivering E (OrderShipped).
func bombFlow(t *testing.T, steps int) *Project {
	t.Helper()
	p, _ := loadExample(t)
	c := p.Contexts[0]
	bomb := &Object{Name: "Bomb", Kind: KindAggregate}
	for i := range 24 {
		bomb.Fields = append(bomb.Fields, &Field{Name: "s" + strconv.Itoa(i), Type: "string"})
		bomb.Machines = append(bomb.Machines, &Machine{Name: "m" + strconv.Itoa(i), Field: "s" + strconv.Itoa(i),
			States:      []*State{{Name: "A", Initial: true}, {Name: "B", Terminal: true}, {Name: "C", Terminal: true}},
			Transitions: []*Transition{{From: "A", To: "B", Event: "OrderShipped"}, {From: "A", To: "C", Event: "OrderShipped"}}})
	}
	c.Objects = append(c.Objects, bomb)
	f := c.Flows[0]
	f.Steps = nil
	for i := range steps {
		f.Steps = append(f.Steps, &Step{Command: "S" + strconv.Itoa(i), Aggregate: "Bomb", Event: "OrderShipped",
			Failures: []*Failure{{When: "blocked"}}})
	}
	return p
}

// The combinations an instance can be in are capped while they grow, not
// after: 24 machines that each branch on one event never build 2^24
// combinations, whether a later step needs them (the cap unsettles it) or
// not (no later step on the instance has failures: nothing advances).
func TestFlowFailureUnreachable_BranchingMachinesAreBounded(t *testing.T) {
	for _, steps := range []int{1, 2} {
		t.Run(strconv.Itoa(steps)+" steps", func(t *testing.T) {
			p := bombFlow(t, steps)
			var before, after runtime.MemStats
			runtime.GC()
			runtime.ReadMemStats(&before)
			got := unreachableAt(p)
			runtime.ReadMemStats(&after)
			// S0 always succeeds (every machine takes E unguarded from A);
			// S1 is past the cap: settled nothing, so no warning.
			assert.Equal(t, []string{"PlaceOrder/S0"}, got)
			assert.Less(t, after.TotalAlloc-before.TotalAlloc, uint64(64<<20), "bytes allocated")
		})
	}
}

// A start that does not resolve (a bare start on an object with two
// machines, a machine or state that is not there) settles nothing: the
// instance's states are unknown, not its machines' initial ones.
func TestFlowFailureUnreachable_UnresolvedStartSettlesNothing(t *testing.T) {
	for start, warns := range map[string]bool{"lifecycle/Placed": true, "Placed": false, "nope/Placed": false, "lifecycle/Nowhere": false} {
		t.Run(start, func(t *testing.T) {
			p, _ := withInstances(t, func(s string) string { return strings.Replace(s, "start: Placed\n", "start: "+start+"\n", 1) })
			order := findObject(p, "Ordering", "Order")
			order.Fields = append(order.Fields, &Field{Name: "aux", Type: "string"})
			order.Machines = append(order.Machines, &Machine{Name: "aux", Field: "aux", States: []*State{{Name: "X", Initial: true, Terminal: true}}})
			// MarkPaid (on second) delivers OrderCancelled: Placed and Draft
			// both take it unguarded, so from a known start it always succeeds.
			p.Contexts[0].Flows[0].Steps[2].Event = "OrderCancelled"
			if warns {
				assert.Contains(t, unreachableAt(p), "PlaceOrder/MarkPaid")
			} else {
				assert.NotContains(t, unreachableAt(p), "PlaceOrder/MarkPaid")
			}
		})
	}
}
