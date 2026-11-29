//go:build !js

package tui

import (
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/model"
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
	assert.Equal(t, "+s:lifecycle", h.m.lcCur.key, "the cursor waits on the add-a-state row")

	// Two states: the first is initial by default; the second terminal.
	h.press("n")
	h.typ("Active")
	h.press("enter")
	assert.Equal(t, "domainforge machine state add 'Ordering.Customer#lifecycle' Active --initial", h.lastLog())
	assert.Equal(t, "s:lifecycle/Active", h.m.lcCur.key)
	h.press("n")
	h.typ("Closed")
	h.press("tab", "tab", "space", "enter")
	assert.Equal(t, "domainforge machine state add 'Ordering.Customer#lifecycle' Closed --terminal", h.lastLog())

	// A transition, its event new: it becomes an event object, but only
	// through the picker's create row.
	h.press(">")
	assert.Equal(t, "+t:lifecycle", h.m.lcCur.key)
	h.press("n")
	f := h.frame()
	assert.Contains(t, f, "From ‹ Active ›", "From is the initial state")
	assert.Contains(t, f, "→ To choose…", "To is empty until chosen")
	h.press("tab")
	h.typ("Closed")
	h.press("tab")
	h.typ("CustomerClosed")
	h.press("down", "enter")
	assert.Equal(t, "domainforge machine transition add 'Ordering.Customer#lifecycle' Active Closed --event CustomerClosed", h.lastLog())
	assert.Equal(t, "t:lifecycle/Active:CustomerClosed:Closed", h.m.lcCur.key)
	assert.True(t, h.exists("contexts/ordering/objects/customer-closed.yaml"), "the new event is an event object")
	f = h.frame()
	assert.Contains(t, f, "Active → Closed  on CustomerClosed")

	// I and T toggle the marks of the state under the cursor.
	h.press("<")
	require.Equal(t, "s:lifecycle/Active", h.m.lcCur.key)
	h.press("T")
	assert.Equal(t, "domainforge machine state edit 'Ordering.Customer#lifecycle/Active' --terminal", h.lastLog())
	h.press("T")
	assert.Equal(t, "domainforge machine state edit 'Ordering.Customer#lifecycle/Active' --terminal=false", h.lastLog())
	assert.Equal(t, "s:lifecycle/Active", h.m.lcCur.key, "the cursor stays on its state")

	y := h.read(customerFile)
	assert.Contains(t, y, "machines:")
	assert.Contains(t, y, "event: CustomerClosed")
	assert.Zero(t, h.m.snap.errors, "the lifecycle is valid: %v", h.m.snap.problems)

	// d removes the transition, after the confirm.
	h.press(">", "k")
	require.Equal(t, "t:lifecycle/Active:CustomerClosed:Closed", h.m.lcCur.key)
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
	toLifecycle(h)
	h.press("j", "j") // Draft, Placed, Paid
	require.Equal(t, "s:lifecycle/Paid", h.m.lcCur.key)
	// Someone adds a state before it on disk: the cursor stays on Paid.
	y := h.read("contexts/ordering/objects/order.yaml")
	y = strings.Replace(y, "      - name: Placed\n", "      - name: Pending\n      - name: Placed\n", 1)
	h.write("contexts/ordering/objects/order.yaml", y)
	h.press("R")
	assert.Equal(t, "s:lifecycle/Paid", h.m.lcCur.key)
	assert.Equal(t, 3, h.m.lcCur.row)
}

