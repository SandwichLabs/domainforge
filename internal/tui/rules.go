//go:build !js

package tui

// The Rules workspace: every rule of the project, read from the snapshot
// (export carries each object's rules, its fields' constraints and its
// machines' guards; validate's problems mark them), edited through the same
// core operations as the CLI and the shared rule editor (rules_edit.go) and
// guard editor (lifecycle_edit.go). Its reads are explicit: t and T run
// tests (rule test --report), S scaffolds samples (rule scaffold), the Output tab
// locates the rule in the generated files (gen locate); none runs on a
// snapshot.
//
// Panels: [1] Rule sets (each context, then each object with rules),
// [2] the set's rules (field constraints read-only, object rules, guards),
// [3] Problems (validate's rule.* findings, project-wide). Cursors are
// anchored by identity (URI fragment, then reference). What every verb
// acts on is rwRule(): the rule under [2]'s cursor, which [3]'s cursor
// moves to the rule its problem is about, so the main pane, the strip,
// the palette and the keys always name one rule.

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// Rules panels.
const (
	rSets = iota
	rRules
	rProblems
	numRulePanels
)

var rulePanelTitles = [numRulePanels]string{"Rule sets", "Rules", "Problems"}

// A rule's main-pane tabs.
var ruleTabs = []string{"Editor", "Tests", "Output", "Links", "Sources"}

const (
	rtEditor = iota
	rtTests
	rtOutput
	rtLinks
	rtSources
)

// Kinds of rule entries, in model order within an object.
const (
	rkField = iota // a field's constraints (edited in Domain › Fields)
	rkRule         // an object's rule, R-nnn
	rkGuard        // a transition's guard
)

// rulesWS is the Rules workspace's state, a value on Model.
type rulesWS struct {
	focus, last int
	cur         [numRulePanels]cursor[selection]
	filter      [numRulePanels]string // / narrows [1] and [2]
	tab         int
	scroll      int
	srcCur      cursor[string] // the Sources tab, by source key
	// The Tests tab's cursor (a case index; the add row is len), anchored
	// by the case's name when it has one; the Links tab's, by REQ ID.
	caseCur cursor[string]
	linkCur cursor[string]
	out     locateState // the Output tab's gen locate of the rule
	scaf    scaffoldRun
	// scafFull shows the proposal's samples in full (v), not one line each.
	scafFull bool
	trace    caseTrace // x's run of the case it was pressed on (rules_trace.go)
}

// scaffoldRun is S's proposal for one rule, for the snapshot it ran on.
type scaffoldRun struct {
	id, stamp string
	busy      bool
	out       *core.RuleScaffoldOut
	err       []contract.Problem
}

func (m *Model) rwSet() *setEntry {
	if i := m.rwSetAt(); i >= 0 {
		return &m.ruleIdx().sets[i]
	}
	return nil
}

// rwRuleIDs are the indexes (into the set's entries) of [2]'s rows.
func (m *Model) rwRuleIDs() []int {
	x, si := m.ruleIdx(), m.rwSetAt()
	if si < 0 {
		return nil
	}
	q := strings.ToLower(m.rw.filter[rRules])
	ids := make([]int, 0, len(x.setRules[si]))
	for i, e := range x.setRules[si] {
		if q == "" || strings.Contains(strings.ToLower(e.id()+" "+e.summary()), q) {
			ids = append(ids, i)
		}
	}
	return ids
}

// rwRules are the focused set's entries ([2]'s rows).
func (m *Model) rwRules() []ruleEntry {
	x, si := m.ruleIdx(), m.rwSetAt()
	if si < 0 {
		return nil
	}
	if m.rw.filter[rRules] == "" {
		return x.setRules[si]
	}
	var out []ruleEntry
	for _, i := range m.rwRuleIDs() {
		out = append(out, x.setRules[si][i])
	}
	return out
}

// rwRule is what the verbs act on: the entry under [2]'s cursor.
func (m *Model) rwRule() *ruleEntry {
	rs := m.rwRules()
	if i := m.rw.cur[rRules].row; i >= 0 && i < len(rs) {
		e := rs[i]
		return &e
	}
	return nil
}

// isRuleProblem reports whether p belongs in [3]: a rule finding
// (rule.*: type errors of rules and guards, failing cases, duplicate IDs,
// bad constraints, cases not run) or a case's unknown payload key.
func isRuleProblem(p contract.Problem) bool {
	return strings.HasPrefix(p.Code, "rule.") || p.Code == model.CodeUnknownPayloadKey
}

