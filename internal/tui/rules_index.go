//go:build !js

package tui

import (
	"slices"
	"strconv"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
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
		ps := x.byFrag[f]
		if e.kind == rkGuard && slices.ContainsFunc(ps, isEffectProblem) {
			// A guard shares its transition's identity: its effects'
			// problems are the effects', not the guard's.
			ps = slices.DeleteFunc(slices.Clone(ps), isEffectProblem)
		}
		return ps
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
	if i := m.rw.cur[rSets].row; i >= 0 && i < len(ids) {
		return ids[i]
	}
	return -1
}
