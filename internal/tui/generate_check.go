//go:build !js

package tui

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
)

// Generate's Check tab: gen check --report, the built-in model checker on
// the tla target's modules (docs/tla-checking.md), like the playground's.
//
// C runs it as a read (readOp, project lane): never busy, never on its
// own (a check costs seconds), logged once per run. The latest wins: a
// second C cancels the first and only the latest result installs (seq).
// A write cancels it (cancelProjectReads → stopCheck) and the tab and a
// toast say so; esc on the Check tab cancels it too, and quitting cancels
// it with every read. A canceled check is run.cancelled, as any canceled
// command. A result whose snapshot is not the current one says so (the
// model changed since); stale gen/tla on disk is the result's own stale.
// Its caps are core's (Deps.CheckCaps, natively DefaultCheckCaps, with
// gen check's default options), shown from the result's limits.

// checkState is the Check tab's state, on genWS.
type checkState struct {
	out     *core.GenCheckOut
	probs   []contract.Problem // the result's problems (stale, clamped, findings)
	err     []contract.Problem // the run failed (tla.disabled, gen.blocked, run.cancelled)
	snap    int                // the snapshot generation the shown result ran on; -1: none
	seq     int                // results of another run are dropped
	running bool
	cancel  context.CancelFunc
	ctx     context.Context // the run in flight's (under rctx: a switch or quit cancels it)
	stopped string          // what stopped the last run before it landed ("" when nothing did)
	key     string          // the cursor: module NUL check name
	off     int             // the trace's scroll (J/K), from its first line; clamped where drawn
	runs    int             // checks started (the tests)
}

// checkRow is a check under its module.
type checkRow struct {
	module string
	run    *core.GenCheckRun
}

func (r checkRow) key() string { return r.module + "\x00" + r.run.Name }

// checkRows are the shown result's checks, module by module.
func (m *Model) checkRows() []checkRow {
	c := &m.gw.chk
	if c.out == nil {
		return nil
	}
	var rows []checkRow
	for i := range c.out.Modules {
		mod := &c.out.Modules[i]
		for j := range mod.Checks {
			rows = append(rows, checkRow{module: mod.Module, run: &mod.Checks[j]})
		}
	}
	return rows
}

// checkCur is the row under the cursor (by key, else the first), its
// index, or -1 with no rows.
func (m *Model) checkCur() (checkRow, int) {
	rows := m.checkRows()
	for i, r := range rows {
		if r.key() == m.gw.chk.key {
			return r, i
		}
	}
	if len(rows) == 0 {
		return checkRow{}, -1
	}
	return rows[0], 0
}

// checkMove moves the Check tab's cursor.
func (m *Model) checkMove(d int) {
	rows := m.checkRows()
	if len(rows) == 0 {
		return
	}
	_, i := m.checkCur()
	if k := rows[moveRow(i, d, len(rows))].key(); k != m.gw.chk.key {
		m.gw.chk.key, m.gw.chk.off = k, 0 // another check's trace, from its top
	}
}

// checkScroll is J/K on the Check tab: the trace of the check under the
// cursor, a few lines at a time.
func (m *Model) checkScroll(d int) {
	m.gw.chk.off = max(m.gw.chk.off+3*d, 0)
}

// runCheck is C: gen check --report, cancelling the one in flight.
func (m *Model) runCheck() tea.Cmd {
	gw := &m.gw
	c := &gw.chk
	if c.cancel != nil {
		c.cancel() // the latest wins: its reply is dropped by seq
	}
	c.seq++
	c.runs++
	c.running, c.stopped = true, ""
	// Under rctx: quitting and a session switch (cancelReads) cancel it.
	ctx, cancel := context.WithCancel(m.rctx)
	c.cancel, c.ctx = cancel, ctx
	seq, snap := c.seq, m.snap.gen
	gw.tab, gw.focus = tabCheck, focusMain
	return readOp(m, ctx, core.GenCheck(), core.GenCheckIn{Report: true}, func(m *Model, res core.Result[core.GenCheckOut], err error, line string) tea.Cmd {
		c := &m.gw.chk
		if seq != c.seq {
			return nil // a newer check replaced it
		}
		cancel()
		c.running, c.cancel, c.snap = false, nil, snap
		m.logLine(line, err != nil, "")
		if err != nil {
			if errors.Is(err, context.Canceled) {
				err = contract.Cancelled(err)
			}
			c.out, c.probs, c.err = nil, nil, contract.ProblemsOf(err)
			if len(c.err) == 0 {
				c.err = []contract.Problem{{Code: "internal", Severity: contract.SeverityError, Message: err.Error()}}
			}
			return nil
		}
		out := res.Data
		c.out, c.probs, c.err = &out, res.Problems, nil
		if r, _ := m.checkCur(); r.run != nil {
			if r.key() != c.key {
				c.off = 0
			}
			c.key = r.key() // kept when the check is still there, else the first
		}
		return nil
	})
}

