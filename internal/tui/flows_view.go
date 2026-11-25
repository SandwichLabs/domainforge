//go:build !js

package tui

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/SandwichLabs/domainforge/internal/contract"
	diag "github.com/SandwichLabs/domainforge/internal/diagram"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// flowsBody draws Flows: Machines, States, Transitions and Flows on the
// left, the focused machine (or flow) on the right.
func (m *Model) flowsBody(w, h, y int) []string {
	if m.snap.state != stateReady {
		return m.stateBody(w, h)
	}
	fw := &m.fw
	m.rects = [5]rect{}
	defer m.flowsHits()
	if m.single() || m.screen == screenFull {
		if fw.focus == focusMain || m.form != nil {
			// A form is drawn in the main pane: it shows while open.
			m.rects[focusMain] = rect{0, y, w, h}
			return m.fwMain(w, h)
		}
		m.rects[fw.focus] = rect{0, y, w, h}
		return m.fwPanel(fw.focus, w, h)
	}
	lw := m.leftWidth(w)
	want := make([]int, numFlowPanels)
	for p := range want {
		want[p] = max(len(m.fwRows(p, lw-2)), 1) + 2
	}
	grow := fw.focus
	if grow == focusMain {
		grow = fw.last
	}
	hs := stackHeights(want, grow, h)
	var left []string
	for p := range hs {
		m.rects[p] = rect{0, y + len(left), lw, hs[p]}
		left = append(left, m.fwPanel(p, lw, hs[p])...)
	}
	m.rects[focusMain] = rect{lw, y, w - lw, h}
	return hjoin(left[:min(len(left), h)], m.fwMain(w-lw, h))
}

// fwPanel draws one numbered list panel of Flows.
func (m *Model) fwPanel(p, w, h int) []string {
	st, g := m.st, m.g
	fw := &m.fw
	title := "[" + strconv.Itoa(p+1) + "] " + flowPanelTitles[p]
	switch p {
	case fStates, fTransitions:
		if e := m.fwMachine(); e != nil {
			title += " " + g.dot + " " + e.o.Name
		}
	case fFlows:
		if e := m.fwMachine(); e != nil {
			title += " " + g.dot + " " + e.c.Name
		}
	}
	if m.loading {
		title = m.spinGlyph() + " " + title
	}
	rows := m.fwRows(p, w-2)
	n := len(m.fwItems(p))
	right := "0"
	if n > 0 {
		right = strconv.Itoa(fw.cur[p].row+1) + "/" + strconv.Itoa(n)
	}
	if n > 0 {
		rows = rows[window(fw.cur[p].row, 0, len(rows), h-2):]
	}
	return panel{title: " " + title + " ", right: right, lines: rows, focused: fw.focus == p}.render(st, g, w, h)
}

// fwRows are a Flows panel's rows: one per item, the cursor row marked.
func (m *Model) fwRows(p, w int) []string {
	rk := flowRows{m: m, p: p, w: w}
	switch p {
	case fMachines:
		return rk.machines()
	case fStates:
		return rk.states()
	case fTransitions:
		return rk.transitions()
	}
	return rk.flows()
}

// flowRows draws one Flows list's rows.
type flowRows struct {
	m    *Model
	p, w int
}

func (r flowRows) empty(msg string) []string {
	var out []string
	for _, l := range wrap(r.m.g.text(msg), r.w-2) {
		out = append(out, " "+r.m.st.muted.Render(l))
	}
	return out
}

// mark is a row's cursor mark, and whether it is the focused cursor row.
func (r flowRows) mark(i int) (string, bool) {
	st, fw := r.m.st, &r.m.fw
	cur := fw.focus == r.p && i == fw.cur[r.p].row
	if i == fw.cur[r.p].row {
		return st.on(st.accent, cur).Render(fit(r.m.g.cursor, 2, "")), cur
	}
	return st.on(st.text, cur).Render("  "), cur
}

func (r flowRows) name(s string, i int, cur bool) string {
	st := r.m.st
	if i == r.m.fw.cur[r.p].row {
		return st.on(st.bold, cur).Render(oneLine(s))
	}
	return st.on(st.text, cur).Render(oneLine(s))
}

// line lays out a row, the problems' mark at the right.
func (r flowRows) line(left, right string, ps []contract.Problem, cur bool) string {
	st := r.m.st
	if len(ps) > 0 {
		right += st.on(st.text, cur).Render(" ") + r.m.probMark(ps, cur)
	}
	return r.m.row(left, right+st.on(st.text, cur).Render(" "), r.w, cur)
}

func (r flowRows) machines() []string {
	m, st, g := r.m, r.m.st, r.m.g
	ms := m.fwMachines()
	if len(ms) == 0 {
		return r.empty("No lifecycles yet " + g.dash + " in Domain, f on an aggregate with a status field, then n.")
	}
	multi := len(m.snap.doc.Contexts) > 1
	var out []string
	for i, e := range ms {
		mk, cur := r.mark(i)
		gl, _ := g.kind(deref(e.o.Kind))
		label := e.o.Name
		if multi {
			label = objRef(e.c, e.o)
		}
		if e.mach.Name != "lifecycle" {
			label += "#" + e.mach.Name
		}
		left := mk + st.on(st.accent, cur).Render(gl+" ") + r.name(label, i, cur)
		right := st.on(st.muted, cur).Render(oneLine(deref(e.mach.Field)) + " " + g.dot + " " + strconv.Itoa(len(e.mach.States)))
		out = append(out, r.line(left, right, m.fwProblems(e), cur))
	}
	return out
}

func (r flowRows) states() []string {
	m, st, g := r.m, r.m.st, r.m.g
	e := m.fwMachine()
	switch {
	case e == nil:
		return r.empty("Select a machine in [1].")
	case len(e.mach.States) == 0:
		return r.empty("No states yet " + g.dash + " press n to add one.")
	}
	var out []string
	for i, s := range e.mach.States {
		mk, cur := r.mark(i)
		gl, word := st.on(st.text, cur).Render("  "), ""
		switch {
		case deref(s.Initial) && deref(s.Terminal):
			gl, word = st.on(st.accent, cur).Render(g.initial)+st.on(st.success, cur).Render(g.terminal+" "), "initial, terminal"
		case deref(s.Initial):
			gl, word = st.on(st.accent, cur).Render(g.initial+" "), "initial"
		case deref(s.Terminal):
			gl, word = st.on(st.success, cur).Render(g.terminal+" "), "terminal"
		}
		out = append(out, r.line(mk+gl+r.name(s.Name, i, cur), st.on(st.muted, cur).Render(word), m.stateProblems(*e, s), cur))
	}
	return out
}

func (r flowRows) transitions() []string {
	m, st, g := r.m, r.m.st, r.m.g
	e := m.fwMachine()
	switch {
	case e == nil:
		return r.empty("Select a machine in [1].")
	case len(e.mach.Transitions) == 0:
		return r.empty("No transitions yet " + g.dash + " a adds one from the focused state.")
	}
	var out []string
	for i, t := range e.mach.Transitions {
		mk, cur := r.mark(i)
		lead := st.on(st.text, cur).Render(" ")
		if ps := m.elemProblems(t.Meta); len(ps) > 0 {
			lead = m.probMark(ps, cur)
		}
		left := mk + lead + st.on(st.text, cur).Render(" ") + r.name(t.From+" "+g.arrow+" "+t.To, i, cur) +
			st.on(st.muted, cur).Render(" ") + st.on(st.warning, cur).Render(g.event+" "+oneLine(t.Event))
		right := ""
		if deref(t.Guard) != "" {
			right = st.on(st.accent, cur).Render(g.guard)
		}
		if n := len(t.Effects); n > 0 {
			right += st.on(st.muted, cur).Render(" " + plainCount(n, "effect"))
		}
		if n := len(t.Actions); n > 0 {
			right += st.on(st.muted, cur).Render(" " + strconv.Itoa(n) + " action" + plural(n))
		}
		out = append(out, r.line(left, right, nil, cur))
	}
	return out
}