// rwProblems are [3]'s problems: validate's rule findings, errors first.
func (m *Model) rwProblems() []contract.Problem { return m.ruleIdx().problems }

func probKey(p contract.Problem) string { return p.Code + "\x00" + p.URI + "\x00" + p.Message }

// rwItems are a panel's items as selections, in order.
func (m *Model) rwItems(p int) []selection {
	x := m.ruleIdx()
	switch p {
	case rSets:
		if m.rw.filter[rSets] == "" {
			return x.setSels
		}
		var out []selection
		for _, i := range m.rwSetIDs() {
			out = append(out, x.setSels[i])
		}
		return out
	case rRules:
		si := m.rwSetAt()
		if si < 0 {
			return nil
		}
		if m.rw.filter[rRules] == "" {
			return x.ruleSels[si]
		}
		var out []selection
		for _, i := range m.rwRuleIDs() {
			out = append(out, x.ruleSels[si][i])
		}
		return out
	case rProblems:
		return x.probSels
	}
	return nil
}

// rulesFilterKey edits the focused list's filter (/): typing narrows it,
// enter keeps it, esc clears it; the cursor goes to the first match.
func (m *Model) rulesFilterKey(k tea.KeyPressMsg) tea.Cmd {
	rw := &m.rw
	p := rw.focus
	if p != rSets && p != rRules {
		m.filtering = false
		return nil
	}
	switch k.String() {
	case "esc":
		rw.filter[p], m.filtering = "", false
	case "enter":
		m.filtering = false
		return nil
	case "backspace":
		if r := []rune(rw.filter[p]); len(r) > 0 {
			rw.filter[p] = string(r[:len(r)-1])
		}
	case "up", "down":
		m.filtering = false
		return m.rulesKey(k)
	default:
		if k.Text == "" || k.Mod&(tea.ModCtrl|tea.ModAlt) != 0 {
			return nil
		}
		rw.filter[p] += k.Text
	}
	rw.cur[p].row = 0
	if p == rSets {
		rw.cur[rRules].row = 0
	}
	was := rw.cur[rRules].key
	m.syncRules()
	if rw.cur[rRules].key != was {
		rw.caseCur.row, rw.linkCur.row, rw.scroll = 0, 0, 0
		rw.srcCur = cursor[string]{}
		m.syncRuleTabs()
	}
	return nil
}

// syncRules records the items under the cursors (sets first: [2] is the
// set's).
func (m *Model) syncRules() {
	rw := &m.rw
	for p := range numRulePanels {
		rw.cur[p].sync(m.rwItems(p))
	}
	m.syncRuleTabs()
}

// restoreRules puts every cursor back on its element by identity (then
// name) after a reload, in panel order; the tabs' cursors follow.
func (m *Model) restoreRules() {
	rw := &m.rw
	for p := range numRulePanels {
		// [2]'s items are [1]'s set's; a filter may empty a list for a while.
		rw.cur[p].reanchor(m.rwItems(p))
	}
	// [3]'s cursor is followed only when it moves or [3] is focused, not
	// on a reload: [2] stays where the write put it (a fixed problem is
	// gone, and [3]'s cursor slides onto another rule's).
	cases, links := m.ruleTabKeys()
	rw.caseCur.restore(cases)
	rw.linkCur.restore(links)
}

// syncRuleTabs clamps the Tests and Links cursors to the rule's cases and
// links and records what they are on.
func (m *Model) syncRuleTabs() {
	cases, links := m.ruleTabKeys()
	m.rw.caseCur.sync(cases)
	m.rw.linkCur.sync(links)
}

// ruleTabKeys are the Tests tab's rows (each case by its name, "" when it
// has none, so an unnamed case is never found again by name; then the add
// row, "") and the Links tab's (each requirement), for the rule under [2].
func (m *Model) ruleTabKeys() (cases, links []string) {
	r := m.rwRule()
	if r == nil || r.kind != rkRule {
		return []string{""}, nil
	}
	for _, t := range r.rule.Tests {
		cases = append(cases, t.Name)
	}
	return append(cases, ""), r.rule.Requirements
}

// rwFocus focuses a panel (or the main pane).
func (m *Model) rwFocus(p int) {
	rw := &m.rw
	rw.focus = p
	if p != focusMain {
		rw.last = p
	}
	if p == rProblems {
		// The verbs act on the highlighted problem's rule.
		m.rwFollowProblem()
	}
}

