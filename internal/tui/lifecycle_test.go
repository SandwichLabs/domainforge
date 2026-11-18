//go:build !js

package tui

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const customerFile = "contexts/ordering/objects/customer.yaml"

// customerLifecycle gives Ordering.Customer a status field and opens its
// Lifecycle tab (f).
func customerLifecycle(h *harness) {
	h.t.Helper()
	h.selectObject("Ordering", "Customer")
	h.press("enter")
	require.Equal(h.t, "Fields", h.m.curTabName())
	h.press("n")
	h.typ("status")
	h.press("tab")
	h.typ("string")
	h.press("enter")
	h.press("f")
	require.Equal(h.t, "Lifecycle", h.m.curTabName())
	require.True(h.t, h.m.inTab("Lifecycle"))
}

func TestLifecycle_BuildFromNothing(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	customerLifecycle(h)
	assert.Contains(t, h.frame(), "+ add a lifecycle (n)")

	// n on the only row: the lifecycle, on the status field.
	h.press("n")
	assert.Contains(t, h.frame(), "Lifecycle on field")
	h.press("enter")
	require.Nil(t, h.m.form)
	assert.Equal(t, "domainforge machine add 'Ordering.Customer#lifecycle' --field status", h.lastLog())
	assert.Equal(t, "+s:lifecycle", h.m.lcSel, "the cursor waits on the add-a-state row")

	// Two states: the first is initial by default; the second terminal.
	h.press("n")
	h.typ("Active")
	h.press("enter")
	assert.Equal(t, "domainforge machine state add 'Ordering.Customer#lifecycle' Active --initial", h.lastLog())
	assert.Equal(t, "s:lifecycle/Active", h.m.lcSel)
	h.press("n")
	h.typ("Closed")
	h.press("tab", "tab", "space", "enter")
	assert.Equal(t, "domainforge machine state add 'Ordering.Customer#lifecycle' Closed --terminal", h.lastLog())

	// A transition, its event new: it becomes an event object.
	h.press(">")
	assert.Equal(t, "+t:lifecycle", h.m.lcSel)
	h.press("n")
	f := h.frame()
	assert.Contains(t, f, "From ‹ Active ›")
	assert.Contains(t, f, "→ To Closed")
	h.press("tab", "tab")
	h.typ("CustomerClosed")
	h.press("enter")
	assert.Equal(t, "domainforge machine transition add 'Ordering.Customer#lifecycle' Active Closed --event CustomerClosed", h.lastLog())
	assert.Equal(t, "t:lifecycle/Active:CustomerClosed:Closed", h.m.lcSel)
	assert.True(t, h.exists("contexts/ordering/objects/customer-closed.yaml"), "the new event is an event object")
	f = h.frame()
	assert.Contains(t, f, "Active → Closed  on CustomerClosed")

	// I and T toggle the marks of the state under the cursor.
	h.press("<")
	require.Equal(t, "s:lifecycle/Active", h.m.lcSel)
	h.press("T")
	assert.Equal(t, "domainforge machine state edit 'Ordering.Customer#lifecycle/Active' --terminal", h.lastLog())
	h.press("T")
	assert.Equal(t, "domainforge machine state edit 'Ordering.Customer#lifecycle/Active' --terminal=false", h.lastLog())
	assert.Equal(t, "s:lifecycle/Active", h.m.lcSel, "the cursor stays on its state")

	y := h.read(customerFile)
	assert.Contains(t, y, "machines:")
	assert.Contains(t, y, "event: CustomerClosed")
	assert.Zero(t, h.m.snap.errors, "the lifecycle is valid: %v", h.m.snap.problems)

	// d removes the transition, after the confirm.
	h.press(">", "k")
	require.Equal(t, "t:lifecycle/Active:CustomerClosed:Closed", h.m.lcSel)
	h.press("d")
	require.NotNil(t, h.m.confirm)
	assert.Contains(t, h.m.confirm.title, "Delete transition Ordering.Customer#lifecycle/Active:CustomerClosed:Closed?")
	h.press("tab", "enter")
	assert.Equal(t, "domainforge rm 'Ordering.Customer#lifecycle/Active:CustomerClosed:Closed' --kind transition --yes", h.lastLog())
	assert.NotContains(t, h.read(customerFile), "event: CustomerClosed")
}

func TestLifecycle_RowsAreAnchoredByIdentity(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	orderFields(h)
	h.press("f")
	h.press("j", "j") // Draft, Placed, Paid
	require.Equal(t, "s:lifecycle/Paid", h.m.lcSel)
	// Someone adds a state before it on disk: the cursor stays on Paid.
	y := h.read("contexts/ordering/objects/order.yaml")
	y = strings.Replace(y, "      - name: Placed\n", "      - name: Pending\n      - name: Placed\n", 1)
	h.write("contexts/ordering/objects/order.yaml", y)
	h.press("R")
	assert.Equal(t, "s:lifecycle/Paid", h.m.lcSel)
	assert.Equal(t, 3, h.m.lcRow)
}

