package model

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
)

// REQ-044: a step's holds and releases (docs/project-behaviour.md, Locks).

// lockFlow is g3Flow (order shared) with PlaceOrder holding the order.
func lockFlow(t *testing.T, edit func(string) string) (*Project, *Flow) {
	t.Helper()
	p, _ := g3Flow(t, func(s string) string {
		s = strings.Replace(s, "    instance: order\n    event: OrderPlaced\n", "    instance: order\n    holds: [order]\n    event: OrderPlaced\n", 1)
		if edit != nil {
			s = edit(s)
		}
		return s
	})
	return p, p.Contexts[0].Flows[0]
}

func TestLocks_LoadSaveRoundTrip(t *testing.T) {
	p, fsys := g3Flow(t, func(s string) string {
		return strings.Replace(s, "    instances: [payment, order]\n    event: PaymentReceived\n",
			"    instances: [payment, order]\n    holds: [order]\n    releases: [order]\n    event: PaymentReceived\n", 1)
	})
	f := p.Contexts[0].Flows[0]
	assert.Equal(t, []string{"order"}, f.Steps[1].Holds)
	assert.Equal(t, []string{"order"}, f.Steps[1].Releases)
	assert.Equal(t, []string{"order"}, f.Steps[1].Locks())
	assert.Equal(t, []string{"payment", "order"}, f.Steps[1].Named())
	assert.Equal(t, []*Instance{f.Instances[0]}, Held(f))
	assert.True(t, IsHeld(f, "order"))
	assert.False(t, IsHeld(f, "payment"))

	_, err := Save(p, fsys, testIDs())
	require.NoError(t, err)
	assert.Contains(t, string(fsys.Files[placeOrderFile]), "    instances: [payment, order]\n    holds: [order]\n    releases: [order]\n    event: PaymentReceived\n")
	ch, err := Plan(p, fsys)
	require.NoError(t, err)
	assert.True(t, ch.Empty(), ops(ch))

	c := Clone(p)
	c.Contexts[0].Flows[0].Steps[1].Holds[0] = "x"
	c.Contexts[0].Flows[0].Steps[1].Releases[0] = "x"
	assert.Equal(t, "order", f.Steps[1].Holds[0], "a clone is deep")
	assert.Equal(t, "order", f.Steps[1].Releases[0])

	// Renaming the instance rewrites them, and lists the step.
	steps, _ := RenameInstance(f, f.Instances[0], "ord")
	assert.Contains(t, steps, f.Steps[1])
	assert.Equal(t, []string{"ord"}, f.Steps[1].Holds)
	assert.Equal(t, []string{"ord"}, f.Steps[1].Releases)
}

func TestLocks_ExportApplyRoundTrips(t *testing.T) {
	p, f := lockFlow(t, nil)
	data, err := EncodeDocument(Export(p))
	require.NoError(t, err)
	text := string(data)
	assert.Contains(t, text, "holds: [order]")
	res := applyDoc(t, p, text)
	assert.Empty(t, res.Updated, "export then apply is a no-op")
	assert.Empty(t, res.Created)

	step := func(body string) string {
		return "contexts:\n  - name: Ordering\n    flows:\n      - name: PlaceOrder\n        steps:\n          - command: PlaceOrder\n" + body
	}
	first := func() *Step { return p.Contexts[0].Flows[0].Steps[0] } // apply works on a copy
	require.Equal(t, f.Steps[0].Holds, first().Holds)
	applyDoc(t, p, step("            actor: Shopper\n"))
	assert.Equal(t, []string{"order"}, first().Holds, "absent keeps")
	applyDoc(t, p, step("            holds: ~\n"))
	assert.Equal(t, []string{"order"}, first().Holds, "null keeps")
	applyDoc(t, p, step("            releases: [order]\n"))
	assert.Equal(t, []string{"order"}, first().Releases, "a list replaces")
	applyDoc(t, p, step("            holds: []\n            releases: []\n"))
	assert.Empty(t, first().Holds, "[] clears")
	assert.Empty(t, first().Releases)
}

