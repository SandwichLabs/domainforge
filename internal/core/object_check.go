package core

// object check: whether a state is a valid instance of an object, and its
// rules on it (docs/project-behaviour.md, Checking an instance).

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// ObjectCheckIn is a state to check.
type ObjectCheckIn struct {
	Object  string `json:"object" arg:"object" jsonschema:"the object: Context.Object"`
	Payload string `json:"payload" flag:"payload" payload:"value" jsonschema:"the state to check, as JSON or YAML: the object's fields ({} for none)"`
	Report  bool   `json:"report,omitempty" flag:"report" jsonschema:"report what it finds as data at exit 0 instead of failing (exit 1, object.bad_field per field issue, object.rule_failed per failing error-severity rule) unless ok"`
}

// Codes of object check --check's findings.
const (
	CodeObjectBadField   = "object.bad_field"   // a field issue (error, the gate)
	CodeObjectRuleFailed = "object.rule_failed" // an error-severity rule that fails or errs (error, the gate)
)

// ObjectCheckOut is what object check found.
type ObjectCheckOut struct {
	Object    string                `json:"object" jsonschema:"the object checked: Context.Object"`
	OK        bool                  `json:"ok" jsonschema:"true when no field has an issue and no rule of severity error fails or errs"`
	Fields    []model.InstanceIssue `json:"fields" jsonschema:"each issue with the state's fields, in field order: required, null, type, scale, enum, min, max, min_length, max_length, pattern, format, constraint or constraint_error"`
	Truncated bool                  `json:"truncated,omitempty" jsonschema:"more than 1000 issues: the rest are left out"`
	Rules     []model.InstanceRule  `json:"rules" jsonschema:"each of the object's rules on the state, in order, as machine simulate's baseline evaluates them"`
}

// ObjectCheck checks a state against an object's fields and rules.
func ObjectCheck() Op[ObjectCheckIn, ObjectCheckOut] {
	return Op[ObjectCheckIn, ObjectCheckOut]{
		Meta: Meta{Name: "object.check", Path: []string{"object", "check"}, ReadOnly: true,
			Summary: "Check a state against an object: required fields, types, enums, constraints and its rules; a gate unless {{report}}"},
		Run: runObjectCheck,
	}
}

func runObjectCheck(ctx context.Context, d Deps, in ObjectCheckIn) (Result[ObjectCheckOut], error) {
	if strings.TrimSpace(in.Payload) == "" {
		return Result[ObjectCheckOut]{}, usage(model.CodeBadValue, "give the state to check as payload ({} for an empty one)",
			"domainforge object check "+quote(in.Object)+" --payload '{…}'")
	}
	payload, err := payloadMap(in.Payload, "payload")
	if err != nil {
		return Result[ObjectCheckOut]{}, err
	}
	if payload == nil {
		// null (or ~) is no state: machine simulate reads it as none, a
		// check refuses it ({} is the empty state).
		return Result[ObjectCheckOut]{}, usage(model.CodePayload, "payload must be a mapping of field names to values, like {\"total\": 1}; null is no state ({} is an empty one)", "")
	}
	p, _, err := loadProject(d)
	if err != nil {
		return Result[ObjectCheckOut]{}, err
	}
	c, o, err := findObject(p, in.Object)
	if err != nil {
		return Result[ObjectCheckOut]{}, err
	}
	sc, err := newScope(d, p)
	if err != nil {
		return Result[ObjectCheckOut]{}, err
	}
	fields, err := model.CheckInstance(ctx, p, sc, o, payload)
	if err != nil {
		return Result[ObjectCheckOut]{}, checkErr(ctx, err)
	}
	rules, err := model.InstanceRules(ctx, p, sc, c, o, payload, fields.Unconverted)
	if err != nil {
		return Result[ObjectCheckOut]{}, checkErr(ctx, err)
	}
	out := ObjectCheckOut{Object: objRef(c, o), Fields: fields.Issues, Truncated: fields.Truncated, Rules: rules}
	out.OK = len(out.Fields) == 0
	for _, r := range rules {
		if r.Severity == "error" && (r.Result == model.ResultFail || r.Result == model.ResultError) {
			out.OK = false
		}
	}
	probs := unknownKeyWarnings(sc, model.ExprType{Kind: model.ExprObject, Object: c.Name + "." + o.Name}, payload, "payload")
	findings := objectFindings(p, c, o, out)
	if !in.Report && !out.OK {
		return Result[ObjectCheckOut]{}, checkFailed(out, findings, probs)
	}
	// A report's problems are its findings, errors included, then the
	// warnings (docs/contract.md, Checks).
	return Result[ObjectCheckOut]{Data: out, Problems: append(findings, probs...), Next: []string{"domainforge object show " + quote(objRef(c, o))}}, nil
}

func checkErr(ctx context.Context, err error) error {
	var limit *model.LimitError
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.As(err, &limit):
		return usage(model.CodeTooLarge, limit.Msg, "")
	}
	return contract.Fail(contract.ExitUsage, model.CodeBadValue, err.Error(), "")
}

// objectFindings are object check's findings: one error per field
// issue (at the top-level field its path starts in), one for a truncated
// list, then one per error-severity rule that fails or errs.
func objectFindings(p *model.Project, c *model.Context, o *model.Object, out ObjectCheckOut) []contract.Problem {
	at := contract.Problem{Severity: contract.SeverityError, Location: model.ObjectLocation(c, o), URI: model.ObjectURI(p, c, o)}
	var probs []contract.Problem
	for _, is := range out.Fields {
		pr := at
		pr.Code, pr.Message = CodeObjectBadField, is.Message
		if !strings.HasPrefix(is.Message, is.Path) {
			pr.Message = is.Path + ": " + is.Message // the message names the payload path
		}
		top := is.Path
		if i := strings.IndexAny(top, ".["); i >= 0 {
			top = top[:i]
		}
		for _, f := range o.Fields {
			if f.Name == top {
				pr.Field, pr.Location, pr.URI = f.Name, model.FieldLocation(c, o, f), model.FieldURI(p, c, o, f)
				break
			}
		}
		probs = append(probs, pr)
	}
	if out.Truncated {
		pr := at
		pr.Code, pr.Message = CodeObjectBadField, fmt.Sprintf("more than %d issues: the rest are left out", model.MaxInstanceIssues)
		probs = append(probs, pr)
	}
	for _, r := range out.Rules {
		if r.Severity != "error" || (r.Result != model.ResultFail && r.Result != model.ResultError) {
			continue
		}
		pr := at
		pr.Code, pr.Message = CodeObjectRuleFailed, "rule "+r.ID+" fails on the state"
		if r.Result == model.ResultError {
			pr.Message = "rule " + r.ID + " cannot be evaluated on the state: " + r.Error
		}
		for _, rule := range o.Rules {
			if rule.ID == r.ID {
				pr.Location, pr.URI = model.RuleLocation(c, o, rule), model.RuleURI(p, c, o, rule)
				break
			}
		}
		probs = append(probs, pr)
	}
	return probs
}