func (r flowRows) flows() []string {
	m, st, g := r.m, r.m.st, r.m.g
	fs := m.fwFlows()
	if len(fs) == 0 {
		where := "this project"
		if e := m.fwMachine(); e != nil {
			where = e.c.Name
		}
		return r.empty("No flows in " + where + " " + g.dash + " domainforge flow add <Context.Name> adds one.")
	}
	all := m.fwMachine() == nil
	var out []string
	for i, f := range fs {
		mk, cur := r.mark(i)
		label := f.f.Name
		if all {
			label = f.ref()
		}
		out = append(out, r.line(mk+r.name(label, i, cur), st.on(st.muted, cur).Render(plainCount(len(f.f.Steps), "step")), m.flowProblems(f), cur))
	}
	return out
}

// stateProblems are validate's problems about one state (by URI, else by
// its location's element).
func (m *Model) stateProblems(e machEntry, s *model.DocState) []contract.Problem {
	if ps := m.elemProblems(s.Meta); len(ps) > 0 {
		return ps
	}
	label := "(" + e.o.Name + "#" + e.mach.Name + "/" + s.Name + ")"
	var out []contract.Problem
	for _, p := range m.snap.problems {
		if p.URI == "" && strings.HasSuffix(p.Location, label) && p.Severity != contract.SeverityInfo {
			out = append(out, p)
		}
	}
	return out
}

// flowElemProblems are validate's problems about a flow (s nil) or one
// of its steps: by URI fragment, else (a hand-written flow not yet given
// identities) by its location's element in the flow's context's flows/.
func (m *Model) flowElemProblems(f flowEntry, s *model.DocStep) []contract.Problem {
	meta, label := f.f.Meta, f.f.Name
	if s != nil {
		meta, label = s.Meta, label+"/"+s.Command
	}
	if fragment(meta) != "" {
		return m.elemProblems(meta)
	}
	prefix := "contexts/" + model.Kebab(f.c.Name) + "/flows/"
	var out []contract.Problem
	for _, p := range m.ruleIdx().byLoc[label] {
		if strings.HasPrefix(p.Location, prefix) {
			out = append(out, p)
		}
	}
	return out
}

// flowProblems are validate's problems about a flow and its steps.
func (m *Model) flowProblems(f flowEntry) []contract.Problem {
	ps := m.flowElemProblems(f, nil)
	for _, s := range f.f.Steps {
		ps = append(ps, m.flowElemProblems(f, s)...)
	}
	slices.SortStableFunc(ps, func(a, b contract.Problem) int {
		if a.Severity == b.Severity {
			return 0
		}
		if a.Severity == contract.SeverityError {
			return -1
		}
		return 1
	})
	return ps
}

// fwMain is the main pane: the focused machine's header, tabs and tab, or
// the focused flow's swimlane; an inline form above it.
func (m *Model) fwMain(w, h int) []string {
	st, g := m.st, m.g
	fw := &m.fw
	iw, ih := w-2, h-2
	focused := fw.focus == focusMain
	if m.form != nil && !m.form.row {
		var lines []string
		for _, l := range m.form.renderIn(st, g, iw-2, ih) {
			lines = append(lines, " "+l)
		}
		return panel{lines: lines, focused: true}.render(st, g, w, h)
	}
	var lines []string
	var body func(avail int) []string
	if fw.flowShown {
		f := m.fwFlow()
		if f == nil {
			return panel{lines: []string{" " + st.muted.Render("No flow selected.")}, focused: focused}.render(st, g, w, h)
		}
		head := st.bold.Render(oneLine(f.f.Name)) + "  " + st.muted.Render("flow of "+oneLine(f.c.Name)+" "+g.dot+" "+plainCount(len(f.f.Steps), "step"))
		if len(f.f.Requirements) > 0 {
			head += st.muted.Render(" " + g.dot + " " + oneLine(strings.Join(f.f.Requirements, " ")))
		}
		desc := st.muted.Render(oneLine(deref(f.f.Description)))
		lines = []string{" " + fitStyled(head, iw-1, g.ellipsis), " " + fitStyled(desc, iw-1, g.ellipsis), st.border.Render(strings.Repeat(g.h, iw))}
		m.tabSpans = nil
		body = func(avail int) []string { return m.swimlane(*f, iw, avail) }
	} else {
		e := m.fwMachine()
		if e == nil {
			msg := []string{" " + st.muted.Render(g.text("No state machine yet "+g.dash+" in Domain, select an aggregate with a status field, f (its Lifecycle tab), then n."))}
			if fs := m.fwFlows(); len(fs) > 0 {
				msg = append(msg, "", " "+st.muted.Render("4 focuses the flows; enter shows one."))
			}
			return panel{lines: msg, focused: focused}.render(st, g, w, h)
		}
		gl, _ := g.kind(deref(e.o.Kind))
		head := st.accent.Render(gl) + " " + st.bold.Render(oneLine(e.ref())) + "  " +
			st.muted.Render("field "+oneLine(deref(e.mach.Field))+" "+g.dot+" "+plainCount(len(e.mach.States), "state")+" "+g.dot+" "+plainCount(len(e.mach.Transitions), "transition"))
		if ps := m.fwProblems(*e); len(ps) > 0 {
			errs, warns := count(ps)
			if errs > 0 {
				head += "  " + st.er.Render(g.errG+" "+strconv.Itoa(errs))
			}
			if warns > 0 {
				head += "  " + st.warning.Render(g.warn+" "+strconv.Itoa(warns))
			}
		}
		lines = []string{" " + fitStyled(head, iw-1, g.ellipsis), " " + m.fwTabRow(iw), st.border.Render(strings.Repeat(g.h, iw))}
		body = func(avail int) []string { return m.machineTab(*e, iw, avail) }
	}
	if f := m.form; f != nil && f.row {
		lines = append(lines, " "+st.bold.Render(fitStyled(oneLine(f.title), iw-2, g.ellipsis)))
		lines = append(lines, f.sentenceLines(st, g, iw-3, "  ")...)
		lines = append(lines, st.border.Render(strings.Repeat(g.h, iw)))
	}
	strip := m.fwStrip(iw)
	avail := max(ih-len(lines)-len(strip), 0)
	if len(strip) > 0 {
		avail = max(avail-1, 0)
	}
	b := body(avail)
	if len(b) > avail {
		b = b[:avail]
	}
	lines = append(lines, b...)
	if len(strip) > 0 {
		for len(lines) < ih-len(strip)-1 {
			lines = append(lines, "")
		}
		lines = append(lines, st.border.Render(strings.Repeat(g.h, iw)))
		lines = append(lines, strip...)
	}
	return panel{lines: lines, focused: focused}.render(st, g, w, h)
}

// fwTabRow is a machine's tab row: full labels, else the active one only.
func (m *Model) fwTabRow(iw int) string {
	st, g := m.st, m.g
	var tabs []string
	for i, t := range machineTabs {
		if i == m.fw.tab {
			tabs = append(tabs, st.activeTab.Render(" "+t+" "))
		} else {
			tabs = append(tabs, st.muted.Render(" "+t+" "))
		}
	}
	row := strings.Join(tabs, " ")
	m.tabSpans = spans(0, tabs, 1)
	if width(row)+2 > iw {
		row = strings.Join(tabs, "")
		m.tabSpans = spans(0, tabs, 0)
	}
	if width(row)+2 > iw {
		row = st.muted.Render(g.ellipsis) + tabs[m.fw.tab] + st.muted.Render(g.ellipsis)
		m.tabSpans = make([][2]int, len(tabs))
		e := width(g.ellipsis)
		m.tabSpans[m.fw.tab] = [2]int{e, e + width(tabs[m.fw.tab])}
	}
	return fitStyled(row, iw-1, g.ellipsis)
}

// fwStrip is the bottom strip: the focused transition's effects, then the
// focused state's or transition's problems (the first first), then the
// last command's.
func (m *Model) fwStrip(iw int) []string {
	var ps []contract.Problem
	var lead []string
	if e := m.fwMachine(); e != nil && !m.fw.flowShown {
		switch m.fwList() {
		case fStates:
			if s := m.fwState(); s != nil {
				ps = append(ps, m.stateProblems(*e, s)...)
			}
		case fTransitions:
			if t := m.fwTransition(); t != nil {
				ps = append(ps, m.elemProblems(t.Meta)...)
				if len(t.Effects) > 0 {
					// What the transition sets as it fires (e edits it).
					lead = append(lead, fitStyled(" "+m.effectsSpan(t, false), iw, m.g.ellipsis))
				}
			}
		}
	}
	if m.fw.flowShown {
		if f := m.fwFlow(); f != nil {
			if r := m.stepRowAt(); r != nil && r.step != nil {
				ps = append(ps, m.flowElemProblems(*f, r.step)...)
			}
			// Then the flow's own (its instances' and interruptions'), which
			// no cursor row names.
			ps = append(ps, m.flowElemProblems(*f, nil)...)
		}
	}
	return append(lead, m.problemStrip(append(ps, m.opProbs...), iw)...)
}

