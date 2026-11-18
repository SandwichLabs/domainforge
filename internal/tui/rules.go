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
	return f.Name + ": " + strings.Join(constraintParts(f), ", ")
}

// constraintParts are a field's constraints, one each (a pattern may hold
// ", " itself, so the parts are never split back out of the words).
func constraintParts(f *model.DocField) []string {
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
	return parts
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
	filter      [numRulePanels]string // / narrows [1] and [2]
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
	// scafFull shows the proposal's samples in full (v), not one line each.
	scafFull bool
}

// scaffoldRun is S's proposal for one rule, for the snapshot it ran on.
type scaffoldRun struct {
	id, stamp string
	busy      bool
	out       *core.RuleScaffoldOut
	err       []contract.Problem
}

// rulesIndex is what Rules draws from one snapshot, built once per
// snapshot (onSnapshot, else on first use): the sets with their entries,
// [3]'s problems, and every problem by its element (URI fragment, else
// the location's element), so neither a frame nor a key scans the
// problems or the model again. It is never changed after it is built, so
// View's copy of the Model shares it.
type rulesIndex struct {
	gen, nprob int
	sets       []setEntry
	setRules   [][]ruleEntry
	setSels    []selection
	ruleSels   [][]selection
	setErr     []bool // an error about one of the set's entries
	problems   []contract.Problem
	probSels   []selection
	byFrag     map[string][]contract.Problem // errors, then warnings
	byLoc      map[string][]contract.Problem // problems without a URI, by location element
	entryFrag  map[string]ruleEntry
	entryLoc   map[string]ruleEntry
}

// ruleIdx is the index of the snapshot shown, built when it is missing or
// stale (a test that adds problems by hand).
func (m *Model) ruleIdx() *rulesIndex {
	if x := m.rwIdx; x != nil && x.gen == m.snap.gen && x.nprob == len(m.snap.problems) {
		return x
	}
	m.rwIdx = m.buildRulesIndex()
	return m.rwIdx
}

// buildRulesIndex indexes the snapshot: one pass over the model and one
// over the problems (counted in probScans, which tests bound).
func (m *Model) buildRulesIndex() *rulesIndex {
	x := &rulesIndex{gen: m.snap.gen, nprob: len(m.snap.problems), byFrag: map[string][]contract.Problem{},
		byLoc: map[string][]contract.Problem{}, entryFrag: map[string]ruleEntry{}, entryLoc: map[string]ruleEntry{}}
	m.probScans += len(m.snap.problems)
	x.indexProblems(m.snap.problems)
	add := func(s setEntry, rules []ruleEntry) {
		x.sets = append(x.sets, s)
		x.setRules = append(x.setRules, rules)
		x.setSels = append(x.setSels, s.sel())
		sels := make([]selection, len(rules))
		bad := false
		for i, e := range rules {
			sels[i] = e.sel()
			for _, p := range x.entryProblems(e) {
				bad = bad || p.Severity == contract.SeverityError
			}
		}
		x.ruleSels = append(x.ruleSels, sels)
		x.setErr = append(x.setErr, bad)
	}
	for _, c := range m.snap.doc.Contexts {
		var all []ruleEntry
		var objs []setEntry
		var objRules [][]ruleEntry
		for _, o := range c.Objects {
			rs := objectRules(c, o)
			if len(rs) == 0 {
				continue
			}
			for _, e := range rs {
				if f := fragment(e.meta()); f != "" {
					if _, dup := x.entryFrag[f]; !dup {
						x.entryFrag[f] = e
					}
				}
				if _, dup := x.entryLoc[e.locName()]; !dup {
					x.entryLoc[e.locName()] = e
				}
			}
			all = append(all, rs...)
			objs = append(objs, setEntry{c: c, o: o})
			objRules = append(objRules, rs)
		}
		add(setEntry{c: c}, all)
		for i, s := range objs {
			add(s, objRules[i])
		}
	}
	return x
}

