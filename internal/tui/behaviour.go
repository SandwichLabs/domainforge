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
// the rule's ID), n adds, d removes (after a dry run, as everywhere).

import (
	"slices"
	"strconv"
	"strings"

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
	rows := m.lcRows()
	m.lcRow = min(max(m.lcRow, 0), max(len(rows)-1, 0))
	m.lcSel = ""
	if len(rows) > 0 {
		m.lcSel = rows[m.lcRow].key()
	}
	rules := m.ruleRows()
	m.ruleRow = min(max(m.ruleRow, 0), max(len(rules)-1, 0))
	m.ruleSel = ""
	if len(rules) > 0 {
		m.ruleSel = ruleKey(rules[m.ruleRow])
	}
}

// restoreBehaviour puts the Lifecycle and Rules cursors back on their rows
// by identity after a reload.
func (m *Model) restoreBehaviour() {
	if i := slices.IndexFunc(m.lcRows(), func(r lcRow) bool { return r.key() == m.lcSel }); i >= 0 {
		m.lcRow = i
	}
	if i := slices.IndexFunc(m.ruleRows(), func(r *model.DocRule) bool { return ruleKey(r) == m.ruleSel }); i >= 0 {
		m.ruleRow = i
	}
	m.syncBehaviour()
}

// moveRow moves a row cursor by d over n rows (top and bottom included).
func moveRow(cur, d, n int) int { return min(max(cur+d, 0), max(n-1, 0)) }

// rowMove maps the movement keys to a cursor delta.
func rowMove(k string) (int, bool) {
	switch k {
	case "j", "down":
		return 1, true
	case "k", "up":
		return -1, true
	case "<", "home":
		return -1 << 30, true
	case ">", "end":
		return 1 << 30, true
	}
	return 0, false
}

// lifecycleKey handles keys in the focused Lifecycle tab.
func (m *Model) lifecycleKey(k tea.KeyPressMsg) (tea.Cmd, bool) {
	rows := m.lcRows()
	if d, ok := rowMove(k.String()); ok {
		m.lcRow = moveRow(m.lcRow, d, len(rows))
		m.syncBehaviour()
		return nil, true
	}
	if m.lcRow >= len(rows) {
		return nil, false
	}
	r := rows[m.lcRow]
	switch k.String() {
	case "n", "enter":
		switch {
		case k.String() == "enter" && r.kind == lcState:
			// enter on a state: a transition from it.
			c, o := m.selObject()
			if o == nil {
				return nil, true
			}
			return m.newTransition(c, objRef(c, o), r), true
		case k.String() == "enter" && r.kind == lcTransition:
			return nil, true
		}
		return m.lcNew(r), true
	case "I", "T":
		return m.lcMark(r, k.String() == "I"), true
	case "d":
		return m.lcRemove(r), true
	case "y":
		return m.copyRef(m.lcRef(r)), true
	}
	return nil, false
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
					then: m.edited("Added the lifecycle of "+ref, func(m *Model) { m.lcSel = "+s:lifecycle" }),
					fail: formFail,
				})
			}}
	case lcState, lcAddState:
		mref := ref + "#" + r.mach.Name
		initial := !slices.ContainsFunc(r.mach.States, func(s *model.DocState) bool { return deref(s.Initial) })
		mach := r.mach.Name
		m.form = &form{create: true, row: true, sentence: true, at: lcRow{kind: lcAddState, mach: r.mach}.key(), title: "New state of " + mref,
			fields: []*formField{{label: "State"}, {label: "initial", toggle: true, on: initial}, {label: "terminal", toggle: true}},
			hint:   "tab next " + m.g.dot + " space toggles " + m.g.dot + " enter add " + m.g.dot + " esc cancel",
			submit: func(m *Model, v []string) tea.Cmd {
				in := core.MachineStateAddIn{Machine: mref, Name: v[0], Initial: v[1] == "true", Terminal: v[2] == "true"}
				return runOp(m, core.MachineStateAdd(), in, opSpec[core.EditOut]{
					then: m.edited("Added state "+v[0], func(m *Model) { m.lcSel = "s:" + mach + "/" + v[0] }),
					fail: formFail,
				})
			}}
	case lcTransition, lcAddTransition:
		return m.newTransition(c, ref, r)
	}
	return nil
}

