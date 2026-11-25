//go:build !js

package tui

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// View renders the frame. It does not change the model: the layout
// bookkeeping (panel rectangles, scroll offsets) happens in Update.
func (m *Model) View() tea.View {
	v := tea.NewView(m.Render())
	v.AltScreen = true
	if m.o.Mouse {
		v.MouseMode = tea.MouseModeCellMotion
	}
	v.WindowTitle = "DomainForge"
	if m.o.Theme != "" && m.o.Theme != ThemeAuto && !m.st.r.mono && m.st.r.ground != nil {
		// A theme chosen explicitly paints its own ground.
		v.BackgroundColor = m.st.r.ground
	}
	return v
}

// Render draws the whole frame: exactly h lines of exactly w cells. It
// draws a copy, so it never changes the model.
func (m *Model) Render() string {
	if m.w <= 0 || m.h <= 0 {
		return ""
	}
	c := *m
	if m.pal != nil {
		p := *m.pal // the layout pass writes its cursor and scroll
		c.pal = &p
	}
	return strings.Join(c.frame(), "\n")
}

const logHeight = 4

func (m *Model) frame() []string {
	w, h := m.w, m.h
	m.hits, m.tabSpans, m.wsSpans, m.countsX = nil, nil, nil, 0
	m.rects = [5]rect{}
	if m.tooSmall() {
		return m.enlarge(w, h)
	}
	lines := []string{m.header(w), m.wsTabs(w)}
	m.frameHits()
	logH := 0
	if m.logShown() && !m.single() {
		logH = logHeight
	}
	bodyH := h - 3 - logH
	y := 2
	if m.banner {
		msg := " " + m.g.warn + " Changed on disk " + m.g.dot + " R reloads"
		if m.form != nil {
			msg = " " + m.g.warn + " Changed on disk " + m.g.dot + " ctrl+l reloads (drops the form) " + m.g.dot + " or keep editing"
		}
		lines = append(lines, fit(m.st.warning.Render(msg), w, m.g.ellipsis))
		bodyH--
		y++
	}
	lines = append(lines, m.body(w, bodyH, y)...)
	if logH > 0 {
		lines = append(lines, m.logBox(w, logH)...)
	}
	lines = append(lines, m.footer(w))
	lines = m.overlays(lines, w, h)
	if len(lines) > h {
		lines = lines[:h]
	}
	return lines
}

// Below the minimum size the frame cannot be drawn without breaking:
// the screen asks for more room instead.
const minW, minH = 40, 10

func (m *Model) tooSmall() bool { return m.w < minW || m.h < minH }

// enlarge is the too-small screen: the request, centered.
func (m *Model) enlarge(w, h int) []string {
	lines := blank(w, h)
	msg := []string{"Enlarge the terminal", fmt.Sprintf("(%d%s%d minimum)", minW, m.g.times, minH)}
	if w >= 38 {
		msg = []string{fmt.Sprintf("Enlarge the terminal (%d%s%d minimum)", minW, m.g.times, minH)}
	}
	top := max((h-len(msg))/2, 0)
	for i, l := range msg {
		if top+i >= h {
			break
		}
		l = fit(l, w, m.g.ellipsis)
		left := max((w-width(strings.TrimRight(l, " ")))/2, 0)
		lines[top+i] = fit(pad(left)+m.st.warning.Render(strings.TrimRight(l, " ")), w, "")
	}
	return lines
}

