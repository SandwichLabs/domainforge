//go:build !js

package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/model"
)

// rulesExplain explains R-002's failing case (it expects pass) in the
// Tests tab.
func rulesExplain(h *harness) {
	h.press("g", "r")
	rulesBroken(h)
	toRules(h, "R-002")
	h.press("enter", "]", "j", "x")
}

// x on a case runs that case's payload alone with its trace (rule test
// --payload --trace: one read, logged) and shows the result, the why and
// the nodes that decided it under the case.
func TestRules_ExplainCase(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	rulesExplain(h)
	line := h.lastLog()
	assert.True(t, strings.HasPrefix(line, "domainforge rule test R-002 --payload '{"), line)
	assert.True(t, strings.HasSuffix(line, "' --trace"), line)
	tr := h.m.rw.trace
	require.NotNil(t, tr.res, tr.fail)
	assert.Equal(t, "mixed currencies", tr.name)
	assert.Equal(t, model.ResultFail, tr.res.Result)
	assert.False(t, tr.res.OK, "it expects pass")
	require.NotNil(t, tr.res.Trace)
	require.NotEmpty(t, tr.res.Trace.Nodes)
	frame := h.frame()
	assert.Contains(t, frame, "✖ got fail, expects pass")
	assert.Contains(t, frame, "why: lines.all(l, l.price.currency == total.currency) is false")
	assert.True(t, hasLineWith(frame, "● ▾ lines.all(l, l.price.currency == total.currency)", "false"), frame)

	// t runs the cases again: the trace goes, as in the playground.
	h.press("t")
	assert.NotContains(t, h.frame(), "why: ")
	h.press("x")
	require.Contains(t, h.frame(), "why: ")

	// A later reload (a change on disk) takes it away.
	h.write(orderFile, h.read(orderFile)+"\n")
	h.press("R")
	assert.NotContains(t, h.frame(), "why: ")
}

// rulesShortCircuit adds R-003 to Money, a && whose first operand is
// false for its first case, so the second is skipped; both cases are
// unnamed, so they are known by number and payload.
func rulesShortCircuit(h *harness) {
	h.t.Helper()
	h.write(moneyFile, strings.Replace(h.read(moneyFile), "meta:", `rules:
  - id: R-003
    expression: amount > 100.0 && currency == 'EUR'
    message: Large amounts are in euros.
    tests:
      - expect: pass
        payload: {amount: 5, currency: USD}
      - expect: pass
        payload: {amount: 500, currency: EUR}
meta:`, 1))
	h.press("R")
}

// rulesExplainSkipped explains R-003's first case: the skipped branch
// folded away.
func rulesExplainSkipped(h *harness) {
	h.press("g", "r")
	rulesShortCircuit(h)
	toRules(h, "R-003")
	h.press("enter", "]", "x")
}

// Folded, a trace shows the deciding nodes, ▸ on one with more under it
// and a count of the rest; z shows the skipped branch too, and back. An
// unnamed case is found by its number and payload.
func TestRules_ExplainFolds(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	rulesExplainSkipped(h)
	tr := h.m.rw.trace
	require.NotNil(t, tr.res, tr.fail)
	assert.Empty(t, tr.name)
	r := h.m.rwRule()
	require.NotNil(t, h.m.caseTraceOf(*r, 0))
	assert.Nil(t, h.m.caseTraceOf(*r, 1), "the other unnamed case")
	folded := h.frame()
	assert.Contains(t, folded, "why: amount > 100.0 is false (amount = 5)")
	assert.True(t, hasLineWith(folded, "● ▸ amount > 100.0 && currency == 'EUR'", "false"), folded)
	assert.Contains(t, folded, "+1 node that did not decide it")
	assert.NotContains(t, folded, "not evaluated")
	h.press("z")
	all := h.frame()
	assert.True(t, hasLineWith(all, "−     currency == 'EUR'", "not evaluated"), all)
	assert.True(t, hasLineWith(all, "● ▾ amount > 100.0 && currency == 'EUR'"), all)
	h.press("z")
	assert.Equal(t, folded, h.frame())
}