// newTransition opens the transition form of r's machine. Its defaults
// never depend on which transition row the cursor is on, so the same keys
// always add the same transition: From is the state under the cursor (enter
// on a state row), else the machine's initial state; To is empty until
// chosen; on is a picker over the context's events.
func (m *Model) newTransition(c *model.DocContext, ref string, r lcRow) tea.Cmd {
	if len(r.mach.States) == 0 {
		return m.say("Add the lifecycle's states first: n on the add-a-state row")
	}
	mref := ref + "#" + r.mach.Name
	var states []string
	from := ""
	for _, s := range r.mach.States {
		states = append(states, s.Name)
		if from == "" && deref(s.Initial) {
			from = s.Name
		}
	}
	if r.kind == lcState {
		from = r.state.Name
	}
	if from == "" {
		from = states[0]
	}
	to := choiceField(m.g.arrow+" To", states, "")
	to.choice, to.unset = -1, true
	on := &formField{label: "on", choices: m.eventChoices(c, r.mach), choice: -1, create: "event"}
	mach := r.mach.Name
	m.form = &form{create: true, row: true, sentence: true, at: lcRow{kind: lcAddTransition, mach: r.mach}.key(), title: "New transition of " + mref,
		fields: []*formField{choiceField("From", states, from), to, on, {label: "if"}},
		hint:   "on: an event of " + c.Name + " (" + m.g.updown + " picks; + create new makes one) " + m.g.dot + " if: an optional CEL guard " + m.g.dot + " enter add " + m.g.dot + " esc cancel",
		submit: func(m *Model, v []string) tea.Cmd {
			in := core.MachineTransitionAddIn{Machine: mref, From: v[0], To: v[1], Event: v[2], Guard: v[3]}
			return runOp(m, core.MachineTransitionAdd(), in, opSpec[core.EditOut]{
				then: func(m *Model, out core.EditOut) tea.Cmd {
					// The transition as core named it (an own-context
					// Context.Event is stored bare).
					key := v[0] + ":" + v[2] + ":" + v[1]
					if i := strings.LastIndexByte(out.Element, '/'); i >= 0 {
						key = out.Element[i+1:]
					}
					ev := v[2]
					if p := strings.SplitN(key, ":", 3); len(p) == 3 {
						ev = p[1]
					}
					m.recentEvents = append([]string{ev}, slices.DeleteFunc(m.recentEvents, func(e string) bool { return e == ev })...)
					if len(m.recentEvents) > 8 {
						m.recentEvents = m.recentEvents[:8]
					}
					return m.edited("Added "+v[0]+" "+m.g.arrow+" "+v[1]+" on "+ev, func(m *Model) {
						m.lcSel = "t:" + mach + "/" + key
					})(m, out)
				},
				fail: formFail,
			})
		}}
	return nil
}

// eventChoices are the events a transition of mc can name: those picked
// this session first, then the machine's own (latest first), then the
// context's other event objects.
func (m *Model) eventChoices(c *model.DocContext, mc *model.DocMachine) []string {
	known := map[string]bool{}
	for _, o := range c.Objects {
		if deref(o.Kind) == model.KindEvent {
			known[o.Name] = true
		}
	}
	for _, t := range mc.Transitions {
		known[t.Event] = true
	}
	out := []string{}
	add := func(e string) {
		if e != "" && known[e] && !slices.Contains(out, e) {
			out = append(out, e)
		}
	}
	for _, e := range m.recentEvents {
		add(e)
	}
	for i := len(mc.Transitions) - 1; i >= 0; i-- {
		add(mc.Transitions[i].Event)
	}
	for _, o := range c.Objects {
		if deref(o.Kind) == model.KindEvent {
			add(o.Name)
		}
	}
	return out
}

// lcMark flips a state's initial (I) or terminal (T) mark.
func (m *Model) lcMark(r lcRow, initial bool) tea.Cmd {
	if r.kind != lcState {
		return m.say("Select a state: I marks it initial, T terminal")
	}
	ref := m.lcRef(r)
	in := core.MachineStateEditIn{State: ref}
	var msg string
	if initial {
		on := !deref(r.state.Initial)
		in.Initial = boolPtr(on)
		msg = r.state.Name + " is initial"
		if !on {
			msg = r.state.Name + " is no longer initial"
		}
	} else {
		on := !deref(r.state.Terminal)
		in.Terminal = boolPtr(on)
		msg = r.state.Name + " is terminal"
		if !on {
			msg = r.state.Name + " is no longer terminal"
		}
	}
	return runOp(m, core.MachineStateEdit(), in, opSpec[core.EditOut]{then: m.edited(msg, nil)})
}