// header: DomainForge · project · branch ●, then ⚠ N ✖ M at the right.
func (m *Model) header(w int) string {
	st, g := m.st, m.g
	sep := st.muted.Render(" " + g.dot + " ")
	left := " " + st.bold.Render("DomainForge")
	switch m.snap.state {
	case stateReady:
		if p := m.snap.doc.Project; p != nil && deref(p.Name) != "" {
			left += sep + st.text.Render(oneLine(deref(p.Name)))
		}
		if m.readOnly() {
			left += " " + st.warning.Render("archived "+g.dot+" read-only")
		}
	case stateNoProject:
		left += sep + st.muted.Render("no project")
	case stateError:
		left += sep + st.er.Render(g.errG+" project does not load")
	}
	if m.gitOK && m.git.Branch != "" {
		left += sep + st.muted.Render(oneLine(m.git.Branch))
		if m.git.Dirty {
			left += " " + st.warning.Render(g.dirty)
		}
	}
	if m.working() {
		left += "  " + st.accent.Render(g.spinner[m.spinFrame%len(g.spinner)])
	}
	if m.quitting {
		left += "  " + st.warning.Render("finishing write"+g.ellipsis)
	} else if len(m.keybuf) > 0 {
		left += "  " + st.muted.Render("busy")
	}
	warn := st.muted.Render(g.warn + " " + strconv.Itoa(m.snap.warnings))
	if m.snap.warnings > 0 {
		warn = st.warning.Render(g.warn + " " + strconv.Itoa(m.snap.warnings))
	}
	errs := st.muted.Render(g.errG + " " + strconv.Itoa(m.snap.errors))
	if m.snap.errors > 0 {
		errs = st.er.Render(g.errG + " " + strconv.Itoa(m.snap.errors))
	}
	right := warn + "  " + errs + " "
	if width(left)+width(right) < w {
		m.countsX = w - width(right)
	}
	if m.ws == wsSchema {
		if chip := m.schemaChip(); chip != "" {
			right = chip + "  " + right
		}
	}
	return spread(left, right, w, g.ellipsis)
}

// wsTabs is the workspace tab row.
func (m *Model) wsTabs(w int) string {
	parts := []string{" "}
	var labels []string
	for i, n := range workspaceNames {
		if m.single() && w < 64 {
			n = n[:min(4, len(n))]
		}
		label := " " + n + " "
		labels = append(labels, label)
		if i == m.ws {
			parts = append(parts, m.st.activeTab.Render(label))
		} else {
			parts = append(parts, m.st.muted.Render(label))
		}
	}
	for _, sp := range spans(2, labels, 1) {
		if sp[1] <= w {
			m.wsSpans = append(m.wsSpans, sp)
		}
	}
	return fit(strings.Join(parts, " "), w, m.g.ellipsis)
}

func (m *Model) body(w, h, y int) []string {
	switch m.ws {
	case wsDomain:
		return m.domainBody(w, h, y)
	case wsProjects:
		return m.projectsBody(w, h, y)
	case wsSchema:
		return m.schemaBody(w, h, y)
	case wsGenerate:
		return m.generateBody(w, h, y)
	case wsFlows:
		return m.flowsBody(w, h, y)
	case wsRules:
		return m.rulesBody(w, h, y)
	}
	return m.placeholder(w, h)
}

// leftWidth is the left panel stack's width.
func (m *Model) leftWidth(w int) int {
	switch m.screen {
	case screenHalf:
		return w / 2
	}
	if w >= 120 {
		return min(max(w*35/100, 28), 48)
	}
	return 28
}

func (m *Model) domainBody(w, h, y int) []string {
	if m.snap.state != stateReady {
		return m.stateBody(w, h)
	}
	m.rects = [5]rect{}
	defer m.domainHits()
	full := m.single() || m.screen == screenFull
	if full {
		if m.focus == focusMain {
			m.rects[focusMain] = rect{0, y, w, h}
			return m.mainPane(w, h)
		}
		m.rects[m.focus] = rect{0, y, w, h}
		return m.listPanel(m.focus, w, h)
	}
	lw := m.leftWidth(w)
	left := m.leftStack(lw, h, y)
	m.rects[focusMain] = rect{lw, y, w - lw, h}
	return hjoin(left, m.mainPane(w-lw, h))
}

// leftStack stacks the four list panels; the focused one gets the room
// left over, and the others shrink to a title and one row first.
func (m *Model) leftStack(w, h, y int) []string {
	want := make([]int, 4)
	for p := range want {
		want[p] = max(len(m.rows(p, w-2)), 1) + 2
	}
	grow := m.focus
	if grow == focusMain {
		grow = m.lastList
	}
	hs := stackHeights(want, grow, h)
	var out []string
	for p := range hs {
		m.rects[p] = rect{0, y + len(out), w, hs[p]}
		out = append(out, m.listPanel(p, w, hs[p])...)
	}
	return out[:min(len(out), h)]
}

