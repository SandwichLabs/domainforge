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

// x on a case runs rule report --rule --trace (one read, logged with
// --trace) and shows the case's why and the nodes that decided it under
// the case; z shows every node and back; the run is t's too.
func TestRules_ExplainCase(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	rulesExplain(h)
	assert.Equal(t, "domainforge rule report --rule R-002 --trace", h.lastLog())
	tr := h.m.rw.trace
	require.NotNil(t, tr.res, tr.fail)
	assert.Equal(t, "mixed currencies", tr.name)
	require.NotNil(t, tr.res.Trace)
	require.NotEmpty(t, tr.res.Trace.Nodes)
	frame := h.frame()
	assert.Contains(t, frame, "why: lines.all(l, l.price.currency == total.currency) is false")
	assert.True(t, hasLineWith(frame, "● ▾ lines.all(l, l.price.currency == total.currency)", "false"), frame)
	run, ok := h.m.runShown("R-002")
	require.True(t, ok, "x's run is the rule's run")
	assert.Equal(t, 1, run.failed)

	// Only the deciding nodes, then every node with z, then back.
	decided, all := 0, 0
	for _, n := range tr.res.Trace.Nodes {
		if n.Op != "literal" {
			all++
			if n.Decided {
				decided++
			}
		}
	}
	before := h.frame()
	h.press("z")
	assert.True(t, h.m.rw.trace.all)
	if all > decided {
		assert.NotEqual(t, before, h.frame())
	}
	h.press("z")
	assert.Equal(t, before, h.frame())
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
