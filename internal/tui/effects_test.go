//go:build !js

package tui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/model"
)

const paidRef = "Ordering.Order#lifecycle/Placed:PaymentReceived:Paid"

// handEffects writes effects into Placed:PaymentReceived:Paid by hand
// (lines as "field: expr") and reloads.
func handEffects(h *harness, lines ...string) {
	h.t.Helper()
	y := h.read(orderFile)
	at := "        guard: event.amount == total\n"
	require.Contains(h.t, y, at)
	block := "        effects:\n"
	for _, l := range lines {
		block += "          " + l + "\n"
	}
	h.write(orderFile, strings.Replace(y, at, at+block, 1))
	h.press("R")
}

// manyEffects gives Placed:PaymentReceived:Paid 12 hand-written effects,
// some with long names and values, some with problems.
func manyEffects(h *harness) {
	h.t.Helper()
	lines := []string{"status: '\"paid\"'", "total: event.amount", "lines: lines",
		"a_very_long_field_name_that_names_nothing_at_all: '\"" + strings.Repeat("long value ", 12) + "\"'"}
	for i := range 8 {
		lines = append(lines, fmt.Sprintf("extra%d: %d", i, i))
	}
	handEffects(h, lines...)
}

// checkAll delivers the pending debounce of every checked field of the
// open form.
func checkAll(h *harness) {
	h.t.Helper()
	f := h.m.form
	require.NotNil(h.t, f)
	for _, fl := range f.fields {
		if fl.check != nil {
			h.send(exprTickMsg{f: f, fl: fl, seq: fl.check.seq})
		}
	}
}

// e on a transition in Flows opens the effects editor: a picker over the
// fields an effect can set and an expression checked as a value of that
// field. Saving is one machine transition edit --effect (one log line, one
// undo step); the same effects again write nothing; emptying one removes
// it; undo brings it back.
func TestEffects_EditorAddsChangesAndRemoves(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	before := h.read(orderFile)
	toFlows(h, fTransitions, "Placed:PaymentReceived:Paid")
	h.press("e")
	f := h.m.form
	require.NotNil(t, f)
	assert.Equal(t, "Effects of "+paidRef, f.title)
	require.Len(t, f.fields, 2, "no effects yet: the add row only")
	assert.Equal(t, []string{noneChoice, "customer", "lines", "total", "placedAt"}, f.fields[0].choices,
		"not the identity (id), not the status field")

	h.typ("total")
	assert.Equal(t, "total", f.fields[0].value())
	h.press("tab")
	h.typ("event.amount")
	checkAll(h)
	assert.True(t, f.fields[1].check.current())
	assert.True(t, f.fields[1].check.valid, "%v %s", f.fields[1].check.issues, f.fields[1].check.failed)
	assert.Contains(t, h.frame(), "✓ type-checks")
	undos := len(h.m.undo)
	h.press("enter")
	assert.Nil(t, h.m.form)
	assert.Equal(t, "domainforge machine transition edit '"+paidRef+"' --effect total=event.amount", h.lastLog())
	assert.Contains(t, h.read(orderFile), "effects:\n          total: event.amount")
	assert.Len(t, h.m.undo, undos+1, "one write, one undo step")
	assert.Equal(t, "Placed:PaymentReceived:Paid", h.m.fw.cur[fTransitions].key.name)
	fr := h.frame()
	assert.Contains(t, fr, "1 effect", "[3] counts the effects")
	assert.Contains(t, fr, "sets total = event.amount", "the strip shows the focused transition's effects")

	// Reopened, the effect is a row of its own; saving it unchanged writes
	// nothing.
	logs := len(h.m.log)
	h.press("e")
	f = h.m.form
	require.NotNil(t, f)
	require.Len(t, f.fields, 4, "the save picker, the row, the add row")
	assert.Equal(t, []string{effEdit, effClear}, f.fields[0].choices)
	assert.Equal(t, 1, f.cur, "the focus starts on the first row")
	assert.Equal(t, "total =", f.fields[1].label)
	assert.Equal(t, "event.amount", f.fields[1].in.String())
	assert.Equal(t, []string{noneChoice, "customer", "lines", "placedAt"}, f.fields[2].choices, "total is set already")
	assert.Contains(t, h.frame(), "✓ type-checks", "the current effects are checked at once")
	h.press("enter") // the last row: what follows is the empty add row
	assert.Nil(t, h.m.form)
	assert.Contains(t, h.m.toast, "The effects are unchanged")
	assert.Len(t, h.m.log, logs)

	// Changed, then removed: each one write naming only what changed.
	h.press("e", "ctrl+u")
	h.typ("total")
	h.press("enter")
	assert.Equal(t, "domainforge machine transition edit '"+paidRef+"' --effect total=total", h.lastLog())
	h.press("e", "ctrl+u", "enter")
	assert.Equal(t, "domainforge machine transition edit '"+paidRef+"' --effect total=", h.lastLog())
	assert.Equal(t, before, h.read(orderFile))
	h.press("u")
	assert.Contains(t, h.read(orderFile), "total: total", "undo restores what the removal took")
}

