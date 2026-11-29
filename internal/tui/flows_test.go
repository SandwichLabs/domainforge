//go:build !js

package tui

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/expr"
	"github.com/SandwichLabs/domainforge/internal/model"
)

const (
	orderFile      = "contexts/ordering/objects/order.yaml"
	placeOrderFile = "contexts/ordering/flows/place-order.yaml"
)

// toFlows opens Flows (g f) and focuses a panel on the item named name.
func toFlows(h *harness, p int, name string) {
	h.t.Helper()
	if h.m.ws != wsFlows {
		h.press("g", "f")
	}
	h.press(string(rune('1' + p)))
	h.press("<")
	for range 30 {
		if h.m.fw.cur[p].key.name == name {
			return
		}
		h.press("j")
	}
	h.t.Fatalf("%s not in [%d]: %v", name, p+1, h.m.fwItems(p))
}

// countingExprs counts the expression scopes made: one per rule check run
// (and per validation).
type countingExprs struct {
	inner model.Expressions
	n     *atomic.Int32
}

func (c countingExprs) NewScope(objs map[string][]model.ExprField) (model.ExprScope, error) {
	c.n.Add(1)
	return c.inner.NewScope(objs)
}

func TestFlows_OpensOnTheFirstMachine(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.press("g", "f")
	require.Equal(t, wsFlows, h.m.ws)
	assert.Equal(t, "Ordering.Order#lifecycle", h.m.fw.cur[fMachines].key.name)
	assert.Equal(t, "Draft", h.m.fw.cur[fStates].key.name, "on the initial state")
	f := h.frame()
	for _, want := range []string{"[1] Machines", "[2] States · Order", "[3] Transitions · Order", "[4] Flows · Ordering",
		"┏━━━━━━━━━┓", "┃ ▸ Draft ┃", "OrderPlaced", "PlaceOrder", " Diagram "} {
		assert.Contains(t, f, want)
	}
	assert.Empty(t, h.m.log, "reading the snapshot runs no command")
}

// n on [2] adds a state, a adds a transition from the focused state: the
// shared lifecycle forms, one core op and one log line each; the cursors
// land on what was made.
func TestFlows_AddStateThenTransitionFromIt(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toFlows(h, fStates, "Placed")
	h.press("n")
	require.NotNil(t, h.m.form)
	assert.Contains(t, h.frame(), "New state of Ordering.Order#lifecycle")
	h.typ("OnHold")
	h.press("enter")
	assert.Equal(t, "domainforge machine state add 'Ordering.Order#lifecycle' OnHold", h.lastLog())
	assert.Equal(t, "OnHold", h.m.fw.cur[fStates].key.name, "the cursor is on the new state")
	assert.Equal(t, fStates, h.m.fw.focus)

	h.press("a")
	require.NotNil(t, h.m.form)
	assert.Equal(t, 1, h.m.form.cur, "From is the focused state: the form starts on To")
	assert.Equal(t, "OnHold", h.m.form.fields[0].value())
	h.typ("Placed")
	h.press("tab")
	h.typ("OrderPlaced")
	h.press("enter")
	assert.Equal(t, "domainforge machine transition add 'Ordering.Order#lifecycle' OnHold Placed --event OrderPlaced", h.lastLog())
	assert.Equal(t, "OnHold:OrderPlaced:Placed", h.m.fw.cur[fTransitions].key.name)
	y := h.read(orderFile)
	assert.Contains(t, y, "- name: OnHold")
	assert.Contains(t, y, "from: OnHold")

	// n on [3] adds a transition from the initial state, as the Lifecycle
	// tab's add row does.
	h.press("3", "n")
	require.NotNil(t, h.m.form)
	assert.Equal(t, "Draft", h.m.form.fields[0].value())
	h.press("esc")
}

// The guard editor type-checks as you type: each pause (a debounce tick)
// runs rule check; typing fast runs one check, and only the latest edit's
// result is shown.
func TestFlows_GuardEditorChecksOncePerPause(t *testing.T) {
	var scopes atomic.Int32
	h := newHarness(t, "checkout", 120, 36, func(o *Options) { o.Deps.Expressions = countingExprs{expr.New(), &scopes} })
	toFlows(h, fTransitions, "Placed:PaymentReceived:Paid")
	h.press("c")
	f := h.m.form
	require.NotNil(t, f)
	fl := f.fields[0]
	require.NotNil(t, fl.check)
	assert.Equal(t, "event.amount == total", fl.in.String())
	assert.Contains(t, h.frame(), "✓ type-checks", "the current guard is checked at once")
	assert.Equal(t, 1, fl.check.runs)

	h.press("ctrl+u")
	h.typ("event.amont == total")
	before := scopes.Load()
	assert.Equal(t, 1, fl.check.runs, "typing alone runs nothing")
	assert.NotContains(t, h.frame(), "type-checks", "the result is for another text: not shown")
	for seq := 1; seq < fl.check.seq; seq++ {
		h.send(exprTickMsg{f: f, fl: fl, seq: seq}) // older pauses: void
	}
	assert.Equal(t, 1, fl.check.runs)
	h.send(exprTickMsg{f: f, fl: fl, seq: fl.check.seq})
	assert.Equal(t, 2, fl.check.runs, "one check for the whole burst")
	assert.Equal(t, int32(1), scopes.Load()-before, "one rule check ran")
	frame := h.frame()
	assert.Contains(t, frame, "✖ undefined field 'amont'")
	assert.Contains(t, frame, "col 6")
	assert.Empty(t, h.m.log, "checks are not logged")

	// A result that lands after a newer edit is dropped.
	h.hold()
	h.typ("x")
	h.send(exprTickMsg{f: f, fl: fl, seq: fl.check.seq})
	h.typ("y")
	h.release()
	assert.False(t, fl.check.current())
	assert.Empty(t, fl.checkLine(h.m.st, h.m.g), "no mark for text that was not checked")

	// Saving is machine transition edit --guard.
	h.press("ctrl+u")
	h.typ("event.amount.amount > 0.0")
	h.press("enter")
	assert.Equal(t, "domainforge machine transition edit 'Ordering.Order#lifecycle/Placed:PaymentReceived:Paid' --guard 'event.amount.amount > 0.0'", h.lastLog())
	assert.Nil(t, h.m.form)
	assert.Contains(t, h.read(orderFile), "guard: event.amount.amount > 0.0")
	assert.Equal(t, "Placed:PaymentReceived:Paid", h.m.fw.cur[fTransitions].key.name)
}

// A write cancels a check in flight; the cancelled check shows nothing.
func TestFlows_WriteCancelsTheCheck(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toFlows(h, fTransitions, "Placed:PaymentReceived:Paid")
	h.press("c", "ctrl+u")
	h.typ("total.amount > 0.0")
	f := h.m.form
	fl := f.fields[0]
	h.hold()
	h.send(exprTickMsg{f: f, fl: fl, seq: fl.check.seq})
	require.True(t, fl.check.busy)
	h.press("enter") // the write starts: the check's context is cancelled
	assert.False(t, fl.check.busy)
	h.release()
	assert.False(t, fl.check.current(), "a cancelled check leaves no mark")
	assert.Equal(t, "domainforge machine transition edit 'Ordering.Order#lifecycle/Placed:PaymentReceived:Paid' --guard 'total.amount > 0.0'", h.lastLog())
}

// The Lifecycle tab's c is the same guard editor.
func TestLifecycle_GuardEditorIsShared(t *testing.T) {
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
	assert.Equal(t, "Guard of Ordering.Order#lifecycle/Placed:PaymentReceived:Paid", h.m.form.title)
	assert.Contains(t, h.frame(), "✓ type-checks")
	h.press("ctrl+u", "enter")
	assert.Equal(t, "domainforge machine transition edit 'Ordering.Order#lifecycle/Placed:PaymentReceived:Paid' --guard ''", h.lastLog())
	assert.NotContains(t, h.read(orderFile), "guard: event.amount == total")
	assert.Contains(t, h.read(orderFile), "guard: size(lines) > 0", "Draft:OrderPlaced:Placed keeps its own")
	assert.Equal(t, "t:lifecycle/Placed:PaymentReceived:Paid", h.m.lcCur.key)
}

// simulateToCancelled runs a simulation from Placed: the object's payload
// in $EDITOR, PaymentReceived with too small an amount (its guard fails),
// then OrderCancelled (it fires).
func simulateToCancelled(h *harness) {
	h.t.Helper()
	toFlows(h, fStates, "Placed")
	h.press("x")
	require.NotNil(h.t, h.m.form, "x opens the picker")
	h.press("esc")
	h.text = `{"total": {"amount": 10, "currency": "EUR"}}`
	h.press("E")
	h.press("enter")
	require.NotNil(h.t, h.m.form)
	require.Equal(h.t, "PaymentReceived", h.m.form.fields[0].value())
	h.press("tab", "ctrl+u")
	h.typ(`{"amount": {"amount": 5, "currency": "EUR"}}`)
	h.press("enter")
	h.press("enter", "down", "enter")
}

func TestFlows_SimulateAGuardFailureThenAPath(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	before := h.read(orderFile)
	simulateToCancelled(h)
	sim := h.m.fw.sim
	require.NotNil(t, sim.out)
	require.Len(t, sim.out.Steps, 2)
	assert.Equal(t, model.SimBlocked, sim.out.Steps[0].Outcome, "the guard failed")
	require.Len(t, sim.out.Steps[0].Candidates, 1)
	assert.Equal(t, "fail", sim.out.Steps[0].Candidates[0].Result)
	assert.Equal(t, model.SimFired, sim.out.Steps[1].Outcome)
	assert.Equal(t, "Cancelled", sim.out.Final)
	f := h.frame()
	assert.Contains(t, f, "now Cancelled ◉ terminal")
	assert.Contains(t, f, "λ event.amount == total  fail")
	assert.Contains(t, f, "✖ ↯ PaymentReceived  blocked in Placed")
	assert.Contains(t, f, "✓ ↯ OrderCancelled  Placed → Cancelled")
	require.Len(t, h.m.log, 1, "one log line per simulation: each step runs the whole history")
	assert.Equal(t, `domainforge machine simulate 'Ordering.Order#lifecycle' --from Placed --event 'PaymentReceived={"amount": {"amount": 5, "currency": "EUR"}}' --event OrderCancelled --object '{"total": {"amount": 10, "currency": "EUR"}}'`, h.lastLog())
	assert.Equal(t, before, h.read(orderFile), "simulating writes nothing")

	// In a terminal state, no event is allowed.
	h.press("enter")
	assert.Nil(t, h.m.form)
	assert.Contains(t, h.m.toast, "No transition leaves Cancelled")
	// backspace takes the last event back.
	h.press("backspace")
	assert.Equal(t, "Placed", h.m.fw.sim.now())
}

