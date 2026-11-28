//go:build !js

package tui

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
)

// Drawing the Schema workspace. Like the rest of View, it draws a copy of
// the model: it may move its own scroll offsets, never the maps.

// dbText is database text for a cell: controls dropped, and the Unicode
// punctuation the glyph table knows made ASCII in ASCII mode.
func (m *Model) dbText(s string) string { return m.g.text(oneLine(s)) }

func (m *Model) schemaBody(w, h, y int) []string {
	s := &m.sch
	m.rects = [5]rect{}
	defer m.schemaHits()
	if m.single() || m.screen == screenFull {
		m.rects[s.focus] = rect{0, y, w, h}
		if s.focus == focusMain {
			return m.schemaMain(w, h)
		}
		return m.schemaPanel(s.focus, w, h)
	}
	lw := m.leftWidth(w)
	if w >= 120 && m.screen == screenNormal {
		lw = min(max(w*40/100, 40), 56)
	}
	m.rects[focusMain] = rect{lw, y, w - lw, h}
	return hjoin(m.schemaStack(lw, h, y), m.schemaMain(w-lw, h))
}

// schemaStack stacks Search, Hierarchy and In this project; Search gets
// what the others leave.
func (m *Model) schemaStack(w, h, y int) []string {
	s := &m.sch
	fit3 := func(n, most int) int { return min(max(n+2, 3), max(most, 3)) }
	hh := fit3(len(m.hierLines(w-2)), h*3/10)
	ph := fit3(len(m.projectLines(w-2)), h/4)
	switch s.focus {
	case sHier:
		hh = fit3(len(m.hierLines(w-2)), h/2)
	case sProject:
		ph = fit3(len(m.projectLines(w-2)), h/2)
	}
	for h-hh-ph < 6 && (hh > 3 || ph > 3) {
		if hh >= ph && hh > 3 {
			hh--
		} else {
			ph--
		}
	}
	sh := max(h-hh-ph, 0)
	m.rects[sSearch] = rect{0, y, w, sh}
	m.rects[sHier] = rect{0, y + sh, w, hh}
	m.rects[sProject] = rect{0, y + sh + hh, w, max(min(ph, h-sh-hh), 0)}
	out := m.schemaPanel(sSearch, w, sh)
	out = append(out, m.schemaPanel(sHier, w, hh)...)
	out = append(out, m.schemaPanel(sProject, w, ph)...)
	return out[:min(len(out), h)]
}

func (m *Model) schemaPanel(p, w, h int) []string {
	switch p {
	case sHier:
		return m.hierPanel(w, h)
	case sProject:
		return m.projectPanel(w, h)
	}
	return m.searchPanel(w, h)
}

// spinGlyph is the spinner's current frame.
func (m *Model) spinGlyph() string { return m.g.spinner[m.spinFrame%len(m.g.spinner)] }

// searchPanel is [1] Search: the query line, what the search is, the
// results with their why, and how many and how fast.
func (m *Model) searchPanel(w, h int) []string {
	st, g := m.st, m.g
	s := &m.sch
	iw := w - 2
	title := "[1] Search"
	if s.searching {
		title += " " + m.spinGlyph()
	}
	right := ""
	if len(s.res) > 0 {
		right = strconv.Itoa(s.cursor+1) + "/" + strconv.Itoa(len(s.res))
	}
	focused := s.focus == sSearch
	prompt := st.accent.Render(g.prompt + " ")
	q := s.query.view(st, true, iw-3)
	if !s.editing {
		q = st.text.Render(fit(oneLine(s.query.String()), iw-3, g.ellipsis))
	}
	if s.query.String() == "" && !s.editing {
		q = st.muted.Render(fit("/ or i to search schema.org", iw-3, g.ellipsis))
	}
	lines := []string{" " + prompt + q, " " + m.searchSubtitle(iw-2)}
	foot := ""
	var body []string
	switch {
	case s.status == dbMissing:
		body = m.noDatabase(iw)
	case s.status == dbChecking || (s.status == dbUnknown && m.o.Deps.Assets != nil):
		body = []string{" " + st.muted.Render("Checking the schema.org database"+g.ellipsis)}
	case len(s.err) > 0:
		for _, l := range wrap(g.errG+" "+s.err[0].Message, iw-2) {
			body = append(body, " "+st.er.Render(g.text(l)))
		}
		if hint := s.err[0].Hint; hint != "" {
			for _, l := range wrap("fix: "+hint, iw-2) {
				body = append(body, " "+st.muted.Render(l))
			}
		}
	case len(s.res) == 0 && s.searching:
		body = []string{" " + st.muted.Render("Searching"+g.ellipsis)}
	case len(s.res) == 0 && s.ran != "":
		body = []string{" " + st.muted.Render(g.text("No match for that "+g.dash+" try fewer words, s: to search by meaning, or p for pending terms."))}
	case len(s.res) == 0:
		body = m.searchGuide()
	default:
		body = m.resultLines(iw, max(h-2-len(lines)-1, 1))
		if s.suggested {
			foot = fmt.Sprintf("%d suggested types %s schema suggest", len(s.res), g.dot)
		} else {
			foot = fmt.Sprintf("%d of %d %s %d ms", len(s.res), max(s.total, len(s.res)), g.dot, s.elapsed.Milliseconds())
			if s.semantic {
				foot += " " + g.dot + " semantic" + g.ellipsis
			}
			if n := m.pendingHidden(); n > 0 {
				foot += fmt.Sprintf(" %s %d pending hidden (p)", g.dot, n)
			}
		}
	}
	lines = append(lines, body...)
	if foot != "" {
		for len(lines) < h-3 {
			lines = append(lines, "")
		}
		lines = append(lines[:min(len(lines), max(h-3, 0))], " "+st.muted.Render(foot))
	}
	return panel{title: " " + title + " ", right: right, lines: lines, focused: focused}.render(st, g, w, h)
}

