//go:build !js

package tui

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"charm.land/lipgloss/v2"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/diff"
	"github.com/SandwichLabs/domainforge/internal/gen"
)

var genPanelTitles = [numGenPanels]string{"Targets", "Outputs", "History"}

// generateBody draws Generate: Targets, Outputs and History on the left,
// the focused output's diff (or preview, trace, lint, settings) on the
// right.
func (m *Model) generateBody(w, h, y int) []string {
	if m.snap.state != stateReady {
		return m.stateBody(w, h)
	}
	gw := &m.gw
	gw.setHits = nil
	m.rects = [5]rect{}
	defer m.generateHits()
	if m.single() || m.screen == screenFull {
		m.rects[gw.focus] = rect{0, y, w, h}
		if gw.focus == focusMain {
			return m.genMain(w, h)
		}
		return m.genPanel(gw.focus, w, h)
	}
	lw := m.leftWidth(w)
	var hs [numGenPanels]int
	n := len(gw.targets)
	if len(gw.targetsErr) > 0 {
		n = len(gw.cfg) + 1 // gen settings' targets, then the error
	}
	hs[gTargets] = min(max(n, 1)+2, h/3)
	hs[gHistory] = min(max(len(gw.history), 1)+2, h/4)
	if gw.focus == gHistory {
		hs[gHistory] = min(max(len(gw.history), 1)+2, h/2)
	}
	hs[gOutputs] = max(h-hs[gTargets]-hs[gHistory], 3)
	var left []string
	for p := range hs {
		m.rects[p] = rect{0, y + len(left), lw, max(min(hs[p], h-len(left)), 0)}
		left = append(left, m.genPanel(p, lw, hs[p])...)
	}
	m.rects[focusMain] = rect{lw, y, w - lw, h}
	return hjoin(left[:min(len(left), h)], m.genMain(w-lw, h))
}

func (m *Model) genPanel(p, w, h int) []string {
	switch p {
	case gTargets:
		return m.targetsPanel(w, h)
	case gOutputs:
		return m.outputsPanel(w, h)
	}
	return m.historyPanel(w, h)
}

// window keeps cursor in view of h rows: the offset to draw from.
func window(cursor, off, n, h int) int {
	if h <= 0 {
		return 0
	}
	if cursor < off {
		off = cursor
	}
	if cursor >= off+h {
		off = cursor - h + 1
	}
	return min(max(off, 0), max(n-h, 0))
}

func (m *Model) panelTitle(p int, busy bool) string {
	t := "[" + strconv.Itoa(p+1) + "] " + genPanelTitles[p]
	if busy {
		t = m.spinGlyph() + " " + t
	}
	return " " + t + " "
}

func (m *Model) targetsPanel(w, h int) []string {
	st, g := m.st, m.g
	gw := &m.gw
	iw := w - 2
	focused := gw.focus == gTargets
	var rows []string
	on := 0
	for i, t := range gw.targets {
		if t.Enabled {
			on++
		}
		cur := focused && i == gw.tCur
		box := "[ ]"
		if t.Enabled {
			box = "[x]"
		}
		name, _, _ := strings.Cut(t.Summary, ":")
		left := st.on(st.accent, cur).Render(box) + st.on(st.text, cur).Render(" "+oneLine(name)) +
			st.on(st.muted, cur).Render(" "+g.dot+" "+oneLine(t.Output))
		rows = append(rows, " "+m.row(left, m.stateWord(t.State, cur), iw-2, cur))
	}
	switch {
	case len(gw.targetsErr) > 0:
		// gen targets failed (gen: does not resolve): the targets as gen
		// settings read them, so [1] still reaches each one's Settings.
		rows = nil
		for i, t := range gw.cfg {
			cur := focused && i == gw.tCur
			box := "[ ]"
			if t.Enabled {
				box = "[x]"
			}
			name, _, _ := strings.Cut(t.Summary, ":")
			left := st.on(st.accent, cur).Render(box) + st.on(st.text, cur).Render(" "+oneLine(name))
			state := ""
			if slices.ContainsFunc(t.Keys, func(k core.GenSettingInfo) bool { return k.Problem != "" }) {
				state = st.on(st.er, cur).Render(g.errG + " settings")
			}
			rows = append(rows, " "+m.row(left, state, iw-2, cur))
		}
		rows = append(rows, " "+st.er.Render(fit(g.errG+" "+oneLine(gw.targetsErr[0].Message), iw-2, g.ellipsis)))
	case len(rows) == 0:
		rows = []string{" " + st.muted.Render("Loading the targets"+g.ellipsis)}
	}
	right := ""
	if len(gw.targets) > 0 {
		right = fmt.Sprintf("%d of %d on", on, len(gw.targets))
	}
	return panel{title: m.panelTitle(gTargets, gw.targetsBusy), right: right, lines: rows, focused: focused}.render(st, g, w, h)
}

