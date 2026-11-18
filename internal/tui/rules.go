//go:build !js

package tui

// The Rules workspace: every rule of the project, read from the snapshot
// (export carries each object's rules, its fields' constraints and its
// machines' guards; validate's problems mark them), edited through the same
// core operations as the CLI and the shared rule editor (rules_edit.go) and
// guard editor (lifecycle_edit.go). Its reads are explicit: t and T run
// tests (rule report), S scaffolds samples (rule scaffold), the Output tab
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
var ruleTabs = []string{"Editor", "Tests", "Output", "Links"}

const (
	rtEditor = iota
	rtTests
	rtOutput
	rtLinks
)

// Kinds of rule entries, in model order within an object.
const (
	rkField = iota // a field's constraints (edited in Domain › Fields)
	rkRule         // an object's rule, R-nnn
	rkGuard        // a transition's guard
)

// ruleEntry is one rule-like element of the snapshot.
type ruleEntry struct {
	kind int
	c    *model.DocContext
	o    *model.DocObject
	fld  *model.DocField
	rule *model.DocRule
	mach *model.DocMachine
	tr   *model.DocTransition
}

func (e ruleEntry) meta() *model.DocMeta {
	switch e.kind {
	case rkField:
		return e.fld.Meta
	case rkGuard:
		return e.tr.Meta
	}
	return e.rule.Meta
}

// ref is the entry's reference, as the CLI takes it.
func (e ruleEntry) ref() string {
	switch e.kind {
	case rkField:
		return objRef(e.c, e.o) + "." + e.fld.Name
	case rkGuard:
		return e.machine().trRef(e.tr)
	}
	return e.rule.ID
}

// id is the entry's short name in [2]: the rule's ID, the field, the
// transition.
func (e ruleEntry) id() string {
	switch e.kind {
	case rkField:
		return e.o.Name + "." + e.fld.Name
	case rkGuard:
		return trKey(e.tr)
	}
	return e.rule.ID
}

func (e ruleEntry) sel() selection { return selection{fragment(e.meta()), e.ref()} }

func (e ruleEntry) machine() machTarget { return machTarget{e.c, e.o, e.mach} }

// kindName is the entry's kind, as rule list names it where the snapshot
// can tell (an object rule's kind depends on what it reads).
func (e ruleEntry) kindName() string {
	switch e.kind {
	case rkField:
		return model.RuleKindField
	case rkGuard:
		return model.RuleKindGuard
	}
	return "rule"
}

// enforcement is how far generated specs enforce the entry.
func (e ruleEntry) enforcement() string {
	switch e.kind {
	case rkField:
		return model.EnforceNative
	case rkGuard:
		return model.EnforceExtension
	}
	return model.ObjectRuleEnforcement(deref(e.rule.Expression))
}

// severity is the entry's severity (error unless a rule says otherwise).
func (e ruleEntry) severity() string {
	if e.kind == rkRule && deref(e.rule.Severity) != "" {
		return deref(e.rule.Severity)
	}
	return "error"
}

// summary is the entry's one line: its expression (a field's constraints
// as words), else its message.
func (e ruleEntry) summary() string {
	switch e.kind {
	case rkField:
		return constraintWords(e.fld)
	case rkGuard:
		return deref(e.tr.Guard)
	}
	if x := deref(e.rule.Expression); x != "" {
		return x
	}
	return deref(e.rule.Message)
}

// expression is the CEL the entry evaluates ("" for a field or a prose
// rule).
func (e ruleEntry) expression() string {
	switch e.kind {
	case rkGuard:
		return deref(e.tr.Guard)
	case rkRule:
		return deref(e.rule.Expression)
	}
	return ""
}

// hasConstraints mirrors model.Field.HasConstraints on the export.
func hasConstraints(f *model.DocField) bool {
	return f.Min != nil || f.Max != nil || f.MinLength != nil || f.MaxLength != nil || deref(f.Pattern) != "" || deref(f.Format) != ""
}

