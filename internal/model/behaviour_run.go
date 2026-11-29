package model

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// Rule kinds (docs/project-behaviour.md, Rules).
const (
	RuleKindField      = "field"       // a field constraint, or an expression that reads one field
	RuleKindCrossField = "cross_field" // an expression over several fields: endDate > startDate
	RuleKindInvariant  = "invariant"   // an expression that reaches into lists or embedded objects
	RuleKindGuard      = "guard"       // a transition's guard
)

// RuleKinds lists the rule kinds.
func RuleKinds() []string {
	return []string{RuleKindField, RuleKindCrossField, RuleKindInvariant, RuleKindGuard}
}

// Enforcement says how generated artefacts can enforce a rule.
const (
	// EnforceNative: JSON Schema and OpenAPI express it (minimum, maximum,
	// minLength, maxLength, minItems, maxItems, pattern, format).
	EnforceNative = "native"
	// EnforceExtension: it has a CEL expression with no JSON Schema
	// equivalent; generators emit it as an x-domainforge extension, which
	// only aware tools honour.
	EnforceExtension = "extension"
	// EnforceDocs: it has no expression; it is documentation only, and code
	// must implement it.
	EnforceDocs = "docs"
)

// ObjectRuleEnforcement is how far generated artefacts enforce an
// object's rule with this expression: an x- extension when it has one,
// documentation only when it has none. (Only field constraints are
// native.)
func ObjectRuleEnforcement(expression string) string {
	if expression == "" {
		return EnforceDocs
	}
	return EnforceExtension
}

// Enforcements lists the enforcement classes.
func Enforcements() []string { return []string{EnforceNative, EnforceExtension, EnforceDocs} }

// RuleInfo is any rule, as rule list and rule show report it: a rule of an
// object, a field's constraints, or a transition's guard.
type RuleInfo struct {
	ID           string   `json:"id" jsonschema:"the rule's ID: R-001 for an object's rule, the field (Ordering.OrderLine.quantity) for a field's constraints, the transition (Ordering.Order#lifecycle/Placed:PaymentReceived:Paid) for a guard"`
	Kind         string   `json:"kind" jsonschema:"field, cross_field, invariant or guard"`
	Enforcement  string   `json:"enforcement" jsonschema:"native (JSON Schema expresses it), extension (an x-domainforge CEL extension only aware tools honour) or docs (documentation only; code must implement it)"`
	Target       string   `json:"target" jsonschema:"what it constrains: object Ordering.Order, field Ordering.OrderLine.quantity, transition Ordering.Order#lifecycle/…"`
	Severity     string   `json:"severity" jsonschema:"error, warning or info"`
	Expression   string   `json:"expression" jsonschema:"its CEL expression (for a field, the constraints as CEL; empty for a prose rule)"`
	Message      string   `json:"message" jsonschema:"what it says, as people read it"`
	Requirements []string `json:"requirements" jsonschema:"requirements it links"`
	Tests        int      `json:"tests" jsonschema:"how many sample payloads it has"`
	URI          string   `json:"uri" jsonschema:"the meta URI of the rule, field or transition"`
	File         string   `json:"file" jsonschema:"the file that holds it"`
}

// ConstraintPart is one of a field's constraints as CEL: its kind (min,
// max, min_length, max_length or pattern) and its expression.
type ConstraintPart struct {
	Kind string
	Expr string
}

// The constraint kinds, in the order ConstraintParts lists them.
const (
	ConstraintMin       = "min"
	ConstraintMax       = "max"
	ConstraintMinLength = "min_length"
	ConstraintMaxLength = "max_length"
	ConstraintPattern   = "pattern"
)

// ConstraintParts writes each of a field's constraints as CEL (its format
// checks are FormatConstraintCEL's: they need the project), in a fixed order: min, max,
// min_length, max_length, pattern.
func ConstraintParts(f *Field) []ConstraintPart {
	var parts []ConstraintPart
	num := func(v float64) string {
		if f.Type == "integer" && v == float64(int64(v)) {
			return strconv.FormatInt(int64(v), 10)
		}
		return formatFloat(v)
	}
	if f.Min != nil {
		parts = append(parts, ConstraintPart{ConstraintMin, f.Name + " >= " + num(*f.Min)})
	}
	if f.Max != nil {
		parts = append(parts, ConstraintPart{ConstraintMax, f.Name + " <= " + num(*f.Max)})
	}
	if f.MinLength != nil {
		parts = append(parts, ConstraintPart{ConstraintMinLength, "size(" + f.Name + ") >= " + strconv.Itoa(*f.MinLength)})
	}
	if f.MaxLength != nil {
		parts = append(parts, ConstraintPart{ConstraintMaxLength, "size(" + f.Name + ") <= " + strconv.Itoa(*f.MaxLength)})
	}
	if f.Pattern != "" {
		parts = append(parts, ConstraintPart{ConstraintPattern, f.Name + ".matches(" + strconv.Quote(f.Pattern) + ")"})
	}
	return parts
}

// ConstraintExpression writes a field's constraints as CEL, joined with
// &&; empty when it has none to write.
func ConstraintExpression(f *Field) string {
	parts := ConstraintParts(f)
	exprs := make([]string, len(parts))
	for i, p := range parts {
		exprs[i] = p.Expr
	}
	return strings.Join(exprs, " && ")
}