// stateWord is a target's last-run state.
func (m *Model) stateWord(state string, cur bool) string {
	st := m.st
	switch state {
	case "up_to_date":
		return st.on(st.success, cur).Render("up to date")
	case "stale":
		return st.on(st.warning, cur).Render("stale")
	case "edited":
		return st.on(st.warning, cur).Render(m.g.warn + " edited")
	}
	return st.on(st.muted, cur).Render(oneLine(state))
}

// statusGlyph is an output's dry-run status: + new, ~ changed, = unchanged,
// − removed.
func (m *Model) fileGlyph(status string, cur bool) string {
	st, g := m.st, m.g
	switch status {
	case gen.StatusNew:
		return st.on(st.success, cur).Render("+")
	case gen.StatusChanged:
		return st.on(st.warning, cur).Render("~")
	case gen.StatusRemoved:
		return st.on(st.er, cur).Render(g.dropped)
	case gen.StatusStale:
		return st.on(st.warning, cur).Render("!")
	}
	return st.on(st.muted, cur).Render("=")
}

func (m *Model) outputsPanel(w, h int) []string {
	st, g := m.st, m.g
	gw := &m.gw
	iw := w - 2
	focused := gw.focus == gOutputs
	files := m.genFiles()
	var rows []string
	for _, f := range files {
		cur := f.Path == gw.outSel
		curBG := cur && (focused || gw.focus == focusMain)
		mark := " "
		if f.Edited {
			mark = st.on(st.warning, curBG).Render(g.warn)
		}
		left := m.fileGlyph(f.Status, curBG) + mark + st.on(st.text, curBG).Render(oneLine(f.Path))
		if cur && !focused {
			left = st.accent.Render(g.cursor) + left
		} else {
			left = " " + left
		}
		right := ""
		if f.Status == gen.StatusStale {
			right = st.on(st.muted, curBG).Render("stale")
		}
		if f.Added > 0 {
			right += st.on(st.success, curBG).Render("+" + strconv.Itoa(f.Added))
		}
		if f.Removed > 0 {
			if right != "" {
				right += st.on(lipgloss.NewStyle(), curBG).Render(" ")
			}
			right += st.on(st.er, curBG).Render(g.dropped + strconv.Itoa(f.Removed))
		}
		rows = append(rows, m.row(left, right, iw-1, curBG))
	}
	vh := h - 3
	legendText := "~ changed + new = unchanged " + g.dropped + " removed"
	if slices.ContainsFunc(files, func(f core.GenFile) bool { return f.Status == gen.StatusStale }) {
		legendText += " ! stale"
	}
	legend := st.muted.Render(g.text(legendText))
	switch {
	case len(gw.runErr) > 0:
		rows = nil
		for _, l := range wrap(g.errG+" "+gw.runErr[0].Message, iw-2) {
			rows = append(rows, " "+st.er.Render(g.text(l)))
		}
	case gw.run == nil:
		rows = []string{" " + st.muted.Render("Dry run"+g.ellipsis)}
	case len(files) == 0:
		rows = []string{" " + st.muted.Render("No target is enabled: space in [1] turns one on")}
	default:
		gw.oCur = max(gw.oCur, 0)
		off := window(gw.oCur, 0, len(rows), vh)
		rows = rows[off:]
	}
	if len(rows) > vh {
		rows = rows[:max(vh, 0)]
	}
	for len(rows) < vh {
		rows = append(rows, "")
	}
	rows = append(rows, " "+legend)
	title := m.panelTitle(gOutputs, gw.running)
	if gw.run != nil {
		what := "dry run"
		if gw.only != "" {
			what += " " + g.dot + " " + gw.only
		}
		title = strings.TrimSuffix(title, " ") + " " + g.dot + " " + what + " "
	}
	right := ""
	if len(files) > 0 {
		right = strconv.Itoa(gw.oCur+1) + "/" + strconv.Itoa(len(files))
	}
	return panel{title: title, right: right, lines: rows, focused: focused}.render(st, g, w, h)
}

func (m *Model) historyPanel(w, h int) []string {
	st, g := m.st, m.g
	gw := &m.gw
	iw := w - 2
	focused := gw.focus == gHistory
	var rows []string
	for i, e := range gw.history {
		cur := focused && i == gw.hCur
		left := st.on(st.muted, cur).Render(fit(oneLine(e.when), 4, "")) + st.on(st.accent, cur).Render(oneLine(e.sha)) + st.on(st.text, cur).Render("  "+oneLine(e.subject))
		rows = append(rows, " "+m.row(left, "", iw-2, cur))
	}
	if len(rows) == 0 {
		note := gw.histNote
		if note == "" {
			note = "Reading git log" + g.ellipsis
		}
		rows = []string{" " + st.muted.Render(oneLine(note))}
	} else {
		rows = rows[window(gw.hCur, 0, len(rows), h-2):]
	}
	return panel{title: m.panelTitle(gHistory, gw.histBusy), lines: rows, focused: focused}.render(st, g, w, h)
}

