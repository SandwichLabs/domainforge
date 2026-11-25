//go:build !js

package tui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
)

// checkHarness is checkout with the tla target enabled, in Generate.
func checkHarness(t *testing.T, w, hh int) *harness {
	t.Helper()
	h := newHarness(t, "checkout", w, hh)
	enableTLA(h)
	h.press("g", "o")
	return h
}

// checkLogs counts the gen check lines in the command log.
func checkLogs(h *harness) int {
	n := 0
	for _, e := range h.m.log {
		if strings.Contains(e.line, "gen check") {
			n++
		}
	}
	return n
}

// C runs gen check --report as a read: the Check tab lists every check
// with its verdict, trust, states and depth, and the trace of the one
// under the cursor; logged once.
func TestCheck_ListsChecksAndTheTraceUnderTheCursor(t *testing.T) {
	h := checkHarness(t, 120, 36)
	h.press("C")
	c := &h.m.gw.chk
	require.NotNil(t, c.out, "%v", c.err)
	assert.Equal(t, tabCheck, h.m.gw.tab)
	assert.Equal(t, 0, h.m.busy, "a check is a read: it never makes the TUI busy")
	assert.Equal(t, "domainforge gen check --report", h.lastLog())
	rows := h.m.checkRows()
	require.Len(t, rows, c.out.Totals.Checks)
	f := h.frame()
	assert.Contains(t, f, "passed")
	assert.Contains(t, f, "caps per check: 5,000,000 states")
	assert.Contains(t, f, "TypeOK  Ordering_Order_lifecycle")
	assert.Contains(t, f, "No trace", "a check that holds has no trace")
	// The cursor follows the check by name; its trace is drawn.
	for i, r := range rows {
		if r.run.Name == "Reachable_Placed" {
			h.m.gw.chk.key = rows[0].key()
			for range i {
				h.press("j")
			}
			break
		}
	}
	cur, _ := h.m.checkCur()
	require.Equal(t, "Reachable_Placed", cur.run.Name)
	f = h.frame()
	assert.Contains(t, f, "1. initial state")
	assert.Contains(t, f, "2. ")
	// A second run keeps the cursor on the same check.
	h.press("C")
	cur, _ = h.m.checkCur()
	assert.Equal(t, "Reachable_Placed", cur.run.Name)
	assert.Equal(t, 2, checkLogs(h))
}

// The latest wins: a second C while the first is in flight cancels it,
// and only the second's result installs (one log line).
func TestCheck_LatestWins(t *testing.T) {
	h := checkHarness(t, 120, 36)
	h.hold()
	h.press("C")
	first := h.m.gw.chk.seq
	h.press("C")
	require.True(t, h.m.gw.chk.running)
	h.release()
	c := &h.m.gw.chk
	assert.False(t, c.running)
	assert.NotNil(t, c.out, "the second check's result: %v", c.err)
	assert.Greater(t, c.seq, first)
	assert.Equal(t, 1, checkLogs(h), "the replaced check is never shown nor logged")
	assert.Empty(t, c.stopped)
}

// A write cancels the check in flight (a write never waits behind it),
// and the tab and a toast say so; the result is run.cancelled.
func TestCheck_AWriteCancelsItAndSaysSo(t *testing.T) {
	h := checkHarness(t, 120, 36)
	h.hold()
	h.press("C")
	require.True(t, h.m.gw.chk.running)
	// A write: Settings' unset, or here a target toggle in [1].
	h.press("1", "space")
	assert.Contains(t, h.m.toast, "cancelled by a write")
	h.release()
	c := &h.m.gw.chk
	assert.False(t, c.running)
	assert.Nil(t, c.out)
	require.NotEmpty(t, c.err)
	assert.Equal(t, contract.CodeCancelled, c.err[0].Code)
	h.press("]") // the toggle moved the focus to [1]; the tab is still Check
	h.m.gw.tab = tabCheck
	f := h.frame()
	assert.Contains(t, f, "stopped by a write")
	assert.Contains(t, f, "run.cancelled")
}

