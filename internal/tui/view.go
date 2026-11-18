//go:build !js

package tui

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"charm.land/bubbles/v2/key"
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
	return strings.Join(c.frame(), "\n")
}

const logHeight = 4

func (m *Model) frame() []string {
	w, h := m.w, m.h
	if w < 30 || h < 8 {
		lines := blank(w, h)
		lines[0] = fit(m.st.warning.Render(m.g.text(m.g.warn+" The terminal is too small: DomainForge needs 80×24")), w, m.g.ellipsis)
		return lines
	}
	lines := []string{m.header(w), m.wsTabs(w)}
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
	return spread(left, warn+"  "+errs+" ", w, g.ellipsis)
}

// wsTabs is the workspace tab row.
func (m *Model) wsTabs(w int) string {
	parts := []string{" "}
	for i, n := range workspaceNames {
		if m.single() && w < 64 {
			n = n[:min(4, len(n))]
		}
		label := " " + n + " "
		if i == m.ws {
			parts = append(parts, m.st.activeTab.Render(label))
		} else {
			parts = append(parts, m.st.muted.Render(label))
		}
	}
	return fit(strings.Join(parts, " "), w, m.g.ellipsis)
}

func (m *Model) body(w, h, y int) []string {
	switch m.ws {
	case wsDomain:
		return m.domainBody(w, h, y)
	case wsProjects:
		return m.projectsBody(w, h)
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
	var hs [4]int
	sum := 0
	for p := range hs {
		hs[p] = max(len(m.rows(p, w-2)), 1) + 2
		sum += hs[p]
	}
	grow := m.focus
	if grow == focusMain {
		grow = m.lastList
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
	var out []string
	for p := range hs {
		m.rects[p] = rect{0, y + len(out), w, hs[p]}
		out = append(out, m.listPanel(p, w, hs[p])...)
	}
	return out[:min(len(out), h)]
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
		return out
	}
	rc := rowCtx{m: m, cursor: ls.cursor, focused: focused}
	switch p {
	case pContexts:
		return rc.contexts(w)
	case pObjects:
		return rc.objects(w)
	case pTerms:
		return rc.terms(w)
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
		out = append(out, rc.m.row(mk+st.on(st.muted, cur).Render(q.ID+" ")+rc.name(deref(q.Title), i, cur), right, w, cur))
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

func (m *Model) projectsBody(w, h int) []string {
	st, g := m.st, m.g
	var lines []string
	if m.snap.state == stateNoProject {
		if m.form != nil {
			for _, l := range m.form.render(st, g, w-4) {
				lines = append(lines, " "+l)
			}
		} else {
			lines = []string{
				" " + st.bold.Render("No project here "+g.dash+" press n to create one."),
				"",
				" " + st.muted.Render("Or on the command line: domainforge init <name>, or open another directory with --project <dir>."),
			}
		}
		return panel{title: " [1] Projects ", lines: lines, focused: true}.render(st, g, w, h)
	}
	lines = []string{
		" " + st.muted.Render("CLI and MCP only in v1: domainforge init <name> creates a project,"),
		" " + st.muted.Render("and --project <dir> opens another one."),
	}
	if m.snap.state == stateReady && m.snap.doc.Project != nil {
		d := m.snap.doc
		objs := 0
		for _, c := range d.Contexts {
			objs += len(c.Objects)
		}
		lines = append([]string{
			" " + st.bold.Render(oneLine(deref(d.Project.Name))) + st.muted.Render("  "+oneLine(deref(d.Project.Namespace))),
			" " + st.muted.Render(fmt.Sprintf("%d contexts %s %d objects %s %d terms %s %d requirements %s schema.org %s",
				len(d.Contexts), g.dot, objs, g.dot, len(d.Glossary), g.dot, len(d.Requirements), g.dot, deref(d.Project.SchemaorgVersion))),
			" " + st.muted.Render(m.o.Dir),
			"",
		}, lines...)
	}
	return panel{title: " Projects ", lines: lines, focused: true}.render(st, g, w, h)
}

// placeholder is the body of a workspace this slice does not build.
func (m *Model) placeholder(w, h int) []string {
	st, g := m.st, m.g
	name := workspaceNames[m.ws]
	var lines []string
	switch m.ws {
	case wsSchema:
		lines = []string{" " + st.bold.Render("The Schema workspace arrives in the next slice.")}
		if m.schemaFor != "" {
			lines = append(lines, "", " "+st.muted.Render("for: ")+st.text.Render(m.schemaFor), "",
				" "+st.muted.Render("Meanwhile, on the command line:"),
				" "+st.text.Render("  domainforge schema suggest "+m.schemaFor),
				" "+st.text.Render("  domainforge schema search <query> --for "+m.schemaFor))
		} else {
			lines = append(lines, "", " "+st.muted.Render("Meanwhile: domainforge schema search <query>, schema map, schema suggest."))
		}
	case wsGenerate:
		lines = []string{" " + st.bold.Render("The Generate workspace arrives in a later slice."), "",
			" " + st.muted.Render("Meanwhile: domainforge gen all --dry-run, gen diff, gen trace.")}
	case wsFlows:
		lines = []string{" " + st.bold.Render("CLI and MCP only in v1: domainforge machine "+g.ellipsis+" and domainforge flow "+g.ellipsis), "",
			" " + st.muted.Render("Machines: domainforge machine list, machine show, machine analyze, machine simulate."),
			" " + st.muted.Render("Flows: domainforge flow list, flow show, flow step add."),
			" " + st.muted.Render("An object's lifecycle is shown read-only in Domain "+g.arrow+" Lifecycle.")}
	case wsRules:
		lines = []string{" " + st.bold.Render("CLI and MCP only in v1: domainforge rule "+g.ellipsis), "",
			" " + st.muted.Render("domainforge rule list, rule show, rule add, rule test.")}
	}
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
		for _, l := range m.form.render(st, g, iw-2) {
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
// collapsed to the active tab only when even those do not fit.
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
	if width(row)+2 > iw {
		tabs = render(true)
		row = strings.Join(tabs, " ")
	}
	if width(row)+2 > iw {
		// Overflow tabs collapse: keep the active one.
		row = st.muted.Render(g.ellipsis) + tabs[m.curTab()] + st.muted.Render(g.ellipsis)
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
		lines = m.lifecycle()
	case "object/Trace":
		lines = []string{" " + m.st.muted.Render("Trace (requirements "+m.g.arrow+" object "+m.g.arrow+" spec lines) arrives with the Generate workspace."),
			" " + m.st.muted.Render("Meanwhile: domainforge gen trace gen/openapi.yaml:<line>")}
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

func (m *Model) objectOverview(iw int) []string {
	st, g := m.st, m.g
	c, o := m.selObject()
	gl, code := g.kind(deref(o.Kind))
	lines := []string{m.kv("Kind", st.accent.Render(gl+" "+kindLabel(deref(o.Kind)))+st.muted.Render(" ("+code+")"))}
	if a := deref(o.Aggregate); a != "" {
		lines = append(lines, m.kv("Aggregate", st.text.Render(oneLine(a))))
	}
	schema := st.muted.Render(g.dash + " unmapped (s finds a type)")
	if s := deref(o.Schema); s != "" {
		schema = st.success.Render(g.mapped + " " + s)
	}
	lines = append(lines, m.kv("schema.org", schema))
	if len(o.Requirements) > 0 {
		lines = append(lines, m.kv("Requirements", st.text.Render(oneLine(strings.Join(o.Requirements, ", ")))))
	}
	lines = append(lines, m.kv("Fields", st.text.Render(strconv.Itoa(len(o.Fields)))))
	if len(o.Machines) > 0 {
		var ms []string
		for _, mc := range o.Machines {
			ms = append(ms, mc.Name)
		}
		lines = append(lines, m.kv("Machines", st.text.Render(strings.Join(ms, ", "))))
	}
	if len(o.Rules) > 0 {
		var rs []string
		for _, r := range o.Rules {
			rs = append(rs, r.ID)
		}
		lines = append(lines, m.kv("Rules", st.text.Render(strings.Join(rs, ", "))))
	}
	if d := m.detailFor(); d.object != nil {
		lines = append(lines, m.kv("File", st.muted.Render(truncMiddle(d.object.File, iw-16, g.ellipsis))))
	}
	lines = append(lines, m.kv("Reference", st.link.Render(oneLine(objRef(c, o)))), "")
	desc := deref(o.Description)
	if desc == "" {
		lines = append(lines, " "+st.muted.Render("No description "+g.dash+" e edits it, E opens $EDITOR."))
	} else {
		for _, l := range wrap(desc, iw-2) {
			lines = append(lines, " "+st.text.Render(l))
		}
	}
	return lines
}

func (m *Model) objectRelations() []string {
	st, g := m.st, m.g
	d := m.detailFor()
	if d.object == nil {
		return []string{" " + st.muted.Render("Loading"+g.ellipsis)}
	}
	lines := []string{" " + st.bold.Render("Refers to")}
	if len(d.object.References) == 0 {
		lines = append(lines, "   "+st.muted.Render("nothing"))
	}
	for _, r := range d.object.References {
		lines = append(lines, "   "+st.accent.Render(g.arrow)+" "+st.link.Render(oneLine(strings.TrimPrefix(r.To, "object ")))+
			st.muted.Render("  "+r.From+" "+g.dot+" "+r.Text))
	}
	lines = append(lines, "", " "+st.bold.Render("Referred to by"))
	if len(d.object.ReferencedBy) == 0 {
		lines = append(lines, "   "+st.muted.Render("nothing"))
	}
	for _, r := range d.object.ReferencedBy {
		lines = append(lines, "   "+st.muted.Render(g.arrow)+" "+st.link.Render(oneLine(r.From))+st.muted.Render("  "+oneLine(r.Text)))
	}
	return lines
}

// lifecycle lists the object's machines read-only: initial ▸, terminal
// ◉, guarded λ.
func (m *Model) lifecycle() []string {
	st, g := m.st, m.g
	_, o := m.selObject()
	if len(o.Machines) == 0 {
		return []string{" " + st.muted.Render("No lifecycle. Add one on the command line: domainforge machine add "+m.selRef()+" lifecycle --field status")}
	}
	var lines []string
	for _, mc := range o.Machines {
		head := " " + st.bold.Render(oneLine(mc.Name))
		if f := deref(mc.Field); f != "" {
			head += st.muted.Render("  field " + f)
		}
		if d := deref(mc.Description); d != "" {
			head += st.muted.Render("  " + g.dot + " " + d)
		}
		lines = append(lines, head, " "+st.muted.Render("States"))
		for _, s := range mc.States {
			mark := "  "
			switch {
			case deref(s.Initial):
				mark = st.accent.Render(g.initial) + " "
			case deref(s.Terminal):
				mark = st.success.Render(g.terminal) + " "
			}
			line := "   " + mark + st.text.Render(oneLine(s.Name))
			if deref(s.Initial) {
				line += st.muted.Render("  initial")
			}
			if deref(s.Terminal) {
				line += st.muted.Render("  terminal")
			}
			lines = append(lines, line)
		}
		lines = append(lines, " "+st.muted.Render("Transitions"))
		for _, t := range mc.Transitions {
			line := "   " + st.text.Render(oneLine(t.From+" "+g.arrow+" "+t.To)) + st.muted.Render("  on ") + st.warning.Render(oneLine(t.Event))
			if c := deref(t.Command); c != "" {
				line += st.muted.Render("  (" + oneLine(c) + ")")
			}
			if gd := deref(t.Guard); gd != "" {
				line += "  " + st.accent.Render(g.guard) + " " + st.text.Render(oneLine(gd))
			}
			lines = append(lines, line)
		}
		lines = append(lines, "")
	}
	return append(lines, " "+st.muted.Render("Read-only here: the Flows workspace is CLI only in v1 (domainforge machine "+g.ellipsis+")."))
}

func (m *Model) source() []string {
	st, g := m.st, m.g
	d := m.detailFor()
	if d.object == nil {
		return []string{" " + st.muted.Render("Loading"+g.ellipsis)}
	}
	lines := []string{" " + st.muted.Render(oneLine(d.object.File)+"  "+g.dot+"  read-only here; E opens it in $EDITOR"), ""}
	for _, l := range strings.Split(strings.TrimRight(clean(d.object.Source), "\n"), "\n") {
		k, rest, ok := strings.Cut(l, ":")
		switch {
		case strings.HasPrefix(strings.TrimSpace(l), "#"):
			lines = append(lines, " "+st.muted.Render(l))
		case ok && !strings.ContainsAny(k, "\"'"):
			lines = append(lines, " "+st.accent.Render(k)+st.muted.Render(":")+st.text.Render(rest))
		default:
			lines = append(lines, " "+st.text.Render(l))
		}
	}
	return lines
}

func (m *Model) contextOverview(iw int) []string {
	st, g := m.st, m.g
	c := m.selContext()
	var lines []string
	desc := deref(c.Description)
	if desc == "" {
		lines = append(lines, " "+st.muted.Render("No description "+g.dash+" e edits it, E opens $EDITOR."))
	}
	for _, l := range wrap(desc, iw-2) {
		lines = append(lines, " "+st.text.Render(l))
	}
	counts := map[string]int{}
	for _, o := range c.Objects {
		counts[deref(o.Kind)]++
	}
	lines = append(lines, "", " "+st.bold.Render("Objects"))
	for _, k := range model.Kinds() {
		if counts[k] > 0 {
			gl, _ := g.kind(k)
			lines = append(lines, "   "+st.accent.Render(gl)+" "+st.text.Render(fmt.Sprintf("%d %s", counts[k], kindLabel(k))))
		}
	}
	if len(c.Objects) == 0 {
		lines = append(lines, "   "+st.muted.Render("none yet "+g.dash+" focus [2] and press n"))
	}
	lines = append(lines, "", " "+st.bold.Render("Relations"))
	if len(c.Relations) == 0 {
		lines = append(lines, "   "+st.muted.Render("none (domainforge context relate "+c.Name+" <other> --kind customer_supplier)"))
	}
	for _, r := range c.Relations {
		lines = append(lines, "   "+st.text.Render(oneLine(c.Name+" "+g.arrow+" "+r.To))+st.muted.Render("  "+oneLine(deref(r.Kind)+" "+deref(r.Role))))
	}
	return lines
}

// contextMap draws the context's relations, both ways, as ASCII boxes.
func (m *Model) contextMap(iw int) []string {
	st, g := m.st, m.g
	d := m.detailFor()
	if d.context == nil {
		return []string{" " + st.muted.Render("Loading"+g.ellipsis)}
	}
	rels := append(slices.Clone(d.context.Relations), d.context.RelatedBy...)
	if len(rels) == 0 {
		return []string{" " + st.muted.Render(d.context.Name+" relates to no other context."),
			" " + st.muted.Render("domainforge context relate "+d.context.Name+" <other> --kind customer_supplier --role upstream")}
	}
	box := func(name string) [3]string {
		in := " " + oneLine(name) + " "
		return [3]string{g.tl + strings.Repeat(g.h, width(in)) + g.tr, g.v + in + g.v, g.bl + strings.Repeat(g.h, width(in)) + g.br}
	}
	var lines []string
	for _, r := range rels {
		a, b := box(r.From), box(r.To)
		label := " " + strings.ReplaceAll(r.Kind, "_", " ") + " "
		gap := max(width(label)+6, 16)
		gap = min(gap, max(iw-width(a[0])-width(b[0])-4, 6))
		arrow := strings.Repeat(g.h, gap-1) + ">"
		switch r.Role {
		case "downstream":
			arrow = "<" + strings.Repeat(g.h, gap-1)
		case "":
			arrow = strings.Repeat(g.h, gap)
		}
		lpad := (gap - width(label)) / 2
		mid := fit(strings.Repeat(" ", max(lpad, 0))+label, gap, "")
		role := r.Role
		if role != "" {
			role = r.From + " " + role
		}
		lines = append(lines,
			" "+st.text.Render(a[0])+st.muted.Render(mid)+st.text.Render(b[0]),
			" "+st.bold.Render(a[1])+st.accent.Render(arrow)+st.bold.Render(b[1]),
			" "+st.text.Render(a[2])+st.muted.Render(fit(" "+role, gap, g.ellipsis))+st.text.Render(b[2]),
		)
		if r.Note != "" {
			lines = append(lines, "   "+st.muted.Render(oneLine(r.Note)))
		}
		lines = append(lines, "")
	}
	return lines
}

func (m *Model) termDefinition(iw int) []string {
	st, g := m.st, m.g
	t := m.selTerm()
	var lines []string
	def := deref(t.Definition)
	if def == "" {
		lines = append(lines, " "+st.muted.Render("No definition "+g.dash+" e edits it, E opens $EDITOR."))
	}
	for _, l := range wrap(def, iw-2) {
		lines = append(lines, " "+st.text.Render(l))
	}
	lines = append(lines, "")
	syn := st.muted.Render(g.dash)
	if len(t.Synonyms) > 0 {
		syn = st.text.Render(oneLine(strings.Join(t.Synonyms, ", ")))
	}
	forb := st.muted.Render(g.dash)
	if len(t.Forbidden) > 0 {
		forb = st.warning.Render(oneLine(strings.Join(t.Forbidden, ", ")))
	}
	return append(lines, m.kv("Synonyms", syn), m.kv("Forbidden", forb))
}

func (m *Model) termUsage() []string {
	st, g := m.st, m.g
	ts, ok := m.snap.terms[m.selTerm().Name]
	if !ok {
		return []string{" " + st.muted.Render("Usage unknown.")}
	}
	lines := []string{" " + st.bold.Render("Used by") + st.muted.Render("  objects and fields named like the term or a synonym")}
	if len(ts.UsedBy) == 0 {
		lines = append(lines, "   "+st.muted.Render("nothing yet"))
	}
	for _, u := range ts.UsedBy {
		lines = append(lines, "   "+st.link.Render(oneLine(u)))
	}
	if len(ts.ForbiddenUses) > 0 {
		lines = append(lines, "", " "+st.warning.Render(g.warn+" Named with a forbidden synonym"))
		for _, u := range ts.ForbiddenUses {
			lines = append(lines, "   "+st.warning.Render(oneLine(u)))
		}
	}
	return lines
}

func (m *Model) reqBody(iw int) []string {
	st, g := m.st, m.g
	q := m.selReq()
	var lines []string
	body := deref(q.Body)
	if body == "" {
		lines = append(lines, " "+st.muted.Render("No body "+g.dash+" E writes it in $EDITOR (When "+g.ellipsis+" the system shall "+g.ellipsis+")."))
	}
	for _, l := range wrap(body, iw-2) {
		lines = append(lines, " "+st.text.Render(l))
	}
	if len(q.Acceptance) > 0 {
		lines = append(lines, "", " "+st.bold.Render("Acceptance"))
		for _, a := range q.Acceptance {
			for i, l := range wrap(a, iw-6) {
				lead := st.muted.Render("   " + g.dot + " ")
				if i > 0 {
					lead = "     "
				}
				lines = append(lines, lead+st.text.Render(l))
			}
		}
	}
	return lines
}

func (m *Model) reqLinks() []string {
	st, g := m.st, m.g
	d := m.detailFor()
	if d.req == nil {
		return []string{" " + st.muted.Render("Loading"+g.ellipsis)}
	}
	lines := []string{" " + st.bold.Render("Linked by")}
	if len(d.req.LinkedBy) == 0 {
		lines = append(lines, "   "+st.muted.Render("nothing yet "+g.dash+" L links an object"))
	}
	for _, r := range d.req.LinkedBy {
		lines = append(lines, "   "+st.link.Render(strings.TrimPrefix(r.From, "object ")))
	}
	return lines
}

// reqCoverage lists what realises the requirement: the objects that link
// it, and the rules and flows that name it.
func (m *Model) reqCoverage() []string {
	st, g := m.st, m.g
	id := m.selReq().ID
	var objs, rules, flows []string
	for _, c := range m.snap.doc.Contexts {
		for _, o := range c.Objects {
			if slices.Contains(o.Requirements, id) {
				objs = append(objs, objRef(c, o))
			}
			for _, r := range o.Rules {
				if slices.Contains(r.Requirements, id) {
					rules = append(rules, r.ID+" ("+objRef(c, o)+")")
				}
			}
		}
		for _, f := range c.Flows {
			if slices.Contains(f.Requirements, id) {
				flows = append(flows, c.Name+"."+f.Name)
			}
		}
	}
	section := func(title string, xs []string) []string {
		out := []string{" " + st.bold.Render(title) + st.muted.Render(fmt.Sprintf("  %d", len(xs)))}
		if len(xs) == 0 {
			out = append(out, "   "+st.muted.Render("none"))
		}
		for _, x := range xs {
			out = append(out, "   "+st.link.Render(oneLine(x)))
		}
		return append(out, "")
	}
	lines := section("Objects", objs)
	lines = append(lines, section("Rules", rules)...)
	lines = append(lines, section("Flows", flows)...)
	if len(objs)+len(rules)+len(flows) == 0 {
		lines = append(lines, " "+st.warning.Render(g.warn+" Not covered: nothing in the model realises it yet (L links an object)."))
	}
	return lines
}

// fieldsTab is the editable Fields table.
func (m *Model) fieldsTab(iw, ih int) []string {
	st, g := m.st, m.g
	_, o := m.selObject()
	t := m.tableLayout(iw)
	sp := pad(t.gap)
	w := t.widths
	header := " " + st.muted.Render(fit("Field", w[colField], "")+sp+fit("Type", w[colType], "")+sp+fit("Req", w[colReq], "")+sp+
		fit("Card", w[colCard], "")+sp+fit("schema.org", w[colSchema], "")+sp+fmt.Sprintf("%*s", w[colRules], "Rules"))
	lines := []string{header, " " + st.border.Render(strings.Repeat(g.h, iw-2))}
	fsm := map[string]bool{}
	for _, mc := range o.Machines {
		fsm[deref(mc.Field)] = true
	}
	editing := m.form != nil && m.form.row
	for i, f := range o.Fields {
		lines = append(lines, m.fieldRowLine(t, i, f, fsm[f.Name], iw))
		if editing && m.form.rowIdx == i {
			lines = append(lines, m.form.field().extra(st, g, 1+w[colField]+t.gap, iw)...)
		}
	}
	if len(o.Fields) == 0 && !editing {
		lines = append(lines, " "+st.muted.Render("No fields yet."))
	}
	lines = append(lines, m.tableFooter(t, iw)...)
	// Keep the cursor row in view.
	if over := m.fieldRow + 3 - ih; over > 0 && m.inFields() {
		lines = append(lines[:2], lines[2+min(over, len(lines)-2):]...)
	}
	return lines
}

// tableLayout is the Fields table's column widths.
type tableLayout struct {
	widths [numCols]int
	gap    int
}

func (m *Model) tableLayout(iw int) tableLayout {
	const reqW, cardW, rulesW = 3, 4, 6
	gap := 2
	if iw < 70 {
		gap = 1
	}
	rest := iw - 2 - reqW - cardW - rulesW - 5*gap
	fw, tw := max(rest*7/20, 6), max(rest*7/20, 6)
	if iw >= 70 {
		fw, tw = max(rest*3/10, 6), max(rest*3/10, 6)
	}
	return tableLayout{widths: [numCols]int{fw, tw, reqW, cardW, max(rest-fw-tw, 4), rulesW}, gap: gap}
}

// fieldRowLine draws one field's row, with the cell cursor or the cell
// being edited.
func (m *Model) fieldRowLine(t tableLayout, i int, f *model.DocField, fsm bool, iw int) string {
	st, g := m.st, m.g
	cur := m.inFields() && i == m.fieldRow
	editing := m.form != nil && m.form.row && m.form.rowIdx == i
	cells := m.fieldCells(f, fsm, cur)
	parts := make([]string, 0, numCols)
	for col, cell := range cells {
		cw := t.widths[col]
		text := fit(cell, cw, g.ellipsis)
		if col == colRules {
			text = pad(cw-width(cell)) + cell
		}
		switch {
		case editing && m.form.col == col:
			text = m.form.field().view(st, g, true, cw)
		case cur && col == m.fieldCol:
			text = st.on(st.link, true).Render(stripANSI(text))
		}
		parts = append(parts, text)
	}
	line := st.on(st.text, cur).Render(" ") + strings.Join(parts, st.on(st.text, cur).Render(pad(t.gap)))
	if cur {
		return line + st.on(st.text, true).Render(pad(iw-width(line)))
	}
	return line
}

// tableFooter is the new-row form, a cell edit's hint, or "+ add field".
func (m *Model) tableFooter(t tableLayout, iw int) []string {
	st, g := m.st, m.g
	if m.form == nil || !m.form.row {
		return []string{" " + st.muted.Render("+ add field (n)")}
	}
	var lines []string
	if m.form.rowIdx == -1 {
		parts := make([]string, 0, numCols)
		for col := range numCols {
			cw := t.widths[col]
			if col < len(m.form.fields) {
				parts = append(parts, fit(m.form.fields[col].view(st, g, col == m.form.cur, cw), cw, ""))
			} else {
				parts = append(parts, pad(cw))
			}
		}
		lines = append(lines, " "+strings.Join(parts, pad(t.gap)))
		if fl := m.form.field(); fl.complete != nil {
			lines = append(lines, fl.extra(st, g, 1+t.widths[colField]+t.gap, iw)...)
		}
	}
	if m.form.err != "" {
		lines = append(lines, " "+st.er.Render(g.errG+" "+m.form.err))
	}
	return append(lines, " "+st.muted.Render(g.text(m.form.hint)))
}

// fieldCells renders a field's six cells.
func (m *Model) fieldCells(f *model.DocField, fsm, cur bool) [numCols]string {
	st, g := m.st, m.g
	t := oneLine(deref(f.Type))
	list := strings.HasPrefix(t, "list ")
	inner := strings.TrimPrefix(t, "list ")
	typ := st.on(st.text, cur).Render(inner)
	if strings.HasPrefix(inner, "ref ") {
		typ = st.on(st.accent, cur).Render(g.ref + " " + strings.TrimPrefix(inner, "ref "))
	}
	if list && !strings.HasPrefix(inner, "ref ") {
		typ = st.on(st.text, cur).Render(inner)
	}
	req := deref(f.Required)
	reqCell := ""
	switch {
	case deref(f.Identity):
		reqCell = st.on(st.accent, cur).Render("id")
	case req:
		reqCell = st.on(st.success, cur).Render(g.check)
	}
	card := "0..1"
	switch {
	case list && req:
		card = "1..*"
	case list:
		card = "0..*"
	case req || deref(f.Identity):
		card = "1"
	}
	schema := st.on(st.muted, cur).Render(g.dash)
	switch {
	case deref(f.Schema) != "":
		schema = st.on(st.success, cur).Render(oneLine(strings.TrimPrefix(deref(f.Schema), "schema:")))
	case deref(f.Custom):
		schema = st.on(st.warning, cur).Render(g.dash + " custom")
	}
	n := 0
	if len(f.Enum) > 0 {
		n++
	}
	for _, set := range []bool{f.Min != nil, f.Max != nil, f.MinLength != nil, f.MaxLength != nil, deref(f.Pattern) != "", deref(f.Format) != ""} {
		if set {
			n++
		}
	}
	rules := st.on(st.muted, cur).Render(g.dash)
	switch {
	case fsm:
		rules = st.on(st.accent, cur).Render(g.arrow + " FSM")
	case n > 0:
		rules = st.on(st.text, cur).Render(strconv.Itoa(n))
	}
	return [numCols]string{st.on(st.bold, cur).Render(oneLine(f.Name)), typ, reqCell, st.on(st.muted, cur).Render(card), schema, rules}
}

// footer: the mode chip, then the focused panel's keys, truncated from
// the right; ? help always shows.
func (m *Model) footer(w int) string {
	st := m.st
	mode := m.mode()
	chip := st.chip[mode].Render(" " + mode + " ")
	help := st.key.Render("?") + " " + st.muted.Render("help") + " "
	avail := w - width(chip) - width(help) - 2
	line := chip
	used := 0
	for _, h := range m.hints() {
		item := "  " + st.key.Render(h[0]) + " " + st.muted.Render(h[1])
		if used+width(item) > avail {
			break
		}
		line += item
		used += width(item)
	}
	return " " + spread(line, help, w-1, "")
}

// hints are the footer's keys for what has focus.
func (m *Model) hints() [][2]string {
	switch {
	case m.confirm != nil:
		return [][2]string{{"tab", "switch"}, {"enter", "choose"}, {"esc", "cancel"}}
	case m.form != nil:
		return [][2]string{{"enter", "commit"}, {"tab", "next"}, {"esc", "cancel"}}
	case m.filtering:
		return [][2]string{{"type", "filter"}, {"enter", "keep"}, {"esc", "clear"}}
	case m.overlay == overlayProblems:
		return [][2]string{{"j/k", "select"}, {"enter", "go to"}, {".", "quick fix"}, {"esc", "close"}}
	case m.overlay != overlayNone:
		return [][2]string{{"j/k", "scroll"}, {"esc", "close"}}
	}
	switch m.ws {
	case wsProjects:
		if m.snap.state == stateNoProject {
			return [][2]string{{"n", "new project"}, {"}", "next workspace"}, {"q", "quit"}}
		}
	case wsDomain:
		if m.snap.state == stateError {
			return [][2]string{{"E", "open in $EDITOR"}, {"R", "reload"}, {"q", "quit"}}
		}
		if m.snap.state != stateReady {
			break
		}
		if m.inFields() {
			return [][2]string{{"n", "add field"}, {"e", "edit cell"}, {"tab", "next cell"}, {"space", "toggle req"},
				{".", "mark custom"}, {"d", "delete"}, {"r", "rename"}, {"E", "description"}, {"esc", "back"}}
		}
		if m.focus == focusMain {
			h := [][2]string{{"[ ]", "tabs"}, {"j/k", "scroll"}}
			if m.curTabName() == "Source" {
				h = append(h, [2]string{"E", "$EDITOR"})
			}
			return append(h, [2]string{"esc", "back"}, [2]string{"g", "go-to"})
		}
		h := [][2]string{{"n", "new"}, {"e", "edit"}, {"d", "delete"}, {"r", "rename"}}
		if m.focus == pObjects {
			h = append(h, [2]string{"s", "find schema type"})
		}
		h = append(h, [2]string{"enter", "open"}, [2]string{"/", "filter"})
		if m.focus == pObjects {
			h = append(h, [2]string{"m", "move"}, [2]string{"L", "link req"})
		}
		return append(h, [2]string{"E", "$EDITOR"}, [2]string{"y", "copy ref"}, [2]string{"g", "go-to"}, [2]string{"@", "log"}, [2]string{"!", "problems"})
	}
	return [][2]string{{"{ }", "workspace"}, {"g", "go-to"}, {"q", "quit"}}
}

// logBox shows the last commands, wrapped (never cut) to the box.
func (m *Model) logBox(w, h int) []string {
	st, g := m.st, m.g
	var lines []string
	n := h - 2
	for _, e := range m.log {
		lead := st.success.Render("$")
		if e.failed {
			lead = st.er.Render(g.errG)
		}
		for i, l := range wrap(oneLine(e.line), w-6) {
			if i > 0 {
				lead = " "
			}
			lines = append(lines, " "+lead+" "+st.text.Render(l))
		}
	}
	lines = lines[max(len(lines)-n, 0):]
	if len(lines) == 0 {
		lines = []string{" " + st.muted.Render("Every change shows its CLI command here.")}
	}
	return panel{title: " Command log ", lines: lines}.render(st, g, w, h)
}

// overlays splices the popups into the frame: which-key, toast, then the
// confirm dialog, help or problems on top.
func (m *Model) overlays(lines []string, w, h int) []string {
	st, g := m.st, m.g
	if m.showWhich {
		var rows []string
		for _, kv := range goToHelp {
			rows = append(rows, " "+st.key.Render(kv[0])+"  "+st.text.Render(kv[1])+" ")
		}
		box := panel{title: " g ", lines: rows, focused: true}.render(st, g, 24, len(rows)+2)
		lines = overlay(lines, box, 1, h-1-len(box))
	}
	if m.toast != "" {
		// Bottom-right, above the command log so it never hides it.
		tw := min(width(m.toast)+4, w-2)
		box := panel{lines: []string{" " + st.success.Render(m.toast)}}.render(st, g, tw, 3)
		bottom := h - 1
		if m.logShown() && !m.single() {
			bottom -= logHeight
		}
		lines = overlay(lines, box, w-tw-1, max(bottom-len(box), 0))
	}
	switch {
	case m.confirm != nil:
		box := m.confirm.render(st, g, w-4)
		lines = overlay(lines, box, (w-width(box[0]))/2, max((h-len(box))/2, 0))
	case m.overlay == overlayHelp:
		lines = m.centered(lines, w, h, "Keys", m.helpLines())
	case m.overlay == overlayProblems:
		bw := min(w-4, 100)
		rows, starts := m.problemLines(bw - 2)
		if m.ovCursor < len(starts) {
			// Keep the selected problem in view.
			vis := min(h-4, len(rows)+2) - 2
			at := starts[m.ovCursor]
			if at < m.ovScroll {
				m.ovScroll = at
			}
			end := len(rows)
			if m.ovCursor+1 < len(starts) {
				end = starts[m.ovCursor+1]
			}
			if vis > 0 && end > m.ovScroll+vis {
				m.ovScroll = min(end-vis, at)
			}
		}
		lines = m.centered(lines, w, h, m.problemsTitle(), rows)
	}
	return lines
}

// centered draws a large scrollable box over the frame.
func (m *Model) centered(lines []string, w, h int, title string, rows []string) []string {
	bw, bh := min(w-4, 100), min(h-4, len(rows)+2)
	bh = max(bh, 3)
	vis := bh - 2
	m.ovScroll = min(m.ovScroll, max(len(rows)-vis, 0))
	rows = rows[m.ovScroll:]
	right := ""
	if over := len(rows) + m.ovScroll; over > vis {
		right = fmt.Sprintf("%d/%d", m.ovScroll+1, over)
	}
	box := panel{title: " " + title + " ", right: right, lines: rows, focused: true}.render(m.st, m.g, bw, bh)
	return overlay(lines, box, (w-bw)/2, (h-bh)/2)
}

func (m *Model) helpLines() []string {
	st := m.st
	section := func(title string, bs []key.Binding, note string) []string {
		out := []string{" " + st.bold.Render(title)}
		for _, b := range bs {
			h := b.Help()
			out = append(out, "   "+st.key.Render(fit(h.Key, 11, ""))+st.text.Render(h.Desc)+st.muted.Render(note))
		}
		return append(out, "")
	}
	lines := section("Everywhere", m.keys.globalHelp(), "")
	lines = append(lines, section("Domain", m.keys.domainHelp(), "")...)
	lines = append(lines, " "+st.bold.Render("Fields table")+st.muted.Render("  (enter on an object, Fields tab)"),
		"   "+st.text.Render("n adds a row, e or enter edits a cell, tab moves between cells, space toggles Req,"),
		"   "+st.text.Render(". marks a field custom, E edits its description, d deletes, r renames"), "")
	lines = append(lines, section("Later slices", m.keys.laterHelp(), "  (arrives later)")...)
	lines = append(lines, " "+st.muted.Render("Every change is written at once and shows its CLI command in the log (@)."),
		" "+st.muted.Render("Mouse: click to focus, wheel to scroll; shift+drag selects text in most terminals."))
	return lines
}

func (m *Model) problemsTitle() string {
	return fmt.Sprintf("Problems  %s %d  %s %d", m.g.warn, m.snap.warnings, m.g.errG, m.snap.errors)
}

// problemLines lists the problems in w cells, wrapped, each with its
// first row's index (starts); the selected one carries the cursor.
func (m *Model) problemLines(w int) ([]string, []int) {
	st, g := m.st, m.g
	var lines []string
	var starts []int
	i := 0
	line := func(p contract.Problem) {
		gl, s := g.warn, st.warning
		switch p.Severity {
		case contract.SeverityError:
			gl, s = g.errG, st.er
		case contract.SeverityInfo:
			gl, s = "i", st.muted
		}
		loc := p.Location
		if loc == "" {
			loc = p.URI
		}
		mark := "  "
		if i == m.ovCursor {
			mark = st.accent.Render(g.cursor) + " "
		}
		starts = append(starts, len(lines))
		i++
		lines = append(lines, mark+s.Render(gl+" "+oneLine(p.Code))+"  "+st.muted.Render(truncMiddle(oneLine(loc), max(w-width(p.Code)-8, 8), g.ellipsis)))
		for _, l := range wrap(p.Message, w-6) {
			lines = append(lines, "     "+st.text.Render(l))
		}
		if p.Hint != "" {
			for j, l := range wrap("fix: "+p.Hint, w-6) {
				if j > 0 {
					l = "     " + l
				}
				lines = append(lines, "     "+st.muted.Render(l))
			}
		}
	}
	if m.opFailed && len(m.opProbs) > 0 {
		lines = append(lines, " "+st.bold.Render("The last command failed"))
		for _, p := range m.opProbs {
			line(p)
		}
		lines = append(lines, "")
	}
	if m.snap.state == stateReady {
		lines = append(lines, " "+st.bold.Render("validate")+st.muted.Render("  enter goes to the element "+g.dot+" . applies a quick fix"))
	}
	if len(m.snap.problems) == 0 {
		lines = append(lines, "   "+st.success.Render(g.check+" no problems"))
	}
	for _, p := range m.snap.problems {
		line(p)
	}
	return lines, starts
}

// onClick focuses the panel or tab under the pointer.
func (m *Model) onClick(ms tea.Mouse) tea.Cmd {
	if ms.Button != tea.MouseLeft || !m.mouseOK() {
		return nil
	}
	if ms.Y == 0 && ms.X >= m.w-16 {
		// The header's counts open the problems.
		m.overlay, m.ovScroll, m.ovCursor = overlayProblems, 0, 0
		return nil
	}
	if ms.Y == 1 {
		x := 1
		for i, n := range workspaceNames {
			w := len(n) + 2
			if ms.X >= x && ms.X < x+w {
				m.ws = i
				return nil
			}
			x += w + 1
		}
		return nil
	}
	if m.ws != wsDomain || m.snap.state != stateReady {
		return nil
	}
	for p, r := range m.rects {
		if r.w == 0 || !r.has(ms.X, ms.Y) {
			continue
		}
		if p != focusMain {
			row := ms.Y - r.y - 1
			if row >= 0 && row < r.h-2 && m.lists[p].offset+row < len(m.names(p)) {
				m.lists[p].cursor = m.lists[p].offset + row
			}
		}
		return m.focusPanel(p)
	}
	return nil
}

// mouseOK reports whether the mouse may move focus: only in NORMAL mode
// with no overlay or pending prefix.
func (m *Model) mouseOK() bool {
	return m.mode() == modeNormal && m.overlay == overlayNone && !m.pendingG
}

// onWheel scrolls the list or pane under the pointer.
func (m *Model) onWheel(ms tea.Mouse) tea.Cmd {
	if !m.mouseOK() || m.ws != wsDomain || m.snap.state != stateReady {
		return nil
	}
	d := 1
	if ms.Button == tea.MouseWheelUp {
		d = -1
	}
	for p, r := range m.rects {
		if r.w == 0 || !r.has(ms.X, ms.Y) {
			continue
		}
		if p == focusMain {
			if m.inFields() {
				_, o := m.selObject()
				m.fieldRow = min(max(m.fieldRow+d, 0), max(len(o.Fields)-1, 0))
			} else {
				m.scroll = max(m.scroll+d, 0)
			}
			return nil
		}
		m.focus = p
		return m.moveCursor(d)
	}
	return nil
}