// The Lifecycle tab's e is the same editor; its rows show the effects,
// each marked by validate's problems on it (Problem.Field effects/<f>).
func TestEffects_LifecycleRowsAndSharedEditor(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	handEffects(h, "status: '\"paid\"'", "total: event.amount")
	orderFields(h)
	toLifecycle(h)
	for range 20 {
		if h.m.lcCur.key == "t:lifecycle/"+"Placed:PaymentReceived:Paid" {
			break
		}
		h.press("j")
	}
	assert.Contains(t, frameLine(h, "Placed → Paid"), "λ event.amount == total")
	assert.Contains(t, frameLine(h, "sets "), `sets ✖ status = "paid"; total = event.amount`, "on a line under the row")
	ps := effectProblems(h.m.elemProblems(h.m.lcRows()[h.m.lcCur.row].tr.Meta))
	require.Contains(t, ps, "status")
	assert.Equal(t, model.CodeEffectStatus, ps["status"][0].Code)
	assert.NotContains(t, ps, "total")

	h.press("e")
	require.NotNil(t, h.m.form)
	assert.Equal(t, "Effects of "+paidRef, h.m.form.title)
	require.Len(t, h.m.form.fields, 5)
	assert.Equal(t, "status =", h.m.form.fields[1].label)
	// Changing total alone leaves the hand-written status effect alone
	// (it is not sent again, so its bad target does not fail the save).
	h.press("tab", "ctrl+u")
	h.typ("total")
	h.press("enter")
	assert.Nil(t, h.m.form, h.m.toast)
	assert.Equal(t, "domainforge machine transition edit '"+paidRef+"' --effect total=total", h.lastLog())
	assert.Equal(t, "t:lifecycle/Placed:PaymentReceived:Paid", h.m.lcCur.key)
	assert.Contains(t, frameLine(h, "sets "), "total = total")

	// e on a state row says to select a transition: in the tab e is the
	// effects only (the object's edit is e outside it).
	h.press("<", "e")
	assert.Nil(t, h.m.form)
	assert.Contains(t, h.m.toast, "Select a transition")
	h.press("esc", "e")
	require.NotNil(t, h.m.form)
	assert.Equal(t, "Edit Ordering.Order", h.m.form.title)
}

// The add row refuses an expression without a field and a field without
// an expression, inline; a value of the wrong type is marked by the check
// (rule check --field).
func TestEffects_AddRowIsCheckedInline(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toFlows(h, fTransitions, "Placed:PaymentReceived:Paid")
	h.press("e", "tab")
	h.typ("1")
	checkAll(h)
	assert.Contains(t, h.frame(), "choose the field first")
	h.press("enter")
	require.NotNil(t, h.m.form)
	assert.Equal(t, "choose the field this effect sets", h.m.form.err)
	assert.Equal(t, 0, h.m.form.cur)
	h.typ("placedAt")
	checkAll(h)
	fl := h.m.form.fields[1]
	require.True(t, fl.check.current())
	assert.False(t, fl.check.valid, "an int is no datetime")
	assert.Contains(t, h.frame(), "✖ ")
	h.press("tab", "ctrl+u", "enter", "enter", "enter")
	assert.Equal(t, "give the expression that sets placedAt", h.m.form.err)
	assert.Equal(t, 1, h.m.form.cur)
	assert.Empty(t, h.m.log, "nothing ran")
}