// genMain is the main pane: the focused output's header, tabs, the tab
// and, under Diff and Preview, the trace strip.
func (m *Model) genMain(w, h int) []string {
	st, g := m.st, m.g
	gw := &m.gw
	iw, ih := w-2, h-2
	focused := gw.focus == focusMain
	gw.setHits = nil
	if m.form != nil && !m.isGenSetForm() {
		var lines []string
		for _, l := range m.form.render(st, g, iw-2) {
			lines = append(lines, " "+l)
		}
		return panel{lines: lines, focused: true}.render(st, g, w, h)
	}
	f := m.genFile()
	head := m.genHead(f)
	if gw.running {
		head += "  " + st.accent.Render(m.spinGlyph())
	}
	lines := []string{" " + fitStyled(head, iw-1, g.ellipsis), " " + m.genTabRow(iw), st.border.Render(strings.Repeat(g.h, iw))}
	if r := m.blockReason(); r != "" {
		lines = append(lines, " "+st.er.Render(fitStyled(g.errG+" Writing is off: "+r, iw-2, g.ellipsis)))
	}
	strip := []string(nil)
	if gw.tab == tabDiff || gw.tab == tabPreview {
		strip = []string{st.border.Render(strings.Repeat(g.h, iw)), m.traceStrip(iw)}
	}
	avail := max(ih-len(lines)-len(strip), 0)
	var body []string
	switch {
	case gw.tab == tabSettings:
		// The rows come from gen settings, not the dry run: they show
		// (and repair) a gen: section the dry run fails on.
		body = m.settingsBody(iw, avail, len(lines))
	case gw.run == nil && len(gw.runErr) > 0:
		for _, p := range gw.runErr {
			for _, l := range wrap(g.errG+" "+p.Message, iw-3) {
				body = append(body, " "+st.er.Render(g.text(l)))
			}
		}
	case gw.run == nil:
		body = []string{" " + st.muted.Render("Running the dry run"+g.ellipsis)}
	default:
		switch gw.tab {
		case tabDiff:
			body = m.diffView(f, iw, avail)
		case tabPreview:
			body = m.previewView(iw, avail)
		case tabTrace:
			body = m.traceView(iw)
		case tabLint:
			body = m.lintView(iw, avail)
		}
	}
	if len(body) > avail {
		body = body[:avail]
	}
	lines = append(lines, body...)
	if len(strip) > 0 {
		for len(lines) < ih-len(strip) {
			lines = append(lines, "")
		}
		lines = append(lines, strip...)
	}
	return panel{lines: lines, focused: focused}.render(st, g, w, h)
}

// genHead is the main pane's first line: the focused output (glyph,
// path, target, +/− counts, stale, edited), or on the Settings tab the
// target it shows, never another target's file.
func (m *Model) genHead(f *core.GenFile) string {
	st, g := m.st, m.g
	if m.gw.tab == tabSettings {
		if t := m.genSetTarget(); t != nil {
			return st.muted.Render("Settings of ") + st.bold.Render(oneLine(t.Name))
		}
		return st.muted.Render("Settings")
	}
	if f == nil {
		return st.muted.Render("No output selected")
	}
	head := m.fileGlyph(f.Status, false) + " " + st.bold.Render(oneLine(f.Path))
	if f.Target != "" {
		head += "  " + st.muted.Render(oneLine(f.Target))
	}
	if writes(*f) {
		head += "  " + st.success.Render("+"+strconv.Itoa(f.Added)) + " " + st.er.Render(g.dropped+strconv.Itoa(f.Removed))
	}
	if f.Status == gen.StatusStale {
		head += "  " + st.warning.Render("stale: left alone")
	}
	if f.Edited {
		head += "  " + st.warning.Render(g.warn+" edited by hand")
	}
	return head
}

func (m *Model) genTabRow(iw int) string {
	st := m.st
	var tabs []string
	for i, t := range genTabs {
		if i == m.gw.tab {
			tabs = append(tabs, st.activeTab.Render(" "+t+" "))
		} else {
			tabs = append(tabs, st.muted.Render(" "+t+" "))
		}
	}
	row := strings.Join(tabs, " ")
	m.tabSpans = spans(0, tabs, 1)
	if m.gw.tab == tabDiff && m.w >= 140 {
		mode := "unified " + m.g.dot + " s side by side"
		if m.sideBySide() {
			mode = "side by side " + m.g.dot + " s unified"
		}
		row += "   " + st.muted.Render(mode)
	}
	return fitStyled(row, iw-1, m.g.ellipsis)
}

