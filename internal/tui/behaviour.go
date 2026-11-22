//go:build !js

package tui

// The object's Lifecycle and Rules tabs: minimally editable, through the
// same core operations as the CLI (machine add, machine state add|edit,
// machine transition add, rule add, rule case add, rule test, rm). The
// Flows and Rules workspaces stay CLI only in v1; these tabs cover the
// brief's core journey.
//
// Both tabs are row lists like the Fields table: j/k move a cursor that is
// anchored by identity (the state's name, the transition's From:Event:To,
// the rule's ID), n adds, d deletes (after a dry run, as everywhere).

import (
	"maps"
	"slices"
	"strconv"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// Lifecycle rows.
const (
	lcAddMachine = iota
	lcState
	lcAddState
	lcTransition
	lcAddTransition
)

// lcRow is one row of the Lifecycle tab.
type lcRow struct {
	kind  int
	mach  *model.DocMachine
	state *model.DocState
	tr    *model.DocTransition
}

// key names the row by identity, so the cursor survives reloads.
func (r lcRow) key() string {
	name := ""
	if r.mach != nil {
		name = r.mach.Name
	}
	switch r.kind {
	case lcState:
		return "s:" + name + "/" + r.state.Name
	case lcAddState:
		return "+s:" + name
	case lcTransition:
		return "t:" + name + "/" + trKey(r.tr)
	case lcAddTransition:
		return "+t:" + name
	}
	return "+m"
}

// trKey is a transition's name, From:Event:To, as references take it.
func trKey(t *model.DocTransition) string { return t.From + ":" + t.Event + ":" + t.To }

// lcRows lists the selected object's lifecycle rows: per machine its
// states, an add row, its transitions, an add row; one add row when it
// has no machine.
func (m *Model) lcRows() []lcRow {
	_, o := m.selObject()
	if o == nil {
		return nil
	}
	if len(o.Machines) == 0 {
		return []lcRow{{kind: lcAddMachine}}
	}
	var out []lcRow
	for _, mc := range o.Machines {
		for _, s := range mc.States {
			out = append(out, lcRow{kind: lcState, mach: mc, state: s})
		}
		out = append(out, lcRow{kind: lcAddState, mach: mc})
		for _, t := range mc.Transitions {
			out = append(out, lcRow{kind: lcTransition, mach: mc, tr: t})
		}
		out = append(out, lcRow{kind: lcAddTransition, mach: mc})
	}
	return out
}

// ruleRow is one row of the Rules tab: a rule, or the add row (nil).
func (m *Model) ruleRows() []*model.DocRule {
	_, o := m.selObject()
	if o == nil {
		return nil
	}
	return append(slices.Clone(o.Rules), nil)
}

func ruleKey(r *model.DocRule) string {
	if r == nil {
		return "+r"
	}
	return "r:" + r.ID
}

// inTab reports whether the main pane is focused on the object tab name.
func (m *Model) inTab(name string) bool {
	return m.focus == focusMain && m.selKind() == kindObject && m.curTabName() == name
}

// syncBehaviour records the rows under the Lifecycle and Rules cursors.
func (m *Model) syncBehaviour() {
	m.lcCur.sync(m.lcKeys())
	m.ruleCur.sync(m.ruleKeys())
}

// restoreBehaviour puts the Lifecycle and Rules cursors back on their rows
// by identity after a reload.
func (m *Model) restoreBehaviour() {
	m.lcCur.restore(m.lcKeys())
	m.ruleCur.restore(m.ruleKeys())
}

// lcKeys are the Lifecycle tab's rows by identity.
func (m *Model) lcKeys() []string {
	rows := m.lcRows()
	keys := make([]string, len(rows))
	for i, r := range rows {
		keys[i] = r.key()
	}
	return keys
}

// ruleKeys are the Rules tab's rows by identity.
func (m *Model) ruleKeys() []string {
	rows := m.ruleRows()
	keys := make([]string, len(rows))
	for i, r := range rows {
		keys[i] = ruleKey(r)
	}
	return keys
}

// lifecycleTabKey handles keys in the focused Lifecycle tab.
func (m *Model) lifecycleTabKey(k tea.KeyPressMsg) (tea.Cmd, bool) {
	rows := m.lcRows()
	if d, ok := rowMove(k.String()); ok {
		m.lcCur.row = moveRow(m.lcCur.row, d, len(rows))
		m.syncBehaviour()
		return nil, true
	}
	if m.lcCur.row >= len(rows) {
		return nil, false
	}
	r := rows[m.lcCur.row]
	switch k.String() {
	case "n", "enter":
		switch {
		case k.String() == "enter" && r.kind == lcState:
			// enter on a state: a transition from it.
			c, o := m.selObject()
			if o == nil {
				return nil, true
			}
			return m.newTransition(c, o, r), true
		case k.String() == "enter" && r.kind == lcTransition:
			return nil, true
		}
		return m.lcNew(r), true
	case "I", "T":
		return m.lcMark(r, k.String() == "I"), true
	case "c":
		return m.lcGuard(r), true
	case "e":
		if r.kind != lcTransition {
			return nil, false // Domain's e: edit the object
		}
		c, o := m.selObject()
		return m.effectsForm(machTarget{c, o, r.mach}, r.tr, r.key(), m.lcSelect(r.mach)), true
	case "d":
		return m.lcRemove(r), true
	case "y":
		return m.copyRef(m.lcRef(r)), true
	}
	return nil, false
}

// onTransitionRow reports whether the focused Lifecycle tab's cursor is on
// a transition (where e edits its effects, not the object).
func (m *Model) onTransitionRow() bool {
	rows := m.lcRows()
	return m.inTab("Lifecycle") && m.lcCur.row < len(rows) && rows[m.lcCur.row].kind == lcTransition
}

// lcRef is a lifecycle row's reference, as the CLI takes it.
func (m *Model) lcRef(r lcRow) string {
	c, o := m.selObject()
	if o == nil {
		return ""
	}
	if r.mach == nil {
		return objRef(c, o)
	}
	ref := objRef(c, o) + "#" + r.mach.Name
	switch r.kind {
	case lcState:
		return ref + "/" + r.state.Name
	case lcTransition:
		return ref + "/" + trKey(r.tr)
	}
	return ref
}

// lcNew opens the inline form the row asks for: a lifecycle, a state or a
// transition.
func (m *Model) lcNew(r lcRow) tea.Cmd {
	c, o := m.selObject()
	if o == nil {
		return nil
	}
	ref := objRef(c, o)
	switch r.kind {
	case lcAddMachine:
		var fields []string
		def := ""
		for _, f := range o.Fields {
			fields = append(fields, f.Name)
			if def == "" && (f.Name == "status" || f.Name == "state") {
				def = f.Name
			}
		}
		if len(fields) == 0 {
			return m.say("Add the field that holds the state first: the Fields tab, n")
		}
		m.form = &form{create: true, row: true, sentence: true, at: r.key(), title: "New lifecycle of " + ref,
			fields: []*formField{choiceField("Lifecycle on field", fields, def)},
			hint:   "the field holds the state " + m.g.dot + " " + m.g.text("←→") + " pick " + m.g.dot + " enter add " + m.g.dot + " esc cancel",
			submit: func(m *Model, v []string) tea.Cmd {
				in := core.MachineAddIn{Machine: ref + "#lifecycle", Field: v[0]}
				return runOp(m, core.MachineAdd(), in, opSpec[core.EditOut]{
					then: m.edited("Added the lifecycle of "+ref, func(m *Model) { m.lcCur.key = "+s:lifecycle" }),
					fail: formFail,
				})
			}}
	case lcState, lcAddState:
		return m.stateForm(machTarget{c, o, r.mach}, lcRow{kind: lcAddState, mach: r.mach}.key(), m.lcSelect(r.mach))
	case lcTransition, lcAddTransition:
		return m.newTransition(c, o, r)
	}
	return nil
}

// lcSelect puts the Lifecycle tab's cursor on a state or transition of
// mach after a write.
func (m *Model) lcSelect(mach *model.DocMachine) lcSelect {
	name := mach.Name
	return lcSelect{
		state:      func(m *Model, s string) { m.lcCur.key = "s:" + name + "/" + s },
		transition: func(m *Model, k string) { m.lcCur.key = "t:" + name + "/" + k },
	}
}

// newTransition opens the transition form of r's machine (the shared
// sentence form, lifecycle_edit.go): From is the state under the cursor
// (enter on a state row), else the machine's initial state.
func (m *Model) newTransition(c *model.DocContext, o *model.DocObject, r lcRow) tea.Cmd {
	from := ""
	if r.kind == lcState {
		from = r.state.Name
	}
	return m.transitionForm(machTarget{c, o, r.mach}, from, lcRow{kind: lcAddTransition, mach: r.mach}.key(), m.lcSelect(r.mach), false)
}

// lcMark flips a state's initial (I) or terminal (T) mark.
func (m *Model) lcMark(r lcRow, initial bool) tea.Cmd {
	if r.kind != lcState {
		return m.say("Select a state: I marks it initial, T terminal")
	}
	c, o := m.selObject()
	return m.markState(machTarget{c, o, r.mach}, r.state, initial)
}

// lcRemove asks to remove the state or transition under the cursor.
func (m *Model) lcRemove(r lcRow) tea.Cmd {
	c, o := m.selObject()
	switch r.kind {
	case lcState:
		return m.removeState(machTarget{c, o, r.mach}, r.state)
	case lcTransition:
		return m.removeTransition(machTarget{c, o, r.mach}, r.tr)
	}
	return m.say("Select a state or a transition to remove it")
}

// lcGuard opens the guard editor of the transition under the cursor.
func (m *Model) lcGuard(r lcRow) tea.Cmd {
	if r.kind != lcTransition {
		return m.say("Select a transition: c edits its guard")
	}
	c, o := m.selObject()
	return m.guardForm(machTarget{c, o, r.mach}, r.tr, r.key(), m.lcSelect(r.mach))
}

// lifecycleTab draws the Lifecycle tab: each machine's states and
// transitions as rows, with an add row under each list; an inline form
// takes the place of the add row it belongs to.
func (m *Model) lifecycleTab(iw, ih int) []string {
	st, g := m.st, m.g
	_, o := m.selObject()
	focused := m.inTab("Lifecycle")
	rows := m.lcRows()
	var lines []string
	cursorAt := 0
	var prev lcRow
	for i, r := range rows {
		if r.mach != nil && (i == 0 || prev.mach != r.mach) {
			if i > 0 {
				lines = append(lines, "")
			}
			head := " " + st.bold.Render(oneLine(r.mach.Name))
			if f := deref(r.mach.Field); f != "" {
				head += st.muted.Render("  field " + oneLine(f))
			}
			if d := deref(r.mach.Description); d != "" {
				head += st.muted.Render("  " + g.dot + " " + oneLine(d))
			}
			lines = append(lines, fitStyled(head, iw, g.ellipsis), " "+st.muted.Render("States"))
		}
		if (r.kind == lcTransition || r.kind == lcAddTransition) && (prev.kind == lcState || prev.kind == lcAddState) {
			lines = append(lines, " "+st.muted.Render("Transitions"))
		}
		prev = r
		cur := focused && i == m.lcCur.row
		if cur {
			cursorAt = len(lines)
		}
		if f := m.form; f != nil && f.at == r.key() && f.sentence {
			lines = append(lines, m.lcFormLines(r, f, iw)...)
			cursorAt = len(lines) - 2 // the form's last line stays in view
			continue
		}
		lines = append(lines, m.lcRowLines(r, cur, iw)...)
	}
	if len(o.Machines) == 0 && m.form == nil {
		lines = append([]string{" " + st.muted.Render("No lifecycle yet: its states and the events that move between them.")}, lines...)
		cursorAt++
	}
	hint := "enter focuses the lifecycle: n adds, I/T mark initial/terminal, d deletes"
	if focused {
		hint = "n add " + g.dot + " enter transition from state " + g.dot + " c guard " + g.dot + " e effects " + g.dot + " I/T marks " + g.dot + " d delete " + g.dot + " f Flows"
	}
	if m.form == nil {
		lines = append(lines, "", " "+st.muted.Render(g.text(hint)))
	}
	return keepInView(lines, cursorAt, ih)
}

// lcRowLines draw a lifecycle row: its text, and under a transition with
// effects what it sets as it fires, on a line of its own.
func (m *Model) lcRowLines(r lcRow, cur bool, iw int) []string {
	out := []string{" " + m.row(m.lcRowText(r, cur), "", iw-2, cur)}
	if r.kind == lcTransition && len(r.tr.Effects) > 0 {
		out = append(out, " "+m.row(m.st.on(m.st.text, cur).Render("      ")+m.effectsSpan(r.tr, cur), "", iw-2, cur))
	}
	return out
}

// lcRowText is a lifecycle row's text.
func (m *Model) lcRowText(r lcRow, cur bool) string {
	st, g := m.st, m.g
	on := func(s lipgloss.Style) lipgloss.Style { return st.on(s, cur) }
	switch r.kind {
	case lcState:
		s := r.state
		mark := on(st.text).Render("  ")
		switch {
		case deref(s.Initial):
			mark = on(st.accent).Render(g.initial + " ")
		case deref(s.Terminal):
			mark = on(st.success).Render(g.terminal + " ")
		}
		line := on(st.text).Render("  ") + mark + on(st.text).Render(oneLine(s.Name))
		if deref(s.Initial) {
			line += on(st.muted).Render("  initial")
		}
		if deref(s.Terminal) {
			line += on(st.muted).Render("  terminal")
		}
		return line
	case lcTransition:
		t := r.tr
		lead := on(st.text).Render("  ")
		if ps := m.elemProblems(t.Meta); len(ps) > 0 {
			lead = m.probMark(ps, cur) + on(st.text).Render(" ")
		}
		line := lead + on(st.text).Render(oneLine(t.From+" "+g.arrow+" "+t.To)) + on(st.muted).Render("  on ") + on(st.warning).Render(oneLine(t.Event))
		if c := deref(t.Command); c != "" {
			line += on(st.muted).Render("  (" + oneLine(c) + ")")
		}
		if gd := deref(t.Guard); gd != "" {
			line += on(st.text).Render("  ") + on(st.accent).Render(g.guard) + on(st.text).Render(" "+oneLine(gd))
		}
		return line
	case lcAddState:
		return on(st.muted).Render("  + add a state (n)")
	case lcAddTransition:
		return on(st.muted).Render("  + add a transition (n)")
	}
	return on(st.muted).Render("+ add a lifecycle (n)")
}

// effectsSpan is a transition's effects on one line, sorted by field:
// sets attempts = attempts + 1; lastReason = event.reason, an effect with
// a problem (validate's, by Problem.Field effects/<field>) led by ✖ or ⚠.
func (m *Model) effectsSpan(t *model.DocTransition, cur bool) string {
	st := m.st
	on := func(s lipgloss.Style) lipgloss.Style { return st.on(s, cur) }
	probs := effectProblems(m.elemProblems(t.Meta))
	out := on(st.muted).Render("sets ")
	names := slices.Sorted(maps.Keys(t.Effects))
	for i, n := range names {
		if i == maxSpanEffects {
			out += on(st.muted).Render("; +" + strconv.Itoa(len(names)-i) + " more")
			break
		}
		if i > 0 {
			out += on(st.muted).Render("; ")
		}
		if ps := probs[n]; len(ps) > 0 {
			out += m.probMark(ps, cur) + on(st.text).Render(" ")
		}
		out += on(st.text).Render(oneLine(n)) + on(st.muted).Render(" = ") + on(st.text).Render(oneLine(t.Effects[n]))
	}
	return out
}

// maxSpanEffects is how many effects a row names before "+N more".
const maxSpanEffects = 6

// keepInView cuts lines from the top so line at stays within h lines.
func keepInView(lines []string, at, h int) []string {
	if h <= 0 {
		return nil
	}
	if over := at + 2 - h; over > 0 {
		return lines[min(over, len(lines)):]
	}
	return lines
}

// rulesTabKey handles keys in the focused Rules tab.
func (m *Model) rulesTabKey(k tea.KeyPressMsg) (tea.Cmd, bool) {
	rows := m.ruleRows()
	if d, ok := rowMove(k.String()); ok {
		m.ruleCur.row = moveRow(m.ruleCur.row, d, len(rows))
		m.syncBehaviour()
		return nil, true
	}
	if m.ruleCur.row >= len(rows) {
		return nil, false
	}
	r := rows[m.ruleCur.row]
	switch k.String() {
	case "n":
		return m.newRule(), true
	case "enter":
		if r == nil {
			return m.newRule(), true
		}
		return nil, true
	case "c":
		return m.newRuleCase(r), true
	case "t":
		return m.testRule(r), true
	case "d":
		if r == nil {
			return nil, true
		}
		return m.removeRule(r), true
	case "y":
		if r != nil {
			return m.copyRef(r.ID), true
		}
		return nil, true
	case "o":
		if r == nil {
			return m.say("Select a rule: o opens it in the Rules workspace"), true
		}
		c, o := m.selObject()
		m.openRules(c, o, r)
		return nil, true
	}
	return nil, false
}

// newRule opens the shared rule form for the selected object.
func (m *Model) newRule() tea.Cmd {
	c, o := m.selObject()
	if o == nil {
		return nil
	}
	return m.ruleForm(objRef(c, o), false, func(m *Model, id, _ string) { m.ruleCur.key = "r:" + id })
}

// newRuleCase opens the shared case form for the rule under the cursor.
func (m *Model) newRuleCase(r *model.DocRule) tea.Cmd {
	if r == nil {
		return m.say("Select a rule: c adds a test case to it")
	}
	c, o := m.selObject()
	return m.caseForm(r.ID, objRef(c, o), nil, -1, func(m *Model, id, _ string) { m.ruleCur.key = "r:" + id })
}

// rulesTab draws the Rules tab: each rule's ID, severity, expression and
// test state, its message under it, and the add row.
func (m *Model) rulesTab(iw, ih int) []string {
	st, g := m.st, m.g
	focused := m.inTab("Rules")
	rows := m.ruleRows()
	var lines []string
	cursorAt := 0
	if len(rows) == 1 {
		lines = append(lines, " "+st.muted.Render("No rules yet: conditions every valid "+m.selRef()+" meets, as CEL or prose."))
	}
	for i, r := range rows {
		cur := focused && i == m.ruleCur.row
		if cur {
			cursorAt = len(lines)
		}
		on := func(s lipgloss.Style) lipgloss.Style { return st.on(s, cur) }
		if r == nil {
			lines = append(lines, " "+m.row(on(st.muted).Render(" + add a rule (n)"), "", iw-2, cur))
			continue
		}
		// The enforcement glyph leads (how far generated specs enforce
		// it); the severity is muted text, so it never reads as a failure;
		// pass and fail show only after t.
		sev := deref(r.Severity)
		if sev == "" {
			sev = "error"
		}
		body := deref(r.Expression)
		if body == "" {
			body = deref(r.Message)
		}
		mark := on(st.text).Render(" ")
		if ps := m.elemProblems(r.Meta); len(ps) > 0 {
			mark = m.probMark(ps, cur)
		}
		left := mark + on(st.text).Render(" ") + m.enforcementGlyph(model.ObjectRuleEnforcement(deref(r.Expression)), cur) +
			on(st.text).Render(" ") + on(st.muted).Render(r.ID) + on(st.text).Render(" "+oneLine(body))
		right := on(st.muted).Render(sev+"  ") + m.ruleState(r, cur) + on(st.text).Render(" ")
		lines = append(lines, " "+m.row(left, right, iw-2, cur))
		if deref(r.Expression) != "" && deref(r.Message) != "" {
			lines = append(lines, "        "+fitStyled(st.muted.Render(oneLine(deref(r.Message))), iw-9, g.ellipsis))
		}
	}
	hint := "enter focuses the rules: n adds, c adds a test case, t runs the tests, d deletes"
	if focused {
		hint = "n add " + g.dot + " c add test case " + g.dot + " t run tests " + g.dot + " d delete " + g.dot + " y copy id"
	}
	lines = append(lines, "", " "+st.muted.Render(g.text(hint)))
	return keepInView(lines, cursorAt, ih)
}

// lcFormLines are a sentence form drawn in place of row r. An edit of a
// transition (its guard) keeps the row above it, so the form says which
// transition it edits.
func (m *Model) lcFormLines(r lcRow, f *form, iw int) []string {
	var lines []string
	if r.kind == lcTransition {
		lines = append(lines, " "+m.row(m.lcRowText(r, false), "", iw-2, false))
	}
	return append(lines, f.sentenceLines(m.st, m.g, iw-3, "   ")...)
}

// enforcementGlyph is how far generated specs enforce a rule: native,
// extension or docs only.
func (m *Model) enforcementGlyph(enf string, cur bool) string {
	st, g := m.st, m.g
	switch enf {
	case model.EnforceNative:
		return st.on(st.success, cur).Render(g.native)
	case model.EnforceExtension:
		return st.on(st.accent, cur).Render(g.extension)
	}
	return st.on(st.warning, cur).Render(g.docs)
}

// elemProblems are validate's errors and warnings about the element meta
// identifies (a transition's guard or a rule's expression that does not
// type-check, say), errors first.
func (m *Model) elemProblems(meta *model.DocMeta) []contract.Problem {
	frag := fragment(meta)
	if frag == "" {
		return nil
	}
	return m.ruleIdx().byFrag[frag] // indexed once per snapshot
}

// probMark is the inline mark of a row with problems: ✖ for an error,
// else ⚠.
func (m *Model) probMark(ps []contract.Problem, cur bool) string {
	if ps[0].Severity == contract.SeverityError {
		return m.st.on(m.st.er, cur).Render(m.g.errG)
	}
	return m.st.on(m.st.warning, cur).Render(m.g.warn)
}

// focusedBehaviourProblems are the problems of the Lifecycle or Rules row
// under the cursor, for the bottom strip.
func (m *Model) focusedBehaviourProblems() []contract.Problem {
	switch {
	case m.inTab("Lifecycle"):
		if rows := m.lcRows(); m.lcCur.row < len(rows) && rows[m.lcCur.row].kind == lcTransition {
			return m.elemProblems(rows[m.lcCur.row].tr.Meta)
		}
	case m.inTab("Rules"):
		if rows := m.ruleRows(); m.ruleCur.row < len(rows) && rows[m.ruleCur.row] != nil {
			return m.elemProblems(rows[m.ruleCur.row].Meta)
		}
	}
	return nil
}

// ruleState is a rule's right column: its last test run on the current
// project, else how many cases it has.
func (m *Model) ruleState(r *model.DocRule, cur bool) string {
	st, g := m.st, m.g
	n := len(r.Tests)
	if run, ok := m.ruleRuns[r.ID]; ok && run.stamp == m.snap.stamp {
		switch {
		case run.running:
			return st.on(st.accent, cur).Render(m.spinGlyph() + " testing")
		case run.errored:
			return st.on(st.er, cur).Render(g.errG + " error (! shows it)")
		case run.failed > 0:
			return st.on(st.er, cur).Render(g.errG + " " + strconv.Itoa(run.passed) + "/" + strconv.Itoa(run.passed+run.failed) + " pass")
		default:
			return st.on(st.success, cur).Render(g.check + " " + strconv.Itoa(run.passed) + "/" + strconv.Itoa(run.passed+run.failed) + " pass")
		}
	}
	return st.on(st.muted, cur).Render(strconv.Itoa(n) + " case" + plural(n))
}

// sentenceLines draws a one-line form: each field's label and value side
// by side, the focused field's choices under it, then its error and hint.
func (f *form) sentenceLines(st styles, g glyphs, w int, indent string) []string {
	parts := make([]string, 0, len(f.fields))
	for i, fl := range f.fields {
		focused := i == f.cur
		label := st.muted.Render(fl.label)
		if focused {
			label = st.accent.Render(fl.label)
		}
		vw := 0
		switch {
		case fl.check != nil:
			// An expression gets the line: the pane's width, on a line of
			// its own when other fields come first.
			vw = max(w-width(fl.label)-2, 12)
		case !fl.toggle && fl.choices == nil:
			vw = min(max(len(fl.in.val)+1, 12), 28)
		}
		parts = append(parts, label+" "+fl.view(st, g, focused, vw))
	}
	// Fields go side by side while they fit, then on the next line, so
	// the focused one is never cut off in a narrow pane.
	var lines []string
	line := ""
	for _, p := range parts {
		switch {
		case line == "":
			line = p
		case width(line)+2+width(p) <= w:
			line += "  " + p
		default:
			lines = append(lines, indent+fitStyled(line, w, g.ellipsis))
			line = p
		}
	}
	lines = append(lines, indent+fitStyled(line, w, g.ellipsis))
	lines = append(lines, f.field().extra(st, g, len(indent)+2, w+len(indent))...)
	lines = append(lines, f.checkLines(st, g, indent, w)...)
	if f.err != "" {
		for i, l := range wrap(f.err, w-2) {
			lead := g.errG + " "
			if i > 0 {
				lead = pad(width(lead))
			}
			lines = append(lines, indent+st.er.Render(lead+l))
		}
	}
	hint := f.hint
	if f.busy {
		hint = "working" + g.ellipsis
	}
	return append(lines, indent+st.muted.Render(g.text(hint)))
}