// A trace taller than the pane is read with J and K; the case row stays
// and the lines scrolled past are counted.
func TestRules_ExplainScrolls(t *testing.T) {
	h := newHarness(t, "checkout", 70, 20)
	rulesExplainSkipped(h)
	h.press("z")
	tr := h.m.traceUnderCursor()
	require.NotNil(t, tr)
	n := len(h.m.caseTraceLines(tr, h.m.mainWidth()))
	last := ansi.Strip(h.m.caseTraceLines(tr, h.m.mainWidth())[n-1])
	last = strings.TrimSpace(last)
	for range n + 3 {
		h.press("J")
	}
	assert.Equal(t, n-1, h.m.rw.trace.off, "J stops at the last line")
	frame := h.frame()
	assert.Contains(t, frame, strings.TrimSpace(last[:min(len(last), 30)]), "the last line is reachable")
	assert.Contains(t, frame, "above · K scrolls up")
	assert.Contains(t, frame, "case 1", "the case row stays")
	for range n + 3 {
		h.press("K")
	}
	assert.Zero(t, h.m.rw.trace.off)
	assert.NotContains(t, h.frame(), "above · K")

	// z changes the lines: the scroll starts again, so K is never dead.
	for range n + 3 {
		h.press("J")
	}
	h.press("z")
	assert.Zero(t, h.m.rw.trace.off)
	h.press("J", "K")
	assert.Zero(t, h.m.rw.trace.off)
}

// The files change on disk while x runs, before the poll has seen it (no
// reload): the run loaded other files than the snapshot shown, so its
// result is dropped, never drawn under the case.
func TestRules_ExplainDroppedWhenFilesMovedBeforePoll(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.press("g", "r")
	rulesShortCircuit(h)
	toRules(h, "R-003")
	h.press("enter", "]")
	stamp := h.m.snap.stamp
	h.hold()
	h.press("x")
	// The rule's expression changes on disk; nothing reloads.
	h.write(moneyFile, strings.Replace(h.read(moneyFile), "amount > 100.0 && currency == 'EUR'", "amount > 1.0 || currency == 'EUR'", 1))
	h.release()
	require.Equal(t, stamp, h.m.snap.stamp, "no reload yet")
	assert.Nil(t, h.m.rw.trace.res)
	r := h.m.rwRule()
	assert.Nil(t, h.m.caseTraceOf(*r, 0))
	assert.Contains(t, h.m.toast, "changed since x")
	assert.NotContains(t, h.frame(), "why: ")
}

// The trace lands on the case x was pressed on, by identity, whatever the
// cursor is on when it arrives: moving to another case, or to another
// rule, while it runs draws it under its own case only.
func TestRules_ExplainLandsOnItsCase(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.press("g", "r")
	rulesBroken(h)
	toRules(h, "R-002")
	h.press("enter", "]", "j")
	h.hold()
	h.press("x", "k") // case 1 is under the cursor when the trace lands
	h.release()
	r := h.m.rwRule()
	require.NotNil(t, r)
	require.Equal(t, 0, h.m.rw.caseCur.row)
	assert.Nil(t, h.m.caseTraceOf(*r, 0), "not on the case under the cursor")
	tr := h.m.caseTraceOf(*r, 1)
	require.NotNil(t, tr, "on the case x was pressed on")
	require.NotNil(t, tr.res)
	assert.Equal(t, "mixed currencies", tr.res.Name)
	assert.Equal(t, model.ResultFail, tr.res.Result)
	frame := h.frame()
	at := strings.Index(frame, "why: ")
	require.Positive(t, at, frame)
	assert.Less(t, strings.Index(frame, "mixed currencies"), at, "drawn under its case")

	// Another rule under the cursor when it lands: nothing under R-001's
	// cases, the trace still R-002's.
	h.hold()
	h.press("x", "esc", "k")
	h.release()
	r = h.m.rwRule()
	require.Equal(t, "R-001", r.ref())
	for i := range r.rule.Tests {
		assert.Nil(t, h.m.caseTraceOf(*r, i), "R-001 case %d", i)
	}
	assert.Equal(t, "R-002", h.m.rw.trace.id)
	h.press("j")
	r = h.m.rwRule()
	require.Equal(t, "R-002", r.ref())
	assert.NotNil(t, h.m.caseTraceOf(*r, 0), "case 1, where the second x was pressed")
}

// A trace that lands after the project changed (a reload since x) is not
// shown: what it explains is not what is shown.
func TestRules_ExplainDroppedWhenStale(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.press("g", "r")
	rulesBroken(h)
	toRules(h, "R-002")
	h.press("enter", "]", "j")
	h.hold()
	h.press("x")
	held := h.held
	h.held = nil
	h.holding = false
	// The case's expectation flips on disk and the snapshot reloads first.
	h.write(orderFile, strings.Replace(h.read(orderFile), "      - name: mixed currencies\n        expect: pass", "      - name: mixed currencies\n        expect: fail", 1))
	h.press("R")
	for _, c := range held {
		h.run(c)
	}
	r := h.m.rwRule()
	require.NotNil(t, r)
	assert.Nil(t, h.m.caseTraceOf(*r, 1))
	assert.Nil(t, h.m.rw.trace.res)
	assert.Contains(t, h.m.toast, "changed since x")
	assert.NotContains(t, h.frame(), "why: ")
}