// diffView draws the focused file's diff around the cursor.
func (m *Model) diffView(f *core.GenFile, iw, ih int) []string {
	st, g := m.st, m.g
	gw := &m.gw
	if f == nil {
		return nil
	}
	if len(f.Hunks) == 0 {
		msg := "Unchanged: the file on disk is what the model generates now."
		switch f.Status {
		case gen.StatusRemoved:
			msg = "Removed: the model no longer generates this file."
		case gen.StatusStale:
			var out []string
			for _, l := range wrap(g.text("Stale: "+f.Target+" wrote this file, but writes elsewhere now (its output moved). A run leaves it alone: remove it by hand when nothing needs it."), iw-3) {
				out = append(out, " "+st.warning.Render(l))
			}
			return out
		}
		return []string{" " + st.muted.Render(msg), " " + st.muted.Render("[ ] Preview shows the whole file.")}
	}
	rows := m.diffRows()
	cursorOn := gw.lineTab == tabDiff
	gw.off = window(gw.row, gw.off, len(rows), ih)
	end := min(gw.off+ih, len(rows))
	var out []string
	side := m.sideBySide()
	for i := gw.off; i < end; i++ {
		r := rows[i]
		cur := cursorOn && i == gw.row
		if r.head {
			h := f.Hunks[r.hunk]
			label := st.on(st.accent, cur).Render(h.Header())
			if src := m.rangeAt(f.Path, r.at); src != "" {
				label += st.on(st.muted, cur).Render("  " + src)
			}
			out = append(out, m.row(" "+label, "", iw-1, cur))
			continue
		}
		if side {
			half := (iw - 2) / 2
			out = append(out, m.diffHalf(r.l, half, cur, false)+st.border.Render(g.v)+m.diffHalf(r.r, iw-2-half-1, cur, true))
			continue
		}
		out = append(out, m.diffHalf(r.l, iw-1, cur, true))
	}
	return out
}

// diffHalf draws one diff line in w cells (nil: blank).
func (m *Model) diffHalf(l *diff.Line, w int, cur, newSide bool) string {
	st, g := m.st, m.g
	if l == nil {
		return st.on(lipgloss.NewStyle(), cur).Render(pad(w))
	}
	no, sign, s := l.New, " ", st.text
	switch l.Kind {
	case diff.Insert:
		sign, s = "+", st.success
	case diff.Delete:
		no, sign, s = l.Old, g.dropped, st.er
	}
	if !newSide && l.Kind == diff.Equal {
		no = l.Old
	}
	num := strconv.Itoa(no)
	text := st.on(st.muted, cur).Render(fmt.Sprintf(" %5s ", num)) + st.on(s, cur).Render(sign+" "+oneLine(l.Text))
	text = fitStyled(text, w, g.ellipsis)
	return text + st.on(lipgloss.NewStyle(), cur).Render(pad(w-width(text)))
}

// rangeAt names the element a generated line comes from, from the
// file's whole trace: "object Ordering.Order".
func (m *Model) rangeAt(path string, line int) string {
	for _, r := range m.gw.ranges[path] {
		if line >= r.From && line <= r.To {
			return oneLine(r.Label)
		}
	}
	return ""
}

// traceStrip names the source of the line under the cursor.
func (m *Model) traceStrip(iw int) string {
	st, g := m.st, m.g
	gw := &m.gw
	lead := " " + st.accent.Render("trace") + "  "
	f := m.genFile()
	line := m.genCursorLine()
	switch {
	case f == nil || f.Status == gen.StatusRemoved:
		return fitStyled(lead+st.muted.Render("nothing generated to trace"), iw, g.ellipsis)
	case line == 0:
		return fitStyled(lead+st.muted.Render("Preview ([ ]) to trace an unchanged file's lines"), iw, g.ellipsis)
	}
	for _, r := range gw.ranges[f.Path] {
		if line >= r.From && line <= r.To {
			where := oneLine(r.File)
			if r.Line > 0 {
				where += ":" + strconv.Itoa(r.Line)
			}
			left := lead + st.text.Render(oneLine(r.Label)) + "  " + st.muted.Render(where)
			return spread(left, st.muted.Render("t traces it "), iw, g.ellipsis)
		}
	}
	if gw.rangeBusy[f.Path] {
		return fitStyled(lead+st.muted.Render("tracing"+g.ellipsis), iw, g.ellipsis)
	}
	return fitStyled(lead+st.muted.Render("line "+strconv.Itoa(line)), iw, g.ellipsis)
}

