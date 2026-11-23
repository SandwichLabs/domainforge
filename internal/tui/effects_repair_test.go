//go:build !js

package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// paidEffects is the effects block of Placed:PaymentReceived:Paid as the
// file has it now ("" when it has none).
func paidEffects(h *harness) string {
	h.t.Helper()
	y := h.read(orderFile)
	at := "        guard: event.amount == total\n"
	i := strings.Index(y, at)
	require.GreaterOrEqual(h.t, i, 0)
	rest := y[i+len(at):]
	if !strings.HasPrefix(rest, "        effects:\n") {
		return ""
	}
	var out []string
	for _, l := range strings.Split(rest, "\n")[1:] {
		if !strings.HasPrefix(l, "          ") {
			break
		}
		out = append(out, strings.TrimSpace(l))
	}
	return strings.Join(out, "\n")
}

// overCap gives Placed:PaymentReceived:Paid 70 effects: the four fields
// an effect can set, then 66 on names Order does not have (they sort
// after them, so the form lists the four and 60 of the others).
func overCap(h *harness) {
	h.t.Helper()
	lines := []string{"customer: customer", "lines: lines", "placedAt: placedAt", "total: total"}
	for i := range 66 {
		lines = append(lines, fmt.Sprintf("x%02d: %d", i, i))
	}
	handEffects(h, lines...)
}

// A transition over the 64-effect cap cannot be edited row by row (core
// refuses any result still over it): the form's save is a rewrite, one
// machine transition edit --effects-clear with the rows kept (those an
// effect can set, not emptied), and the note says how many go.
func TestEffects_OverTheCapRewritesInOneWrite(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	overCap(h)
	toFlows(h, fTransitions, "Placed:PaymentReceived:Paid")
	h.press("e")
	f := h.m.form
	require.NotNil(t, f)
	assert.Equal(t, []string{effRewrite, effClear}, f.fields[0].choices, "no row-by-row edit over the cap")
	assert.Equal(t, effRewrite, f.fields[0].value())
	require.Equal(t, "lines =", f.fields[2].label)
	h.press("tab", "ctrl+u") // empty lines
	fr := h.frame()
	assert.Contains(t, fr, "70 effects, over 64: saving keeps 3 rows, drops 67")
	undos := len(h.m.undo)
	h.press("shift+tab", "shift+tab", "shift+tab", "enter") // to the last row, and save
	assert.Nil(t, h.m.form, h.m.toast)
	assert.Equal(t, "domainforge machine transition edit '"+paidRef+"' --effect customer=customer --effect placedAt=placedAt --effect total=total --effects-clear", h.lastLog())
	assert.Equal(t, "customer: customer\nplacedAt: placedAt\ntotal: total", paidEffects(h))
	assert.Len(t, h.m.undo, undos+1, "one write, one undo step")
}

// clear all removes every effect in one write, over the cap too.
func TestEffects_ClearAll(t *testing.T) {
	for _, over := range []bool{false, true} {
		h := newHarness(t, "checkout", 120, 36)
		if over {
			overCap(h)
		} else {
			handEffects(h, "total: total", "lines: lines")
		}
		toFlows(h, fTransitions, "Placed:PaymentReceived:Paid")
		h.press("e", "shift+tab", "right")
		f := h.m.form
		require.NotNil(t, f)
		require.Equal(t, effClear, f.fields[0].value())
		assert.Contains(t, h.frame(), "clear all: saving removes every effect (then sets new rows)")
		h.press("shift+tab", "enter")
		if !over {
			h.press("enter") // from the add row's picker: its expression, then save
		}
		assert.Nil(t, h.m.form, "over=%v: %s", over, h.m.toast)
		assert.Equal(t, "domainforge machine transition edit '"+paidRef+"' --effects-clear", h.lastLog(), "over=%v", over)
		assert.Empty(t, paidEffects(h), "over=%v", over)
		assert.Contains(t, h.m.toast, "cleared")
	}
}