// x twice: only the latest run's reply is kept.
func TestRules_ExplainLatestWins(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toRules(h, "R-002")
	h.press("enter", "]")
	h.hold()
	h.press("x", "j", "x")
	h.release()
	tr := h.m.rw.trace
	require.NotNil(t, tr.res)
	assert.Equal(t, "mixed currencies", tr.res.Name)
	r := h.m.rwRule()
	assert.Nil(t, h.m.caseTraceOf(*r, 0))
}

// x held behind a write that removes its case is dropped, with what was
// typed after it, never run on the case that slid under the cursor.
func TestRules_HeldExplainDroppedWhenItsCaseGoes(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toRules(h, "R-002")
	h.press("enter", "]", "j", "d", "tab")
	require.NotNil(t, h.m.confirm)
	h.hold()
	h.press("enter")  // remove case 2: the write is held
	h.press("x", "j") // aimed at case 2
	h.release()
	r := h.m.rwRule()
	require.Len(t, r.rule.Tests, 1)
	assert.Zero(t, h.m.rw.trace.stamp, "no trace run")
	assert.Contains(t, h.m.toast, "x dropped")
}

// hasLineWith reports whether some line of frame holds every one of subs.
func hasLineWith(frame string, subs ...string) bool {
	for _, l := range strings.Split(frame, "\n") {
		all := true
		for _, s := range subs {
			all = all && strings.Contains(l, s)
		}
		if all {
			return true
		}
	}
	return false
}

// Outside the Tests tab, and on the add row, x says where it works.
func TestRules_ExplainWhere(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toRules(h, "R-002")
	h.press("x")
	assert.Contains(t, h.m.toast, "Tests tab")
	h.press("enter", "]", ">", "x")
	assert.Contains(t, h.m.toast, "Select a case")
	h.press("z")
	assert.Contains(t, h.m.toast, "x explains the case first")
	assert.Zero(t, h.m.rw.trace.stamp)
}

// A hostile trace (256 nodes nested 255 deep, text with escapes, line
// breaks, a bidi control and wide runes, long values, errors and skipped
// branches, the why over several lines) draws every line within the pane
// at any width, with none of those characters; folded, only the deciding
// nodes and a count of the others.
func TestRules_ExplainHostileTraceFits(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	bad := "x\x1b[31m\nred‮界界界" + strings.Repeat("y", 200)
	var nodes []model.TraceNode
	for i := 1; i <= model.MaxTraceNodes; i++ {
		var v any = strings.Repeat("界", 300)
		n := model.TraceNode{ID: i, Parent: i - 1, Depth: i - 1, Text: bad, State: model.TraceValue, Value: &v, Shown: bad, Decided: i < 200}
		switch i % 7 {
		case 3:
			n.State, n.Error, n.Value = model.TraceError, bad, nil
		case 5:
			n.State, n.Value = model.TraceSkipped, nil
		}
		nodes = append(nodes, n)
	}
	tr := &caseTrace{stamp: "s", res: &model.TestResult{Result: model.ResultFail, Trace: &model.Trace{
		Source: bad, Nodes: nodes, Why: []string{bad, bad, bad}, Truncated: model.TraceCutNodes}}}
	for _, all := range []bool{false, true} {
		tr.all = all
		for iw := 0; iw <= 130; iw++ {
			lines := h.m.caseTraceLines(tr, iw)
			for _, l := range lines {
				plain := ansi.Strip(l)
				assert.LessOrEqual(t, width(l), max(iw-2, 0), "width %d: %q", iw, plain)
				assert.NotContains(t, plain, "\x1b", "width %d", iw)
				assert.NotContains(t, plain, "\n")
				assert.NotContains(t, plain, "‮")
			}
			if iw == 100 {
				joined := ansi.Strip(strings.Join(lines, "\n"))
				assert.Contains(t, joined, "the trace is cut: nodes")
				if all {
					assert.Contains(t, joined, "every node")
					assert.Greater(t, len(lines), model.MaxTraceNodes+2, "every node drawn")
				} else {
					assert.Contains(t, joined, "+57 nodes that did not decide it")
				}
			}
		}
	}
}