// searchSubtitle says what the search is: its mode, what it is for, its
// scope and pending.
func (m *Model) searchSubtitle(w int) string {
	st, g := m.st, m.g
	s := &m.sch
	in := core.ParseSearchQuery(s.query.String())
	if s.status == dbMissing {
		return st.muted.Render(fit("no database", w, g.ellipsis))
	}
	mode := in.Mode
	if mode == "" {
		mode = core.ModeHybrid
		if s.mode == core.ModeKeyword && s.sem == semOff {
			mode = "keyword (semantic off)"
		}
	}
	if s.suggested {
		mode = "suggested types"
	}
	parts := []string{mode}
	if s.forRef != "" {
		parts = append(parts, "for: "+s.forRef)
	}
	if in.Scope != "" {
		parts = append(parts, in.Scope+"s")
	}
	if in.Sub != "" {
		parts = append(parts, "under "+strings.TrimPrefix(in.Sub, "schema:"))
	}
	if s.pending || in.Pending {
		parts = append(parts, "pending included")
	}
	return st.muted.Render(fit(oneLine(strings.Join(parts, " "+g.dot+" ")), w, g.ellipsis))
}

func (m *Model) searchGuide() []string {
	st, g := m.st, m.g
	lines := []string{" " + st.muted.Render("Type what you are modelling: / or i edits the query.")}
	if _, o := m.objectByRef(m.sch.forRef); o != nil {
		msg := "Suggested types for " + m.sch.forRef + " load here " + g.dash + " or type a query."
		if sc := deref(o.Schema); sc != "" {
			msg = m.sch.forRef + " is mapped to " + sc + ": type a query to find another type."
		}
		lines = []string{" " + st.muted.Render(m.g.text(msg))}
	}
	lines = append(lines, "", " "+st.muted.Render("Prefixes narrow it:"))
	for _, l := range [][2]string{{"k:", "keyword only"}, {"s:", "semantic only"}, {"type: prop:", "types or properties"}, {"sub:Type", "one branch"}, {"p", "pending terms"}} {
		lines = append(lines, "   "+st.key.Render(fit(l[0], 12, ""))+st.muted.Render(l[1]))
	}
	return lines
}

// noDatabase is the empty state with the command that fixes it: the TUI
// never downloads a database itself.
func (m *Model) noDatabase(iw int) []string {
	st, g := m.st, m.g
	var out []string
	for _, l := range wrap(g.errG+" No schema.org database is installed.", iw-2) {
		out = append(out, " "+st.er.Render(l))
	}
	out = append(out, "")
	for _, l := range wrap("Install it on the command line, then press R:", iw-2) {
		out = append(out, " "+st.text.Render(l))
	}
	// The seam's hint when the error carried one (with no db.url: set it
	// first; docs/project-format.md, Hints).
	hint := "domainforge db pull"
	if errs := m.sch.err; len(errs) > 0 && errs[0].Hint != "" {
		hint = errs[0].Hint
	}
	for _, l := range wrap(hint, iw-4) {
		out = append(out, "   "+st.key.Render(l))
	}
	return append(out, " "+st.muted.Render(fitStyled("or db pull --from <file> for a local copy", iw-2, g.ellipsis)))
}

// scoreBar is a fused score as five cells.
func (m *Model) scoreBar(score float64, cur bool) string {
	st, g := m.st, m.g
	n := int(math.Round(score * 5))
	return st.on(st.accent, cur).Render(strings.Repeat(g.barOn, n)) + st.on(st.border, cur).Render(strings.Repeat(g.barOff, 5-n))
}

// signal is a K or S: the letter when that search found the term, a dot
// when not (glyph and color, never color alone).
func (m *Model) signal(letter string, rank int, cur bool) string {
	st := m.st
	if rank > 0 {
		return st.on(st.accent, cur).Render(letter)
	}
	return st.on(st.muted, cur).Render(m.g.dot)
}

// resultLines are the hits, scrolled to keep the cursor (and its why)
// in view.
func (m *Model) resultLines(iw, vh int) []string {
	st, g := m.st, m.g
	s := &m.sch
	focused := s.focus == sSearch
	var why []string
	if s.why && s.cursor < len(s.res) && s.sel != "" {
		why = m.whyLines(s.res[s.cursor], iw)
	}
	if s.cursor < s.offset {
		s.offset = s.cursor
	}
	if over := s.cursor + 1 + len(why) - (s.offset + vh); over > 0 {
		s.offset = min(s.offset+over, s.cursor)
	}
	var out []string
	for i := s.offset; i < len(s.res) && len(out) < vh; i++ {
		h := s.res[i]
		cur := focused && i == s.cursor && s.sel != ""
		mk := st.on(st.text, cur).Render("  ")
		name := st.on(st.text, cur).Render(m.dbText(h.Label))
		if i == s.cursor && s.sel != "" {
			mk = st.on(st.accent, cur).Render(fit(g.cursor, 2, ""))
			name = st.on(st.bold, cur).Render(m.dbText(h.Label))
		}
		if h.Section == "pending" {
			name += st.on(st.warning, cur).Render(" pending")
		}
		if h.Kind == "property" {
			name = st.on(st.muted, cur).Render(".") + name
		}
		parent := st.on(st.muted, cur).Render(m.dbText(h.Parent)) + st.on(st.text, cur).Render(" ")
		if iw < 40 {
			parent = "" // the name needs the room
		}
		right := parent + m.scoreBar(h.Score, cur) + st.on(st.text, cur).Render(" ") +
			m.signal("K", h.KeywordRank, cur) + st.on(st.text, cur).Render(" ") + m.signal("S", h.SemanticRank, cur) + st.on(st.text, cur).Render(" ")
		if s.suggested {
			right = parent + m.scoreBar(h.Score, cur) + st.on(st.text, cur).Render(" ")
		}
		out = append(out, m.row(mk+name, right, iw, cur))
		if i == s.cursor {
			out = append(out, why...)
		}
	}
	return out[:min(len(out), vh)]
}

