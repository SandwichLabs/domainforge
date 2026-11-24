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
		item := "  " + st.key.Render(h.key) + " " + st.muted.Render(h.label)
		if m.dimmed(h) {
			// A key that does nothing here: shown, dimmed.
			item = "  " + st.border.Render(strings.TrimPrefix(h.key, dimKey)+" "+h.label)
		}
		if used+width(item) > avail {
			break
		}
		line += item
		used += width(item)
	}
	return " " + spread(line, help, w-1, "")
}

// hint is one of the footer's keys: the key, what it does, and whether it
// changes the project (a write through runOp, $EDITOR or the commit), so
// an archived project dims exactly those.
type hint struct {
	key, label string
	write      bool
}

// dimmed reports whether the footer draws h dimmed: its key does nothing
// for what is selected (dimKey), or it writes and the project is archived
// (read-only: the key explains on press). Projects' keys act on the
// project they name, not the open one, so archiving dims none of them.
func (m *Model) dimmed(h hint) bool {
	return strings.HasPrefix(h.key, dimKey) || (h.write && m.readOnly() && m.ws != wsProjects)
}

// dimKey marks a hint's key as not applying to the selection (a field
// constraint in Rules is read-only): the footer draws it dimmed.
const dimKey = "\x00"

// hints are the footer's keys for what has focus.
func (m *Model) hints() []hint {
	switch {
	case m.confirm != nil:
		return []hint{{key: "tab", label: "switch"}, {key: "enter", label: "choose"}, {key: "esc", label: "cancel"}}
	case m.pal != nil:
		return []hint{{key: "type", label: "search"}, {key: "enter", label: "run or go"}, {key: "tab", label: "preview"}, {key: m.g.updown, label: "move"}, {key: "esc", label: "close"}}
	case m.form != nil:
		return []hint{{key: "enter", label: "commit"}, {key: "tab", label: "next"}, {key: "esc", label: "cancel"}}
	case m.sch.editingInput(m.ws) != nil && m.sch.editing:
		return []hint{{key: "type", label: "query"}, {key: "enter", label: "run"}, {key: m.g.updown, label: "results"}, {key: "esc", label: "done"}, {key: "k: s: type: prop: sub:", label: "narrow"}}
	case m.filtering, m.sch.editingInput(m.ws) != nil:
		return []hint{{key: "type", label: "filter"}, {key: "enter", label: "keep"}, {key: "esc", label: "clear"}}
	case m.overlay == overlayProblems:
		return []hint{{key: "j/k", label: "select"}, {key: "enter", label: "go to source"}, {key: ".", label: "quick fix", write: true}, {key: "f", label: "filter: " + probFilters[m.probF].name}, {key: "esc", label: "close"}}
	case m.overlay != overlayNone:
		return []hint{{key: "j/k", label: "scroll"}, {key: "pgup/pgdn", label: "page"}, {key: "home/end", label: "top/bottom"}, {key: "esc", label: "close"}}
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
			return []hint{{key: "E", label: "open in $EDITOR", write: true}, {key: "R", label: "reload"}, {key: "q", label: "quit"}}
		}
		if m.snap.state != stateReady {
			break
		}
		if m.inFields() && m.backWS >= 0 {
			return []hint{{key: "esc", label: "back to " + workspaceNames[m.backWS]}, {key: "n", label: "add field", write: true}, {key: "e", label: "edit cell", write: true}, {key: "r", label: "rename", write: true}}
		}
		if m.inFields() {
			return []hint{{key: "n", label: "add field", write: true}, {key: "e", label: "edit cell", write: true}, {key: "tab", label: "next cell"}, {key: "space", label: "toggle req", write: true},
				{key: ".", label: "mark custom", write: true}, {key: "d", label: "delete", write: true}, {key: "r", label: "rename", write: true}, {key: "E", label: "description", write: true}, {key: "esc", label: "back"}}
		}
		back := "back"
		if m.backWS >= 0 {
			back = "back to " + workspaceNames[m.backWS]
		}
		if m.focus == focusMain {
			return append(m.mainTabHints(), hint{key: "esc", label: back}, hint{key: "u", label: "undo", write: true}, hint{key: ":", label: "palette"})
		}
		if m.backWS >= 0 {
			return []hint{{key: "esc", label: back}, {key: "enter", label: "open"}, {key: "j/k", label: "move"}, {key: ":", label: "palette"}}
		}
		h := []hint{{key: "n", label: "new", write: true}, {key: "e", label: "edit", write: true}, {key: "d", label: "delete", write: true}, {key: "r", label: "rename", write: true}}
		if m.focus == pObjects {
			h = append(h, hint{key: "s", label: "find schema type"})
		}
		h = append(h, hint{key: "enter", label: "open"}, hint{key: "/", label: "filter"})
		if m.focus == pObjects {
			h = append(h, hint{key: "m", label: "move", write: true}, hint{key: "L", label: "link req", write: true})
		}
		return append(h, hint{key: "E", label: "$EDITOR", write: true}, hint{key: "y", label: "copy ref"}, hint{key: "g", label: "go-to"}, hint{key: "@", label: "log"}, hint{key: "!", label: "problems"})
	}
	return []hint{{key: "{ }", label: "workspace"}, {key: "g", label: "go-to"}, {key: "q", label: "quit"}}
}

