package core

import (
	"context"
	"fmt"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/textsafe"
)

// The run of every rule's cases (rule test with no rule, and its report):
// each rule with an expression and cases, in model order, within the rule
// budget.

// RuleRun is one rule's run.
type RuleRun struct {
	Rule       string             `json:"rule" jsonschema:"the rule: R-001"`
	Object     string             `json:"object" jsonschema:"its object: Context.Object"`
	URI        string             `json:"uri" jsonschema:"the rule's meta URI"`
	Expression string             `json:"expression" jsonschema:"the expression evaluated"`
	Results    []model.TestResult `json:"results" jsonschema:"one per case that ran, in order; empty when it does not type-check"`
	Passed     int                `json:"passed" jsonschema:"cases whose result is what they expect"`
	Failed     int                `json:"failed" jsonschema:"cases whose result is not (an evaluation error is a failure)"`
	NotRun     int                `json:"not_run" jsonschema:"cases the time budget did not reach"`
	Issues     []ExprIssueView    `json:"issues" jsonschema:"why the expression does not type-check (no case ran); empty when it does"`
}

// ruleRuns is every run, and the totals.
type ruleRuns struct {
	Rules  []RuleRun
	Passed int
	Failed int
	NotRun int
	Broken int
}

// runRules runs the cases of one rule (only), or of every rule of the
// objects keep keeps that has an expression and cases, in model order,
// within the rule budget (rule test with no rule). With
// trace, every result that ran then gets its trace (traceResults), and
// each failed case's problem its why.
func runRules(ctx context.Context, d Deps, p *model.Project, keep func(*model.Context, *model.Object) bool, trace bool) (ruleRuns, []contract.Problem, error) {
	sc, err := newScope(d, p)
	if err != nil {
		return ruleRuns{}, nil, err
	}
	budget := d.rulesBudget()
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	r := model.Resolve(p)
	out := ruleRuns{Rules: []RuleRun{}}
	probs := []contract.Problem{}
	var refs []caseRef
	for _, c := range p.Contexts {
		for _, o := range c.Objects {
			if !keep(c, o) {
				continue
			}
			for _, rl := range o.Rules {
				if rl.Expression == "" || len(rl.Tests) == 0 {
					continue
				}
				run, ps, cs := reportRule(ctx, p, r, sc, c, o, rl)
				refs = appendRefs(refs, cs, len(out.Rules), len(probs))
				out.Rules = append(out.Rules, run)
				probs = append(probs, ps...)
				out.Passed += run.Passed
				out.Failed += run.Failed
				out.NotRun += run.NotRun
				if len(run.Issues) > 0 {
					out.Broken++
				}
			}
		}
	}
	if trace {
		traceRuns(parent, d, &out, probs, refs)
	}
	if out.NotRun > 0 {
		why := "the rule test time budget ran out"
		if parent.Err() != nil {
			why = "the run was cancelled"
		}
		probs = append(probs, contract.Problem{Code: model.CodeRuleNotRun, Severity: contract.SeverityWarning,
			Message: fmt.Sprintf("%d rule %s not run: %s", out.NotRun, textsafe.Plural(out.NotRun, "case", "cases"), why)})
	}
	return out, probs, nil
}

// rulesFilter is which objects' rules every rule's run takes: all, or
// one object's (object) or one context's (context).
func rulesFilter(p *model.Project, object, context string) (func(*model.Context, *model.Object) bool, error) {
	switch {
	case object != "" && context != "":
		return nil, usage(model.CodeBadValue, "give one of object and context (or neither, for every rule)", "domainforge rule test --object Ordering.Order")
	case object != "":
		_, o, err := findObject(p, object)
		if err != nil {
			return nil, err
		}
		return func(_ *model.Context, x *model.Object) bool { return x == o }, nil
	case context != "":
		c, err := findContext(p, context)
		if err != nil {
			return nil, err
		}
		return func(x *model.Context, _ *model.Object) bool { return x == c }, nil
	}
	return func(*model.Context, *model.Object) bool { return true }, nil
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
func traceRuns(parent context.Context, d Deps, out *ruleRuns, probs []contract.Problem, refs []caseRef) {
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
			run.NotRun = len(rl.Tests) - i
			break
		}
		res := model.RunTest(ctx, e, t)
		if !res.OK && ctx.Err() != nil {
			// The budget ran out during this case: not a verdict on it.
			run.NotRun = len(rl.Tests) - i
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