// indexProblems files the problems: [3]'s (rule findings, errors first),
// and every error and warning by its element's fragment, else (no URI) by
// its location's element, errors first.
func (x *rulesIndex) indexProblems(problems []contract.Problem) {
	var warnFrag, warnLoc map[string][]contract.Problem = map[string][]contract.Problem{}, map[string][]contract.Problem{}
	var errs, rest []contract.Problem
	for _, p := range problems {
		if isRuleProblem(p) {
			if p.Severity == contract.SeverityError {
				errs = append(errs, p)
			} else {
				rest = append(rest, p)
			}
		}
		if p.Severity != contract.SeverityError && p.Severity != contract.SeverityWarning {
			continue
		}
		into, warn := x.byFrag, warnFrag
		key := model.Fragment(p.URI)
		if key == "" {
			if p.URI != "" {
				continue
			}
			into, warn, key = x.byLoc, warnLoc, locElement(p.Location)
			if key == "" {
				continue
			}
		}
		if p.Severity == contract.SeverityError {
			into[key] = append(into[key], p)
		} else {
			warn[key] = append(warn[key], p)
		}
	}
	for k, ws := range warnFrag {
		x.byFrag[k] = append(x.byFrag[k], ws...)
	}
	for k, ws := range warnLoc {
		x.byLoc[k] = append(x.byLoc[k], ws...)
	}
	for k, ps := range x.byFrag {
		x.byFrag[k] = slices.Clip(ps) // a caller's append copies, never writes here
	}
	for k, ps := range x.byLoc {
		x.byLoc[k] = slices.Clip(ps)
	}
	x.problems = slices.Clip(append(errs, rest...))
	for _, q := range x.problems {
		x.probSels = append(x.probSels, selection{name: probKey(q)})
	}
}

// entryProblems are the problems about e (errors first): by its identity,
// else by its location's element.
func (x *rulesIndex) entryProblems(e ruleEntry) []contract.Problem {
	if f := fragment(e.meta()); f != "" {
		return x.byFrag[f]
	}
	return x.byLoc[e.locName()]
}

// rwSetIDs are the indexes (into the index's sets) of [1]'s rows: every
// set, or those matching [1]'s filter.
func (m *Model) rwSetIDs() []int {
	x := m.ruleIdx()
	q := strings.ToLower(m.rw.filter[rSets])
	ids := make([]int, 0, len(x.sets))
	for i, s := range x.sets {
		if q == "" || strings.Contains(strings.ToLower(s.ref()), q) {
			ids = append(ids, i)
		}
	}
	return ids
}

// rwSetAt is the index's set under [1]'s cursor, or -1.
func (m *Model) rwSetAt() int {
	ids := m.rwSetIDs()
	if i := m.rw.cur[rSets]; i >= 0 && i < len(ids) {
		return ids[i]
	}
	return -1
}

// rwSets lists [1]'s rule sets: each context, then each of its objects
// that has a rule, a constrained field or a guard (those matching the
// filter, if any).
func (m *Model) rwSets() []setEntry {
	x := m.ruleIdx()
	var out []setEntry
	for _, i := range m.rwSetIDs() {
		out = append(out, x.sets[i])
	}
	return out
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
	if i := m.rw.cur[rRules]; i >= 0 && i < len(rs) {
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
		return m.rulesWSKey(k)
	default:
		if k.Text == "" || k.Mod&(tea.ModCtrl|tea.ModAlt) != 0 {
			return nil
		}
		rw.filter[p] += k.Text
	}
	rw.cur[p] = 0
	if p == rSets {
		rw.cur[rRules] = 0
	}
	was := rw.sel[rRules]
	m.syncRules()
	if rw.sel[rRules] != was {
		rw.caseRow, rw.linkRow, rw.scroll = 0, 0, 0
		m.syncRuleTabs()
	}
	return nil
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
	// [3]'s cursor is followed only when it moves or [3] is focused, not
	// on a reload: [2] stays where the write put it (a fixed problem is
	// gone, and [3]'s cursor slides onto another rule's).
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

// entryProblems are validate's problems about e (errors first): by its
// identity, else by its location's element.
func (m *Model) entryProblems(e ruleEntry) []contract.Problem {
	return m.ruleIdx().entryProblems(e)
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
	case "v":
		if sc := m.scaffoldShown(); sc != nil && sc.out != nil {
			m.rw.scafFull = !m.rw.scafFull
			m.rw.tab = rtTests
			return nil
		}
		return m.say("v shows a proposal's samples in full: S proposes them first")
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
			if _, why, ok := caseRefOf(tests, rw.caseRow); !ok {
				return m.say(why), true
			}
			return m.caseForm(r.rule.ID, objRef(r.c, r.o), tests[rw.caseRow], rw.caseRow, m.rwSelectRule()), true
		case "d":
			if rw.caseRow >= len(tests) {
				return m.say("Select a case: d removes it"), true
			}
			if _, why, ok := caseRefOf(tests, rw.caseRow); !ok {
				return m.say(why), true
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
		return nil // waits (rulesWait); not reached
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
	}{name, expect, payloadOrEmpty(payload)})
	if err != nil {
		return `{"name": ` + strconv.Quote(name) + `, "expect": ` + strconv.Quote(expect) + `}`
	}
	return string(b)
}

