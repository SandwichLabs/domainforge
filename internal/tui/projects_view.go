//go:build !js

package tui

import (
	"fmt"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/textsafe"
)

// projectsBody draws Projects: Recent projects and Templates on the left,
// the selected project or template on the right. It works with no project
// open (the landing screen outside a project).
func (m *Model) projectsBody(w, h, y int) []string {
	pj := &m.pj
	m.rects = [5]rect{}
	defer m.projectsHits()
	if m.single() || m.screen == screenFull {
		if pj.focus == focusMain || m.form != nil {
			m.rects[focusMain] = rect{0, y, w, h}
			return m.pjMain(w, h)
		}
		m.rects[pj.focus] = rect{0, y, w, h}
		return m.pjPanel(pj.focus, w, h)
	}
	lw := m.leftWidth(w)
	want := []int{max(len(m.pjRows(pjRecent, lw-2, 0, -1)), 1) + 2, m.pjCount(pjTemplates) + 2}
	grow := pj.focus
	if grow == focusMain {
		grow = pj.last
	}
	hs := stackHeights(want, grow, h)
	var left []string
	for p := range hs {
		m.rects[p] = rect{0, y + len(left), lw, hs[p]}
		left = append(left, m.pjPanel(p, lw, hs[p])...)
	}
	m.rects[focusMain] = rect{lw, y, w - lw, h}
	return hjoin(left[:min(len(left), h)], m.pjMain(w-lw, h))
}

// pjPanel draws [1] Recent projects or [2] Templates.
func (m *Model) pjPanel(p, w, h int) []string {
	st, g := m.st, m.g
	pj := &m.pj
	title := "[" + strconv.Itoa(p+1) + "] " + projPanelTitles[p]
	if p == pjRecent && (pj.listBusy || pj.showBusy != "") {
		title = m.spinGlyph() + " " + title
	}
	n := m.pjCount(p)
	right := "0"
	if n > 0 {
		right = strconv.Itoa(pj.cur[p]+1) + "/" + strconv.Itoa(n)
	}
	from := 0
	if n > 0 {
		from = window(pj.cur[p], 0, n, h-2)
	}
	if p == pjRecent {
		pj.viewFrom, pj.viewTo = from, min(from+max(h-2, 0), n)
	}
	rows := m.pjRows(p, w-2, from, min(from+max(h-2, 0), n))
	return panel{title: " " + title + " ", right: right, lines: rows, focused: pj.focus == p}.render(st, g, w, h)
}

// pjRows are a panel's rows from (an item index) to (excluded; -1: all),
// or its empty state.
func (m *Model) pjRows(p, w, from, to int) []string {
	st, g := m.st, m.g
	pj := &m.pj
	if p == pjTemplates {
		ts := core.ProjectTemplates()
		from, to = span(from, to, len(ts))
		var out []string
		for i := from; i < to; i++ {
			mark, cur := m.pjMark(p, i)
			t := ts[i]
			out = append(out, mark+fitStyled(st.on(st.text, cur).Render(t.Title)+st.on(st.muted, cur).Render("  "+g.text(t.Summary)), w-2, g.ellipsis))
		}
		return out
	}
	list := m.pjList()
	var out []string
	for _, pr := range pj.listProbs {
		out = append(out, " "+st.warning.Render(g.warn+" ")+st.muted.Render(oneLine(pr.Message)))
	}
	if len(list) == 0 {
		if pj.listDone || m.o.Deps.Projects == nil {
			out = append(out, " "+st.muted.Render(g.text("No projects yet "+g.dash+" n creates one.")))
		} else {
			out = append(out, " "+st.muted.Render("Loading"+g.ellipsis))
		}
		return out
	}
	from, to = span(from, to, len(list))
	for i := from; i < to; i++ {
		out = append(out, m.pjRecentRow(list[i], i, w))
	}
	return out
}