// stackHeights shares h rows among stacked panels that want hs rows each:
// the panel grow gets the room left over, and the others shrink to a title
// and one row first.
func stackHeights(hs []int, grow, h int) []int {
	hs = slices.Clone(hs)
	sum := 0
	for _, x := range hs {
		sum += x
	}
	for sum > h {
		big := -1
		for p := range hs {
			if p != grow && hs[p] > 3 && (big < 0 || hs[p] > hs[big]) {
				big = p
			}
		}
		if big < 0 {
			if hs[grow] > 3 {
				big = grow
			} else {
				for p := range hs {
					if hs[p] > 2 && (big < 0 || hs[p] > hs[big]) {
						big = p
					}
				}
				if big < 0 {
					break
				}
			}
		}
		hs[big]--
		sum--
	}
	hs[grow] += h - sum
	return hs
}

var panelTitles = [4]string{"Contexts", "Objects", "Language", "Requirements"}

// listPanel draws one numbered list panel.
func (m *Model) listPanel(p, w, h int) []string {
	st, g := m.st, m.g
	ls := &m.lists[p]
	title := "[" + strconv.Itoa(p+1) + "] " + panelTitles[p]
	if p == pObjects {
		if c := m.selContext(); c != nil {
			title += " " + g.dot + " " + c.Name
		}
	}
	if m.loading {
		title = g.spinner[m.spinFrame%len(g.spinner)] + " " + title
	}
	if ls.filter != "" || (m.filtering && m.focus == p) {
		title += " /" + ls.filter
		if m.filtering && m.focus == p {
			title += "_"
		}
	}
	rows := m.rows(p, w-2)
	right := "0"
	if n := len(m.names(p)); n > 0 {
		right = strconv.Itoa(ls.cursor+1) + "/" + strconv.Itoa(n)
	}
	vh := h - 2
	if ls.cursor < ls.offset {
		ls.offset = ls.cursor
	}
	if vh > 0 && ls.cursor >= ls.offset+vh {
		ls.offset = ls.cursor - vh + 1
	}
	if len(m.names(p)) > 0 {
		rows = rows[min(ls.offset, len(rows)):]
	}
	return panel{title: " " + title + " ", right: right, lines: rows, focused: m.focus == p}.render(st, g, w, h)
}

// on is s with the cursor row's background (reverse in mono).
func (st styles) on(s lipgloss.Style, cur bool) lipgloss.Style {
	if !cur {
		return s
	}
	if st.r.mono {
		return s.Reverse(true)
	}
	return s.Background(st.r.cursor)
}

// row lays out one list row: left part, right part, cursor background.
func (m *Model) row(left, right string, w int, cur bool) string {
	rw := width(right)
	lw := w - rw - 1
	if rw == 0 {
		lw = w
	}
	if width(left) > lw {
		left = fitStyled(left, lw, m.g.ellipsis)
	}
	gap := w - width(left) - rw
	return left + m.st.on(lipgloss.NewStyle(), cur).Render(pad(gap)) + right
}

// fitStyled truncates a styled string without padding.
func fitStyled(s string, w int, ell string) string {
	if width(s) <= w {
		return s
	}
	return strings.TrimRight(fit(s, w, ell), " ")
}

func (m *Model) rows(p, w int) []string {
	st, g := m.st, m.g
	ls := m.lists[p]
	focused := m.focus == p
	names := m.names(p)
	if len(names) == 0 {
		msg := ""
		switch {
		case ls.filter != "":
			msg = "No match for /" + ls.filter + " " + g.dash + " esc clears."
		case p == pContexts:
			msg = "No contexts yet " + g.dash + " press n to add one."
		case p == pObjects && m.selContext() == nil:
			msg = "Add a context first."
		case p == pObjects:
			msg = "No objects yet " + g.dash + " press n to add one."
		case p == pTerms:
			msg = "No terms yet " + g.dash + " press n to add one."
		case p == pReqs:
			msg = "No requirements yet " + g.dash + " press n to add one."
		}
		var out []string
		for _, l := range wrap(msg, w-2) {
			out = append(out, " "+st.muted.Render(l))
		}
		if p == pTerms {
			out = append(out, m.importedTerms(w, ls.filter)...)
		}
		return out
	}
	rc := rowCtx{m: m, cursor: ls.cursor, focused: focused}
	switch p {
	case pContexts:
		return rc.contexts(w)
	case pObjects:
		return rc.objects(w)
	case pTerms:
		// The loaded imports' terms follow the local rows, never rows
		// themselves (clicks and the cursor stop at the local ones).
		return append(rc.terms(w), m.importedTerms(w, ls.filter)...)
	}
	return rc.reqs(w)
}

