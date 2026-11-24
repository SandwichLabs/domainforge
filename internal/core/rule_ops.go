package core

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// Rules (docs/project-format.md, Rules): an object's rules (R-nnn, with a
// CEL expression and sample payloads), its fields' constraints and its
// machines' guards. rule list and rule show report all three, each with
// its kind and enforcement.

// RuleListOut lists rules.
type RuleListOut struct {
	Rules []model.RuleInfo `json:"rules" jsonschema:"rules in model order: per object, its field constraints, its rules, then its guards"`
}

// RuleTestView is one sample payload of a rule.
type RuleTestView struct {
	Name    string         `json:"name" jsonschema:"the test's name"`
	Expect  string         `json:"expect" jsonschema:"pass or fail"`
	Payload map[string]any `json:"payload" jsonschema:"the sample payload: the object's fields by name"`
}

// RuleShowOut describes a rule.
type RuleShowOut struct {
	model.RuleInfo
	Cases []RuleTestView `json:"cases" jsonschema:"its sample payloads (tests), in order"`
}

// ruleTarget resolves what rule show and rule test take: a rule (R-001),
// a field with constraints, or a transition with a guard; with an ad-hoc
// expression, also an object or any transition.
func ruleTarget(p *model.Project, ref string, adHoc bool) (element, error) {
	el, err := resolve(p, ref, "")
	if err != nil && contract.ExitCode(err) == contract.ExitUsage && !adHoc {
		// Ambiguous: a rule-like kind may still be unique.
		for _, k := range []string{KindRule, KindField, KindTransition} {
			if e, kerr := resolve(p, ref, k); kerr == nil {
				return e, nil
			}
		}
	}
	if err != nil {
		return el, err
	}
	switch {
	case el.kind == KindRule:
	case el.kind == KindField && (adHoc || el.fld.HasConstraints()):
	case el.kind == KindTransition && (adHoc || el.tr.Guard != ""):
	case el.kind == KindObject && adHoc:
	default:
		what := "a rule (R-001), a field with constraints, or a transition with a guard"
		if adHoc {
			what = "an object, field or transition"
		}
		return el, usage(CodeBadReference, fmt.Sprintf("%s is not %s", el.label(), what), "domainforge rule list")
	}
	return el, nil
}

// ruleInfo is the RuleInfo of a rule-like element.
func ruleInfo(p *model.Project, sc *model.Scope, el element) model.RuleInfo {
	uri := el.uri(p)
	for _, r := range model.Rules(p, sc) {
		if r.URI == uri {
			return r
		}
	}
	return model.RuleInfo{ID: el.name(), Target: el.label(), Requirements: []string{}, URI: uri}
}

func newScope(d Deps, p *model.Project) (*model.Scope, error) {
	sc, err := model.NewScope(expressions(d), p, model.Resolve(p))
	if err != nil {
		return nil, contract.Fail(contract.ExitInternal, model.CodeRuleUnchecked, err.Error(), "")
	}
	return sc, nil
}

// RuleAddIn adds a rule.
type RuleAddIn struct {
	Object      string   `json:"object" arg:"object" jsonschema:"the object the rule constrains: Context.Object"`
	Expression  string   `json:"expression,omitempty" flag:"expression" jsonschema:"a CEL expression that holds for every valid object, over its fields by name and self: endDate > startDate, or total.amount == lines.map(l, l.price.amount * double(l.quantity)).sum(); leave it out for a rule in prose only"`
	Message     string   `json:"message,omitempty" flag:"message" jsonschema:"what the rule says, as people read it (shown when it is broken)"`
	Severity    string   `json:"severity,omitempty" flag:"severity" jsonschema:"error (the default), warning or info"`
	Requirement []string `json:"requirement,omitempty" flag:"requirement" jsonschema:"a requirement it implements, REQ-nnn (repeat the flag for more)"`
	ID          string   `json:"id,omitempty" flag:"id" jsonschema:"its ID, R-nnn (default: the next free one)"`
	IfNotExists bool     `json:"if_not_exists,omitempty" flag:"if-not-exists" jsonschema:"succeed without changes when the object already has a rule with this expression (or, without one, this message)"`
	DryRun      bool     `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing"`
}

