//go:build !js

package tui

// The rule editor: the verbs on an object's rules that Domain's Rules tab
// and the Rules workspace share, as the lifecycle editor is shared by the
// Lifecycle tab and Flows. Each takes the rule (or object) it acts on from
// the snapshot and a ruleSelect that puts the caller's cursor on what the
// write made, so both places run the same forms and core operations and
// log the same command lines.
//
// Test runs are rule test --report (a read that reports every case's result as
// data), stored per rule with the snapshot stamp they ran on (ruleRuns):
// shown only while that stamp is current.

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// ruleSelect puts a caller's cursor on a rule (by ID; obj is its object,
// Context.Object) after a write.
type ruleSelect func(m *Model, id, obj string)

// ruleRun is the last test run of a rule, for the snapshot it ran on.
type ruleRun struct {
	stamp          string
	running        bool
	passed, failed int
	notRun         int
	// errored: the run could not evaluate the rule (a type error, a
	// missing field): neither a pass nor a count of failures.
	errored bool
	results []model.TestResult // per case, in order (those that ran)
	issues  []core.ExprIssueView
	failure string // why the run itself failed
}

// ruleScope is the expression scope of an object's rule: its fields and
// self.
func (m *Model) ruleScope(c *model.DocContext, o *model.DocObject) exprScope {
	return exprScope{doc: &m.snap.doc, ctx: c, obj: o}
}

// exprField is the Expression field of a rule form: highlighted,
// completed from the object's field paths and type-checked as it is
// typed (rule typecheck).
func (m *Model) exprField(label, val string, scope func(f *form) (exprScope, bool), object string, objectOf func(*form) string) *formField {
	fl := &formField{label: label, in: newInput(val), tokens: true, check: &exprCheck{object: object, objectOf: objectOf}}
	fl.complete = func(text string) []string {
		if m.form == nil {
			return nil
		}
		if sc, ok := scope(m.form); ok {
			return sc.complete(text)
		}
		return nil
	}
	return fl
}

// objectsByRef lists every object as Context.Object, in directory order.
func (m *Model) objectsByRef() []string {
	var out []string
	for _, c := range m.snap.doc.Contexts {
		for _, o := range c.Objects {
			out = append(out, objRef(c, o))
		}
	}
	return out
}

// objectNamed finds an object by its Context.Object reference.
func (m *Model) objectNamed(ref string) (*model.DocContext, *model.DocObject) {
	ctx, name, ok := strings.Cut(ref, ".")
	if !ok {
		return nil, nil
	}
	for _, c := range m.snap.doc.Contexts {
		if c.Name != ctx {
			continue
		}
		for _, o := range c.Objects {
			if o.Name == name {
				return c, o
			}
		}
	}
	return nil, nil
}

// newRuleAt marks the new-rule form: Rules draws it alone in the main
// pane, not under the header of the rule [2] showed.
const newRuleAt = "newrule"

