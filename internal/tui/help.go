//go:build !js

package tui

import (
	"fmt"
	"strings"

	"charm.land/bubbles/v2/key"
)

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
		if m.readOnly() && m.ws != wsProjects && editHints[h[0]] {
			h[0] = dimKey + h[0] // archived: the edit keys explain on press
		}
		item := "  " + st.key.Render(h[0]) + " " + st.muted.Render(h[1])
		if k, ok := strings.CutPrefix(h[0], dimKey); ok {
			// A key that does nothing for what is selected: shown, dimmed.
			item = "  " + st.border.Render(k+" "+h[1])
		}
		if used+width(item) > avail {
			break
		}
		line += item
		used += width(item)
	}
	return " " + spread(line, help, w-1, "")
}

// editHints are the footer's keys that change the project: dimmed while
// it is archived (read-only).
var editHints = map[string]bool{"n": true, "e": true, "E": true, "d": true, "r": true, "m": true, "L": true, ".": true,
	"space": true, "u": true, "w": true, "c": true, "a": true, "I": true, "T": true, "S": true, "x": true}

// dimKey marks a hint's key as not applying to the selection (a field
// constraint in Rules is read-only): the footer draws it dimmed.
const dimKey = "\x00"

// hints are the footer's keys for what has focus.
func (m *Model) hints() [][2]string {
	switch {
	case m.confirm != nil:
		return [][2]string{{"tab", "switch"}, {"enter", "choose"}, {"esc", "cancel"}}
	case m.pal != nil:
		return [][2]string{{"type", "search"}, {"enter", "run or go"}, {"tab", "preview"}, {m.g.updown, "move"}, {"esc", "close"}}
	case m.form != nil:
		return [][2]string{{"enter", "commit"}, {"tab", "next"}, {"esc", "cancel"}}
	case m.sch.editingInput(m.ws) != nil && m.sch.editing:
		return [][2]string{{"type", "query"}, {"enter", "run"}, {m.g.updown, "results"}, {"esc", "done"}, {"k: s: type: prop: sub:", "narrow"}}
	case m.filtering, m.sch.editingInput(m.ws) != nil:
		return [][2]string{{"type", "filter"}, {"enter", "keep"}, {"esc", "clear"}}
	case m.overlay == overlayProblems:
		return [][2]string{{"j/k", "select"}, {"enter", "go to source"}, {".", "quick fix"}, {"f", "filter: " + probFilters[m.probF].name}, {"esc", "close"}}
	case m.overlay != overlayNone:
		return [][2]string{{"j/k", "scroll"}, {"esc", "close"}}
	}
	switch m.ws {
	case wsSchema:
		return m.schemaHints()
	case wsGenerate:
		if m.snap.state == stateReady {
			return m.generateHints()
		}
	case wsFlows:
		if m.snap.state == stateReady {
			return m.flowsHints()
		}
	case wsRules:
		if m.snap.state == stateReady {
			return m.rulesHints()
		}
	case wsProjects:
		return m.projectsHints()
	case wsDomain:
		if m.snap.state == stateError {
			return [][2]string{{"E", "open in $EDITOR"}, {"R", "reload"}, {"q", "quit"}}
		}
		if m.snap.state != stateReady {
			break
		}
		if m.inFields() && m.backWS >= 0 {
			return [][2]string{{"esc", "back to " + workspaceNames[m.backWS]}, {"n", "add field"}, {"e", "edit cell"}, {"r", "rename"}}
		}
		if m.inFields() {
			return [][2]string{{"n", "add field"}, {"e", "edit cell"}, {"tab", "next cell"}, {"space", "toggle req"},
				{".", "mark custom"}, {"d", "delete"}, {"r", "rename"}, {"E", "description"}, {"esc", "back"}}
		}
		back := "back"
		if m.backWS >= 0 {
			back = "back to " + workspaceNames[m.backWS]
		}
		if m.focus == focusMain {
			return append(m.mainTabHints(), [2]string{"esc", back}, [2]string{"u", "undo"}, [2]string{":", "palette"})
		}
		if m.backWS >= 0 {
			return [][2]string{{"esc", back}, {"enter", "open"}, {"j/k", "move"}, {":", "palette"}}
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

// mainTabHints are the keys of Domain's main-pane tab.
func (m *Model) mainTabHints() [][2]string {
	switch m.curTabName() {
	case "Source":
		return [][2]string{{"[ ]", "tabs"}, {"j/k", "scroll"}, {"E", "$EDITOR"}}
	case "Trace":
		return [][2]string{{"[ ]", "tabs"}, {"j/k", "select"}, {"enter", "open in Generate"}}
	case "Lifecycle":
		return [][2]string{{"n", "add"}, {"enter", "transition"}, {"c", "guard"}, {"I/T", "initial/terminal"}, {"d", "remove"}, {"f", "in Flows"}, {"j/k", "select"}, {"[ ]", "tabs"}}
	case "Rules":
		return [][2]string{{"n", "add rule"}, {"c", "test case"}, {"t", "run tests"}, {"d", "remove"}, {"o", "in Rules"}, {"j/k", "select"}, {"[ ]", "tabs"}}
	}
	return [][2]string{{"[ ]", "tabs"}, {"j/k", "scroll"}}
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
		// The panel covers the body, between the tabs and the footer.
		lines = overlay(lines, m.problemsPanel(w, max(h-3, 3)), 0, 2)
	}
	if m.pal != nil && m.confirm == nil {
		pw, ph := min(w-4, 96), min(h-4, 24)
		box := panel{title: " Command palette ", lines: m.paletteLines(pw-2, ph-2), focused: true}.render(st, g, pw, ph)
		lines = overlay(lines, box, (w-pw)/2, max((h-ph)/3, 1))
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
	lines = append(lines, m.projectsHelp()...)
	lines = append(lines, section("Domain", m.keys.domainHelp(), "")...)
	lines = append(lines, " "+st.bold.Render("Fields table")+st.muted.Render("  (enter on an object, Fields tab)"),
		"   "+st.text.Render("n adds a row, e or enter edits a cell, tab moves between cells, space toggles Req,"),
		"   "+st.text.Render(". marks a field custom, E edits its description, d deletes, r renames"), "",
		" "+st.bold.Render("Lifecycle tab")+st.muted.Render("  (the tab after Relations; f opens the lifecycle in Flows)"),
		"   "+st.text.Render("n adds a lifecycle, a state (on a state row) or a transition (on a transition row:"),
		"   "+st.text.Render(m.g.text("From → To on Event if guard). enter on a state adds a transition from it. From is")),
		"   "+st.text.Render("that state, else the initial one; To is empty until chosen. on picks an event of the"),
		"   "+st.text.Render("context (recent first); a new one needs its + create new row, then it becomes an"),
		"   "+st.text.Render("event object. c edits a transition's guard (type-checked as you type), I/T mark a state"),
		"   "+st.text.Render("initial/terminal, d removes, y copies the reference"), "",
		" "+st.bold.Render("Rules tab")+st.muted.Render("  (the tab after Lifecycle; o opens the rule in the Rules workspace)"),
		"   "+st.text.Render("n adds a rule (CEL expression, message), c adds a test case, t runs the rule's tests,"),
		"   "+st.text.Render("d removes, y copies its ID"), "")
	lines = append(lines, m.flowsHelp()...)
	lines = append(lines, m.rulesHelp()...)
	lines = append(lines, m.schemaHelp()...)
	lines = append(lines, m.generateHelp()...)
	lines = append(lines, " "+st.bold.Render("Palette, problems, undo"),
		"   "+st.key.Render(fit(": ctrl+p", 11, ""))+st.text.Render("command palette: commands (key and CLI form), elements, schema.org types, recent"),
		"   "+st.key.Render(fit("!", 11, ""))+st.text.Render("problems: enter goes to the source, . quick fix, f filters by severity"),
		"   "+st.key.Render(fit("u ctrl+r", 11, ""))+st.text.Render("undo / redo model edits this session (not gen writes; cleared by a change on disk)"), "")
	lines = append(lines, section("Later slices", m.keys.laterHelp(), "  (in Domain; arrives later)")...)
	lines = append(lines, " "+st.muted.Render("Every change is written at once and shows its CLI command in the log (@)."),
		" "+st.muted.Render("Mouse: click to focus, wheel to scroll; shift+drag selects text in most terminals."))
	return lines
}
