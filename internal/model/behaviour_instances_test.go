package model

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model/modeltest"
)

// REQ-039 G3: a step's several instances, compensation targets on
// failure paths and interruptions, and shared instances
// (docs/project-behaviour.md, Instances and interruptions, What a flow
// means).

// g3Flow is the checkout example (CapturePayment on [payment, order],
// its failure path on [order, payment]) with an interruption that names
// one instance and the order instance shared.
func g3Flow(t *testing.T, edit func(string) string) (*Project, *modeltest.MemFS) {
	t.Helper()
	_, tree := loadExample(t)
	src := tree[placeOrderFile]
	src = strings.Replace(src, "  - name: order\n    aggregate: Order\n", "  - name: order\n    aggregate: Order\n    shared: true\n", 1)
	src = strings.Replace(src, "meta: #", "interruptions:\n  - when: The customer leaves\n    event: OrderCancelled\n    instance: order\n    compensation: Cancel the order\nmeta: #", 1)
	if edit != nil {
		src = edit(src)
	}
	tree[placeOrderFile] = src
	fsys := modeltest.NewMemFS(tree)
	p, err := Load(fsys)
	require.NoError(t, err)
	return p, fsys
}

func TestG3_LoadSaveRoundTrip(t *testing.T) {
	p, fsys := g3Flow(t, nil)
	f := p.Contexts[0].Flows[0]
	assert.True(t, f.Instances[0].Shared)
	assert.False(t, f.Instances[1].Shared)
	assert.Equal(t, []string{"payment", "order"}, f.Steps[1].Instances)
	assert.Equal(t, []string{"payment", "order"}, f.Steps[1].Targets())
	assert.Equal(t, []string{"order"}, f.Steps[0].Targets())
	assert.Equal(t, []string{"order", "payment"}, f.Steps[1].Failures[0].Targets())
	assert.Nil(t, f.Steps[0].Failures[0].Targets(), "no target: the step's")
	assert.Equal(t, []string{"order"}, f.Interruptions[0].Targets())

	_, err := Save(p, fsys, testIDs())
	require.NoError(t, err)
	got := string(fsys.Files[placeOrderFile])
	for _, want := range []string{
		"  - name: order\n    aggregate: Order\n    shared: true\n",
		"    instances: [payment, order]\n    event: PaymentReceived\n",
		"        event: Payments.PaymentDeclined\n        instances: [order, payment]\n        compensation:",
		"    event: OrderCancelled\n    instance: order\n    compensation: Cancel the order\n",
	} {
		assert.Contains(t, got, want)
	}
	ch, err := Plan(p, fsys)
	require.NoError(t, err)
	assert.True(t, ch.Empty(), ops(ch))

	// A clone is deep.
	c := Clone(p)
	cf := c.Contexts[0].Flows[0]
	cf.Steps[1].Instances[0] = "x"
	cf.Steps[1].Failures[0].Instances[0] = "x"
	cf.Interruptions[0].Instances = append(cf.Interruptions[0].Instances, "x")
	assert.Equal(t, "payment", f.Steps[1].Instances[0])
	assert.Equal(t, "order", f.Steps[1].Failures[0].Instances[0])
	assert.Empty(t, f.Interruptions[0].Instances)
}

func TestG3_ExportApplyRoundTrips(t *testing.T) {
	p, _ := g3Flow(t, nil)
	data, err := EncodeDocument(Export(p))
	require.NoError(t, err)
	text := string(data)
	for _, want := range []string{"shared: true", "instances: [payment, order]", "instances: [order, payment]", "instance: order"} {
		assert.Contains(t, text, want)
	}
	res := applyDoc(t, p, text)
	assert.Empty(t, res.Updated)
	assert.Empty(t, res.Created)

	empty := &Project{Name: p.Name, Namespace: p.Namespace, ID: p.ID, SchemaorgVersion: p.SchemaorgVersion}
	applyDoc(t, empty, text)
	f, g := p.Contexts[0].Flows[0], empty.Contexts[0].Flows[0]
	assert.Equal(t, f.Instances, g.Instances)
	assert.Equal(t, f.Interruptions, g.Interruptions)
	assert.Equal(t, f.Steps[1].Instances, g.Steps[1].Instances)
	assert.Equal(t, f.Steps[1].Failures, g.Steps[1].Failures)

	// A step's instances: absent or null keeps them, a list replaces
	// them, [] clears them.
	step := func(body string) string {
		return "contexts:\n  - name: Ordering\n    flows:\n      - name: PlaceOrder\n        steps:\n          - command: CapturePayment\n" + body
	}
	applyDoc(t, p, step("            actor: Bank\n"))
	assert.Equal(t, []string{"payment", "order"}, p.Contexts[0].Flows[0].Steps[1].Instances)
	applyDoc(t, p, step("            instances: [order]\n"))
	assert.Equal(t, []string{"order"}, p.Contexts[0].Flows[0].Steps[1].Instances)
	applyDoc(t, p, step("            instances: ~\n"))
	assert.Equal(t, []string{"order"}, p.Contexts[0].Flows[0].Steps[1].Instances)
	applyDoc(t, p, step("            instances: [payment, order]\n"))
	applyDoc(t, p, step("            instances: []\n"))
	assert.Empty(t, p.Contexts[0].Flows[0].Steps[1].Instances)
}