// problemStrip is a main pane's bottom strip: the first two of ps (no
// repeats, no info), each with its fix.
func (m *Model) problemStrip(ps []contract.Problem, iw int) []string {
	st, g := m.st, m.g
	var out []string
	seen := map[string]bool{}
	for _, p := range ps {
		k := p.Code + "\x00" + p.Message
		if seen[k] || p.Severity == contract.SeverityInfo {
			continue
		}
		seen[k] = true
		gl, s := m.sevGlyph(p.Severity)
		fix := ""
		if p.Hint != "" {
			fix = "   " + p.Hint
			if width(fix) > iw/2 {
				fix = fitStyled(fix, iw/2, g.ellipsis)
			}
		}
		room := iw - 1 - width(fix)
		out = append(out, fitStyled(" "+fitStyled(s.Render(oneLine(gl+" "+p.Message)), room, g.ellipsis)+st.muted.Render(oneLine(fix)), iw, g.ellipsis))
		if len(out) == 2 {
			break
		}
	}
	return out
}

// diagramStyle maps a canvas role to its style.
func (m *Model) diagramStyle(role uint8) lipgloss.Style {
	st := m.st
	switch role {
	case roleBox:
		return st.border
	case roleName:
		return st.text
	case roleEdge, roleMuted:
		return st.muted
	case roleLabel:
		return st.warning
	case roleGuard, roleInitial:
		return st.accent
	case roleFocus:
		return st.accent.Bold(true)
	case roleTerminal:
		return st.success
	case roleError:
		return st.er
	}
	return st.text
}

// machineTab draws the shown tab of a machine.
func (m *Model) machineTab(e machEntry, iw, ih int) []string {
	switch m.fw.tab {
	case mtDiagram:
		return m.diagramView(e, iw, ih)
	case mtTable:
		return m.tableView(e, iw, ih)
	case mtSimulate:
		return m.simView(e, iw, ih)
	case mtAnalysis:
		return m.analysisView(e, iw, ih)
	}
	return m.sourceView(e, iw, ih)
}

// focusTransition is the transition the diagram and table highlight: the
// one under [3]'s cursor while [3] is the list the pane follows.
func (m *Model) focusTransition() string {
	if m.fwList() == fTransitions {
		if t := m.fwTransition(); t != nil {
			return trKey(t)
		}
	}
	return ""
}

// diagramView draws the machine as a graph, scrolled to keep the focused
// state (or transition) in view; the transitions it cannot draw are
// listed under it.
func (m *Model) diagramView(e machEntry, iw, ih int) []string {
	st, g := m.st, m.g
	fw := &m.fw
	if len(e.mach.States) == 0 {
		return []string{" " + st.muted.Render("No states yet "+g.dash+" n adds one; a adds a transition from the focused state.")}
	}
	focusState := ""
	if s := m.fwState(); s != nil {
		focusState = s.Name
	}
	ftr := m.focusTransition()
	d := layoutDiagram(e.mach, g, focusState, ftr)
	under := m.notDrawn(d, ftr, iw)
	vis := max(ih-len(under)-1, 3)
	if len(under) > 0 && ih-len(under)-1 < 3 {
		under, vis = nil, ih-1
	}
	cw, chh := d.cv.Width(), len(d.cv.Rows)
	view := iw - 1
	if fw.follow {
		if r, ok := m.diagramFocus(d, focusState, ftr); ok {
			fw.hoff, fw.voff = follow(r, fw.hoff, fw.voff, view, vis)
		}
		fw.follow = false
	}
	fw.hoff = min(max(fw.hoff, 0), max(cw-view, 0))
	fw.voff = min(max(fw.voff, 0), max(chh-vis, 0))
	out := []string{}
	for _, l := range renderCanvas(&d.cv, m.diagramStyle, fw.hoff, view, fw.voff, vis) {
		out = append(out, " "+l)
	}
	for len(out) < min(chh-fw.voff, vis) {
		out = append(out, "")
	}
	if cw > view {
		scroll := fmt.Sprintf("columns %d-%d of %d %s %s scroll", fw.hoff+1, min(fw.hoff+view, cw), cw, g.dot, g.text("←→"))
		out = append(out, " "+st.muted.Render(fitStyled(scroll, iw-2, g.ellipsis)))
	}
	return append(out, under...)
}

// diagramFocus is the region to keep in view: the focused transition's
// source box and label, else the focused state's box.
func (m *Model) diagramFocus(d diagram, focusState, ftr string) (rect, bool) {
	if t := m.fwTransition(); ftr != "" && t != nil {
		y, hasRow := d.edgeRow[ftr]
		b, hasBox := d.boxes[t.From]
		if hasRow && hasBox {
			return rect{b.x, y, d.edgeX[ftr] + maxLabel + 4 - b.x, 1}, true
		}
	}
	r, ok := d.boxes[focusState]
	return r, ok
}

// follow scrolls a view of w×h at (x, y) so r is in it; a scroll of two
// columns or less is none (the first column whole).
func follow(r rect, x, y, w, h int) (int, int) {
	if r.x+r.w > x+w {
		x = r.x + r.w - w
	}
	if r.x < x {
		x = r.x
	}
	if x <= 2 {
		x = 0
	}
	if r.y+r.h > y+h {
		y = r.y + r.h - h
	}
	if r.y < y {
		y = r.y
	}
	return x, y
}

// notDrawn lists the transitions the graph does not draw.
func (m *Model) notDrawn(d diagram, ftr string, iw int) []string {
	st, g := m.st, m.g
	var under []string
	for _, x := range d.other {
		t := x.tr
		lead := g.arrow
		switch x.kind {
		case "loop":
			lead = g.text("↺")
		case "back":
			lead = g.text("←")
		}
		line := st.muted.Render(lead+" ") + st.text.Render(oneLine(t.From+" "+g.arrow+" "+t.To)) + st.muted.Render(" on ") + st.warning.Render(oneLine(t.Event))
		if deref(t.Guard) != "" {
			line += " " + st.accent.Render(g.guard)
		}
		mark := "  "
		if trKey(t) == ftr {
			mark = st.accent.Bold(true).Render(g.cursor + " ")
		}
		under = append(under, " "+fitStyled(mark+line+st.muted.Render("  ("+x.kind+")"), iw-2, g.ellipsis))
	}
	if len(under) > 0 {
		under = append([]string{" " + st.muted.Render("Not drawn:")}, under...)
	}
	return under
}

// tableView draws the state × event matrix: blank is not allowed, → To
// fires, λ→ To fires when its guard holds.
func (m *Model) tableView(e machEntry, iw, ih int) []string {
	st, g := m.st, m.g
	fw := &m.fw
	if len(e.mach.States) == 0 {
		return []string{" " + st.muted.Render("No states yet "+g.dash+" n adds one.")}
	}
	if len(e.mach.Transitions) == 0 {
		return []string{" " + st.muted.Render("No transitions yet "+g.dash+" a adds one from the focused state.")}
	}
	focusState := ""
	if s := m.fwState(); s != nil {
		focusState = s.Name
	}
	cv, focusRow, nameW := stateTable(e.mach, g, focusState, m.focusTransition())
	legend := "blank: not allowed (no transition takes the event there) " + g.dot + " " + g.arrow + " To: fires " + g.dot + " " +
		g.guard + g.arrow + " To: fires when its guard holds"
	view, cw := iw-1, cv.Width()
	if cw > view {
		legend += " " + g.dot + " " + g.text("←→") + " scroll"
	}
	legendLines := wrap(g.text(legend), iw-2)
	if len(legendLines) > 2 {
		legendLines = legendLines[:2]
	}
	vis := max(ih-1-len(legendLines), 3)
	// The State column stays while the events scroll sideways under it.
	nameW = min(nameW, view)
	ew := view - nameW
	if fw.follow {
		if focusRow >= 0 {
			_, fw.voff = follow(rect{0, focusRow, 1, 1}, 0, fw.voff, view, vis-2)
		}
		fw.follow = false
	}
	fw.hoff = min(max(fw.hoff, 0), max(cw-view, 0))
	fw.voff = min(max(fw.voff, 0), max(len(cv.Rows)-vis, 0))
	rows := func(y0, h int) []string {
		var out []string
		names := renderCanvas(&cv, m.diagramStyle, 0, nameW, y0, h)
		events := renderCanvas(&cv, m.diagramStyle, nameW+fw.hoff, ew, y0, h)
		for i := range names {
			out = append(out, " "+names[i]+events[i])
		}
		return out
	}
	// The header stays; the rows scroll under it.
	out := append(rows(0, 2), rows(2+fw.voff, vis-2)...)
	out = append(out, "")
	for _, l := range legendLines {
		out = append(out, " "+st.muted.Render(l))
	}
	return out
}