// rwMove moves the focused panel's cursor, or the main pane's.
func (m *Model) rwMove(d int) {
	rw := &m.rw
	p := rw.focus
	if p == focusMain {
		m.rwMainMove(d)
		return
	}
	n := len(m.rwItems(p))
	if n == 0 {
		return
	}
	was := rw.cur[rRules].key
	rw.cur[p].row = moveRow(rw.cur[p].row, d, n)
	switch p {
	case rSets:
		rw.cur[rRules].row = 0
	case rProblems:
		m.syncRules()
		m.rwFollowProblem()
	}
	m.syncRules()
	if rw.cur[rRules].key != was {
		rw.caseCur.row, rw.linkCur.row, rw.scroll = 0, 0, 0
		rw.srcCur = cursor[string]{}
		m.syncRuleTabs()
	}
}

// rwMainMove moves within the main pane's tab.
func (m *Model) rwMainMove(d int) {
	rw := &m.rw
	switch rw.tab {
	case rtTests:
		if r := m.rwRule(); r != nil && r.kind == rkRule {
			rw.caseCur.row = moveRow(rw.caseCur.row, d, len(r.rule.Tests)+1)
		}
		m.syncRuleTabs()
	case rtOutput:
		n := 0
		if out := m.rwOutput(); out != nil {
			n = len(out.Locations)
		}
		rw.out.row = moveRow(rw.out.row, d, n)
	case rtLinks:
		if r := m.rwRule(); r != nil && r.kind == rkRule {
			rw.linkCur.row = moveRow(rw.linkCur.row, d, len(r.rule.Requirements))
		}
		m.syncRuleTabs()
	default:
		rw.scroll = max(min(rw.scroll+d, 1<<20), 0)
	}
}

// rwFollowProblem selects, in [1] and [2], the rule [3]'s problem is
// about (by its URI's identity), so every verb and the main pane act on
// it.
func (m *Model) rwFollowProblem() {
	ps := m.rwProblems()
	i := m.rw.cur[rProblems].row
	if i >= len(ps) {
		return
	}
	m.rwSelectProblem(ps[i])
}

// locName is how a problem's location names the entry, for an element
// with no identity yet (written by hand): R-001, Order.quantity,
// Order#lifecycle/Placed:PaymentReceived:Paid.
func (e ruleEntry) locName() string {
	switch e.kind {
	case rkField:
		return e.o.Name + "." + e.fld.Name
	case rkGuard:
		return e.o.Name + "#" + e.mach.Name + "/" + trKey(e.tr)
	}
	return e.rule.ID
}

// ruleOfProblem finds the entry a problem is about: by its URI's
// identity, else by the element its location names.
func (m *Model) ruleOfProblem(p contract.Problem) (ruleEntry, bool) {
	x := m.ruleIdx()
	if frag := model.Fragment(p.URI); frag != "" {
		e, ok := x.entryFrag[frag]
		return e, ok
	}
	if elem := locElement(p.Location); elem != "" {
		e, ok := x.entryLoc[elem]
		return e, ok
	}
	return ruleEntry{}, false
}

// rwSelectProblem selects the entry p is about (its object's set and its
// row), reporting whether there is one.
func (m *Model) rwSelectProblem(p contract.Problem) bool {
	e, ok := m.ruleOfProblem(p)
	if ok {
		m.rwSelectEntry(e)
	}
	return ok
}

// rwSelectEntry puts [1] on e's object (or keeps its context when that is
// the set shown) and [2] on e.
func (m *Model) rwSelectEntry(e ruleEntry) {
	rw := &m.rw
	if s := m.rwSet(); s == nil || s.c != e.c || (s.o != nil && s.o != e.o) {
		rw.cur[rSets].key = setEntry{e.c, e.o}.sel()
		if i := find(m.rwItems(rSets), rw.cur[rSets].key); i >= 0 {
			rw.cur[rSets].row = i
		}
	}
	rw.cur[rRules].key = e.sel()
	if i := find(m.rwItems(rRules), rw.cur[rRules].key); i >= 0 {
		rw.cur[rRules].row = i
	}
	for p := range rProblems {
		xs := m.rwItems(p)
		if rw.cur[p].row < len(xs) {
			rw.cur[p].key = xs[rw.cur[p].row]
		}
	}
	m.syncRuleTabs()
}

// rwSelectRule is a ruleSelect for the Rules workspace: after the write,
// [1] and [2] go to the rule (by ID): [1] keeps a set that lists it (its
// context, or its object), else takes its object's.
func (m *Model) rwSelectRule() ruleSelect {
	return func(m *Model, id, obj string) {
		m.rw.cur[rRules].key = selection{name: id}
		c, o := m.objectNamed(obj)
		if o == nil {
			return
		}
		if s := m.rwSet(); s == nil || s.c != c || (s.o != nil && s.o != o) {
			m.rw.cur[rSets].key = setEntry{c, o}.sel()
		}
	}
}