// RuleAdd adds a rule to an object.
func RuleAdd() Op[RuleAddIn, EditOut] {
	return Op[RuleAddIn, EditOut]{
		Meta: Meta{Name: "rule.add", Path: []string{"rule", "add"}, Summary: "Add a rule to an object: a CEL expression every valid instance satisfies, or prose; it takes the next R-nnn ID"},
		Run: func(ctx context.Context, d Deps, in RuleAddIn) (Result[EditOut], error) {
			expr, msg := strings.TrimSpace(in.Expression), strings.TrimSpace(in.Message)
			if expr == "" && msg == "" {
				return Result[EditOut]{}, usage(CodeBadValue, "a rule needs an expression, a message, or both", "domainforge rule add "+quote(in.Object)+" --expression '…' --message '…'")
			}
			if err := oneOf("severity", in.Severity, model.RuleSeverities()); err != nil {
				return Result[EditOut]{}, err
			}
			id := strings.ToUpper(strings.TrimSpace(in.ID))
			if id != "" && !model.IsRuleID(id) {
				return Result[EditOut]{}, usage(CodeBadValue, fmt.Sprintf("rule ID %q must have the form R-001", in.ID), "")
			}
			var el element
			e, err := edit(ctx, d, editOpts{dryRun: in.DryRun}, func(p *model.Project) error {
				var err error
				el, err = addRule(p, in, id, expr, msg)
				return err
			})
			if err != nil {
				return Result[EditOut]{}, err
			}
			next := []string{"domainforge rule case add " + el.rule.ID + " --payload '{…}' --expect pass"}
			if expr == "" {
				next = []string{"domainforge rule show " + el.rule.ID}
			}
			return e.result(in.DryRun, ActionCreated, el.ref(e.p), nil, next), nil
		},
	}
}

// addRule adds the rule in describes to its object, or finds the one it
// would duplicate.
func addRule(p *model.Project, in RuleAddIn, id, expr, msg string) (element, error) {
	c, o, err := findObject(p, in.Object)
	if err != nil {
		return element{}, err
	}
	el := element{kind: KindRule, ctx: c, obj: o}
	for _, r := range o.Rules {
		if (expr != "" && r.Expression == expr) || (expr == "" && r.Expression == "" && r.Message == msg) {
			el.rule = r
			if in.IfNotExists {
				return el, nil
			}
			return el, exists(el.label()+" ("+objRef(c, o)+")", "domainforge rule show "+r.ID)
		}
	}
	if id == "" {
		id = model.NextRuleID(p)
	} else if _, _, other := model.RuleWithID(p, id); other != nil {
		return el, exists("rule "+id, "domainforge rule show "+id)
	}
	el.rule = &model.Rule{ID: id, Severity: in.Severity, Expression: expr, Message: msg, Requirements: upperList(in.Requirement)}
	o.Rules = append(o.Rules, el.rule)
	return el, nil
}

// RuleListIn filters the rule list.
type RuleListIn struct {
	Context     string `json:"context,omitempty" flag:"context" jsonschema:"only this context's rules"`
	Object      string `json:"object,omitempty" flag:"object" jsonschema:"only this object's rules: Context.Object"`
	Kind        string `json:"kind,omitempty" flag:"kind" jsonschema:"only rules of this kind: field, cross_field, invariant or guard"`
	Enforcement string `json:"enforcement,omitempty" flag:"enforcement" jsonschema:"only rules with this enforcement: native, extension or docs"`
}

// RuleList lists every rule: objects' rules, field constraints and guards.
func RuleList() Op[RuleListIn, RuleListOut] {
	return Op[RuleListIn, RuleListOut]{
		Meta: Meta{Name: "rule.list", Path: []string{"rule", "list"}, ReadOnly: true,
			Summary: "List rules (object rules, field constraints and guards) with their kind and enforcement: native, extension or docs"},
		Run: func(_ context.Context, d Deps, in RuleListIn) (Result[RuleListOut], error) {
			if err := oneOf("kind", in.Kind, model.RuleKinds()); err != nil {
				return Result[RuleListOut]{}, err
			}
			if err := oneOf("enforcement", in.Enforcement, model.Enforcements()); err != nil {
				return Result[RuleListOut]{}, err
			}
			p, _, err := loadProject(d)
			if err != nil {
				return Result[RuleListOut]{}, err
			}
			var keep func(file string) bool
			switch {
			case in.Object != "":
				c, o, err := findObject(p, in.Object)
				if err != nil {
					return Result[RuleListOut]{}, err
				}
				keep = func(file string) bool { return file == model.ObjectFile(c, o) }
			case in.Context != "":
				c, err := findContext(p, in.Context)
				if err != nil {
					return Result[RuleListOut]{}, err
				}
				keep = func(file string) bool { return strings.HasPrefix(file, model.ContextDir(c)+"/") }
			}
			sc, err := newScope(d, p)
			if err != nil {
				return Result[RuleListOut]{}, err
			}
			out := RuleListOut{Rules: []model.RuleInfo{}}
			for _, r := range model.Rules(p, sc) {
				if (keep == nil || keep(r.File)) && (in.Kind == "" || r.Kind == in.Kind) && (in.Enforcement == "" || r.Enforcement == in.Enforcement) {
					out.Rules = append(out.Rules, r)
				}
			}
			next := []string{}
			if len(out.Rules) > 0 {
				next = append(next, "domainforge rule show "+quote(out.Rules[0].ID))
			}
			return Result[RuleListOut]{Data: out, Next: next}, nil
		},
	}
}