// Keys typed while the save runs wait and replay after it, on the
// transition the write left the cursor on.
func TestEffects_HoldReleaseSave(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toFlows(h, fTransitions, "Placed:PaymentReceived:Paid")
	h.press("e")
	h.typ("total")
	h.press("tab")
	h.typ("total")
	h.hold()
	h.press("enter")
	require.Positive(t, h.m.busy)
	h.press("j", "e") // held: next transition, then its effects
	assert.Equal(t, "Placed:PaymentReceived:Paid", h.m.fw.cur[fTransitions].key.name)
	h.release()
	assert.Equal(t, "domainforge machine transition edit '"+paidRef+"' --effect total=total", h.lastLog())
	assert.Equal(t, "Paid:OrderShipped:Shipped", h.m.fw.cur[fTransitions].key.name, "j moved after the reload")
	require.NotNil(t, h.m.form)
	assert.Equal(t, "Effects of Ordering.Order#lifecycle/Paid:OrderShipped:Shipped", h.m.form.title, "e opened on the row j reached")
}

// A result that lands after its form closed changes nothing.
func TestEffects_LateCheckIsDropped(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	handEffects(h, "total: event.amount")
	toFlows(h, fTransitions, "Placed:PaymentReceived:Paid")
	h.hold()
	h.press("e") // the current effect's check is held
	f := h.m.form
	require.NotNil(t, f)
	h.press("esc")
	h.release()
	assert.Nil(t, h.m.form)
	assert.False(t, f.fields[1].check.current(), "the check's result went nowhere")
}

// An archived project refuses the save (runOp's gate); a change on disk
// since the form opened asks first.
func TestEffects_ReadOnlyAndChangedOnDisk(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	before := h.read(orderFile)
	toFlows(h, fTransitions, "Placed:PaymentReceived:Paid")
	h.m.pj.hereArchived = true
	h.press("e")
	h.typ("total")
	h.press("tab")
	h.typ("total")
	h.press("enter")
	require.NotNil(t, h.m.form)
	assert.Contains(t, h.m.form.err, "archived")
	assert.Equal(t, before, h.read(orderFile))
	h.press("esc")

	h.m.pj.hereArchived = false
	h.press("e")
	require.True(t, h.m.form.anyChange)
	h.write(customerFile, h.read(customerFile)+"\n")
	h.send(pollTickMsg{})
	h.typ("total")
	h.press("tab")
	h.typ("total")
	h.press("enter")
	require.NotNil(t, h.m.confirm, "it asks first")
	assert.Contains(t, strings.Join(h.m.confirm.lines, " "), "The project changed on disk")
	h.press("esc")
	assert.NotNil(t, h.m.form)
	assert.Equal(t, before, h.read(orderFile))
}

// The palette offers e on a transition, with its CLI form.
func TestEffects_Palette(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toFlows(h, fTransitions, "Placed:PaymentReceived:Paid")
	h.press(":")
	h.typ("effects of")
	items := h.m.paletteItems()
	require.NotEmpty(t, items)
	assert.Equal(t, "Edit the effects of "+paidRef, items[0].label)
	assert.Equal(t, "domainforge machine transition edit '"+paidRef+"' --effect '<field>=<CEL>'", items[0].cli)
	h.press("enter")
	require.NotNil(t, h.m.form)
	assert.Equal(t, "Effects of "+paidRef, h.m.form.title)
}

// Many effects scroll in the form: the focused row, the error and the
// hint stay in view, at every size.
func TestEffects_ManyRowsKeepTheFocusInView(t *testing.T) {
	var lines []string
	for i := range 40 {
		lines = append(lines, fmt.Sprintf("f%02d: %d", i, i))
	}
	for _, sz := range [][2]int{{120, 36}, {80, 24}, {70, 20}, {40, 10}} {
		h := newHarness(t, "checkout", sz[0], sz[1])
		handEffects(h, lines...)
		toFlows(h, fTransitions, "Placed:PaymentReceived:Paid")
		h.press("e")
		require.NotNil(t, h.m.form)
		for range 30 {
			h.press("tab")
		}
		fr := h.frame()
		assert.Contains(t, fr, "f30 =", "%dx%d: the focused row shows", sz[0], sz[1])
		if sz[1] >= 20 {
			assert.Contains(t, fr, "esc cancel", "%dx%d: the hint stays", sz[0], sz[1])
		}
	}
}