// ruleForm opens the form that adds a rule: to the object ref, or (pick)
// to one chosen from every object, ref first. The expression is checked
// against the chosen object as it is typed.
func (m *Model) ruleForm(ref string, pick bool, sel ruleSelect) tea.Cmd {
	var fields []*formField
	objOf := func(*form) string { return ref }
	if pick {
		objs := m.objectsByRef()
		if len(objs) == 0 {
			return m.say("Add an object first: rules constrain an object's fields")
		}
		if ref == "" {
			ref = objs[0]
		}
		fields = append(fields, choiceField("Object", objs, ref))
		objOf = func(f *form) string { return f.fields[0].value() }
	}
	scope := func(f *form) (exprScope, bool) {
		c, o := m.objectNamed(objOf(f))
		if o == nil {
			return exprScope{}, false
		}
		return m.ruleScope(c, o), true
	}
	var expr *formField
	if pick {
		expr = m.exprField("Expression", "", scope, "", objOf)
	} else {
		expr = m.exprField("Expression", "", scope, ref, nil)
	}
	fields = append(fields, expr, textField("Message", ""), choiceField("Severity", model.RuleSeverities(), "error"))
	title := "New rule of " + ref
	if pick {
		title = "New rule"
	}
	m.form = &form{create: true, at: newRuleAt, title: title, fields: fields,
		hint: "a CEL expression over the fields (size(name) > 0), what it says, or both " + m.g.dot + " " + m.g.updown + " picks a completion " + m.g.dot + " tab/enter next field " + m.g.dot + " esc cancel",
		submit: func(m *Model, v []string) tea.Cmd {
			obj := ref
			if pick {
				obj, v = v[0], v[1:]
			}
			in := core.RuleAddIn{Object: obj, Expression: v[0], Message: v[1], Severity: v[2]}
			if in.Severity == "error" {
				in.Severity = "" // the default
			}
			return runOp(m, core.RuleAdd(), in, opSpec[core.EditOut]{
				then: func(m *Model, out core.EditOut) tea.Cmd {
					id := strings.TrimPrefix(out.Element, "rule ")
					return m.edited("Added rule "+id, func(m *Model) { sel(m, id, obj) })(m, out)
				},
				fail: formFail,
			})
		}}
	return nil
}

// ruleEditForm opens the editor of a rule: its expression (highlighted,
// completed, type-checked as it is typed), message and severity. Saving
// is rule edit with what changed.
func (m *Model) ruleEditForm(c *model.DocContext, o *model.DocObject, r *model.DocRule, sel ruleSelect) tea.Cmd {
	id, ref := r.ID, objRef(c, o)
	wasExpr, wasMsg, wasSev := deref(r.Expression), deref(r.Message), deref(r.Severity)
	if wasSev == "" {
		wasSev = "error"
	}
	scope := func(*form) (exprScope, bool) { return m.ruleScope(c, o), true }
	ex := m.exprField("Expression", wasExpr, scope, ref, nil)
	m.form = &form{anyChange: true, at: "rule:" + id, title: "Edit rule " + id + " of " + ref,
		fields: []*formField{ex, textField("Message", wasMsg), choiceField("Severity", model.RuleSeverities(), wasSev)},
		hint:   "the expression is checked as you type " + m.g.dot + " " + m.g.updown + " picks a completion " + m.g.dot + " empty makes it prose " + m.g.dot + " tab/enter next field " + m.g.dot + " esc cancel",
		submit: func(m *Model, v []string) tea.Cmd {
			in := core.RuleEditIn{Rule: id, Expression: changed(wasExpr, v[0]), Message: changed(wasMsg, v[1])}
			if v[2] != wasSev {
				in.Severity = strPtr(v[2])
			}
			if in.Expression == nil && in.Message == nil && in.Severity == nil {
				m.closeFormNow()
				return m.say(id + " is unchanged")
			}
			return runOp(m, core.RuleEdit(), in, opSpec[core.EditOut]{
				then: m.edited("Saved "+id, func(m *Model) { sel(m, id, ref) }),
				fail: formFail,
			})
		}}
	// The expression as saved is checked at once.
	ex.check.seq++
	return m.startExprCheck(m.form, ex)
}

// caseRef names a case as rule case edit|rm take it: its name, else its
// number (1 is the first).
func caseRef(t *model.DocRuleTest, i int) string {
	if t.Name != "" {
		return t.Name
	}
	return strconv.Itoa(i + 1)
}

// caseRefOf is caseRef for case i of tests, and whether it names that
// case: an unnamed case's number names another case when a sibling is
// called that number (written by hand: the commands refuse such names),
// since a name is matched first. Then the verb refuses, naming the
// sibling to rename.
func caseRefOf(tests []*model.DocRuleTest, i int) (string, string, bool) {
	ref := caseRef(tests[i], i)
	if tests[i].Name != "" {
		return ref, "", true
	}
	for j, o := range tests {
		if j != i && o.Name == ref {
			return ref, fmt.Sprintf("case %d has no name, and case %d is named %q, which is what rule case edit and rm would act on: give case %d a name first (e on it)", i+1, j+1, ref, j+1), false
		}
	}
	return ref, "", true
}

