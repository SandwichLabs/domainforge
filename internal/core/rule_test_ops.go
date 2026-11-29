package core

// rule test: run a rule's test cases (or every rule's) and report each case's result.

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// RuleTestIn is what rule test evaluates.
type RuleTestIn struct {
	Rule       string `json:"rule,omitempty" arg:"rule" jsonschema:"the rule: R-001 (its cases), a field with constraints, or a transition with a guard; with expression, the object (or transition) to evaluate it against; none: every rule's cases (a gate: exit 1 if any fails, does not type-check or did not run)"`
	Payload    string `json:"payload,omitempty" flag:"payload" payload:"value" jsonschema:"a sample to evaluate instead of the rule's cases, as JSON or YAML: the object's fields (and, for a guard, event: the event's payload)"`
	Expect     string `json:"expect,omitempty" flag:"expect" jsonschema:"with {{payload}}: pass or fail; a different result is a failure"`
	Expression string `json:"expression,omitempty" flag:"expression" jsonschema:"an ad-hoc CEL expression to type-check and evaluate on {{payload}}, instead of the rule's"`
	Trace      bool   `json:"trace,omitempty" flag:"trace" jsonschema:"add each result's trace: the sub-expressions' values that decided it (results[].trace; with no rule, rules[].results[].trace, failures first within the output's budget); a failure's message then ends with the why. It changes no result, count or exit code"`
	Object     string `json:"object,omitempty" flag:"object" jsonschema:"with no rule: only this object's rules (Context.Object)"`
	Context    string `json:"context,omitempty" flag:"context" jsonschema:"with no rule: only this context's rules"`
	Report     bool   `json:"report,omitempty" flag:"report" jsonschema:"every result as data, exit 0, instead of the gate (exit 1); not with {{payload}}"`
}

// RuleTestOut is what rule test found.
type RuleTestOut struct {
	Rule       string             `json:"rule" jsonschema:"what was evaluated: R-001, a field, a transition or an object"`
	Expression string             `json:"expression" jsonschema:"the expression evaluated"`
	Results    []model.TestResult `json:"results" jsonschema:"one per case or payload, in order"`
	Passed     int                `json:"passed" jsonschema:"results with an expectation that are what was expected"`
	Failed     int                `json:"failed" jsonschema:"results with an expectation that are not (rule test then fails, exit 1, unless report)"`
	Evaluated  int                `json:"evaluated" jsonschema:"a payload with no expectation, evaluated (pass, fail, or error when it could not be evaluated): reported, not checked"`
	NotRun     int                `json:"not_run" jsonschema:"cases the time budget did not reach"`
	Broken     int                `json:"broken" jsonschema:"rules that do not type-check"`
	Issues     []ExprIssueView    `json:"issues" jsonschema:"why the rule named does not type-check"`
	// Rules is set when no rule was named: every rule's run.
	Rules []RuleRun `json:"rules" jsonschema:"with no rule named: each rule run, in model order (rule, expression and results are then empty; passed, failed, not_run and broken the totals)"`
}

// RuleTest runs a rule's cases, or evaluates a rule or an ad-hoc expression
// on one payload.
func RuleTest() Op[RuleTestIn, RuleTestOut] {
	return Op[RuleTestIn, RuleTestOut]{
		Meta: Meta{Name: "rule.test", Examples: []Example{{Args: `rule test R-001`, Comment: "run a rule's test cases"}}, Path: []string{"rule", "test"}, Tool: "rule_test", ReadOnly: true,
			Summary: "Run a rule's test cases, or evaluate a rule, field constraint, guard or ad-hoc CEL expression on a sample payload"},
		Run: runRuleTest,
	}
}