// The same event twice sends one payload per step (issue #47): a short
// payment is blocked, then the full one fires.
func TestFlows_SimulateRepeatedEventPayloads(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toFlows(h, fStates, "Placed")
	h.press("x")
	require.NotNil(t, h.m.form, "x opens the picker")
	h.press("esc")
	h.text = `{"total": {"amount": 10, "currency": "EUR"}}`
	h.press("E")
	for _, amount := range []string{"5", "10"} {
		h.press("enter")
		require.NotNil(t, h.m.form)
		require.Equal(t, "PaymentReceived", h.m.form.fields[0].value())
		h.press("tab", "ctrl+u")
		h.typ(`{"amount": {"amount": ` + amount + `, "currency": "EUR"}}`)
		h.press("enter")
	}
	sim := h.m.fw.sim
	require.NotNil(t, sim.out)
	require.Len(t, sim.out.Steps, 2)
	assert.Equal(t, model.SimBlocked, sim.out.Steps[0].Outcome)
	assert.Equal(t, model.SimFired, sim.out.Steps[1].Outcome)
	assert.Equal(t, "Paid", sim.out.Final)
	assert.Equal(t, `domainforge machine simulate 'Ordering.Order#lifecycle' --from Placed --event 'PaymentReceived={"amount": {"amount": 5, "currency": "EUR"}}' --event 'PaymentReceived={"amount": {"amount": 10, "currency": "EUR"}}' --object '{"total": {"amount": 10, "currency": "EUR"}}'`, h.lastLog())
}

// While a step is in flight the keys that pick the next event wait: the
// events allowed depend on the state it reaches.
func TestFlows_SimulateKeysWaitForTheStep(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toFlows(h, fStates, "Paid")
	h.press("x")
	require.Equal(t, "OrderShipped", h.m.form.fields[0].value())
	h.hold()
	h.press("enter") // fire OrderShipped: Paid → Shipped, in flight
	require.True(t, h.m.fw.sim.busy)
	h.press("enter") // the next picker: waits
	assert.Nil(t, h.m.form)
	assert.Len(t, h.m.keybuf, 1)
	h.release()
	require.NotNil(t, h.m.form)
	assert.Equal(t, "Next event in Shipped", h.m.form.title, "the picker is the new state's")
	assert.Equal(t, []string{"OrderDelivered"}, h.m.form.fields[0].choices)
}

// Analysis lists machine analyze's findings; enter goes to the state.
func TestFlows_AnalysisJumpsToTheState(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toFlows(h, fStates, "Paid")
	h.press("n")
	h.typ("OnHold")
	h.press("enter")
	h.press("2", "<") // back on Draft
	h.press("]", "]", "]")
	require.Equal(t, mtAnalysis, h.m.fw.tab)
	an := h.m.analysisShown()
	require.NotNil(t, an, "shown, it loads")
	require.NotEmpty(t, an.probs)
	f := h.frame()
	assert.Contains(t, f, "machine.unreachable_state")
	assert.Contains(t, f, "1 unreachable")
	h.press("l")
	require.Equal(t, "machine.state_mismatch", an.probs[0].Code, "first: the machine's own finding")
	h.press("enter")
	assert.Contains(t, h.m.toast, "about the machine itself")
	h.press("j", "enter") // machine.unreachable_state, of OnHold
	assert.Equal(t, fStates, h.m.fw.focus)
	assert.Equal(t, "OnHold", h.m.fw.cur[fStates].key.name)
}

// The swimlane: n adds a step through object pickers, e edits it, F adds a
// failure, d deletes the failure, then the step.
func TestFlows_StepAddEditFailureDelete(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toFlows(h, fFlows, "Ordering.PlaceOrder")
	h.press("enter")
	require.True(t, h.m.fw.flowShown)
	require.Equal(t, focusMain, h.m.fw.focus)
	f := h.frame()
	assert.Contains(t, f, "└ The order has no lines  → Keep the order in Draft")
	h.press(">", "n")
	require.NotNil(t, h.m.form)
	h.typ("ShipOrder")
	h.press("tab")
	h.typ("Warehouse")
	h.press("tab")
	h.typ("Order")
	assert.Equal(t, "Order", h.m.form.fields[2].value())
	h.press("tab", "tab", "tab") // past Instance and Instances (PlaceOrder declares instances)
	h.typ("OrderShipped")
	h.press("tab")
	h.typ("Ship it")
	h.press("enter")
	assert.Equal(t, "domainforge flow step add Ordering.PlaceOrder ShipOrder --actor Warehouse --aggregate Order --event OrderShipped --policy 'Ship it'", h.lastLog())
	assert.Equal(t, "s:ShipOrder", h.m.fw.stepCur.key)

	h.press("e")
	require.NotNil(t, h.m.form)
	h.press("tab", "tab", "tab", "tab", "tab", "ctrl+u") // Actor Aggregate Instance Instances Event: Policy
	h.typ("Ship the order")
	h.press("enter")
	assert.Equal(t, "domainforge flow step edit Ordering.PlaceOrder/ShipOrder --policy 'Ship the order'", h.lastLog())

	h.press("F")
	require.NotNil(t, h.m.form)
	h.typ("Out of stock")
	h.press("tab", "tab", "tab") // Event, Instances: Compensation
	h.typ("Refund")
	h.press("enter")
	assert.Equal(t, "domainforge flow failure add Ordering.PlaceOrder/ShipOrder --when 'Out of stock' --compensation Refund", h.lastLog())
	assert.Equal(t, "f:ShipOrder\x00Out of stock", h.m.fw.stepCur.key)
	assert.Contains(t, h.frame(), "└ Out of stock  → Refund")

	h.press("d")
	require.NotNil(t, h.m.confirm)
	assert.Contains(t, h.m.confirm.title, `Delete failure "Out of stock" of Ordering.PlaceOrder/ShipOrder?`)
	h.press("tab", "enter")
	assert.Equal(t, "domainforge flow failure rm Ordering.PlaceOrder/ShipOrder 'Out of stock' --yes", h.lastLog())
	for range 10 {
		if r := h.m.stepRowAt(); r != nil && r.step != nil && r.step.Command == "ShipOrder" && r.fail < 0 {
			break
		}
		h.press("k")
	}
	h.press("d")
	require.NotNil(t, h.m.confirm)
	h.press("tab", "enter")
	assert.Equal(t, "domainforge rm Ordering.PlaceOrder/ShipOrder --kind step --yes", h.lastLog())
	assert.NotContains(t, h.read("contexts/ordering/flows/place-order.yaml"), "ShipOrder")
}

// A step naming no object is marked ✖ in its cell.
func TestFlows_BrokenStepReferenceIsMarkedInline(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	path := "contexts/ordering/flows/place-order.yaml"
	y0 := h.read(path)
	y := strings.Replace(y0, "    instance: order\n", "    aggregate: Nope\n", 1) // the step's, not the declared instance's
	y = strings.Replace(y, "    event: PaymentReceived\n", "    event: Gone\n", 1)
	require.Contains(t, y0, "    instance: order\n")
	require.Contains(t, y0, "    event: PaymentReceived\n")
	h.write(path, y)
	h.press("R")
	toFlows(h, fFlows, "Ordering.PlaceOrder")
	h.press("enter")
	f := h.frame()
	assert.Contains(t, f, "✖ Nope")
	assert.Contains(t, f, "✖ ↯ Gone")
	assert.Contains(t, f, "2 steps ✖", "the Flows list marks it too")
}

// Domain's f opens the object's machine in Flows; esc comes back (h and
// left do not leave Flows). o on a transition in Flows goes to it in
// Domain's Lifecycle tab; esc comes back.
func TestFlows_DomainJumpAndBack(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.selectObject("Ordering", "Order")
	h.press("f")
	require.Equal(t, wsFlows, h.m.ws)
	assert.Equal(t, "Ordering.Order#lifecycle", h.m.fw.cur[fMachines].key.name)
	assert.Equal(t, fMachines, h.m.fw.focus)
	assert.Equal(t, wsDomain, h.m.backWS)
	assert.Contains(t, h.frame(), "esc back to Domain")
	h.press("h", "left")
	require.Equal(t, wsFlows, h.m.ws, "only esc leaves Flows")
	assert.Equal(t, wsDomain, h.m.backWS)
	h.press("esc")
	require.Equal(t, wsDomain, h.m.ws)
	assert.Equal(t, -1, h.m.backWS)

	// From the Lifecycle tab's row: that state, focused.
	h.press("enter")
	toLifecycle(h)
	h.press("<", "j") // Placed
	require.Equal(t, "s:lifecycle/Placed", h.m.lcCur.key)
	h.press("f")
	require.Equal(t, wsFlows, h.m.ws)
	assert.Equal(t, fStates, h.m.fw.focus)
	assert.Equal(t, "Placed", h.m.fw.cur[fStates].key.name)

	// o on a transition: Domain, the Lifecycle tab, on it.
	h.press("3", "j", "j") // Paid:OrderShipped:Shipped
	require.Equal(t, "Paid:OrderShipped:Shipped", h.m.fw.cur[fTransitions].key.name)
	h.press("enter")
	require.Equal(t, wsFlows, h.m.ws, "enter drills into the main pane")
	require.Equal(t, focusMain, h.m.fw.focus)
	h.press("o")
	require.Equal(t, wsDomain, h.m.ws)
	assert.Equal(t, "Lifecycle", h.m.curTabName())
	assert.Equal(t, "t:lifecycle/Paid:OrderShipped:Shipped", h.m.lcCur.key)
	assert.Equal(t, wsFlows, h.m.backWS)
	h.press("esc")
	assert.Equal(t, wsFlows, h.m.ws)
	assert.Equal(t, "Paid:OrderShipped:Shipped", h.m.fw.cur[fTransitions].key.name)

	// An object without a lifecycle: f opens its Lifecycle tab to add one.
	h.press("g", "d")
	h.selectObject("Ordering", "Customer")
	h.press("f")
	assert.Equal(t, wsDomain, h.m.ws)
	assert.Equal(t, "Lifecycle", h.m.curTabName())
	assert.Contains(t, h.m.toast, "No lifecycle yet")
}

// Keys typed while a Flows write runs wait, then replay against its
// result: a acts on the state the write made.
func TestFlows_BurstDuringAWrite(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toFlows(h, fStates, "Shipped")
	h.press("n")
	h.typ("OnHold")
	h.hold()
	h.press("enter")
	require.Positive(t, h.m.busy)
	h.press("a")
	h.typ("Placed")
	h.press("tab")
	h.typ("OrderPlaced")
	h.press("enter")
	require.NotNil(t, h.m.form)
	assert.True(t, h.m.form.busy, "held: the state form waits for its write")
	h.release()
	require.Len(t, h.m.log, 2)
	assert.Equal(t, "domainforge machine state add 'Ordering.Order#lifecycle' OnHold", h.m.log[0].line)
	assert.Equal(t, "domainforge machine transition add 'Ordering.Order#lifecycle' OnHold Placed --event OrderPlaced", h.m.log[1].line)
	assert.Empty(t, h.m.keybuf)
}

// Cursors are anchored by identity: a state added before the focused one
// on disk leaves the cursor on it.
func TestFlows_CursorsAreAnchoredByIdentity(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toFlows(h, fStates, "Paid")
	y := h.read(orderFile)
	h.write(orderFile, strings.Replace(y, "      - name: Placed\n", "      - name: Pending\n      - name: Placed\n", 1))
	h.press("R")
	assert.Equal(t, "Paid", h.m.fw.cur[fStates].key.name)
	assert.Equal(t, 3, h.m.fw.cur[fStates].row)
}

// I, T, r and d act on the focused state, through the shared editor.
func TestFlows_MarkRenameDeleteState(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toFlows(h, fStates, "Shipped")
	h.press("T")
	assert.Equal(t, "domainforge machine state edit 'Ordering.Order#lifecycle/Shipped' --terminal", h.lastLog())
	h.press("r", "ctrl+u")
	h.typ("InTransit")
	h.press("enter")
	assert.Equal(t, "domainforge rename 'Ordering.Order#lifecycle/Shipped' InTransit --kind state", h.lastLog())
	assert.Equal(t, "InTransit", h.m.fw.cur[fStates].key.name)
	assert.Contains(t, h.read(orderFile), "to: InTransit", "transitions follow the rename")
	h.press("d")
	require.NotNil(t, h.m.confirm)
	assert.Contains(t, h.m.confirm.title, "Delete state Ordering.Order#lifecycle/InTransit?")
	h.press("esc")
	assert.Nil(t, h.m.confirm)
}