// whyLines explain the focused hit: the matched keyword terms, each
// search's rank and the closest sentence, matched words highlighted.
func (m *Model) whyLines(h core.SchemaHit, iw int) []string {
	st, g := m.st, m.g
	var parts []string
	if len(h.MatchedTerms) > 0 {
		parts = append(parts, "keyword "+strings.Join(h.MatchedTerms, ", "))
	} else if h.KeywordRank == 0 {
		parts = append(parts, "no keyword match")
	}
	if h.KeywordRank > 0 {
		parts = append(parts, "K #"+strconv.Itoa(h.KeywordRank))
	}
	if h.SemanticRank > 0 {
		parts = append(parts, "S #"+strconv.Itoa(h.SemanticRank))
	}
	if len(h.Signals) > 0 && h.Signals[0] == "exact" {
		parts = append(parts, "exact name")
	}
	out := []string{"    " + st.muted.Render(fitStyled(oneLine("why: "+strings.Join(parts, " "+g.dot+" ")), iw-5, g.ellipsis))}
	if h.ClosestSentence != "" {
		for i, l := range wrap(m.g.text(`"`+h.ClosestSentence+`"`), iw-6) {
			if i == 2 {
				break
			}
			out = append(out, "    "+m.highlight(l, h.MatchedTerms))
		}
	}
	return out
}

// highlight draws a line with the matched words in the accent.
func (m *Model) highlight(line string, words []string) string {
	st := m.st
	var b strings.Builder
	word := strings.Builder{}
	flush := func() {
		w := word.String()
		word.Reset()
		if w == "" {
			return
		}
		for _, x := range words {
			if strings.EqualFold(w, x) {
				b.WriteString(st.accent.Underline(!st.r.mono).Bold(st.r.mono).Render(w))
				return
			}
		}
		b.WriteString(st.text.Render(w))
	}
	for _, r := range line {
		if isWordRune(r) {
			word.WriteRune(r)
			continue
		}
		flush()
		b.WriteString(st.text.Render(string(r)))
	}
	flush()
	return b.String()
}