// ConstraintExpressionIn is ConstraintExpression with the field's format
// checks (docs/project-behaviour.md, Formats), after its pattern: r
// resolves a ref's target (nil: a ref has none).
func ConstraintExpressionIn(r *Resolution, o *Object, f *Field) string {
	parts := []string{}
	if e := ConstraintExpression(f); e != "" {
		parts = append(parts, e)
	}
	parts = append(parts, FormatConstraintCEL(r, o, f)...)
	return strings.Join(parts, " && ")
}

// ConstraintCheck is a constraint's expression as rule test evaluates it:
// holding when the field is absent (required is a separate matter).
func ConstraintCheck(f *Field, expr string) string {
	return "!has(" + VarSelf + "." + f.Name + ") || (" + expr + ")"
}

// constraintCheck is what rule test evaluates for a field: its constraints,
// holding when the field is absent (required is a separate matter).
func constraintCheck(r *Resolution, o *Object, f *Field) string {
	e := ConstraintExpressionIn(r, o, f)
	if e == "" {
		return ""
	}
	return ConstraintCheck(f, e)
}

func constraintMessage(f *Field) string {
	var parts []string
	add := func(k string, v any) { parts = append(parts, fmt.Sprintf("%s %v", k, v)) }
	if f.Min != nil {
		add("min", *f.Min)
	}
	if f.Max != nil {
		add("max", *f.Max)
	}
	if f.MinLength != nil {
		add("min_length", *f.MinLength)
	}
	if f.MaxLength != nil {
		add("max_length", *f.MaxLength)
	}
	if f.Pattern != "" {
		add("pattern", strconv.Quote(f.Pattern))
	}
	if f.Format != "" {
		add("format", f.Format)
	}
	return f.Name + ": " + strings.Join(parts, ", ")
}

// Rules lists every rule in p, in model order: for each object, its
// fields' constraints, its rules, then its machines' guards. A rule's kind
// comes from what its expression reads when sc can compile it, else from
// its object (an aggregate's rules are invariants).
func Rules(p *Project, sc *Scope) []RuleInfo {
	r := Resolve(p)
	out := []RuleInfo{}
	for _, c := range p.Contexts {
		for _, o := range c.Objects {
			file := ObjectFile(c, o)
			for _, f := range o.Fields {
				if !f.HasConstraints() {
					continue
				}
				out = append(out, RuleInfo{
					ID: c.Name + "." + o.Name + "." + f.Name, Kind: RuleKindField, Enforcement: EnforceNative,
					Target: "field " + c.Name + "." + o.Name + "." + f.Name, Severity: "error",
					Expression: ConstraintExpressionIn(r, o, f), Message: constraintMessage(f), Requirements: []string{},
					URI: FieldURI(p, c, o, f), File: file,
				})
			}
			for _, rl := range o.Rules {
				out = append(out, ruleInfo(p, r, sc, c, o, rl))
			}
			for _, m := range o.Machines {
				for _, t := range m.Transitions {
					if t.Guard == "" {
						continue
					}
					ref := c.Name + "." + MachineRef(o, m) + "/" + t.Key()
					out = append(out, RuleInfo{
						ID: ref, Kind: RuleKindGuard, Enforcement: EnforceExtension, Target: "transition " + ref,
						Severity: "error", Expression: t.Guard, Message: t.Description, Requirements: []string{},
						URI: TransitionURI(p, c, o, m, t), File: file,
					})
				}
			}
		}
	}
	return out
}

func ruleInfo(p *Project, r *Resolution, sc *Scope, c *Context, o *Object, rl *Rule) RuleInfo {
	info := RuleInfo{
		ID: rl.ID, Target: "object " + c.Name + "." + o.Name, Severity: rl.Severity, Expression: rl.Expression,
		Message: rl.Message, Requirements: slices.Clone(rl.Requirements), Tests: len(rl.Tests),
		URI: RuleURI(p, c, o, rl), File: ObjectFile(c, o), Enforcement: ObjectRuleEnforcement(rl.Expression),
	}
	if info.Severity == "" {
		info.Severity = "error"
	}
	if info.Requirements == nil {
		info.Requirements = []string{}
	}
	info.Kind = RuleKindCrossField
	if o.Kind == KindAggregate {
		info.Kind = RuleKindInvariant
	}
	if sc == nil || rl.Expression == "" {
		return info
	}
	e, issues := sc.Compile(RuleVars(r, c, o), rl.Expression)
	if len(issues) > 0 {
		return info
	}
	deep := e.Deep()
	for _, name := range e.Fields() {
		if f := FieldNamed(o, name); f != nil {
			if t, err := ParseType(f.Type); err == nil && (t.List || t.Primitive == "") {
				deep = true
			}
		}
	}
	switch {
	case deep:
		info.Kind = RuleKindInvariant
	case len(e.Fields()) >= 2:
		info.Kind = RuleKindCrossField
	case len(e.Fields()) == 1:
		info.Kind = RuleKindField
	}
	return info
}

// FieldCheck compiles the check rule test runs for a field's constraints.
func FieldCheck(p *Project, sc *Scope, c *Context, o *Object, f *Field) (*Check, []ExprIssue) {
	r := Resolve(p)
	src := constraintCheck(r, o, f)
	if src == "" {
		return nil, []ExprIssue{{Message: fmt.Sprintf("%s.%s has no constraint rule test can check (min, max, min_length, max_length, pattern, a uuid, uri or email format)", o.Name, f.Name)}}
	}
	return sc.Compile(RuleVars(r, c, o), src)
}