// stateTable draws the matrix on a canvas (two header rows, then a row
// per state) and returns the focused state's row index among the states,
// and the State column's width.
func stateTable(mach *model.DocMachine, g glyphs, focusState, ftr string) (canvas, int, int) {
	var events []string
	for _, t := range mach.Transitions {
		if !slices.Contains(events, t.Event) {
			events = append(events, t.Event)
		}
	}
	cell := func(state, ev string) ([]*model.DocTransition, string) {
		var ts []*model.DocTransition
		var parts []string
		for _, t := range mach.Transitions {
			if t.From == state && t.Event == ev {
				ts = append(ts, t)
				p := g.arrow + " " + oneLine(t.To)
				if deref(t.Guard) != "" {
					p = g.guard + p
				}
				parts = append(parts, p)
			}
		}
		return ts, strings.Join(parts, ", ")
	}
	nameW := 5
	for _, s := range mach.States {
		nameW = max(nameW, width(oneLine(s.Name))+4)
	}
	nameW = min(nameW, maxBoxName+4)
	colW := make([]int, len(events))
	for j, ev := range events {
		colW[j] = min(width(oneLine(ev)), maxLabel)
		for _, s := range mach.States {
			_, txt := cell(s.Name, ev)
			colW[j] = max(colW[j], width(txt))
		}
		colW[j] = min(colW[j], maxLabel+4) + 2
	}
	var cv canvas
	cv.Put(0, 0, truncRight("State", nameW, g.ellipsis), roleMuted)
	x := nameW
	for j, ev := range events {
		cv.Put(x, 0, truncRight(oneLine(ev), colW[j]-2, g.ellipsis), roleLabel)
		x += colW[j]
	}
	cv.Put(0, 1, strings.Repeat(diag.EdgeH(g.ascii), x), roleEdge)
	focusRow := -1
	for i, s := range mach.States {
		lead, role := stateLead(g, s), uint8(roleName)
		if s.Name == focusState {
			focusRow, role = i, roleFocus
			if lead == "  " {
				lead = g.cursor + " "
			}
		}
		cv.Put(0, i+2, truncRight(lead+oneLine(s.Name), nameW-1, g.ellipsis), role)
		x := nameW
		for j, ev := range events {
			ts, txt := cell(s.Name, ev)
			cv.Put(x, i+2, truncRight(txt, colW[j]-2, g.ellipsis), cellRole(ts, ftr))
			x += colW[j]
		}
	}
	return cv, focusRow, nameW
}

// stateLead is a state's mark: ▸ initial, ◉ terminal (both, when it is
// both).
func stateLead(g glyphs, s *model.DocState) string {
	switch {
	case deref(s.Initial) && deref(s.Terminal):
		return g.initial + g.terminal + " "
	case deref(s.Initial):
		return g.initial + " "
	case deref(s.Terminal):
		return g.terminal + " "
	}
	return "  "
}

// cellRole is a table cell's role: the focus, guarded, or plain.
func cellRole(ts []*model.DocTransition, ftr string) uint8 {
	for _, t := range ts {
		if trKey(t) == ftr {
			return roleFocus
		}
	}
	if len(ts) > 0 && deref(ts[0].Guard) != "" {
		return roleGuard
	}
	return roleName
}

// simView draws the Simulate tab: where the simulation started, where it
// is, and each event's outcome with its guards.
func (m *Model) simView(e machEntry, iw, ih int) []string {
	st, g := m.st, m.g
	sim := &m.fw.sim
	if sim.mach != e.ref() {
		return []string{" " + st.muted.Render("x on a state ([2], or the focused one) simulates from it: pick the events allowed,"),
			" " + st.muted.Render("give each a payload, see every guard pass or fail. Nothing is written.")}
	}
	out := m.simHead(e, iw)
	now := sim.now()
	if len(sim.events) == 0 {
		return append(out, " "+st.muted.Render(g.text("No events yet "+g.dash+" enter picks one allowed in "+oneLine(now)+".")))
	}
	var rows []string
	cursorAt := 0
	for i, ev := range sim.events {
		cur := m.fw.focus == focusMain && i == sim.row
		if cur {
			cursorAt = len(rows)
		}
		var step *model.SimStep
		if sim.out != nil && i < len(sim.out.Steps) {
			step = &sim.out.Steps[i]
		}
		rows = append(rows, m.simStepRows(i, ev, step, cur, iw)...)
	}
	rows = keepInView(rows, cursorAt, max(ih-len(out)-2, 2))
	out = append(out, rows...)
	return append(out, "", " "+st.muted.Render(fitStyled(g.text("enter next event "+g.dot+" backspace takes one back "+g.dot+" E object payload "+g.dot+" x restarts from the focused state"), iw-2, g.ellipsis)))
}

// simHead is the Simulate tab's head: start, now, the object's payload,
// a stale note and the last run's error.
func (m *Model) simHead(e machEntry, iw int) []string {
	st, g := m.st, m.g
	sim := &m.fw.sim
	now := sim.now()
	nowG := ""
	for _, s := range e.mach.States {
		if s.Name == now && deref(s.Terminal) {
			nowG = " " + g.terminal + " terminal"
		}
	}
	head := st.muted.Render("from ") + st.text.Render(oneLine(sim.from)) + st.muted.Render(" "+g.dot+" now ") + st.bold.Render(oneLine(now)) + st.success.Render(nowG)
	if sim.busy {
		head += "  " + st.accent.Render(m.spinGlyph()+" running")
	}
	obj := "{}"
	if sim.object != "" {
		obj = oneLine(sim.object)
	}
	out := []string{" " + fitStyled(head, iw-2, g.ellipsis),
		" " + fitStyled(st.muted.Render("object ")+st.text.Render(obj)+st.muted.Render("  (E edits it in $EDITOR)"), iw-2, g.ellipsis)}
	if sim.out != nil && sim.stamp != m.snap.stamp {
		out = append(out, " "+st.warning.Render(fitStyled(g.warn+" the model changed since this ran: x starts again", iw-2, g.ellipsis)))
	}
	for _, p := range sim.err {
		for _, l := range wrap(g.errG+" "+oneLine(p.Message), iw-3) {
			out = append(out, " "+st.er.Render(g.text(l)))
		}
	}
	if sim.out != nil {
		out = append(out, m.simSummary(sim.out, iw)...)
	}
	return append(out, "")
}

// simSummary is what a run says as a whole: the rules that fail at the
// start (steps list a rule only when its result changes, so these are
// the baseline), the rules not checked, and its note.
func (m *Model) simSummary(o *model.SimOutput, iw int) []string {
	st, g := m.st, m.g
	var out []string
	// The run's baseline: steps list a rule only when its result
	// changes, so the rules that already fail at the start are here.
	for i, r := range o.StartRules {
		if i == maxSimRuleRows {
			out = append(out, " "+st.muted.Render(fitStyled("at the start: +"+strconv.Itoa(len(o.StartRules)-i)+" more", iw-2, g.ellipsis)))
			break
		}
		out = append(out, " "+m.simRuleLine(r, "at the start: ", iw-2))
	}
	if n := len(o.Unchecked); n > 0 {
		var parts []string
		for i, u := range o.Unchecked {
			if i == maxSimRuleRows {
				parts = append(parts, "+"+strconv.Itoa(n-i)+" more")
				break
			}
			parts = append(parts, oneLine(u.Rule)+" ("+oneLine(strings.Join(u.Missing, ", "))+")")
		}
		out = append(out, " "+st.muted.Render(fitStyled("not checked, the object leaves out: "+strings.Join(parts, "; "), iw-2, g.ellipsis)))
	}
	if o.Note != "" {
		for _, l := range wrap(oneLine(o.Note), max(iw-3, 8)) {
			out = append(out, " "+st.muted.Render(l))
		}
	}
	return out
}

