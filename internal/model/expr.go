package model

import (
	"context"
	"errors"
	"slices"
)

// The expression seam. Rules and guards are CEL expressions; checking and
// evaluating them is internal/expr's job, which core passes to Validate as
// Options.Expressions (like Options.Schema). The model describes the types
// the expressions see; it never imports a CEL implementation, so a front
// end can swap in another (a hosted checker, or none) in one place.

// ExprType is the type of a value an expression sees.
type ExprType struct {
	Kind   string    `json:"kind"`             // see the ExprKind constants
	Elem   *ExprType `json:"elem,omitempty"`   // list: the element type
	Object string    `json:"object,omitempty"` // object: the qualified name, Context.Object
	// Scale is a decimal field's declared places (its scale: key), nil when
	// it declares none: a payload or an effect value with more places is
	// an error, never rounded.
	Scale *int `json:"scale,omitempty"`
	// Date marks a date field's timestamp: a UTC midnight only.
	Date bool `json:"date,omitempty"`
}

// Expression value kinds.
const (
	ExprString    = "string"
	ExprInt       = "int"
	ExprDouble    = "double"
	ExprDecimal   = "decimal" // exact (internal/decimal)
	ExprBool      = "bool"
	ExprTimestamp = "timestamp"
	ExprDuration  = "duration"
	ExprList      = "list"
	ExprObject    = "object"
	ExprDyn       = "dyn" // a type that did not resolve
)

// ExprVar is a variable an expression can name.
type ExprVar struct {
	Name string
	Type ExprType
}

// ExprField is one field of an object type.
type ExprField struct {
	Name string
	Type ExprType
}

// ExprIssue is a problem with an expression: it does not parse, or does
// not type-check. Line and column are 1-based within the expression.
type ExprIssue struct {
	Message string
	Line    int
	Column  int
	// EventField is set when the issue is a select event.F the checker
	// refused (the event has no field F): read from the parsed AST by the
	// expression's ID, never from the message.
	EventField string
}

// ErrEvalLimit is what an evaluation that stopped at the engine's cost or
// time limit is (errors.Is): its result is not the expression's, so a
// simulation marks the candidate, rule or run it decided (Limit,
// Limited) and the eval target writes no example from it.
var ErrEvalLimit = errors.New("evaluation limit reached")

// AbsentFieldError is an evaluation that ended in an error reading a
// declared top-level field the bound variables leave out: by name, or as
// self.Field (ViaSelf), alone or as the root of a longer read
// (docs/project-behaviour.md, A rule on an object). An engine returns it
// (errors.As) wrapping its own error, whose text it keeps; an engine that
// does not makes such a rule error, never unchecked.
type AbsentFieldError struct {
	Field   string
	ViaSelf bool
	Err     error
}

func (e *AbsentFieldError) Error() string { return e.Err.Error() }
func (e *AbsentFieldError) Unwrap() error { return e.Err }

// Expressions compiles and evaluates expressions. NewScope is called once
// per validation with every object type in the project.
type Expressions interface {
	NewScope(objects map[string][]ExprField) (ExprScope, error)
}

// ExprScope compiles expressions over one set of object types.
type ExprScope interface {
	// Compile type-checks src as a boolean expression over vars.
	Compile(vars []ExprVar, src string) (Expression, []ExprIssue)
}

// ValueCompiler is the part of an ExprScope that compiles expressions of
// any type (a transition's effects). An engine without it cannot check
// effects: validate says so once, like an engine missing altogether.
type ValueCompiler interface {
	// CompileValue type-checks src over vars as a value that can be
	// assigned to a field of type want: the same type, an int where a
	// double is declared, an object's type or a map for an embedded
	// object, a list of assignable elements, or dyn.
	CompileValue(vars []ExprVar, src string, want ExprType) (ValueExpression, []ExprIssue)
}

// ValueExpression is a compiled expression of any type.
type ValueExpression interface {
	// EvalValue evaluates it, like Expression.Eval, and returns the value
	// as plain Go: string, int64, float64, decimal.Decimal, bool, nil,
	// time.Time, time.Duration, []any and map[string]any (string keys only).
	EvalValue(ctx context.Context, vars map[string]any) (any, error)
	Fields() []string
	Deep() bool
	// Constant is the expression's value when it is a literal ("paid",
	// 3, true), else false.
	Constant() (any, bool)
}

// Expression is a compiled boolean expression.
type Expression interface {
	// Eval evaluates the expression. Each variable's value has already
	// been bounded and converted to its declared type by the model
	// (Check.Bind): strings, int64, float64, decimal.Decimal, bool, nil, time.Time,
	// time.Duration, []any and map[string]any. An unbound variable, a
	// missing key or a cost overrun is an error.
	Eval(ctx context.Context, vars map[string]any) (bool, error)
	// Fields lists the variables the expression reads, sorted, with a
	// variable read through self counted as the field it names. Deep
	// reports whether it reaches into a list or an embedded object (a
	// comprehension or a selection below a field).
	Fields() []string
	Deep() bool
}