// esc on the Check tab cancels the check in flight; nothing else moves.
func TestCheck_EscCancels(t *testing.T) {
	h := checkHarness(t, 120, 36)
	h.hold()
	h.press("C")
	h.press("esc")
	assert.Nil(t, h.m.gw.chk.cancel)
	assert.Equal(t, focusMain, h.m.gw.focus, "esc cancelled; it did not also leave the main pane")
	h.release()
	c := &h.m.gw.chk
	require.NotEmpty(t, c.err)
	assert.Equal(t, contract.CodeCancelled, c.err[0].Code)
	assert.Contains(t, h.frame(), "stopped by esc")
	// esc with no check running goes back as before.
	h.press("esc")
	assert.NotEqual(t, focusMain, h.m.gw.focus)
}

// A model change marks the result as not the current snapshot's; it is
// never run again on its own.
func TestCheck_AModelChangeMarksItStale(t *testing.T) {
	h := checkHarness(t, 120, 36)
	h.press("C")
	require.NotNil(t, h.m.gw.chk.out)
	runs := h.m.gw.chk.runs
	assert.NotContains(t, h.frame(), "changed since this check")
	h.press("g", "d")
	addNotes(h)
	h.press("g", "o")
	h.m.gw.tab = tabCheck
	assert.Contains(t, h.frame(), "The model changed since this check")
	assert.Equal(t, runs, h.m.gw.chk.runs, "a check never starts on its own")
}

// ctrl+c with a check in flight quits at once (only writes are waited
// for): the check's context is cancelled with every read.
func TestCheck_CtrlCQuitsAndCancelsIt(t *testing.T) {
	h := checkHarness(t, 120, 36)
	h.hold()
	h.press("C")
	require.True(t, h.m.gw.chk.running)
	h.press("ctrl+c")
	assert.Error(t, h.m.rctx.Err(), "quitting cancels the reads, the check with them")
	assert.False(t, h.m.quitting, "nothing to wait for: a check is a read")
	h.release()
	assert.True(t, h.quit)
}

// A trace longer than the pane scrolls with J/K and says what is cut;
// moving to another check starts its trace at the top.
func TestCheck_TraceScrollsInASmallTerminal(t *testing.T) {
	h := checkHarness(t, 70, 20)
	h.press("C")
	rows := h.m.checkRows()
	for i, r := range rows {
		if r.run.Name == "Reachable_Delivered" {
			h.m.gw.chk.key = rows[0].key()
			for range i {
				h.press("j")
			}
		}
	}
	cur, _ := h.m.checkCur()
	require.Equal(t, "Reachable_Delivered", cur.run.Name)
	require.Len(t, cur.run.Trace, 5)
	f := h.frame()
	assert.Contains(t, f, "more lines · J/K scroll the trace")
	assert.NotContains(t, f, "5. ")
	for range 10 {
		h.press("J")
	}
	f = h.frame()
	assert.Contains(t, f, "5. ", "the last step, scrolled to")
	assert.Contains(t, f, "lines above")
	h.press("k")
	assert.Equal(t, 0, h.m.gw.chk.off, "another check's trace starts at its top")
}

// With the tla target off the tab says so, with core's hint.
func TestCheck_TargetOff(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.press("g", "o", "C")
	f := h.frame()
	assert.Contains(t, f, "the tla target is not enabled")
	assert.Contains(t, f, "domainforge gen enable tla")
}

// enableTLA turns the tla target on and reloads (golden cases). The
// PlaceOrder flow goes first: its module is nearly all of checkout's
// check time (seconds under -race), and the lifecycles' and rules' checks
// cover what the tab draws.
func enableTLA(h *harness) {
	h.t.Helper()
	require.NoError(h.t, os.Remove(filepath.Join(h.dir, "contexts", "ordering", "flows", "place-order.yaml")))
	_, err := core.GenEnable().Run(context.Background(), h.m.o.Deps, core.GenToggleIn{Target: "tla"})
	require.NoError(h.t, err)
	h.run(h.m.loadCmd())
}