// stopCheck cancels the check in flight, saying by what; nil when none
// runs.
func (m *Model) stopCheck(by string) tea.Cmd {
	c := &m.gw.chk
	if c.cancel == nil {
		return nil
	}
	c.cancel()
	c.cancel, c.running = nil, false // the tab and the footer say so now, not when the reply lands
	c.stopped = "The check was stopped by " + by + ": C checks again."
	return m.say("The TLA+ check was cancelled by " + by + ": C checks again")
}

// checkView is the Check tab: the run's state, its totals and caps, every
// check, and the trace of the one under the cursor.
func (m *Model) checkView(iw, ih int) []string {
	st, g := m.st, m.g
	c := &m.gw.chk
	var out []string
	note := func(s lipgloss.Style, text string) {
		for _, l := range wrap(text, iw-3) {
			out = append(out, " "+s.Render(g.text(l)))
		}
	}
	if c.running {
		note(st.accent, m.spinGlyph()+" Checking the TLA+ (gen check --report)"+g.ellipsis+" esc cancels")
	}
	if c.stopped != "" {
		note(st.warning, g.warn+" "+oneLine(c.stopped))
	}
	switch {
	case len(c.err) > 0:
		for _, p := range c.err {
			text := g.errG + " " + oneLine(p.Message)
			if p.Code == contract.CodeCancelled {
				text = g.errG + " Cancelled (run.cancelled): no result for what it did not finish"
			}
			if p.Hint != "" {
				text += " " + g.dash + " " + oneLine(p.Hint)
			}
			note(st.er, text)
		}
		return out
	case c.out == nil:
		if !c.running {
			note(st.muted, "C model-checks the TLA+ with the built-in checker (gen check --report). It never runs on its own: a check can take seconds.")
		}
		return out
	}
	if c.snap != m.snap.gen {
		note(st.warning, g.warn+" The model changed since this check: C checks again.")
	}
	out = append(out, m.checkSummary(iw)...)
	rows := m.checkRows()
	if len(rows) == 0 {
		for _, p := range c.probs {
			if p.Code == core.CodeTLANothing {
				note(st.muted, oneLine(p.Message))
			}
		}
		return out
	}
	return m.checkBody(out, rows, iw, ih)
}

// checkSummary is the result's verdict and totals, its caps, and the
// stale and clamped warnings.
func (m *Model) checkSummary(iw int) []string {
	st, g := m.st, m.g
	c := &m.gw.chk
	r := c.out
	var out []string
	t := r.Totals
	verdict := st.success.Render(g.check + " passed")
	if !r.Passed {
		verdict = st.er.Render(g.errG + " not passed")
	}
	sum := fmt.Sprintf("%d check%s %s %d hold %s %d violated %s %d reached %s %d unreached %s %d error%s",
		t.Checks, plural(t.Checks), g.dot, t.Holds, g.dot, t.Violated, g.dot, t.Reached, g.dot, t.Unreached, g.dot, t.Errors, plural(t.Errors))
	if t.Unchecked > 0 {
		sum += fmt.Sprintf(" %s %d unchecked", g.dot, t.Unchecked)
	}
	// Wrapped, never cut: an error or unchecked count at the end matters.
	for i, l := range wrap(g.text(sum), max(iw-3-width(verdict)-2, 8)) {
		lead := verdict + "  "
		if i > 0 {
			lead = pad(width(verdict) + 2)
		}
		out = append(out, " "+lead+st.text.Render(l))
	}
	l := r.Limits
	// The workers are left out: results do not depend on them.
	out = append(out, " "+st.muted.Render(fitStyled(g.text(fmt.Sprintf("caps per check: %s states %s %d MiB %s %d s for the run",
		thousands(l.MaxStates), g.dot, l.MaxMemoryMB, g.dot, l.Timeout)), iw-2, g.ellipsis)))
	for _, p := range c.probs {
		if p.Code == core.CodeTLAStale || p.Code == core.CodeTLAClamped {
			gl, s := m.sevGlyph(p.Severity)
			out = append(out, " "+s.Render(fitStyled(gl+" "+oneLine(p.Message), iw-2, g.ellipsis)))
		}
	}
	return out
}

// checkBody appends the checks (up to half of what is left) and the
// scrolled trace of the one under the cursor to out, in ih lines.
func (m *Model) checkBody(out []string, rows []checkRow, iw, ih int) []string {
	st, g := m.st, m.g
	c := &m.gw.chk
	cur, ci := m.checkCur()
	// The list takes up to half of what is left, the trace the rest.
	left := max(ih-len(out)-1, 2)
	listH := min(len(rows), max(left/2, 1))
	off := window(ci, 0, len(rows), listH)
	focused := m.gw.focus == focusMain
	for i := off; i < min(off+listH, len(rows)); i++ {
		out = append(out, " "+m.checkLine(rows[i], i == ci && focused, iw-2))
	}
	out = append(out, st.border.Render(strings.Repeat(g.h, iw)))
	// The trace scrolls (J/K) in what is left, its cut said.
	tr := m.traceLines(cur, iw)
	room := max(ih-len(out), 1)
	if len(tr) <= room {
		c.off = 0
		return append(out, tr...)
	}
	c.off = min(c.off, len(tr)-room+1)
	shown := tr[c.off:min(c.off+room-1, len(tr))]
	more := fmt.Sprintf("%d more line%s %s J/K scroll the trace", len(tr)-c.off-len(shown), plural(len(tr)-c.off-len(shown)), g.dot)
	if c.off > 0 {
		more = fmt.Sprintf("%d line%s above %s ", c.off, plural(c.off), g.dot) + more
	}
	out = append(out, shown...)
	return append(out, " "+st.muted.Render(fitStyled(g.text(g.ellipsis+" "+more), iw-2, g.ellipsis)))
}