func TestG3_Validate(t *testing.T) {
	cases := []struct {
		name, from, to string
		code, field    string
		sev            contract.Severity
	}{
		{"a step names an instance and instances", "    instances: [payment, order]\n", "    instance: order\n    instances: [payment, order]\n",
			CodeFlowBadStep, "instances", contract.SeverityError},
		{"a step names an aggregate and instances", "    instances: [payment, order]\n", "    aggregate: Order\n    instances: [payment, order]\n",
			CodeFlowBadStep, "instances", contract.SeverityError},
		{"a step repeats an instance", "    instances: [payment, order]\n", "    instances: [payment, payment]\n",
			CodeFlowBadStep, "instances/1", contract.SeverityError},
		{"a step names an unknown instance among several", "    instances: [payment, order]\n", "    instances: [payment, nobody]\n",
			CodeFlowUnknownInst, "instances/1", contract.SeverityError},
		{"a failure path names an unknown instance", "        instances: [order, payment]\n", "        instances: [order, nobody]\n",
			CodeFlowUnknownInst, "failures/0/instances/1", contract.SeverityError},
		{"a failure path names one unknown instance", "        instances: [order, payment]\n", "        instance: nobody\n",
			CodeFlowUnknownInst, "failures/0/instance", contract.SeverityError},
		{"a failure path names both", "        instances: [order, payment]\n", "        instance: order\n        instances: [order, payment]\n",
			CodeFlowBadTarget, "failures/0/instances", contract.SeverityError},
		{"a failure path repeats one", "        instances: [order, payment]\n", "        instances: [order, order]\n",
			CodeFlowBadTarget, "failures/0/instances/1", contract.SeverityError},
		{"an interruption names an unknown instance", "    instance: order\n    compensation: Cancel", "    instance: nobody\n    compensation: Cancel",
			CodeFlowUnknownInst, "interruptions/0/instance", contract.SeverityError},
		{"an interruption names both", "    instance: order\n    compensation: Cancel", "    instance: order\n    instances: [order]\n    compensation: Cancel",
			CodeFlowBadTarget, "interruptions/0/instances", contract.SeverityError},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p, _ := g3Flow(t, func(s string) string {
				require.Contains(t, s, c.from)
				return strings.Replace(s, c.from, c.to, 1)
			})
			var got []string
			for _, pr := range flowProblems(p) {
				if pr.Code == c.code {
					got = append(got, pr.Field+" "+string(pr.Severity))
				}
			}
			assert.Contains(t, got, c.field+" "+string(c.sev), "%+v", flowProblems(p))
		})
	}
	t.Run("the example has none", func(t *testing.T) {
		p, _ := g3Flow(t, nil)
		for _, pr := range flowProblems(p) {
			assert.NotEqual(t, contract.SeverityError, pr.Severity, "%+v", pr)
		}
	})
}

// A name over the length cap, or more than MaxTargets names, is
// structural: no write takes it.
// The hint of a step that names an instance and instances clears the
// instance (not an aggregate it does not have).
func TestG3_BadStepHintNamesTheField(t *testing.T) {
	p, _ := g3Flow(t, func(s string) string {
		return strings.Replace(s, "    instances: [payment, order]\n", "    instance: order\n    instances: [payment, order]\n", 1)
	})
	var hints []string
	for _, pr := range flowProblems(p) {
		if pr.Code == CodeFlowBadStep {
			hints = append(hints, pr.Hint)
		}
	}
	assert.Equal(t, []string{"domainforge flow step edit 'Ordering.PlaceOrder/CapturePayment' --instance ''"}, hints)
}

func TestG3_StructuralCaps(t *testing.T) {
	long := strings.Repeat("n", MaxNameLen+1)
	many := make([]string, MaxTargets+1)
	for i := range many {
		many[i] = "i" + strings.Repeat("x", i%7)
	}
	for _, edit := range []func(*Flow){
		func(f *Flow) { f.Steps[1].Instances = []string{"order", long} },
		func(f *Flow) { f.Steps[1].Failures[0].Instance, f.Steps[1].Failures[0].Instances = long, nil },
		func(f *Flow) { f.Steps[1].Instances = many },
		func(f *Flow) { f.Interruptions[0].Instances = many },
	} {
		p, _ := g3Flow(t, nil)
		edit(p.Contexts[0].Flows[0])
		assert.NotEmpty(t, BlockingProblems(p), "refused")
	}
}