// Each step of a simulation lists what its effects changed (by path,
// before → after as JSON; absent before) and the rules that do not hold.
func TestEffects_SimulationShowsChanges(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	y := h.read(orderFile)
	at := "      - from: Placed\n        to: Cancelled\n        event: OrderCancelled\n        command: cancel\n"
	require.Contains(t, y, at)
	h.write(orderFile, strings.Replace(y, at, at+"        effects:\n          placedAt: timestamp(\"2026-01-02T03:04:05Z\")\n", 1))
	h.press("R")
	simulateToCancelled(h)
	sim := h.m.fw.sim
	require.NotNil(t, sim.out)
	require.Len(t, sim.out.Steps, 2)
	require.Len(t, sim.out.Steps[1].Changes, 1)
	fr := h.frame()
	assert.Contains(t, fr, `set placedAt: (absent) → "2026-01-02T03:04:05Z"`)
}

func TestSimValue(t *testing.T) {
	for _, c := range []struct {
		in   any
		want string
	}{
		{nil, "(absent)"},
		{10, "10"},
		{"a<b>", `"a<b>"`},
		{map[string]any{"amount": 1.5, "currency": "EUR"}, `{"amount":1.5,"currency":"EUR"}`},
		{"line\nbreak", `"line\nbreak"`},
	} {
		assert.Equal(t, c.want, simValue(c.in, "…"), "%v", c.in)
	}
	long := simValue(strings.Repeat("x", 2000), "…")
	assert.LessOrEqual(t, len([]rune(long)), maxSimValue+1)
}

// Rows left as they opened are never sent: an effect written by hand with
// spaces round its expression, or with none, saves as unchanged.
func TestEffects_UntouchedHandWrittenRowsAreNotSent(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	handEffects(h, "total: '  event.amount  '", "lines: ''")
	toFlows(h, fTransitions, "Placed:PaymentReceived:Paid")
	h.press("e")
	require.NotNil(t, h.m.form)
	require.Len(t, h.m.form.fields, 5)
	logs := len(h.m.log)
	h.press("enter", "enter")
	assert.Nil(t, h.m.form)
	assert.Contains(t, h.m.toast, "The effects are unchanged")
	assert.Len(t, h.m.log, logs)
}

// On a Lifecycle transition row the palette's e is the effects editor,
// never Domain's object edit (the key would open the effects).
func TestEffects_LifecyclePaletteOnATransition(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	orderFields(h)
	toLifecycle(h)
	for range 20 {
		if h.m.lcCur.key == "t:lifecycle/Placed:PaymentReceived:Paid" {
			break
		}
		h.press("j")
	}
	var labels []string
	for _, c := range h.m.domainCommands() {
		if c.key == "e" {
			labels = append(labels, c.label)
		}
	}
	assert.Equal(t, []string{"Edit the effects of " + paidRef}, labels)
	h.press("<")
	labels = nil
	for _, c := range h.m.domainCommands() {
		if c.key == "e" {
			labels = append(labels, c.label)
		}
	}
	assert.Empty(t, labels, "on a state row e is a toast, not the object's edit")
}

// The Rules workspace's guard row shares its transition's identity, but
// an effect's problem is not the guard's.
func TestEffects_ProblemsAreNotTheGuards(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	handEffects(h, "status: '\"paid\"'")
	toRules(h, paidRef)
	e := h.m.rwRule()
	require.NotNil(t, e)
	assert.Empty(t, h.m.ruleIdx().entryProblems(*e))
}

// A rule that does not hold on the object as it starts is listed in the
// head (the baseline); a step lists a rule only when its result changes,
// so the step that leaves it failing lists nothing.
func TestEffects_SimulationListsFailingRules(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toFlows(h, fStates, "Placed")
	h.press("x", "esc")
	h.text = `{"total": {"amount": 10, "currency": "EUR"}, "lines": []}`
	h.press("E")
	h.press("enter", "down", "enter")
	sim := h.m.fw.sim
	require.NotNil(t, sim.out)
	require.Len(t, sim.out.Steps, 1)
	require.NotEmpty(t, sim.out.StartRules)
	assert.Equal(t, "fail", sim.out.StartRules[0].Result)
	assert.Empty(t, sim.out.Steps[0].Rules, "unchanged by the step")
	assert.Contains(t, h.frame(), "✖ at the start: rule R-001 fails: The order total equals")
}