// The form a write was started from is the only one its result touches:
// the keys typed while it runs wait, then run in order.
func TestLifecycle_HoldReleaseState(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	orderFields(h)
	toLifecycle(h)
	h.press("<") // Draft
	h.press("n")
	h.typ("OnHold")
	h.hold()
	h.press("enter")
	require.Positive(t, h.m.busy)
	h.press("k", "T") // held: they run after the reload, from the new state's row
	h.release()
	assert.Equal(t, "s:lifecycle/Refunded", h.m.lcCur.key, "k went up from OnHold, not from where the cursor was")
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
	id := strings.TrimPrefix(h.m.ruleCur.key, "r:")
	require.True(t, strings.HasPrefix(id, "R-"), h.m.ruleCur.key)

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
	assert.Equal(t, "domainforge rule test "+id+" --report", h.lastLog())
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
	h.press("enter")
	toLifecycle(h)
	h.press("]")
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
	for strings.TrimPrefix(h.m.ruleCur.key, "r:") != withCases {
		h.press("j")
	}
	h.hold()
	h.press("t")
	h.press(">") // the add row
	h.release()
	run, ok := h.m.ruleRuns[withCases]
	require.True(t, ok)
	assert.False(t, run.running)
	assert.Equal(t, "+r", h.m.ruleCur.key, "the cursor moved; the result did not move it")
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
	id := strings.TrimPrefix(h.m.ruleCur.key, "r:")
	h.press("c", "ctrl+u")
	h.typ(`{"name": "Ann"}`)
	h.press("enter", "enter", "enter")
	h.press("t")
	require.Contains(t, h.frame(), "✓ 1/1 pass")

	h.write(customerFile, strings.Replace(h.read(customerFile), "size(name) > 0", "size(nosuch) > 0", 1))
	h.press("R")
	require.Equal(t, "r:"+id, h.m.ruleCur.key)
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
	toLifecycle(h)
	h.press("<", "n") // the first state: the form opens far below it
	require.NotNil(t, h.m.form)
	h.press("esc", ">", "n", "tab", "tab", "tab")
	h.typ("total.amount > 0")
	f := h.frame()
	assert.Contains(t, f, "if total.amount > 0")
	assert.Contains(t, f, "on: an event of Ordering")
}

// The event is a picker over the context's events: free text that names
// none of them never creates one; only the "+ create new event" row,
// chosen explicitly, does. Its defaults never depend on the cursor row.
func TestLifecycle_EventPicker(t *testing.T) {
	h := newHarness(t, "checkout", 80, 24)
	orderFields(h)
	toLifecycle(h)
	h.press(">", "n")
	require.NotNil(t, h.m.form)
	vals := h.m.form.values()
	assert.Equal(t, "Draft", vals[0], "From: the initial state")
	assert.Empty(t, vals[1], "To: nothing until chosen")
	assert.Empty(t, vals[2], "on: nothing until chosen")

	// The same keys from another transition row give the same form.
	h.press("esc", "k")
	require.True(t, strings.HasPrefix(h.m.lcCur.key, "t:lifecycle/"), h.m.lcCur.key) // the last transition row
	h.press("n")
	require.NotNil(t, h.m.form)
	assert.Equal(t, vals, h.m.form.values(), "the defaults do not follow the cursor row")

	h.press("tab")
	h.typ("Cancelled")
	h.press("tab")
	before := h.lastLog()

	// A mistyped event: enter does not create it.
	h.typ("Zebra")
	f := h.frame()
	assert.Contains(t, f, "+ create new event Zebra", "the create row is on screen at 80 columns")
	h.press("enter")
	require.NotNil(t, h.m.form, "the form stays open")
	assert.Contains(t, h.m.form.err, "no such event")
	assert.Contains(t, h.frame(), "no such event — choose + create new event")
	assert.Equal(t, before, h.lastLog(), "nothing ran")
	assert.False(t, h.exists("contexts/ordering/objects/zebra.yaml"))

	// A fuzzy match picks the existing event: no new one.
	h.press("ctrl+u")
	h.typ("refund")
	assert.Equal(t, "OrderRefunded", h.m.form.values()[2])
	assert.False(t, h.m.form.field().creating())

	// The create row, chosen: the event object is made.
	h.press("ctrl+u")
	h.typ("Zebra")
	h.press("down")
	require.True(t, h.m.form.field().creating())
	assert.Contains(t, h.frame(), "Zebra (new event)")
	h.press("enter")
	require.Nil(t, h.m.form)
	assert.Equal(t, "domainforge machine transition add 'Ordering.Order#lifecycle' Draft Cancelled --event Zebra", h.lastLog())
	assert.Equal(t, "t:lifecycle/Draft:Zebra:Cancelled", h.m.lcCur.key)
	assert.True(t, h.exists("contexts/ordering/objects/zebra.yaml"))

	// Recent first: the event just used leads the picker.
	h.press("n")
	require.NotNil(t, h.m.form)
	assert.Equal(t, "Zebra", h.m.form.fields[2].choices[0])
}