// rwSelectGuard puts [2] on a guard after the guard editor's write.
func (m *Model) rwSelectGuard(e ruleEntry) lcSelect {
	t := e.machine()
	return lcSelect{
		state:      func(*Model, string) {},
		transition: func(m *Model, k string) { m.rw.cur[rRules].key = selection{name: t.ref() + "/" + k} },
	}
}

// rulesKey handles a key in the Rules workspace.
func (m *Model) rulesKey(k tea.KeyPressMsg) tea.Cmd {
	if m.snap.state != stateReady {
		return nil
	}
	rw := &m.rw
	if rw.focus == focusMain {
		if cmd, ok := m.rulesMainKey(k); ok {
			return cmd
		}
	}
	if d, ok := rowMove(k.String()); ok {
		m.rwMove(d)
		return nil
	}
	s := k.String()
	switch s {
	case "tab":
		switch {
		case rw.focus == focusMain:
			m.rwFocus(0)
		case rw.focus == numRulePanels-1:
			m.rwFocus(focusMain)
		default:
			m.rwFocus(rw.focus + 1)
		}
	case "shift+tab":
		switch rw.focus {
		case focusMain:
			m.rwFocus(numRulePanels - 1)
		case 0:
			m.rwFocus(focusMain)
		default:
			m.rwFocus(rw.focus - 1)
		}
	case "1", "2", "3":
		m.rwFocus(int(s[0] - '1'))
	case "[", "]":
		d := 1
		if s == "[" {
			d = len(ruleTabs) - 1
		}
		rw.tab = (rw.tab + d) % len(ruleTabs)
		rw.scroll = 0
	case "esc", "h", "left":
		// Out of the main pane to its list; only esc leaves Rules, back
		// where a jump (Domain's o) came from.
		switch {
		case rw.focus == focusMain:
			rw.focus = rw.last
		case s == "esc" && m.backWS >= 0:
			m.ws, m.backWS = m.backWS, -1
		}
	case "enter", "l", "right":
		switch {
		case rw.focus == rProblems:
			return m.rwProblemJump()
		case rw.focus != focusMain && m.rwRule() != nil:
			m.rwFocus(focusMain)
		}
	case "n":
		return m.rwNew()
	case "e":
		return m.rwEdit()
	case "d":
		return m.rwDelete()
	case "t":
		return m.rwTest()
	case "T":
		return m.testAll()
	case "S":
		return m.rwScaffold()
	case "a":
		return m.rwAccept()
	case "v":
		if sc := m.scaffoldShown(); sc != nil && sc.out != nil {
			m.rw.scafFull = !m.rw.scafFull
			m.rw.tab = rtTests
			return nil
		}
		return m.say("v shows a proposal's samples in full: S proposes them first")
	case "x":
		return m.say("x explains a test case: in the Tests tab (enter, then [ ]), on the case")
	case "z":
		return m.rwUnfold()
	case "L":
		return m.rwLink()
	case "o":
		return m.rwToDomain()
	case "y":
		if r := m.rwRule(); r != nil {
			return m.copyRef(r.ref())
		}
		return m.say("No rule to copy")
	case ".":
		return m.rwQuickFix()
	case "/":
		if rw.focus != rSets && rw.focus != rRules {
			return m.say("/ filters [1] Rule sets and [2] Rules")
		}
		m.filtering = true
	}
	return nil
}

// rulesMainKey handles the keys of the main pane's tab; ok is false for
// the keys it leaves to the workspace.
// testsKey handles the Tests tab's keys on entry r; ok is false for the
// keys it leaves to the workspace.
func (m *Model) testsKey(r *ruleEntry, s string) (tea.Cmd, bool) {
	rw := &m.rw
	switch s {
	case "x":
		return m.rwExplain(), true
	case "J", "K":
		return m.rwTraceScroll(s), true
	}
	if r == nil || r.kind != rkRule {
		return nil, false
	}
	tests := r.rule.Tests
	switch s {
	case "n":
		return m.caseForm(r.rule.ID, objRef(r.c, r.o), nil, -1, m.rwSelectRule()), true
	case "e", "enter":
		if rw.caseCur.row >= len(tests) {
			return m.caseForm(r.rule.ID, objRef(r.c, r.o), nil, -1, m.rwSelectRule()), true
		}
		if _, why, ok := caseRefOf(tests, rw.caseCur.row); !ok {
			return m.say(why), true
		}
		return m.caseForm(r.rule.ID, objRef(r.c, r.o), tests[rw.caseCur.row], rw.caseCur.row, m.rwSelectRule()), true
	case "d":
		if rw.caseCur.row >= len(tests) {
			return m.say("Select a case: d deletes it"), true
		}
		if _, why, ok := caseRefOf(tests, rw.caseCur.row); !ok {
			return m.say(why), true
		}
		return m.removeCase(r.rule.ID, tests[rw.caseCur.row], rw.caseCur.row), true
	}
	return nil, false
}