// shownCheck shows a hand-built result on the Check tab, as of the
// current snapshot.
func shownCheck(h *harness, out core.GenCheckOut, probs ...contract.Problem) {
	h.t.Helper()
	h.press("g", "o")
	c := &h.m.gw.chk
	c.out, c.probs, c.err, c.snap = &out, probs, nil, h.m.snap.gen
	h.m.gw.tab, h.m.gw.focus = tabCheck, focusMain
}

// toCheck puts the cursor on the check named name.
func toCheck(h *harness, name string) {
	h.t.Helper()
	for _, r := range h.m.checkRows() {
		if r.run.Name == name {
			h.m.gw.chk.key, h.m.gw.chk.off = r.key(), 0
			return
		}
	}
	h.t.Fatalf("no check %s", name)
}

// Every kind of row and trace the result can hold is drawn: a failed
// should-hold check, an unreached witness, error and unchecked rows, a
// derived row, a property's cycle and stutter, a cut trace with its gap.
func TestCheck_DrawsEveryKindOfResult(t *testing.T) {
	h := newHarness(t, "checkout", 120, 60)
	step := func(i int, act string, vars ...string) core.GenCheckStep {
		s := core.GenCheckStep{Index: i, Action: act, Line: 10 * i}
		for j := 0; j+1 < len(vars); j += 2 {
			s.Changed = append(s.Changed, core.GenCheckVar{Name: vars[j], Value: vars[j+1]})
		}
		return s
	}
	run := func(name, kind, expect, verdict string, passed bool) core.GenCheckRun {
		return core.GenCheckRun{Name: name, Kind: kind, Expect: expect, Verdict: verdict, Passed: passed, Trust: "trustworthy", Loop: -1, Trace: []core.GenCheckStep{}}
	}
	bad := run("NoDeadEnd", "invariant", "holds", "violated", false)
	bad.States, bad.Depth = 12, 3
	bad.Trace = []core.GenCheckStep{step(1, "", "status", `"draft"`), step(2, "Place", "status", `"placed"`), step(3, "Ship", "status", `"shipped"`)}
	unreached := run("Reachable_Refunded", "invariant", "violated", "holds", true)
	errRow := run("TypeOK", "invariant", "holds", "error", false)
	errRow.Trust, errRow.Problem, errRow.Message = "unknown", "tla.state_cap", "the run reached its cap of 5 states"
	unchecked := run("NoTrap", "invariant", "holds", "unchecked", false)
	unchecked.Trust = "unknown"
	derived := run("Satisfiable_All", "invariant", "violated", "violated", true)
	derived.Derived, derived.Of = true, []string{"Satisfiable_R001", "Satisfiable_R002"}
	cycle := run("AlwaysTerminates", "property", "holds", "violated", false)
	cycle.Trace, cycle.Loop = []core.GenCheckStep{step(1, ""), step(2, "Pay"), step(3, "Refund")}, 1
	stutter := run("EventuallyDone", "property", "holds", "violated", false)
	stutter.Trace, stutter.Stutter = []core.GenCheckStep{step(1, ""), step(2, "Pay")}, true
	cut := run("Reachable_Far", "invariant", "violated", "violated", true)
	cut.Truncated, cut.Trust = true, "optimistic"
	cut.Trace = []core.GenCheckStep{step(1, ""), step(2, "A"), step(300, "Z", "x", "1...")}
	shownCheck(h, core.GenCheckOut{Passed: false,
		Modules: []core.GenCheckModule{{Module: "M", Checks: []core.GenCheckRun{bad, unreached, errRow, unchecked, derived, cycle, stutter, cut}}},
		Totals:  core.GenCheckTotals{Checks: 8, Holds: 0, Violated: 3, Reached: 2, Unreached: 1, Errors: 2, Unchecked: 1},
		Limits:  core.GenCheckLimits{MaxStates: 1_000_000, MaxMemoryMB: 128, Timeout: 60}},
		contract.Problem{Code: core.CodeTLAClamped, Severity: contract.SeverityInfo, Message: "max_states 9 is over this platform's cap"})
	f := h.frame()
	for _, want := range []string{"✖ not passed", "8 checks · 0 hold · 3 violated · 2 reached · 1 unreached", "2 errors · 1 unchecked",
		"caps per check: 1,000,000 states · 128 MiB · 60 s", "max_states 9 is over this platform's cap",
		"✖ NoDeadEnd", "violated · trusted · 12 st · d3", "✓ Reachable_Refunded", "unreached",
		"⚠ TypeOK", "error · unknown", "⚠ NoTrap", "unchecked", "Satisfiable_All", "Reachable_Far", "optimistic"} {
		assert.Contains(t, f, want)
	}
	// The cursor's trace: the failed check's steps, with lines and values.
	assert.Contains(t, f, "1. initial state")
	assert.Contains(t, f, "3. Ship (line 30)")
	assert.Contains(t, f, `status = "shipped"`)

	toCheck(h, "TypeOK")
	f = h.frame()
	assert.Contains(t, f, "tla.state_cap: the run reached its cap of 5 states")
	assert.Contains(t, f, "No trace")
	toCheck(h, "Satisfiable_All")
	assert.Contains(t, h.frame(), "derived from Satisfiable_R001, Satisfiable_R002")
	toCheck(h, "AlwaysTerminates")
	f = h.frame()
	assert.Contains(t, f, "2. Pay (line 20)  → the cycle starts here")
	assert.Contains(t, f, "then back to state 2")
	toCheck(h, "EventuallyDone")
	f = h.frame()
	assert.Contains(t, f, "then stutters forever")
	assert.NotContains(t, f, "the cycle starts here")
	toCheck(h, "Reachable_Far")
	f = h.frame()
	assert.Contains(t, f, "The trace is cut")
	assert.Contains(t, f, "… 297 states not shown")
	assert.Contains(t, f, "300. Z (line 3000)")
}