// previewView draws the whole generated file, numbered and lightly
// highlighted.
func (m *Model) previewView(iw, ih int) []string {
	st, g := m.st, m.g
	gw := &m.gw
	lines := m.genLines()
	if lines == nil {
		return []string{" " + st.muted.Render("Removed: the model no longer generates this file.")}
	}
	cursorOn := gw.lineTab == tabPreview
	gw.off = window(gw.row, gw.off, len(lines), ih)
	numW := len(strconv.Itoa(len(lines)))
	var out []string
	for i := gw.off; i < min(gw.off+ih, len(lines)); i++ {
		cur := cursorOn && i == gw.row
		num := st.on(st.muted, cur).Render(fmt.Sprintf(" %*d ", numW, i+1))
		text := fitStyled(num+m.syntax(oneLine(lines[i]), cur), iw-1, g.ellipsis)
		out = append(out, text+st.on(lipgloss.NewStyle(), cur).Render(pad(iw-1-width(text))))
	}
	return out
}

// syntax colours one line of YAML or JSON by role: comments muted, keys
// accent, strings success, numbers, booleans and null warning.
func (m *Model) syntax(line string, cur bool) string {
	st := m.st
	trimmed := strings.TrimLeft(line, " ")
	indent := line[:len(line)-len(trimmed)]
	out := st.on(lipgloss.NewStyle(), cur).Render(indent)
	if strings.HasPrefix(trimmed, "#") {
		return out + st.on(st.muted, cur).Render(trimmed)
	}
	if strings.HasPrefix(trimmed, "- ") {
		out += st.on(st.muted, cur).Render("- ")
		trimmed = trimmed[2:]
	}
	key, rest := "", trimmed
	if strings.HasPrefix(trimmed, `"`) {
		// JSON: "key": value
		if end := strings.Index(trimmed[1:], `"`); end >= 0 && strings.HasPrefix(trimmed[end+2:], ":") {
			key, rest = trimmed[:end+3], trimmed[end+3:]
		}
	} else if i := strings.Index(trimmed, ":"); i > 0 && (i == len(trimmed)-1 || trimmed[i+1] == ' ') && !strings.ContainsAny(trimmed[:i], `"'{[`) {
		key, rest = trimmed[:i+1], trimmed[i+1:]
	}
	if key != "" {
		out += st.on(st.accent, cur).Render(key)
	}
	return out + m.scalar(rest, cur)
}

func (m *Model) scalar(s string, cur bool) string {
	st := m.st
	v := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(s), ","))
	style := st.text
	switch {
	case v == "":
	case strings.HasPrefix(v, `"`) || strings.HasPrefix(v, "'"):
		style = st.success
	case v == "true" || v == "false" || v == "null" || v == "~" || isNumber(v):
		style = st.warning
	case strings.HasPrefix(v, "{") || strings.HasPrefix(v, "[") || strings.HasPrefix(v, "}") || strings.HasPrefix(v, "]"):
		style = st.muted
	}
	return st.on(style, cur).Render(s)
}

func isNumber(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		if !unicode.IsDigit(r) && !(i == 0 && r == '-') && r != '.' {
			return false
		}
	}
	return true
}

// traceView is the Trace tab: the line, then the element it comes from
// and each one around it, out to the project.
func (m *Model) traceView(iw int) []string {
	st, g := m.st, m.g
	gw := &m.gw
	at := m.genTraceAt()
	switch {
	case at == "":
		return []string{" " + st.muted.Render("No generated line under the cursor: move it in Diff or Preview, then t.")}
	case gw.chainFor != at || gw.chainBusy:
		return []string{" " + st.muted.Render("Tracing "+oneLine(at)+g.ellipsis)}
	case len(gw.chainErr) > 0:
		return []string{" " + st.er.Render(fitStyled(g.errG+" "+oneLine(gw.chainErr[0].Message), iw-2, g.ellipsis))}
	case gw.chain == nil:
		return nil
	}
	c := gw.chain
	out := []string{" " + st.bold.Render(oneLine(at)) + "  " + st.muted.Render(fitStyled(oneLine(strings.TrimSpace(c.Text)), max(iw-width(at)-6, 4), g.ellipsis))}
	if c.Pointer != "" {
		out = append(out, " "+st.muted.Render("#"+oneLine(c.Pointer)))
	}
	if c.Stale {
		out = append(out, " "+st.warning.Render(fitStyled(g.warn+" not written yet: this is the line as the model generates it now", iw-2, g.ellipsis)))
	}
	out = append(out, "", " "+st.muted.Render("comes from (enter goes to it in Domain):"))
	for i, s := range c.Sources {
		cur := gw.focus == focusMain && i == gw.chainRow
		mark := "  "
		if cur {
			mark = st.accent.Render(g.cursor) + " "
		}
		where := oneLine(s.File)
		if s.Line > 0 {
			where += ":" + strconv.Itoa(s.Line)
		}
		left := mark + strings.Repeat("  ", min(i, 6)) + st.on(st.text, cur).Render(oneLine(s.Label))
		out = append(out, " "+m.row(left, st.on(st.muted, cur).Render(where), iw-3, cur))
	}
	return out
}