// caseCount is how many cases rule id of object obj has now.
func (m *Model) caseCount(obj, id string) int {
	if _, o := m.objectNamed(obj); o != nil {
		for _, r := range o.Rules {
			if r.ID == id {
				return len(r.Tests)
			}
		}
	}
	return 0
}

// payloadText is a case's payload as one line of JSON.
func payloadText(p map[string]any) string {
	if p == nil {
		return "{}"
	}
	b, err := json.Marshal(p)
	if err != nil {
		return "{}"
	}
	return string(b)
}

// caseForm opens the form that adds a test case to rule id or, with t,
// edits case i (rule case edit with what changed).
func (m *Model) caseForm(id, obj string, t *model.DocRuleTest, i int, sel ruleSelect) tea.Cmd {
	payload, expect, name := "{}", "pass", ""
	if t != nil {
		payload, expect, name = payloadText(t.Payload), t.Expect, t.Name
	}
	f := &form{create: t == nil, anyChange: t != nil, title: "New test case of " + id, fields: []*formField{
		textField("Payload", payload), choiceField("Expect", model.RuleExpectations(), expect), textField("Name", name),
	}, hint: "the payload is the object's fields as JSON or YAML " + m.g.dot + " enter next " + m.g.dot + " esc cancel"}
	if t == nil {
		f.submit = func(m *Model, v []string) tea.Cmd {
			in := core.RuleCaseAddIn{Rule: id, Payload: v[0], Expect: v[1], Name: v[2]}
			n := m.caseCount(obj, id) // the new case's index: it goes last
			return runOp(m, core.RuleCaseAdd(), in, opSpec[core.EditOut]{
				then: m.edited("Added a test case to "+id, func(m *Model) {
					sel(m, id, obj)
					m.rw.caseCur.row, m.rw.caseCur.key = n, v[2] // Tests' cursor on it
				}),
				fail: formFail,
			})
		}
		m.form = f
		return nil
	}
	ref, stamp := caseRef(t, i), m.snap.stamp
	f.title = "Edit case " + ref + " of " + id
	f.submit = func(m *Model, v []string) tea.Cmd {
		in := core.RuleCaseEditIn{Rule: id, Case: ref, Payload: changed(payload, v[0]), Name: changed(name, v[2])}
		if v[1] != expect {
			in.Expect = strPtr(v[1])
		}
		if in.Payload == nil && in.Expect == nil && in.Name == nil {
			m.closeFormNow()
			return m.say("The case is unchanged")
		}
		op := core.RuleCaseEdit()
		if t.Name == "" {
			op = stampGuarded(op, stamp) // named by its number: refuse a stale view
		}
		return runOp(m, op, in, opSpec[core.EditOut]{
			then: m.edited("Saved case "+ref+" of "+id, func(m *Model) {
				sel(m, id, obj)
				if v[2] != "" {
					m.rw.caseCur.key = v[2] // the case, by its (new) name
				}
			}),
			fail: formFail,
		})
	}
	m.form = f
	return nil
}

// removeRule asks to remove a rule, naming the test cases that go with it.
func (m *Model) removeRule(r *model.DocRule) tea.Cmd {
	return confirmRemove(m, "rule "+r.ID, core.Rm(), core.RmIn{Ref: r.ID, Kind: "rule", DryRun: true}, core.RmIn{Ref: r.ID, Kind: "rule", Yes: true},
		plainCount(len(r.Tests), "test case"))
}