// RuleShowIn names a rule.
type RuleShowIn struct {
	Rule string `json:"rule" arg:"rule" jsonschema:"the rule: R-001, a field with constraints (Ordering.OrderLine.quantity), or a transition with a guard (Ordering.Order#lifecycle/Placed:Paid)"`
}

// RuleShow describes a rule, its sample payloads and its problems.
func RuleShow() Op[RuleShowIn, RuleShowOut] {
	return Op[RuleShowIn, RuleShowOut]{
		Meta: Meta{Name: "rule.show", Path: []string{"rule", "show"}, Summary: "Show a rule: its expression, kind, enforcement, sample payloads and problems", ReadOnly: true},
		Run: func(ctx context.Context, d Deps, in RuleShowIn) (Result[RuleShowOut], error) {
			p, _, err := loadProject(d)
			if err != nil {
				return Result[RuleShowOut]{}, err
			}
			el, err := ruleTarget(p, in.Rule, false)
			if err != nil {
				return Result[RuleShowOut]{}, err
			}
			sc, err := newScope(d, p)
			if err != nil {
				return Result[RuleShowOut]{}, err
			}
			out := RuleShowOut{RuleInfo: ruleInfo(p, sc, el), Cases: []RuleTestView{}}
			if el.rule != nil {
				for _, t := range el.rule.Tests {
					out.Cases = append(out.Cases, RuleTestView{Name: t.Name, Expect: t.Expect, Payload: payloadOrEmpty(t.Payload)})
				}
			}
			probs := []contract.Problem{}
			for _, pr := range validateProject(ctx, d, p) {
				if pr.URI == out.URI {
					probs = append(probs, pr)
				}
			}
			return Result[RuleShowOut]{Data: out, Problems: probs, Next: []string{"domainforge rule test " + quote(out.ID)}}, nil
		},
	}
}

func payloadOrEmpty(m map[string]any) map[string]any {
	if m == nil {
		return map[string]any{}
	}
	return m
}

// RuleEditIn changes a rule.
type RuleEditIn struct {
	Rule        string    `json:"rule" arg:"rule" jsonschema:"the rule: R-001"`
	Expression  *string   `json:"expression,omitempty" flag:"expression" jsonschema:"its CEL expression; empty makes it a rule in prose only"`
	Message     *string   `json:"message,omitempty" flag:"message" jsonschema:"what it says; empty clears"`
	Severity    *string   `json:"severity,omitempty" flag:"severity" jsonschema:"error, warning or info; empty means error"`
	Requirement *[]string `json:"requirement,omitempty" flag:"requirement" jsonschema:"the requirements it implements (repeat; replaces the list; empty clears)"`
	DryRun      bool      `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing"`
}

// RuleEdit changes a rule's expression, message, severity or requirements.
func RuleEdit() Op[RuleEditIn, EditOut] {
	return Op[RuleEditIn, EditOut]{
		Meta: Meta{Name: "rule.edit", Path: []string{"rule", "edit"}, Summary: "Change a rule's expression, message, severity or requirements"},
		Run: func(ctx context.Context, d Deps, in RuleEditIn) (Result[EditOut], error) {
			if in.Expression == nil && in.Message == nil && in.Severity == nil && in.Requirement == nil {
				return Result[EditOut]{}, usage(CodeNothingToChange, "give at least one of expression, message, severity, requirement", "")
			}
			if in.Severity != nil {
				if err := oneOf("severity", *in.Severity, model.RuleSeverities()); err != nil {
					return Result[EditOut]{}, err
				}
			}
			var el element
			e, err := edit(ctx, d, editOpts{dryRun: in.DryRun}, func(p *model.Project) error {
				var err error
				if el, err = findRule(p, in.Rule); err != nil {
					return err
				}
				setPtr(&el.rule.Expression, in.Expression)
				setPtr(&el.rule.Message, in.Message)
				setPtr(&el.rule.Severity, in.Severity)
				if in.Requirement != nil {
					el.rule.Requirements = upperList(*in.Requirement)
				}
				return nil
			})
			if err != nil {
				return Result[EditOut]{}, err
			}
			return e.result(in.DryRun, ActionUpdated, el.ref(e.p), nil, []string{"domainforge rule test " + el.rule.ID}), nil
		},
	}
}