// rowCtx draws one list's rows: the cursor mark, and the cursor row's
// background when the list has focus.
type rowCtx struct {
	m       *Model
	cursor  int
	focused bool
}

func (rc rowCtx) mark(i int) (string, bool) {
	st, g := rc.m.st, rc.m.g
	cur := rc.focused && i == rc.cursor
	if i == rc.cursor {
		return st.on(st.accent, cur).Render(fit(g.cursor, 2, "")), cur
	}
	return st.on(st.text, cur).Render("  "), cur
}

func (rc rowCtx) name(s string, i int, cur bool) string {
	st := rc.m.st
	if i == rc.cursor {
		return st.on(st.bold, cur).Render(oneLine(s))
	}
	return st.on(st.text, cur).Render(oneLine(s))
}

func (rc rowCtx) contexts(w int) []string {
	st := rc.m.st
	var out []string
	for i, c := range rc.m.contextList() {
		mk, cur := rc.mark(i)
		out = append(out, rc.m.row(mk+rc.name(c.Name, i, cur), st.on(st.muted, cur).Render(strconv.Itoa(len(c.Objects))+" "), w, cur))
	}
	return out
}

func (rc rowCtx) objects(w int) []string {
	st, g := rc.m.st, rc.m.g
	var out []string
	for i, o := range rc.m.objectList() {
		mk, cur := rc.mark(i)
		gl, code := g.kind(deref(o.Kind))
		gs := st.text
		switch deref(o.Kind) {
		case model.KindAggregate:
			gs = st.accent
		case model.KindEvent:
			gs = st.warning
		case model.KindService:
			gs = st.muted
		}
		mapped := pad(width(g.mapped))
		if deref(o.Schema) != "" {
			mapped = g.mapped
		}
		right := st.on(st.success, cur).Render(mapped) + st.on(st.muted, cur).Render(fmt.Sprintf(" %3s ", code))
		out = append(out, rc.m.row(mk+st.on(gs, cur).Render(gl)+st.on(st.text, cur).Render(" ")+rc.name(o.Name, i, cur), right, w, cur))
	}
	return out
}

func (rc rowCtx) terms(w int) []string {
	st, g := rc.m.st, rc.m.g
	var out []string
	for i, t := range rc.m.termList() {
		mk, cur := rc.mark(i)
		right := ""
		if ts, ok := rc.m.snap.terms[t.Name]; ok {
			if len(ts.ForbiddenUses) > 0 {
				right = st.on(st.warning, cur).Render(g.warn + " forbidden synonym ")
			} else {
				right = st.on(st.muted, cur).Render(fmt.Sprintf("used %d%s ", len(ts.UsedBy), times(g)))
			}
		}
		out = append(out, rc.m.row(mk+rc.name(t.Name, i, cur), right, w, cur))
	}
	return out
}

func (rc rowCtx) reqs(w int) []string {
	st := rc.m.st
	var out []string
	for i, q := range rc.m.reqList() {
		mk, cur := rc.mark(i)
		right := rc.m.statusGlyph(deref(q.Status), cur) + st.on(st.text, cur).Render(" ")
		id := q.ID + " "
		if ext := oneLine(deref(q.ExternalID)); ext != "" {
			id += fit(ext, min(width(ext), 12), rc.m.g.ellipsis) + " " // the title keeps its room
		}
		out = append(out, rc.m.row(mk+st.on(st.muted, cur).Render(id)+rc.name(deref(q.Title), i, cur), right, w, cur))
	}
	return out
}

func times(g glyphs) string { return g.times }