// A click on a row focuses its panel and selects it.
func TestMouse_FlowsRows(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.press("g", "f")
	r := h.m.rects[fStates]
	h.send(tea.MouseClickMsg{X: r.x + 4, Y: r.y + 3, Button: tea.MouseLeft}) // the third row: Paid
	assert.Equal(t, fStates, h.m.fw.focus)
	assert.Equal(t, "Paid", h.m.fw.cur[fStates].key.name)
}

// Flows reads the snapshot: browsing machines, states and transitions in
// Diagram and Table opens no project file; Analysis and Source read once
// per snapshot, and a reload makes them read again.
func TestFlows_ReadsOnlyWhatTheTabShows(t *testing.T) {
	var opens atomic.Int32
	h := newHarness(t, "checkout", 120, 36, func(o *Options) {
		files := o.Deps.Files
		o.Deps.Files = func() (core.Files, error) { opens.Add(1); return files() }
	})
	start := opens.Load()
	h.press("g", "f", "2", "j", "j", "3", "j", "1", "]", "2", "k", "l", "j")
	assert.Equal(t, start, opens.Load(), "Diagram and Table read nothing")
	h.press("]", "]") // Simulate, then Analysis: machine analyze
	analysed := opens.Load()
	assert.Greater(t, analysed, start)
	h.press("]") // Source: object show --source
	shown := opens.Load()
	assert.Greater(t, shown, analysed)
	h.press("[", "]", "[", "j", "k")
	assert.Equal(t, shown, opens.Load(), "cached for the snapshot")
	h.press("R")
	assert.Greater(t, opens.Load(), shown, "a reload makes the shown tab read again")
}

// The Source tab shows the machine's part of its object's file; E opens
// the file in $EDITOR.
func TestFlows_SourceOpensTheFile(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.press("g", "f", "[")
	require.Equal(t, mtSource, h.m.fw.tab)
	f := h.frame()
	assert.Contains(t, f, "contexts/ordering/objects/order.yaml")
	assert.Contains(t, f, "  - name: lifecycle")
	assert.NotContains(t, f, "name: R-001", "only the machine's section")
	h.press("l", "E")
	assert.Equal(t, []string{orderFile + ":0"}, h.edited)
}

// Domain's f from a transition row of the Lifecycle tab focuses that
// transition in Flows.
func TestFlows_FromALifecycleTransitionRow(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	orderFields(h)
	toLifecycle(h)
	for range 20 {
		if h.m.lcCur.key == "t:lifecycle/Paid:OrderRefunded:Refunded" {
			break
		}
		h.press("j")
	}
	h.press("f")
	require.Equal(t, wsFlows, h.m.ws)
	assert.Equal(t, fTransitions, h.m.fw.focus)
	assert.Equal(t, "Paid:OrderRefunded:Refunded", h.m.fw.cur[fTransitions].key.name)
	assert.Contains(t, h.frame(), "┣━OrderRefunded", "the diagram draws it heavy")
}

// The guard's check reads the event chosen in the same form: changing the
// event voids the result shown, and the next pause checks again.
func TestFlows_GuardCheckFollowsTheEvent(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toFlows(h, fStates, "Placed")
	h.press("a")
	h.typ("Paid")
	h.press("tab")
	h.typ("PaymentReceived")
	h.press("tab")
	h.typ("event.amount == total")
	f := h.m.form
	fl := f.fields[3]
	h.send(exprTickMsg{f: f, fl: fl, seq: fl.check.seq})
	require.True(t, fl.check.current())
	assert.Contains(t, h.frame(), "✓ type-checks")
	h.press("shift+tab", "ctrl+u")
	h.typ("OrderCancelled") // its payload has no amount
	assert.False(t, fl.check.current(), "the result was for another event")
	assert.NotContains(t, h.frame(), "type-checks")
	h.send(exprTickMsg{f: f, fl: fl, seq: fl.check.seq})
	assert.Contains(t, h.frame(), "✖ undefined field 'amount'")
}

// A Flows edit form whose project changed on disk asks before saving.
func TestFlows_GuardEditorAsksAfterAChangeOnDisk(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toFlows(h, fTransitions, "Placed:PaymentReceived:Paid")
	h.press("c")
	require.NotNil(t, h.m.form)
	require.True(t, h.m.form.anyChange)
	h.write(customerFile, h.read(customerFile)+"\n")
	h.send(pollTickMsg{})
	require.True(t, h.m.banner)
	h.press("ctrl+u")
	h.typ("total.amount > 0.0")
	h.press("enter")
	require.NotNil(t, h.m.confirm, "it asks first")
	assert.Contains(t, strings.Join(h.m.confirm.lines, " "), "The project changed on disk")
	h.press("esc")
	assert.NotNil(t, h.m.form, "Cancel keeps the form")
	assert.Contains(t, h.read(orderFile), "guard: event.amount == total")
}

// A large machine lays out in one pass with bounded work: 150 states and
// 300 transitions (BenchmarkDiagramLarge measures it).
func bigMachine() *model.DocMachine {
	mc := &model.DocMachine{Name: "lifecycle"}
	tr := true
	for i := range 150 {
		s := &model.DocState{Name: "S" + strconv.Itoa(i)}
		if i == 0 {
			s.Initial = &tr
		}
		mc.States = append(mc.States, s)
	}
	for i := range 300 {
		from, to := i%150, (i*7+1)%150
		mc.Transitions = append(mc.Transitions, &model.DocTransition{From: "S" + strconv.Itoa(from), To: "S" + strconv.Itoa(to), Event: "E" + strconv.Itoa(i%9)})
	}
	return mc
}

func TestDiagram_LargeMachine(t *testing.T) {
	d := layoutDiagram(bigMachine(), unicodeGlyphs, "S3", "")
	assert.Len(t, d.boxes, 150)
	assert.Equal(t, 300, len(d.edgeRow)+len(d.other), "every transition drawn or listed")
}

func BenchmarkDiagramLarge(b *testing.B) {
	mc := bigMachine()
	for b.Loop() {
		layoutDiagram(mc, unicodeGlyphs, "S3", "")
	}
}

// In the main pane's Diagram and Table, j/k move the highlighted state and
// every verb acts on it: d, T, I, r, a and x (and the palette names it),
// never the machine the left panel last focused.
func TestFlows_MainPaneVerbsActOnTheHighlightedState(t *testing.T) {
	for _, tab := range []string{"Diagram", "Table"} {
		t.Run(tab, func(t *testing.T) {
			h := newHarness(t, "checkout", 120, 36)
			h.press("g", "f", "1")
			if tab == "Table" {
				h.press("]")
			}
			h.press("l", "j", "j")
			require.Equal(t, focusMain, h.m.fw.focus)
			require.Equal(t, "Paid", h.m.fw.cur[fStates].key.name)
			assert.Equal(t, fStates, h.m.fwList())
			assert.Equal(t, "Paid:OrderShipped:Shipped", h.m.fw.cur[fTransitions].key.name, "[3] follows the state")
			assert.Equal(t, "Ordering.Order#lifecycle/Paid", h.m.fwRef())

			all := paletteLabels(h)
			assert.Contains(t, all, "Delete state Ordering.Order#lifecycle/Paid | domainforge rm 'Ordering.Order#lifecycle/Paid' --kind state --yes")
			assert.NotContains(t, all, "Delete machine")
			assert.NotContains(t, all, "Edit the guard", "no transition is highlighted")

			h.press("d")
			require.NotNil(t, h.m.confirm)
			assert.Equal(t, "Delete state Ordering.Order#lifecycle/Paid?", h.m.confirm.title)
			h.press("esc")
			h.press("r")
			require.NotNil(t, h.m.form)
			assert.Equal(t, "Rename state Ordering.Order#lifecycle/Paid", h.m.form.title)
			h.press("esc", "a")
			require.NotNil(t, h.m.form)
			assert.Equal(t, "Paid", h.m.form.fields[0].value(), "a: from the highlighted state")
			h.press("esc", "T")
			assert.Equal(t, "domainforge machine state edit 'Ordering.Order#lifecycle/Paid' --terminal", h.lastLog())
			h.press("I")
			assert.Equal(t, "domainforge machine state edit 'Ordering.Order#lifecycle/Paid' --initial", h.lastLog())
			h.press("x")
			require.NotNil(t, h.m.form)
			assert.Equal(t, "Next event in Paid", h.m.form.title)
		})
	}
}

// c acts only on a transition the pane highlights: from [3], or in the
// main pane after arriving from [3]; once j/k moves the state, c says so
// instead of editing a transition that is not shown.
func TestFlows_GuardKeyNeedsAHighlightedTransition(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.press("g", "f", "l", "j", "j", "c")
	assert.Nil(t, h.m.form, "a state is highlighted, not a transition")
	assert.Contains(t, h.m.toast, "Select a transition ([3])")

	toFlows(h, fTransitions, "Placed:PaymentReceived:Paid")
	h.press("l")
	assert.Equal(t, fTransitions, h.m.fwList(), "arrived from [3]: its transition stays highlighted")
	assert.Contains(t, h.frame(), "┣━λ PaymentReceived", "drawn heavy")
	all := paletteLabels(h)
	assert.Contains(t, all, "Edit the guard of Ordering.Order#lifecycle/Placed:PaymentReceived:Paid")
	assert.Contains(t, all, "Delete transition Ordering.Order#lifecycle/Placed:PaymentReceived:Paid")
	h.press("c")
	require.NotNil(t, h.m.form)
	assert.Equal(t, "Guard of Ordering.Order#lifecycle/Placed:PaymentReceived:Paid", h.m.form.title)
	h.press("esc", "d")
	require.NotNil(t, h.m.confirm)
	assert.Equal(t, "Delete transition Ordering.Order#lifecycle/Placed:PaymentReceived:Paid?", h.m.confirm.title)
	h.press("esc")

	// j moves the state: the transition highlight goes, [3] follows.
	h.press("j")
	assert.Equal(t, fStates, h.m.fwList())
	h.press("c")
	assert.Nil(t, h.m.form)
}

// The delete dialogs say what goes with a machine, a flow and a step.
func TestFlows_DeleteSaysWhatGoesWithIt(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.press("g", "f", "1", "d")
	require.NotNil(t, h.m.confirm)
	assert.Equal(t, "Delete machine Ordering.Order#lifecycle?", h.m.confirm.title)
	assert.Equal(t, "Removes 7 states and 8 transitions with it.", h.m.confirm.lines[0])
	h.press("esc", "4", "d")
	require.NotNil(t, h.m.confirm)
	assert.Equal(t, "Removes 2 steps, 2 failure paths and 2 instances with it.", h.m.confirm.lines[0])
	h.press("esc", "enter")
	require.True(t, h.m.fw.flowShown)
	h.press("d")
	require.NotNil(t, h.m.confirm)
	assert.Equal(t, "Delete step Ordering.PlaceOrder/PlaceOrder?", h.m.confirm.title)
	assert.Equal(t, "Removes 1 failure path with it.", h.m.confirm.lines[0])
	h.press("tab", "enter")
	assert.Equal(t, "domainforge rm Ordering.PlaceOrder/PlaceOrder --kind step --yes", h.lastLog())
	assert.NotContains(t, h.read("contexts/ordering/flows/place-order.yaml"), "The order has no lines")

	// A state's transitions are not removed with it: they dangle.
	toFlows(h, fStates, "Shipped")
	h.press("d")
	require.NotNil(t, h.m.confirm)
	assert.True(t, strings.HasPrefix(h.m.confirm.lines[0], "These transitions will point at a missing state: "), h.m.confirm.lines[0])
}