// enter on a state opens the transition form from that state.
func TestLifecycle_TransitionFromState(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	orderFields(h)
	toLifecycle(h)
	h.press("<", "j") // Placed
	require.Equal(t, "s:lifecycle/Placed", h.m.lcCur.key)
	h.press("enter")
	require.NotNil(t, h.m.form)
	assert.Equal(t, "From", h.m.form.fields[0].label)
	assert.Equal(t, "Placed", h.m.form.values()[0])
	assert.Empty(t, h.m.form.values()[1])
}

// A transition add in flight: the keys typed meanwhile wait and run after
// the reload, from the new transition's row.
func TestLifecycle_HoldReleaseTransition(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	orderFields(h)
	toLifecycle(h)
	h.press(">", "n", "tab")
	h.typ("Refunded")
	h.press("tab")
	h.typ("OrderRefunded")
	h.hold()
	h.press("enter")
	require.Positive(t, h.m.busy)
	h.press("k") // held
	h.release()
	assert.Equal(t, "domainforge machine transition add 'Ordering.Order#lifecycle' Draft Refunded --event OrderRefunded", h.lastLog())
	rows := h.m.lcRows()
	i := slices.IndexFunc(rows, func(r lcRow) bool { return r.key() == "t:lifecycle/Draft:OrderRefunded:Refunded" })
	require.Positive(t, i)
	assert.Equal(t, rows[i-1].key(), h.m.lcCur.key, "k went up from the new transition")
}

// A guard that does not type-check is marked on its row, and its message
// leads the strip while the row is focused.
func TestLifecycle_BadGuardIsMarkedInline(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	orderFields(h)
	toLifecycle(h)
	h.press(">", "n", "tab")
	h.typ("Refunded")
	h.press("tab")
	h.typ("OrderRefunded")
	h.press("tab")
	h.typ("nosuch > 0")
	h.press("enter")
	require.Nil(t, h.m.form, "a semantic error does not block the write")
	require.Equal(t, "t:lifecycle/Draft:OrderRefunded:Refunded", h.m.lcCur.key)
	assert.Positive(t, h.m.snap.errors)
	line := ""
	for _, l := range strings.Split(h.frame(), "\n") {
		if strings.Contains(l, "Draft → Refunded  on") {
			line = l
		}
	}
	require.NotEmpty(t, line)
	assert.Contains(t, line, "✖ Draft → Refunded", "the row carries the mark")
	h.send(toastMsg{seq: h.m.toastSeq})
	strip := h.m.strip(kindObject, 300)
	require.NotEmpty(t, strip)
	assert.Contains(t, stripANSI(strip[0]), "does not type-check", "the focused row's problem leads the strip")
	// Other rows have no mark.
	assert.NotContains(t, h.frame(), "✖ Draft → Placed")
}

// The delete dialog of a state says its transitions are left dangling,
// and they are.
func TestLifecycle_DeleteStateNamesDanglingTransitions(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	orderFields(h)
	toLifecycle(h)
	h.press("<", "j", "j") // Paid
	require.Equal(t, "s:lifecycle/Paid", h.m.lcCur.key)
	h.press("d")
	require.NotNil(t, h.m.confirm)
	body := strings.Join(h.m.confirm.lines, "\n")
	assert.Contains(t, body, "These transitions will point at a missing state:")
	assert.NotContains(t, body, "Also changes")
	h.press("tab", "enter")
	y := h.read("contexts/ordering/objects/order.yaml")
	assert.NotContains(t, y, "      - name: Paid\n")
	assert.Contains(t, y, "event: PaymentReceived", "the transitions are still there")
}

// frameLine is the frame's first line holding sub.
func frameLine(h *harness, sub string) string {
	for _, l := range strings.Split(h.frame(), "\n") {
		if strings.Contains(l, sub) {
			return l
		}
	}
	return ""
}