// lintView lists the dry run's findings: what a target cannot express
// natively, and the run's own warnings.
func (m *Model) lintView(iw, ih int) []string {
	st, g := m.st, m.g
	gw := &m.gw
	ps := m.lintProblems()
	if len(ps) == 0 {
		return []string{" " + st.success.Render(g.check+" No findings: every target expresses the model natively.")}
	}
	var out []string
	for i, p := range ps {
		cur := gw.focus == focusMain && i == gw.lintRow
		gl, s := m.sevGlyph(p.Severity)
		loc := p.Location
		if loc == "" {
			loc = p.URI
		}
		left := st.on(s, cur).Render(gl+" "+oneLine(p.Code)) + st.on(st.muted, cur).Render("  "+truncPath(oneLine(loc), max(iw/2, 8), g.ellipsis))
		out = append(out, " "+m.row(left, "", iw-2, cur))
		out = append(out, "   "+st.text.Render(fitStyled(oneLine(p.Message), iw-4, g.ellipsis)))
	}
	start := window(gw.lintRow*2, 0, len(out), ih)
	start -= start % 2
	return out[start:]
}

func (m *Model) sevGlyph(sev contract.Severity) (string, lipgloss.Style) {
	switch sev {
	case contract.SeverityError:
		return m.g.errG, m.st.er
	case contract.SeverityInfo:
		return "i", m.st.muted
	}
	return m.g.warn, m.st.warning
}

// settingsBody is the Settings tab scrolled to keep its cursor in avail
// lines; it records where each row is drawn (top: the line the body starts
// on in the main pane) for the mouse.
func (m *Model) settingsBody(iw, avail, top int) []string {
	gw := &m.gw
	body, keys, cur := m.settingsView(iw)
	gw.off = window(cur, gw.off, len(body), avail)
	if cur < avail {
		gw.off = 0 // the header shows whenever the cursor allows
	}
	body, keys = body[gw.off:], keys[gw.off:]
	for i, k := range keys {
		if k != "" && i < avail {
			gw.setHits = append(gw.setHits, setHit{y: top + i, key: k})
		}
	}
	return body
}

// settingsView draws the Settings tab for the target it shows
// (genSetTarget): its name, then enabled, the output, each setting and
// any key the file sets that the target does not have, with its value,
// source and problem; the row under the cursor marked and its doc under
// the rows. A Settings cell form is drawn in its row. keys names the row
// each line draws ("" for others), cur the cursor's line.
func (m *Model) settingsView(iw int) (lines, keys []string, cur int) {
	st, g := m.st, m.g
	gw := &m.gw
	t, rows, ci := m.setCur()
	if t == nil {
		if len(gw.cfgErr) > 0 {
			for _, l := range wrap(g.errG+" "+gw.cfgErr[0].Message, iw-3) {
				lines = append(lines, " "+st.er.Render(g.text(l)))
			}
			return lines, make([]string, len(lines)), 0
		}
		return []string{" " + st.muted.Render(m.noSettings())}, []string{""}, 0
	}
	add := func(l, k string) {
		lines, keys = append(lines, l), append(keys, k)
	}
	add(" "+fitStyled(st.bold.Render(oneLine(t.Name))+"  "+st.muted.Render(oneLine(t.Summary)), iw-2, g.ellipsis), "")
	for _, l := range m.unknownTargetLines(iw) {
		add(l, "")
	}
	if t.Problem != "" {
		// One line: the doc under the rows names the target's settings.
		add(" "+st.er.Render(fit(g.text(g.errG+" "+oneLine(t.Problem)), iw-2, g.ellipsis)), "")
	}
	add("", "")
	kw := 8
	for _, r := range rows {
		kw = max(kw, min(width(r.key), 24)+2)
	}
	vw := max(iw-3-kw-9, 6) // 9: the source column ("default") and a space
	var f *form
	if m.isGenSetForm() && m.form.at == genSetAt+t.Name+"/"+rows[ci].id {
		f = m.form
	}
	for i, r := range rows {
		if i == ci {
			cur = len(lines)
		}
		add(m.settingRow(r, i == ci && gw.focus == focusMain, f, kw, vw, iw), r.id)
		if f != nil && i == ci {
			for _, l := range m.settingFormLines(f, kw, iw) {
				add(l, "")
			}
		}
		if f == nil || i != ci {
			for _, l := range m.problemLines(r.problem, kw, iw) {
				add(l, "")
			}
		}
	}
	add("", "")
	for _, l := range m.settingsFooter(t, rows[ci], iw) {
		add(l, "")
	}
	return lines, keys, cur
}