func payloadOrEmpty(p map[string]any) map[string]any {
	if p == nil {
		return map[string]any{}
	}
	return p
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
					m.rw.caseRow, m.rw.caseSel = first, ""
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
				then: m.edited("Linked "+id+" to "+req, func(m *Model) { m.rw.linkSel = req }),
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
	if r == nil || r.kind != rkRule || m.rw.linkRow >= len(r.rule.Requirements) {
		return m.say("Select a link: d removes it")
	}
	id, req := r.rule.ID, r.rule.Requirements[m.rw.linkRow]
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

// heldVerb is a verb key (d, e, t) typed in Rules while input was held,
// with what it was aimed at then. When it replays after a reload that
// removed that element (the link it would unlink, the case it would
// remove), it is dropped, with whatever was typed after it, so type-ahead
// never acts on a row that was never highlighted.
type heldVerb struct {
	k      tea.KeyPressMsg
	what   string
	exists func(m *Model) bool
}

// aimedVerb wraps a Rules verb typed now with its target, if it has one.
func (m *Model) aimedVerb(msg tea.Msg) (tea.Msg, bool) {
	k, ok := msg.(tea.KeyPressMsg)
	if !ok || m.ws != wsRules || m.form != nil || m.confirm != nil || m.pal != nil || m.overlay != overlayNone || m.filtering {
		return msg, false
	}
	switch k.String() {
	case "d", "e", "t":
	default:
		return msg, false
	}
	r := m.rwRule()
	if r == nil {
		return msg, false
	}
	hv := m.verbTarget(*r)
	hv.k = k
	return hv, true
}

// verbTarget is what a verb typed now acts on, and how to tell it still
// exists: the link or case under the main pane's cursor, else the rule.
func (m *Model) verbTarget(r ruleEntry) heldVerb {
	rw := &m.rw
	sel := r.sel()
	ruleOf := func(m *Model) *ruleEntry {
		x := m.ruleIdx()
		if e, ok := x.entryFrag[sel.id]; ok && sel.id != "" {
			return &e
		}
		for _, rs := range x.setRules {
			for i := range rs {
				if rs[i].ref() == sel.name {
					return &rs[i]
				}
			}
		}
		return nil
	}
	hv := heldVerb{what: r.id(), exists: func(m *Model) bool { return ruleOf(m) != nil }}
	if rw.focus != focusMain || r.kind != rkRule {
		return hv
	}
	switch {
	case rw.tab == rtLinks && rw.linkRow < len(r.rule.Requirements):
		req := r.rule.Requirements[rw.linkRow]
		hv.what = "the link from " + r.rule.ID + " to " + req
		hv.exists = func(m *Model) bool {
			e := ruleOf(m)
			return e != nil && e.kind == rkRule && slices.Contains(e.rule.Requirements, req)
		}
	case rw.tab == rtTests && rw.caseRow < len(r.rule.Tests):
		i, t := rw.caseRow, r.rule.Tests[rw.caseRow]
		name, payload := t.Name, payloadText(t.Payload)
		hv.what = "case " + caseRef(t, i) + " of " + r.rule.ID
		hv.exists = func(m *Model) bool {
			e := ruleOf(m)
			switch {
			case e == nil || e.kind != rkRule:
				return false
			case name != "":
				return slices.ContainsFunc(e.rule.Tests, func(t *model.DocRuleTest) bool { return t.Name == name })
			}
			return i < len(e.rule.Tests) && e.rule.Tests[i].Name == "" && payloadText(e.rule.Tests[i].Payload) == payload
		}
	}
	return hv
}

// replayVerb replays a held verb, or drops it (and what was typed after
// it) when what it was aimed at is gone.
func (m *Model) replayVerb(v heldVerb) tea.Cmd {
	// Whether it is a verb at all is decided where it lands: only in
	// NORMAL mode in Rules, with no g prefix pending, does d, e or t act
	// on a row. Text (a filter, a form, a query) and a chord's second key
	// (g d) pass through as typed.
	verb := m.ws == wsRules && m.mode() == modeNormal && m.overlay == overlayNone && !m.pendingG
	if !verb || v.exists(m) {
		return m.altKey(v.k)
	}
	n := len(m.keybuf)
	m.keybuf = nil
	msg := v.k.String() + " dropped: " + v.what + " is gone"
	if n > 0 {
		msg += " (and the " + plainCount(n, "key") + " typed after it)"
	}
	return m.say(msg)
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