// Filling the add row adds another, so several effects are added in one
// opening of the form, and saved in one write (one log line, one undo
// step). A field already picked in an add row is not offered again; two
// rows on one field are refused inline.
func TestEffects_SeveralNewRowsInOneWrite(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toFlows(h, fTransitions, "Placed:PaymentReceived:Paid")
	h.press("e")
	f := h.m.form
	require.NotNil(t, f)
	require.Len(t, f.fields, 2)
	h.typ("total")
	h.press("tab")
	h.typ("total")
	require.Len(t, h.m.form.fields, 4, "the filled add row added another")
	assert.Equal(t, []string{noneChoice, "customer", "lines", "placedAt"}, h.m.form.fields[2].choices, "total is picked above")
	h.press("tab")
	h.typ("placedAt")
	h.press("tab")
	h.typ("placedAt")
	require.Len(t, h.m.form.fields, 6)
	undos, logs := len(h.m.undo), len(h.m.log)
	h.press("enter") // on the last filled row: saves
	assert.Nil(t, h.m.form, h.m.toast)
	assert.Equal(t, "domainforge machine transition edit '"+paidRef+"' --effect total=total --effect placedAt=placedAt", h.lastLog())
	assert.Len(t, h.m.log, logs+1, "one log line")
	assert.Len(t, h.m.undo, undos+1, "one undo step")
	assert.Equal(t, "placedAt: placedAt\ntotal: total", paidEffects(h))

	// Two rows on one field: refused inline, nothing written.
	h.press("e", "tab", "tab") // from placedAt's row past total's to the add row's picker
	h.typ("lines")
	h.press("tab")
	h.typ("lines")
	h.press("tab")
	h.typ("customer")
	h.press("tab")
	h.typ("customer")
	h.press("shift+tab", "shift+tab", "shift+tab", "ctrl+u") // the first add row's picker
	h.typ("customer")
	h.press("tab", "tab", "tab", "enter") // the last filled row: save
	require.NotNil(t, h.m.form)
	assert.Equal(t, "customer is set by two rows: change or empty one", h.m.form.err)
	assert.Len(t, h.m.log, logs+1)
}

// The add rows stop at the cap: with 62 effects, two more rows and no
// third.
func TestEffects_AddRowsStopAtTheCap(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	var lines []string
	for i := range 62 {
		lines = append(lines, fmt.Sprintf("x%02d: %d", i, i))
	}
	handEffects(h, lines...)
	toFlows(h, fTransitions, "Placed:PaymentReceived:Paid")
	h.press("e")
	require.NotNil(t, h.m.form)
	n := len(h.m.form.fields)
	h.m.form.cur = n - 2
	h.typ("total")
	h.press("tab")
	h.typ("1")
	require.Len(t, h.m.form.fields, n+2)
	h.press("tab")
	h.typ("lines")
	h.press("tab")
	h.typ("1")
	assert.Len(t, h.m.form.fields, n+2, "64 effects: no third add row")
}

// A save is refused, inline, when the transition's effects are no longer
// those the form opened with: in the snapshot (a reload landed under the
// open form), and under the write lock (a hand edit not yet polled).
func TestEffects_StaleSaveIsRefused(t *testing.T) {
	t.Run("snapshot", func(t *testing.T) {
		h := newHarness(t, "checkout", 120, 36)
		toFlows(h, fTransitions, "Placed:PaymentReceived:Paid")
		y := h.read(orderFile)
		at := "        guard: event.amount == total\n"
		h.write(orderFile, strings.Replace(y, at, at+"        effects:\n          lines: lines\n", 1))
		h.hold()
		h.press("R", "e") // the reload is held; the form opens on the old snapshot
		require.NotNil(t, h.m.form)
		h.release()
		require.NotNil(t, h.m.form)
		h.typ("total")
		h.press("tab")
		h.typ("total")
		h.press("enter")
		require.NotNil(t, h.m.confirm, "the project changed on disk: it asks first")
		h.press("tab", "enter") // Overwrite
		require.NotNil(t, h.m.form)
		assert.Equal(t, "the effects of Placed:PaymentReceived:Paid changed since the form opened; now: lines = lines. Nothing was written: esc, then e again", h.m.form.err)
		assert.Equal(t, "lines: lines", paidEffects(h))
	})
	t.Run("under the write lock", func(t *testing.T) {
		h := newHarness(t, "checkout", 120, 36)
		toFlows(h, fTransitions, "Placed:PaymentReceived:Paid")
		h.press("e")
		require.NotNil(t, h.m.form)
		y := h.read(orderFile)
		at := "        guard: event.amount == total\n"
		h.write(orderFile, strings.Replace(y, at, at+"        effects:\n          lines: lines\n", 1))
		h.typ("total")
		h.press("tab")
		h.typ("total")
		h.press("enter")
		require.NotNil(t, h.m.form)
		assert.Contains(t, h.m.form.err, "changed since the form opened; now: lines = lines")
		assert.Equal(t, "lines: lines", paidEffects(h), "nothing was written")
	})
}