func runRuleTest(ctx context.Context, d Deps, in RuleTestIn) (Result[RuleTestOut], error) {
	if err := ruleTestForm(in); err != nil {
		return Result[RuleTestOut]{}, err
	}
	if strings.TrimSpace(in.Rule) == "" {
		return runEveryRuleTest(ctx, d, in)
	}
	if in.Expect != "" {
		if err := oneOf("expect", in.Expect, model.RuleExpectations()); err != nil {
			return Result[RuleTestOut]{}, err
		}
		if in.Payload == "" {
			return Result[RuleTestOut]{}, usage(model.CodeBadValue, "expect goes with a payload", "")
		}
	}
	adHoc := strings.TrimSpace(in.Expression)
	if adHoc != "" && strings.TrimSpace(in.Payload) == "" {
		return Result[RuleTestOut]{}, usage(model.CodeBadValue, "an ad-hoc expression needs a payload to evaluate it on", "domainforge rule test "+quote(in.Rule)+" --expression '…' --payload '{…}'")
	}
	payload, err := payloadMap(in.Payload, "payload")
	if err != nil {
		return Result[RuleTestOut]{}, err
	}
	p, _, err := loadProject(d)
	if err != nil {
		return Result[RuleTestOut]{}, err
	}
	el, err := ruleTarget(p, in.Rule, adHoc != "")
	if err != nil {
		return Result[RuleTestOut]{}, err
	}
	sc, err := newScope(d, p)
	if err != nil {
		return Result[RuleTestOut]{}, err
	}
	src, compiled, issues, err := compileRuleTest(p, sc, el, adHoc)
	if err != nil {
		return Result[RuleTestOut]{}, err
	}
	out := RuleTestOut{Rule: el.name(), Expression: src, Results: []model.TestResult{}, Issues: []ExprIssueView{}, Rules: []RuleRun{}}
	if len(issues) > 0 {
		return brokenRuleTest(in, out, issues, el.uri(p))
	}
	results, vars, err := ruleTestResults(ctx, el, in, compiled, payload)
	if err != nil {
		return Result[RuleTestOut]{}, err
	}
	out.Results = append(out.Results, results...)
	if in.Trace {
		items := make([]traceItem, len(out.Results))
		for i := range out.Results {
			items[i] = traceItem{check: compiled, vars: vars[i], res: &out.Results[i]}
		}
		traceResults(ctx, d, items)
	}
	if probs := countResults(&out, el.uri(p)); len(probs) > 0 {
		if in.Report {
			return Result[RuleTestOut]{Data: out, Problems: probs, Next: []string{"domainforge rule show " + quote(out.Rule)}}, nil
		}
		// The same envelope either way; text mode also prints the report
		// (docs/contract.md, Checks).
		return Result[RuleTestOut]{}, checkFailed(out, probs, nil)
	}
	warn := []contract.Problem{}
	if in.Payload != "" {
		self := model.ExprType{Kind: model.ExprObject, Object: el.ctx.Name + "." + el.obj.Name}
		if el.kind == KindTransition {
			warn = unknownKeyWarnings(sc, self, payload, "payload", model.VarEvent)
		} else {
			warn = unknownKeyWarnings(sc, self, payload, "payload")
		}
	}
	next := []string{"domainforge rule show " + quote(out.Rule)}
	if slices.ContainsFunc(out.Results, func(r model.TestResult) bool { return r.Result == model.ResultError }) {
		next = append([]string{"domainforge object show " + quote(objRef(el.ctx, el.obj))}, next...)
	}
	return Result[RuleTestOut]{Data: out, Problems: warn, Next: next}, nil
}

// brokenRuleTest is rule test of a rule whose expression does not
// type-check: no case runs; the gate fails, the report says why as data.
func brokenRuleTest(in RuleTestIn, out RuleTestOut, issues []model.ExprIssue, uri string) (Result[RuleTestOut], error) {
	var probs []contract.Problem
	for _, is := range issues {
		out.Issues = append(out.Issues, ExprIssueView{Message: is.Message, Line: is.Line, Column: is.Column})
		probs = append(probs, contract.Problem{Code: model.CodeRuleTypeError, Severity: contract.SeverityError,
			Message: fmt.Sprintf("%s: %s (line %d, column %d)", out.Rule, is.Message, is.Line, is.Column), URI: uri})
	}
	out.Broken = 1
	if in.Report {
		return Result[RuleTestOut]{Data: out, Problems: probs, Next: []string{"domainforge rule show " + quote(out.Rule)}}, nil
	}
	return Result[RuleTestOut]{}, checkFailed(out, probs, nil)
}

// ruleTestForm refuses the input combinations rule test does not take:
// report with a payload, object or context with a rule.
func ruleTestForm(in RuleTestIn) error {
	switch {
	case in.Report && in.Payload != "":
		return usage(model.CodeBadValue, "report runs cases; a payload without expect is already reported", "domainforge rule test "+quote(in.Rule)+" --payload '{…}'")
	case strings.TrimSpace(in.Rule) != "" && (in.Object != "" || in.Context != ""):
		return usage(model.CodeBadValue, "object and context narrow the run of every rule's cases: leave the rule out", "domainforge rule test --object Ordering.Order")
	}
	return nil
}

// runEveryRuleTest is rule test with no rule: every rule's cases, as rule
// report runs them, as a gate (docs/contract.md, Checks): a case that
// fails, a rule that does not type-check or a case that did not run
// fails it.
func runEveryRuleTest(ctx context.Context, d Deps, in RuleTestIn) (Result[RuleTestOut], error) {
	if in.Payload != "" || in.Expect != "" || strings.TrimSpace(in.Expression) != "" {
		return Result[RuleTestOut]{}, usage(model.CodeBadValue, "a payload, an expectation or an expression needs a rule to go with", "domainforge rule test R-001 --payload '{…}'")
	}
	p, _, err := loadProject(d)
	if err != nil {
		return Result[RuleTestOut]{}, err
	}
	keep, err := rulesFilter(p, in.Object, in.Context)
	if err != nil {
		return Result[RuleTestOut]{}, err
	}
	rep, probs, err := runRules(ctx, d, p, keep, in.Trace)
	if err != nil {
		return Result[RuleTestOut]{}, err
	}
	out := RuleTestOut{Results: []model.TestResult{}, Issues: []ExprIssueView{}, Rules: rep.Rules, Passed: rep.Passed, Failed: rep.Failed, NotRun: rep.NotRun, Broken: rep.Broken}
	next := []string{}
	if out.Failed > 0 || out.Broken > 0 {
		next = append(next, "domainforge rule test <rule-id>")
	}
	if in.Report {
		return Result[RuleTestOut]{Data: out, Problems: probs, Next: next}, nil
	}
	if err := rulesGate(out, rep, probs); err != nil {
		return Result[RuleTestOut]{}, err
	}
	return Result[RuleTestOut]{Data: out, Problems: probs, Next: next}, nil
}