// lcRemove asks to remove the state or transition under the cursor.
func (m *Model) lcRemove(r lcRow) tea.Cmd {
	ref := m.lcRef(r)
	switch r.kind {
	case lcState:
		return confirmRemove(m, "state "+ref, core.Rm(), core.RmIn{Ref: ref, Kind: "state", DryRun: true}, core.RmIn{Ref: ref, Kind: "state", Yes: true})
	case lcTransition:
		return confirmRemove(m, "transition "+ref, core.Rm(), core.RmIn{Ref: ref, Kind: "transition", DryRun: true}, core.RmIn{Ref: ref, Kind: "transition", Yes: true})
	}
	return m.say("Select a state or a transition to remove it")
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
		cur := focused && i == m.lcRow
		if cur {
			cursorAt = len(lines)
		}
		if f := m.form; f != nil && f.at == r.key() && f.sentence {
			lines = append(lines, f.sentenceLines(st, g, iw-3, "   ")...)
			cursorAt = len(lines) - 2 // the form's last line stays in view
			continue
		}
		lines = append(lines, " "+m.row(m.lcRowText(r, cur), "", iw-2, cur))
	}
	if len(o.Machines) == 0 && m.form == nil {
		lines = append([]string{" " + st.muted.Render("No lifecycle yet: its states and the events that move between them.")}, lines...)
		cursorAt++
	}
	hint := "enter focuses the lifecycle: n adds, I/T mark initial/terminal, d removes"
	if focused {
		hint = "n add " + g.dot + " enter transition from state " + g.dot + " I/T marks " + g.dot + " d remove " + g.dot + " y copy"
	}
	if m.form == nil {
		lines = append(lines, "", " "+st.muted.Render(g.text(hint)))
	}
	return keepInView(lines, cursorAt, ih)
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

// ruleRun is the last rule test of a rule, for the snapshot it ran on.
type ruleRun struct {
	stamp          string
	running        bool
	passed, failed int
	// errored: the run could not evaluate the rule (a type error, a
	// missing field): neither a pass nor a count of failures.
	errored bool
}

// rulesKey handles keys in the focused Rules tab.
func (m *Model) rulesKey(k tea.KeyPressMsg) (tea.Cmd, bool) {
	rows := m.ruleRows()
	if d, ok := rowMove(k.String()); ok {
		m.ruleRow = moveRow(m.ruleRow, d, len(rows))
		m.syncBehaviour()
		return nil, true
	}
	if m.ruleRow >= len(rows) {
		return nil, false
	}
	r := rows[m.ruleRow]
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
		return confirmRemove(m, "rule "+r.ID, core.Rm(), core.RmIn{Ref: r.ID, Kind: "rule", DryRun: true}, core.RmIn{Ref: r.ID, Kind: "rule", Yes: true}), true
	case "y":
		if r != nil {
			return m.copyRef(r.ID), true
		}
		return nil, true
	}
	return nil, false
}

// newRule opens the form for a rule of the selected object.
func (m *Model) newRule() tea.Cmd {
	c, o := m.selObject()
	if o == nil {
		return nil
	}
	ref := objRef(c, o)
	m.form = &form{create: true, title: "New rule of " + ref, fields: []*formField{
		textField("Expression", ""), textField("Message", ""), choiceField("Severity", model.RuleSeverities(), "error"),
	}, hint: "a CEL expression over the fields (size(name) > 0), what it says, or both " + m.g.dot + " enter next " + m.g.dot + " esc cancel",
		submit: func(m *Model, v []string) tea.Cmd {
			in := core.RuleAddIn{Object: ref, Expression: v[0], Message: v[1], Severity: v[2]}
			if in.Severity == "error" {
				in.Severity = "" // the default
			}
			return runOp(m, core.RuleAdd(), in, opSpec[core.EditOut]{
				then: func(m *Model, out core.EditOut) tea.Cmd {
					id := strings.TrimPrefix(out.Element, "rule ")
					return m.edited("Added rule "+id, func(m *Model) { m.ruleSel = "r:" + id })(m, out)
				},
				fail: formFail,
			})
		}}
	return nil
}