// statusGlyph is a requirement status's glyph: done ✓, accepted ~,
// draft ·, dropped −.
func (m *Model) statusGlyph(status string, cur bool) string {
	st, g := m.st, m.g
	switch status {
	case "done":
		return st.on(st.success, cur).Render(g.check)
	case "accepted":
		return st.on(st.warning, cur).Render(g.extension)
	case "dropped":
		return st.on(st.muted, cur).Render(g.dropped)
	}
	return st.on(st.muted, cur).Render(g.draft)
}

// stateBody is the Domain body before the project is ready: loading, no
// project, or a project that does not load.
func (m *Model) stateBody(w, h int) []string {
	st, g := m.st, m.g
	var lines []string
	switch m.snap.state {
	case stateLoading:
		lines = []string{" " + st.muted.Render("Loading the project"+g.ellipsis)}
	case stateNoProject:
		lines = []string{" " + st.text.Render("No project here "+g.dash+" go to Projects (g p) and press n to create one.")}
	case stateError:
		lines = []string{" " + st.er.Render(g.errG+" The project does not load:"), ""}
		for _, p := range m.snap.problems {
			loc := p.Location
			msg := p.Message
			if loc != "" && !strings.HasPrefix(msg, strings.SplitN(loc, ":", 2)[0]) {
				msg = loc + ": " + msg
			} else if loc != "" {
				msg = loc + " " + strings.TrimPrefix(msg, strings.SplitN(loc, ":", 2)[0]+":")
			}
			for _, l := range wrap(msg, w-6) {
				lines = append(lines, "   "+st.text.Render(l))
			}
			if p.Hint != "" {
				lines = append(lines, "   "+st.muted.Render("fix: "+p.Hint))
			}
		}
		lines = append(lines, "", " "+st.muted.Render("Press E to open it in $EDITOR. The TUI reloads when the file changes."))
	}
	return panel{title: " Domain ", lines: lines, focused: true}.render(st, g, w, h)
}

// placeholder is the body of a workspace this slice does not build.
func (m *Model) placeholder(w, h int) []string {
	st, g := m.st, m.g
	name := workspaceNames[m.ws]
	var lines []string
	lines = append(lines, "", " "+st.muted.Render("{ } or g + letter switches workspace; g d returns to Domain."))
	return panel{title: " " + name + " ", lines: lines, focused: true}.render(st, g, w, h)
}

// mainPane draws the detail of the selected item.
func (m *Model) mainPane(w, h int) []string {
	st, g := m.st, m.g
	iw, ih := w-2, h-2
	focused := m.focus == focusMain
	if m.form != nil && !m.form.row {
		var lines []string
		for _, l := range m.form.renderIn(st, g, iw-2, ih) {
			lines = append(lines, " "+l)
		}
		return panel{lines: lines, focused: true}.render(st, g, w, h)
	}
	kind := m.selKind()
	if kind == "" {
		return panel{lines: []string{" " + st.muted.Render("Nothing selected.")}, focused: focused}.render(st, g, w, h)
	}
	head, tabs := m.mainHeader(kind, iw)
	strip := m.strip(kind, iw)
	avail := ih - 3 - len(strip)
	if len(strip) > 0 {
		avail--
	}
	content := m.tabContent(kind, iw, avail)
	lines := []string{head, tabs, st.border.Render(strings.Repeat(g.h, iw))}
	if len(content) > avail {
		content = content[:max(avail, 0)]
	}
	lines = append(lines, content...)
	if len(strip) > 0 {
		for len(lines) < ih-len(strip)-1 {
			lines = append(lines, "")
		}
		lines = append(lines, st.border.Render(strings.Repeat(g.h, iw)))
		lines = append(lines, strip...)
	}
	return panel{lines: lines, focused: focused}.render(st, g, w, h)
}