// An effect whose key is not a field name (written by hand) is a
// read-only row, drawn through oneLine and quoted, never sent: the save
// is a rewrite that drops it.
func TestEffects_KeysThatAreNotFieldNamesAreReadOnly(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	handEffects(h, "'a=b': '1'", "'x y': '2'", `"n\nl": '3'`, "'': '4'", "'a.b': '5'", "total: total")
	toFlows(h, fTransitions, "Placed:PaymentReceived:Paid")
	tr := h.m.fwTransition()
	require.NotNil(t, tr)
	require.Len(t, tr.Effects, 6)
	h.press("e")
	f := h.m.form
	require.NotNil(t, f)
	assert.Equal(t, []string{effRewrite, effClear}, f.fields[0].choices, "core refuses an edit that keeps such a key")
	var ro []string
	for _, fl := range f.fields {
		if fl.readOnly {
			ro = append(ro, fl.label)
			assert.Nil(t, fl.check)
		}
	}
	assert.Equal(t, []string{`"" =`, `"a.b" =`, `"a=b" =`, `"n\nl" =`, `"x y" =`}, ro)
	assert.Equal(t, "total =", f.field().label, "the focus skips the read-only rows")
	fr := h.frame()
	assert.Contains(t, fr, `"n\nl" =  3  (read-only)`)
	assert.Contains(t, fr, "a key is not a field name: saving keeps 1 row, drops 5")

	// A key or a paste on a read-only row changes nothing.
	f.cur = 1
	h.typ("zz")
	h.send(tea.PasteMsg{Content: "yy"})
	assert.Equal(t, "4", f.fields[1].in.String())
	f.cur = fieldIndex(f, "total =")

	h.press("enter", "enter") // total, then the add row's picker: save
	assert.Nil(t, h.m.form, h.m.toast)
	assert.Equal(t, "domainforge machine transition edit '"+paidRef+"' --effect total=total --effects-clear", h.lastLog())
	assert.Equal(t, "total: total", paidEffects(h))
}

func fieldIndex(f *form, label string) int {
	for i, fl := range f.fields {
		if fl.label == label {
			return i
		}
	}
	return -1
}

// e means one thing where it is pressed: a transition's effects, or in a
// flow's steps (the main pane, its cursor drawn) the step under it;
// elsewhere a toast, never a form on a row the user cannot see selected.
// The palette lists at most one command for e, the one the key runs.
func TestEffects_EIsOneAction(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	eCmds := func() []string {
		var out []string
		for _, c := range h.m.paletteCommands() {
			if c.key == "e" && c.ws == h.m.ws {
				out = append(out, c.label)
			}
		}
		return out
	}
	toFlows(h, fTransitions, "Placed:PaymentReceived:Paid")
	assert.Equal(t, []string{"Edit the effects of " + paidRef}, eCmds())

	toFlows(h, fStates, "Placed")
	assert.Empty(t, eCmds())
	h.press("e")
	assert.Nil(t, h.m.form)
	assert.Contains(t, h.m.toast, "Select a transition")

	// [4] focused: the swimlane shows, its cursor is not drawn.
	h.press("4")
	require.True(t, h.m.fw.flowShown)
	assert.Empty(t, eCmds())
	h.press("e")
	assert.Nil(t, h.m.form, "no step the cursor is not drawn on")
	assert.Contains(t, h.m.toast, "Select a transition")

	// In the swimlane itself: the step under its (drawn) cursor.
	h.press("enter")
	require.Equal(t, focusMain, h.m.fw.focus)
	r := h.m.stepRowAt()
	require.NotNil(t, r)
	require.NotNil(t, r.step)
	assert.Equal(t, []string{"Edit step Ordering.PlaceOrder/" + r.step.Command}, eCmds())
	h.press("e")
	require.NotNil(t, h.m.form)
	assert.Equal(t, "Edit step Ordering.PlaceOrder/"+r.step.Command, h.m.form.title)
	h.press("esc")

	// Domain's Lifecycle tab: a transition row's effects, else a toast.
	h.press("g", "d")
	orderFields(h)
	toLifecycle(h)
	for range 20 {
		if h.m.lcCur.key == "t:lifecycle/Placed:PaymentReceived:Paid" {
			break
		}
		h.press("j")
	}
	assert.Equal(t, []string{"Edit the effects of " + paidRef}, eCmds())
	h.press("<")
	assert.Empty(t, eCmds())
}

