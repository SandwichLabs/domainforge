package core

import (
	"context"
	"fmt"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/expr"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// MaxCheckExpr caps the expression rule typecheck type-checks, and a guard
// machine transition add and edit take: a guard is a line of CEL, not a
// document. It is refused before anything is loaded. It is expr.MaxSize,
// counted in bytes here (len) where expr counts code points: an
// expression within it in bytes is within expr's limit too, so expr never
// refuses for size what this check let through.
const MaxCheckExpr = expr.MaxSize

// exprTooLarge refuses an expression over MaxCheckExpr (model.too_large,
// exit 2); what names it.
func exprTooLarge(what, expr string) error {
	if len(expr) <= MaxCheckExpr {
		return nil
	}
	return usage(model.CodeTooLarge, fmt.Sprintf("%s is at most %d bytes; this one has %d", what, MaxCheckExpr, len(expr)), "")
}

// RuleCheckIn is an expression to type-check against an object's scope.
type RuleCheckIn struct {
	Object     string `json:"object" flag:"object" jsonschema:"the object whose fields the expression reads (and self): Context.Object"`
	Expression string `json:"expression,omitempty" flag:"expression" jsonschema:"the CEL expression to type-check as a condition: total.amount > 0 (needed)"`
	Event      string `json:"event,omitempty" flag:"event" jsonschema:"for a guard: the event whose payload it reads as event, an event object of the object's context or Context.Event (an unknown one reads as dyn, as validate has it)"`
	Field      string `json:"field,omitempty" flag:"field" jsonschema:"for an effect: the field of the object it sets; the expression is checked as a value that field can take (with event, as the transition's effect)"`
	Check      bool   `json:"check,omitempty" flag:"check" jsonschema:"a gate: fail (exit 1, the issues as problems) unless the expression type-checks"`
	NewEvent   bool   `json:"new_event,omitempty" flag:"new-event" jsonschema:"for a guard of a transition not added yet: an event that names nothing is read as the event object machine transition add would create, with no fields (so its fields do not type-check, as validate will say after the add)"`
}

// ExprIssueView is one reason an expression does not type-check.
type ExprIssueView struct {
	Message string `json:"message" jsonschema:"what is wrong"`
	Line    int    `json:"line" jsonschema:"1-based line within the expression"`
	Column  int    `json:"column" jsonschema:"1-based column within the line"`
}

// RuleCheckOut is what rule typecheck found.
type RuleCheckOut struct {
	Object     string          `json:"object" jsonschema:"the object whose scope it was checked in"`
	Event      string          `json:"event" jsonschema:"the event read as event, if any"`
	Field      string          `json:"field" jsonschema:"for an effect: the field it sets"`
	Expression string          `json:"expression" jsonschema:"the expression checked"`
	Valid      bool            `json:"valid" jsonschema:"it parses and type-checks as a boolean condition (with field: as a value the field can take)"`
	Issues     []ExprIssueView `json:"issues" jsonschema:"why it does not, with positions; empty when valid"`
	Reads      []string        `json:"reads" jsonschema:"when valid: the variables it reads (a field read through self counts as the field)"`
}

// checkEffect checks src as an effect on field (none: a condition, whose
// code it returns), with the problem code for its issues.
func checkEffect(sc *model.Scope, r *model.Resolution, c *model.Context, o *model.Object, ev, field, src string) (string, []model.ExprIssue, []string) {
	if field == "" {
		return model.CodeRuleTypeError, nil, nil
	}
	if tc, msg := model.EffectTarget(o, field); tc != "" {
		return tc, []model.ExprIssue{{Message: msg}}, nil
	}
	t := &model.Transition{Event: model.CanonicalEvent(c, ev)}
	eff, iss := model.CompileEffect(sc, r, c, o, t, model.FieldNamed(o, field), src)
	if eff == nil {
		return model.CodeEffectType, iss, nil
	}
	return model.CodeEffectType, nil, eff.Fields()
}

// ruleCheckExpr is the expression rule typecheck checks, trimmed.
func ruleCheckExpr(in RuleCheckIn) (string, error) {
	expr := in.Expression
	if err := exprTooLarge("an expression to check", expr); err != nil {
		return "", err
	}
	src := strings.TrimSpace(expr)
	if src == "" {
		// The hint runs as given: the object named, else the example's.
		obj := strings.TrimSpace(in.Object)
		if obj == "" {
			obj = "Ordering.Order"
		}
		return "", usage(model.CodeBadValue, "give the expression to check", "domainforge rule typecheck --object "+quote(obj)+" --expression 'true'")
	}
	return src, nil
}

// RuleTypecheck type-checks one expression in an object's scope, as
// validate checks a rule (or, with an event, a guard). It is read-only and
// reports the issues as data (exit 0) unless check: an editor checks as
// the user types.
func RuleTypecheck() Op[RuleCheckIn, RuleCheckOut] {
	return Op[RuleCheckIn, RuleCheckOut]{
		Meta: Meta{Name: "rule.typecheck", Path: []string{"rule", "typecheck"}, ReadOnly: true,
			Summary: "Type-check a CEL expression against an object's fields (and an event's payload, for a guard) without saving it"},
		Run: runRuleTypecheck,
	}
}

func runRuleTypecheck(_ context.Context, d Deps, in RuleCheckIn) (Result[RuleCheckOut], error) {
	src, err := ruleCheckExpr(in)
	if err != nil {
		return Result[RuleCheckOut]{}, err
	}
	p, _, err := loadProject(d)
	if err != nil {
		return Result[RuleCheckOut]{}, err
	}
	c, o, err := findObject(p, in.Object)
	if err != nil {
		return Result[RuleCheckOut]{}, err
	}
	ev := strings.TrimSpace(in.Event)
	if in.NewEvent && ev != "" {
		// What the add will do: the event, created with no fields
		// (in memory only; nothing is written).
		// An event name the add would refuse is refused here too,
		// with core's message (eventRef: the one rule).
		if _, _, err := eventRef(p, c, o, ev, true); err != nil {
			return Result[RuleCheckOut]{}, err
		}
	}
	sc, err := newScope(d, p)
	if err != nil {
		return Result[RuleCheckOut]{}, err
	}
	r := model.Resolve(p)
	vars := model.RuleVars(r, c, o)
	if ev != "" {
		vars = model.GuardVars(r, c, o, &model.Transition{Event: model.CanonicalEvent(c, ev)})
	}
	field := strings.TrimSpace(in.Field)
	out := RuleCheckOut{Object: objRef(c, o), Event: ev, Field: field, Expression: src, Issues: []ExprIssueView{}, Reads: []string{}}
	code, issues, reads := checkEffect(sc, r, c, o, ev, field, src)
	if field == "" {
		check, iss := sc.Compile(vars, src)
		if issues = iss; check != nil {
			reads = check.Fields()
		}
	}
	probs := []contract.Problem{}
	for _, is := range issues {
		out.Issues = append(out.Issues, ExprIssueView{Message: is.Message, Line: is.Line, Column: is.Column})
		msg := is.Message
		if is.Line > 0 {
			msg = fmt.Sprintf("%s (line %d, column %d)", is.Message, is.Line, is.Column)
		}
		probs = append(probs, contract.Problem{Code: code, Severity: contract.SeverityError, Message: msg, Location: out.Object})
	}
	if len(issues) == 0 {
		out.Valid = true
		out.Reads = append(out.Reads, reads...)
	}
	if in.Check && !out.Valid {
		return Result[RuleCheckOut]{}, checkFailed(out, probs, nil)
	}
	return Result[RuleCheckOut]{Data: out, Problems: probs, Next: []string{}}, nil
}