// pjMark is a row's cursor mark, and whether it is the focused cursor row.
func (m *Model) pjMark(p, i int) (string, bool) {
	st, pj := m.st, &m.pj
	cur := pj.focus == p && i == pj.cur[p]
	if i == pj.cur[p] {
		return st.on(st.accent, cur).Render(fit(m.g.cursor, 2, "")), cur
	}
	return st.on(st.text, cur).Render("  "), cur
}

// pjRecentRow is one Recent project: name, the path middle-truncated, the
// problem badge and when it was last opened; an archived one dimmed with
// its marker.
func (m *Model) pjRecentRow(e core.ProjectInfo, i, w int) string {
	st, g := m.st, m.g
	mark, cur := m.pjMark(pjRecent, i)
	nameStyle := st.on(st.text, cur)
	if e.Archived || !e.Exists {
		nameStyle = st.on(st.muted, cur)
	}
	name := nameStyle.Render(oneLine(e.Name))
	if e.Path == m.pj.here && m.snap.state == stateReady {
		name += st.on(st.accent, cur).Render(" " + g.dot)
	}
	var right string
	switch {
	case !e.Exists:
		right = st.on(st.er, cur).Render(g.errG + " missing")
	case e.Archived:
		right = st.on(st.muted, cur).Render("archived")
	default:
		right = m.pjBadge(e.Path, cur)
		if a := ago(m.o.Now(), e.LastOpened); a != "" {
			right += st.on(st.muted, cur).Render(" " + a)
		}
	}
	room := w - 2 - width(name) - width(right) - 2
	left := name
	if room >= 8 {
		left += st.on(st.muted, cur).Render(" " + truncPath(oneLine(m.shortPath(e.Path)), room-1, g.ellipsis))
	}
	return mark + spread(left, right, w-2, g.ellipsis)
}

// pjBadge is a project's problem badge from its project show, loaded
// lazily per visible row: ✖ errors, ⚠ warnings, ✓ none, … not yet.
func (m *Model) pjBadge(path string, cur bool) string {
	st, g := m.st, m.g
	s, ok := m.pj.shows[path]
	switch {
	case !ok:
		return st.on(st.muted, cur).Render(g.ellipsis)
	case s.err != nil:
		return st.on(st.er, cur).Render(g.errG + " load")
	case s.out.Problems.Errors > 0:
		return st.on(st.er, cur).Render(g.errG + " " + strconv.Itoa(s.out.Problems.Errors))
	case s.out.Problems.Warnings > 0:
		return st.on(st.warning, cur).Render(g.warn + " " + strconv.Itoa(s.out.Problems.Warnings))
	}
	return st.on(st.success, cur).Render(g.check)
}

// pjMain is the main pane: an open form, a template's description, or the
// selected project's tabs.
func (m *Model) pjMain(w, h int) []string {
	st, g := m.st, m.g
	pj := &m.pj
	iw := w - 2
	focused := pj.focus == focusMain
	if f := m.form; f != nil {
		var lines []string
		for _, l := range f.render(st, g, iw-2) {
			lines = append(lines, " "+l)
		}
		m.tabSpans = nil
		return panel{lines: lines, focused: true}.render(st, g, w, h)
	}
	if m.pjShowsTemplate() {
		m.tabSpans = nil
		return panel{lines: m.templateLines(m.pjTemplate(), iw), focused: focused}.render(st, g, w, h)
	}
	e := m.pjProject()
	if e == nil {
		m.tabSpans = nil
		lines := []string{" " + st.bold.Render(g.text("No project selected "+g.dash+" n creates one, from a template if you like."))}
		if m.snap.state == stateNoProject && m.o.Dir != "" {
			lines = append(lines, "", " "+st.muted.Render(g.text("There is no project in "+oneLine(m.shortPath(m.pj.here))+".")))
		}
		lines = append(lines, "", " "+st.muted.Render(g.text("On the command line: domainforge init <name> --template commerce, or --project <dir> to open another.")))
		return panel{lines: lines, focused: focused}.render(st, g, w, h)
	}
	head := " " + st.bold.Render(oneLine(e.Name)) + "  " + st.muted.Render(oneLine(m.shortPath(e.Path)))
	lines := []string{fitStyled(head, iw, g.ellipsis)}
	switch {
	case !e.Exists:
		lines = append(lines, " "+st.er.Render(g.text(g.errG+" the directory no longer holds a project "+g.dash+" x removes it from the list")))
	case e.Archived:
		lines = append(lines, " "+st.warning.Render(g.text("archived "+g.dot+" opens read-only "+g.dot+" a brings it back")))
	case e.Path == pj.here && m.snap.state == stateReady:
		lines = append(lines, " "+st.accent.Render(g.text("open now "+g.dot+" g d goes to Domain")))
	default:
		lines = append(lines, " "+st.muted.Render(g.text("o opens it")))
	}
	lines = append(lines, " "+m.tabRow(projTabs, pj.tab, iw), st.border.Render(strings.Repeat(g.h, iw)))
	var body []string
	switch pj.tab {
	case pjOverview:
		body = m.pjOverview(*e, iw)
	case pjActivity:
		body = m.pjActivity(*e, iw)
	case pjSettings:
		body = m.pjSettings(*e, iw)
	case pjImports:
		body = m.pjImports(*e, iw, max(h-2-len(lines), 1))
	}
	lines = append(lines, body...)
	return panel{lines: lines, focused: focused}.render(st, g, w, h)
}