func TestLocks_Validate(t *testing.T) {
	cases := []struct {
		name, from, to string
		code, field    string
		sev            contract.Severity
	}{
		{"holds an unknown instance", "    holds: [order]\n", "    holds: [nobody]\n", CodeFlowUnknownInst, "holds/0", contract.SeverityError},
		{"releases an unknown instance", "    holds: [order]\n", "    holds: [order]\n    releases: [nobody]\n", CodeFlowUnknownInst, "releases/0", contract.SeverityError},
		{"holds one twice", "    holds: [order]\n", "    holds: [order, order]\n", CodeFlowBadLock, "holds/1", contract.SeverityError},
		{"holds an unshared instance", "    holds: [order]\n", "    holds: [order, payment]\n", CodeFlowLockUnshared, "holds/1", contract.SeverityWarning},
		{"releases what it does not hold", "    instances: [payment, order]\n    event: PaymentReceived\n",
			"    instances: [payment, order]\n    releases: [order]\n    event: PaymentReceived\n", CodeFlowLockRedundant + "|none", "", ""},
		{"holds what it holds already", "    instances: [payment, order]\n    event: PaymentReceived\n",
			"    instances: [payment, order]\n    holds: [order]\n    event: PaymentReceived\n", CodeFlowLockRedundant, "holds/0", contract.SeverityWarning},
		{"holds and releases its own target", "    holds: [order]\n", "    holds: [order]\n    releases: [order]\n", CodeFlowLockRedundant, "holds/0", contract.SeverityWarning},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p, _ := lockFlow(t, func(s string) string {
				require.Contains(t, s, c.from)
				return strings.Replace(s, c.from, c.to, 1)
			})
			var got []string
			for _, pr := range flowProblems(p) {
				got = append(got, pr.Code+" "+pr.Field+" "+string(pr.Severity))
			}
			if strings.HasSuffix(c.code, "|none") {
				for _, g := range got {
					assert.NotContains(t, g, "flow.lock_", "releasing what an earlier step holds is fine")
				}
				return
			}
			assert.Contains(t, got, c.code+" "+c.field+" "+string(c.sev), "%v", got)
		})
	}
	t.Run("releases with nothing held", func(t *testing.T) {
		p, _ := g3Flow(t, func(s string) string {
			return strings.Replace(s, "    instances: [payment, order]\n    event: PaymentReceived\n",
				"    instances: [payment, order]\n    releases: [order]\n    event: PaymentReceived\n", 1)
		})
		var got []string
		for _, pr := range flowProblems(p) {
			got = append(got, pr.Code+" "+pr.Field)
		}
		assert.Contains(t, got, CodeFlowLockNotHeld+" releases/0")
	})
	t.Run("releases an unshared instance never held", func(t *testing.T) {
		p, _ := g3Flow(t, func(s string) string {
			return strings.Replace(s, "    instances: [payment, order]\n    event: PaymentReceived\n",
				"    instances: [payment, order]\n    releases: [payment]\n    event: PaymentReceived\n", 1)
		})
		var got []string
		for _, pr := range flowProblems(p) {
			got = append(got, pr.Code+" "+pr.Field)
		}
		assert.Contains(t, got, CodeFlowLockNotHeld+" releases/0")
	})
	t.Run("a long name is clipped in the message", func(t *testing.T) {
		long := strings.Repeat("n", MaxNameLen+50) // structural too, and still reported
		p, f := lockFlow(t, nil)
		f.Steps[0].Holds = []string{long, long}
		for _, pr := range flowProblems(p) {
			if pr.Code == CodeFlowBadLock {
				assert.NotContains(t, pr.Message, long)
				return
			}
		}
		t.Fatal("no flow.bad_lock")
	})
	t.Run("hold and release of a non-target says needs it free", func(t *testing.T) {
		p, _ := lockFlow(t, func(s string) string {
			return strings.Replace(s, "    holds: [order]\n", "", 1) + ""
		})
		f := p.Contexts[0].Flows[0]
		f.Steps[0].Instance, f.Steps[0].Holds, f.Steps[0].Releases = "payment", []string{"order"}, []string{"order"}
		for _, pr := range flowProblems(p) {
			assert.NotContains(t, pr.Code, "flow.lock_", "%+v", pr)
		}
	})
	t.Run("a step that only takes a lock drives nothing on purpose", func(t *testing.T) {
		p, f := lockFlow(t, nil)
		f.Steps[0].Instance = ""
		for _, pr := range flowProblems(p) {
			assert.NotEqual(t, CodeFlowBadStep, pr.Code, "%+v", pr)
		}
	})
	t.Run("the flow without locks has none", func(t *testing.T) {
		p, _ := lockFlow(t, nil)
		for _, pr := range flowProblems(p) {
			assert.NotContains(t, pr.Code, "lock", "%+v", pr)
		}
	})
}

// A step that holds a held instance may be refused by another run's
// lock: it settles nothing, one that just completes too.
func TestLocks_FailureUnreachable(t *testing.T) {
	p, _ := loadExample(t)
	p = unguarded(p)
	f := p.Contexts[0].Flows[0]
	f.Steps[0].Event = "" // PlaceOrder just completes: never blocked
	require.Contains(t, unreachableAt(p), "PlaceOrder/PlaceOrder")
	f.Instances[0].Shared = true // order
	f.Steps[0].Instance, f.Steps[0].Holds = "payment", []string{"order"}
	assert.NotContains(t, unreachableAt(p), "PlaceOrder/PlaceOrder", "another run's lock may refuse it")
	f.Instances[0].Shared = false
	assert.Contains(t, unreachableAt(p), "PlaceOrder/PlaceOrder", "an unshared instance has no lock")
}

