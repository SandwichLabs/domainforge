//go:build !js

package tui

import (
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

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