// templateLines describe a template: what it is for and what it starts
// with.
func (m *Model) templateLines(t core.TemplateInfo, iw int) []string {
	st, g := m.st, m.g
	lines := []string{" " + st.bold.Render(t.Title) + "  " + st.muted.Render("--template "+t.Name)}
	for _, l := range wrap(g.text(t.Summary), iw-2) {
		lines = append(lines, " "+st.text.Render(l))
	}
	lines = append(lines, "", " "+st.muted.Render("Contains"))
	for _, c := range t.Contains {
		for i, l := range wrap(g.text(c), iw-5) {
			lead := "   "
			if i == 0 {
				lead = " " + g.dot + " "
			}
			lines = append(lines, " "+st.muted.Render(lead)+st.text.Render(l))
		}
	}
	lines = append(lines, "", " "+st.muted.Render(g.text("enter or n: a new project from it "+g.dash+" validates and generates as it is")))
	return lines
}

// pjOverview: the counts, problems, last generation and git state.
func (m *Model) pjOverview(e core.ProjectInfo, iw int) []string {
	st, g := m.st, m.g
	var lines []string
	if a := ago(m.o.Now(), e.LastOpened); a != "" {
		lines = append(lines, m.kv("Last opened", st.text.Render(a)))
	}
	if !e.Exists {
		return lines
	}
	s, ok := m.pj.shows[e.Path]
	switch {
	case !ok:
		return append(lines, " "+st.muted.Render("Loading"+g.ellipsis))
	case s.err != nil:
		for _, p := range s.err {
			for _, l := range wrap(g.errG+" "+oneLine(p.Message), iw-3) {
				lines = append(lines, " "+st.er.Render(l))
			}
		}
		return lines
	}
	o := s.out
	c := o.Counts
	n := func(k int, one, many string) string { return strconv.Itoa(k) + " " + textsafe.Plural(k, one, many) }
	lines = append(lines,
		m.kv("Model", st.text.Render(n(c.Contexts, "context", "contexts")+" "+g.dot+" "+n(c.Objects, "object", "objects")+" "+g.dot+" "+
			n(c.Flows, "flow", "flows")+" "+g.dot+" "+n(c.Rules, "rule", "rules"))),
		m.kv("", st.muted.Render(n(c.Machines, "lifecycle", "lifecycles")+" "+g.dot+" "+n(c.Terms, "term", "terms")+" "+g.dot+" "+
			n(c.Requirements, "requirement", "requirements"))))
	probs := st.success.Render(g.check + " none")
	if o.Problems.Errors+o.Problems.Warnings > 0 {
		probs = st.er.Render(g.errG+" "+strconv.Itoa(o.Problems.Errors)) + "  " + st.warning.Render(g.warn+" "+strconv.Itoa(o.Problems.Warnings))
	}
	lines = append(lines, m.kv("Problems", probs))
	if o.Generation != nil {
		at := o.Generation.At
		if len(at) >= 16 {
			at = strings.Replace(at[:16], "T", " ", 1)
		}
		lines = append(lines, m.kv("Generated", st.text.Render(fmt.Sprintf("%s (%d %s)", at, o.Generation.Files, textsafe.Plural(o.Generation.Files, "file", "files")))))
	} else {
		lines = append(lines, m.kv("Generated", st.muted.Render("never "+g.dash+" g o generates")))
	}
	lines = append(lines, m.kv("Git", m.pjGitLine(e.Path)))
	return lines
}