// A rule row leads with its enforcement glyph (~ extension for a CEL
// expression, ✎ docs only for prose); severity is muted text, never a
// failure glyph; pass and fail show only after t; an expression that does
// not type-check is marked ✖ inline with its message in the strip.
func TestRules_RowShowsEnforcementNotSeverity(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.selectObject("Ordering", "Customer")
	h.press("enter", "f", "]", "n")
	h.typ("size(name) > 0")
	h.press("enter", "enter", "enter")
	cel := strings.TrimPrefix(h.m.ruleCur.key, "r:")
	h.press("n", "enter")
	h.typ("A customer is a real person")
	h.press("enter", "enter")
	prose := strings.TrimPrefix(h.m.ruleCur.key, "r:")
	require.NotEqual(t, cel, prose)
	h.send(toastMsg{seq: h.m.toastSeq})

	l := frameLine(h, cel)
	assert.Contains(t, l, "~ "+cel+" size(name) > 0")
	assert.Contains(t, l, "error  0 cases")
	assert.NotContains(t, l, "✖")
	assert.NotContains(t, l, "✓")
	assert.Contains(t, frameLine(h, prose), "✎ "+prose+" A customer is a real person")

	// A rule that does not type-check: ✖ on its row, its message first in
	// the strip while focused.
	h.press("n")
	h.typ("size(nosuch) > 0")
	h.press("enter", "enter", "enter")
	bad := strings.TrimPrefix(h.m.ruleCur.key, "r:")
	h.send(toastMsg{seq: h.m.toastSeq})
	assert.Contains(t, frameLine(h, bad), "✖ ~ "+bad)
	assert.NotContains(t, frameLine(h, cel), "✖")
	strip := h.m.strip(kindObject, 300)
	require.NotEmpty(t, strip)
	assert.Contains(t, stripANSI(strip[0]), "rule "+bad+" does not type-check")
}

// The ASCII glyph table's enforcement fallbacks: + native, ~ extension,
// d docs.
func TestRules_EnforcementGlyphsASCII(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.m.g = asciiGlyphs
	assert.Equal(t, "+", stripANSI(h.m.enforcementGlyph(model.EnforceNative, false)))
	assert.Equal(t, "~", stripANSI(h.m.enforcementGlyph(model.EnforceExtension, false)))
	assert.Equal(t, "d", stripANSI(h.m.enforcementGlyph(model.EnforceDocs, false)))
}

// The create row follows core's event rule, checked inline before anything
// is sent and shown with core's message: a name that is not one, an object
// that is not an event, a context that does not exist.
func TestLifecycle_CreateRowFollowsCoreRule(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	orderFields(h)
	toLifecycle(h)
	h.press(">", "n")
	require.NotNil(t, h.m.form)
	h.press("tab")
	h.typ("Cancelled")
	h.press("tab")
	before := h.lastLog()
	for typed, want := range map[string]string{
		"Money":        "Money in Ordering is value_object, not an event",
		"Bad Name":     "is not an event name",
		"Nowhere.Gone": "there is no context Nowhere",
	} {
		h.press("ctrl+u")
		h.typ(typed)
		h.press("down")
		require.True(t, h.m.form.field().creating(), typed)
		h.press("enter")
		require.NotNil(t, h.m.form, "the form stays open: %s", typed)
		assert.Contains(t, h.m.form.err, want, typed)
		assert.Equal(t, before, h.lastLog(), "nothing ran: %s", typed)
	}
}

// Domain's Lifecycle tab keeps the transition's row above its guard form.
func TestLifecycle_GuardFormNamesTheTransition(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	orderFields(h)
	toLifecycle(h)
	for range 20 {
		if h.m.lcCur.key == "t:lifecycle/Placed:PaymentReceived:Paid" {
			break
		}
		h.press("j")
	}
	h.press("c")
	require.NotNil(t, h.m.form)
	f := h.frame()
	assert.Contains(t, f, "Placed → Paid  on PaymentReceived")
	assert.Contains(t, f, "λ if")
}