// ExprObjects describes every object of p as an expression type, keyed by
// its qualified name (Ordering.Order).
func ExprObjects(p *Project, r *Resolution) map[string][]ExprField {
	out := map[string][]ExprField{}
	for _, c := range p.Contexts {
		for _, o := range c.Objects {
			fields := make([]ExprField, 0, len(o.Fields))
			for _, f := range o.Fields {
				fields = append(fields, ExprField{Name: f.Name, Type: FieldExpr(r, o, f)})
			}
			out[c.Name+"."+o.Name] = fields
		}
	}
	// The imported objects this project embeds, by Import:Context.Object:
	// their fields are read like a local object's.
	for _, o := range EmbeddedImports(p, r) {
		fields := make([]ExprField, 0, len(o.Fields))
		for _, f := range o.Fields {
			fields = append(fields, ExprField{Name: f.Name, Type: FieldExpr(r, o, f)})
		}
		out[r.ExprName(o)] = fields
	}
	return out
}

// FieldExprType is the expression type of a field type written in o:
// text-like primitives are strings, integer is int, number is a double,
// decimal is exact (ExprDecimal), date and datetime are timestamps, refs are strings (the
// identity), an embedded object is that object's type, list T is a list.
// A type that does not parse or resolve is dyn.
func FieldExprType(r *Resolution, o *Object, typ string) ExprType {
	t, err := ParseType(typ)
	if err != nil {
		return ExprType{Kind: ExprDyn}
	}
	var elem ExprType
	switch {
	case t.Ref:
		elem = ExprType{Kind: ExprString}
	case t.Primitive != "":
		elem = PrimitiveExprType(t.Primitive)
	default:
		if target := r.Object(o, t.Target()); target != nil {
			elem = ExprType{Kind: ExprObject, Object: r.ExprName(target)}
		} else {
			elem = ExprType{Kind: ExprDyn}
		}
	}
	if t.List {
		return ExprType{Kind: ExprList, Elem: &elem}
	}
	return elem
}

// MaxScale is the most places a decimal field's scale gives.
const MaxScale = 18

// FieldExpr is the expression type of field f of o: FieldExprType of its
// type, with a decimal field's scale (also on a list of decimals).
func FieldExpr(r *Resolution, o *Object, f *Field) ExprType {
	t := FieldExprType(r, o, f.Type)
	if f.Scale != nil {
		switch {
		case t.Kind == ExprDecimal:
			t.Scale = f.Scale
		case t.Kind == ExprList && t.Elem != nil && t.Elem.Kind == ExprDecimal:
			e := *t.Elem
			e.Scale = f.Scale
			t.Elem = &e
		}
	}
	return t
}

// PrimitiveExprType is the expression type of a primitive field type.
func PrimitiveExprType(prim string) ExprType {
	switch prim {
	case "integer":
		return ExprType{Kind: ExprInt}
	case "number":
		return ExprType{Kind: ExprDouble}
	case "decimal":
		return ExprType{Kind: ExprDecimal}
	case "boolean":
		return ExprType{Kind: ExprBool}
	case "date":
		return ExprType{Kind: ExprTimestamp, Date: true}
	case "datetime":
		return ExprType{Kind: ExprTimestamp}
	case "duration":
		return ExprType{Kind: ExprDuration}
	}
	return ExprType{Kind: ExprString}
}

// Variable names expressions see besides the object's fields.
const (
	VarSelf  = "self"  // the object (the aggregate, for a guard)
	VarEvent = "event" // a guard: the event's payload
)

// RuleVars are the variables an object's rule sees: each field by name,
// and the whole object as self (unless a field is called self).
func RuleVars(r *Resolution, c *Context, o *Object) []ExprVar {
	vars := make([]ExprVar, 0, len(o.Fields)+1)
	for _, f := range o.Fields {
		vars = append(vars, ExprVar{Name: f.Name, Type: FieldExpr(r, o, f)})
	}
	return addVar(vars, VarSelf, ExprType{Kind: ExprObject, Object: c.Name + "." + o.Name})
}

// GuardVars are the variables a transition's guard sees: the object's
// fields and self, as for a rule, and the event's payload as event
// (unless a field is called event). An event that does not resolve is dyn.
func GuardVars(r *Resolution, c *Context, o *Object, t *Transition) []ExprVar {
	vars := RuleVars(r, c, o)
	ev := ExprType{Kind: ExprDyn}
	if e := r.Object(o, t.Event); e != nil && t.Event != "" {
		ev = ExprType{Kind: ExprObject, Object: r.ExprName(e)}
	}
	return addVar(vars, VarEvent, ev)
}

func addVar(vars []ExprVar, name string, t ExprType) []ExprVar {
	if slices.ContainsFunc(vars, func(v ExprVar) bool { return v.Name == name }) {
		return vars
	}
	return append(vars, ExprVar{Name: name, Type: t})
}

// ObjectVars binds a payload to an object rule's variables: each field the
// payload has, and self.
func ObjectVars(payload map[string]any) map[string]any {
	vars := make(map[string]any, len(payload)+1)
	for k, v := range payload {
		vars[k] = v
	}
	if _, taken := vars[VarSelf]; !taken {
		vars[VarSelf] = PayloadOrEmpty(payload)
	}
	return vars
}

// PayloadOrEmpty is m, or an empty map for nil: a payload as CEL and JSON
// see it.
func PayloadOrEmpty(m map[string]any) map[string]any {
	if m == nil {
		return map[string]any{}
	}
	return m
}