// pjGitLine is a project's branch and whether it has uncommitted changes.
func (m *Model) pjGitLine(path string) string {
	st, g := m.st, m.g
	if m.o.GitIn == nil {
		return st.muted.Render("git is not available here")
	}
	gi, ok := m.pj.gits[path]
	switch {
	case !ok:
		return st.muted.Render(g.ellipsis)
	case !gi.repo:
		return st.muted.Render("not a git repository")
	case gi.dirty:
		return st.text.Render(oneLine(gi.branch)) + " " + st.warning.Render(g.dirty+" uncommitted changes")
	}
	return st.text.Render(oneLine(gi.branch)) + " " + st.muted.Render("clean")
}

// pjActivity is the git log of the project's directory.
func (m *Model) pjActivity(e core.ProjectInfo, iw int) []string {
	st, g := m.st, m.g
	if m.o.GitIn == nil {
		return []string{" " + st.muted.Render("git is not available here")}
	}
	l, ok := m.pj.logs[e.Path]
	switch {
	case !e.Exists:
		return nil
	case !ok:
		return []string{" " + st.muted.Render("Loading"+g.ellipsis)}
	case len(l.lines) == 0:
		return []string{" " + st.muted.Render(g.text(capitalise(l.note)+" "+g.dash+" its history shows here once it is committed."))}
	}
	var out []string
	for _, line := range l.lines {
		parts := strings.SplitN(line, "\x1f", 3)
		for len(parts) < 3 {
			parts = append(parts, "")
		}
		out = append(out, " "+fitStyled(st.accent.Render(oneLine(parts[0]))+"  "+st.muted.Render(fit(oneLine(parts[1]), 14, g.ellipsis))+" "+st.text.Render(oneLine(parts[2])), iw-1, g.ellipsis))
	}
	return out
}