// RuleCaseAddIn adds a sample payload to a rule, or (case) several.
type RuleCaseAddIn struct {
	Rule        string   `json:"rule" arg:"rule" jsonschema:"the rule: R-001"`
	Payload     string   `json:"payload,omitempty" flag:"payload" jsonschema:"the sample: the object's fields as JSON or YAML, e.g. {\"quantity\": 0}; omitted, {} (no fields)"`
	Expect      string   `json:"expect,omitempty" flag:"expect" jsonschema:"what the rule should make of it: pass or fail (needed unless case gives the cases)"`
	Name        string   `json:"name,omitempty" flag:"name" jsonschema:"a name for the case: total matches the lines (not a number: numbers name cases by position)"`
	Case        []string `json:"case,omitempty" flag:"case" jsonschema:"several cases at once, all or none: each a JSON object {\"name\": …, \"expect\": \"pass\", \"payload\": {…}} (repeat the flag; instead of payload, expect and name)"`
	IfNotExists bool     `json:"if_not_exists,omitempty" flag:"if-not-exists" jsonschema:"succeed without changes when the rule already has a case with this name (or, unnamed, this payload)"`
	DryRun      bool     `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing"`
}

// maxCasesAdded caps the cases one rule case add takes.
const maxCasesAdded = 64

// caseSpec is one case of rule case add --case.
type caseSpec struct {
	Name    string `json:"name"`
	Expect  string `json:"expect"`
	Payload any    `json:"payload"`
}

// caseName checks a case's name: not a number, which would read as a
// case's position.
func caseName(rule, name string) (string, error) {
	name = strings.TrimSpace(name)
	if model.CaseNameIsNumber(name) {
		return "", usage(model.CodeInvalidName, fmt.Sprintf("a case may not be named %q: a number names a case by its position", name),
			"give it a name with a letter in it: domainforge rule case add "+quote(rule)+" --name 'case "+name+"' …")
	}
	return name, nil
}

// casesToAdd are the cases in asks for: its payload, expect and name, or
// each case.
func casesToAdd(in RuleCaseAddIn) ([]*model.RuleTest, error) {
	hint := "domainforge rule case add " + quote(in.Rule) + " --payload '{…}' --expect pass"
	if len(in.Case) == 0 {
		if err := oneOf("expect", in.Expect, model.RuleExpectations()); err != nil || in.Expect == "" {
			return nil, usage(CodeBadValue, "a case expects pass or fail", hint)
		}
		payload, err := payloadMap(in.Payload, "payload")
		if err != nil {
			return nil, err
		}
		name, err := caseName(in.Rule, in.Name)
		if err != nil {
			return nil, err
		}
		return []*model.RuleTest{{Name: name, Expect: in.Expect, Payload: payloadOrEmpty(payload)}}, nil
	}
	if in.Payload != "" || in.Expect != "" || in.Name != "" {
		return nil, usage(CodeBadValue, "case gives whole cases: leave out payload, expect and name", "")
	}
	if len(in.Case) > maxCasesAdded {
		return nil, usage(model.CodeTooLarge, fmt.Sprintf("%d cases at once; at most %d", len(in.Case), maxCasesAdded), "")
	}
	var out []*model.RuleTest
	for i, text := range in.Case {
		what := fmt.Sprintf("case %d", i+1)
		if len(text) > 4*model.MaxPayloadBytes {
			return nil, usage(model.CodeTooLarge, fmt.Sprintf("%s is too large: %d bytes, at most %d", what, len(text), 4*model.MaxPayloadBytes), "")
		}
		var c caseSpec
		dec := json.NewDecoder(strings.NewReader(text))
		dec.DisallowUnknownFields()
		dec.UseNumber() // a decimal keeps its digits
		if err := dec.Decode(&c); err != nil {
			return nil, usage(CodeBadValue, what+" is not a JSON object with name, expect and payload: "+err.Error(), "")
		}
		if !slices.Contains(model.RuleExpectations(), c.Expect) {
			return nil, usage(CodeBadValue, what+": a case expects pass or fail", hint)
		}
		var payload map[string]any
		if c.Payload != nil {
			b, err := json.Marshal(c.Payload)
			if err != nil {
				return nil, usage(CodeBadValue, what+": "+err.Error(), "")
			}
			if payload, err = payloadMap(string(b), what+"'s payload"); err != nil {
				return nil, err
			}
		}
		name, err := caseName(in.Rule, c.Name)
		if err != nil {
			return nil, err
		}
		out = append(out, &model.RuleTest{Name: name, Expect: c.Expect, Payload: payloadOrEmpty(payload)})
	}
	return out, nil
}