func (m *Model) rulesMainKey(k tea.KeyPressMsg) (tea.Cmd, bool) {
	rw := &m.rw
	r := m.rwRule()
	s := k.String()
	switch rw.tab {
	case rtSources:
		if r == nil {
			return nil, false
		}
		return m.sourcesKey(m.rulesSources(*r), k)
	case rtEditor:
		if s == "enter" {
			return m.rwEdit(), true
		}
	case rtTests:
		return m.testsKey(r, s)
	case rtOutput:
		if s == "enter" {
			out := m.rwOutput()
			if out == nil || rw.out.row >= len(out.Locations) {
				return m.say("No generated line to open"), true
			}
			l := out.Locations[rw.out.row]
			return m.openGenerated(l.File, l.From), true
		}
	case rtLinks:
		switch s {
		case "n", "enter":
			return m.rwLink(), true
		case "d":
			return m.rwUnlink(), true
		}
	}
	return nil, false
}

// rwNew is n: a new rule, of the focused set's object (or the rule's)
// by default; the form's object picker chooses another.
func (m *Model) rwNew() tea.Cmd {
	def := ""
	if s := m.rwSet(); s != nil && s.o != nil {
		def = s.ref()
	} else if r := m.rwRule(); r != nil {
		def = objRef(r.c, r.o)
	} else if s != nil && len(s.c.Objects) > 0 {
		def = objRef(s.c, s.c.Objects[0])
	}
	return m.ruleForm(def, true, m.rwSelectRule())
}

// rwEdit is e: the rule's editor, the guard's (shared with Flows and the
// Lifecycle tab), or for a field's constraints the way to Domain.
func (m *Model) rwEdit() tea.Cmd {
	r := m.rwRule()
	switch {
	case r == nil:
		return m.say("Select a rule ([2]) to edit it")
	case r.kind == rkField:
		return m.say("Field constraints are edited in Domain " + m.g.crumb + " Fields: o opens " + r.ref() + " there")
	case r.kind == rkGuard:
		m.rw.tab = rtEditor
		return m.guardForm(r.machine(), r.tr, "rules", m.rwSelectGuard(*r))
	}
	m.rw.tab = rtEditor
	return m.ruleEditForm(r.c, r.o, r.rule, m.rwSelectRule())
}

// rwDelete is d on [2]: the rule (with its cases), after the confirm. A
// guard is cleared in its editor; a field's constraints in Domain.
func (m *Model) rwDelete() tea.Cmd {
	r := m.rwRule()
	switch {
	case r == nil:
		return m.say("Select a rule ([2]) to delete it")
	case r.kind == rkField:
		return m.say("Field constraints are removed in Domain " + m.g.crumb + " Fields: o opens " + r.ref() + " there")
	case r.kind == rkGuard:
		return m.say("A guard goes with its transition: e and an empty guard clears it")
	}
	return m.removeRule(r.rule)
}

// rwTest is t: the rule's test cases.
func (m *Model) rwTest() tea.Cmd {
	r := m.rwRule()
	switch {
	case r == nil:
		return m.say("Select a rule ([2]): t runs its test cases")
	case r.kind != rkRule:
		return m.say("Only object rules have stored cases: domainforge rule test " + r.ref() + " --payload '{…}' evaluates one")
	}
	m.rw.tab = rtTests
	return m.testRule(r.rule)
}