func TestLocks_StructuralCaps(t *testing.T) {
	long := strings.Repeat("n", MaxNameLen+1)
	many := make([]string, MaxTargets+1)
	for i := range many {
		many[i] = "i" + strings.Repeat("x", i%7)
	}
	for _, edit := range []func(*Flow){
		func(f *Flow) { f.Steps[0].Holds = []string{long} },
		func(f *Flow) { f.Steps[0].Releases = []string{long} },
		func(f *Flow) { f.Steps[0].Holds = many },
		func(f *Flow) { f.Steps[0].Releases = many },
	} {
		p, f := lockFlow(t, nil)
		edit(f)
		assert.NotEmpty(t, BlockingProblems(p), "refused")
	}
}

// One run: a lock is never contended, holding is reported; with Held
// (another run holds the lock throughout) a step that names it is
// refused, and a compensation skips it.
func TestLocks_RunFlow(t *testing.T) {
	ctx := context.Background()
	p, f := lockFlow(t, func(s string) string {
		return strings.Replace(s, "        compensation: Keep the order in Draft\n", "        event: OrderCancelled\n        compensation: Keep the order in Draft\n", 1)
	})
	for _, o := range []*Object{findObject(p, "Ordering", "Order"), findObject(p, "Payments", "Payment")} {
		for _, tr := range o.Machines[0].Transitions {
			tr.Guard = ""
		}
	}
	c := p.Contexts[0]
	run := func(in FlowRunInput) FlowRunOutput {
		out, err := RunFlow(ctx, p, nil, c, f, in)
		require.NoError(t, err)
		return out
	}
	done := run(FlowRunInput{})
	require.Equal(t, FlowDone, done.End, "%+v", done.Steps)
	assert.Equal(t, []string{"order"}, done.Steps[0].Holding)
	assert.Equal(t, []string{"order"}, done.Steps[1].Holding)
	assert.Empty(t, done.Steps[0].Locked)

	refused := run(FlowRunInput{Held: []string{"order"}})
	assert.Equal(t, FlowFailed, refused.End)
	assert.Equal(t, 1, refused.At)
	st := refused.Steps[0]
	assert.Equal(t, FlowStepBlocked, st.Outcome)
	assert.Equal(t, "order", st.Locked)
	assert.Empty(t, st.Holding)
	assert.Contains(t, st.Note, "another run holds the lock of order")
	require.NotNil(t, st.Failure.Delivery)
	assert.Equal(t, "locked", st.Failure.Delivery.Skipped)
	assert.Empty(t, st.Failure.Delivery.Machines)
	for _, fo := range refused.Final {
		if fo.Instance == "order" {
			assert.Equal(t, "Draft", fo.Machines[0].State, "the skipped compensation left it")
		}
	}

	// An interruption skips the held instance too.
	f.Steps[0].Holds = nil
	f.Steps[1].Holds = []string{"order"}
	it := run(FlowRunInput{Held: []string{"order"}, Interrupt: &FlowRunInterrupt{Index: 0, At: 0}})
	assert.Equal(t, FlowInterrupted, it.End)
	require.Len(t, it.Interruption.Deliveries, 1)
	assert.Equal(t, "locked", it.Interruption.Deliveries[0].Skipped)
	// A held instance no machine of which listens to the interruption's
	// event is not listed, locked or not (as an unlocked no-op is not).
	f.Instances[1].Shared = true // payment: no machine takes OrderCancelled
	f.Steps[1].Holds = []string{"order", "payment"}
	quiet := run(FlowRunInput{Held: []string{"payment"}, Interrupt: &FlowRunInterrupt{Index: 0, At: 0}})
	for _, d := range quiet.Interruption.Deliveries {
		assert.NotEqual(t, "payment", d.Instance, "%+v", d)
	}
}

// A flow with many shared instances and many steps that hold them all is
// validated and run in time linear in its size (the held set is worked out
// once per flow, never per step and name).
func TestLocks_ManyLocksBomb(t *testing.T) {
	p, f := lockFlow(t, nil)
	var names []string
	for i := range MaxTargets {
		n := fmt.Sprintf("x%d", i)
		names = append(names, n)
		f.Instances = append(f.Instances, &Instance{Name: n, Aggregate: "Order", Shared: true})
	}
	for i := range 2000 {
		f.Steps = append(f.Steps, &Step{Command: fmt.Sprintf("S%d", i), Holds: names, Releases: names})
	}
	probs := flowProblems(p)
	n := 0
	for _, pr := range probs {
		if pr.Code == CodeFlowLockNotHeld {
			n++
		}
	}
	assert.Zero(t, n, "each step releases what it holds")
	assert.Len(t, HeldNames(f), MaxTargets+1, "order and the 64")
}