// RuleCaseAdd adds a test case (a sample payload and the expected result)
// to a rule, or several in one write.
func RuleCaseAdd() Op[RuleCaseAddIn, EditOut] {
	return Op[RuleCaseAddIn, EditOut]{
		Meta: Meta{Name: "rule.case.add", Path: []string{"rule", "case", "add"}, Summary: "Add a test case to a rule: a sample payload and whether the rule should pass or fail on it (or several at once)"},
		Run: func(ctx context.Context, d Deps, in RuleCaseAddIn) (Result[EditOut], error) {
			adds, err := casesToAdd(in)
			if err != nil {
				return Result[EditOut]{}, err
			}
			var el element
			e, err := edit(ctx, d, editOpts{dryRun: in.DryRun}, func(p *model.Project) error {
				var err error
				if el, err = findRule(p, in.Rule); err != nil {
					return err
				}
			next:
				for _, t := range adds {
					for i, have := range el.rule.Tests {
						if (t.Name != "" && (have.Name == t.Name || strings.TrimSpace(have.Name) == t.Name)) || (t.Name == "" && have.Name == "" && sameJSONValue(have.Payload, t.Payload)) {
							if in.IfNotExists {
								continue next
							}
							return exists(fmt.Sprintf("case %d of %s", i+1, el.label()), "domainforge rule show "+el.rule.ID)
						}
					}
					el.rule.Tests = append(el.rule.Tests, t)
				}
				return nil
			})
			if err != nil {
				return Result[EditOut]{}, err
			}
			return e.result(in.DryRun, ActionUpdated, el.ref(e.p), nil, []string{"domainforge rule test " + el.rule.ID}), nil
		},
	}
}

// RuleTestIn is what rule test evaluates.
type RuleTestIn struct {
	Rule       string `json:"rule,omitempty" arg:"rule" jsonschema:"the rule: R-001 (its cases), a field with constraints, or a transition with a guard; with expression, the object (or transition) to evaluate it against; none: every rule's cases (a gate: exit 1 if any fails or did not run)"`
	Payload    string `json:"payload,omitempty" flag:"payload" jsonschema:"a sample to evaluate instead of the rule's cases, as JSON or YAML: the object's fields (and, for a guard, event: the event's payload)"`
	Expect     string `json:"expect,omitempty" flag:"expect" jsonschema:"with payload: pass or fail; a different result is a failure"`
	Expression string `json:"expression,omitempty" flag:"expression" jsonschema:"an ad-hoc CEL expression to type-check and evaluate on payload, instead of the rule's"`
}

// RuleTestOut is what rule test found.
type RuleTestOut struct {
	Rule       string             `json:"rule" jsonschema:"what was evaluated: R-001, a field, a transition or an object"`
	Expression string             `json:"expression" jsonschema:"the expression evaluated"`
	Results    []model.TestResult `json:"results" jsonschema:"one per case or payload, in order"`
	Passed     int                `json:"passed" jsonschema:"results that are what was expected"`
	Failed     int                `json:"failed" jsonschema:"results that are not (rule test then fails, exit 1)"`
	// Rules is set when no rule was named: every rule's run.
	Rules []RuleRun `json:"rules,omitempty" jsonschema:"with no rule named: each rule run, in model order, as rule report gives it (rule and expression are then empty, results empty, passed and failed the totals)"`
}

// RuleTest runs a rule's cases, or evaluates a rule or an ad-hoc expression
// on one payload.
func RuleTest() Op[RuleTestIn, RuleTestOut] {
	return Op[RuleTestIn, RuleTestOut]{
		Meta: Meta{Name: "rule.test", Path: []string{"rule", "test"}, Tool: "rule_test", ReadOnly: true,
			Summary: "Run a rule's test cases, or evaluate a rule, field constraint, guard or ad-hoc CEL expression on a sample payload"},
		Run: runRuleTest,
	}
}