// mainHeader is the main pane's first two rows: the item (name, kind,
// mapping), then its tabs: full labels from 120 columns, short ones below,
// cut to the run around the active tab (tabWindow) when even those do not fit.
func (m *Model) mainHeader(kind string, iw int) (string, string) {
	st, g := m.st, m.g
	var left, compact string
	switch kind {
	case kindObject:
		_, o := m.selObject()
		gl, code := g.kind(deref(o.Kind))
		left = st.bold.Render(oneLine(o.Name)) + "  " + st.accent.Render(gl+" "+kindLabel(deref(o.Kind)))
		compact = st.bold.Render(oneLine(o.Name)) + "  " + st.accent.Render(gl+" "+code)
		if s := deref(o.Schema); s != "" {
			left += "  " + st.success.Render(g.mapped+" "+oneLine(s))
			compact += "  " + st.success.Render(g.mapped+" "+oneLine(s))
		}
	case kindContext:
		c := m.selContext()
		left = st.bold.Render(oneLine(c.Name)) + "  " + st.muted.Render("bounded context "+g.dot+" "+strconv.Itoa(len(c.Objects))+" objects")
	case kindTerm:
		left = st.bold.Render(oneLine(m.selTerm().Name)) + "  " + st.muted.Render("term")
	case kindReq:
		q := m.selReq()
		left = st.muted.Render(q.ID) + " " + st.bold.Render(oneLine(deref(q.Title))) + "  " + m.statusGlyph(deref(q.Status), false) + " " + st.muted.Render(oneLine(deref(q.Status)))
	}
	if d, ok := m.details[m.selKey()]; !ok && m.pending[m.selKey()] && d.object == nil {
		left += "  " + st.accent.Render(g.spinner[m.spinFrame%len(g.spinner)])
	}
	if compact != "" && width(left)+2 > iw {
		left = compact
	}
	render := func(short bool) []string {
		var tabs []string
		for i, t := range tabsFor[kind] {
			if s, ok := shortTabs[t]; ok && short {
				t = s
			}
			if i == m.curTab() {
				tabs = append(tabs, st.activeTab.Render(" "+t+" "))
			} else {
				tabs = append(tabs, st.muted.Render(" "+t+" "))
			}
		}
		return tabs
	}
	tabs := render(m.w < 120)
	row := strings.Join(tabs, " ")
	m.tabSpans = spans(0, tabs, 1)
	if width(row)+2 > iw {
		// Short labels, side by side: each already has a space either side.
		tabs = render(true)
		row = strings.Join(tabs, "")
		m.tabSpans = spans(0, tabs, 0)
	}
	if width(row)+2 > iw {
		// Overflow tabs collapse to the run around the active one that
		// fits, an ellipsis for each side cut.
		row, m.tabSpans = tabWindow(tabs, m.curTab(), iw-2, st.muted.Render(g.ellipsis))
	}
	return " " + fitStyled(left, iw-1, g.ellipsis), " " + row
}

// strip is the bottom strip: the element's guardrail warnings with their
// quick fix, and the last command's problems.
func (m *Model) strip(kind string, iw int) []string {
	st, g := m.st, m.g
	var ps []contract.Problem
	seen := map[string]bool{}
	add := func(list []contract.Problem) {
		for _, p := range list {
			if k := p.Code + "\x00" + p.Message; !seen[k] {
				seen[k] = true
				ps = append(ps, p)
			}
		}
	}
	add(m.focusedBehaviourProblems()) // the row under the cursor first
	add(m.opProbs)
	if d, ok := m.details[m.selKey()]; ok {
		add(d.problems)
		add(d.err)
	}
	// line keeps the fix visible: the message is cut first.
	line := func(s lipgloss.Style, msg, fix string) string {
		room := iw - 1
		if fix != "" {
			fix = "   " + fix
			if width(fix) > iw/2 {
				fix = fitStyled(fix, iw/2, g.ellipsis)
			}
			room -= width(fix)
		}
		return fitStyled(" "+fitStyled(s.Render(oneLine(msg)), room, g.ellipsis)+st.muted.Render(oneLine(fix)), iw, g.ellipsis)
	}
	var out []string
	if f := m.selField(); m.inFields() && f != nil && !deref(f.Identity) {
		if _, o := m.selObject(); deref(o.Schema) != "" && deref(f.Schema) == "" && !deref(f.Custom) {
			// Unmapped fields are fine, never problems; the hint says how to
			// say so on purpose.
			out = append(out, line(st.warning, g.warn+" "+f.Name+" has no schema.org property", "press . to mark as custom"))
		}
	}
	for _, p := range ps {
		if p.Severity == contract.SeverityInfo && kind == kindObject {
			continue
		}
		gl, s := g.warn, st.warning
		if p.Severity == contract.SeverityError {
			gl, s = g.errG, st.er
		} else if p.Severity == contract.SeverityInfo {
			gl, s = "i", st.muted
		}
		out = append(out, line(s, gl+" "+p.Message, m.quickFix(p)))
		if len(out) == 3 {
			if extra := len(ps) - 3; extra > 0 {
				out[2] = fitStyled(out[2], iw-12, g.ellipsis) + st.muted.Render(fmt.Sprintf("  +%d (! all)", extra))
			}
			break
		}
	}
	return out
}

