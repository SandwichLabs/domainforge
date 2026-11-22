//go:build !js

package tui

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
)

// The problems panel (! or a click on the header's counts) covers the body:
// one row per problem (severity and code, location, message), sections for
// the last failed command, validate and the last dry run's gen.* findings,
// and the selected problem in full under them, with its fix. enter goes to
// its source, . applies a quick fix where one exists, f filters by
// severity.

// problemRow is one row of the panel: a section title (item -1) or a
// problem.
type problemRow struct {
	text string
	item int
}

// problemsPanel draws the panel at w×h.
func (m *Model) problemsPanel(w, h int) []string {
	st, g := m.st, m.g
	iw := w - 2
	ps := m.problemList()
	m.ovCursor = min(m.ovCursor, max(len(ps)-1, 0))
	rows := m.problemRows(iw)
	var detail []string
	if m.ovCursor < len(ps) {
		detail = m.problemDetail(ps[m.ovCursor], iw)
		detail = detail[:min(len(detail), max((h-2)/2, 2))]
	}
	vis := max(h-2-len(detail)-1, 1)
	at := 0
	for i, r := range rows {
		if r.item == m.ovCursor {
			at = i
		}
	}
	m.ovScroll = window(at, m.ovScroll, len(rows), vis)
	if m.ovScroll > 0 && m.ovScroll == at && rows[at-1].item < 0 {
		m.ovScroll-- // keep a section's title with its first row
	}
	var lines []string
	for _, r := range rows[m.ovScroll:min(m.ovScroll+vis, len(rows))] {
		lines = append(lines, r.text)
	}
	if len(detail) > 0 {
		for len(lines) < vis {
			lines = append(lines, "")
		}
		lines = append(lines, st.border.Render(strings.Repeat(g.h, iw)))
		lines = append(lines, detail...)
	}
	right := "filter: " + probFilters[m.probF].name
	if len(ps) > 0 {
		right = strconv.Itoa(m.ovCursor+1) + "/" + strconv.Itoa(len(ps)) + "  " + right
	}
	return panel{title: " " + m.problemsTitle() + " ", right: right, lines: lines, focused: true}.render(st, g, w, h)
}

// problemRows lays out one row per problem under its section's title.
func (m *Model) problemRows(iw int) []problemRow {
	return m.problemRowsOf(m.problemItems(), m.ovCursor, iw, true, -1)
}

// problemRowsOf lays out items, the one at cursor marked (focused unless
// on is false: a panel without focus), under their sections' titles
// (sections). The Rules workspace's [3] uses it without sections; under
// 60 columns a row is the glyph, the element and the message. win, when
// given, is the item range to draw (from, to): a long list draws only the
// rows in view, its columns sized as for the whole list.
func (m *Model) problemRowsOf(items []problemItem, cursor, iw int, sections bool, focused int, win ...int) []problemRow {
	st, g := m.st, m.g
	shown := func(i int) bool { return len(win) < 2 || (i >= win[0] && i < win[1]) }
	if iw < 60 {
		return m.compactProblemRows(items, cursor, iw, focused != 0, shown)
	}
	codeW := 8
	for _, it := range items {
		codeW = max(codeW, width(it.p.Code)+4)
	}
	codeW = min(codeW, iw/3)
	locW := min(max(iw/4, 16), 40)
	var rows []problemRow
	section := func(title string) { rows = append(rows, problemRow{text: " " + st.bold.Render(title), item: -1}) }
	from := ""
	for i, it := range items {
		if !shown(i) {
			continue
		}
		if sections && it.from != from {
			from = it.from
			switch from {
			case fromValidate:
				section("validate" + st.muted.Render("  enter goes to the element "+g.dot+" . applies a quick fix"))
			case fromGenerate:
				section("generate" + st.muted.Render("  the last dry run's findings "+g.dot+" enter opens Lint"))
			default:
				section(from)
			}
		}
		p, cur := it.p, i == cursor && focused != 0
		gl, s := m.sevGlyph(p.Severity)
		loc := p.Location
		if loc == "" {
			loc = p.URI
		}
		mark := "  "
		if i == cursor {
			mark = st.on(st.accent, cur).Render(g.cursor) + st.on(st.text, cur).Render(" ")
		}
		left := mark + st.on(s, cur).Render(fit(gl+" "+oneLine(p.Code), codeW-1, g.ellipsis)+" ") +
			st.on(st.muted, cur).Render(fit(truncPath(oneLine(loc), locW-1, g.ellipsis), locW, "")) +
			st.on(st.text, cur).Render(oneLine(p.Message))
		rows = append(rows, problemRow{text: m.row(left, "", iw, cur), item: i})
	}
	switch {
	case len(items) > 0 || !sections:
	case m.probF != 0:
		rows = append(rows, problemRow{text: "   " + st.muted.Render("No "+probFilters[m.probF].name+" "+g.dash+" f shows the others"), item: -1})
	default:
		if m.snap.state == stateReady {
			section("validate")
		}
		rows = append(rows, problemRow{text: "   " + st.success.Render(g.check+" no problems"), item: -1})
	}
	return rows
}

// problemDetail is the selected problem in full: message, URI and fix.
func (m *Model) problemDetail(p contract.Problem, iw int) []string {
	st, g := m.st, m.g
	var out []string
	for _, l := range wrap(p.Message, iw-4) {
		out = append(out, "  "+st.text.Render(g.text(l)))
	}
	if p.Location != "" && p.URI != "" {
		out = append(out, "  "+st.muted.Render(fitStyled(oneLine(p.URI), iw-4, g.ellipsis)))
	}
	if fix := m.quickFix(p); fix != "" {
		for _, l := range wrap("fix: "+fix, iw-4) {
			out = append(out, "  "+st.muted.Render(l))
		}
	}
	return out
}

func (m *Model) problemsTitle() string {
	return fmt.Sprintf("Problems  %s %d  %s %d", m.g.warn, m.snap.warnings, m.g.errG, m.snap.errors)
}

// compactProblemRows are problem rows for a narrow panel: the cursor, the
// severity glyph, the element the location names and the message.
func (m *Model) compactProblemRows(items []problemItem, cursor, iw int, focused bool, shown func(int) bool) []problemRow {
	st, g := m.st, m.g
	var rows []problemRow
	for i, it := range items {
		if !shown(i) {
			continue
		}
		p, cur := it.p, i == cursor && focused
		gl, s := m.sevGlyph(p.Severity)
		mark := st.on(st.text, cur).Render("  ")
		if i == cursor {
			mark = st.on(st.accent, cur).Render(g.cursor) + st.on(st.text, cur).Render(" ")
		}
		elem := locElement(p.Location)
		if elem != "" {
			elem += " "
		}
		left := mark + st.on(s, cur).Render(gl) + st.on(st.text, cur).Render(" ") + st.on(st.muted, cur).Render(oneLine(elem)) + st.on(st.text, cur).Render(oneLine(p.Message))
		rows = append(rows, problemRow{text: m.row(left, "", iw, cur), item: i})
	}
	return rows
}

// locElement is the element a problem's location names in parentheses
// (Order.total, Order#lifecycle/Placed:Paid), or "".
func locElement(loc string) string {
	if i := strings.LastIndexByte(loc, '('); i >= 0 && strings.HasSuffix(loc, ")") {
		return loc[i+1 : len(loc)-1]
	}
	return ""
}