// maxSimRuleRows is how many rules (or other machines) a part of the
// Simulate tab lists before "+N more".
const maxSimRuleRows = 8

// simRuleLine is one rule's result in a simulation, cut to w: fail is an
// error mark, error (it cannot be evaluated: the payload lacks what it
// reads, say) a warning, pass (it holds again) a check; a result this
// version does not know is shown as it is, muted.
func (m *Model) simRuleLine(r model.SimRuleResult, lead string, w int) string {
	st, g := m.st, m.g
	var mark, verb, why string
	style := st.muted
	switch r.Result {
	case "fail":
		mark, style, verb, why = g.errG, st.er, "fails", r.Message
	case "error":
		mark, style, verb, why = g.warn, st.warning, "cannot be evaluated", r.Error
	case "pass":
		mark, style, verb = g.check, st.success, "holds again"
		if r.Was == "" {
			verb = "holds"
		}
	default:
		mark, verb = g.dot, oneLine(r.Result)
	}
	line := mark + " " + lead + "rule " + oneLine(r.Rule) + " " + verb
	if why != "" {
		line += ": " + oneLine(why)
	}
	return style.Render(fitStyled(line, max(w, 8), g.ellipsis))
}

// simStepRows are one event's rows: its outcome, then each guard tried
// (pass, fail or the error) and the note.
func (m *Model) simStepRows(i int, ev simEv, step *model.SimStep, cur bool, iw int) []string {
	st, g := m.st, m.g
	num := st.on(st.muted, cur).Render(fmt.Sprintf("%2d ", i+1))
	name := st.on(st.warning, cur).Render(g.event + " " + oneLine(ev.name))
	pl := ""
	if p := strings.TrimSpace(ev.payload); p != "" && p != "{}" {
		pl = st.on(st.muted, cur).Render("  " + oneLine(p))
	}
	if step == nil {
		return []string{" " + m.row(num+st.on(st.muted, cur).Render(m.spinGlyph()+" ")+name+pl, "", iw-2, cur)}
	}
	mark := st.on(st.success, cur).Render(g.check + " ")
	what := st.on(st.text, cur).Render("  " + oneLine(step.From+" "+g.arrow+" "+step.To))
	if step.Outcome != model.SimFired {
		mark = st.on(st.er, cur).Render(g.errG + " ")
		what = st.on(st.er, cur).Render("  " + step.Outcome + " in " + oneLine(step.From))
	}
	rows := []string{" " + m.row(num+mark+name+what+pl, "", iw-2, cur)}
	for _, c := range step.Candidates {
		if c.Guard == "" && c.Result == "pass" && step.Outcome == model.SimFired {
			continue
		}
		res := st.success.Render("pass")
		switch c.Result {
		case "fail":
			res = st.er.Render("fail")
		case "error":
			res = st.er.Render("error")
		}
		guard := st.muted.Render("no guard")
		if c.Guard != "" {
			guard = st.accent.Render(g.guard) + " " + st.text.Render(oneLine(c.Guard))
		}
		// The result stays in view: the transition and guard give way.
		room := iw - 7
		left := fitStyled(st.muted.Render(oneLine(c.Transition)+"  ")+guard, max(room-width(res)-2, 1), g.ellipsis)
		rows = append(rows, "      "+left+"  "+res)
		if c.Result == "error" && c.Error != "" {
			// The engine's message, whole: it says why the guard could
			// not be evaluated.
			for _, l := range wrap(oneLine(c.Error), max(room-2, 8)) {
				rows = append(rows, "        "+st.er.Render(l))
			}
		}
	}
	// The object's other machines that took the event with it (or kept
	// it from firing), then what the fired transitions' effects changed,
	// then the rules whose result changed with the step (a report: the
	// step still fired).
	for i, o := range step.Others {
		if i == maxSimRuleRows {
			rows = append(rows, "      "+st.muted.Render(fitStyled("+"+strconv.Itoa(len(step.Others)-i)+" more machines", max(iw-7, 8), g.ellipsis)))
			break
		}
		style, what := st.text, oneLine(o.From+" "+g.arrow+" "+o.To)
		if o.Outcome != model.SimFired {
			style, what = st.er, oneLine(o.Outcome+" in "+o.From)
		}
		line := st.muted.Render("with ") + st.text.Render(oneLine(o.Machine)) + st.muted.Render(": ") + style.Render(what)
		if o.Note != "" {
			line += st.muted.Render(" " + g.dash + " " + oneLine(o.Note))
		}
		rows = append(rows, "      "+fitStyled(line, max(iw-7, 8), g.ellipsis))
	}
	for _, c := range step.Changes {
		line := st.muted.Render("set ") + st.text.Render(oneLine(c.Path)) + st.muted.Render(": ") +
			st.text.Render(simChangeValue(c.Before, c.Truncated, g.ellipsis)) + st.muted.Render(" "+g.arrow+" ") + st.text.Render(simChangeValue(c.After, c.Truncated, g.ellipsis))
		rows = append(rows, "      "+fitStyled(line, max(iw-7, 8), g.ellipsis))
	}
	for _, r := range step.Rules {
		rows = append(rows, "      "+m.simRuleLine(r, "", iw-7))
	}
	if step.Note != "" {
		for _, l := range wrap(oneLine(step.Note), max(iw-7, 8)) {
			rows = append(rows, "      "+st.muted.Render(l))
		}
	}
	return rows
}

// simValue is a value of a simulated object as compact JSON, as payloads
// are written; absent (nil) says so.
func simValue(v any, ell string) string {
	if v == nil {
		return "(absent)"
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return oneLine(fmt.Sprint(v))
	}
	out := strings.TrimSpace(b.String())
	if r := []rune(out); len(r) > maxSimValue {
		// Drawn on one line and cut to the pane anyway: a large list is
		// never escaped whole each frame.
		out = string(r[:maxSimValue]) + ell
	}
	return oneLine(out)
}

// simChangeValue is one side of a change: a value core cut (its change
// marked truncated; core's text, "… (truncated: N bytes)") as that text,
// else as simValue draws it.
func simChangeValue(v any, truncated bool, ell string) string {
	if t, ok := v.(string); ok && truncated && strings.Contains(t, "(truncated: ") {
		if r := []rune(t); len(r) > maxSimValue {
			t = string(r[:maxSimValue]) + ell
		}
		return oneLine(t)
	}
	return simValue(v, ell)
}

// maxSimValue is how many characters of a value the simulator draws.
const maxSimValue = 400

// analysisView draws machine analyze's findings; enter goes to the state
// or transition.
func (m *Model) analysisView(e machEntry, iw, ih int) []string {
	st, g := m.st, m.g
	an := m.analysisShown()
	if an == nil {
		return []string{" " + st.accent.Render(m.spinGlyph()) + " " + st.muted.Render("Analysing "+oneLine(e.ref())+g.ellipsis)}
	}
	var out []string
	if len(an.err) > 0 {
		for _, l := range wrap(g.errG+" "+oneLine(an.err[0].Message), iw-3) {
			out = append(out, " "+st.er.Render(g.text(l)))
		}
		return out
	}
	o := an.out
	sum := fmt.Sprintf("%s %s %d unreachable %s %d dead end%s", plainCount(len(o.States), "state"), g.dot, len(o.Unreachable), g.dot, len(o.DeadEnds), plural(len(o.DeadEnds)))
	if an.busy || an.snap != m.snap.gen {
		sum += "  " + m.spinGlyph()
	}
	out = append(out, " "+st.muted.Render(fitStyled(sum, iw-2, g.ellipsis)), "")
	if len(an.probs) == 0 {
		return append(out, " "+st.success.Render(fitStyled(g.check+" No findings: every state is reachable, every non-terminal state has a way out, no guards overlap.", iw-2, g.ellipsis)))
	}
	var rows []string
	for i, p := range an.probs {
		cur := m.fw.focus == focusMain && i == an.row
		gl, s := m.sevGlyph(p.Severity)
		left := st.on(s, cur).Render(gl+" "+oneLine(p.Code)) + st.on(st.text, cur).Render("  "+oneLine(p.Message))
		rows = append(rows, " "+m.row(left, "", iw-2, cur))
		if p.Hint != "" {
			rows = append(rows, "     "+st.muted.Render(fitStyled("fix: "+oneLine(p.Hint), iw-6, g.ellipsis)))
		} else {
			rows = append(rows, "")
		}
	}
	vis := max(ih-len(out)-2, 2)
	start := window(an.row*2, 0, len(rows), vis)
	start -= start % 2
	out = append(out, rows[start:]...)
	if len(out) > ih-2 {
		out = out[:max(ih-2, 0)]
	}
	return append(out, "", " "+st.muted.Render("enter goes to the state or transition"))
}