// rwScaffold is S: rule scaffold proposes a valid and an invalid sample,
// shown in the Tests tab; a accepts them as cases.
func (m *Model) rwScaffold() tea.Cmd {
	r := m.rwRule()
	switch {
	case r == nil:
		return m.say("Select a rule ([2]): S proposes test cases for it")
	case r.kind != rkRule:
		return m.say("S scaffolds cases of an object rule (R-nnn)")
	case deref(r.rule.Expression) == "":
		return m.say(r.rule.ID + " is a rule in prose only: there is nothing to sample")
	}
	id, stamp := r.rule.ID, m.snap.stamp
	m.rw.tab = rtTests
	m.rw.scaf = scaffoldRun{id: id, stamp: stamp, busy: true}
	return readOp(m, m.ctx, core.RuleScaffold(), core.RuleScaffoldIn{Rule: id}, func(m *Model, res core.Result[core.RuleScaffoldOut], err error, line string) tea.Cmd {
		sc := &m.rw.scaf
		if sc.id != id || sc.stamp != stamp {
			return nil // S again on another rule or project since
		}
		sc.busy = false
		m.logLine(line, err != nil, "")
		if err != nil {
			sc.err = contract.ProblemsOf(err)
			if len(sc.err) == 0 {
				sc.err = []contract.Problem{{Code: "internal", Severity: contract.SeverityError, Message: err.Error()}}
			}
			return nil
		}
		out := res.Data
		sc.out = &out
		return nil // a, held while the proposal was on its way, replays (readMsg)
	})
}

// scaffoldShown is the proposal for the rule shown, if it is current.
func (m *Model) scaffoldShown() *scaffoldRun {
	r := m.rwRule()
	sc := &m.rw.scaf
	if r == nil || r.kind != rkRule || sc.id != r.rule.ID || sc.stamp != m.snap.stamp || (sc.out == nil && sc.err == nil && !sc.busy) {
		return nil
	}
	return sc
}

// offer is how a scaffolded sample is offered as a case: ticked by
// default only when the rule does what the sample is for (passes the
// valid one, fails the invalid one), and why not otherwise. The proposal
// lines and the accept form both say it.
func offer(s core.ScaffoldSample, invalid bool) (tick bool, why string) {
	switch {
	case s.Result == model.ResultError:
		return false, "the rule cannot evaluate it"
	case invalid && s.Result == model.ResultPass:
		return false, "the rule does not catch this"
	case !invalid && s.Result == model.ResultFail:
		return true, "the rule fails a sample its types allow"
	}
	return true, ""
}

// rwAccept is a: the scaffolded samples as new cases. A form lists both
// with the expectation the rule's outcome prefills; a sample the rule
// does not treat as its kind (an invalid one that passes, one it cannot
// evaluate) starts unticked, saying why. enter adds the ticked ones in one
// rule case add, so they all go in or none does.
func (m *Model) rwAccept() tea.Cmd {
	sc := m.scaffoldShown()
	switch {
	case sc == nil:
		return m.say("S proposes test cases first; a accepts them")
	case sc.busy:
		return nil // waits (rwWaits); not reached
	case sc.out == nil:
		why := "the proposal did not run"
		if len(sc.err) > 0 {
			why = oneLine(sc.err[0].Message)
		}
		if hasCode(sc.err, model.CodeRuleTypeError) {
			return m.say("Nothing to accept: " + sc.id + " does not type-check (" + why + "); fix the rule first (e), then S")
		}
		return m.say("Nothing to accept: " + why + "; S again")
	}
	id, out := sc.id, *sc.out
	type cand struct {
		s  core.ScaffoldSample
		ok bool
	}
	tick, why := offer(out.Valid, false)
	cands := []cand{{out.Valid, tick}}
	whys := []string{why}
	if out.Invalid != nil {
		tick, why := offer(*out.Invalid, true)
		cands = append(cands, cand{*out.Invalid, tick})
		whys = append(whys, why)
	}
	var fields []*formField
	for i, c := range cands {
		expect := c.s.Result
		if expect == model.ResultError {
			expect = model.ResultFail
		}
		label := "Add " + c.s.Name
		if whys[i] != "" {
			label += " (" + whys[i] + ")"
		}
		fields = append(fields, &formField{label: label, toggle: true, on: c.ok},
			choiceField("expects", model.RuleExpectations(), expect))
	}
	stamp := sc.stamp
	m.form = &form{create: true, at: "scaffold:" + id, title: "Scaffolded cases of " + id, fields: fields,
		hint: "space ticks " + m.g.dot + " " + g2(m.g, "←→", "left/right") + " expectation " + m.g.dot + " enter adds the ticked ones " + m.g.dot + " esc cancel",
		submit: func(m *Model, v []string) tea.Cmd {
			if stamp != m.snap.stamp {
				m.closeFormNow()
				return m.say("The project changed since the proposal: S again")
			}
			var adds []string
			for i, c := range cands {
				if v[2*i] == "true" {
					adds = append(adds, caseJSON(c.s.Name, v[2*i+1], c.s.Payload))
				}
			}
			if len(adds) == 0 {
				m.closeFormNow()
				return m.say("Nothing ticked: no case added")
			}
			return m.addCases(id, adds)
		}}
	return nil
}

