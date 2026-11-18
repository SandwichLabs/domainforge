package core

import (
	"context"
	"fmt"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// MaxCheckExpr caps the expression rule check type-checks: a guard or a
// rule is a line of CEL, not a document.
const MaxCheckExpr = 4 << 10

// RuleCheckIn is an expression to type-check against an object's scope.
type RuleCheckIn struct {
	Object string `json:"object" flag:"object" jsonschema:"the object whose fields the expression reads (and self): Context.Object"`
	Expr   string `json:"expr" flag:"expr" jsonschema:"the CEL expression to type-check as a condition: total.amount > 0"`
	Event  string `json:"event,omitempty" flag:"event" jsonschema:"for a guard: the event whose payload it reads as event, an event object of the object's context or Context.Event (an unknown one reads as dyn, as validate has it)"`
}

// ExprIssueView is one reason an expression does not type-check.
type ExprIssueView struct {
	Message string `json:"message" jsonschema:"what is wrong"`
	Line    int    `json:"line" jsonschema:"1-based line within the expression"`
	Column  int    `json:"column" jsonschema:"1-based column within the line"`
}

// RuleCheckOut is what rule check found.
type RuleCheckOut struct {
	Object     string          `json:"object" jsonschema:"the object whose scope it was checked in"`
	Event      string          `json:"event" jsonschema:"the event read as event, if any"`
	Expression string          `json:"expression" jsonschema:"the expression checked"`
	Valid      bool            `json:"valid" jsonschema:"it parses and type-checks as a boolean condition"`
	Issues     []ExprIssueView `json:"issues" jsonschema:"why it does not, with positions; empty when valid"`
	Reads      []string        `json:"reads" jsonschema:"when valid: the variables it reads (a field read through self counts as the field)"`
}

// RuleCheck type-checks one expression in an object's scope, as validate
// checks a rule (or, with an event, a guard). It is read-only and reports
// the issues as data (exit 0): an editor checks as the user types.
func RuleCheck() Op[RuleCheckIn, RuleCheckOut] {
	return Op[RuleCheckIn, RuleCheckOut]{
		Meta: Meta{Name: "rule.check", Path: []string{"rule", "check"}, ReadOnly: true,
			Summary: "Type-check a CEL expression against an object's fields (and an event's payload, for a guard) without saving it"},
		Run: func(_ context.Context, d Deps, in RuleCheckIn) (Result[RuleCheckOut], error) {
			src := strings.TrimSpace(in.Expr)
			if len(in.Expr) > MaxCheckExpr {
				return Result[RuleCheckOut]{}, usage(model.CodeTooLarge,
					fmt.Sprintf("an expression to check is at most %d bytes; this one has %d", MaxCheckExpr, len(in.Expr)), "")
			}
			if src == "" {
				return Result[RuleCheckOut]{}, usage(CodeBadValue, "give the expression to check", "domainforge rule check --object "+quote(in.Object)+" --expr '…'")
			}
			p, _, err := loadProject(d)
			if err != nil {
				return Result[RuleCheckOut]{}, err
			}
			c, o, err := findObject(p, in.Object)
			if err != nil {
				return Result[RuleCheckOut]{}, err
			}
			sc, err := newScope(d, p)
			if err != nil {
				return Result[RuleCheckOut]{}, err
			}
			r := model.Resolve(p)
			ev := strings.TrimSpace(in.Event)
			vars := model.RuleVars(r, c, o)
			if ev != "" {
				vars = model.GuardVars(r, c, o, &model.Transition{Event: model.CanonicalEvent(c, ev)})
			}
			out := RuleCheckOut{Object: objRef(c, o), Event: ev, Expression: src, Issues: []ExprIssueView{}, Reads: []string{}}
			check, issues := sc.Compile(vars, src)
			probs := []contract.Problem{}
			for _, is := range issues {
				out.Issues = append(out.Issues, ExprIssueView{Message: is.Message, Line: is.Line, Column: is.Column})
				probs = append(probs, contract.Problem{Code: model.CodeRuleTypeError, Severity: contract.SeverityError,
					Message: fmt.Sprintf("%s (line %d, column %d)", is.Message, is.Line, is.Column), Location: out.Object})
			}
			if check != nil {
				out.Valid = true
				out.Reads = append(out.Reads, check.Fields()...)
			}
			return Result[RuleCheckOut]{Data: out, Problems: probs, Next: []string{}}, nil
		},
	}
}