// sourceView is the machine's section of its object's file (object show
// --source), read-only; E opens the file.
func (m *Model) sourceView(e machEntry, iw, ih int) []string {
	st, g := m.st, m.g
	d, ok := m.details[kindObject+":"+objRef(e.c, e.o)]
	switch {
	case !ok:
		return []string{" " + st.accent.Render(m.spinGlyph()) + " " + st.muted.Render("Reading "+oneLine(objRef(e.c, e.o))+g.ellipsis)}
	case len(d.err) > 0:
		return []string{" " + st.er.Render(fitStyled(g.errG+" "+oneLine(d.err[0].Message), iw-2, g.ellipsis))}
	case d.object == nil:
		return nil
	}
	src := machineSection(d.object.Source, e.mach.Name)
	lines := []string{" " + st.muted.Render(fitStyled(oneLine(d.object.File)+"  (read-only here: E opens it in $EDITOR)", iw-2, g.ellipsis))}
	body := strings.Split(strings.TrimRight(src, "\n"), "\n")
	vis := max(ih-1, 1)
	fw := &m.fw
	fw.voff = min(max(fw.voff, 0), max(len(body)-vis, 0))
	for _, l := range body[fw.voff:] {
		lines = append(lines, " "+st.text.Render(fitStyled(oneLine(l), iw-2, g.ellipsis)))
	}
	return lines
}

// machineSection is the part of an object file that holds the machine
// named name: the list item under machines: (the whole file when it is
// not found, a hand-formatted file say).
func machineSection(src, name string) string {
	lines := strings.Split(src, "\n")
	in, start, end := false, -1, len(lines)
	indent := -1
	for i, l := range lines {
		trim := strings.TrimLeft(l, " ")
		ind := len(l) - len(trim)
		switch {
		case !in && l == "machines:":
			in = true
		case in && start < 0 && strings.HasPrefix(trim, "- name: ") && strings.TrimSpace(strings.TrimPrefix(trim, "- name: ")) == name:
			start, indent = i, ind
		case in && start >= 0 && trim != "" && (ind < indent || (ind == indent && strings.HasPrefix(trim, "- "))):
			end = i
		case in && start < 0 && trim != "" && ind == 0:
			in = false
		}
		if start >= 0 && end < len(lines) {
			break
		}
	}
	if start < 0 {
		return src
	}
	return "machines:\n" + strings.Join(lines[start:end], "\n")
}

// swimlane draws a flow: its declared instances (name, aggregate, start
// state) above the steps, the steps (actor | command | aggregate or
// instance | event | policy, the failures indented under their step,
// broken references marked ✖ in their cell), then its interruptions
// below them. Instances and interruptions are read-only here (the CLI
// edits them: flow instance, flow interruption).
func (m *Model) swimlane(f flowEntry, iw, ih int) []string {
	st, g := m.st, m.g
	fw := &m.fw
	ln := lane{m: m, f: f, iw: iw, cw: laneWidths(f, iw), run: m.flowRunShown(f)}
	head := pad(4)
	if ln.run != nil {
		head += pad(2) // the run column
	}
	for i, c := range []string{"Actor", "Command", "Aggregate", "Event"} {
		head += fit(c, ln.cw[i], "")
	}
	var lines []string
	cursorAt := 0
	for i, r := range m.stepRows() {
		cur := fw.focus == focusMain && i == fw.stepCur.row
		if i == fw.stepCur.row {
			cursorAt = len(lines)
		}
		mk := st.on(st.text, cur).Render("  ")
		if i == fw.stepCur.row {
			mk = st.on(st.accent, cur).Render(fit(g.cursor, 2, ""))
		}
		switch {
		case r.step == nil:
			lines = append(lines, " "+m.row(mk+st.on(st.muted, cur).Render(" + add a step (n)"), "", iw-2, cur))
		case r.fail >= 0:
			lines = append(lines, ln.failure(mk, r.step, r.fail, cur))
		default:
			lines = append(lines, ln.step(mk, r.step, cur))
		}
	}
	// The run's lines (its end, the instances' states) come off the top;
	// the steps keep at least three rows (or all of them); the instances
	// and interruptions share what is left, each cut with a "+N more" row.
	runL := m.runLines(f, iw)
	if len(runL) > max(ih-6, 0) {
		runL = runL[:max(ih-6, 0)]
	}
	avail := max(ih-3-len(runL), 2)
	extra := max(avail-min(len(lines), 3), 0)
	nIns, nInt := 0, len(f.f.Interruptions)
	if len(f.f.Instances) > 0 {
		nIns = len(f.f.Instances) + 1 // and the heading
	}
	if nIns+nInt > extra {
		nInt = min(nInt, extra/2)
		nIns = extra - nInt
		if nIns < 2 { // a heading alone says nothing
			nIns, nInt = 0, min(len(f.f.Interruptions), extra)
		}
	}
	ins := ln.instances(f, nIns)
	ints := ln.interruptions(f, nInt)
	var out []string
	out = append(out, ins...)
	out = append(out, " "+st.muted.Render(fitStyled(head+"Policy", iw-2, g.ellipsis)))
	// The steps scroll to keep the cursor in view and are cut at their
	// budget, so the interruptions below them stay on screen.
	stepH := max(avail-len(ins)-len(ints), 2)
	lines = keepInView(lines, cursorAt, stepH)
	if len(ints) > 0 && len(lines) > stepH {
		lines = lines[:stepH]
	}
	out = append(out, lines...)
	out = append(out, ints...)
	hint := "enter shows the steps: n adds one, e edits, F adds a failure, d deletes " + g.dot + " x runs the flow, p its payloads"
	if fw.focus == focusMain {
		hint = "n add step " + g.dot + " e edit " + g.dot + " F add failure " + g.dot + " r rename " + g.dot + " d delete " + g.dot + " x run " + g.dot + " p payloads " + g.dot + " y copy"
	}
	return append(append(append(out, ""), runL...), " "+st.muted.Render(fitStyled(g.text(hint), iw-2, g.ellipsis)))
}

// capRows keeps at most n of rows, the last of them saying how many more
// there are; nothing when n < 1.
func (ln lane) capRows(rows []string, n int) []string {
	if n < 1 {
		return nil
	}
	if len(rows) <= n {
		return rows
	}
	more := len(rows) - n + 1
	return append(rows[:n-1:n-1], "   "+ln.m.st.muted.Render(fitStyled("+"+strconv.Itoa(more)+" more", ln.iw-4, ln.m.g.ellipsis)))
}

// instances are the flow's declared instances, one row each: name,
// aggregate and the state it starts in, marked by validate's problems on
// their field (instances/<i>/aggregate, instances/<i>/start); at most n
// rows, the first a heading.
func (ln lane) instances(f flowEntry, n int) []string {
	st, g := ln.m.st, ln.m.g
	if len(f.f.Instances) == 0 || n < 2 {
		return nil
	}
	rows := []string{" " + st.muted.Render(fitStyled("Instances", ln.iw-2, g.ellipsis))}
	var body []string
	for i, in := range f.f.Instances {
		at := "instances/" + strconv.Itoa(i)
		agg, asty := ln.marked(oneLine(in.Aggregate), st.accent, ln.refMark(nil, at+"/aggregate"))
		if in.Aggregate == "" {
			agg = g.dash
		}
		start, ssty := "initial", st.muted
		if in.Start != "" {
			start, ssty = ln.marked(oneLine(in.Start), st.text, ln.refMark(nil, at+"/start"))
		}
		text := st.accent.Render(g.instance+" ") + st.bold.Render(oneLine(in.Name)) + st.muted.Render(": ") + asty.Render(agg) +
			st.muted.Render(" (starts ") + ssty.Render(start) + st.muted.Render(")")
		if in.Shared {
			// One aggregate every run drives (the tla target's runs).
			text += st.muted.Render("  ") + st.accent.Render("shared")
		}
		body = append(body, "   "+fitStyled(text, ln.iw-4, g.ellipsis))
	}
	return append(rows, ln.capRows(body, n-1)...)
}