func isWordRune(r rune) bool {
	return r == '_' || (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r > 0x7f
}

// hierLines are the hierarchy panel's rows.
func (m *Model) hierLines(iw int) []string {
	st, g := m.st, m.g
	s := &m.sch
	rows := m.hierRows()
	if len(rows) == 0 {
		switch {
		case s.hierFor == "":
			return []string{" " + st.muted.Render("Pick a term in [1].")}
		case s.loading[s.hierFor] > 0:
			return []string{" " + st.muted.Render("Loading"+g.ellipsis)}
		}
		return []string{" " + st.muted.Render("No hierarchy for "+oneLine(s.hierFor)+".")}
	}
	focused := s.focus == sHier
	var out []string
	for i, r := range rows {
		cur := focused && i == s.hCursor
		lead := ""
		if r.depth > 0 {
			lead = pad(2*(r.depth-1)) + g.branch
		}
		label := st.on(st.text, cur).Render(m.dbText(r.label))
		if r.self {
			label = st.on(st.bold, cur).Render(m.dbText(r.label))
		}
		mk := st.on(st.text, cur).Render("  ")
		if focused && i == s.hCursor {
			mk = st.on(st.accent, cur).Render(fit(g.cursor, 2, ""))
		}
		out = append(out, m.row(mk+st.on(st.muted, cur).Render(lead)+label, "", iw, cur))
	}
	return out
}

func (m *Model) hierPanel(w, h int) []string {
	s := &m.sch
	lines := m.hierLines(w - 2)
	right := ""
	if t := s.terms[s.hierFor].tree; t != nil {
		subs := 0
		for _, d := range t.Descendants {
			if d.Depth == 1 {
				subs++
			}
		}
		right = fmt.Sprintf("%d sub", subs)
		if len(t.Ancestors) > 1 {
			right += fmt.Sprintf(" %s %d paths", m.g.dot, len(t.Ancestors))
		}
	}
	vh := h - 2
	if s.hCursor < s.hOffset {
		s.hOffset = s.hCursor
	}
	if vh > 0 && s.hCursor >= s.hOffset+vh {
		s.hOffset = s.hCursor - vh + 1
	}
	if len(m.hierRows()) > 0 {
		lines = lines[min(s.hOffset, len(lines)):]
	}
	return panel{title: " [2] Hierarchy ", right: right, lines: lines, focused: s.focus == sHier}.render(m.st, m.g, w, h)
}

// projectLines are the In this project rows: a term and what maps to it.
func (m *Model) projectLines(iw int) []string {
	st, g := m.st, m.g
	s := &m.sch
	rows := m.projectRows()
	if len(rows) == 0 {
		return []string{" " + st.muted.Render(g.text("Nothing mapped yet "+g.dash+" m maps an object."))}
	}
	focused := s.focus == sProject
	var out []string
	for i, r := range rows {
		cur := focused && i == s.pCursor
		mk := st.on(st.text, cur).Render("  ")
		if focused && i == s.pCursor {
			mk = st.on(st.accent, cur).Render(fit(g.cursor, 2, ""))
		}
		users := r.users[0]
		if n := len(r.users) - 1; n > 0 {
			users += fmt.Sprintf(" +%d", n)
		}
		right := st.on(st.success, cur).Render(g.mapped+" ") + st.on(st.text, cur).Render(oneLine(users)+" ")
		idStyle := st.link
		if r.field {
			idStyle = st.muted
		}
		out = append(out, m.row(mk+st.on(idStyle, cur).Render(oneLine(r.id)), right, iw, cur))
	}
	return out
}

func (m *Model) projectPanel(w, h int) []string {
	s := &m.sch
	rows := m.projectRows()
	types := 0
	for _, r := range rows {
		if !r.field {
			types++
		}
	}
	lines := m.projectLines(w - 2)
	vh := h - 2
	if s.pCursor < s.pOffset {
		s.pOffset = s.pCursor
	}
	if vh > 0 && s.pCursor >= s.pOffset+vh {
		s.pOffset = s.pCursor - vh + 1
	}
	if len(rows) > 0 {
		lines = lines[min(s.pOffset, len(lines)):]
	}
	return panel{title: " [3] In this project ", right: fmt.Sprintf("%d mapped", types), lines: lines, focused: s.focus == sProject}.render(m.st, m.g, w, h)
}

// schemaMain is the main pane: a form, the mapping view, or the focused
// term's tabs.
func (m *Model) schemaMain(w, h int) []string {
	st, g := m.st, m.g
	s := &m.sch
	iw, ih := w-2, h-2
	focused := s.focus == focusMain
	if m.form != nil && !m.form.row {
		var lines []string
		for _, l := range m.form.render(st, g, iw-2) {
			lines = append(lines, " "+l)
		}
		return panel{lines: lines, focused: true}.render(st, g, w, h)
	}
	if s.batch.on {
		return panel{lines: m.batchLines(iw, ih), focused: focused}.render(st, g, w, h)
	}
	if s.mapv.on {
		return panel{lines: m.mappingLines(iw, ih), focused: focused}.render(st, g, w, h)
	}
	id := m.focusTerm()
	if id == "" {
		var lines []string
		switch {
		case s.status == dbMissing:
			lines = []string{" " + st.muted.Render("No database: domainforge db pull installs it.")}
		default:
			lines = []string{" " + st.muted.Render("The focused term's definition, properties and users show here."),
				"", " " + st.muted.Render(g.text("enter focuses it "+g.dot+" [ ] switch tabs "+g.dot+" o opens it on schema.org"))}
		}
		return panel{lines: lines, focused: focused}.render(st, g, w, h)
	}
	head := m.termHeader(id, iw)
	tabs := m.schemaTabRow(iw)
	content := m.schemaTabContent(id, iw, ih-4)
	lines := []string{head, m.crumbs(id, iw), tabs, st.border.Render(strings.Repeat(g.h, iw))}
	strip := m.schemaStrip(iw)
	avail := ih - len(lines) - len(strip)
	if len(strip) > 0 {
		avail--
	}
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

// schemaStrip is the last command's problems, as in Domain.
func (m *Model) schemaStrip(iw int) []string {
	st, g := m.st, m.g
	var out []string
	for _, p := range m.opProbs {
		if p.Severity == contract.SeverityInfo {
			continue
		}
		gl, s := g.warn, st.warning
		if p.Severity == contract.SeverityError {
			gl, s = g.errG, st.er
		}
		out = append(out, " "+fitStyled(s.Render(g.text(oneLine(gl+" "+p.Message))), iw-2, g.ellipsis))
		if len(out) == 2 {
			break
		}
	}
	return out
}

// termHeader: label, kind, section and whether for: is mapped to it.
func (m *Model) termHeader(id string, iw int) string {
	st, g := m.st, m.g
	s := &m.sch
	left := st.bold.Render(m.dbText(m.termLabel(id))) + "  " + st.accent.Render(oneLine(m.termKind(id)))
	t := s.terms[id]
	if t.show != nil && t.show.Section == "pending" {
		left += "  " + st.warning.Render("pending")
	}
	if s.loading[id] > 0 {
		left += "  " + st.accent.Render(m.spinGlyph())
	}
	if _, o := m.objectByRef(s.forRef); o != nil && deref(o.Schema) == id {
		left += "  " + st.success.Render(g.mapped+" "+s.forRef)
	}
	return " " + fitStyled(left, iw-1, g.ellipsis)
}

// crumbs is the parent chain: Thing › Intangible › Order, and what the
// mapping is for.
func (m *Model) crumbs(id string, iw int) string {
	st, g := m.st, m.g
	s := &m.sch
	var chain []string
	if t := s.terms[id].tree; t != nil {
		if len(t.Ancestors) > 0 {
			for _, a := range t.Ancestors[0] {
				chain = append(chain, a.Label)
			}
		}
		chain = append(chain, t.Term.Label)
	}
	line := m.dbText(strings.Join(chain, " "+g.crumb+" "))
	if s.forRef != "" {
		if line != "" {
			line += " " + g.dot + " "
		}
		line += "for " + s.forRef
	}
	return " " + st.muted.Render(fitStyled(line, iw-1, g.ellipsis))
}

func (m *Model) schemaTabRow(iw int) string {
	st, g := m.st, m.g
	var parts []string
	for i, t := range m.schemaTabs() {
		if i == m.schemaTab() {
			parts = append(parts, st.activeTab.Render(" "+t+" "))
		} else {
			parts = append(parts, st.muted.Render(" "+t+" "))
		}
	}
	m.tabSpans = spans(0, parts, 1)
	return " " + fitStyled(strings.Join(parts, " "), iw-1, g.ellipsis)
}

func (m *Model) schemaTabContent(id string, iw, ih int) []string {
	st, g := m.st, m.g
	s := &m.sch
	t := s.terms[id]
	if t.show == nil {
		switch {
		case len(t.err) > 0:
			return []string{" " + st.er.Render(g.text(g.errG+" "+oneLine(t.err[0].Message)))}
		case s.status != dbReady:
			return []string{" " + st.muted.Render("No database.")}
		}
		return []string{" " + st.muted.Render("Loading"+g.ellipsis)}
	}
	var lines []string
	switch m.curSchemaTab() {
	case "Definition":
		lines = m.definition(t, iw)
	case "Properties":
		lines = m.propertiesTab(t, iw)
	case "Examples":
		lines = []string{" " + st.muted.Render("No examples in this database."),
			"", " " + st.muted.Render(fitStyled("DomainForge's schema.org database holds terms, not schema.org's JSON-LD examples.", iw-2, g.ellipsis)),
			" " + st.muted.Render(g.text("o opens "+id+" on schema.org, examples included."))}
	case "Used by":
		lines = m.usedBy(id)
	case "Domain/Range":
		lines = m.domainRange(t, id, iw)
	}
	s.scroll = min(s.scroll, max(len(lines)-max(ih, 0), 0))
	return lines[s.scroll:]
}

func (m *Model) definition(t termInfo, iw int) []string {
	st, g := m.st, m.g
	d := t.show
	var lines []string
	if d.Description == "" {
		lines = append(lines, " "+st.muted.Render("No description."))
	}
	for _, l := range wrap(g.text(d.Description), iw-2) {
		lines = append(lines, " "+st.text.Render(l))
	}
	lines = append(lines, "")
	if d.SupersededBy != "" {
		lines = append(lines, m.kv("Superseded", st.warning.Render(g.warn+" use "+oneLine(d.SupersededBy))))
	}
	var parents []string
	for _, p := range d.Parents {
		parents = append(parents, p.Label)
	}
	if len(parents) > 0 {
		lines = append(lines, m.kv("Parents", st.text.Render(m.dbText(strings.Join(parents, ", ")))))
	}
	if tr := t.tree; tr != nil {
		label := "Subtypes"
		if d.Kind == "property" {
			label = "Subprops"
		}
		lines = append(lines, m.kv(label, st.text.Render(strconv.Itoa(countDepth1(tr)))))
	}
	section := st.text.Render(oneLine(d.Section))
	if d.Section == "pending" {
		section = st.warning.Render("pending") + st.muted.Render(" (a proposal, not yet in core)")
	}
	lines = append(lines, m.kv("Section", section))
	if d.Kind == "property" {
		lines = append(lines, m.kv("Expected", st.text.Render(m.dbText(refLabels(d.Range, " | ")))),
			m.kv("Defined on", st.text.Render(m.dbText(refLabels(d.Domain, ", ")))))
	} else {
		own, inh := len(d.Properties), 0
		for _, in := range d.Inherited {
			inh += len(in.Properties)
		}
		lines = append(lines, m.kv("Properties", st.text.Render(fmt.Sprintf("%d own, %d inherited ([ ] Properties)", own, inh))))
	}
	if len(d.Members) > 0 {
		lines = append(lines, m.kv("Members", st.text.Render(m.dbText(refLabels(d.Members, ", ")))))
	}
	return append(lines, m.kv("schema.org", st.link.Render("https://schema.org/"+strings.TrimPrefix(d.ID, "schema:"))+st.muted.Render("  o opens it")))
}

func countDepth1(t *core.SchemaTreeOut) int {
	n := 0
	for _, d := range t.Descendants {
		if d.Depth == 1 {
			n++
		}
	}
	return n
}

func refLabels(rs []core.TermRef, sep string) string {
	out := make([]string, 0, len(rs))
	for _, r := range rs {
		out = append(out, r.Label)
	}
	if len(out) == 0 {
		return "-"
	}
	return strings.Join(out, sep)
}

func shortIDs(ids []string, sep string) string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, strings.TrimPrefix(id, "schema:"))
	}
	return strings.Join(out, sep)
}