// The form a write was started from is the only one its result touches:
// the keys typed while it runs wait, then run in order.
func TestLifecycle_HoldReleaseState(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	orderFields(h)
	h.press("f", "<") // Draft
	h.press("n")
	h.typ("OnHold")
	h.hold()
	h.press("enter")
	require.Positive(t, h.m.busy)
	h.press("k", "T") // held: they run after the reload, from the new state's row
	h.release()
	assert.Equal(t, "s:lifecycle/Refunded", h.m.lcSel, "k went up from OnHold, not from where the cursor was")
	assert.Equal(t, "domainforge machine state edit 'Ordering.Order#lifecycle/Refunded' --terminal=false", h.lastLog())
}

func TestRules_AddCaseAndTest(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.selectObject("Ordering", "Customer")
	h.press("enter", "f", "]")
	require.True(t, h.m.inTab("Rules"))
	assert.Contains(t, h.frame(), "+ add a rule (n)")

	h.press("n")
	require.NotNil(t, h.m.form)
	h.typ("size(name) > 0")
	h.press("enter")
	h.typ("A customer has a name")
	h.press("enter", "enter")
	require.Nil(t, h.m.form, "the rule was added")
	assert.Equal(t, `domainforge rule add Ordering.Customer --expression 'size(name) > 0' --message 'A customer has a name'`, h.lastLog())
	id := strings.TrimPrefix(h.m.ruleSel, "r:")
	require.True(t, strings.HasPrefix(id, "R-"), h.m.ruleSel)

	// t without cases says how to add one.
	h.press("t")
	assert.Contains(t, h.m.toast, "no test cases yet")

	h.press("c")
	h.press("ctrl+u")
	h.typ(`{"name": "Ann"}`)
	h.press("enter", "enter", "enter")
	require.Nil(t, h.m.form)
	assert.Equal(t, "domainforge rule case add "+id+` --payload '{"name": "Ann"}' --expect pass`, h.lastLog())

	h.press("t")
	assert.Equal(t, "domainforge rule test "+id, h.lastLog())
	assert.Contains(t, h.frame(), "✓ 1/1 pass")

	// A change to the project makes the result stale: it is not shown.
	h.press("c")
	h.press("ctrl+u")
	h.typ(`{"name": ""}`)
	h.press("enter", "right", "enter", "enter")
	assert.NotContains(t, h.frame(), "1/1 pass")
	assert.Contains(t, h.frame(), "2 cases")
	h.press("t")
	assert.Contains(t, h.frame(), "✓ 2/2 pass")
}

// A rule test's result belongs to the rule it ran for, whatever the cursor
// is on when it lands.
func TestRules_HoldReleaseTest(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.selectObject("Ordering", "Order")
	h.press("enter", "f", "]")
	require.True(t, h.m.inTab("Rules"))
	rows := h.m.ruleRows()
	require.GreaterOrEqual(t, len(rows), 2)
	var withCases string
	for _, r := range rows {
		if r != nil && len(r.Tests) > 0 {
			withCases = r.ID
			break
		}
	}
	if withCases == "" {
		t.Skip("the example's Order has no rule with test cases")
	}
	for strings.TrimPrefix(h.m.ruleSel, "r:") != withCases {
		h.press("j")
	}
	h.hold()
	h.press("t")
	h.press(">") // the add row
	h.release()
	run, ok := h.m.ruleRuns[withCases]
	require.True(t, ok)
	assert.False(t, run.running)
	assert.Equal(t, "+r", h.m.ruleSel, "the cursor moved; the result did not move it")
	assert.NotContains(t, h.m.ruleRuns, "+r")
}

// A run that cannot evaluate the rule (its field is gone) is an error,
// never a pass.
func TestRules_ErroredRunIsNotAPass(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.selectObject("Ordering", "Customer")
	h.press("enter", "f", "]", "n")
	h.typ("size(name) > 0")
	h.press("enter", "enter", "enter")
	id := strings.TrimPrefix(h.m.ruleSel, "r:")
	h.press("c", "ctrl+u")
	h.typ(`{"name": "Ann"}`)
	h.press("enter", "enter", "enter")
	h.press("t")
	require.Contains(t, h.frame(), "✓ 1/1 pass")

	h.write(customerFile, strings.Replace(h.read(customerFile), "size(name) > 0", "size(nosuch) > 0", 1))
	h.press("R")
	require.Equal(t, "r:"+id, h.m.ruleSel)
	h.press("t")
	f := h.frame()
	assert.NotContains(t, f, "pass")
	assert.Contains(t, f, "✖ error")
	assert.True(t, h.m.ruleRuns[id].errored)
}

// A sentence form wider than the pane wraps: the focused field is never
// cut off, and the form's last line stays in view.
func TestLifecycle_SentenceFormWrapsAndStaysInView(t *testing.T) {
	h := newHarness(t, "checkout", 80, 24)
	orderFields(h)
	h.press("f", "<", "n") // the first state: the form opens far below it
	require.NotNil(t, h.m.form)
	h.press("esc", ">", "n", "tab", "tab", "tab")
	h.typ("total.amount > 0")
	f := h.frame()
	assert.Contains(t, f, "if total.amount > 0")
	assert.Contains(t, f, "on: the event")
}