// newRuleCase opens the form for a test case of the rule under the cursor.
func (m *Model) newRuleCase(r *model.DocRule) tea.Cmd {
	if r == nil {
		return m.say("Select a rule: c adds a test case to it")
	}
	id := r.ID
	m.form = &form{create: true, title: "New test case of " + id, fields: []*formField{
		textField("Payload", "{}"), choiceField("Expect", model.RuleExpectations(), "pass"), textField("Name", ""),
	}, hint: "the payload is the object's fields as JSON or YAML " + m.g.dot + " enter next " + m.g.dot + " esc cancel",
		submit: func(m *Model, v []string) tea.Cmd {
			in := core.RuleCaseAddIn{Rule: id, Payload: v[0], Expect: v[1], Name: v[2]}
			return runOp(m, core.RuleCaseAdd(), in, opSpec[core.EditOut]{
				then: m.edited("Added a test case to "+id, func(m *Model) { m.ruleSel = "r:" + id }),
				fail: formFail,
			})
		}}
	return nil
}

// testRule runs the rule's test cases. The result is the rule's, for the
// project as it was when the run started: it never lands on another rule,
// and a change since makes it stale (not shown).
func (m *Model) testRule(r *model.DocRule) tea.Cmd {
	if r == nil {
		return m.say("Select a rule: t runs its test cases")
	}
	id := r.ID
	if len(r.Tests) == 0 {
		return m.say(id + " has no test cases yet: c adds one")
	}
	stamp, n := m.snap.stamp, len(r.Tests)
	if m.ruleRuns == nil {
		m.ruleRuns = map[string]ruleRun{}
	}
	m.ruleRuns[id] = ruleRun{stamp: stamp, running: true}
	return readOp(m, m.ctx, core.RuleTest(), core.RuleTestIn{Rule: id}, func(m *Model, res core.Result[core.RuleTestOut], err error, line string) tea.Cmd {
		run := ruleRun{stamp: stamp}
		if err != nil {
			ps := contract.ProblemsOf(err)
			if len(ps) == 0 {
				ps = []contract.Problem{{Code: "internal", Severity: contract.SeverityError, Message: err.Error()}}
			}
			for _, p := range ps {
				if p.Code == model.CodeRuleTestFailed {
					run.failed++
				} else {
					run.errored = true
				}
			}
			run.passed = max(n-run.failed, 0)
			m.ruleRuns[id] = run
			m.logLine(line, true, "")
			m.fail(ps)
			return nil
		}
		run.passed, run.failed = res.Data.Passed, res.Data.Failed
		m.ruleRuns[id] = run
		m.logLine(line, false, "")
		return m.say(m.g.check + " " + id + ": " + strconv.Itoa(run.passed) + " passed, " + strconv.Itoa(run.failed) + " failed")
	})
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
		cur := focused && i == m.ruleRow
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
	hint := "enter focuses the rules: n adds, c adds a test case, t runs the tests, d removes"
	if focused {
		hint = "n add " + g.dot + " c add test case " + g.dot + " t run tests " + g.dot + " d remove " + g.dot + " y copy id"
	}
	lines = append(lines, "", " "+st.muted.Render(g.text(hint)))
	return keepInView(lines, cursorAt, ih)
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
	var errs, warns []contract.Problem
	for _, p := range m.snap.problems {
		if model.Fragment(p.URI) != frag {
			continue
		}
		switch p.Severity {
		case contract.SeverityError:
			errs = append(errs, p)
		case contract.SeverityWarning:
			warns = append(warns, p)
		}
	}
	return append(errs, warns...)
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
		if rows := m.lcRows(); m.lcRow < len(rows) && rows[m.lcRow].kind == lcTransition {
			return m.elemProblems(rows[m.lcRow].tr.Meta)
		}
	case m.inTab("Rules"):
		if rows := m.ruleRows(); m.ruleRow < len(rows) && rows[m.ruleRow] != nil {
			return m.elemProblems(rows[m.ruleRow].Meta)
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
		if !fl.toggle && fl.choices == nil {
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