// checkLine is one check: verdict glyph, module and name, then expect,
// trust, states and depth.
func (m *Model) checkLine(r checkRow, cur bool, w int) string {
	st, g := m.st, m.g
	run := r.run
	gl, s := g.check, st.success
	switch {
	case run.Verdict == "error" || run.Verdict == "unchecked":
		gl, s = g.warn, st.warning
	case !run.Passed:
		gl, s = g.errG, st.er
	}
	left := st.on(s, cur).Render(gl+" ") + st.on(st.text, cur).Render(oneLine(run.Name)) + st.on(st.muted, cur).Render("  "+oneLine(r.module))
	verdict := oneLine(run.Verdict)
	if run.Expect == "violated" { // a witness: violated is reached
		switch run.Verdict {
		case "violated":
			verdict = "reached"
		case "holds":
			verdict = "unreached"
		}
	}
	trust := oneLine(run.Trust)
	if trust == "trustworthy" {
		trust = "trusted"
	}
	right := verdict + " " + g.dot + " " + trust + " " + g.dot + " " + thousands(run.States) + " st"
	if run.Depth > 0 {
		right += " " + g.dot + " d" + strconv.Itoa(run.Depth)
	}
	right = g.text(right)
	// The right column (verdict, trust, states, depth) keeps priority:
	// the module, then the name, are cut first.
	if width(right) > w-12 {
		right = fitStyled(right, max(w-12, 4), g.ellipsis)
	}
	return m.row(left, st.on(st.muted, cur).Render(right), w, cur)
}

// traceLines are the trace of the check under the cursor: each step by
// its number in the whole trace, its action and line, the variables it
// changed; the cycle's start marked, a cut trace said.
func (m *Model) traceLines(r checkRow, iw int) []string {
	st, g := m.st, m.g
	if r.run == nil {
		return nil
	}
	run := r.run
	var out []string
	head := oneLine(r.module) + " " + g.dot + " " + oneLine(run.Name) + "  " + oneLine(run.Kind) + ", expect " + oneLine(run.Expect)
	out = append(out, " "+st.bold.Render(fitStyled(g.text(head), iw-2, g.ellipsis)))
	if run.Message != "" {
		out = append(out, " "+st.warning.Render(fitStyled(oneLine(run.Problem+": "+run.Message), iw-2, g.ellipsis)))
	}
	if run.Derived {
		out = append(out, " "+st.muted.Render(fitStyled("derived from "+oneLine(strings.Join(run.Of, ", ")), iw-2, g.ellipsis)))
	}
	if len(run.Trace) == 0 {
		return append(out, " "+st.muted.Render("No trace: a trace shows when a check is violated."))
	}
	if run.Truncated {
		out = append(out, " "+st.muted.Render(fitStyled(g.text("The trace is cut: its first and last states are kept, long values end in …"), iw-2, g.ellipsis)))
	}
	prev := 0
	for _, s := range run.Trace {
		if prev > 0 && s.Index > prev+1 {
			out = append(out, " "+st.muted.Render(g.text(fmt.Sprintf("  %s %d states not shown", g.ellipsis, s.Index-prev-1))))
		}
		prev = s.Index
		act := "initial state"
		if s.Action != "" {
			act = oneLine(s.Action)
			if s.Line > 0 {
				act += " (line " + strconv.Itoa(s.Line) + ")"
			}
		}
		mark := ""
		if run.Kind == "property" && !run.Stutter && s.Index-1 == run.Loop {
			mark = "  " + g.ref + " the cycle starts here"
		}
		out = append(out, " "+st.text.Render(fitStyled(strconv.Itoa(s.Index)+". "+act, iw-2, g.ellipsis))+st.accent.Render(g.text(mark)))
		for _, v := range s.Changed {
			out = append(out, "    "+st.muted.Render(fitStyled(oneLine(v.Name)+" = "+oneLine(v.Value), iw-5, g.ellipsis)))
		}
	}
	switch {
	case run.Kind == "property" && run.Stutter:
		out = append(out, " "+st.muted.Render("then stutters forever"))
	case run.Kind == "property" && run.Loop >= 0:
		out = append(out, " "+st.muted.Render("then back to state "+strconv.Itoa(run.Loop+1)))
	}
	return out
}

// thousands writes n with comma separators.
func thousands(n int64) string {
	s := strconv.FormatInt(n, 10)
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	var b strings.Builder
	for i, r := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(r)
	}
	if neg {
		return "-" + b.String()
	}
	return b.String()
}
