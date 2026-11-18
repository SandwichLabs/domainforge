//go:build !js

package tui

import (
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

const orderFile = "contexts/ordering/objects/order.yaml"

// toFlows opens Flows (g f) and focuses a panel on the item named name.
func toFlows(h *harness, p int, name string) {
	h.t.Helper()
	if h.m.ws != wsFlows {
		h.press("g", "f")
	}
	h.press(string(rune('1' + p)))
	h.press("<")
	for range 30 {
		if h.m.fw.sel[p].name == name {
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
	assert.Equal(t, "Ordering.Order#lifecycle", h.m.fw.sel[fMachines].name)
	assert.Equal(t, "Draft", h.m.fw.sel[fStates].name, "on the initial state")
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
	assert.Equal(t, "OnHold", h.m.fw.sel[fStates].name, "the cursor is on the new state")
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
	assert.Equal(t, "OnHold:OrderPlaced:Placed", h.m.fw.sel[fTransitions].name)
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
	assert.Equal(t, "Placed:PaymentReceived:Paid", h.m.fw.sel[fTransitions].name)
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
		if h.m.lcSel == "t:lifecycle/Placed:PaymentReceived:Paid" {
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
	assert.NotContains(t, h.read(orderFile), "guard:")
	assert.Equal(t, "t:lifecycle/Placed:PaymentReceived:Paid", h.m.lcSel)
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
	assert.Equal(t, "OnHold", h.m.fw.sel[fStates].name)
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
	assert.Contains(t, f, "└ The card is declined  raises ↯ OrderCancelled")
	h.press(">", "n")
	require.NotNil(t, h.m.form)
	h.typ("ShipOrder")
	h.press("tab")
	h.typ("Warehouse")
	h.press("tab")
	h.typ("Order")
	assert.Equal(t, "Order", h.m.form.fields[2].value())
	h.press("tab")
	h.typ("OrderShipped")
	h.press("tab")
	h.typ("Ship it")
	h.press("enter")
	assert.Equal(t, "domainforge flow step add Ordering.PlaceOrder ShipOrder --actor Warehouse --aggregate Order --event OrderShipped --policy 'Ship it'", h.lastLog())
	assert.Equal(t, "s:ShipOrder", h.m.fw.stepSel)

	h.press("e")
	require.NotNil(t, h.m.form)
	h.press("tab", "tab", "tab", "ctrl+u")
	h.typ("Ship the order")
	h.press("enter")
	assert.Equal(t, "domainforge flow step edit Ordering.PlaceOrder/ShipOrder --policy 'Ship the order'", h.lastLog())

	h.press("F")
	require.NotNil(t, h.m.form)
	h.typ("Out of stock")
	h.press("tab", "tab")
	h.typ("Refund")
	h.press("enter")
	assert.Equal(t, "domainforge flow failure add Ordering.PlaceOrder/ShipOrder --when 'Out of stock' --compensation Refund", h.lastLog())
	assert.Equal(t, "f:ShipOrder\x00Out of stock", h.m.fw.stepSel)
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
	y := strings.Replace(h.read(path), "aggregate: Order\n", "aggregate: Nope\n", 1)
	h.write(path, strings.Replace(y, "    event: PaymentReceived\n", "    event: Gone\n", 1))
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
	assert.Equal(t, "Ordering.Order#lifecycle", h.m.fw.sel[fMachines].name)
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
	require.Equal(t, "s:lifecycle/Placed", h.m.lcSel)
	h.press("f")
	require.Equal(t, wsFlows, h.m.ws)
	assert.Equal(t, fStates, h.m.fw.focus)
	assert.Equal(t, "Placed", h.m.fw.sel[fStates].name)

	// o on a transition: Domain, the Lifecycle tab, on it.
	h.press("3", "j", "j") // Paid:OrderShipped:Shipped
	require.Equal(t, "Paid:OrderShipped:Shipped", h.m.fw.sel[fTransitions].name)
	h.press("enter")
	require.Equal(t, wsFlows, h.m.ws, "enter drills into the main pane")
	require.Equal(t, focusMain, h.m.fw.focus)
	h.press("o")
	require.Equal(t, wsDomain, h.m.ws)
	assert.Equal(t, "Lifecycle", h.m.curTabName())
	assert.Equal(t, "t:lifecycle/Paid:OrderShipped:Shipped", h.m.lcSel)
	assert.Equal(t, wsFlows, h.m.backWS)
	h.press("esc")
	assert.Equal(t, wsFlows, h.m.ws)
	assert.Equal(t, "Paid:OrderShipped:Shipped", h.m.fw.sel[fTransitions].name)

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
	assert.Equal(t, "Paid", h.m.fw.sel[fStates].name)
	assert.Equal(t, 3, h.m.fw.cur[fStates])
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
	assert.Equal(t, "InTransit", h.m.fw.sel[fStates].name)
	assert.Contains(t, h.read(orderFile), "to: InTransit", "transitions follow the rename")
	h.press("d")
	require.NotNil(t, h.m.confirm)
	assert.Contains(t, h.m.confirm.title, "Delete state Ordering.Order#lifecycle/InTransit?")
	h.press("esc")
	assert.Nil(t, h.m.confirm)
}

// The palette lists Flows' verbs for what the keys would act on, with
// their CLI forms, and runs them as the key.
func TestPalette_FlowsVerbs(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toFlows(h, fStates, "Placed")
	h.press(":")
	var labels []string
	for _, it := range h.m.paletteItems() {
		labels = append(labels, it.label+" | "+it.cli)
	}
	all := strings.Join(labels, "\n")
	assert.Contains(t, all, "Add a transition from Ordering.Order#lifecycle/Placed | domainforge machine transition add 'Ordering.Order#lifecycle' Placed '<To>' --event '<Event>'")
	assert.Contains(t, all, "Simulate from Ordering.Order#lifecycle/Placed | domainforge machine simulate 'Ordering.Order#lifecycle' --from Placed --event '<Event>'")
	assert.Contains(t, all, "Rename state Ordering.Order#lifecycle/Placed")
	assert.Contains(t, all, "Go to Flows")
	h.typ("simulate from")
	h.press("enter")
	assert.Nil(t, h.m.pal)
	require.NotNil(t, h.m.form, "it ran x")
	assert.Equal(t, "Next event in Placed", h.m.form.title)
}

// A click on a row focuses its panel and selects it.
func TestMouse_FlowsRows(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.press("g", "f")
	r := h.m.rects[fStates]
	h.send(tea.MouseClickMsg{X: r.x + 4, Y: r.y + 3, Button: tea.MouseLeft}) // the third row: Paid
	assert.Equal(t, fStates, h.m.fw.focus)
	assert.Equal(t, "Paid", h.m.fw.sel[fStates].name)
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
		if h.m.lcSel == "t:lifecycle/Paid:OrderRefunded:Refunded" {
			break
		}
		h.press("j")
	}
	h.press("f")
	require.Equal(t, wsFlows, h.m.ws)
	assert.Equal(t, fTransitions, h.m.fw.focus)
	assert.Equal(t, "Paid:OrderRefunded:Refunded", h.m.fw.sel[fTransitions].name)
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