// interruptions are what may cut the flow short at any step, one row
// each: when, the event delivered as compensation, the compensation;
// marked by their field (interruptions/<i>/when, interruptions/<i>/event);
// at most n rows.
func (ln lane) interruptions(f flowEntry, n int) []string {
	st, g := ln.m.st, ln.m.g
	if len(f.f.Interruptions) == 0 || n < 1 {
		return nil
	}
	var body []string
	for i, it := range f.f.Interruptions {
		at := "interruptions/" + strconv.Itoa(i)
		when, wsty := ln.marked(oneLine(it.When), st.text, ln.refMark(nil, at+"/when"))
		text := st.er.Render(g.interrupt+" ") + st.muted.Render("interruption: ") + wsty.Render(when)
		if it.Event != "" {
			ev, sty := ln.marked(g.event+" "+oneLine(it.Event), st.warning, ln.refMark(nil, at+"/event"))
			text += st.muted.Render("  raises ") + sty.Render(ev)
		}
		if t, sty, ok := ln.targetList(nil, at+"/", it.Instance, it.Instances); ok {
			text += st.muted.Render(" to ") + sty.Render(t)
		}
		if it.Compensation != "" {
			text += st.muted.Render("  "+g.arrow+" ") + st.text.Render(oneLine(it.Compensation))
		}
		body = append(body, "   "+fitStyled(text, ln.iw-4, g.ellipsis))
	}
	return ln.capRows(body, n)
}

// laneWidths are the swimlane's column widths (actor, command, aggregate
// or instance, event), from the steps, capped for the pane.
func laneWidths(f flowEntry, iw int) []int {
	cw := []int{5, 7, 9, 5}
	for _, s := range f.f.Steps {
		cw[0] = max(cw[0], width(oneLine(deref(s.Actor))))
		cw[1] = max(cw[1], width(oneLine(s.Command)))
		cw[2] = max(cw[2], width(oneLine(stepTarget(s)))+2)
		cw[3] = max(cw[3], width(oneLine(deref(s.Event)))+2)
	}
	limits := []int{14, 20, 20, 20}
	if iw < 90 {
		limits = []int{10, 14, 14, 14}
	}
	for i := range cw {
		cw[i] = min(cw[i], limits[i]) + 2
	}
	return cw
}

// stepTarget is what the aggregate column shows: the instance a step
// names (with its glyph's room), else its aggregate.
func stepTarget(s *model.DocStep) string {
	if len(s.Instances) > 0 {
		names := s.Instances
		if i := deref(s.Instance); i != "" {
			names = append([]string{i}, names...)
		}
		return "  " + strings.Join(names, ", ")
	}
	if i := deref(s.Instance); i != "" {
		return "  " + i
	}
	return deref(s.Aggregate)
}

// lockText is what a step's locks say before its policy (read-only
// here: flow step edit --holds and --releases change them): "holds old;
// releases old  ", or "".
func lockText(s *model.DocStep) string {
	var parts []string
	if len(s.Holds) > 0 {
		parts = append(parts, "holds "+strings.Join(s.Holds, ", "))
	}
	if len(s.Releases) > 0 {
		parts = append(parts, "releases "+strings.Join(s.Releases, ", "))
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, "; ") + "  "
}

// lane draws the swimlane's rows.
type lane struct {
	m   *Model
	f   flowEntry
	iw  int
	cw  []int
	run *flowRun // the run whose marks it draws; nil for none
}

// laneFields are the problem fields a step's row draws in a cell (the
// others mark the row's lead).
func laneField(field string) bool {
	switch field {
	case "aggregate", "event", "instance", "instances":
		return true
	}
	if strings.HasPrefix(field, "instances/") {
		return true
	}
	if !strings.HasPrefix(field, "failures/") {
		return false
	}
	return strings.HasSuffix(field, "/event") || strings.HasSuffix(field, "/instance") ||
		strings.HasSuffix(field, "/instances") || strings.Contains(field, "/instances/")
}

// targetList is the instances a step, failure path or interruption
// names (one, then several), each marked by validate's problems on its
// own field (at+"instance", at+"instances/<j>"), the whole list by
// at+"instances" (both named, or a step that also names an aggregate);
// styled by the worst of them. ok is false when it names none.
func (ln lane) targetList(step *model.DocStep, at, one string, several []string) (string, lipgloss.Style, bool) {
	st, g := ln.m.st, ln.m.g
	if one == "" && len(several) == 0 {
		return "", st.accent, false
	}
	var worst contract.Severity
	note := func(sev contract.Severity) {
		if sev == contract.SeverityError || (sev == contract.SeverityWarning && worst == "") {
			worst = sev
		}
	}
	var names []string
	name := func(n string, sev contract.Severity) {
		note(sev)
		t, _ := ln.marked(oneLine(n), st.accent, sev)
		names = append(names, t)
	}
	if one != "" {
		name(one, ln.refMark(step, at+"instance"))
	}
	for j, n := range several {
		name(n, ln.refMark(step, at+"instances/"+strconv.Itoa(j)))
	}
	text := g.instance + " " + strings.Join(names, ", ")
	whole := ln.refMark(step, at+"instances")
	note(whole)
	text, _ = ln.marked(text, st.accent, whole)
	switch worst {
	case contract.SeverityError:
		return text, st.er, true
	case contract.SeverityWarning:
		return text, st.warning, true
	}
	return text, st.accent, true
}

// refMark is validate's verdict on one reference drawn in a cell, by the
// problem's field (aggregate, instance, event, failures/<i>/event, a
// flow's instances/<i>/aggregate|start, interruptions/<i>/event|when),
// never its message: the worst severity of the element's problems on that
// field (flow.unknown_object, flow.unknown_instance and flow.unknown_state
// are errors, flow.wrong_kind a warning, flow.bad_step either), "" when
// it is fine.
func (ln lane) refMark(step *model.DocStep, field string) contract.Severity {
	var sev contract.Severity
	for _, p := range ln.m.flowElemProblems(ln.f, step) {
		if p.Field != field {
			continue
		}
		switch p.Severity {
		case contract.SeverityError:
			return contract.SeverityError
		case contract.SeverityWarning:
			sev = contract.SeverityWarning
		}
	}
	return sev
}

// marked is a reference's text with its mark: ✖ (red) when it names no
// object, ⚠ when it names one of the wrong kind.
func (ln lane) marked(text string, sty lipgloss.Style, sev contract.Severity) (string, lipgloss.Style) {
	st, g := ln.m.st, ln.m.g
	switch sev {
	case contract.SeverityError:
		return g.errG + " " + text, st.er
	case contract.SeverityWarning:
		return g.warn + " " + text, st.warning
	}
	return text, sty
}

// cell is one column's cell: the value (or a dash), marked when validate
// says the reference is broken.
func (ln lane) cell(i int, text string, sty lipgloss.Style, sev contract.Severity, cur bool) string {
	st, g := ln.m.st, ln.m.g
	v := oneLine(text)
	switch {
	case v == "" && sev == "":
		v, sty = g.dash, st.muted
	case v == "":
		v, sty = ln.marked(g.dash, sty, sev)
	default:
		v, sty = ln.marked(v, sty, sev)
	}
	return st.on(sty, cur).Render(fit(v, ln.cw[i]-1, g.ellipsis)) + st.on(st.text, cur).Render(" ")
}

