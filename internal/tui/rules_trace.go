//go:build !js

package tui

// The Tests tab's explain (x): why a case gives its result. x runs the
// rule's cases with traces (rule report --rule R --trace, a read) and
// shows the case's trace under it: the why, then the sub-expressions that
// decided the result, indented by depth (z unfolds every node). The result
// belongs to the case x was pressed on, by identity (the rule by fragment,
// then reference; the case by name, an unnamed one by its number and
// payload) and to the snapshot it ran on: it is drawn under that case only,
// never under whatever the cursor is on when it lands, and not at all once
// the project changed.

import (
	"encoding/json"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// caseTrace is x's run for one case, for the snapshot it ran on.
type caseTrace struct {
	seq     int       // the latest x; an older run's reply is dropped
	rule    selection // the rule, by fragment then reference
	id      string    // its ID, for the toasts
	name    string    // the case's name ("" when it has none)
	index   int       // its position at x: with payload, an unnamed case's identity
	payload string
	expect  string
	stamp   string // the snapshot x ran on
	busy    bool
	res     *model.TestResult // the case's result, with its trace
	fail    string            // why the run gave the case no trace
	// all shows every node (z), not only those that decided the result;
	// a view setting, kept from one x to the next.
	all bool
	// off is how many of the trace's lines J has scrolled past (K back):
	// a trace taller than the pane is read with them, the case row kept.
	off int
}

// rwTraceScroll is J (down) and K (up) over the trace under the Tests
// cursor's case.
func (m *Model) rwTraceScroll(s string) tea.Cmd {
	tr := m.traceUnderCursor()
	if tr == nil {
		return m.say(s + " scrolls a case's trace: x explains the case first")
	}
	n := len(m.caseTraceLines(tr, m.mainWidth()))
	if s == "J" {
		tr.off = min(tr.off+1, max(n-1, 0))
	} else {
		tr.off = max(tr.off-1, 0)
	}
	return nil
}

// mainWidth is the Rules main pane's inner width as the layout pass last
// recorded it.
func (m *Model) mainWidth() int {
	if w := m.rects[focusMain].w - 2; w > 0 {
		return w
	}
	return m.w
}

// ruleBySel is the snapshot's rule entry with this identity (fragment,
// then reference), or nil.
func (m *Model) ruleBySel(sel selection) *ruleEntry {
	x := m.ruleIdx()
	if e, ok := x.entryFrag[sel.id]; ok && sel.id != "" {
		return &e
	}
	for _, rs := range x.setRules {
		for i := range rs {
			if rs[i].ref() == sel.name {
				return &rs[i]
			}
		}
	}
	return nil
}

// sameSel reports whether two selections name one element: by fragment
// when both have one, else by reference.
func sameSel(a, b selection) bool {
	if a.id != "" && b.id != "" {
		return a.id == b.id
	}
	return a.name == b.name
}

// rwExplain is x in the Tests tab: the case under the cursor, run with its
// trace.
func (m *Model) rwExplain() tea.Cmd {
	r := m.rwRule()
	switch {
	case r == nil:
		return m.say("Select a rule ([2]): x explains one of its cases")
	case r.kind != rkRule:
		return m.say("Only object rules have stored cases: domainforge rule test " + r.ref() + " --payload '{…}' --trace explains one")
	case deref(r.rule.Expression) == "":
		return m.say(r.rule.ID + " is a rule in prose only: there is nothing to explain")
	}
	tests := r.rule.Tests
	i := m.rw.caseCur.row
	if i >= len(tests) {
		return m.say("Select a case: x shows why the rule gives its result")
	}
	t := tests[i]
	id, stamp := r.rule.ID, m.snap.stamp
	tr := &m.rw.trace
	seq := tr.seq + 1
	*tr = caseTrace{seq: seq, rule: r.sel(), id: id, name: t.Name, index: i, payload: payloadText(t.Payload),
		expect: t.Expect, stamp: stamp, busy: true, all: tr.all}
	return readOp(m, m.ctx, core.RuleReport(), core.RuleReportIn{Rule: id, Trace: true}, func(m *Model, res core.Result[core.RuleReportOut], err error, line string) tea.Cmd {
		tr := &m.rw.trace
		if tr.seq != seq {
			return nil // a newer x replaced it
		}
		tr.busy = false
		if err != nil {
			m.logLine(line, true, "")
			tr.fail = err.Error()
			if ps := contract.ProblemsOf(err); len(ps) > 0 {
				tr.fail = ps[0].Message
			}
			return nil
		}
		m.logLine(line, false, "")
		if stamp != m.snap.stamp {
			// The project changed while it ran: what it explains is not
			// what is shown.
			*tr = caseTrace{seq: seq, all: tr.all}
			return m.say("The project changed since x: x explains the case again")
		}
		var run *core.RuleRun
		for k := range res.Data.Rules {
			if res.Data.Rules[k].Rule == id {
				run = &res.Data.Rules[k]
			}
		}
		if run == nil {
			tr.fail = id + " gave no result"
			return nil
		}
		// One evaluation for the row and its trace: the run is t's too.
		if m.ruleRuns == nil {
			m.ruleRuns = map[string]ruleRun{}
		}
		m.ruleRuns[id] = runOf(stamp, *run)
		switch {
		case len(run.Issues) > 0:
			tr.fail = id + " does not type-check: no case ran (its Editor shows why)"
		case i >= len(run.Results):
			tr.fail = "not run: the time budget ran out"
		case run.Results[i].Name != tr.name || run.Results[i].Expect != tr.expect:
			// The files moved under the snapshot (a change the poll has not
			// seen yet): the result is another case's.
			tr.fail = "the cases changed while it ran: x explains it again"
		default:
			got := run.Results[i]
			tr.res = &got
		}
		return nil
	})
}

// caseTraceOf is x's run when it belongs to case i of rule e, on the
// snapshot shown.
func (m *Model) caseTraceOf(e ruleEntry, i int) *caseTrace {
	tr := &m.rw.trace
	if tr.stamp == "" || tr.stamp != m.snap.stamp || e.kind != rkRule || !sameSel(tr.rule, e.sel()) {
		return nil
	}
	if i < 0 || i >= len(e.rule.Tests) {
		return nil
	}
	t := e.rule.Tests[i]
	switch {
	case tr.name != "":
		if t.Name != tr.name {
			return nil
		}
	case t.Name != "" || i != tr.index || payloadText(t.Payload) != tr.payload:
		return nil
	}
	return tr
}

// traceUnderCursor is the trace shown under the Tests cursor's case.
func (m *Model) traceUnderCursor() *caseTrace {
	r := m.rwRule()
	if r == nil {
		return nil
	}
	tr := m.caseTraceOf(*r, m.rw.caseCur.row)
	if tr == nil || tr.res == nil || tr.res.Trace == nil || len(tr.res.Trace.Nodes) == 0 {
		return nil
	}
	return tr
}

// rwUnfold is z: every node of the traces, or the decided ones only.
func (m *Model) rwUnfold() tea.Cmd {
	if m.rw.tab != rtTests || m.traceUnderCursor() == nil {
		return m.say("z shows every node of a case's trace: x explains the case first")
	}
	m.rw.trace.all = !m.rw.trace.all
	return nil
}

// maxTraceIndent is the most levels a trace node is indented by: deeper
// ones stay at it, so text never runs off a narrow pane.
const maxTraceIndent = 8

// caseTraceLines are x's run under its case: the why, then the nodes.
func (m *Model) caseTraceLines(tr *caseTrace, iw int) []string {
	st, g := m.st, m.g
	const pre = "     "
	tw := iw - len(pre) - 2 // the text's cells
	if tw < 4 {
		return nil
	}
	line := func(s string) string { return pre + fitStyled(s, tw, g.ellipsis) }
	switch {
	case tr.busy:
		return []string{line(st.accent.Render(m.spinGlyph() + " explaining"))}
	case tr.fail != "":
		return []string{line(st.er.Render(g.errG + " " + oneLine(tr.fail)))}
	case tr.res == nil || tr.res.Trace == nil:
		return []string{line(st.muted.Render("no trace"))}
	}
	t := tr.res.Trace
	if t.Omitted != "" {
		return []string{line(st.muted.Render("no trace: " + oneLine(t.Omitted)))}
	}
	var out []string
	for _, y := range t.Why {
		for k, l := range wrap("why: "+oneLine(y), tw) {
			if k == 0 {
				l = st.bold.Render(l[:4]) + st.text.Render(l[4:])
			} else {
				l = st.text.Render(l)
			}
			out = append(out, pre+l)
		}
	}
	// Literals are left out (their text is their value), as the CLI's text
	// output does.
	kids := map[int]int{}
	var shown []model.TraceNode
	hidden := 0
	for _, n := range t.Nodes {
		if n.Op == "literal" {
			continue
		}
		kids[n.Parent]++
		if tr.all || n.Decided {
			shown = append(shown, n)
		} else {
			hidden++
		}
	}
	shownKids := map[int]int{}
	for _, n := range shown {
		shownKids[n.Parent]++
	}
	valW := min(max(tw*2/5, 6), tw/2)
	for _, n := range shown {
		glyph := st.muted.Render(" ")
		value := nodeValue(n)
		vs := st.text
		switch {
		case n.State == model.TraceError:
			glyph, vs = st.er.Render(g.traceErr), st.er
		case n.State == model.TraceSkipped:
			glyph, vs = st.muted.Render(g.traceSkip), st.muted
		case n.Decided:
			glyph = st.accent.Render(g.traceDecided)
		}
		fold := "  "
		switch {
		case kids[n.ID] > shownKids[n.ID]:
			fold = st.muted.Render(g.foldShut) + " "
		case kids[n.ID] > 0:
			fold = st.muted.Render(g.foldOpen) + " "
		}
		text := n.TextLine
		if text == "" {
			text = strings.Join(strings.Fields(n.Text), " ")
		}
		left := glyph + " " + strings.Repeat("  ", min(n.Depth, maxTraceIndent)) + fold + st.text.Render(oneLine(text))
		right := vs.Render(fit(oneLine(value), min(valW, width(oneLine(value))), g.ellipsis))
		out = append(out, pre+fitStyled(m.row(left, right, tw, false), tw, g.ellipsis))
	}
	switch {
	case hidden > 0:
		out = append(out, line(st.muted.Render(g.text("+"+plainCount(hidden, "node")+" that did not decide it · z shows them"))))
	case tr.all && len(shown) > 0:
		out = append(out, line(st.muted.Render(g.text("every node · z shows the deciding ones only"))))
	}
	if t.Truncated != "" {
		out = append(out, line(st.muted.Render("the trace is cut: "+oneLine(t.Truncated))))
	}
	return out
}

// nodeValue is a trace node's value as people read it.
func nodeValue(n model.TraceNode) string {
	switch n.State {
	case model.TraceSkipped:
		return "not evaluated"
	case model.TraceError:
		return "error: " + strings.Join(strings.Fields(n.Error), " ")
	}
	if n.Shown != "" {
		return n.Shown
	}
	if n.Value == nil {
		return ""
	}
	b, err := json.Marshal(*n.Value)
	if err != nil {
		return ""
	}
	return string(b)
}

// explainLabel is the palette's label for x on case i of rule r.
func explainLabel(r *model.DocRule, i int) string {
	return "Explain case " + caseRef(r.Tests[i], i) + " of " + r.ID + " (why it gives its result)"
}