// quickFix names the key or command that fixes a problem.
func (m *Model) quickFix(p contract.Problem) string {
	switch p.Code {
	case model.CodeMissingTerm:
		return "press 3, then n, to add the term"
	case model.CodeForbiddenSynonym:
		return "press r to rename it"
	case model.CodeEntityWithoutAggregate:
		return "press e to set its aggregate"
	}
	return p.Hint
}

func (m *Model) tabContent(kind string, iw, ih int) []string {
	var lines []string
	text := true
	switch kind + "/" + m.curTabName() {
	case "object/Fields":
		return m.fieldsTab(iw, ih)
	case "object/Overview":
		lines = m.objectOverview(iw)
	case "object/Relations":
		lines = m.objectRelations()
	case "object/Lifecycle":
		return m.lifecycleTab(iw, ih)
	case "object/Rules":
		return m.rulesTab(iw, ih)
	case "object/Trace":
		return m.objectTrace(iw, ih)
	case "object/Source":
		lines = m.source()
	case "context/Overview":
		lines = m.contextOverview(iw)
	case "context/Context map":
		lines = m.contextMap(iw)
	case "term/Definition":
		lines = m.termDefinition(iw)
	case "term/Usage":
		lines = m.termUsage()
	case "req/Body":
		lines = m.reqBody(iw)
	case "req/Links":
		lines = m.reqLinks()
	case "req/Coverage":
		lines = m.reqCoverage()
	case "context/Sources", "object/Sources", "term/Sources", "req/Sources":
		what := map[string]string{kindContext: "the context, its flows and steps", kindObject: "the object, its fields, machines, transitions and rules",
			kindTerm: "the term", kindReq: "the requirement"}[kind]
		return m.sourcesLines(m.domainSources(), m.inSources(), what, iw, ih)
	default:
		text = false
	}
	if text {
		m.scroll = min(m.scroll, max(len(lines)-max(ih, 0), 0))
		lines = lines[m.scroll:]
	}
	return lines
}

// kv is a labelled line of an overview.
func (m *Model) kv(label, val string) string {
	return " " + m.st.muted.Render(fit(label, 13, "")) + val
}

func (m *Model) detailFor() detail { return m.details[m.selKey()] }

// tabWindow is the widest run of tabs around cur that fits w cells, with
// ell where tabs are left out, and the spans of those shown (zero for the
// others, so the mouse only hits what is drawn).
func tabWindow(tabs []string, cur, w int, ell string) (string, [][2]int) {
	from, to := cur, cur+1
	fits := func(a, b int) bool {
		n := 0
		for _, t := range tabs[a:b] {
			n += width(t)
		}
		if a > 0 {
			n += width(ell)
		}
		if b < len(tabs) {
			n += width(ell)
		}
		return n <= w
	}
	for grew := true; grew; {
		grew = false
		if to < len(tabs) && fits(from, to+1) {
			to, grew = to+1, true
		}
		if from > 0 && fits(from-1, to) {
			from, grew = from-1, true
		}
	}
	sp := make([][2]int, len(tabs))
	row, x := "", 0
	if from > 0 {
		row, x = ell, width(ell)
	}
	for i := from; i < to; i++ {
		sp[i] = [2]int{x, x + width(tabs[i])}
		row += tabs[i]
		x += width(tabs[i])
	}
	if to < len(tabs) {
		row += ell
	}
	return row, sp
}