// mainTabHints are the keys of Domain's main-pane tab.
func (m *Model) mainTabHints() []hint {
	switch m.curTabName() {
	case "Source":
		return []hint{{key: "[ ]", label: "tabs"}, {key: "j/k", label: "scroll"}, {key: "E", label: "$EDITOR", write: true}}
	case "Sources":
		return sourcesHints()
	case "Trace":
		return []hint{{key: "[ ]", label: "tabs"}, {key: "j/k", label: "select"}, {key: "enter", label: "open in Generate"}}
	case "Lifecycle":
		return []hint{{key: "n", label: "add", write: true}, {key: "enter", label: "transition", write: true}, {key: "c", label: "guard", write: true}, {key: "e", label: "effects", write: true}, {key: "I/T", label: "initial/terminal", write: true}, {key: "d", label: "delete", write: true}, {key: "f", label: "in Flows"}, {key: "j/k", label: "select"}, {key: "[ ]", label: "tabs"}}
	case "Rules":
		return []hint{{key: "n", label: "add rule", write: true}, {key: "c", label: "test case", write: true}, {key: "t", label: "run tests"}, {key: "d", label: "delete", write: true}, {key: "o", label: "in Rules"}, {key: "j/k", label: "select"}, {key: "[ ]", label: "tabs"}}
	}
	return []hint{{key: "[ ]", label: "tabs"}, {key: "j/k", label: "scroll"}}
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

// helpLines is the help overlay's text.
func (m *Model) helpLines() []string {
	lines, _ := m.helpDoc()
	return lines
}

// helpAt is the help overlay's first line for workspace ws: its section,
// where ? opens it (Everywhere's for none).
func (m *Model) helpAt(ws int) int {
	_, at := m.helpDoc()
	return at[ws]
}

// helpDoc is the help overlay's text and where each workspace's section
// starts in it.
func (m *Model) helpDoc() ([]string, [wsGenerate + 1]int) {
	var at [wsGenerate + 1]int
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
	at[wsProjects] = len(lines)
	lines = append(lines, m.projectsHelp()...)
	at[wsDomain] = len(lines)
	lines = append(lines, section("Domain", m.keys.domainHelp(), "")...)
	lines = append(lines, " "+st.bold.Render("Fields table")+st.muted.Render("  (enter on an object, Fields tab)"),
		"   "+st.text.Render("n adds a row, e or enter edits a cell, tab moves between cells, space toggles Req,"),
		"   "+st.text.Render(". marks a field custom, E edits its description, d deletes, r renames"), "",
		" "+st.bold.Render("Lifecycle tab")+st.muted.Render("  (the tab after Relations; f opens the lifecycle in Flows)"),
		"   "+st.text.Render("n adds a lifecycle, a state (on a state row) or a transition (on a transition row:"),
		"   "+st.text.Render(m.g.text("From → To on Event if guard). enter on a state adds a transition from it. From is")),
		"   "+st.text.Render("that state, else the initial one; To is empty until chosen. on picks an event of the"),
		"   "+st.text.Render("context (recent first); a new one needs its + create new row, then it becomes an"),
		"   "+st.text.Render("event object. c edits a transition's guard (type-checked as you type), e its effects"),
		"   "+st.text.Render("(field = expression rows, each checked as a value of its field; empty removes one),"),
		"   "+st.text.Render("I/T mark a state initial/terminal, d deletes, y copies the reference"), "",
		" "+st.bold.Render("Rules tab")+st.muted.Render("  (the tab after Lifecycle; o opens the rule in the Rules workspace)"),
		"   "+st.text.Render("n adds a rule (CEL expression, message), c adds a test case, t runs the rule's tests,"),
		"   "+st.text.Render("d deletes, y copies its ID"), "",
		" "+st.bold.Render("Sources tab")+st.muted.Render("  (every item; Rules has one for each rule, field and guard)"),
		"   "+st.text.Render("citations and code locations: an object's own and its fields', machines', transitions'"),
		"   "+st.text.Render("and rules'; a context's own and its flows' and steps'. n adds one (On picks the element),"),
		"   "+st.text.Render("e edits it, E its note in $EDITOR, d deletes it, x clears the element's, o opens its url"), "")
	at[wsFlows] = len(lines)
	lines = append(lines, m.flowsHelp()...)
	at[wsRules] = len(lines)
	lines = append(lines, m.rulesHelp()...)
	at[wsSchema] = len(lines)
	lines = append(lines, m.schemaHelp()...)
	at[wsGenerate] = len(lines)
	lines = append(lines, m.generateHelp()...)
	lines = append(lines, " "+st.bold.Render("Palette, problems, undo"),
		"   "+st.key.Render(fit(": ctrl+p", 11, ""))+st.text.Render("command palette: commands (key and CLI form), elements, schema.org types, recent"),
		"   "+st.key.Render(fit("!", 11, ""))+st.text.Render("problems: enter goes to the source, . quick fix, f filters by severity"),
		"   "+st.key.Render(fit("u ctrl+r", 11, ""))+st.text.Render("undo / redo model edits this session (not gen writes; cleared by a change on disk)"), "")
	lines = append(lines, " "+st.muted.Render("Every change is written at once and shows its CLI command in the log (@)."),
		" "+st.muted.Render("Mouse: click to focus, wheel to scroll; shift+drag selects text in most terminals."))
	// Pad the end so the last workspace's section can scroll to the top of
	// the box (centered shows m.h-6 rows): ? in Generate shows its title.
	for len(lines) < at[wsGenerate]+m.h-6 {
		lines = append(lines, "")
	}
	return lines, at
}