// The effects span names a key that is not a field name quoted, on one
// line.
func TestEffects_SpanQuotesKeysThatAreNotFieldNames(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	handEffects(h, `"n\nl": '3'`, "'': '4'")
	toFlows(h, fTransitions, "Placed:PaymentReceived:Paid")
	tr := h.m.fwTransition()
	require.NotNil(t, tr)
	span := stripANSI(h.m.effectsSpan(tr, false))
	assert.NotContains(t, span, "\n")
	assert.Contains(t, span, `"" = 4`)
	assert.Contains(t, span, `"n\nl" = 3`)
}

// Arriving from Flows (o on a state), the Lifecycle tab's toast says how
// to reach the object's edit: h, then e (esc would go back to Flows).
func TestEffects_LifecycleToastAfterAJump(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toFlows(h, fStates, "Placed")
	h.press("o")
	require.Equal(t, wsDomain, h.m.ws)
	require.True(t, h.m.inTab("Lifecycle"))
	h.press("e")
	assert.Nil(t, h.m.form)
	assert.Contains(t, h.m.toast, "h, then e, edits the object")
	h.press("h", "e")
	require.Equal(t, wsDomain, h.m.ws, "h never leaves Domain")
	require.NotNil(t, h.m.form)
	assert.Equal(t, "Edit Ordering.Order", h.m.form.title)
}

// With [4] focused the steps show without their cursor: F and r, like e,
// act on no step there.
func TestEffects_NoStepVerbOnAHiddenCursor(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toFlows(h, fFlows, "Ordering.PlaceOrder")
	require.True(t, h.m.fw.flowShown)
	for _, k := range []string{"e", "F", "r"} {
		h.press(k)
		assert.Nil(t, h.m.form, k)
		assert.NotEmpty(t, h.m.toast, k)
	}
	fr := h.frame()
	assert.NotContains(t, fr, "add failure", "the footer lists no step verb there")
	h.press("enter", "F")
	require.NotNil(t, h.m.form, "in the steps F is the step's failure")
}

// The repair forms fit every size: the read-only rows, the save picker
// and the note are cut to the pane, and the frame stays exactly w×h.
func TestEffects_RepairFormsFitEverySize(t *testing.T) {
	for _, sz := range [][2]int{{120, 36}, {80, 24}, {70, 20}, {40, 10}} {
		for _, over := range []bool{false, true} {
			h := newHarness(t, "checkout", sz[0], sz[1])
			if over {
				overCap(h)
			} else {
				handEffects(h, "'"+strings.Repeat("a=b ", 30)+"': '"+strings.Repeat("1 + ", 40)+"1'", "total: total")
			}
			toFlows(h, fTransitions, "Placed:PaymentReceived:Paid")
			h.press("e")
			require.NotNil(t, h.m.form)
			fr := h.frame() // checks w×h
			if sz[1] >= 20 {
				assert.Contains(t, fr, "Effects of", "%dx%d over=%v", sz[0], sz[1], over)
			}
			h.press("shift+tab")
			h.frame()
		}
	}
}