// unknownTargetLines are gen targets' problems no row shows: an entry for
// a target that does not exist (fixed by hand).
func (m *Model) unknownTargetLines(iw int) []string {
	var out []string
	for _, p := range m.gw.targetsErr {
		if p.Code == gen.CodeUnknownTarget {
			for _, l := range wrap(m.g.errG+" "+p.Message, iw-3) {
				out = append(out, " "+m.st.er.Render(m.g.text(l)))
			}
		}
	}
	return out
}

// problemLines are a row's problem, under its value.
func (m *Model) problemLines(problem string, kw, iw int) []string {
	if problem == "" {
		return nil
	}
	var out []string
	for _, l := range wrap(m.g.errG+" "+problem, iw-5-kw) {
		out = append(out, pad(3+kw)+m.st.er.Render(m.g.text(l)))
	}
	return out
}

// settingRow draws one Settings row: the cursor mark, the key, the value
// (a box for a yes/no; the form's field while one edits it, over the
// source column too, scrolled around its cursor) and the source.
func (m *Model) settingRow(r setRow, on bool, f *form, kw, vw, iw int) string {
	st, g := m.st, m.g
	mark := "  "
	if on {
		mark = st.accent.Render(g.cursor) + " "
	}
	src := sourceWord(r.source)
	val := st.on(st.text, on).Render(fit(oneLine(r.value), vw, g.ellipsis))
	switch {
	case f != nil && on:
		w := iw - 4 - kw
		val, src = fit(f.field().view(st, g, true, w), w, ""), ""
	case r.kind == enabledKey || r.kind == gen.KindBool:
		box := "[ ]"
		if r.value == "true" {
			box = "[" + g.check + "]"
		}
		val = st.on(st.accent, on).Render(box) + st.on(st.text, on).Render(fit(" "+r.value, vw-3, g.ellipsis))
	}
	keyStyle := st.muted
	if r.problem != "" {
		keyStyle = st.er
	}
	left := mark + st.on(keyStyle, on).Render(fit(oneLine(r.key), kw-1, g.ellipsis)+" ") + val
	return " " + m.row(left, st.on(st.muted, on).Render(src), iw-2, on)
}

// settingFormLines are the lines under a row a cell form edits: its
// choices, its error and its hint.
func (m *Model) settingFormLines(f *form, kw, iw int) []string {
	st, g := m.st, m.g
	out := f.field().extra(st, g, 3+kw, iw-1)
	var errs []string
	if f.err != "" {
		errs = wrap(f.err, iw-5-kw)
	}
	for j, l := range errs {
		lead := g.errG + " "
		if j > 0 {
			lead = pad(width(lead))
		}
		out = append(out, pad(3+kw)+st.er.Render(lead+l))
	}
	hint := f.hint
	if f.busy {
		hint = "working" + g.ellipsis
	}
	return append(out, pad(3+kw)+st.muted.Render(fitStyled(g.text(hint), iw-4-kw, g.ellipsis)))
}

// settingsFooter is the row under the cursor's doc and the tab's keys.
func (m *Model) settingsFooter(t *core.GenTargetSettings, r setRow, iw int) []string {
	st, g := m.st, m.g
	var out []string
	doc := r.doc
	if !r.declared {
		doc = "set in domainforge.yaml, but not a setting of " + t.Name + ": x removes it"
	}
	for _, l := range wrap(g.text(oneLine(r.key)+": "+doc), iw-3) {
		out = append(out, " "+st.muted.Render(l))
	}
	help := "enter or e edits " + g.dot + " space flips yes/no " + g.dot + " x unsets (back to the default)"
	switch {
	case m.readOnly():
		help = "Archived: read-only " + g.dash + " a in Projects brings it back"
	case r.kind == enabledKey:
		help = "space or enter enables or disables " + t.Name + " (gen enable|disable)"
	}
	for _, l := range wrap(g.text(help), iw-3) {
		out = append(out, " "+st.muted.Render(l))
	}
	return out
}

// generateHints are Generate's footer keys.
func (m *Model) generateHints() [][2]string {
	gw := &m.gw
	h := [][2]string{{"x", "dry run"}}
	if r := m.blockReason(); r != "" {
		h = append(h, [2]string{"w", "off: " + r})
	} else {
		h = append(h, [2]string{"w", "write files"})
	}
	if r := m.commitOff(); r != "" {
		h = append(h, [2]string{"c", "off: " + r})
	} else {
		h = append(h, [2]string{"c", "commit"})
	}
	h = append(h, [2]string{"t", "trace"})
	switch {
	case gw.focus == focusMain && gw.tab == tabTrace:
		h = append(h, [2]string{"enter", "go to source"})
	case gw.focus == focusMain && gw.tab == tabLint:
		h = append(h, [2]string{"enter", "go to element"})
	case gw.tab == tabDiff:
		h = append(h, [2]string{"J/K", "next/prev hunk"})
	}
	if gw.focus == gTargets {
		h = append(h, [2]string{"space", "toggle target"})
	}
	if m.inSettings() {
		h = [][2]string{{"enter/e", "edit"}, {"space", "flip yes/no"}, {"x", "unset"}, {"j/k", "select"}, {"u", "undo"}, {"[ ]", "tabs"}, {"esc", "back"}}
		if m.readOnly() {
			for i := range h[:3] {
				h[i][0] = dimKey + h[i][0]
			}
		}
		return h
	}
	h = append(h, [2]string{"X", "dry run all"}, [2]string{"[ ]", "tabs"})
	if m.w >= 140 && gw.tab == tabDiff {
		h = append(h, [2]string{"s", "side by side"})
	}
	return h
}