// A step with several instances is settled instance by instance: it
// warns only when none of them can ever be blocked.
func TestG3_FailureUnreachable(t *testing.T) {
	p, _ := loadExample(t)
	assert.Empty(t, unreachableAt(p), "the example: both guards may block")
	order := findObject(p, "Ordering", "Order")
	pay := findObject(p, "Payments", "Payment")
	TransitionKeyed(order.Machines[0], "Placed:PaymentReceived:Paid").Guard = ""
	assert.Empty(t, unreachableAt(p), "the payment's guard can still block it")
	pay.Machines[0].Transitions[0].Guard = ""
	assert.Empty(t, unreachableAt(p), "PlaceOrder's guard leaves the order unsettled")
	TransitionKeyed(order.Machines[0], "Draft:OrderPlaced:Placed").Guard = ""
	assert.Equal(t, []string{"PlaceOrder/PlaceOrder", "PlaceOrder/CapturePayment"}, unreachableAt(p), "neither can: never blocked")
	// An instance named twice settles nothing (for that step and after).
	p.Contexts[0].Flows[0].Steps[1].Instances = []string{"payment", "payment"}
	assert.Equal(t, []string{"PlaceOrder/PlaceOrder"}, unreachableAt(p))
}

// A step with several instances: each instance decides on the values
// before it, all or none; a failure path's event goes to the instances it
// names; an interruption's to the ones it names. Without an expression
// engine (model tests), so with the guards removed: a payment that starts
// Declined cannot take PaymentReceived (core's flow simulate tests run
// the guards).
func TestG3_RunFlow(t *testing.T) {
	ctx := context.Background()
	p, _ := g3Flow(t, nil)
	for _, o := range []*Object{findObject(p, "Ordering", "Order"), findObject(p, "Payments", "Payment")} {
		for _, tr := range o.Machines[0].Transitions {
			tr.Guard = ""
		}
	}
	c, f := placeOrderOf(t, p)
	run := func(in FlowRunInput) FlowRunOutput {
		out, err := RunFlow(ctx, p, nil, c, f, in)
		require.NoError(t, err)
		return out
	}
	states := func(out FlowRunOutput) []string {
		var got []string
		for _, fo := range out.Final {
			for _, m := range fo.Machines {
				got = append(got, fo.Instance+"="+m.State)
			}
		}
		return got
	}

	done := run(FlowRunInput{})
	require.Equal(t, FlowDone, done.End, "%+v", done.Steps)
	assert.Equal(t, []string{"order=Paid", "payment=Captured"}, states(done))
	require.Len(t, done.Steps[1].Instances, 2)
	assert.Equal(t, "payment", done.Steps[1].Instance)
	assert.Equal(t, FlowStepFired, done.Steps[1].Outcome)

	// The payment refuses: the order, which would take it, does not move
	// either; the failure path's event goes to both, as it names them
	// (the declined payment cannot take PaymentDeclined: it stays).
	f.Instances[1].Start = "Declined"
	failed := run(FlowRunInput{})
	assert.Equal(t, FlowFailed, failed.End)
	assert.Equal(t, []string{"order=Cancelled", "payment=Declined"}, states(failed))
	st := failed.Steps[1]
	assert.Equal(t, FlowStepBlocked, st.Outcome)
	require.Len(t, st.Instances, 2)
	for _, m := range st.Instances[1].Machines {
		assert.Equal(t, SimBlocked, m.Outcome, "the order would have fired: all or none")
	}
	assert.Contains(t, st.Instances[1].Note, "the instance payment does not take")
	require.Len(t, st.Failure.Deliveries, 2)
	assert.Equal(t, "order", st.Failure.Deliveries[0].Instance)
	assert.Equal(t, "order", st.Failure.Delivery.Instance)

	// A failure path with one target: the other stays.
	f.Steps[1].Failures[0].Instances, f.Steps[1].Failures[0].Instance = nil, "payment"
	one := run(FlowRunInput{})
	assert.Equal(t, []string{"order=Placed", "payment=Declined"}, states(one))
	assert.Empty(t, one.Steps[1].Failure.Deliveries, "one target: delivery alone")

	// No target: the step's instances, both.
	f.Steps[1].Failures[0].Instance = ""
	both := run(FlowRunInput{})
	assert.Equal(t, []string{"order=Cancelled", "payment=Declined"}, states(both))

	// The interruption names the order: the payment is not delivered to.
	f.Instances[1].Start = ""
	it := run(FlowRunInput{Interrupt: &FlowRunInterrupt{Index: 0, At: 1}})
	assert.Equal(t, FlowInterrupted, it.End)
	require.Len(t, it.Interruption.Deliveries, 1)
	assert.Equal(t, "order", it.Interruption.Deliveries[0].Instance)
	assert.Equal(t, []string{"order=Cancelled", "payment=Pending"}, states(it))
}