// removeCase asks to remove case i of rule id. A case has no identity but
// its name (else its number), so the removal holds only while the project
// is as it was when d was pressed: the dry run and the write refuse once
// it changed (stampGuarded).
func (m *Model) removeCase(id string, t *model.DocRuleTest, i int) tea.Cmd {
	ref := caseRef(t, i)
	op := stampGuarded(core.RuleCaseRm(), m.snap.stamp)
	label := fmt.Sprintf("case %s of %s", ref, id)
	if t.Name == "" {
		label = fmt.Sprintf("case %d of %s (%s)", i+1, id, oneLine(payloadText(t.Payload)))
	}
	return confirmRemove(m, label, op, core.RuleCaseRmIn{Rule: id, Case: ref, DryRun: true}, core.RuleCaseRmIn{Rule: id, Case: ref, Yes: true})
}

// codeChangedSinceShown refuses a write aimed at what the screen showed
// when the project has changed since (TUI only).
const codeChangedSinceShown = "tui.changed_since_shown"

// stampGuarded wraps op so it runs only while the project's files are as
// they were at stamp (checked under the executor's lock, as Generate's
// guarded write is).
func stampGuarded[In, Out any](op core.Op[In, Out], stamp string) core.Op[In, Out] {
	run := op.Run
	op.Run = func(ctx context.Context, d core.Deps, in In) (core.Result[Out], error) {
		if now, _ := fingerprint(d); now != stamp {
			return core.Result[Out]{}, contract.Fail(contract.ExitConflict, codeChangedSinceShown,
				"the project changed since this was shown; nothing was written: look again, then retry", "")
		}
		return run(ctx, d, in)
	}
	return op
}

// testRule runs a rule's test cases (rule test R-nnn --report): the result is
// the rule's, for the project as it was when the run started: it never
// lands on another rule, and a change since makes it stale (not shown).
func (m *Model) testRule(r *model.DocRule) tea.Cmd {
	if r == nil {
		return m.say("Select a rule: t runs its test cases")
	}
	id := r.ID
	switch {
	case deref(r.Expression) == "":
		return m.say(id + " is a rule in prose only: there is nothing to test")
	case len(r.Tests) == 0:
		return m.say(id + " has no test cases yet: add one, or S scaffolds two in the Rules workspace")
	}
	stamp := m.snap.stamp
	// Where t was pressed decides how a failure shows: Rules marks the
	// cases in its Tests tab; Domain has no such tab, so its failures go
	// to the problem strip, as a failed command's do.
	inRules := m.ws == wsRules
	if m.ruleRuns == nil {
		m.ruleRuns = map[string]ruleRun{}
	}
	m.ruleRuns[id] = ruleRun{stamp: stamp, running: true}
	m.dropTrace() // a run's results replace what x explained
	return readOp(m, m.ctx, core.RuleTest(), core.RuleTestIn{Rule: id, Report: true}, func(m *Model, res core.Result[core.RuleTestOut], err error, line string) tea.Cmd {
		if err != nil {
			ps := contract.ProblemsOf(err)
			msg := err.Error()
			if len(ps) > 0 {
				msg = ps[0].Message
			}
			m.ruleRuns[id] = ruleRun{stamp: stamp, errored: true, failure: msg}
			m.logLine(line, true, "")
			if len(ps) > 0 {
				m.fail(ps)
			}
			return nil
		}
		d := res.Data
		run := runOf(stamp, core.RuleRun{Rule: d.Rule, Expression: d.Expression, Results: d.Results, Passed: d.Passed, Failed: d.Failed, NotRun: d.NotRun, Issues: d.Issues})
		m.ruleRuns[id] = run
		failed := run.failed > 0 || len(run.issues) > 0
		m.logLine(line, failed && !inRules, "")
		if failed && !inRules {
			var errs []contract.Problem
			for _, p := range res.Problems {
				if p.Severity == contract.SeverityError {
					errs = append(errs, p)
				}
			}
			m.fail(errs)
		}
		return m.say(m.runSummary(id, run, inRules))
	})
}