// generateHelp is the help overlay's Generate section.
func (m *Model) generateHelp() []string {
	st := m.st
	rows := [][2]string{
		{"x / X", "dry run the focused target / every enabled one"},
		{"w", "write the files the dry run shows (off while the model has errors)"},
		{"c", "commit the files written: git add and git commit of those files only"},
		{"space", "enable or disable the target under the cursor (gen enable|disable)"},
		{"Settings", "the shown target's enabled, output and settings: enter or e edits one in place"},
		{"", "(a picker for a choice), space flips yes/no, x or backspace unsets (gen set|unset)"},
		{"t", "trace the line under the cursor; enter in Trace goes to its source"},
		{"J / K", "next / previous hunk; s side by side from 140 columns"},
		{"H", "post-generate hook: not configurable yet (gen: has no hook key)"},
	}
	out := []string{" " + st.bold.Render("Generate")}
	for _, r := range rows {
		out = append(out, "   "+st.key.Render(fit(r[0], 11, ""))+st.text.Render(r[1]))
	}
	return append(out, "")
}

// objectTrace is Domain's Trace tab for an object: requirements, the
// object, the generated lines that come from it.
func (m *Model) objectTrace(iw, ih int) []string {
	st, g := m.st, m.g
	c, o := m.selObject()
	var out []string
	out = append(out, " "+st.bold.Render("Requirements"))
	if len(o.Requirements) == 0 {
		out = append(out, "   "+st.muted.Render("none linked "+g.dash+" L links one"))
	}
	for _, id := range o.Requirements {
		title, status := "", ""
		for _, q := range m.snap.doc.Requirements {
			if q.ID == id {
				title, status = deref(q.Title), deref(q.Status)
			}
		}
		out = append(out, "   "+st.muted.Render(oneLine(id))+" "+st.text.Render(oneLine(title))+"  "+m.statusGlyph(status, false)+" "+st.muted.Render(oneLine(status)))
	}
	gl, _ := g.kind(deref(o.Kind))
	file := ""
	if d := m.detailFor(); d.object != nil {
		file = d.object.File
	}
	out = append(out, "   "+st.muted.Render(g.arrow), " "+st.bold.Render("Object"),
		"   "+st.accent.Render(gl)+" "+st.text.Render(oneLine(objRef(c, o)))+"  "+st.muted.Render(oneLine(file)),
		"   "+st.muted.Render(g.arrow))
	tr := m.trace
	loc := m.traceShown()
	switch {
	case loc == nil && len(tr.err) > 0 && tr.ref == m.selRef():
		return append(out, " "+st.er.Render(fitStyled(g.errG+" "+oneLine(tr.err[0].Message), iw-2, g.ellipsis)))
	case loc == nil || tr.busy:
		return append(out, " "+st.bold.Render("Spec lines")+"  "+st.accent.Render(m.spinGlyph())+" "+st.muted.Render("generating in memory"+g.ellipsis))
	}
	out = append(out, " "+st.bold.Render("Spec lines")+st.muted.Render(fmt.Sprintf("  %d %s enter opens one in Generate %s Preview", len(loc.Locations), g.dot, g.crumb)))
	if len(loc.Locations) == 0 {
		return append(out, "   "+st.muted.Render("No target generates anything from it."))
	}
	head := len(out)
	var rows []string
	for i, l := range loc.Locations {
		cur := m.focus == focusMain && i == tr.row
		mark := "  "
		if cur {
			mark = st.accent.Render(g.cursor) + " "
		}
		span := oneLine(l.File) + ":" + strconv.Itoa(l.From)
		if l.To > l.From {
			span += "-" + strconv.Itoa(l.To)
		}
		label := oneLine(l.Label)
		if l.Direct {
			label = oneLine(l.Kind)
		}
		left := mark + st.on(st.text, cur).Render(span) + st.on(st.muted, cur).Render("  "+oneLine(strings.TrimSpace(l.Text)))
		rows = append(rows, " "+m.row(left, st.on(st.muted, cur).Render(label), iw-3, cur))
	}
	vis := max(ih-head, 1)
	start := window(tr.row, 0, len(rows), vis)
	return append(out, rows[start:]...)
}