func capitalise(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// pjSettings: name, namespace and pinned release (e edits them), and the
// enabled generators (edited in Generate).
func (m *Model) pjSettings(e core.ProjectInfo, iw int) []string {
	st, g := m.st, m.g
	s, ok := m.pj.shows[e.Path]
	if !ok || s.out == nil {
		if ok {
			return []string{" " + st.er.Render(g.errG+" the project does not load")}
		}
		return []string{" " + st.muted.Render("Loading"+g.ellipsis)}
	}
	o := s.out
	lines := []string{
		m.kv("Name", st.text.Render(oneLine(o.Name))),
		m.kv("Namespace", st.text.Render(oneLine(o.Namespace))),
		m.kv("Schema.org", st.text.Render(oneLine(o.SchemaorgVersion))),
	}
	var gens []string
	for _, gn := range o.Generators {
		mark := st.muted.Render(g.dash)
		if gn.Enabled {
			mark = st.success.Render(g.check)
		}
		gens = append(gens, mark+" "+st.text.Render(gn.Name))
	}
	lines = append(lines, m.kv("Generators", strings.Join(gens, "  ")), "")
	hint := "e edits name, namespace and schema.org (project edit); a new namespace rewrites every meta URI."
	pointer := "Generators, their output and settings: Generate's Settings tab (g o, then ] to Settings) edits them in place."
	if m.absDir(e.Path) != m.pj.here {
		pointer = "Generators, their output and settings: o opens this project, then Generate's Settings tab (g o, then ]) edits them."
	}
	hint += " " + pointer
	if e.Archived {
		hint = "Archived: a brings it back to edit its settings."
	}
	for _, l := range wrap(g.text(hint), iw-2) {
		lines = append(lines, " "+st.muted.Render(l))
	}
	return lines
}

// projectsHits records Projects' boxes: the two lists and the main pane
// with its tabs.
func (m *Model) projectsHits() {
	for p := range numProjPanels {
		r := m.rects[p]
		p := p
		m.addHit(hit{r: r,
			click: func(m *Model, _, y int) tea.Cmd {
				pj := &m.pj
				m.pjFocus(p)
				n := m.pjCount(p)
				if i, ok := listRow(r, y, window(pj.cur[p], 0, n, r.h-2), n); ok && i != pj.cur[p] {
					m.pjMove(i - pj.cur[p])
				}
				return nil
			},
			wheel: func(m *Model, d int) tea.Cmd {
				m.pjFocus(p)
				m.pjMove(d)
				return nil
			}})
	}
	r := m.rects[focusMain]
	m.addHit(hit{r: r, click: func(m *Model, _, _ int) tea.Cmd { m.pjFocus(focusMain); return nil }})
	if m.form == nil && !m.pjShowsTemplate() && m.pjProject() != nil {
		m.addTabHits(r.x+2, r.y+3, m.tabSpans, r, func(m *Model, i int) tea.Cmd {
			m.pj.tab = i
			return nil
		})
	}
}

// projectsHints are the footer's keys in Projects.
func (m *Model) projectsHints() []hint {
	pj := &m.pj
	switch {
	case pj.focus == focusMain && !m.pjShowsTemplate():
		h := []hint{{key: "[ ]", label: "tabs"}}
		if pj.tab == pjSettings {
			h = append(h, hint{key: "e", label: "edit settings"})
		}
		return append(h, hint{key: "o", label: "open"}, hint{key: "esc", label: "back"}, hint{key: ":", label: "palette"})
	case m.pjShowsTemplate():
		return []hint{{key: "enter", label: "new from template"}, {key: "n", label: "new project"}, {key: "j/k", label: "move"}, {key: "tab", label: "next panel"}, {key: "q", label: "quit"}}
	case m.pjProject() == nil:
		return []hint{{key: "n", label: "new project"}, {key: "2", label: "templates"}, {key: "}", label: "next workspace"}, {key: "q", label: "quit"}}
	}
	arch := "archive"
	if e := m.pjProject(); e != nil && e.Archived {
		arch = "unarchive"
	}
	return []hint{{key: "o", label: "open"}, {key: "n", label: "new"}, {key: "D", label: "duplicate"}, {key: "r", label: "rename"}, {key: "a", label: arch}, {key: "d", label: "delete"},
		{key: "x", label: "remove from list"}, {key: "[ ]", label: "tabs"}, {key: ":", label: "palette"}}
}

// projectsHelp is the help overlay's Projects section.
func (m *Model) projectsHelp() []string {
	st := m.st
	row := func(k, d string) string { return "   " + st.key.Render(fit(k, 11, "")) + st.text.Render(m.g.text(d)) }
	return []string{" " + st.bold.Render("Projects") + st.muted.Render("  (g p; where DomainForge opens outside a project)"),
		row("o enter", "open the project: the whole session switches to it (undo starts afresh)"),
		row("n", "new project: name, directory, template, schema.org release; enter on the last field creates and opens it"),
		row("D", "duplicate: a copy with new identities in another directory (never the generated files)"),
		row("r e", "rename; e on the Settings tab edits name, namespace and schema.org release"),
		row("a", "archive or unarchive: an archived project stays listed, dimmed, and opens read-only"),
		row("d", "delete: remove from the list, or delete the files (their count, then the name typed)"),
		row("x", "remove from the list; the files stay"),
		row("[ ]", "Overview, Activity (git log), Settings, Imports (the open project's, read-only)"), ""}
}
