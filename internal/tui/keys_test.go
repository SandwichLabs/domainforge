//go:build !js

package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Only esc leaves Domain for the workspace a jump came from: h and left
// move from the main pane to the lists, as without a jump, and stay.
func TestKeys_OnlyEscLeavesDomainAfterAJump(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.selectObject("Ordering", "Order")
	h.press("f", "3", "enter", "o") // a transition, opened in Domain
	require.Equal(t, wsDomain, h.m.ws)
	require.Equal(t, wsFlows, h.m.backWS)
	require.Equal(t, focusMain, h.m.focus)
	h.press("h")
	assert.Equal(t, wsDomain, h.m.ws, "h stays in Domain")
	assert.NotEqual(t, focusMain, h.m.focus, "h leaves the main pane for the lists")
	h.press("left")
	assert.Equal(t, wsDomain, h.m.ws, "left stays in Domain")
	assert.Equal(t, wsFlows, h.m.backWS, "the way back is kept")
	h.press("esc")
	assert.Equal(t, wsFlows, h.m.ws)
	assert.Equal(t, -1, h.m.backWS)
}

// The stubs are gone: D in Domain and / in Flows do nothing (no "later
// slice" toast, no filter that filters nothing), and the help has no
// Later slices section.
func TestKeys_NoStubs(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.press("D")
	assert.Empty(t, h.m.toast)
	h.press("g", "f", "/")
	assert.False(t, h.m.filtering, "/ does not start a filter in Flows")
	assert.Equal(t, modeNormal, h.m.mode())
	assert.Empty(t, h.m.toast)
	help := stripANSI(strings.Join(h.m.helpLines(), "\n"))
	assert.NotContains(t, help, "Later slices")
	assert.NotContains(t, help, "later")
}

// ? opens the help at the workspace's section; page keys scroll it, home
// and end go to the top and the last page.
func TestKeys_HelpOpensAtTheWorkspace(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	for _, c := range []struct {
		goTo, title string
	}{{"p", "Projects"}, {"d", "Domain"}, {"f", "Flows"}, {"r", "Rules"}} {
		h.press("g", c.goTo, "?")
		require.Equal(t, overlayHelp, h.m.overlay)
		lines := h.m.helpLines()
		assert.Equal(t, h.m.helpAt(h.m.ws), h.m.ovScroll, c.title)
		assert.True(t, strings.HasPrefix(stripANSI(lines[h.m.ovScroll]), " "+c.title), "%s: %q", c.title, stripANSI(lines[h.m.ovScroll]))
		assert.Contains(t, h.frame(), " "+c.title)
		h.press("esc")
	}
	h.press("g", "d", "?", "home")
	assert.Zero(t, h.m.ovScroll)
	h.press("pgdown")
	page := h.m.ovScroll
	assert.Equal(t, h.m.ovPage(), page)
	h.press("pgdown", "pgup")
	assert.Equal(t, page, h.m.ovScroll)
	h.press("end")
	last := h.m.ovScroll
	assert.Equal(t, len(h.m.helpLines())-(36-4-2), last, "end: the last page, clamped by the layout")
	h.press("pgdown")
	assert.Equal(t, last, h.m.ovScroll, "past the end stays on the last page")
	// Generate's section is near the end: padding keeps its title on top.
	h.press("esc", "g", "o", "?")
	assert.Equal(t, h.m.helpAt(wsGenerate), h.m.ovScroll, "the end is padded: the section starts the box")
	assert.Contains(t, h.frame(), " Generate")
}

// With no query the palette lists the commands by workspace: the one
// shown first, the others in tab order, Everywhere last; a query ranks
// the matches as one group, as before.
func TestKeys_PaletteGroupsByWorkspace(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	groups := func() []string {
		var out []string
		for _, it := range h.m.paletteItems() {
			if len(out) == 0 || out[len(out)-1] != it.group {
				out = append(out, it.group)
			}
		}
		return out
	}
	h.press(":")
	assert.Equal(t, []string{"Domain", "Schema", "Generate", "Everywhere"}, groups())
	h.press("esc", "g", "o", ":")
	got := groups()
	require.NotEmpty(t, got)
	assert.Equal(t, "Generate", got[0], "the workspace shown first")
	assert.Equal(t, "Everywhere", got[len(got)-1])
	for _, it := range h.m.paletteItems() {
		if strings.HasPrefix(it.key, "g ") {
			assert.Equal(t, grpEverywhere, it.group, "go-to is listed with Everywhere: %s", it.label)
		}
	}
	h.typ("dry")
	assert.Equal(t, []string{grpCommands}, groups()[:1], "a query ranks the commands as one group")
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
	assert.Equal(t, "Refunded", h.m.fw.cur[fStates].key.name, "k replayed: from OnHold, the state before it")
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

// Schema opened by s on an object in Domain goes back there on esc only
// (h and left stay); left any other way, a later g s and esc stays in
// Schema, its for: scope kept, and the mapping view's esc goes to the lists.
func TestKeys_OnlyEscLeavesSchemaForDomain(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.selectObject("Ordering", "Order")
	h.press("s")
	require.Equal(t, wsSchema, h.m.ws)
	require.Equal(t, sSearch, h.m.sch.focus)
	h.press("h", "left")
	assert.Equal(t, wsSchema, h.m.ws, "h and left stay in Schema")
	_, lit := dimmedHints(h.m)
	assert.Contains(t, lit, "esc back to Ordering.Order")
	h.press("esc")
	assert.Equal(t, wsDomain, h.m.ws)

	h.press("s", "g", "d", "g", "s")
	require.Equal(t, wsSchema, h.m.ws)
	assert.Equal(t, "Ordering.Order", h.m.sch.forRef, "the for: scope stays")
	_, lit = dimmedHints(h.m)
	assert.NotContains(t, lit, "esc back to Ordering.Order")
	h.press("esc")
	assert.Equal(t, wsSchema, h.m.ws, "Schema was left since s: esc stays")

	h.run(h.m.openMapping("Ordering.Order", "schema:Order"))
	require.True(t, h.m.sch.mapv.on)
	_, lit = dimmedHints(h.m)
	assert.Contains(t, lit, "esc back")
	h.press("esc")
	assert.Equal(t, wsSchema, h.m.ws)
	assert.False(t, h.m.sch.mapv.on, "esc closed the mapping view")
	assert.Equal(t, sSearch, h.m.sch.focus)
}