func (ln lane) step(mk string, s *model.DocStep, cur bool) string {
	m, st, g := ln.m, ln.m.st, ln.m.g
	ev := deref(s.Event)
	evSev := ln.refMark(s, "event")
	// The target column: the instance the step names (◇ old), else its
	// aggregate; a step that names both (flow.bad_step) shows the instance
	// with the mark.
	target, tSev := deref(s.Aggregate), ln.refMark(s, "aggregate")
	tSty := st.accent
	if in := deref(s.Instance); in != "" {
		target = g.instance + " " + oneLine(in)
		if sv := ln.refMark(s, "instance"); sv != "" {
			tSev = sv
		}
	}
	if len(s.Instances) > 0 {
		// Several instances take its one event: each name marked on its
		// own (instances/<j>), the list by instances.
		target, tSty, _ = ln.targetList(s, "", deref(s.Instance), s.Instances)
		tSev = ""
	}
	lead := st.on(st.text, cur).Render("  ")
	// The lead marks the step's problems that no cell of this row shows
	// (a failure's event is marked on its own row).
	var others []contract.Problem
	for _, p := range m.flowElemProblems(ln.f, s) {
		if !laneField(p.Field) {
			others = append(others, p)
		}
	}
	if len(others) > 0 {
		lead = m.probMark(others, cur) + st.on(st.text, cur).Render(" ")
	}
	evText := ev
	if ev != "" {
		evText = g.event + " " + ev
	}
	line := mk + lead + ln.runMark(ln.run, s, cur) + ln.cell(0, deref(s.Actor), st.text, "", cur) + ln.cell(1, s.Command, st.bold, "", cur) +
		ln.cell(2, target, tSty, tSev, cur) + ln.cell(3, evText, st.warning, evSev, cur) + st.on(st.muted, cur).Render(oneLine(lockText(s)+deref(s.Policy)))
	return " " + m.row(line, "", ln.iw-2, cur)
}

func (ln lane) failure(mk string, s *model.DocStep, i int, cur bool) string {
	m, st, g := ln.m, ln.m.st, ln.m.g
	fl := s.Failures[i]
	on := func(s lipgloss.Style) lipgloss.Style { return st.on(s, cur) }
	text := on(st.er).Render(g.branch) + on(st.text).Render(oneLine(fl.When))
	if fl.Event != "" {
		ev, sty := ln.marked(g.event+" "+oneLine(fl.Event), st.warning, ln.refMark(s, "failures/"+strconv.Itoa(i)+"/event"))
		text += on(st.muted).Render("  raises ") + on(sty).Render(ev)
	}
	if t, sty, ok := ln.targetList(s, "failures/"+strconv.Itoa(i)+"/", fl.Instance, fl.Instances); ok {
		// Where its event goes, when it names targets (else the step's).
		text += on(st.muted).Render(" to ") + on(sty).Render(t)
	}
	if fl.Compensation != "" {
		text += on(st.muted).Render("  "+g.arrow+" ") + on(st.text).Render(oneLine(fl.Compensation))
	}
	return " " + m.row(mk+ln.runFailureMark(ln.run, s, i, cur)+on(st.text).Render(pad(ln.cw[0]+2))+text, "", ln.iw-2, cur)
}

// flowsHints are Flows' footer keys.
func (m *Model) flowsHints() []hint {
	fw := &m.fw
	back := []hint{}
	if m.backWS >= 0 && fw.focus != focusMain {
		back = []hint{{key: "esc", label: "back to " + workspaceNames[m.backWS]}}
	}
	if fw.flowShown {
		h := []hint{{key: "n", label: "add step", write: true}, {key: "e", label: "edit", write: true}, {key: "F", label: "add failure", write: true}, {key: "d", label: "delete", write: true}, {key: "r", label: "rename", write: true}, {key: "x", label: "run"}, {key: "p", label: "payloads"}}
		if fw.focus != focusMain {
			// The steps show without their cursor: the step verbs wait for
			// enter (d deletes the flow).
			h = []hint{{key: "enter", label: "steps"}, {key: "n", label: "add step", write: true}, {key: "d", label: "delete flow", write: true}, {key: "x", label: "run"}, {key: "p", label: "payloads"}}
		}
		return append(append(back, h...), hint{key: "y", label: "copy ref"}, hint{key: ":", label: "palette"})
	}
	if fw.focus == focusMain {
		switch fw.tab {
		case mtSimulate:
			return []hint{{key: "enter", label: "next event"}, {key: "backspace", label: "undo event"}, {key: "E", label: "object payload", write: true}, {key: "x", label: "restart"}, {key: "[ ]", label: "tabs"}, {key: "esc", label: "back"}}
		case mtAnalysis:
			return []hint{{key: "j/k", label: "select"}, {key: "enter", label: "go to it"}, {key: "[ ]", label: "tabs"}, {key: "esc", label: "back"}}
		case mtSource:
			return []hint{{key: "j/k", label: "scroll"}, {key: "E", label: "$EDITOR", write: true}, {key: "[ ]", label: "tabs"}, {key: "esc", label: "back"}}
		}
		if m.fwList() == fTransitions {
			return []hint{{key: "j/k", label: "state"}, {key: "c", label: "edit guard", write: true}, {key: "e", label: "effects", write: true}, {key: "d", label: "delete transition", write: true}, {key: "o", label: "in Domain"}, {key: g2(m.g, "←→", "left/right"), label: "scroll"}, {key: "[ ]", label: "tabs"}, {key: "esc", label: "back"}}
		}
		return []hint{{key: "j/k", label: "state"}, {key: "a", label: "add from state", write: true}, {key: "x", label: "simulate"}, {key: "I/T", label: "initial/terminal", write: true}, {key: "r", label: "rename", write: true}, {key: "d", label: "delete state", write: true}, {key: "o", label: "in Domain"}, {key: g2(m.g, "←→", "left/right"), label: "scroll"}, {key: "[ ]", label: "tabs"}, {key: "esc", label: "back"}}
	}
	var h []hint
	switch fw.focus {
	case fStates:
		h = []hint{{key: "n", label: "new state", write: true}, {key: "a", label: "add transition", write: true}, {key: "x", label: "simulate"}, {key: "I/T", label: "initial/terminal", write: true}, {key: "r", label: "rename", write: true}, {key: "d", label: "delete", write: true}, {key: "enter", label: "diagram"}, {key: "o", label: "in Domain"}}
	case fTransitions:
		h = []hint{{key: "n", label: "new transition", write: true}, {key: "c", label: "edit guard", write: true}, {key: "e", label: "effects", write: true}, {key: "d", label: "delete", write: true}, {key: "enter", label: "diagram"}, {key: "o", label: "in Domain"}}
	case fFlows:
		h = []hint{{key: "enter", label: "steps"}, {key: "n", label: "add step", write: true}, {key: "d", label: "delete flow", write: true}}
	default:
		h = []hint{{key: "n", label: "new state", write: true}, {key: "d", label: "delete machine", write: true}, {key: "enter", label: "diagram"}, {key: "o", label: "in Domain"}}
	}
	return append(append(back, h...), hint{key: "[ ]", label: "tabs"}, hint{key: "y", label: "copy ref"}, hint{key: ":", label: "palette"})
}

// g2 is a hint key in Unicode or its ASCII spelling.
func g2(g glyphs, uni, ascii string) string {
	if g.ascii {
		return ascii
	}
	return uni
}

// flowsHelp is the help overlay's Flows section.
func (m *Model) flowsHelp() []string {
	st := m.st
	rows := [][2]string{
		{"1-4", "Machines, States, Transitions, Flows; enter, l or tab the main pane, [ ] its tabs"},
		{"n", "new state ([1], [2]) or transition ([3]); in a flow, a new step"},
		{"a", "add a transition from the focused state (From → To on Event if guard)"},
		{"c", "edit the focused transition's guard ([3]), type-checked as you type"},
		{"e", "edit the focused transition's effects ([3]): field = expression rows, each checked; filling the add row adds another"},
		{"x", "simulate from the focused state: pick events, see the guards (writes nothing); on a flow, run it end to end"},
		{"p", "on a flow: its run's payloads (each instance's object, each step's event), then run it"},
		{"I / T", "mark the focused state initial / terminal"},
		{"r", "rename the focused state (transitions follow), or a flow's step"},
		{"d", "delete what is focused (in Diagram and Table, the highlighted state), after a confirm"},
		{"e / F / r", "in a flow's steps (enter on [4]): edit the step or failure under the cursor (enter too) / add a failure to it / rename it"},
		{"enter / l", "drill in: the main pane (a flow's steps); esc, h or left come out"},
		{"o", "open the machine, state or transition in Domain (esc comes back)"},
		{"E", "Source tab: the object's file in $EDITOR"},
	}
	out := []string{" " + st.bold.Render("Flows") + st.muted.Render("  (g f, or f on an object in Domain)")}
	for _, r := range rows {
		out = append(out, "   "+st.key.Render(fit(r[0], 11, ""))+st.text.Render(m.g.text(r[1])))
	}
	return append(out, "")
}