// The guard of a new transition on a new event is checked against the
// event the add will create, with no fields: the live check and validate
// after the save agree.
func TestFlows_GuardOnANewEventAgreesWithValidate(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toFlows(h, fStates, "Placed")
	h.press("a")
	h.typ("Paid")
	h.press("tab")
	h.typ("OrderHeld")
	h.press("down")
	require.True(t, h.m.form.field().creating())
	h.press("tab")
	h.typ("event.amount > 0")
	f := h.m.form
	fl := f.fields[3]
	h.send(exprTickMsg{f: f, fl: fl, seq: fl.check.seq})
	require.True(t, fl.check.current())
	assert.False(t, fl.check.valid)
	assert.Contains(t, h.frame(), "✖ undefined field 'amount'")
	h.press("enter")
	assert.Equal(t, "domainforge machine transition add 'Ordering.Order#lifecycle' Placed Paid --event OrderHeld --guard 'event.amount > 0'", h.lastLog())
	var typeErrs int
	for _, p := range h.m.snap.problems {
		if p.Code == model.CodeRuleTypeError && strings.Contains(p.Location, "Placed:OrderHeld:Paid") {
			typeErrs++
		}
	}
	assert.Equal(t, 1, typeErrs, "validate says what the check said")
}

// A guard pasted over the cap fails fast: the check says so, and so does
// the save (core refuses it before loading anything).
func TestFlows_OversizeGuardFailsFast(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toFlows(h, fTransitions, "Placed:PaymentReceived:Paid")
	h.press("c", "ctrl+u")
	f := h.m.form
	fl := f.fields[0]
	h.send(tea.PasteMsg{Content: "total.amount > 0.0 && " + strings.Repeat("true && ", 600) + "true"})
	h.send(exprTickMsg{f: f, fl: fl, seq: fl.check.seq})
	assert.Contains(t, fl.check.failed, "at most 4096 bytes")
	before := h.read(orderFile)
	h.press("enter")
	require.NotNil(t, h.m.form, "the form stays open with the error")
	assert.Contains(t, h.m.form.err, "at most 4096 bytes")
	assert.Equal(t, before, h.read(orderFile))
}

// A bad object payload from E keeps the events and the payload that
// worked; the error shows in the tab.
func TestFlows_SimulateBadObjectPayloadKeepsTheEvents(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	simulateToCancelled(h)
	sim := &h.m.fw.sim
	require.Len(t, sim.events, 2)
	good := sim.object
	h.text = "[1, 2"
	h.press("E")
	assert.Len(t, sim.events, 2, "the events stay")
	assert.Equal(t, good, sim.object, "the payload that worked is back")
	require.NotEmpty(t, sim.err)
	assert.Equal(t, "Cancelled", sim.now(), "the last good result stands")
	f := h.frame()
	assert.Contains(t, f, "✖ ")
	assert.Contains(t, f, "✓ ↯ OrderCancelled  Placed → Cancelled")

	// With no events yet, E checks the payload at once.
	toFlows(h, fStates, "Paid")
	h.press("x", "esc")
	require.Empty(t, h.m.fw.sim.events)
	h.text = "[1, 2"
	h.press("E")
	assert.Equal(t, good, h.m.fw.sim.object, "x kept the machine's payload; the bad one did not replace it")
	assert.NotEmpty(t, h.m.fw.sim.err)
	h.text = `{"total": {"amount": 12, "currency": "EUR"}}` // E opened the bad text again, to fix
	h.press("E")
	assert.Empty(t, h.m.fw.sim.err)
	assert.Contains(t, h.m.fw.sim.object, `"amount": 12`)
	assert.Contains(t, h.m.toast, "The object's payload is set")
}

// E typed while a step is in flight waits for it, then runs on its
// result: the events and the payload stay consistent.
func TestFlows_SimulateObjectPayloadWaitsForTheStep(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toFlows(h, fStates, "Paid")
	h.press("x")
	h.hold()
	h.press("enter") // OrderShipped, in flight
	require.True(t, h.m.fw.sim.busy)
	h.text = `{"total": {"amount": 10, "currency": "EUR"}}`
	h.press("E")
	assert.Len(t, h.m.keybuf, 1, "E waits")
	h.release()
	sim := h.m.fw.sim
	assert.Empty(t, h.m.keybuf)
	require.Len(t, sim.events, 1)
	require.NotNil(t, sim.out)
	assert.Len(t, sim.out.Steps, 1)
	assert.Equal(t, "Shipped", sim.now())
	assert.Contains(t, sim.object, `"amount": 10`)
	assert.Contains(t, h.lastLog(), "--object")
}

// A guard that cannot be evaluated shows the engine's message whole,
// wrapped in the pane, at every size.
func TestFlows_SimulateGuardErrorIsWrapped(t *testing.T) {
	for _, size := range [][2]int{{120, 36}, {70, 20}} {
		h := newHarness(t, "checkout", size[0], size[1])
		toFlows(h, fStates, "Placed")
		h.press("x")
		require.Equal(t, "PaymentReceived", h.m.form.fields[0].value())
		h.press("enter") // {}: event.amount does not exist
		sim := h.m.fw.sim
		require.NotNil(t, sim.out)
		require.NotEmpty(t, sim.out.Steps[0].Candidates)
		c := sim.out.Steps[0].Candidates[0]
		require.Equal(t, "error", c.Result)
		flat := strings.Join(strings.Fields(h.frame()), " ")
		for _, w := range strings.Fields(c.Error) {
			assert.Contains(t, flat, w, "%dx%d: the message is not cut", size[0], size[1])
		}
	}
}

// The swimlane marks a reference by validate's code and field: ✖ for no
// such object, ⚠ for one of the wrong kind; a failure's event on its own
// row, not the step's event.
func TestFlows_SwimlaneMarksByCodeAndField(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	path := "contexts/ordering/flows/place-order.yaml"
	y0 := h.read(path)
	y := strings.Replace(y0, "    event: OrderPlaced\n", "    event: Order\n", 1) // an aggregate, not an event
	y1 := strings.Replace(y, "        event: Payments.PaymentDeclined\n", "        event: Gone\n", 1)
	y = strings.Replace(y1, "The amount received is not the payment's amount or the order's total", "Declined", 1)
	require.NotEqual(t, y0, y1, "the fixture has these lines")
	h.write(path, y)
	h.press("R")
	var fields []string
	for _, p := range h.m.snap.problems {
		if strings.HasPrefix(p.Code, "flow.") {
			fields = append(fields, p.Code+" "+p.Field)
		}
	}
	assert.ElementsMatch(t, []string{"flow.wrong_kind event", "flow.unknown_object failures/0/event"}, fields)
	toFlows(h, fFlows, "Ordering.PlaceOrder")
	h.press("enter")
	f := h.frame()
	assert.Contains(t, f, "⚠ ↯ Order ")
	assert.Contains(t, f, "raises ✖ ↯ Gone to ◇ order, payment")
	assert.Contains(t, f, "↯ PaymentReceived", "the step's own event is fine")
	assert.NotContains(t, f, "✖ ↯ PaymentReceived")
}

// Both marks for a state that is initial and terminal.
func TestFlows_InitialAndTerminalState(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toFlows(h, fStates, "Delivered")
	h.press("I")
	f := h.frame()
	assert.Contains(t, f, "▸◉ Delivered")
	assert.Contains(t, f, "initial, terminal")
}

// A long state name is cut in the middle in its box: both ends show.
func TestDiagram_LongNamesKeepBothEnds(t *testing.T) {
	assert.Equal(t, "AwaitingC…firmation", truncMid("AwaitingCustomerConfirmation", 19, "…", 1, 2))
	assert.Equal(t, "Short", truncMid("Short", 19, "…", 1, 2))
	got := truncMid("待ち待ち待ち待ち待ち待ち", 9, "…", 1, 2)
	assert.LessOrEqual(t, width(got), 9)
	assert.True(t, strings.HasPrefix(got, "待ち") && strings.HasSuffix(got, "ち"), got)
}

// Keys typed while a Flows step, failure or guard write runs wait and
// replay against its result.
func TestFlows_StepWritesHoldTheKeys(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toFlows(h, fFlows, "Ordering.PlaceOrder")
	h.press("enter", ">", "n")
	h.typ("ShipOrder")
	h.press("tab", "tab", "tab", "tab", "tab", "tab") // to the last field: enter submits
	h.hold()
	h.press("enter") // the step add, in flight
	h.press("e", "tab", "tab", "tab", "tab", "tab", "ctrl+u")
	h.typ("Ship it")
	h.press("enter")
	h.release()
	require.Len(t, h.m.log, 2)
	assert.Equal(t, "domainforge flow step add Ordering.PlaceOrder ShipOrder", h.m.log[0].line)
	assert.Equal(t, "domainforge flow step edit Ordering.PlaceOrder/ShipOrder --policy 'Ship it'", h.m.log[1].line, "e acted on the step just added")

	// rename, then a failure on the renamed step, then delete it.
	h.hold()
	h.press("r", "ctrl+u")
	h.typ("Ship")
	h.press("enter", "F")
	h.typ("Lost")
	h.press("tab", "tab", "tab", "enter", "d", "tab", "enter")
	h.release()
	assert.Empty(t, h.m.keybuf)
	n := len(h.m.log)
	require.GreaterOrEqual(t, n, 5)
	assert.Equal(t, "domainforge rename Ordering.PlaceOrder/ShipOrder Ship --kind step", h.m.log[n-3].line)
	assert.Equal(t, "domainforge flow failure add Ordering.PlaceOrder/Ship --when Lost", h.m.log[n-2].line)
	assert.Equal(t, "domainforge flow failure rm Ordering.PlaceOrder/Ship Lost --yes", h.m.log[n-1].line)

	// The step itself, deleted while the next keys wait.
	h.press("k")
	require.Equal(t, "s:Ship", h.m.fw.stepCur.key)
	h.hold()
	h.press("d", "tab", "enter", "k")
	h.release()
	assert.Equal(t, "domainforge rm Ordering.PlaceOrder/Ship --kind step --yes", h.lastLog())
	assert.NotContains(t, h.read("contexts/ordering/flows/place-order.yaml"), "command: Ship")
}

// A guard save followed at once by more keys: they replay after the save,
// on the transition it saved.
func TestFlows_GuardSaveThenKeys(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toFlows(h, fTransitions, "Placed:PaymentReceived:Paid")
	h.press("c", "ctrl+u")
	h.typ("total.amount > 0.0")
	h.hold()
	h.press("enter", "c")
	h.typ("x")
	h.release()
	require.NotNil(t, h.m.form)
	assert.Equal(t, "Guard of Ordering.Order#lifecycle/Placed:PaymentReceived:Paid", h.m.form.title)
	assert.Equal(t, "total.amount > 0.0x", h.m.form.fields[0].in.String(), "the second c opened the saved guard")
}

