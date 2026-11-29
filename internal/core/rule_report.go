package core

import (
	"context"
	"fmt"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/textsafe"
)

// rule report runs rules' test cases and reports every result as data
// (exit 0), as rule check reports its issues: a front end shows each
// case's outcome, the CEL error included, which rule test's failure (exit
// 1, no data) cannot carry. One rule's cases (rule), or every rule's that
// has cases, in model order.

// RuleReportIn chooses the rules to run.
type RuleReportIn struct {
	Rule    string `json:"rule,omitempty" flag:"rule" jsonschema:"only this rule: R-001 (also when it has no cases); not with {{object}} or {{context}}"`
	Object  string `json:"object,omitempty" flag:"object" jsonschema:"only this object's rules: Context.Object; not with {{rule}} or {{context}}"`
	Context string `json:"context,omitempty" flag:"context" jsonschema:"only this context's rules; not with {{rule}} or {{object}}"`
	Check   bool   `json:"check,omitempty" flag:"check" jsonschema:"a gate (docs/contract.md, Checks): fail (exit 1) if a case fails or errs, a rule does not type-check or the budget left cases unrun, as rule test does; the report is printed in text mode"`
	Trace   bool   `json:"trace,omitempty" flag:"trace" jsonschema:"add each result's trace: the sub-expressions' values that decided it (rules[].results[].trace), failures first within the output's budget; it changes no result, count or exit code"`
}

// RuleRun is one rule's run.
type RuleRun struct {
	Rule       string             `json:"rule" jsonschema:"the rule: R-001"`
	Object     string             `json:"object" jsonschema:"its object: Context.Object"`
	URI        string             `json:"uri" jsonschema:"the rule's meta URI"`
	Expression string             `json:"expression" jsonschema:"the expression evaluated"`
	Results    []model.TestResult `json:"results" jsonschema:"one per case that ran, in order; empty when it does not type-check"`
	Passed     int                `json:"passed" jsonschema:"cases whose result is what they expect"`
	Failed     int                `json:"failed" jsonschema:"cases whose result is not (an evaluation error is a failure)"`
	Unchecked  int                `json:"unchecked" jsonschema:"cases not run: the time budget ran out"`
	Issues     []ExprIssueView    `json:"issues" jsonschema:"why the expression does not type-check (no case ran); empty when it does"`
}

// RuleReportOut is every run, and the totals.
type RuleReportOut struct {
	Rules     []RuleRun `json:"rules" jsonschema:"each rule run, in model order"`
	Passed    int       `json:"passed" jsonschema:"cases that passed, over every rule"`
	Failed    int       `json:"failed" jsonschema:"cases that failed, over every rule"`
	Unchecked int       `json:"unchecked" jsonschema:"cases not run: the time budget ran out"`
	Broken    int       `json:"broken" jsonschema:"rules that do not type-check"`
}

// RuleReport runs test cases and reports the results as data.
func RuleReport() Op[RuleReportIn, RuleReportOut] {
	return Op[RuleReportIn, RuleReportOut]{
		Meta: Meta{Name: "rule.report", Path: []string{"rule", "report"}, ReadOnly: true,
			Summary: "Run the test cases of one rule or every rule and report each result as data (exit 0; with {{check}} a gate that fails, as rule test does)"},
		Run: runRuleReport,
	}
}

func runRuleReport(ctx context.Context, d Deps, in RuleReportIn) (Result[RuleReportOut], error) {
	p, _, err := loadProject(d)
	if err != nil {
		return Result[RuleReportOut]{}, err
	}
	only, keep, err := reportFilter(p, in)
	if err != nil {
		return Result[RuleReportOut]{}, err
	}
	out, probs, err := runRules(ctx, d, p, only, keep, in.Trace)
	if err != nil {
		return Result[RuleReportOut]{}, err
	}
	if in.Check {
		if err := rulesGate(out, out, probs); err != nil {
			return Result[RuleReportOut]{}, err
		}
	}
	next := []string{}
	if out.Failed > 0 || out.Broken > 0 {
		next = append(next, "domainforge rule test <rule-id>")
	}
	return Result[RuleReportOut]{Data: out, Problems: probs, Next: next}, nil
}

// runRules runs the cases of one rule (only), or of every rule of the
// objects keep keeps that has an expression and cases, in model order,
// within the rule budget (rule report, and rule test with no rule). With
// trace, every result that ran then gets its trace (traceResults), and
// each failed case's problem its why.
func runRules(ctx context.Context, d Deps, p *model.Project, only *model.Rule, keep func(*model.Context, *model.Object) bool, trace bool) (RuleReportOut, []contract.Problem, error) {
	sc, err := newScope(d, p)
	if err != nil {
		return RuleReportOut{}, nil, err
	}
	budget := d.rulesBudget()
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	r := model.Resolve(p)
	out := RuleReportOut{Rules: []RuleRun{}}
	probs := []contract.Problem{}
	var refs []caseRef
	for _, c := range p.Contexts {
		for _, o := range c.Objects {
			if !keep(c, o) {
				continue
			}
			for _, rl := range o.Rules {
				switch {
				case only != nil && rl != only:
					continue
				case only == nil && (rl.Expression == "" || len(rl.Tests) == 0):
					continue
				}
				run, ps, cs := reportRule(ctx, p, r, sc, c, o, rl)
				refs = appendRefs(refs, cs, len(out.Rules), len(probs))
				out.Rules = append(out.Rules, run)
				probs = append(probs, ps...)
				out.Passed += run.Passed
				out.Failed += run.Failed
				out.Unchecked += run.Unchecked
				if len(run.Issues) > 0 {
					out.Broken++
				}
			}
		}
	}
	if trace {
		traceRuns(parent, d, &out, probs, refs)
	}
	if out.Unchecked > 0 {
		why := model.BudgetRanOut
		if parent.Err() != nil {
			why = "the run was cancelled"
		}
		probs = append(probs, contract.Problem{Code: model.CodeRuleUnchecked, Severity: contract.SeverityWarning,
			Message: fmt.Sprintf("%d rule %s not run: %s", out.Unchecked, textsafe.Plural(out.Unchecked, "case", "cases"), why)})
	}
	return out, probs, nil
}

