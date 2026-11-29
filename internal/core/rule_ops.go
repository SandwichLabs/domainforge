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

// Rules (docs/project-behaviour.md, Rules): an object's rules (R-nnn, with a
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
	Requirement []string `json:"requirement,omitempty" flag:"requirement" jsonschema:"a requirement it implements, REQ-nnn"`
	ID          string   `json:"id,omitempty" flag:"id" jsonschema:"its ID, R-nnn (default: the next free one)"`
	IfNotExists bool     `json:"if_not_exists,omitempty" flag:"if-not-exists" jsonschema:"succeed without changes when the object already has a rule with this expression (or, without one, this message)"`
	DryRun      bool     `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing"`
}

// RuleAdd adds a rule to an object.
func RuleAdd() Op[RuleAddIn, EditOut] {
	return Op[RuleAddIn, EditOut]{
		Meta: Meta{Name: "rule.add", Examples: []Example{{Args: `rule add Ordering.Order --expression 'size(lines) <= 50' --message 'At most 50 lines.'`, Comment: "a rule in CEL over the object's fields"}}, Path: []string{"rule", "add"}, Summary: "Add a rule to an object: a CEL expression every valid instance satisfies, or prose; it takes the next R-nnn ID"},
		Run: func(ctx context.Context, d Deps, in RuleAddIn) (Result[EditOut], error) {
			expr, msg := strings.TrimSpace(in.Expression), strings.TrimSpace(in.Message)
			if expr == "" && msg == "" {
				return Result[EditOut]{}, usage(model.CodeBadValue, "a rule needs an expression, a message, or both", "domainforge rule add "+quote(in.Object)+" --expression '…' --message '…'")
			}
			if err := oneOf("severity", in.Severity, model.RuleSeverities()); err != nil {
				return Result[EditOut]{}, err
			}
			id := strings.ToUpper(strings.TrimSpace(in.ID))
			if id != "" && !model.IsRuleID(id) {
				return Result[EditOut]{}, usage(model.CodeBadValue, fmt.Sprintf("rule ID %q must have the form R-001", in.ID), "")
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
					out.Cases = append(out.Cases, RuleTestView{Name: t.Name, Expect: t.Expect, Payload: model.PayloadOrEmpty(t.Payload)})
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

// RuleEditIn changes a rule.
type RuleEditIn struct {
	Rule        string    `json:"rule" arg:"rule" jsonschema:"the rule: R-001"`
	Expression  *string   `json:"expression,omitempty" flag:"expression" jsonschema:"its CEL expression; empty makes it a rule in prose only"`
	Message     *string   `json:"message,omitempty" flag:"message" jsonschema:"what it says; empty clears"`
	Severity    *string   `json:"severity,omitempty" flag:"severity" jsonschema:"error, warning or info; empty means error"`
	Requirement *[]string `json:"requirement,omitempty" flag:"requirement" jsonschema:"the requirements it implements (replaces the list; empty clears)"`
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
	Payload     string   `json:"payload,omitempty" flag:"payload" payload:"value" jsonschema:"the sample: the object's fields as JSON or YAML, e.g. {\"quantity\": 0}; omitted, {} (no fields)"`
	Expect      string   `json:"expect,omitempty" flag:"expect" jsonschema:"what the rule should make of it: pass or fail (needed unless {{case}} gives the cases)"`
	Name        string   `json:"name,omitempty" flag:"name" jsonschema:"a name for the case: total matches the lines (not a number: numbers name cases by position)"`
	Case        []string `json:"case,omitempty" flag:"case" payload:"value" jsonschema:"several cases at once, all or none: each a JSON object {\"name\": …, \"expect\": \"pass\", \"payload\": {…}} (repeat the flag; instead of payload, expect and name)"`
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
			return nil, usage(model.CodeBadValue, "a case expects pass or fail", hint)
		}
		payload, err := payloadMap(in.Payload, "payload")
		if err != nil {
			return nil, err
		}
		name, err := caseName(in.Rule, in.Name)
		if err != nil {
			return nil, err
		}
		return []*model.RuleTest{{Name: name, Expect: in.Expect, Payload: model.PayloadOrEmpty(payload)}}, nil
	}
	if in.Payload != "" || in.Expect != "" || in.Name != "" {
		return nil, usage(model.CodeBadValue, "case gives whole cases: leave out payload, expect and name", "")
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
			return nil, usage(model.CodeBadValue, what+" is not a JSON object with name, expect and payload: "+err.Error(), "")
		}
		if !slices.Contains(model.RuleExpectations(), c.Expect) {
			return nil, usage(model.CodeBadValue, what+": a case expects pass or fail", hint)
		}
		var payload map[string]any
		if c.Payload != nil {
			b, err := json.Marshal(c.Payload)
			if err != nil {
				return nil, usage(model.CodeBadValue, what+": "+err.Error(), "")
			}
			if payload, err = payloadMap(string(b), what+"'s payload"); err != nil {
				return nil, err
			}
		}
		name, err := caseName(in.Rule, c.Name)
		if err != nil {
			return nil, err
		}
		out = append(out, &model.RuleTest{Name: name, Expect: c.Expect, Payload: model.PayloadOrEmpty(payload)})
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

// findCase finds a rule's case: one named ref exactly; else one named ref
// trimmed; else one whose name, trimmed, is ref trimmed; only when no
// name matches either way, the case at ref's number (1-based, all digits).
// So a name with space around it (written by hand: the commands trim) is
// the case named, never its sibling, and a name that is a number (refused
// since, but possible in a file written by hand) is matched first, as a
// name (failureMatches's rule for flow failures).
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
	Yes    bool   `json:"yes,omitempty" flag:"yes" jsonschema:"confirm the removal"`
	DryRun bool   `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing (needs no {{yes}})"`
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
	Payload *string `json:"payload,omitempty" flag:"payload" payload:"value" jsonschema:"its new sample payload, as JSON or YAML"`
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
				return Result[EditOut]{}, usage(model.CodeBadValue, "a case expects pass or fail", "")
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
		t.Payload = model.PayloadOrEmpty(payload)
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