// What core's simulate reports per step is drawn whatever its size: the
// other machines that took the event (bounded), each rule by its result
// (pass is never drawn as a failure; a result this version does not know
// is shown as it is), a value core cut as its own text, and the run's
// note; every string through oneLine.
func TestEffects_SimulationRendersEveryResult(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toFlows(h, fStates, "Placed")
	h.press("x", "esc")
	h.press("enter", "down", "enter")
	sim := &h.m.fw.sim
	require.NotNil(t, sim.out)
	require.Len(t, sim.out.Steps, 1)
	step := &sim.out.Steps[0]
	for i := range 12 {
		step.Others = append(step.Others, model.SimOther{Machine: fmt.Sprintf("Ordering.Order#m%02d\nx", i), From: "A", To: "B", Outcome: model.SimFired})
	}
	step.Others[1].Outcome, step.Others[1].Note = model.SimBlocked, "its guard failed"
	step.Rules = []model.SimRuleResult{
		{Rule: "R-001", Result: "pass", Was: "fail"},
		{Rule: "R-002", Result: "error", Error: "no such key: lines"},
		{Rule: "R-003", Result: "fail", Message: "bad\nmessage"},
		{Rule: "R-004", Result: "maybe"},
		{Rule: "R-006", Result: "pass", Was: "unchecked"},
		{Rule: "R-007", Result: "unchecked", Was: "pass", Missing: []string{"due"}},
	}
	step.Changes = []model.SimChange{{Path: "total", Before: nil, After: strings.Repeat("x", 256) + "… (truncated: 900 bytes)", Truncated: true}}
	sim.out.Unchecked = []model.SimRuleUnchecked{{Rule: "R-005", Missing: []string{"lines", "total"}}}
	sim.out.Note = "the changes passed 64 KiB; later ones are not listed"
	fr := h.frame()
	assert.Contains(t, fr, "with Ordering.Order#m00\\nx: A → B")
	assert.Contains(t, fr, "with Ordering.Order#m01\\nx: blocked in A — its guard failed")
	assert.Contains(t, fr, "+4 more machines")
	assert.NotContains(t, fr, "m08")
	assert.Contains(t, fr, "✓ rule R-001 holds again")
	assert.NotContains(t, fr, "rule R-001 fails")
	assert.Contains(t, fr, "⚠ rule R-002 cannot be evaluated: no such key: lines")
	assert.Contains(t, fr, "✖ rule R-003 fails: bad\\nmessage")
	assert.Contains(t, fr, "rule R-004 maybe")
	assert.Contains(t, fr, "✓ rule R-006 now holds")
	assert.Contains(t, fr, "rule R-007 is not checked: the object leaves out due")
	assert.Contains(t, fr, `set total: (absent) → xxxx`, "core's cut text, not quoted again")
	assert.Contains(t, fr, "not checked, the object leaves out: R-005 (lines, total)")
	assert.Contains(t, fr, "the changes passed 64 KiB; later ones are not listed")
}

// A transition with more effects than a row can name says how many more.
func TestEffects_SpanIsBounded(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	var lines []string
	for i := range 200 {
		lines = append(lines, fmt.Sprintf("f%03d: %d", i, i))
	}
	handEffects(h, lines...)
	toFlows(h, fTransitions, "Placed:PaymentReceived:Paid")
	tr := h.m.fwTransition()
	require.NotNil(t, tr)
	require.Len(t, tr.Effects, 200)
	assert.Contains(t, ansi.Strip(h.m.effectsSpan(tr, false)), "; +194 more")
	h.press("e")
	require.NotNil(t, h.m.form)
	assert.Len(t, h.m.form.fields, model.MaxEffects+1, "the save picker and the first rows, no add row past the cap")
	runs := 0
	for _, fl := range h.m.form.fields {
		if fl.check != nil {
			runs += fl.check.runs
		}
	}
	assert.Equal(t, maxOpenChecks, runs, "the checks run as it opens are bounded")
}
