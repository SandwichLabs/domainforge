//go:build !js

package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/model"
)

// paletteLabels are the palette's commands for what is focused, with their
// keys.
func paletteLabels(h *harness) string {
	h.t.Helper()
	h.press(":")
	var labels []string
	for _, it := range h.m.paletteItems() {
		labels = append(labels, it.label+" | "+it.cli)
	}
	h.press("esc")
	return strings.Join(labels, "\n")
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
			require.Equal(t, "Paid", h.m.fw.sel[fStates].name)
			assert.Equal(t, fStates, h.m.fwList())
			assert.Equal(t, "Paid:OrderShipped:Shipped", h.m.fw.sel[fTransitions].name, "[3] follows the state")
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
	assert.Equal(t, "Removes 7 states and 7 transitions with it.", h.m.confirm.lines[0])
	h.press("esc", "4", "d")
	require.NotNil(t, h.m.confirm)
	assert.Equal(t, "Removes 2 steps and 2 failure paths with it.", h.m.confirm.lines[0])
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
	y := h.read(path)
	y = strings.Replace(y, "    event: OrderPlaced\n", "    event: Order\n", 1) // an aggregate, not an event
	y = strings.Replace(y, "        event: OrderCancelled\n", "        event: Gone\n", 1)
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
	assert.Contains(t, f, "raises ✖ ↯ Gone")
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

// Domain's Lifecycle tab keeps the transition's row above its guard form.
func TestLifecycle_GuardFormNamesTheTransition(t *testing.T) {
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
	f := h.frame()
	assert.Contains(t, f, "Placed → Paid  on PaymentReceived")
	assert.Contains(t, f, "λ if")
}

// A long state name is cut in the middle in its box: both ends show.
func TestDiagram_LongNamesKeepBothEnds(t *testing.T) {
	assert.Equal(t, "AwaitingC…firmation", truncMid("AwaitingCustomerConfirmation", 19, "…", 1, 2))
	assert.Equal(t, "Short", truncMid("Short", 19, "…", 1, 2))
	got := truncMid("待ち待ち待ち待ち待ち待ち", 9, "…", 1, 2)
	assert.LessOrEqual(t, width(got), 9)
	assert.True(t, strings.HasPrefix(got, "待ち") && strings.HasSuffix(got, "ち"), got)
}

// esc followed at once by a key arrives as alt+key: it is esc, then the
// key, held in order like any input.
func TestKeys_AltKeyIsEscThenTheKey(t *testing.T) {
	h := newHarness(t, "checkout", 70, 20)
	h.press("g", "f", "l")
	require.Equal(t, focusMain, h.m.fw.focus)
	h.send(tea.KeyPressMsg{Code: '2', Mod: tea.ModAlt})
	assert.Equal(t, wsFlows, h.m.ws)
	assert.Equal(t, fStates, h.m.fw.focus, "esc left the main pane, 2 focused States")

	// Held behind a write (no form), it replays as esc then the key.
	h.press("l")
	h.hold()
	h.press("T") // a mark, in flight
	h.send(tea.KeyPressMsg{Code: '3', Mod: tea.ModAlt})
	assert.Len(t, h.m.keybuf, 1)
	h.release()
	assert.Equal(t, fTransitions, h.m.fw.focus)
	assert.Equal(t, wsFlows, h.m.ws, "no jump to go back from")
}

// With a form capturing input, alt+key never cancels it or runs a verb:
// alt+backspace deletes a word, alt+left/right (b/f) move by word, any
// other alt+key is ignored. The palette and the confirm dialog likewise.
func TestKeys_AltKeyInAFormEditsByWord(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toFlows(h, fTransitions, "Placed:PaymentReceived:Paid")
	h.press("c")
	f := h.m.form
	require.NotNil(t, f)
	in := &f.fields[0].in
	for _, k := range []tea.KeyPressMsg{{Code: 'd', Mod: tea.ModAlt}, {Code: 't', Mod: tea.ModAlt | tea.ModShift, ShiftedCode: 'T'}, {Code: 'i', Mod: tea.ModAlt}} {
		h.send(k)
	}
	require.Same(t, f, h.m.form, "the form stays open")
	assert.Nil(t, h.m.confirm, "no Delete transition dialog")
	assert.Equal(t, "event.amount == total", in.String(), "ignored")
	h.send(tea.KeyPressMsg{Code: tea.KeyLeft, Mod: tea.ModAlt})
	assert.Equal(t, len("event.amount == "), in.pos)
	h.send(tea.KeyPressMsg{Code: 'b', Mod: tea.ModAlt})
	assert.Equal(t, len("event.amount "), in.pos)
	h.send(tea.KeyPressMsg{Code: 'f', Mod: tea.ModAlt})
	assert.Equal(t, len("event.amount =="), in.pos)
	h.send(tea.KeyPressMsg{Code: tea.KeyRight, Mod: tea.ModAlt})
	assert.Equal(t, len("event.amount == total"), in.pos)
	h.send(tea.KeyPressMsg{Code: tea.KeyBackspace, Mod: tea.ModAlt})
	assert.Equal(t, "event.amount == ", in.String())
	h.press("esc")
	assert.Empty(t, h.m.log, "nothing was written")

	// New state: alt+backspace drops a word, not the form.
	h.press("2", "n")
	h.typ("On Hold")
	h.send(tea.KeyPressMsg{Code: tea.KeyBackspace, Mod: tea.ModAlt})
	require.NotNil(t, h.m.form)
	assert.Equal(t, "On ", h.m.form.fields[0].in.String())
	h.press("esc")

	// The palette keeps its query; the dialog stays.
	h.press(":")
	h.typ("simulate from")
	h.send(tea.KeyPressMsg{Code: '2', Mod: tea.ModAlt})
	require.NotNil(t, h.m.pal)
	h.send(tea.KeyPressMsg{Code: tea.KeyBackspace, Mod: tea.ModAlt})
	assert.Equal(t, "simulate ", h.m.pal.in.String())
	h.press("esc", "d")
	require.NotNil(t, h.m.confirm)
	h.send(tea.KeyPressMsg{Code: 'y', Mod: tea.ModAlt})
	require.NotNil(t, h.m.confirm, "alt+key neither confirms nor cancels")
	h.press("esc")
	assert.Empty(t, h.m.log)
}

// An esc (or alt+key) typed while a form's write is in flight was aimed at
// that form: when it replays after the write closed it, it is dropped, so
// it cannot leave the workspace or run a verb. Other keys replay as before.
func TestKeys_EscForAClosedFormIsDropped(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.selectObject("Ordering", "Order")
	h.press("f", "2", "n")
	require.Equal(t, wsDomain, h.m.backWS)
	h.typ("OnHold")
	h.hold()
	h.press("enter", "esc")
	h.send(tea.KeyPressMsg{Code: 'd', Mod: tea.ModAlt})
	h.press("k")
	h.release()
	assert.Equal(t, wsFlows, h.m.ws, "the esc was for the form: dropped")
	assert.Nil(t, h.m.confirm, "so was alt+d")
	assert.Equal(t, "Refunded", h.m.fw.sel[fStates].name, "k replayed: from OnHold, the state before it")
	assert.Empty(t, h.m.keybuf)

	// A form opened by a held key gets the esc typed after it.
	h.hold()
	h.press("T", "n", "esc")
	h.release()
	assert.Nil(t, h.m.form, "esc closed the new form")
	assert.Equal(t, wsFlows, h.m.ws)
}

// esc leaves Flows only for where a jump came from, and only from a panel:
// from the main pane it goes to the panel first.
func TestKeys_EscLeavesFlowsOnlyFromAPanelAfterAJump(t *testing.T) {
	h := newHarness(t, "checkout", 70, 20)
	h.press("g", "f", "2", "esc")
	assert.Equal(t, wsFlows, h.m.ws, "g f is no jump: esc stays")
	h.press("g", "d")
	h.selectObject("Ordering", "Order")
	h.press("f", "l", "esc")
	assert.Equal(t, wsFlows, h.m.ws, "esc from the main pane goes to its panel")
	h.press("h", "left")
	assert.Equal(t, wsFlows, h.m.ws)
	h.press("esc")
	assert.Equal(t, wsDomain, h.m.ws)
}

// Keys typed while a Flows step, failure or guard write runs wait and
// replay against its result.
func TestFlows_StepWritesHoldTheKeys(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toFlows(h, fFlows, "Ordering.PlaceOrder")
	h.press("enter", ">", "n")
	h.typ("ShipOrder")
	h.press("tab", "tab", "tab", "tab") // to the last field: enter submits
	h.hold()
	h.press("enter") // the step add, in flight
	h.press("e", "tab", "tab", "tab", "ctrl+u")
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
	h.press("tab", "tab", "enter", "d", "tab", "enter")
	h.release()
	assert.Empty(t, h.m.keybuf)
	n := len(h.m.log)
	require.GreaterOrEqual(t, n, 5)
	assert.Equal(t, "domainforge rename Ordering.PlaceOrder/ShipOrder Ship --kind step", h.m.log[n-3].line)
	assert.Equal(t, "domainforge flow failure add Ordering.PlaceOrder/Ship --when Lost", h.m.log[n-2].line)
	assert.Equal(t, "domainforge flow failure rm Ordering.PlaceOrder/Ship Lost --yes", h.m.log[n-1].line)

	// The step itself, deleted while the next keys wait.
	h.press("k")
	require.Equal(t, "s:Ship", h.m.fw.stepSel)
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