// reportFilter is what rule report runs: one rule (only), or the rules of
// the objects keep keeps.
func reportFilter(p *model.Project, in RuleReportIn) (*model.Rule, func(*model.Context, *model.Object) bool, error) {
	all := func(*model.Context, *model.Object) bool { return true }
	given := 0
	for _, v := range []string{in.Rule, in.Object, in.Context} {
		if v != "" {
			given++
		}
	}
	if given > 1 {
		return nil, nil, usage(model.CodeBadValue, "give one of rule, object and context (or none, for every rule)", "domainforge rule report --object Ordering.Order")
	}
	switch {
	case in.Rule != "":
		el, err := findRule(p, in.Rule)
		if err != nil {
			return nil, nil, err
		}
		if el.rule.Expression == "" {
			return nil, nil, usage(model.CodeBadValue, el.label()+" is a rule in prose only: it has no expression to test", "domainforge rule edit "+el.rule.ID+" --expression '…'")
		}
		return el.rule, all, nil
	case in.Object != "":
		_, o, err := findObject(p, in.Object)
		if err != nil {
			return nil, nil, err
		}
		return nil, func(_ *model.Context, x *model.Object) bool { return x == o }, nil
	case in.Context != "":
		c, err := findContext(p, in.Context)
		if err != nil {
			return nil, nil, err
		}
		return nil, func(x *model.Context, _ *model.Object) bool { return x == c }, nil
	}
	return nil, all, nil
}

// appendRefs adds a rule's case refs, as run number run whose problems
// start at prob.
func appendRefs(refs, cs []caseRef, run, prob int) []caseRef {
	for _, cr := range cs {
		cr.run = run
		if cr.prob >= 0 {
			cr.prob += prob
		}
		refs = append(refs, cr)
	}
	return refs
}

// traceRuns traces the cases that ran (refs) and ends each failed one's
// problem with its why.
func traceRuns(parent context.Context, d Deps, out *RuleReportOut, probs []contract.Problem, refs []caseRef) {
	items := make([]traceItem, len(refs))
	for i, cr := range refs {
		items[i] = traceItem{check: cr.check, vars: cr.vars, res: &out.Rules[cr.run].Results[cr.result]}
	}
	traceResults(parent, d, items)
	for _, cr := range refs {
		if cr.prob >= 0 {
			probs[cr.prob].Message = withWhy(probs[cr.prob].Message, out.Rules[cr.run].Results[cr.result].Trace)
		}
	}
}

// caseRef is a case that ran, for its trace: the check and values it was
// evaluated on, its run and result, and its problem (-1 for none).
type caseRef struct {
	check             *model.Check
	vars              map[string]any
	run, result, prob int
}

// reportRule runs one rule's cases while the budget lasts.
func reportRule(ctx context.Context, p *model.Project, r *model.Resolution, sc *model.Scope, c *model.Context, o *model.Object, rl *model.Rule) (RuleRun, []contract.Problem, []caseRef) {
	run := RuleRun{Rule: rl.ID, Object: objRef(c, o), URI: model.RuleURI(p, c, o, rl), Expression: rl.Expression,
		Results: []model.TestResult{}, Issues: []ExprIssueView{}}
	var probs []contract.Problem
	e, issues := sc.Compile(model.RuleVars(r, c, o), rl.Expression)
	for _, is := range issues {
		run.Issues = append(run.Issues, ExprIssueView{Message: is.Message, Line: is.Line, Column: is.Column})
		probs = append(probs, contract.Problem{Code: model.CodeRuleTypeError, Severity: contract.SeverityError, URI: run.URI,
			Message: fmt.Sprintf("%s: %s (line %d, column %d)", rl.ID, is.Message, is.Line, is.Column)})
	}
	if len(issues) > 0 {
		return run, probs, nil
	}
	var refs []caseRef
	for i, t := range rl.Tests {
		if ctx.Err() != nil {
			run.Unchecked = len(rl.Tests) - i
			break
		}
		res := model.RunTest(ctx, e, t)
		if !res.OK && ctx.Err() != nil {
			// The budget ran out during this case: not a verdict on it.
			run.Unchecked = len(rl.Tests) - i
			break
		}
		run.Results = append(run.Results, res)
		ref := caseRef{check: e, vars: model.ObjectVars(t.Payload), result: len(run.Results) - 1, prob: -1}
		if res.OK {
			run.Passed++
			refs = append(refs, ref)
			continue
		}
		ref.prob = len(probs)
		refs = append(refs, ref)
		run.Failed++
		name := fmt.Sprint(i + 1)
		if t.Name != "" {
			name += " (" + t.Name + ")"
		}
		probs = append(probs, contract.Problem{Code: model.CodeRuleTestFailed, Severity: contract.SeverityError, URI: run.URI,
			Message: strings.TrimSpace(fmt.Sprintf("%s: case %s expects %s but %s", rl.ID, name, t.Expect, res.Describe()))})
	}
	return run, probs, refs
}