// runOf is a rule's run (rule test --report) as a ruleRun.
func runOf(stamp string, rr core.RuleRun) ruleRun {
	return ruleRun{stamp: stamp, passed: rr.Passed, failed: rr.Failed, notRun: rr.NotRun,
		errored: len(rr.Issues) > 0, results: rr.Results, issues: rr.Issues}
}

// runSummary is a run's toast: information only (in Rules a failure
// shows on the rule's row and its Tests tab; in Domain on the problem
// strip). ✓ only when every case ran and passed.
func (m *Model) runSummary(id string, run ruleRun, inRules bool) string {
	where := " (its Tests tab shows which)"
	if !inRules {
		where = " (o opens it in Rules)"
	}
	counts := strconv.Itoa(run.passed) + " passed, " + strconv.Itoa(run.failed) + " failed"
	if run.notRun > 0 {
		counts += ", " + strconv.Itoa(run.notRun) + " not run (time ran out)"
	}
	switch {
	case len(run.issues) > 0:
		if inRules {
			return id + " does not type-check: no case ran (its Editor shows why)"
		}
		return id + " does not type-check: no case ran (o opens it in Rules)"
	case run.failed > 0:
		return "Ran " + id + ": " + counts + where
	case run.notRun > 0:
		return "Ran " + id + ": " + counts
	}
	return m.g.check + " " + id + ": " + counts
}

// testAll runs every rule's test cases (rule test --report): each rule's result
// is stored as t stores it, for the snapshot it ran on.
func (m *Model) testAll() tea.Cmd {
	stamp := m.snap.stamp
	if m.ruleRuns == nil {
		m.ruleRuns = map[string]ruleRun{}
	}
	n := 0
	for _, c := range m.snap.doc.Contexts {
		for _, o := range c.Objects {
			for _, r := range o.Rules {
				if deref(r.Expression) != "" && len(r.Tests) > 0 {
					m.ruleRuns[r.ID] = ruleRun{stamp: stamp, running: true}
					n++
				}
			}
		}
	}
	if n == 0 {
		return m.say("No rule has test cases yet: n on a rule's Tests tab adds one, S scaffolds two")
	}
	m.dropTrace()
	return readOp(m, m.ctx, core.RuleTest(), core.RuleTestIn{Report: true}, func(m *Model, res core.Result[core.RuleTestOut], err error, line string) tea.Cmd {
		for id, run := range m.ruleRuns {
			if run.stamp == stamp && run.running {
				delete(m.ruleRuns, id) // replaced below, or not run
			}
		}
		if err != nil {
			m.logLine(line, true, "")
			m.fail(contract.ProblemsOf(err))
			return nil
		}
		m.logLine(line, false, "")
		for _, rr := range res.Data.Rules {
			m.ruleRuns[rr.Rule] = runOf(stamp, rr)
		}
		d := res.Data
		msg := fmt.Sprintf("%s %d rules: %d cases passed, %d failed", m.g.check, len(d.Rules), d.Passed, d.Failed)
		switch {
		case d.Failed > 0 || d.Broken > 0:
			msg = fmt.Sprintf("Ran %d rules: %d cases passed, %d failed, %d rules do not type-check (marked in [1] and [2])", len(d.Rules), d.Passed, d.Failed, d.Broken)
		case d.NotRun > 0:
			msg = fmt.Sprintf("Ran %d rules: %d cases passed, %d failed", len(d.Rules), d.Passed, d.Failed) // no ✓: some did not run
		}
		if d.NotRun > 0 {
			msg += fmt.Sprintf(", %d not run (time ran out)", d.NotRun)
		}
		return m.say(msg)
	})
}

// runShown is the rule's last run if it is for the current snapshot.
func (m *Model) runShown(id string) (ruleRun, bool) {
	run, ok := m.ruleRuns[id]
	return run, ok && run.stamp == m.snap.stamp
}