// constraintWords is a field's constraints: min 1, max 99.
func constraintWords(f *model.DocField) string {
	var parts []string
	if f.Min != nil {
		parts = append(parts, "min "+num(*f.Min))
	}
	if f.Max != nil {
		parts = append(parts, "max "+num(*f.Max))
	}
	if f.MinLength != nil {
		parts = append(parts, "min_length "+strconv.Itoa(*f.MinLength))
	}
	if f.MaxLength != nil {
		parts = append(parts, "max_length "+strconv.Itoa(*f.MaxLength))
	}
	if p := deref(f.Pattern); p != "" {
		parts = append(parts, "pattern "+strconv.Quote(p))
	}
	if x := deref(f.Format); x != "" {
		parts = append(parts, "format "+x)
	}
	return f.Name + ": " + strings.Join(parts, ", ")
}

func num(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

// objectRules are an object's rule entries in model order: its fields'
// constraints, its rules, then its machines' guards (rule list's order).
func objectRules(c *model.DocContext, o *model.DocObject) []ruleEntry {
	var out []ruleEntry
	for _, f := range o.Fields {
		if hasConstraints(f) {
			out = append(out, ruleEntry{kind: rkField, c: c, o: o, fld: f})
		}
	}
	for _, r := range o.Rules {
		out = append(out, ruleEntry{kind: rkRule, c: c, o: o, rule: r})
	}
	for _, mc := range o.Machines {
		for _, t := range mc.Transitions {
			if deref(t.Guard) != "" {
				out = append(out, ruleEntry{kind: rkGuard, c: c, o: o, mach: mc, tr: t})
			}
		}
	}
	return out
}

// setEntry is a rule set: a context (o nil: all its objects' rules) or
// one object.
type setEntry struct {
	c *model.DocContext
	o *model.DocObject
}

func (e setEntry) ref() string {
	if e.o == nil {
		return e.c.Name
	}
	return objRef(e.c, e.o)
}

func (e setEntry) sel() selection {
	if e.o == nil {
		return selection{fragment(e.c.Meta), e.ref()}
	}
	return selection{fragment(e.o.Meta), e.ref()}
}

// rules are the set's entries.
func (e setEntry) rules() []ruleEntry {
	if e.o != nil {
		return objectRules(e.c, e.o)
	}
	var out []ruleEntry
	for _, o := range e.c.Objects {
		out = append(out, objectRules(e.c, o)...)
	}
	return out
}

// rulesWS is the Rules workspace's state, a value on Model.
type rulesWS struct {
	focus, last int
	cur         [numRulePanels]int
	sel         [numRulePanels]selection
	tab         int
	scroll      int
	// The Tests tab's cursor (a case index; the add row is len), anchored
	// by the case's name when it has one; the Links tab's, by REQ ID.
	caseRow int
	caseSel string
	linkRow int
	linkSel string
	out     domainTrace // the Output tab's gen locate of the rule
	scaf    scaffoldRun
}

// scaffoldRun is S's proposal for one rule, for the snapshot it ran on.
type scaffoldRun struct {
	id, stamp string
	busy      bool
	out       *core.RuleScaffoldOut
	err       []contract.Problem
}

// rwSets lists the rule sets: each context, then each of its objects that
// has a rule, a constrained field or a guard.
func (m *Model) rwSets() []setEntry {
	var out []setEntry
	for _, c := range m.snap.doc.Contexts {
		out = append(out, setEntry{c: c})
		for _, o := range c.Objects {
			if len(objectRules(c, o)) > 0 {
				out = append(out, setEntry{c: c, o: o})
			}
		}
	}
	return out
}

func (m *Model) rwSet() *setEntry {
	ss := m.rwSets()
	if i := m.rw.cur[rSets]; i >= 0 && i < len(ss) {
		return &ss[i]
	}
	return nil
}

// rwRules are the focused set's entries.
func (m *Model) rwRules() []ruleEntry {
	if s := m.rwSet(); s != nil {
		return s.rules()
	}
	return nil
}

// rwRule is what the verbs act on: the entry under [2]'s cursor.
func (m *Model) rwRule() *ruleEntry {
	rs := m.rwRules()
	if i := m.rw.cur[rRules]; i >= 0 && i < len(rs) {
		return &rs[i]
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
func (m *Model) rwProblems() []contract.Problem {
	var errs, rest []contract.Problem
	for _, p := range m.snap.problems {
		if !isRuleProblem(p) {
			continue
		}
		if p.Severity == contract.SeverityError {
			errs = append(errs, p)
		} else {
			rest = append(rest, p)
		}
	}
	return append(errs, rest...)
}

func probKey(p contract.Problem) string { return p.Code + "\x00" + p.URI + "\x00" + p.Message }

// rwItems are a panel's items as selections, in order.
func (m *Model) rwItems(p int) []selection {
	var out []selection
	switch p {
	case rSets:
		for _, s := range m.rwSets() {
			out = append(out, s.sel())
		}
	case rRules:
		for _, r := range m.rwRules() {
			out = append(out, r.sel())
		}
	case rProblems:
		for _, q := range m.rwProblems() {
			out = append(out, selection{name: probKey(q)})
		}
	}
	return out
}

// syncRules records the items under the cursors (sets first: [2] is the
// set's).
func (m *Model) syncRules() {
	rw := &m.rw
	for p := range numRulePanels {
		xs := m.rwItems(p)
		rw.cur[p] = min(max(rw.cur[p], 0), max(len(xs)-1, 0))
		rw.sel[p] = selection{}
		if len(xs) > 0 {
			rw.sel[p] = xs[rw.cur[p]]
		}
	}
	m.syncRuleTabs()
}

// restoreRules puts every cursor back on its element by identity (then
// name) after a reload, in panel order; the tabs' cursors follow.
func (m *Model) restoreRules() {
	rw := &m.rw
	for p := range numRulePanels {
		if i := find(m.rwItems(p), rw.sel[p]); i >= 0 {
			rw.cur[p] = i
		}
		xs := m.rwItems(p)
		rw.cur[p] = min(max(rw.cur[p], 0), max(len(xs)-1, 0))
		if len(xs) > 0 {
			rw.sel[p] = xs[rw.cur[p]]
		}
	}
	if r := m.rwRule(); r != nil && r.kind == rkRule {
		if i := slices.IndexFunc(r.rule.Tests, func(t *model.DocRuleTest) bool { return t.Name != "" && t.Name == rw.caseSel }); i >= 0 {
			rw.caseRow = i
		}
		if i := slices.Index(r.rule.Requirements, rw.linkSel); i >= 0 {
			rw.linkRow = i
		}
	}
	if rw.focus == rProblems {
		m.rwFollowProblem()
	}
	m.syncRuleTabs()
}

// syncRuleTabs clamps the Tests and Links cursors to the rule's cases and
// links and records what they are on.
func (m *Model) syncRuleTabs() {
	rw := &m.rw
	r := m.rwRule()
	nCases, nLinks := 0, 0
	if r != nil && r.kind == rkRule {
		nCases, nLinks = len(r.rule.Tests), len(r.rule.Requirements)
	}
	rw.caseRow = min(max(rw.caseRow, 0), nCases) // the add row is nCases
	rw.caseSel = ""
	if rw.caseRow < nCases {
		rw.caseSel = r.rule.Tests[rw.caseRow].Name
	}
	rw.linkRow = min(max(rw.linkRow, 0), max(nLinks-1, 0))
	rw.linkSel = ""
	if rw.linkRow < nLinks {
		rw.linkSel = r.rule.Requirements[rw.linkRow]
	}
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
	was := rw.sel[rRules]
	rw.cur[p] = moveRow(rw.cur[p], d, n)
	switch p {
	case rSets:
		rw.cur[rRules] = 0
	case rProblems:
		m.syncRules()
		m.rwFollowProblem()
	}
	m.syncRules()
	if rw.sel[rRules] != was {
		rw.caseRow, rw.linkRow, rw.scroll = 0, 0, 0
		m.syncRuleTabs()
	}
}

// rwMainMove moves within the main pane's tab.
func (m *Model) rwMainMove(d int) {
	rw := &m.rw
	switch rw.tab {
	case rtTests:
		if r := m.rwRule(); r != nil && r.kind == rkRule {
			rw.caseRow = moveRow(rw.caseRow, d, len(r.rule.Tests)+1)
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
			rw.linkRow = moveRow(rw.linkRow, d, len(r.rule.Requirements))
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
	i := m.rw.cur[rProblems]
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
	frag, elem := model.Fragment(p.URI), locElement(p.Location)
	if frag == "" && elem == "" {
		return ruleEntry{}, false
	}
	for _, c := range m.snap.doc.Contexts {
		for _, o := range c.Objects {
			for _, e := range objectRules(c, o) {
				if f := fragment(e.meta()); (frag != "" && f == frag) || (frag == "" && elem != "" && e.locName() == elem) {
					return e, true
				}
			}
		}
	}
	return ruleEntry{}, false
}

// entryProblems are validate's problems about e (errors first): by its
// identity, else by its location's element.
func (m *Model) entryProblems(e ruleEntry) []contract.Problem {
	if ps := m.elemProblems(e.meta()); len(ps) > 0 || fragment(e.meta()) != "" {
		return ps
	}
	var errs, warns []contract.Problem
	for _, p := range m.snap.problems {
		if p.URI != "" || locElement(p.Location) != e.locName() {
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
		rw.sel[rSets] = setEntry{e.c, e.o}.sel()
		if i := find(m.rwItems(rSets), rw.sel[rSets]); i >= 0 {
			rw.cur[rSets] = i
		}
	}
	rw.sel[rRules] = e.sel()
	if i := find(m.rwItems(rRules), rw.sel[rRules]); i >= 0 {
		rw.cur[rRules] = i
	}
	for p := range rProblems {
		xs := m.rwItems(p)
		if rw.cur[p] < len(xs) {
			rw.sel[p] = xs[rw.cur[p]]
		}
	}
	m.syncRuleTabs()
}

// rwSelectRule is a ruleSelect for the Rules workspace: after the write,
// [1] and [2] go to the rule (by ID): [1] keeps a set that lists it (its
// context, or its object), else takes its object's.
func (m *Model) rwSelectRule() ruleSelect {
	return func(m *Model, id, obj string) {
		m.rw.sel[rRules] = selection{name: id}
		c, o := m.objectNamed(obj)
		if o == nil {
			return
		}
		if s := m.rwSet(); s == nil || s.c != c || (s.o != nil && s.o != o) {
			m.rw.sel[rSets] = setEntry{c, o}.sel()
		}
	}
}

// rwSelectGuard puts [2] on a guard after the guard editor's write.
func (m *Model) rwSelectGuard(e ruleEntry) lcSelect {
	t := e.machine()
	return lcSelect{
		state:      func(*Model, string) {},
		transition: func(m *Model, k string) { m.rw.sel[rRules] = selection{name: t.ref() + "/" + k} },
	}
}

// rulesWSKey handles a key in the Rules workspace.
func (m *Model) rulesWSKey(k tea.KeyPressMsg) tea.Cmd {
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
		return m.say("The Rules lists have no filter yet: : (the palette) finds any element")
	}
	return nil
}

// rulesMainKey handles the keys of the main pane's tab; ok is false for
// the keys it leaves to the workspace.
func (m *Model) rulesMainKey(k tea.KeyPressMsg) (tea.Cmd, bool) {
	rw := &m.rw
	r := m.rwRule()
	s := k.String()
	switch rw.tab {
	case rtEditor:
		if s == "enter" {
			return m.rwEdit(), true
		}
	case rtTests:
		if r == nil || r.kind != rkRule {
			return nil, false
		}
		tests := r.rule.Tests
		switch s {
		case "n":
			return m.caseForm(r.rule.ID, objRef(r.c, r.o), nil, -1, m.rwSelectRule()), true
		case "e", "enter":
			if rw.caseRow >= len(tests) {
				return m.caseForm(r.rule.ID, objRef(r.c, r.o), nil, -1, m.rwSelectRule()), true
			}
			return m.caseForm(r.rule.ID, objRef(r.c, r.o), tests[rw.caseRow], rw.caseRow, m.rwSelectRule()), true
		case "d":
			if rw.caseRow >= len(tests) {
				return m.say("Select a case: d removes it"), true
			}
			return m.removeCase(r.rule.ID, tests[rw.caseRow], rw.caseRow), true
		}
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
			return m.replay()
		}
		out := res.Data
		sc.out = &out
		return m.replay() // a, held while the proposal was on its way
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

// rwAccept is a: the scaffolded samples as new cases. A form lists both
// with the expectation the rule's outcome prefills (an outcome that is an
// evaluation error is no expectation: that sample starts unticked); enter
// adds the ticked ones, one rule case add each.
func (m *Model) rwAccept() tea.Cmd {
	sc := m.scaffoldShown()
	switch {
	case sc == nil:
		return m.say("S proposes test cases first; a accepts them")
	case sc.out == nil:
		return m.say("The proposal did not run: S again")
	}
	id, out := sc.id, *sc.out
	type cand struct {
		s  core.ScaffoldSample
		ok bool
	}
	cands := []cand{{out.Valid, out.Valid.Result != model.ResultError}}
	if out.Invalid != nil {
		cands = append(cands, cand{*out.Invalid, out.Invalid.Result != model.ResultError})
	}
	var fields []*formField
	for _, c := range cands {
		expect := c.s.Result
		if expect == model.ResultError {
			expect = model.ResultFail
		}
		fields = append(fields, &formField{label: "Add " + c.s.Name, toggle: true, on: c.ok},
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
			var adds []core.RuleCaseAddIn
			for i, c := range cands {
				if v[2*i] == "true" {
					adds = append(adds, core.RuleCaseAddIn{Rule: id, Name: c.s.Name, Payload: payloadText(c.s.Payload), Expect: v[2*i+1]})
				}
			}
			if len(adds) == 0 {
				m.closeFormNow()
				return m.say("Nothing ticked: no case added")
			}
			return m.addCases(id, adds, 0)
		}}
	return nil
}

// addCases adds cases one rule case add after another: each starts from
// the previous one's result, so the busy rule holds input through the
// chain (accept all).
func (m *Model) addCases(id string, adds []core.RuleCaseAddIn, i int) tea.Cmd {
	last := i == len(adds)-1
	return runOp(m, core.RuleCaseAdd(), adds[i], opSpec[core.EditOut]{
		then: func(m *Model, out core.EditOut) tea.Cmd {
			if !last {
				return m.addCases(id, adds, i+1)
			}
			m.rw.scaf = scaffoldRun{}
			return m.edited("Added "+plainCount(len(adds), "scaffolded case")+" to "+id, nil)(m, out)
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
				then: m.edited("Linked "+id+" to "+req, func(m *Model) { m.rw.linkSel = req }),
				fail: formFail,
			})
		}}
	return nil
}

// rwUnlink is d in the Links tab: the link under the cursor.
func (m *Model) rwUnlink() tea.Cmd {
	r := m.rwRule()
	if r == nil || r.kind != rkRule || m.rw.linkRow >= len(r.rule.Requirements) {
		return m.say("Select a link: d removes it")
	}
	id, req := r.rule.ID, r.rule.Requirements[m.rw.linkRow]
	return runOp(m, core.RuleUnlink(), core.RuleLinkIn{Rule: id, ID: req}, opSpec[core.EditOut]{
		then: m.edited("Unlinked "+id+" from "+req, nil),
	})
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
		m.lcRow, m.lcSel = 0, "t:"+r.mach.Name+"/"+trKey(r.tr)
		m.tabs[kindObject] = slices.Index(tabsFor[kindObject], "Lifecycle")
	default:
		m.ruleRow, m.ruleSel = 0, "r:"+r.rule.ID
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
	i := m.rw.cur[rProblems]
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
		if ps := m.rwProblems(); m.rw.cur[rProblems] < len(ps) {
			p = &ps[m.rw.cur[rProblems]]
		}
	} else if r := m.rwRule(); r != nil {
		if ps := m.entryProblems(*r); len(ps) > 0 {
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

// rulesWait reports whether a key acts on a scaffold in flight: a waits
// (and everything behind it) until the proposal lands.
func (m *Model) rulesWait(msg tea.Msg) bool {
	k, ok := msg.(tea.KeyPressMsg)
	if !ok || !m.rw.scaf.busy || m.form != nil || m.confirm != nil || m.pal != nil || m.overlay != overlayNone {
		return false
	}
	return k.String() == "a"
}