// caseJSON is one case as rule case add --case takes it.
func caseJSON(name, expect string, payload map[string]any) string {
	b, err := json.Marshal(struct {
		Name    string         `json:"name"`
		Expect  string         `json:"expect"`
		Payload map[string]any `json:"payload"`
	}{name, expect, model.PayloadOrEmpty(payload)})
	if err != nil {
		return `{"name": ` + strconv.Quote(name) + `, "expect": ` + strconv.Quote(expect) + `}`
	}
	return string(b)
}

// addCases adds the accepted cases in one rule case add (one write, one
// log line, one undo step: all or none); the Tests cursor goes to the
// first of them.
func (m *Model) addCases(id string, adds []string) tea.Cmd {
	first := -1
	if r := m.rwRule(); r != nil && r.kind == rkRule && r.rule.ID == id {
		first = len(r.rule.Tests)
	}
	return runOp(m, core.RuleCaseAdd(), core.RuleCaseAddIn{Rule: id, Case: adds}, opSpec[core.EditOut]{
		then: func(m *Model, out core.EditOut) tea.Cmd {
			m.rw.scaf = scaffoldRun{}
			return m.edited("Added "+plainCount(len(adds), "scaffolded case")+" to "+id, func(m *Model) {
				if first >= 0 {
					m.rw.caseCur.row, m.rw.caseCur.key = first, ""
				}
			})(m, out)
		},
		fail: formFail,
	})
}

// rwLink is L: link the rule to a requirement it satisfies, picked from
// those it does not link yet.
func (m *Model) rwLink() tea.Cmd {
	r := m.rwRule()
	if r == nil || r.kind != rkRule {
		return m.say("Only object rules (R-nnn) link requirements")
	}
	id := r.rule.ID
	var reqs []string
	for _, q := range m.snap.doc.Requirements {
		if !slices.Contains(r.rule.Requirements, q.ID) {
			reqs = append(reqs, q.ID+"  "+oneLine(deref(q.Title)))
		}
	}
	if len(reqs) == 0 {
		return m.say("No requirement left to link: Domain's [4] adds one")
	}
	m.rw.tab = rtLinks
	m.form = &form{create: true, row: true, sentence: true, at: "rules", title: "Link " + id + " to a requirement",
		fields: []*formField{choiceField("Satisfies", reqs, reqs[0])},
		hint:   "type to filter " + m.g.dot + " " + m.g.updown + " pick " + m.g.dot + " enter link " + m.g.dot + " esc cancel",
		submit: func(m *Model, v []string) tea.Cmd {
			req, _, _ := strings.Cut(v[0], " ")
			return runOp(m, core.RuleLink(), core.RuleLinkIn{Rule: id, ID: req}, opSpec[core.EditOut]{
				then: m.edited("Linked "+id+" to "+req, func(m *Model) { m.rw.linkCur.key = req }),
				fail: formFail,
			})
		}}
	return nil
}

// rwUnlink is d in the Links tab: the link under the cursor, after a
// confirm naming it (Cancel is the default). The rule and requirement are
// captured now: a confirm never acts on another row.
func (m *Model) rwUnlink() tea.Cmd {
	r := m.rwRule()
	if r == nil || r.kind != rkRule || m.rw.linkCur.row >= len(r.rule.Requirements) {
		return m.say("Select a link: d unlinks it")
	}
	id, req := r.rule.ID, r.rule.Requirements[m.rw.linkCur.row]
	what := "a requirement that is not in the project (the link dangles)"
	for _, q := range m.snap.doc.Requirements {
		if q.ID == req {
			what = oneLine(deref(q.Title))
		}
	}
	m.confirm = &confirmBox{title: "Unlink " + id + " from " + req + "?", action: "Unlink",
		lines: []string{id + " will no longer say it satisfies " + req + ": " + what + ".", "The rule and the requirement stay."},
		run: func(m *Model) tea.Cmd {
			return runOp(m, core.RuleUnlink(), core.RuleLinkIn{Rule: id, ID: req}, opSpec[core.EditOut]{
				then: m.edited("Unlinked "+id+" from "+req, nil),
			})
		}}
	return nil
}