// rulesGate is the rules' gate (rule test with no rule): nil when every case ran and passed and every rule type-checks,
// else the failed check with report, its errors first (cases the budget
// left unrun become errors: a gate never passes on them).
func rulesGate(report any, rep ruleRuns, probs []contract.Problem) error {
	if rep.Failed == 0 && rep.Broken == 0 && rep.NotRun == 0 {
		return nil
	}
	var findings, others []contract.Problem
	for _, pr := range probs {
		if pr.Code == model.CodeRuleNotRun {
			pr.Severity = contract.SeverityError
		}
		if pr.Severity == contract.SeverityError {
			findings = append(findings, pr)
		} else {
			others = append(others, pr)
		}
	}
	return checkFailed(report, findings, others)
}

// sameJSONValue compares two payloads as JSON.
func sameJSONValue(a, b any) bool {
	x, errA := json.Marshal(a)
	y, errB := json.Marshal(b)
	return errA == nil && errB == nil && string(x) == string(y)
}

// compileRuleTest compiles what rule test evaluates for el: an ad-hoc
// expression, a rule's, a guard, or a field's constraints.
func compileRuleTest(p *model.Project, sc *model.Scope, el element, adHoc string) (string, *model.Check, []model.ExprIssue, error) {
	r := model.Resolve(p)
	var src string
	var vars []model.ExprVar
	switch {
	case adHoc != "" && el.kind == KindTransition:
		src, vars = adHoc, model.GuardVars(r, el.ctx, el.obj, el.tr)
	case adHoc != "":
		src, vars = adHoc, model.RuleVars(r, el.ctx, el.obj)
	case el.kind == KindRule:
		if el.rule.Expression == "" {
			return "", nil, nil, usage(model.CodeBadValue, el.label()+" is a rule in prose only: it has no expression to test", "domainforge rule edit "+el.rule.ID+" --expression '…'")
		}
		src, vars = el.rule.Expression, model.RuleVars(r, el.ctx, el.obj)
	case el.kind == KindTransition:
		src, vars = el.tr.Guard, model.GuardVars(r, el.ctx, el.obj, el.tr)
	default: // a field's constraints
		e, issues := model.FieldCheck(p, sc, el.ctx, el.obj, el.fld)
		return model.ConstraintExpressionIn(model.Resolve(p), el.obj, el.fld), e, issues, nil
	}
	e, issues := sc.Compile(vars, src)
	return src, e, issues, nil
}

// countResults counts out's passes and failures, and gives a failure's
// problem for each result that is not as expected (with its trace's why).
func countResults(out *RuleTestOut, uri string) []contract.Problem {
	var probs []contract.Problem
	for i, res := range out.Results {
		if res.Expect == "" {
			// A payload with no expectation is an evaluation: reported,
			// an error included, never a failure.
			out.Evaluated++
			continue
		}
		if res.OK {
			out.Passed++
			continue
		}
		out.Failed++
		name := fmt.Sprint(i + 1)
		if res.Name != "" {
			name += " (" + res.Name + ")"
		}
		msg := fmt.Sprintf("%s: case %s expects %s but %s", out.Rule, name, res.Expect, res.Describe())
		probs = append(probs, contract.Problem{Code: model.CodeRuleTestFailed, Severity: contract.SeverityError, Message: withWhy(msg, res.Trace), URI: uri})
	}
	return probs
}

// ruleTestResults evaluates a payload, or a rule's cases, and gives the
// values each was evaluated on.
func ruleTestResults(ctx context.Context, el element, in RuleTestIn, e *model.Check, payload map[string]any) ([]model.TestResult, []map[string]any, error) {
	switch {
	case in.Payload != "":
		vars := model.ObjectVars(payload)
		res := model.Evaluate(ctx, e, vars)
		if in.Expect != "" {
			res.Expect, res.OK = in.Expect, res.Result == in.Expect
		}
		return []model.TestResult{res}, []map[string]any{vars}, nil
	case el.kind == KindRule && len(el.rule.Tests) > 0:
		var out []model.TestResult
		var vars []map[string]any
		for _, t := range el.rule.Tests {
			out = append(out, model.RunTest(ctx, e, t))
			vars = append(vars, model.ObjectVars(t.Payload))
		}
		return out, vars, nil
	}
	return nil, nil, usage(model.CodeBadValue, el.label()+" has no test cases; give a payload to evaluate it on",
		"domainforge rule test "+quote(in.Rule)+" --payload '{…}'")
}