// propertiesTab lists own then inherited properties with their expected
// types, filtered by / (the filter matches the name or a type).
func (m *Model) propertiesTab(t termInfo, iw int) []string {
	st, g := m.st, m.g
	s := &m.sch
	q := strings.ToLower(s.propF.String())
	pw := max(min(iw*35/100, 28), 10)
	head := " " + st.muted.Render(fit("Property", pw, "")+"  Expected type")
	lines := []string{}
	if s.propEd || q != "" {
		filter := st.warning.Render("/" + oneLine(s.propF.String()))
		if s.propEd {
			filter += st.warning.Render("_")
		}
		lines = append(lines, " "+filter)
	}
	lines = append(lines, head)
	group := func(title string, ps []core.PropertyRef) {
		var rows []string
		for _, p := range ps {
			rng := shortIDs(p.Range, " | ")
			if q != "" && !strings.Contains(strings.ToLower(p.Label+" "+rng), q) {
				continue
			}
			rows = append(rows, " "+st.text.Render(fit(m.dbText(p.Label), pw, g.ellipsis))+"  "+st.muted.Render(fitStyled(m.dbText(rng), iw-pw-4, g.ellipsis)))
		}
		if len(rows) > 0 {
			lines = append(lines, " "+st.bold.Render(m.dbText(title)))
			lines = append(lines, rows...)
		}
	}
	group("Own", t.show.Properties)
	for _, in := range t.show.Inherited {
		group("From "+in.From.Label, in.Properties)
	}
	if len(lines) == 1+boolInt(s.propEd || q != "") {
		lines = append(lines, " "+st.muted.Render("No properties"+map[bool]string{true: " match", false: ""}[q != ""]+"."))
	}
	return lines
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// usedBy lists the project objects mapped to the type.
func (m *Model) usedBy(id string) []string {
	st, g := m.st, m.g
	var lines []string
	for _, c := range m.snap.doc.Contexts {
		for _, o := range c.Objects {
			if deref(o.Schema) == id {
				gl, _ := g.kind(deref(o.Kind))
				lines = append(lines, "   "+st.accent.Render(gl)+" "+st.link.Render(oneLine(objRef(c, o))))
			}
		}
	}
	if len(lines) == 0 {
		msg := "No object is mapped to " + id + " yet."
		if m.sch.forRef != "" {
			msg += " m maps " + m.sch.forRef + " to it."
		}
		return []string{" " + st.muted.Render(oneLine(msg))}
	}
	return append([]string{" " + st.bold.Render("Mapped from")}, lines...)
}

// domainRange is a property's types: those it is defined on, those its
// values take, and the fields mapped to it.
func (m *Model) domainRange(t termInfo, id string, iw int) []string {
	st := m.st
	d := t.show
	lines := []string{" " + st.bold.Render("Defined on")}
	for _, r := range d.Domain {
		lines = append(lines, "   "+st.text.Render(m.dbText(r.Label)))
	}
	if len(d.Domain) == 0 {
		lines = append(lines, "   "+st.muted.Render("-"))
	}
	lines = append(lines, "", " "+st.bold.Render("Expected types"))
	for _, r := range d.Range {
		lines = append(lines, "   "+st.text.Render(m.dbText(r.Label))+st.muted.Render("  "+r.Kind))
	}
	if len(d.Range) == 0 {
		lines = append(lines, "   "+st.muted.Render("-"))
	}
	var used []string
	for _, c := range m.snap.doc.Contexts {
		for _, o := range c.Objects {
			for _, f := range o.Fields {
				if deref(f.Schema) == id {
					used = append(used, objRef(c, o)+"."+f.Name)
				}
			}
		}
	}
	lines = append(lines, "", " "+st.bold.Render("Mapped from"))
	if len(used) == 0 {
		lines = append(lines, "   "+st.muted.Render("no field yet"))
	}
	for _, u := range used {
		lines = append(lines, "   "+st.link.Render(fitStyled(oneLine(u), iw-4, m.g.ellipsis)))
	}
	return lines
}

// mappingLines is the two-column mapping view: the object's fields, and
// for each the property it maps to or the best suggestion, with its
// confidence and the relation its expected type offers.
func (m *Model) mappingLines(iw, ih int) []string {
	st, g := m.st, m.g
	s := &m.sch
	v := &s.mapv
	id := v.typ
	lines := []string{
		" " + fitStyled(st.bold.Render(m.dbText(m.termLabel(id)))+"  "+st.muted.Render("mapping "+v.obj), iw-1, g.ellipsis),
		m.crumbs(id, iw),
		" " + st.activeTab.Render(" Fields "+g.arrow+" properties ") + st.muted.Render("  "+g.mapped+" "+id),
		st.border.Render(strings.Repeat(g.h, iw)),
	}
	switch {
	case len(v.err) > 0:
		return append(lines, " "+st.er.Render(g.text(g.errG+" "+oneLine(v.err[0].Message))))
	case v.loading && len(v.fields) == 0:
		return append(lines, " "+st.muted.Render("Scoring "+v.obj+"'s fields against "+id+g.ellipsis))
	case len(v.fields) == 0:
		return append(lines, " "+st.muted.Render(v.obj+" has no fields yet: add them in Domain (Fields tab, n)."))
	}
	wide := iw >= 70
	cw := mapColumns(iw, wide)
	sp := "  "
	hdr := fit("", 4, "") + fit("Field", cw[0], "") + sp
	if wide {
		hdr += fit("Type", cw[1], "") + sp
	}
	hdr += fit("Property", cw[2], "") + sp
	if wide {
		hdr += fit("Expects", cw[3], "") + sp
	}
	hdr += fmt.Sprintf("%5s", "Match")
	if wide {
		hdr += sp + "Relation"
	}
	lines = append(lines, " "+st.muted.Render(hdr))
	focused := s.focus == focusMain
	mapped, custom := 0, 0
	var rows []string
	for i := range v.fields {
		f := &v.fields[i]
		if f.Schema != "" {
			mapped++
		}
		if f.Custom {
			custom++
		}
		rows = append(rows, m.mapRow(f, i, cw, wide, focused, iw))
	}
	foot := m.mapFooter(mapped, custom, iw)
	vh := max(ih-len(lines)-len(foot), 1)
	if v.row < v.offset {
		v.offset = v.row
	}
	if v.row >= v.offset+vh {
		v.offset = v.row - vh + 1
	}
	rows = rows[min(v.offset, len(rows)):]
	if len(rows) > vh {
		rows = rows[:vh]
	}
	lines = append(lines, rows...)
	for len(lines) < ih-len(foot) {
		lines = append(lines, "")
	}
	return append(lines, foot...)
}

// mapColumns are the mapping table's widths: field, type, property,
// expected type (match is 5, relation takes the rest).
func mapColumns(iw int, wide bool) [4]int {
	rest := iw - 1 - 4 - 5 - 2*2
	if !wide {
		return [4]int{max(rest*45/100, 6), 0, max(rest-rest*45/100, 6), 0}
	}
	rest -= 3 * 2
	return [4]int{rest * 17 / 100, rest * 15 / 100, rest * 22 / 100, rest * 22 / 100}
}

func (m *Model) mapRow(f *core.FieldSuggestion, i int, cw [4]int, wide, focused bool, iw int) string {
	st, g := m.st, m.g
	v := &m.sch.mapv
	cur := focused && i == v.row
	on := func(s lipgloss.Style) lipgloss.Style { return st.on(s, cur) }
	check := on(st.muted).Render("[ ] ")
	switch {
	case v.failed[f.Field] != "":
		check = on(st.er).Render("[" + g.errG + "] ")
	case f.Schema != "":
		check = on(st.success).Render("[" + g.check + "] ")
	case f.Custom:
		check = on(st.warning).Render("[-] ")
	}
	if g.ascii || width(check) != 4 {
		check = fit(check, 4, "")
	}
	name := on(st.bold).Render(fit(oneLine(f.Field), cw[0], g.ellipsis))
	c := v.candidate(f)
	prop, rng, score := on(st.muted).Render(fit(g.dash, cw[2], "")), "", on(st.muted).Render(fmt.Sprintf("%5s", ""))
	switch {
	case f.Custom:
		prop = on(st.warning).Render(fit("custom", cw[2], g.ellipsis))
	case f.Schema != "" && (c == nil || c.ID == f.Schema):
		prop = on(st.success).Render(fit(oneLine(strings.TrimPrefix(f.Schema, "schema:")), cw[2], g.ellipsis))
	case c != nil:
		style := st.text
		if c.Score < acceptFloor {
			style = st.muted
		}
		label := c.Label
		if f.Schema != "" {
			label += " (" + g.mapped + " " + strings.TrimPrefix(f.Schema, "schema:") + ")"
		}
		prop = on(style).Render(fit(m.dbText(label), cw[2], g.ellipsis))
	}
	if c != nil {
		rng = shortIDs(c.Range, " | ")
		sc := on(st.muted)
		if c.Score >= acceptFloor {
			sc = on(st.text)
		}
		score = sc.Render(fmt.Sprintf("%5.2f", c.Score))
	}
	sp := on(st.text).Render("  ")
	lead := on(st.text).Render(" ")
	if focused && i == v.row {
		lead = on(st.accent).Render(fit(g.cursor, 1, "")) // visible without color too
	}
	line := lead + check + name + sp
	if wide {
		typ := oneLine(f.Type)
		if f.Identity {
			typ += " id"
		}
		line += on(st.muted).Render(fit(typ, cw[1], g.ellipsis)) + sp
	}
	line += prop + sp
	if wide {
		line += on(st.muted).Render(fit(m.dbText(rng), cw[3], g.ellipsis)) + sp
	}
	line += score
	if wide {
		rel := ""
		if t := m.relation(v.obj, f, c); t != "" && t != f.Type {
			rel = g.arrow + " " + t
		}
		if msg := v.failed[f.Field]; msg != "" {
			rel = g.errG + " " + msg
			line += sp + on(st.er).Render(fitStyled(oneLine(rel), max(iw-width(line)-3, 0), g.ellipsis))
		} else {
			line += sp + on(st.accent).Render(fitStyled(rel, max(iw-width(line)-3, 0), g.ellipsis))
		}
	}
	if cur {
		line += on(st.text).Render(pad(iw - width(line)))
	}
	return line
}

// mapFooter is the focused row's detail (all of it, for narrow panes) and
// the tally: unmapped fields are fine, never problems.
func (m *Model) mapFooter(mapped, custom, iw int) []string {
	st, g := m.st, m.g
	v := &m.sch.mapv
	var out []string
	if f := v.field(); f != nil {
		parts := []string{f.Field}
		c := v.candidate(f)
		if c != nil {
			n := 0
			for i := range f.Candidates {
				if f.Candidates[i].ID == c.ID {
					n = i + 1
				}
			}
			parts = append(parts, fmt.Sprintf("%s %s (%s) %.2f", g.arrow, c.ID, shortIDs(c.Range, " | "), c.Score),
				fmt.Sprintf("candidate %d/%d", n, len(f.Candidates)))
			if t := m.relation(v.obj, f, c); t != "" && t != f.Type {
				parts = append(parts, "r: type "+t)
			}
		} else if len(f.Candidates) == 0 && f.Schema == "" {
			parts = append(parts, "no property suggested; . marks it custom")
		}
		if msg := v.failed[f.Field]; msg != "" {
			parts = append(parts, g.errG+" "+msg)
		}
		out = append(out, " "+st.muted.Render(fitStyled(m.dbText(strings.Join(parts, " "+g.dot+" ")), iw-2, g.ellipsis)))
	}
	tally := fmt.Sprintf("%d of %d fields mapped", mapped, len(v.fields))
	if custom > 0 {
		tally += fmt.Sprintf(" %s %d left as custom, which is fine", g.dot, custom)
	}
	if v.loading {
		tally += " " + m.spinGlyph()
	}
	out = append(out, m.schemaStrip(iw)...)
	out = append(out, " "+st.text.Render(fitStyled(tally, iw-2, g.ellipsis)))
	hint := fmt.Sprintf("space accept %s a accept all %s %.1f %s . custom %s ←→ candidates %s r relate %s esc %s",
		g.dot, "≥", acceptFloor, g.dot, g.dot, g.dot, g.dot, m.schemaBack())
	if g.ascii {
		hint = strings.ReplaceAll(hint, "≥", ">=")
	}
	return append(out, " "+st.muted.Render(fitStyled(g.text(hint), iw-2, g.ellipsis)))
}

// schemaChip is the header's database chip: schema.org version and
// whether semantic search is on.
func (m *Model) schemaChip() string {
	st, g := m.st, m.g
	s := &m.sch
	switch s.status {
	case dbMissing:
		return st.warning.Render(g.warn + " no schema.org database")
	}
	if s.version == "" && s.sem == semUnknown {
		return ""
	}
	v := "schema.org"
	if s.version != "" {
		v += " " + oneLine(s.version)
	}
	switch s.sem {
	case semOn:
		return st.muted.Render(v+" "+g.dot+" ") + st.success.Render("semantic on")
	case semOff:
		return st.muted.Render(v+" "+g.dot+" ") + st.warning.Render("semantic off")
	}
	return st.muted.Render(v)
}

// schemaHints are the footer's keys in Schema.
// schemaBack is what esc does in the mapping view: back to Domain right
// after s opened Schema from there, else back to Schema's lists.
func (m *Model) schemaBack() string {
	if m.sch.back {
		return "back to Domain"
	}
	return "back"
}

func (m *Model) schemaHints() []hint {
	s := &m.sch
	switch {
	case s.focus == focusMain && s.batch.on:
		return []hint{{key: "space", label: "map", write: true}, {key: m.g.text("←→"), label: "candidate"}, {key: "j/k", label: "select"}, {key: "b", label: "scope"}, {key: "y", label: "copy ref"}, {key: "esc", label: "back"}}
	case s.focus == focusMain && s.mapv.on:
		return []hint{{key: "space", label: "accept", write: true}, {key: "a", label: "accept all", write: true}, {key: ".", label: "custom", write: true}, {key: m.g.text("←→"), label: "candidate"}, {key: "r", label: "relate", write: true}, {key: "esc", label: m.schemaBack()}}
	case s.focus == focusMain:
		h := []hint{{key: "[ ]", label: "tabs"}, {key: "j/k", label: "scroll"}, {key: "m", label: "map", write: true}, {key: "c", label: "create object", write: true}, {key: "o", label: "schema.org"}}
		if m.curSchemaTab() == "Properties" {
			h = append(h, hint{key: "/", label: "filter"})
		}
		return append(h, hint{key: "esc", label: "back"})
	}
	h := []hint{{key: "/", label: "query"}, {key: "enter", label: "open"}, {key: "m", label: "map", write: true}, {key: "w", label: "why matched"}, {key: "c", label: "create object", write: true}, {key: "b", label: "suggest all"}, {key: "p", label: "pending"}, {key: "o", label: "schema.org"}}
	if s.forRef != "" && s.back {
		h = append(h, hint{key: "esc", label: "back to " + s.forRef})
	}
	return append(h, hint{key: "y", label: "copy id"}, hint{key: "R", label: "recheck"})
}

// schemaHelp is the help overlay's Schema section, with the fix for
// semantic search when it is off.
func (m *Model) schemaHelp() []string {
	st, g := m.st, m.g
	s := &m.sch
	lines := []string{" " + st.bold.Render("Schema") + st.muted.Render("  (g s; s on an object in Domain)")}
	for _, kv := range [][2]string{
		{"/ or i", "edit the query (results follow as you type)"},
		{"w", "why matched: keyword terms and the closest sentence"},
		{"p", "include pending terms"},
		{"m", "map the object to the type, then its fields"},
		{"c", "create a domain object from the type"},
		{"b", "suggest mappings for a context or every one (space maps a row)"},
		{"o", "open the term on schema.org"},
		{"space a . r", "mapping view: accept, accept all, custom, relate"},
	} {
		lines = append(lines, "   "+st.key.Render(fit(kv[0], 11, ""))+st.text.Render(g.text(kv[1])))
	}
	lines = append(lines, "   "+st.muted.Render("Query prefixes: k: keyword, s: semantic, type: prop: scope, sub:Type one branch."))
	switch {
	case s.status == dbMissing:
		lines = append(lines, "   "+st.warning.Render(g.text(g.warn+" No database: domainforge db pull, then R.")))
	case s.sem == semOff:
		lines = append(lines, "   "+st.warning.Render(g.text(g.warn+" Semantic search is off; keyword search still works.")))
		for _, l := range wrap(s.semMsg, 80) {
			lines = append(lines, "     "+st.muted.Render(g.text(l)))
		}
		fix := "domainforge embed status shows why; set embed.url to an embeddings server"
		if s.semHint != "" {
			fix = s.semHint + "; domainforge embed status shows why"
		}
		for _, l := range wrap("fix: "+fix, 80) {
			lines = append(lines, "     "+st.text.Render(l))
		}
	}
	return append(lines, "")
}

// pendingHidden is how many pending terms the last search left out.
func (m *Model) pendingHidden() int {
	for _, p := range m.sch.probs {
		if p.Code == "search.pending_hidden" {
			var n int
			if _, err := fmt.Sscanf(p.Message, "%d", &n); err == nil {
				return n
			}
			return 1
		}
	}
	return 0
}