// rwToDomain is o: the rule's object in Domain, on the tab that edits it
// (Rules for a rule, Fields for a field's constraints, Lifecycle for a
// guard), its row under the cursor; esc there comes back.
func (m *Model) rwToDomain() tea.Cmd {
	r := m.rwRule()
	if r == nil {
		return m.say("Select a rule ([2]) to open it in Domain")
	}
	switch r.kind {
	case rkField:
		m.selectTarget(target{ctx: r.c, obj: r.o, field: r.fld})
		m.fieldCol = 0
		return m.detailCmd(m.selKey())
	case rkGuard:
		m.lcCur.row, m.lcCur.key = 0, "t:"+r.mach.Name+"/"+trKey(r.tr)
		m.tabs[kindObject] = slices.Index(tabsFor[kindObject], "Lifecycle")
	default:
		m.ruleCur.row, m.ruleCur.key = 0, "r:"+r.rule.ID
		m.tabs[kindObject] = slices.Index(tabsFor[kindObject], "Rules")
	}
	m.selectTarget(target{ctx: r.c, obj: r.o})
	return m.detailCmd(m.selKey())
}

// openRules is Domain's o on a rule (its Rules tab): the Rules workspace
// on that rule; esc in a panel comes back.
func (m *Model) openRules(c *model.DocContext, o *model.DocObject, r *model.DocRule) {
	m.backWS, m.ws, m.jumping = wsDomain, wsRules, true
	m.rwSelectEntry(ruleEntry{kind: rkRule, c: c, o: o, rule: r})
	m.rwFocus(rRules)
	m.syncRules()
}

// rwProblemJump is enter on [3]: the main pane on the problem's rule (its
// Tests for a failing case, else its Editor), or Domain for a problem
// about no rule here.
func (m *Model) rwProblemJump() tea.Cmd {
	ps := m.rwProblems()
	i := m.rw.cur[rProblems].row
	if i >= len(ps) {
		return m.say("No problem to go to")
	}
	p := ps[i]
	if m.rwSelectProblem(p) {
		m.rw.tab = rtEditor
		if p.Code == model.CodeRuleTestFailed || p.Code == model.CodeUnknownPayloadKey {
			m.rw.tab = rtTests
		}
		m.rwFocus(focusMain)
		return nil
	}
	if m.jumpTo(p) {
		return m.detailCmd(m.selKey())
	}
	return m.say("This problem names no element to go to")
}

// rwQuickFix is . on [3] (or on a rule with problems): the problem's quick
// fix, where one exists.
func (m *Model) rwQuickFix() tea.Cmd {
	var p *contract.Problem
	if m.rw.focus == rProblems {
		if ps := m.rwProblems(); m.rw.cur[rProblems].row < len(ps) {
			p = &ps[m.rw.cur[rProblems].row]
		}
	} else if r := m.rwRule(); r != nil {
		if ps := m.ruleIdx().entryProblems(*r); len(ps) > 0 {
			p = &ps[0]
		}
	}
	if p == nil {
		return m.say("No problem here to fix")
	}
	return m.quickFixFor(*p)
}

// ruleQuickFix is the quick fix of a rule finding: a type error opens the
// rule's (or guard's) editor, a failing case or unknown payload key the
// rule's Tests tab with its tests run. Shared by [3] and the ! panel.
func (m *Model) ruleQuickFix(p contract.Problem) (tea.Cmd, bool) {
	switch p.Code {
	case model.CodeRuleTypeError, model.CodeRuleTestFailed, model.CodeUnknownPayloadKey:
	default:
		return nil, false
	}
	e, ok := m.ruleOfProblem(p)
	if !ok {
		return nil, false
	}
	if m.ws != wsRules {
		m.backWS, m.ws, m.jumping = m.ws, wsRules, true
	}
	m.rwSelectEntry(e)
	m.overlay = overlayNone
	m.rwFocus(focusMain)
	if p.Code == model.CodeRuleTypeError {
		return m.rwEdit(), true
	}
	m.rw.tab = rtTests
	return m.rwTest(), true
}

// rwWants loads what the shown tab needs: the Output tab's locations.
func (m *Model) rwWants() tea.Cmd {
	r := m.rwRule()
	if r == nil || m.rw.tab != rtOutput {
		return nil
	}
	return m.locateElem(&m.rw.out, r.ref())
}

// rwOutput is the Output tab's locations of the rule shown, if loaded.
func (m *Model) rwOutput() *core.GenLocateOut {
	r := m.rwRule()
	if r == nil || m.rw.out.ref != r.ref() {
		return nil
	}
	return m.rw.out.out
}