// A model with nothing to check says so (tla.nothing), and passes.
func TestCheck_NothingToCheck(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	shownCheck(h, core.GenCheckOut{Passed: true, Modules: []core.GenCheckModule{}},
		contract.Problem{Code: core.CodeTLANothing, Severity: contract.SeverityInfo, Message: "the model has no machine, flow or rule, so the tla target generates nothing to check"})
	f := h.frame()
	assert.Contains(t, f, "✓ passed")
	assert.Contains(t, f, "nothing to check")
}

// A check cancelled while the checker runs (here by a write, from inside
// the run) is run.cancelled: the checker stops, the tab says by what.
func TestCheck_CancelledMidRun(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	_, err := core.GenEnable().Run(context.Background(), h.m.o.Deps, core.GenToggleIn{Target: "tla"})
	require.NoError(t, err)
	h.run(h.m.loadCmd())
	h.press("g", "o")
	started := false
	// Yield runs inside the checker (every ~50 ms of a run): the
	// PlaceOrder flow's module takes long enough to reach it.
	h.m.o.Deps.CheckCaps = &core.CheckCaps{Yield: func() {
		if !started {
			started = true
			h.m.stopCheck("a write")
		}
	}}
	h.press("C")
	require.True(t, started, "the checker was running when it was cancelled")
	c := &h.m.gw.chk
	assert.False(t, c.running)
	assert.Nil(t, c.out)
	require.NotEmpty(t, c.err)
	assert.Equal(t, contract.CodeCancelled, c.err[0].Code)
	f := h.frame()
	assert.Contains(t, f, "stopped by a write")
	assert.Contains(t, f, "Cancelled (run.cancelled)")
}