// I and T in a burst: each waits for the one before and its reload, so
// none fires from a stale snapshot.
func TestFlows_MarkBurst(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toFlows(h, fStates, "Shipped")
	h.hold()
	h.press("T", "T", "I", "j", "T")
	h.release()
	require.Len(t, h.m.log, 4)
	assert.Equal(t, "domainforge machine state edit 'Ordering.Order#lifecycle/Shipped' --terminal", h.m.log[0].line)
	assert.Equal(t, "domainforge machine state edit 'Ordering.Order#lifecycle/Shipped' --terminal=false", h.m.log[1].line)
	assert.Equal(t, "domainforge machine state edit 'Ordering.Order#lifecycle/Shipped' --initial", h.m.log[2].line)
	assert.Equal(t, "domainforge machine state edit 'Ordering.Order#lifecycle/Delivered' --terminal=false", h.m.log[3].line)
}

// A delete dialog asked for while a reload is in flight opens after it,
// on the element selected when d was pressed.
func TestFlows_ConfirmDuringAReload(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toFlows(h, fStates, "Paid")
	h.hold()
	h.press("R")
	h.press("d", "j")
	h.release()
	require.NotNil(t, h.m.confirm)
	assert.Equal(t, "Delete state Ordering.Order#lifecycle/Paid?", h.m.confirm.title)
	h.press("esc")
}

// refundFlow is a flow with declared instances and interruptions: a step
// on each instance, one naming an instance the flow lacks, one naming
// the aggregate the instances are of (flow.bad_step), and interruptions
// with a fine event, a missing one and white space around the when.
const refundFlow = `name: Refund
description: Two orders, the old one cancelled, the new one placed.
instances:
  - name: old
    aggregate: Order
    start: Placed
  - name: new
    aggregate: Order
  - name: lost
    aggregate: Missing
    start: Nowhere
steps:
  - command: CancelOld
    actor: Support
    instance: old
    event: OrderCancelled
  - command: PlaceNew
    actor: Customer
    instance: new
    event: OrderPlaced
    failures:
      - when: The new order has no lines
        compensation: Keep it in Draft
  - command: Ghost
    instance: ghost
  - command: Plain
    aggregate: Order
interruptions:
  - when: The tab closes
    event: OrderCancelled
    compensation: What is left is listed as incomplete
  - when: ' The card expires '
  - when: The shop closes
    event: Nope
`

// manyInterruptions is refundFlow with one more instance and 60 more
// interruptions, names with newlines and escapes among them.
func manyInterruptions() string {
	var b strings.Builder
	b.WriteString(strings.Replace(refundFlow, "instances:\n", "instances:\n  - name: \"x\\ny\\u001b[2J\"\n    aggregate: Order\n", 1))
	for i := range 60 {
		fmt.Fprintf(&b, "  - when: \"Stop %d\\nnow\\u0007\"\n    event: OrderCancelled\n", i)
	}
	return b.String()
}

const refundPath = "contexts/ordering/flows/refund.yaml"

// toRefund writes refundFlow and opens its swimlane.
func toRefund(h *harness, flow string) {
	h.write(refundPath, flow)
	h.press("R")
	toFlows(h, fFlows, "Ordering.Refund")
	h.press("enter")
}

// The swimlane shows a flow's instances (name, aggregate, start) above
// the steps, a step's instance in place of an aggregate, and the
// interruptions below; each problem is marked on its field, never by
// message text.
func TestFlows_SwimlaneShowsInstancesAndInterruptions(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toRefund(h, refundFlow)
	fields := map[string]bool{}
	for _, p := range h.m.snap.problems {
		if strings.Contains(p.Location, "refund.yaml") {
			fields[p.Code+" "+p.Field] = true
		}
	}
	for _, want := range []string{"flow.unknown_object instances/2/aggregate", "flow.unknown_instance instance",
		"flow.bad_step aggregate", "flow.failure_space interruptions/1/when", "flow.unknown_object interruptions/2/event"} {
		assert.True(t, fields[want], "validate reports %s (got %v)", want, fields)
	}
	f := h.frame()
	assert.Contains(t, f, "Instances")
	assert.Contains(t, f, "◇ old: Order (starts Placed)")
	assert.Contains(t, f, "◇ new: Order (starts initial)")
	assert.Contains(t, f, "◇ lost: ✖ Missing (starts Nowhere)", "an aggregate that names nothing is marked; its start is the aggregate's problem")
	assert.Contains(t, f, "◇ old ")
	assert.Contains(t, f, "✖ ◇ ghost", "an unknown instance is marked in its cell")
	assert.Contains(t, f, "⚠ Order ", "a step naming the instances' aggregate drives its own (flow.bad_step)")
	assert.Contains(t, f, "⌁ interruption: The tab closes  raises ↯ OrderCancelled  → What is left")
	assert.Contains(t, f, "⌁ interruption: ⚠  The card expires")
	assert.Contains(t, f, "⌁ interruption: The shop closes  raises ✖ ↯ Nope")
	// The flow's own problems reach the strip.
	assert.Contains(t, f, "Missing")

	// ASCII stays ASCII.
	h2 := newHarness(t, "checkout", 120, 36, withTheme(ThemeMono, GlyphsASCII))
	toRefund(h2, refundFlow)
	f2 := h2.frame()
	assert.Contains(t, f2, "o old: Order (starts Placed)")
	assert.Contains(t, f2, "% interruption: The tab closes  raises ! OrderCancelled  -> What is l")
	for _, r := range f2 {
		require.Less(t, r, rune(128), "ASCII mode drew %q", r)
	}
}

// Editing a step that names an instance never sends an aggregate it was
// not given, and changing the instance sends only the instance.
func TestFlows_InstanceStepEditSendsOnlyWhatChanged(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toRefund(h, refundFlow)
	// The cursor starts on the first step: CancelOld, on old.
	require.Equal(t, "s:CancelOld", h.m.fw.stepCur.key)
	h.press("e")
	require.NotNil(t, h.m.form)
	labels := []string{}
	for _, fl := range h.m.form.fields {
		labels = append(labels, fl.label)
	}
	assert.Equal(t, []string{"Actor", "Aggregate", "Instance", "Instances", "Event", "Policy"}, labels)
	assert.Equal(t, "", h.m.form.fields[1].value(), "the aggregate stays empty")
	assert.Equal(t, "old", h.m.form.fields[2].value())
	assert.Equal(t, "", h.m.form.fields[3].value(), "it names one instance, not several")
	h.press("tab", "tab", "tab", "tab", "tab") // to Policy
	h.typ("Refund it")
	h.press("enter")
	require.Nil(t, h.m.form)
	assert.Equal(t, "domainforge flow step edit Ordering.Refund/CancelOld --policy 'Refund it'", h.lastLog())
	y := h.read(refundPath)
	assert.Contains(t, y, "instance: old")
	// The write gave the flow and its steps identities: the marks now come
	// by URI fragment, still on their fields.
	require.Contains(t, y, "meta:")
	f := h.frame()
	assert.Contains(t, f, "✖ ◇ ghost")
	assert.Contains(t, f, "◇ lost: ✖ Missing")
	assert.Contains(t, f, "raises ✖ ↯ Nope")
	assert.Contains(t, f, "⚠ Order ")
	assert.Contains(t, f, "Refund                      4 steps ✖")

	// Pick the other instance: only --instance is sent.
	h.press("e", "tab", "tab") // to Instance
	h.typ("new")
	h.press("enter", "enter", "enter", "enter") // Instance, Instances, Event, Policy: submits
	require.Nil(t, h.m.form)
	assert.Equal(t, "domainforge flow step edit Ordering.Refund/CancelOld --instance new", h.lastLog())
	y = h.read(refundPath)
	assert.Contains(t, y, "  - command: CancelOld\n    actor: Support\n    instance: new\n", "no aggregate written")

	// A step naming an instance the flow lacks keeps it unless changed.
	toFlows(h, fFlows, "Ordering.Refund")
	h.press("enter")
	for h.m.fw.stepCur.key != "s:Ghost" {
		h.press("j")
	}
	h.press("e")
	require.NotNil(t, h.m.form)
	assert.Equal(t, "ghost", h.m.form.fields[2].value())
	h.press("tab", "tab", "tab", "tab", "tab")
	h.typ("x")
	h.press("enter")
	assert.Equal(t, "domainforge flow step edit Ordering.Refund/Ghost --policy x", h.lastLog())
}

// A new step of a flow with instances can name one; checkout's flows
// (no instances) keep the form they had.
func TestFlows_NewStepOnAnInstance(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toRefund(h, refundFlow)
	h.press("n")
	require.NotNil(t, h.m.form)
	require.Len(t, h.m.form.fields, 7)
	assert.Equal(t, "Instance", h.m.form.fields[3].label)
	assert.Equal(t, "Instances", h.m.form.fields[4].label)
	h.typ("Finish")
	h.press("tab", "tab", "tab")
	h.typ("new")
	h.press("enter", "enter", "enter", "enter") // Instance, Instances, Event, Policy: submits
	require.Nil(t, h.m.form, "%v", h.m.form)
	assert.Equal(t, "domainforge flow step add Ordering.Refund Finish --instance new", h.lastLog())
	assert.Contains(t, h.read(refundPath), "  - command: Finish\n    instance: new\n")
}