func runRuleTest(ctx context.Context, d Deps, in RuleTestIn) (Result[RuleTestOut], error) {
	if strings.TrimSpace(in.Rule) == "" {
		return runEveryRuleTest(ctx, d, in)
	}
	if in.Expect != "" {
		if err := oneOf("expect", in.Expect, model.RuleExpectations()); err != nil {
			return Result[RuleTestOut]{}, err
		}
		if in.Payload == "" {
			return Result[RuleTestOut]{}, usage(CodeBadValue, "expect goes with a payload", "")
		}
	}
	adHoc := strings.TrimSpace(in.Expression)
	if adHoc != "" && strings.TrimSpace(in.Payload) == "" {
		return Result[RuleTestOut]{}, usage(CodeBadValue, "an ad-hoc expression needs a payload to evaluate it on", "domainforge rule test "+quote(in.Rule)+" --expression '…' --payload '{…}'")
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
	out := RuleTestOut{Rule: el.name(), Expression: src, Results: []model.TestResult{}}
	if len(issues) > 0 {
		var probs []contract.Problem
		for _, is := range issues {
			probs = append(probs, contract.Problem{Code: model.CodeRuleTypeError, Severity: contract.SeverityError,
				Message: fmt.Sprintf("%s: %s (line %d, column %d)", out.Rule, is.Message, is.Line, is.Column), URI: el.uri(p)})
		}
		return Result[RuleTestOut]{}, contract.Problems(contract.ExitInvalid, probs)
	}
	results, err := ruleTestResults(ctx, el, in, compiled, payload)
	if err != nil {
		return Result[RuleTestOut]{}, err
	}
	var probs []contract.Problem
	for i, res := range results {
		out.Results = append(out.Results, res)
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
		if res.Expect == "" {
			msg = fmt.Sprintf("%s: the payload: %s", out.Rule, res.Describe())
		}
		probs = append(probs, contract.Problem{Code: model.CodeRuleTestFailed, Severity: contract.SeverityError, Message: msg, URI: el.uri(p)})
	}
	if len(probs) > 0 {
		return Result[RuleTestOut]{}, contract.Problems(contract.ExitInvalid, probs)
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

// runEveryRuleTest is rule test with no rule: every rule's cases, as rule
// report runs them, as a gate (docs/contract.md, Checks): a case that
// fails, a rule that does not type-check or a case that did not run
// fails it.
func runEveryRuleTest(ctx context.Context, d Deps, in RuleTestIn) (Result[RuleTestOut], error) {
	if in.Payload != "" || in.Expect != "" || strings.TrimSpace(in.Expression) != "" {
		return Result[RuleTestOut]{}, usage(CodeBadValue, "a payload, an expectation or an expression needs a rule to go with", "domainforge rule test R-001 --payload '{…}'")
	}
	p, _, err := loadProject(d)
	if err != nil {
		return Result[RuleTestOut]{}, err
	}
	rep, probs, err := runRules(ctx, d, p, nil, func(*model.Context, *model.Object) bool { return true })
	if err != nil {
		return Result[RuleTestOut]{}, err
	}
	out := RuleTestOut{Results: []model.TestResult{}, Rules: rep.Rules, Passed: rep.Passed, Failed: rep.Failed}
	if rep.Failed > 0 || rep.Broken > 0 || rep.Unchecked > 0 {
		var findings, others []contract.Problem
		for _, pr := range probs {
			if pr.Code == model.CodeRuleUnchecked {
				pr.Severity = contract.SeverityError
			}
			if pr.Severity == contract.SeverityError {
				findings = append(findings, pr)
			} else {
				others = append(others, pr)
			}
		}
		return Result[RuleTestOut]{}, checkFailed(out, findings, others)
	}
	return Result[RuleTestOut]{Data: out, Problems: probs, Next: []string{"domainforge rule report"}}, nil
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
			return "", nil, nil, usage(CodeBadValue, el.label()+" is a rule in prose only: it has no expression to test", "domainforge rule edit "+el.rule.ID+" --expression '…'")
		}
		src, vars = el.rule.Expression, model.RuleVars(r, el.ctx, el.obj)
	case el.kind == KindTransition:
		src, vars = el.tr.Guard, model.GuardVars(r, el.ctx, el.obj, el.tr)
	default: // a field's constraints
		e, issues := model.FieldCheck(p, sc, el.ctx, el.obj, el.fld)
		return model.ConstraintExpression(el.fld), e, issues, nil
	}
	e, issues := sc.Compile(vars, src)
	return src, e, issues, nil
}

// ruleTestResults evaluates a payload, or a rule's cases.
func ruleTestResults(ctx context.Context, el element, in RuleTestIn, e *model.Check, payload map[string]any) ([]model.TestResult, error) {
	switch {
	case in.Payload != "":
		res := model.Evaluate(ctx, e, model.ObjectVars(payload))
		if in.Expect != "" {
			res.Expect, res.OK = in.Expect, res.Result == in.Expect
		}
		return []model.TestResult{res}, nil
	case el.kind == KindRule && len(el.rule.Tests) > 0:
		var out []model.TestResult
		for _, t := range el.rule.Tests {
			out = append(out, model.RunTest(ctx, e, t))
		}
		return out, nil
	}
	return nil, usage(CodeBadValue, el.label()+" has no test cases; give a payload to evaluate it on",
		"domainforge rule test "+quote(in.Rule)+" --payload '{…}'")
}

// findCase finds a rule's case: one named ref exactly; else one named ref
// trimmed; else one whose name, trimmed, is ref trimmed; only when no
// name matches either way, the case at ref's number (1-based, all digits).
// So a name with space around it (written by hand: the commands trim) is
// the case named, never its sibling, and a name that is a number (refused
// since, but possible in a file written by hand) is matched first, as a
// name (the TUI's failureIndex rule for flow failures).
func findCase(el element, ref string) (int, error) {
	if i := caseIndex(el.rule.Tests, ref); i >= 0 {
		return i, nil
	}
	return 0, notFound(fmt.Sprintf("case %s of %s", quote(ref), el.label()), "domainforge rule show "+el.rule.ID)
}

// caseIndex is findCase's lookup: the case ref names, or -1.
func caseIndex(ts []*model.RuleTest, ref string) int {
	if i := slices.IndexFunc(ts, func(t *model.RuleTest) bool { return t.Name != "" && t.Name == ref }); i >= 0 {
		return i
	}
	t := strings.TrimSpace(ref)
	if t == "" {
		return -1
	}
	if i := slices.IndexFunc(ts, func(c *model.RuleTest) bool { return c.Name == t }); i >= 0 {
		return i
	}
	if i := slices.IndexFunc(ts, func(c *model.RuleTest) bool { return c.Name != "" && strings.TrimSpace(c.Name) == t }); i >= 0 {
		return i
	}
	if n, err := strconv.Atoi(t); err == nil && model.CaseNameIsNumber(t) && n >= 1 && n <= len(ts) {
		return n - 1
	}
	return -1
}

// caseNamed is the case other than skip whose name is name, or whose name
// with the white space around it trimmed is (a name that findCase would
// confuse with it); -1 when none. name is trimmed already (caseName).
func caseNamed(ts []*model.RuleTest, name string, skip int) int {
	if name == "" {
		return -1
	}
	for i, t := range ts {
		if i != skip && t.Name != "" && (t.Name == name || strings.TrimSpace(t.Name) == name) {
			return i
		}
	}
	return -1
}

// RuleCaseRmIn removes a case.
type RuleCaseRmIn struct {
	Rule   string `json:"rule" arg:"rule" jsonschema:"the rule: R-001"`
	Case   string `json:"case" arg:"case" jsonschema:"the case: its name, or its number (1 is the first)"`
	Yes    bool   `json:"yes,omitempty" flag:"yes" short:"y" jsonschema:"confirm the removal"`
	DryRun bool   `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing (needs no yes)"`
}

// RuleCaseRm removes one test case from a rule.
func RuleCaseRm() Op[RuleCaseRmIn, EditOut] {
	return Op[RuleCaseRmIn, EditOut]{
		Meta: Meta{Name: "rule.case.rm", Path: []string{"rule", "case", "rm"}, Destructive: true, Summary: "Remove a test case from a rule"},
		Run: func(ctx context.Context, d Deps, in RuleCaseRmIn) (Result[EditOut], error) {
			var el element
			label := ""
			opts := editOpts{dryRun: in.DryRun, destructive: true, yes: in.Yes,
				what:    func() string { return "removing " + label },
				confirm: func() string { return "domainforge rule case rm " + quote(in.Rule) + " " + quote(in.Case) + " --yes" }}
			e, err := edit(ctx, d, opts, func(p *model.Project) error {
				var err error
				if el, err = findRule(p, in.Rule); err != nil {
					return err
				}
				i, err := findCase(el, in.Case)
				if err != nil {
					return err
				}
				label = fmt.Sprintf("case %d of %s", i+1, el.label())
				el.rule.Tests = slices.Delete(el.rule.Tests, i, i+1)
				return nil
			})
			if err != nil {
				return Result[EditOut]{}, err
			}
			return e.result(in.DryRun, ActionUpdated, el.ref(e.p), nil, []string{"domainforge rule show " + el.rule.ID}), nil
		},
	}
}

// RuleCaseEditIn changes a case.
type RuleCaseEditIn struct {
	Rule    string  `json:"rule" arg:"rule" jsonschema:"the rule: R-001"`
	Case    string  `json:"case" arg:"case" jsonschema:"the case: its name, or its number (1 is the first)"`
	Payload *string `json:"payload,omitempty" flag:"payload" jsonschema:"its new sample payload, as JSON or YAML"`
	Expect  *string `json:"expect,omitempty" flag:"expect" jsonschema:"pass or fail"`
	Name    *string `json:"name,omitempty" flag:"name" jsonschema:"its new name (not a number); empty clears"`
	DryRun  bool    `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing"`
}

// RuleCaseEdit changes one test case of a rule.
func RuleCaseEdit() Op[RuleCaseEditIn, EditOut] {
	return Op[RuleCaseEditIn, EditOut]{
		Meta: Meta{Name: "rule.case.edit", Path: []string{"rule", "case", "edit"}, Summary: "Change a rule's test case: its payload, expectation or name"},
		Run: func(ctx context.Context, d Deps, in RuleCaseEditIn) (Result[EditOut], error) {
			if in.Payload == nil && in.Expect == nil && in.Name == nil {
				return Result[EditOut]{}, usage(CodeNothingToChange, "give at least one of payload, expect, name", "")
			}
			if in.Expect != nil && !slices.Contains(model.RuleExpectations(), *in.Expect) {
				return Result[EditOut]{}, usage(CodeBadValue, "a case expects pass or fail", "")
			}
			var payload map[string]any
			if in.Payload != nil {
				var err error
				if payload, err = payloadMap(*in.Payload, "payload"); err != nil {
					return Result[EditOut]{}, err
				}
			}
			if in.Name != nil {
				name, err := caseName(in.Rule, *in.Name)
				if err != nil {
					return Result[EditOut]{}, err
				}
				in.Name = &name
			}
			var el element
			e, err := edit(ctx, d, editOpts{dryRun: in.DryRun}, func(p *model.Project) error {
				var err error
				if el, err = findRule(p, in.Rule); err != nil {
					return err
				}
				return editCase(el, in, payload)
			})
			if err != nil {
				return Result[EditOut]{}, err
			}
			return e.result(in.DryRun, ActionUpdated, el.ref(e.p), nil, []string{"domainforge rule test " + el.rule.ID}), nil
		},
	}
}

// editCase changes the case in names: a name another case of the rule has
// (or has once trimmed) is refused, as rule case add refuses it.
func editCase(el element, in RuleCaseEditIn, payload map[string]any) error {
	i, err := findCase(el, in.Case)
	if err != nil {
		return err
	}
	if in.Name != nil {
		if j := caseNamed(el.rule.Tests, *in.Name, i); j >= 0 {
			return exists(fmt.Sprintf("a case named %s in %s (case %d)", quote(*in.Name), el.label(), j+1), "give it another name, or remove that case first: domainforge rule show "+el.rule.ID)
		}
	}
	t := el.rule.Tests[i]
	if in.Payload != nil {
		t.Payload = payloadOrEmpty(payload)
	}
	if in.Expect != nil {
		t.Expect = *in.Expect
	}
	setPtr(&t.Name, in.Name)
	return nil
}

// RuleLinkIn names a rule and a requirement.
type RuleLinkIn struct {
	Rule   string `json:"rule" arg:"rule" jsonschema:"the rule: R-001"`
	ID     string `json:"id" arg:"id" jsonschema:"the requirement it satisfies: REQ-001"`
	DryRun bool   `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing"`
}

// RuleLink links a rule to a requirement it satisfies (the rule's
// requirements:). Linking twice changes nothing. Unlike rule edit
// --requirement, it adds one link and leaves the others as they are.
func RuleLink() Op[RuleLinkIn, EditOut] {
	return Op[RuleLinkIn, EditOut]{
		Meta: Meta{Name: "rule.link", Path: []string{"rule", "link"}, Summary: "Link a rule to a requirement it satisfies"},
		Run: func(ctx context.Context, d Deps, in RuleLinkIn) (Result[EditOut], error) {
			return ruleLink(ctx, d, in, true)
		},
	}
}

// RuleUnlink removes a rule's link to a requirement.
func RuleUnlink() Op[RuleLinkIn, EditOut] {
	return Op[RuleLinkIn, EditOut]{
		Meta: Meta{Name: "rule.unlink", Path: []string{"rule", "unlink"}, Summary: "Remove a rule's link to a requirement"},
		Run: func(ctx context.Context, d Deps, in RuleLinkIn) (Result[EditOut], error) {
			return ruleLink(ctx, d, in, false)
		},
	}
}

func ruleLink(ctx context.Context, d Deps, in RuleLinkIn, link bool) (Result[EditOut], error) {
	var el element
	var req ElementRef
	e, err := edit(ctx, d, editOpts{dryRun: in.DryRun}, func(p *model.Project) error {
		var err error
		if el, err = findRule(p, in.Rule); err != nil {
			return err
		}
		typed := strings.TrimSpace(in.ID)
		raw := strings.ToUpper(typed)
		written := func(id string) bool { return id == raw || id == typed }
		if !link && slices.ContainsFunc(el.rule.Requirements, written) {
			// A link is removed as it is written, without resolving it: it
			// may name a requirement that is gone (a dangling link).
			el.rule.Requirements = slices.DeleteFunc(el.rule.Requirements, written)
			req = ElementRef{Kind: KindRequirement, Label: "requirement " + raw, Paths: []string{model.RequirementsWhere(p)}}
			for _, q := range p.Requirements {
				if q.ID == raw {
					req = reqEl(q).ref(p)
				}
			}
			return nil
		}
		q, err := findRequirement(p, in.ID)
		if err != nil {
			return err
		}
		req = reqEl(q).ref(p)
		has := slices.Contains(el.rule.Requirements, q.ID)
		switch {
		case link && !has:
			el.rule.Requirements = append(el.rule.Requirements, q.ID)
		case !link && has:
			el.rule.Requirements = slices.DeleteFunc(el.rule.Requirements, func(id string) bool { return id == q.ID })
		case !link:
			return notFound("a link from "+el.label()+" to "+q.ID, "domainforge rule show "+el.rule.ID)
		}
		return nil
	})
	if err != nil {
		return Result[EditOut]{}, err
	}
	rel := RelUnlinked
	if link {
		rel = RelLinked
	}
	return e.result(in.DryRun, ActionUpdated, el.ref(e.p), relate(rel, req), []string{"domainforge rule show " + el.rule.ID}), nil
}