// Names with newlines and escapes are drawn on one line, and many
// interruptions and instances are cut with a "+N more" row so the steps
// keep their rows.
func TestFlows_HostileInstancesAndInterruptions(t *testing.T) {
	var b strings.Builder
	b.WriteString("name: Hostile\ninstances:\n  - name: \"bad\\nname\\u001b[2J\"\n    aggregate: \"Order\\u0007\"\n    start: \"Pla\\nced\"\n")
	for i := range 40 {
		fmt.Fprintf(&b, "  - name: i%d\n    aggregate: Order\n", i)
	}
	b.WriteString("steps:\n  - command: One\n    instance: i0\n  - command: Two\n    instance: \"bad\\nname\\u001b[2J\"\n")
	b.WriteString("  - command: Three\n    instances: [\"bad\\nname\\u001b[2J\", i1]\n    event: OrderPlaced\n    failures:\n      - when: x\n        event: OrderCancelled\n        instances: [\"i\\u0007\\r\", i2]\n")
	b.WriteString("interruptions:\n")
	for i := range 200 {
		fmt.Fprintf(&b, "  - when: \"Stop %d\\r\\nnow\\u001b]0;x\\u0007\"\n    event: OrderCancelled\n", i)
	}
	h := newHarness(t, "checkout", 120, 36)
	h.write("contexts/ordering/flows/hostile.yaml", b.String())
	h.press("R")
	toFlows(h, fFlows, "Ordering.Hostile")
	h.press("enter")
	for _, sz := range [][2]int{{40, 10}, {60, 18}, {80, 24}, {120, 36}, {200, 60}} {
		h.send(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
		f := h.frame() // checks w×h
		assert.NotContains(t, f, "\x1b", "%v", sz)
		assert.NotContains(t, f, "\a", "%v", sz)
	}
	h.send(tea.WindowSizeMsg{Width: 120, Height: 36})
	f := h.frame()
	assert.Contains(t, f, `bad\nname`)
	assert.Contains(t, f, "more")
	assert.Contains(t, f, "One", "the steps keep their rows")
	assert.Contains(t, f, "Two")
	// Several hostile targets, and what a run did at each.
	h.press("x")
	require.NotNil(t, h.m.fw.run.out)
	for _, key := range []string{"s:Three", "f:Three\x00x"} {
		toStepRow(h, key)
		f = h.frame()
		assert.NotContains(t, f, "\x1b", key)
		assert.NotContains(t, f, "\a", key)
		assert.NotContains(t, f, "\r", key)
	}
}

// withFlow is refundFlow whose instances start with values: old with two
// fine ones, new with one fine and one Order lacks
// (flow.with_unknown_field).
func withFlow() string {
	f := strings.Replace(refundFlow, "    start: Placed\n",
		"    start: Placed\n    with:\n      total: {currency: EUR, amount: 5}\n      lines: []\n", 1)
	return strings.Replace(f, "  - name: new\n    aggregate: Order\n",
		"  - name: new\n    aggregate: Order\n    with: {status: null, nope: 1, placedAt: '2026-01-02T03:04:05Z'}\n", 1)
}

// An instance's with: values show read-only on its row, field=value
// sorted by field, a value as compact JSON; a pair with a problem is
// marked on its own field and drawn first; the Run flow form names them
// under the instance's object, and a run sends only what is typed there
// (core applies with: itself).
func TestFlows_InstanceWithShown(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toRefund(h, withFlow())
	fields := map[string]bool{}
	for _, p := range h.m.snap.problems {
		if strings.Contains(p.Location, "refund.yaml") {
			fields[p.Code+" "+p.Field] = true
		}
	}
	require.True(t, fields["flow.with_unknown_field instances/1/with/nope"], "%v", fields)
	require.True(t, fields["flow.with_status instances/1/with/status"], "%v", fields)
	f := h.frame()
	assert.Contains(t, f, `◇ old: Order (starts Placed)  with lines=[], total={"amount":5,"currenc… │`, "cut at the pane's edge")
	assert.Contains(t, f, `◇ new: Order (starts initial)  with ✖ nope=1, ✖ status=null, placedAt="… │`,
		"the marked pairs first, each by its own field")
	h.send(tea.WindowSizeMsg{Width: 200, Height: 50})
	f = h.frame()
	assert.Contains(t, f, `◇ old: Order (starts Placed)  with lines=[], total={"amount":5,"currency":"EUR"} `)
	assert.Contains(t, f, `◇ new: Order (starts initial)  with ✖ nope=1, ✖ status=null, placedAt="2026-01-02T03:04:05Z" `)
	h.send(tea.WindowSizeMsg{Width: 120, Height: 36})

	// The run form names them under the object they seed.
	h.press("p")
	require.NotNil(t, h.m.form)
	subs := map[string]string{}
	for _, fl := range h.m.form.fields {
		subs[fl.label] = fl.sub
	}
	assert.Equal(t, `starts with lines=[], total={"amount":5,"currency":"EUR"}`, subs["object of old"])
	assert.Equal(t, `starts with nope=1, placedAt="2026-01-02T03:04:05Z", status=null`, subs["object of new"])
	assert.Empty(t, subs["object of lost"])
	f = h.frame()
	assert.Contains(t, f, "│ object of old             {}                                               │\n")
	assert.Contains(t, f, "│ object of old             {}                                               │\n╭─ [2] States · Order ────────────── 1/7 ╮│                           starts with lines=[], total={\"amount\":5,\"curren… │", "under its field, cut to the pane")
	h.press("ctrl+u")
	h.typ(`{"lines": [{"x": 1}]}`)
	h.m.form.cur = len(h.m.form.fields) - 1
	h.press("enter")
	require.Nil(t, h.m.form)
	in := h.m.fw.run.in(h.m.fwFlow().c, h.m.fwFlow().f)
	assert.Equal(t, []string{`old={"lines": [{"x": 1}]}`}, in.InstancePayload, "with: is never sent: core applies it under the object")

	// ASCII stays ASCII.
	h2 := newHarness(t, "checkout", 120, 36, withTheme(ThemeMono, GlyphsASCII))
	toRefund(h2, withFlow())
	f2 := h2.frame()
	assert.Contains(t, f2, `o new: Order (starts initial)  with x nope=1, x status=null`)
	h2.press("p")
	for _, r := range h2.frame() {
		require.Less(t, r, rune(128), "ASCII mode drew %q", r)
	}
}

// Hostile with: values (a key with a newline and an escape, a value of a
// megabyte, deep nesting, hundreds of keys) draw on one line, cut, at
// every size, and the run form's line likewise.
func TestFlows_InstanceWithHostile(t *testing.T) {
	var b strings.Builder
	b.WriteString("name: Hostile\ninstances:\n  - name: one\n    aggregate: Order\n    with:\n")
	b.WriteString("      \"bad\\nkey\\u001b[2J\": \"v\\u0007\\r\"\n")
	b.WriteString("      big: \"" + strings.Repeat("é", 100_000) + "\"\n")
	b.WriteString("      deep: " + strings.Repeat("[", 28) + strings.Repeat("]", 28) + "\n")
	for i := range 300 {
		fmt.Fprintf(&b, "      k%03d: {a: [1, 2, {b: \"<&>\"}]}\n", i)
	}
	b.WriteString("steps:\n  - command: One\n    instance: one\n    event: OrderPlaced\n")
	h := newHarness(t, "checkout", 120, 36)
	h.write("contexts/ordering/flows/hostile.yaml", b.String())
	h.press("R")
	toFlows(h, fFlows, "Ordering.Hostile")
	h.press("enter")
	for _, sz := range [][2]int{{40, 10}, {60, 18}, {80, 24}, {120, 36}, {200, 60}} {
		h.send(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
		f := h.frame() // checks w×h
		assert.NotContains(t, f, "\x1b", "%v", sz)
		assert.NotContains(t, f, "\a", "%v", sz)
		assert.NotContains(t, f, "\r", "%v", sz)
	}
	h.send(tea.WindowSizeMsg{Width: 200, Height: 60})
	f := h.frame()
	assert.Contains(t, f, `with ✖ bad\nkey[2J="v\u0007\r", big="ééé`, "a key on one line, its escape dropped; the whole list marked (too large)")
	assert.NotContains(t, f, "k299", "the pairs stop at the pane's edge")
	h.press("p")
	require.NotNil(t, h.m.form)
	sub := h.m.form.fields[0].sub
	assert.Less(t, len(sub), 1200, "the run form's line is cut before it is drawn")
	assert.Contains(t, sub, `big="ééé`)
	f = h.frame()
	assert.NotContains(t, f, "\x1b")
	assert.NotContains(t, f, "\a")
}

// cutJSON writes payload JSON (keys sorted, no HTML escaping) and stops
// at its budget, however large or deep the value.
func TestCutJSON(t *testing.T) {
	for _, tc := range []struct {
		v    any
		want string
	}{
		{nil, "null"},
		{map[string]any{"b": 1, "a": []any{true, "<&>", 2.5}}, `{"a":[true,"<&>",2.5],"b":1}`},
		{[]any{}, "[]"},
		{map[string]any{}, "{}"},
		{int64(-3), "-3"},
	} {
		var b strings.Builder
		cutJSON(&b, tc.v, 1000)
		assert.Equal(t, tc.want, b.String())
	}
	deep := any("x")
	for range 10_000 {
		deep = []any{deep}
	}
	var b strings.Builder
	cutJSON(&b, deep, 128)
	assert.LessOrEqual(t, b.Len(), 129, "stops at the budget, never at the bottom")
	b.Reset()
	cutJSON(&b, strings.Repeat("a", 1<<20), 128)
	assert.LessOrEqual(t, b.Len(), 132)
	assert.Equal(t, `x=[1,2,3]`, withPair("x", []any{1, 2, 3}, "…"))
	assert.Equal(t, `x="`+strings.Repeat("a", 30)+"…", withPair("x", strings.Repeat("a", 1<<20), "…"))
}

// Deleting a flow counts its instances and interruptions with it.
func TestFlows_DeleteFlowCountsInstancesAndInterruptions(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toRefund(h, refundFlow)
	toFlows(h, fFlows, "Ordering.Refund")
	h.press("d")
	require.NotNil(t, h.m.confirm)
	assert.Contains(t, strings.Join(h.m.confirm.lines, "\n"), "1 failure path, 3 instances and 3 interruptions")
}

// x on a flow runs it end to end (flow simulate, one read): the swimlane
// marks each step, the line under it says how it ended; p gives the run's
// payloads in one form and runs again; the log keeps one line, the CLI
// form; nothing is written.
func TestFlows_RunFlowMarksTheSwimlane(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	before := h.read("contexts/ordering/flows/place-order.yaml")
	toFlows(h, fFlows, "Ordering.PlaceOrder")
	h.press("enter")
	h.press("x")
	run := h.m.fw.run
	require.NotNil(t, run.out)
	assert.Equal(t, "failed", run.out.End, "no lines given: the guard errs, the first failure path")
	f := h.frame()
	assert.Contains(t, f, "Run: failed at step 1 (PlaceOrder)")
	assert.Contains(t, f, "✖ Customer")
	assert.Regexp(t, `→ +└ The order has no lines`, f, "the failure path taken is marked in the run column")
	assert.Equal(t, "domainforge flow simulate Ordering.PlaceOrder", h.lastLog())

	h.press("p")
	require.NotNil(t, h.m.form)
	require.Len(t, h.m.form.fields, 4, "the order's and the payment's objects, then each step's payload")
	assert.Equal(t, "object of order", h.m.form.fields[0].label, "a declared instance by its name")
	assert.Equal(t, "object of payment", h.m.form.fields[1].label)
	ten := `{"amount": {"amount": 10, "currency": "EUR"}}`
	for i, v := range []string{`{"lines": [{"quantity": 1, "price": {"amount": 10, "currency": "EUR"}}], "total": {"amount": 10, "currency": "EUR"}}`, ten, "", ten} {
		if i > 0 {
			h.press("tab")
		}
		h.press("ctrl+u")
		h.typ(v)
	}
	h.press("enter")
	run = h.m.fw.run
	require.NotNil(t, run.out)
	assert.Equal(t, "done", run.out.End)
	f = h.frame()
	assert.Contains(t, f, "Run: done")
	assert.Contains(t, f, "✓ Customer")
	assert.Contains(t, f, "✓ Payments")
	assert.Contains(t, f, "now order Paid · payment Captured ◉")
	require.Len(t, h.m.log, 1, "one log line per flow: a run replaces it")
	assert.Equal(t, `domainforge flow simulate Ordering.PlaceOrder --instance-payload 'order={"lines": [{"quantity": 1, "price": {"amount": 10, "currency": "EUR"}}], "total": {"amount": 10, "currency": "EUR"}}' --instance-payload 'payment={"amount": {"amount": 10, "currency": "EUR"}}' --payload 'CapturePayment={"amount": {"amount": 10, "currency": "EUR"}}'`, h.lastLog())
	assert.Equal(t, before, h.read("contexts/ordering/flows/place-order.yaml"), "running writes nothing")

	// The step-by-step simulator is still x on a state.
	toFlows(h, fStates, "Placed")
	h.press("x")
	require.NotNil(t, h.m.form, "x on a state opens the event picker")
	assert.Equal(t, "Next event in Placed", h.m.form.title)
}

// A run is a read: the latest run's result wins. Held, a first run
// (no payloads) is overtaken by a second (with them); the first's result,
// delivered after, is dropped.
func TestFlows_RunFlowLatestWins(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toFlows(h, fFlows, "Ordering.PlaceOrder")
	h.press("enter")
	h.hold()
	h.press("x")
	require.True(t, h.m.fw.run.busy())
	assert.Contains(t, h.frame(), "Running Ordering.PlaceOrder")
	h.m.fw.run.objects["order"] = `{"lines": [{"quantity": 1, "price": {"amount": 10, "currency": "EUR"}}]}`
	h.press("x")
	require.Empty(t, h.m.keybuf, "a run never holds the keys")
	h.release()
	run := h.m.fw.run
	require.NotNil(t, run.out)
	assert.False(t, run.busy())
	assert.Equal(t, "failed", run.out.End)
	assert.Equal(t, 2, run.out.At, "the second run's: the order was placed, the payment had no amount")
	require.Len(t, h.m.log, 1)

	// Another flow shown: its run starts fresh, and the first's marks are
	// not drawn on it.
	assert.Nil(t, h.m.flowRunShown(flowEntry{c: h.m.fwFlow().c, f: &model.DocFlow{Name: "Other"}}))
}

// toPlaceOrderLane opens PlaceOrder's swimlane (the main pane).
func toPlaceOrderLane(h *harness) {
	h.t.Helper()
	toFlows(h, fFlows, "Ordering.PlaceOrder")
	h.press("enter")
}

// A write that lands between a run and its result: the result shows, as
// for an older model ("the model changed since").
func TestFlows_RunFlowWriteBeforeTheResultIsStale(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toPlaceOrderLane(h)
	h.hold()
	h.press("x")
	h.m.snap.stamp += "-changed" // a write's reload landed first
	h.release()
	require.NotNil(t, h.m.fw.run.out)
	assert.Contains(t, h.frame(), "the model changed since: x runs again")
}

// Edits under a held run: a renamed step, a removed step and an edited
// failure's when. The result lands on the same flow (its identity), marks
// only what it ran (by command and when), and says it is stale.
func TestFlows_RunFlowEditsUnderAHeldRun(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toPlaceOrderLane(h)
	h.hold()
	h.press("x")
	h.release() // the run's read lands after the edits below are made on disk
	require.Equal(t, "failed", h.m.fw.run.out.End)
	// Rename the failure's when: the → mark is by when, so it goes.
	src := h.read(placeOrderFile)
	h.write(placeOrderFile, strings.Replace(src, "when: The order has no lines", "when: No lines at all", 1))
	h.press("R")
	f := h.frame()
	assert.NotRegexp(t, `→ +└ No lines at all`, f, "a failure whose when changed is not the one the run took")
	assert.Contains(t, f, "the model changed since")
	// Remove the first step: its mark has no row; the others draw.
	h.write(placeOrderFile, strings.Replace(h.read(placeOrderFile), "  - command: PlaceOrder\n", "  - command: Placed\n", 1))
	h.press("R")
	assert.NotContains(t, h.frame(), "✖ Customer", "a renamed step is not the one the run ran")
}

// A run that errs after a good one clears the good one's marks: they
// describe other inputs.
func TestFlows_RunFlowErrorClearsTheMarks(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toPlaceOrderLane(h)
	h.press("x")
	require.NotNil(t, h.m.fw.run.out)
	h.press("p")
	require.NotNil(t, h.m.form)
	h.press("ctrl+u")
	h.typ(`{"total": "ten"}`)
	h.m.form.cur = len(h.m.form.fields) - 1
	h.press("enter")
	run := h.m.fw.run
	assert.Nil(t, run.out, "the marks go")
	require.NotEmpty(t, run.err)
	f := h.frame()
	assert.NotContains(t, f, "Run: failed")
	assert.NotContains(t, f, "✖ Customer")
	assert.Contains(t, f, "✖ the object of the instance order")
}

// p bumps the run's seq: a run in flight with the inputs before the form
// is dropped, and busy clears with it.
func TestFlows_RunFlowPayloadsDropTheRunInFlight(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toPlaceOrderLane(h)
	h.hold()
	h.press("x")
	require.True(t, h.m.fw.run.busy())
	h.release()
	before := h.m.fw.run.out
	require.NotNil(t, before)
	h.hold()
	h.press("x")
	h.m.fw.run.seq++ // what p does as its form opens
	h.release()
	assert.False(t, h.m.fw.run.busy(), "the dropped result clears busy")
	assert.Same(t, before, h.m.fw.run.out, "the dropped result is not shown")
}

// p submitted after the flow shown changed runs nothing.
func TestFlows_RunFlowPayloadsAfterTheFlowChanged(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toPlaceOrderLane(h)
	h.press("p")
	require.NotNil(t, h.m.form)
	h.m.fw.run.frag = "another" // another flow's run took the slot
	h.m.form.cur = len(h.m.form.fields) - 1
	h.press("enter")
	assert.Contains(t, h.m.toast, "The flow changed: nothing was run")
	assert.Empty(t, h.m.log)
}

// A run is a read: it runs in an archived (read-only) project.
func TestFlows_RunFlowReadOnly(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.m.pj.hereArchived = true
	toPlaceOrderLane(h)
	h.press("x")
	require.NotNil(t, h.m.fw.run.out)
	assert.Equal(t, "failed", h.m.fw.run.out.End)
}

// The form's interruption and failure-path choices reach the ⌁ and →
// marks: an interruption in place of a step, and a second failure path.
func TestFlows_RunFlowChoices(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	src := h.read(placeOrderFile)
	src = strings.Replace(src, "meta:", "interruptions:\n  - when: The customer leaves\n    event: OrderCancelled\nmeta:", 1)
	src = strings.Replace(src, "        compensation: Keep the order in Draft\n", "        compensation: Keep the order in Draft\n      - when: Out of stock\n", 1)
	h.write(placeOrderFile, src)
	h.press("R")
	toPlaceOrderLane(h)
	h.press("p")
	require.NotNil(t, h.m.form)
	n := len(h.m.form.fields)
	require.Equal(t, "failure of PlaceOrder", h.m.form.fields[n-3].label)
	require.Equal(t, "interruption", h.m.form.fields[n-2].label)
	pickChoice(t, h.m.form.fields[n-3], "Out of stock")
	pickChoice(t, h.m.form.fields[n-2], "The customer leaves")
	pickChoice(t, h.m.form.fields[n-1], "CapturePayment")
	h.m.form.cur = n - 1
	h.press("enter")
	run := h.m.fw.run
	require.NotNil(t, run.out, "%v", run.err)
	assert.Equal(t, "failed", run.out.End, "PlaceOrder is blocked before the interruption's step")
	assert.Equal(t, "Out of stock", run.out.Steps[0].Failure.When)
	assert.Regexp(t, `→ +└ Out of stock`, h.frame())
	assert.Contains(t, h.lastLog(), "--failure 'PlaceOrder=Out of stock' --interrupt 'The customer leaves' --interrupt-at CapturePayment")

	// With lines, PlaceOrder fires and the interruption takes step 2's place.
	h.press("p")
	h.press("ctrl+u")
	h.typ(`{"lines": [{"quantity": 1, "price": {"amount": 10, "currency": "EUR"}}]}`)
	h.m.form.cur = len(h.m.form.fields) - 1
	h.press("enter")
	run = h.m.fw.run
	require.NotNil(t, run.out, "%v", run.err)
	assert.Equal(t, "interrupted", run.out.End)
	assert.Contains(t, h.frame(), "⌁")
}

// pickChoice chooses v in a choice field.
func pickChoice(t *testing.T, f *formField, v string) {
	t.Helper()
	i := slices.Index(f.choices, v)
	require.GreaterOrEqual(t, i, 0, "%q not in %v", v, f.choices)
	f.choice = i
}

// targetsFlow names several instances: a step's, a failure path's and an
// interruption's, some of them unknown, and a failure that names both
// instance and instances (flow.bad_target).
const targetsFlow = `name: Targets
instances:
  - name: a
    aggregate: Order
    shared: true
  - name: b
    aggregate: Order
steps:
  - command: Both
    instances: [a, zed]
    event: OrderPlaced
    failures:
      - when: No
        event: OrderCancelled
        instances: [b, nope]
      - when: Twice
        instance: a
        instances: [b]
  - command: Last
    instance: b
    event: OrderCancelled
interruptions:
  - when: Stop
    event: OrderCancelled
    instances: [a, gone]
`

const targetsPath = "contexts/ordering/flows/targets.yaml"

// toTargets writes targetsFlow and opens its swimlane.
func toTargets(h *harness) {
	h.t.Helper()
	h.write(targetsPath, targetsFlow)
	h.press("R")
	toFlows(h, fFlows, "Ordering.Targets")
	h.press("enter")
}

// toStepRow moves the swimlane's cursor to the row key.
func toStepRow(h *harness, key string) {
	h.t.Helper()
	h.press("<")
	for range 20 {
		if h.m.fw.stepCur.key == key {
			return
		}
		h.press("j")
	}
	h.t.Fatalf("no row %q: %v", key, h.m.stepKeys())
}

// The swimlane shows the instances a step, a failure path and an
// interruption name, each name marked by its own field (instances/<j>),
// the whole list by instances (flow.bad_target), and a shared instance.
func TestFlows_SwimlaneShowsTargets(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toTargets(h)
	fields := map[string]bool{}
	for _, p := range h.m.snap.problems {
		if strings.Contains(p.Location, "targets.yaml") {
			fields[p.Code+" "+p.Field] = true
		}
	}
	for _, want := range []string{"flow.unknown_instance instances/1", "flow.unknown_instance failures/0/instances/1",
		"flow.bad_target failures/1/instances", "flow.unknown_instance interruptions/0/instances/1"} {
		assert.True(t, fields[want], "validate reports %s (got %v)", want, fields)
	}
	f := h.frame()
	assert.Contains(t, f, "◇ a: Order (starts initial)  shared")
	assert.NotContains(t, f, "◇ b: Order (starts initial)  shared")
	assert.Contains(t, f, "◇ a, ✖ zed", "each name marked on its own")
	assert.Contains(t, f, "└ No  raises ↯ OrderCancelled to ◇ b, ✖ nope")
	assert.Contains(t, f, "└ Twice to ✖ ◇ a, b", "both named: the list is marked")
	assert.Contains(t, f, "raises ↯ OrderCancelled to ◇ a, ✖ gone", "an interruption's targets")
	// The marks on cells and failure rows are not repeated on the step's
	// lead (a row lead marks only what no cell shows).
	for _, p := range h.m.flowElemProblems(*h.m.fwFlow(), h.m.fwFlow().f.Steps[0]) {
		if p.Code == "flow.unknown_instance" || p.Code == "flow.bad_target" {
			assert.True(t, laneField(p.Field), "%s %s is drawn in its cell", p.Code, p.Field)
		}
	}

	h2 := newHarness(t, "checkout", 120, 36, withTheme(ThemeMono, GlyphsASCII))
	toTargets(h2)
	f2 := h2.frame()
	assert.Contains(t, f2, "o a, x zed")
	for _, r := range f2 {
		require.Less(t, r, rune(128), "ASCII mode drew %q", r)
	}
	for _, sz := range [][2]int{{70, 20}, {80, 24}} {
		h.send(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
		f := h.frame() // w×h
		assert.Contains(t, f, "◇ a, ✖ zed", "%v: the mark is not cut away", sz)
	}
}

// A step names several instances through the Instances field (comma-
// separated): sent only when it changed, in order; emptied, it clears.
func TestFlows_StepInstancesField(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toTargets(h)
	toStepRow(h, "s:Both")
	h.press("e")
	require.NotNil(t, h.m.form)
	require.Equal(t, "Instances", h.m.form.fields[3].label)
	assert.Equal(t, "a, zed", h.m.form.fields[3].value())
	assert.Equal(t, "", h.m.form.fields[2].value(), "no single instance")
	// The same names, typed again: nothing changed.
	h.press("tab", "tab", "tab", "ctrl+u")
	h.typ("a,zed")
	h.press("enter", "enter", "enter")
	require.Nil(t, h.m.form)
	assert.Equal(t, "Nothing changed", h.m.toast)

	h.press("e", "tab", "tab", "tab", "ctrl+u")
	h.typ("b, a")
	h.press("enter", "enter", "enter")
	require.Nil(t, h.m.form, "%v", h.m.form)
	assert.Equal(t, "domainforge flow step edit Ordering.Targets/Both --instances b,a", h.lastLog(), "order matters")
	assert.Contains(t, h.read(targetsPath), "instances: [b, a]")
	assert.Equal(t, "s:Both", h.m.fw.stepCur.key)

	h.press("e", "tab", "tab", "tab", "ctrl+u")
	h.press("enter", "enter", "enter")
	assert.Equal(t, "domainforge flow step edit Ordering.Targets/Both --instances ''", h.lastLog(), "emptied: cleared")
	assert.NotContains(t, h.read(targetsPath), "instances: [b, a]")

	// Both a single instance and several: core refuses, on the form.
	h.press("e", "tab", "tab")
	h.typ("a")
	h.press("tab", "ctrl+u")
	h.typ("a, b")
	h.press("enter", "enter", "enter")
	require.NotNil(t, h.m.form, "refused: the form stays")
	assert.Contains(t, h.m.form.err, "not both")
	h.press("esc")

	// An aggregate picked: core clears the instances.
	h.press("e", "ctrl+u", "tab")
	h.typ("Order")
	h.press("tab", "tab", "tab", "tab", "enter")
	require.Nil(t, h.m.form, "%v", h.m.form)
	assert.Equal(t, "domainforge flow step edit Ordering.Targets/Both --aggregate Order", h.lastLog())
	y := h.read(targetsPath)
	assert.Contains(t, y, "  - command: Both\n    aggregate: Order\n    event: OrderPlaced\n", "no instance or instances left")

	// A new step names several.
	toStepRow(h, "+s")
	h.press("n")
	require.NotNil(t, h.m.form)
	require.Equal(t, "Instances", h.m.form.fields[4].label)
	h.typ("Pair")
	h.press("tab", "tab", "tab", "tab")
	h.typ("a, b")
	h.press("enter", "enter", "enter")
	require.Nil(t, h.m.form, "%v", h.m.form)
	assert.Equal(t, "domainforge flow step add Ordering.Targets Pair --instances a,b", h.lastLog())
	assert.Equal(t, "s:Pair", h.m.fw.stepCur.key)
}

// F names where a failure path's event goes; e (or enter) on a failure
// row edits it with flow failure edit, sending only what changed, and the
// cursor follows the failure by its new when text.
func TestFlows_FailureTargetsAndEdit(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toTargets(h)
	toStepRow(h, "s:Last")
	h.press("F")
	require.NotNil(t, h.m.form)
	require.Len(t, h.m.form.fields, 4)
	assert.Equal(t, "Instances", h.m.form.fields[2].label)
	h.typ("Lost")
	h.press("tab", "tab")
	h.typ("a, b")
	h.press("enter", "enter")
	require.Nil(t, h.m.form, "%v", h.m.form)
	assert.Equal(t, "domainforge flow failure add Ordering.Targets/Last --when Lost --instances a,b", h.lastLog())
	assert.Equal(t, "f:Last\x00Lost", h.m.fw.stepCur.key)

	// e on a failure row edits the failure (not its step); the palette says so.
	toStepRow(h, "f:Both\x00No")
	var labels []string
	for _, c := range h.m.paletteCommands() {
		labels = append(labels, c.label)
	}
	assert.Contains(t, labels, `Edit failure "No" of Ordering.Targets/Both`)
	assert.NotContains(t, labels, "Edit step Ordering.Targets/Both")
	h.press("e")
	require.NotNil(t, h.m.form)
	assert.Equal(t, `Edit failure "No" of Ordering.Targets/Both`, h.m.form.title)
	assert.Equal(t, []string{"No", "OrderCancelled", "b, nope", ""}, h.m.form.values())
	h.press("enter", "enter", "enter", "enter")
	require.Nil(t, h.m.form)
	assert.Equal(t, "Nothing changed", h.m.toast)

	h.press("enter") // enter edits too
	require.NotNil(t, h.m.form)
	h.press("ctrl+u")
	h.typ("Not at all")
	h.press("tab", "tab", "ctrl+u")
	h.typ("a")
	h.press("enter", "enter")
	require.Nil(t, h.m.form, "%v", h.m.form)
	assert.Equal(t, "domainforge flow failure edit Ordering.Targets/Both No --when 'Not at all' --instances a", h.lastLog())
	assert.Equal(t, "f:Both\x00Not at all", h.m.fw.stepCur.key, "the cursor follows the failure by its new when")
	y := h.read(targetsPath)
	assert.Contains(t, y, "      - when: Not at all\n        event: OrderCancelled\n        instance: a\n")

	// Emptied: its event goes to the step's instances again.
	h.press("e", "tab", "tab", "ctrl+u")
	h.press("enter", "enter")
	assert.Equal(t, "domainforge flow failure edit Ordering.Targets/Both 'Not at all' --instances ''", h.lastLog())
	assert.Contains(t, h.read(targetsPath), "      - when: Not at all\n        event: OrderCancelled\n      - when: Twice\n")

	// The step row still edits the step.
	toStepRow(h, "s:Both")
	h.press("e")
	require.NotNil(t, h.m.form)
	assert.Equal(t, "Edit step Ordering.Targets/Both", h.m.form.title)
}

// A failure edit in flight holds the keys typed after it; its result
// closes only the form it started from, and the keys replay against the
// failure as it now is. A refused edit annotates only its own form.
func TestFlows_FailureEditHoldRelease(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toTargets(h)
	toStepRow(h, "f:Both\x00No")
	h.press("e")
	require.NotNil(t, h.m.form)
	first := h.m.form.id
	h.press("ctrl+u")
	h.typ("Gone")
	h.press("tab", "tab", "tab")
	h.typ("Retry")
	h.hold()
	h.press("enter") // the edit, in flight
	h.press("e", "tab", "tab", "tab", "ctrl+u")
	h.typ("Later")
	require.NotEmpty(t, h.m.keybuf, "held behind the write")
	h.release()
	require.NotNil(t, h.m.form, "the replayed e opened a new form")
	assert.NotEqual(t, first, h.m.form.id)
	assert.Empty(t, h.m.form.err, "the first result did not touch the second form")
	assert.Equal(t, `Edit failure "Gone" of Ordering.Targets/Both`, h.m.form.title, "e acted on the failure as the write left it")
	assert.Equal(t, "Later", h.m.form.values()[3])
	assert.Equal(t, "domainforge flow failure edit Ordering.Targets/Both No --when Gone --compensation Retry", h.lastLog())

	// Refused: a when another failure of the step has.
	h.press("shift+tab", "shift+tab", "shift+tab", "ctrl+u") // to When
	h.typ("Twice")
	second := h.m.form.id
	h.hold()
	h.press("enter", "enter", "enter", "enter") // submits on the last
	h.press("x")                                // typed while it is in flight: waits
	require.NotEmpty(t, h.m.keybuf)
	h.release()
	require.NotNil(t, h.m.form, "refused: the form stays")
	assert.Equal(t, second, h.m.form.id)
	assert.NotEmpty(t, h.m.form.err)
	assert.Equal(t, "Laterx", h.m.form.values()[3], "the held key went to the form it was typed in")
	assert.Contains(t, h.read(targetsPath), "      - when: Gone\n")
}

// The run shows, on the row under the cursor, what a step with several
// instances did at each, and where a failure path's event went.
func TestFlows_RunShowsEachInstance(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toPlaceOrderLane(h)
	r := h.m.runFor(*h.m.fwFlow())
	r.objects["order"] = `{"lines": [{"quantity": 1, "price": {"amount": 10, "currency": "EUR"}}], "total": {"amount": 10, "currency": "EUR"}}`
	r.objects["payment"] = `{"amount": {"amount": 10, "currency": "EUR"}}`
	r.payloads["CapturePayment"] = `{"amount": {"amount": 10, "currency": "EUR"}}`
	h.press("x")
	require.NotNil(t, h.m.fw.run.out)
	require.Equal(t, "done", h.m.fw.run.out.End)
	toStepRow(h, "s:CapturePayment")
	f := h.frame()
	assert.Contains(t, f, "◇ payment ↯ Ordering.PaymentReceived: lifecycle Pending → Captured")
	assert.Contains(t, f, "◇ order ↯ PaymentReceived: lifecycle Placed → Paid")

	// A wrong amount: the step is blocked, its failure path's event goes
	// to both instances.
	h.m.fw.run.payloads["CapturePayment"] = `{"amount": {"amount": 3, "currency": "EUR"}}`
	h.press("x")
	require.Equal(t, "failed", h.m.fw.run.out.End)
	step := h.m.fw.run.out.Steps[1]
	require.NotNil(t, step.Failure)
	require.Len(t, step.Failure.Deliveries, 2)
	toStepRow(h, "f:CapturePayment\x00"+h.m.fwFlow().f.Steps[1].Failures[0].When)
	f = h.frame()
	for _, d := range step.Failure.Deliveries {
		assert.Contains(t, f, "◇ "+d.Instance+" ↯ "+d.Event+":", "each delivery on its own line")
	}
}

// Two failure paths with one when (flow.duplicate_failure): each row has
// its own key, and an edit or delete names the failure by its number,
// refused once the project changed since it was shown.
func TestFlows_DuplicateFailureByNumber(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.write(targetsPath, strings.Replace(targetsFlow, "    event: OrderCancelled\ninterruptions:",
		"    event: OrderCancelled\n    failures:\n      - when: Dup\n        compensation: one\n      - when: Dup\n        compensation: two\ninterruptions:", 1))
	h.press("R")
	toFlows(h, fFlows, "Ordering.Targets")
	h.press("enter")
	assert.Contains(t, h.m.stepKeys(), "f:Last\x00Dup")
	toStepRow(h, "f:Last\x00Dup\x00#2")
	h.press("d")
	require.NotNil(t, h.m.confirm)
	h.press("tab", "enter")
	assert.Equal(t, "domainforge flow failure rm Ordering.Targets/Last 2 --yes", h.lastLog())
	y := h.read(targetsPath)
	assert.Contains(t, y, "compensation: one")
	assert.NotContains(t, y, "compensation: two")

	// Shown, then changed behind the view: the number may name another
	// failure now, so the write is refused.
	h.write(targetsPath, strings.Replace(targetsFlow, "    event: OrderCancelled\ninterruptions:",
		"    event: OrderCancelled\n    failures:\n      - when: Dup\n        compensation: one\n      - when: Dup\n        compensation: two\ninterruptions:", 1))
	h.press("R")
	toStepRow(h, "f:Last\x00Dup\x00#2")
	h.press("e", "ctrl+u")
	h.typ("Other")
	h.write(targetsPath, strings.Replace(h.read(targetsPath), "compensation: one", "compensation: uno", 1))
	h.press("enter", "enter", "enter", "enter")
	assert.NotContains(t, h.read(targetsPath), "Other", "refused: the project changed since it was shown")
}
