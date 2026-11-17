// Package expr checks and evaluates DomainForge's rule and guard
// expressions with CEL (cel.dev/cel-go). It implements model.Expressions:
// the model describes the types an expression sees (its object's fields,
// self, a guard's event), and expr turns them into a CEL environment in
// which embedded objects are struct types, evaluated over plain maps.
//
// Evaluation is bounded: expressions are limited in size and nesting, a
// program has a cost limit, and evaluation stops when the context is done,
// so a hostile expression cannot hang the process. The package is plain Go
// and builds for GOOS=js.
package expr

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/common/operators"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
	"cel.dev/cel-go/common/types/traits"
	"cel.dev/cel-go/ext"

	"github.com/SandwichLabs/domainforge/internal/model"
)

// Limits on expressions and their evaluation.
const (
	// MaxSize is the longest expression, in code points.
	MaxSize = 4096
	// MaxNesting bounds how deeply an expression nests.
	MaxNesting = 64
	// CostLimit bounds one evaluation's cost (CEL's cost units: roughly one
	// per operation, more for string and list work).
	CostLimit = 1_000_000
	// Timeout bounds one evaluation's wall time.
	Timeout = 2 * time.Second
	// maxRange bounds lists.range(n).
	maxRange = 10_000
)

// Engine is the CEL implementation of model.Expressions.
type Engine struct{}

// New returns the CEL engine.
func New() Engine { return Engine{} }

var _ model.Expressions = Engine{}

// NewScope builds a CEL environment with the project's object types.
func (Engine) NewScope(objects map[string][]model.ExprField) (model.ExprScope, error) {
	p := &provider{Registry: types.NewEmptyRegistry(), fields: map[string]map[string]*types.Type{}, order: map[string][]string{}}
	for name, fs := range objects {
		m := map[string]*types.Type{}
		for _, f := range fs {
			m[f.Name] = celType(f.Type)
			p.order[name] = append(p.order[name], f.Name)
		}
		p.fields[name] = m
	}
	base, err := cel.NewEnv(
		cel.CustomTypeProvider(p),
		cel.ParserExpressionSizeLimit(MaxSize),
		cel.ParserRecursionLimit(MaxNesting),
		cel.CrossTypeNumericComparisons(true),
		ext.Strings(),
		ext.Math(),
		ext.Lists(ext.ListsMaxRangeSize(maxRange)),
		sumFunction(),
	)
	if err != nil {
		return nil, fmt.Errorf("build the expression environment: %w", err)
	}
	return &scope{base: base, objects: objects, envs: map[string]*cel.Env{}}, nil
}

// scope compiles expressions against one project's types. It caches the
// environment for each set of variables (each object), so validating many
// rules of one object extends the base environment once.
type scope struct {
	base    *cel.Env
	objects map[string][]model.ExprField
	envs    map[string]*cel.Env
}

func (s *scope) env(vars []model.ExprVar) (*cel.Env, error) {
	var key strings.Builder
	opts := make([]cel.EnvOption, 0, len(vars))
	for _, v := range vars {
		fmt.Fprintf(&key, "%s:%s;", v.Name, typeKey(v.Type))
		opts = append(opts, cel.Variable(v.Name, celType(v.Type)))
	}
	if e, ok := s.envs[key.String()]; ok {
		return e, nil
	}
	e, err := s.base.Extend(opts...)
	if err != nil {
		return nil, err
	}
	s.envs[key.String()] = e
	return e, nil
}

func typeKey(t model.ExprType) string {
	switch t.Kind {
	case model.ExprList:
		if t.Elem != nil {
			return "list(" + typeKey(*t.Elem) + ")"
		}
	case model.ExprObject:
		return t.Object
	}
	return t.Kind
}

// Compile type-checks src as a boolean expression.
func (s *scope) Compile(vars []model.ExprVar, src string) (model.Expression, []model.ExprIssue) {
	env, err := s.env(vars)
	if err != nil {
		return nil, []model.ExprIssue{{Message: err.Error()}}
	}
	checked, iss := env.Compile(src)
	if iss != nil && iss.Err() != nil {
		var out []model.ExprIssue
		for _, e := range iss.Errors() {
			out = append(out, model.ExprIssue{Message: e.Message, Line: e.Location.Line(), Column: e.Location.Column() + 1})
		}
		return nil, out
	}
	if !checked.OutputType().IsExactType(types.BoolType) && !checked.OutputType().IsExactType(types.DynType) {
		return nil, []model.ExprIssue{{Message: fmt.Sprintf("the expression is a %s, not a bool: a rule or guard must be true or false", checked.OutputType()), Line: 1, Column: 1}}
	}
	prg, err := env.Program(checked,
		cel.CostLimit(CostLimit),
		cel.InterruptCheckFrequency(100),
	)
	if err != nil {
		return nil, []model.ExprIssue{{Message: err.Error()}}
	}
	types := map[string]model.ExprType{}
	for _, v := range vars {
		types[v.Name] = v.Type
	}
	c := &compiled{prg: prg, vars: types, objects: s.objects}
	c.fields, c.deep = analyse(checked.NativeRep(), types)
	return c, nil
}

type compiled struct {
	prg     cel.Program
	vars    map[string]model.ExprType
	objects map[string][]model.ExprField
	fields  []string
	deep    bool
}

func (c *compiled) Fields() []string { return c.fields }
func (c *compiled) Deep() bool       { return c.deep }

// Eval evaluates the expression with vars converted to their declared types.
func (c *compiled) Eval(ctx context.Context, vars map[string]any) (bool, error) {
	act := make(map[string]any, len(vars))
	for name, v := range vars {
		t, declared := c.vars[name]
		if !declared {
			continue
		}
		cv, err := c.coerce(t, v, name, 0)
		if err != nil {
			return false, err
		}
		act[name] = cv
	}
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	out, _, err := c.prg.ContextEval(ctx, act)
	if err != nil {
		return false, evalError(err)
	}
	b, ok := out.Value().(bool)
	if !ok {
		return false, fmt.Errorf("the expression gave %v, not true or false", out.Value())
	}
	return b, nil
}

// evalError rewords CEL's runtime errors for people.
func evalError(err error) error {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "actual cost limit exceeded"):
		return errors.New("the expression is too costly to evaluate (cost limit exceeded); simplify it")
	case strings.Contains(msg, "operation interrupted"), errors.Is(err, context.DeadlineExceeded):
		return errors.New("the expression took too long to evaluate; simplify it")
	case strings.HasPrefix(msg, "no such attribute"):
		return fmt.Errorf("%s: the payload does not set it", msg)
	}
	return err
}

// coerce converts a payload value to the type the expression declares, so
// 10 is 10.0 where a double is declared, and an RFC 3339 string is a
// timestamp. A value of another shape (a string where a list is declared)
// is an error naming where it is; null is passed on, and CEL reports it if
// the expression reads it.
func (c *compiled) coerce(t model.ExprType, v any, path string, depth int) (any, error) {
	if v == nil || depth > 64 {
		return v, nil
	}
	switch t.Kind {
	case model.ExprList:
		xs, ok := v.([]any)
		if !ok {
			return nil, mismatch(path, v, "a list")
		}
		if t.Elem == nil {
			return v, nil
		}
		out := make([]any, len(xs))
		for i, x := range xs {
			cx, err := c.coerce(*t.Elem, x, fmt.Sprintf("%s[%d]", path, i), depth+1)
			if err != nil {
				return nil, err
			}
			out[i] = cx
		}
		return out, nil
	case model.ExprObject:
		m, ok := v.(map[string]any)
		if !ok {
			return nil, mismatch(path, v, "an object (a mapping)")
		}
		out := make(map[string]any, len(m))
		for k, x := range m {
			out[k] = x
		}
		for _, f := range c.objects[t.Object] {
			if x, ok := m[f.Name]; ok {
				cx, err := c.coerce(f.Type, x, path+"."+f.Name, depth+1)
				if err != nil {
					return nil, err
				}
				out[f.Name] = cx
			}
		}
		return out, nil
	}
	return coerceScalar(t.Kind, v, path)
}

func mismatch(path string, v any, want string) error {
	return fmt.Errorf("%s: the payload gives %s, where %s is declared", path, describe(v), want)
}

// coerceScalar converts a plain value to a scalar kind.
func coerceScalar(kind string, v any, path string) (any, error) {
	switch kind {
	case model.ExprString:
		if _, ok := v.(string); !ok {
			return nil, mismatch(path, v, "a string")
		}
	case model.ExprBool:
		if _, ok := v.(bool); !ok {
			return nil, mismatch(path, v, "true or false")
		}
	case model.ExprDouble:
		switch x := v.(type) {
		case int64:
			return float64(x), nil
		case int:
			return float64(x), nil
		case float64:
		default:
			return nil, mismatch(path, v, "a number")
		}
	case model.ExprInt:
		switch x := v.(type) {
		case float64:
			if x != float64(int64(x)) {
				return nil, fmt.Errorf("%s: %v is not a whole number", path, x)
			}
			return int64(x), nil
		case int:
			return int64(x), nil
		case int64:
		default:
			return nil, mismatch(path, v, "a whole number")
		}
	case model.ExprTimestamp:
		return coerceTime(v, path)
	case model.ExprDuration:
		s, ok := v.(string)
		if !ok {
			return nil, mismatch(path, v, "a duration")
		}
		d, err := time.ParseDuration(s)
		if err != nil {
			return nil, fmt.Errorf("%s: %q is not a duration like 1h30m", path, s)
		}
		return d, nil
	}
	return v, nil
}

func coerceTime(v any, path string) (any, error) {
	s, ok := v.(string)
	if !ok {
		return nil, mismatch(path, v, "a date or date-time")
	}
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05", time.DateOnly} {
		if ts, err := time.Parse(layout, s); err == nil {
			return ts, nil
		}
	}
	return nil, fmt.Errorf("%s: %q is not a date or an RFC 3339 date-time", path, s)
}

func describe(v any) string {
	switch x := v.(type) {
	case string:
		return fmt.Sprintf("the string %q", x)
	case bool:
		return fmt.Sprintf("%v", x)
	case int64, int, float64:
		return fmt.Sprintf("the number %v", x)
	case []any:
		return "a list"
	case map[string]any:
		return "a mapping"
	}
	return fmt.Sprintf("%v", v)
}

// celType is the CEL type of a model expression type.
func celType(t model.ExprType) *types.Type {
	switch t.Kind {
	case model.ExprString:
		return types.StringType
	case model.ExprInt:
		return types.IntType
	case model.ExprDouble:
		return types.DoubleType
	case model.ExprBool:
		return types.BoolType
	case model.ExprTimestamp:
		return types.TimestampType
	case model.ExprDuration:
		return types.DurationType
	case model.ExprList:
		if t.Elem != nil {
			return types.NewListType(celType(*t.Elem))
		}
		return types.NewListType(types.DynType)
	case model.ExprObject:
		return types.NewObjectType(t.Object)
	}
	return types.DynType
}

// provider adds the project's objects, as struct types, to CEL's types.
// Values of those types are maps at run time: field selection on a map is
// key lookup, so the provider gives field types for checking only.
type provider struct {
	*types.Registry
	fields map[string]map[string]*types.Type
	order  map[string][]string
}

func (p *provider) FindStructType(name string) (*types.Type, bool) {
	if _, ok := p.fields[name]; ok {
		return types.NewTypeTypeWithParam(types.NewObjectType(name)), true
	}
	return p.Registry.FindStructType(name)
}

func (p *provider) FindStructFieldNames(name string) ([]string, bool) {
	if _, ok := p.fields[name]; ok {
		return slices.Clone(p.order[name]), true
	}
	return p.Registry.FindStructFieldNames(name)
}

func (p *provider) FindStructFieldType(name, field string) (*types.FieldType, bool) {
	if fs, ok := p.fields[name]; ok {
		t, ok := fs[field]
		if !ok {
			return nil, false
		}
		return &types.FieldType{Type: t}, true
	}
	return p.Registry.FindStructFieldType(name, field)
}

func (p *provider) NewValue(name string, fields map[string]ref.Val) ref.Val {
	if _, ok := p.fields[name]; ok {
		return types.NewErr("%s cannot be constructed in an expression; use a map literal", name)
	}
	return p.Registry.NewValue(name, fields)
}

// sumFunction adds <list(int)>.sum() and <list(double)>.sum(), for
// invariants such as total == lines.map(l, l.price).sum().
func sumFunction() cel.EnvOption {
	sum := func(zero ref.Val) func(ref.Val) ref.Val {
		return func(arg ref.Val) ref.Val {
			l, ok := arg.(traits.Lister)
			if !ok {
				return types.NewErr("sum() needs a list")
			}
			acc := zero
			for it := l.Iterator(); it.HasNext() == types.True; {
				a, ok := acc.(traits.Adder)
				if !ok {
					return types.NewErr("sum() needs numbers")
				}
				if acc = a.Add(it.Next()); types.IsError(acc) {
					return acc
				}
			}
			return acc
		}
	}
	return cel.Function("sum",
		cel.MemberOverload("list_int_sum", []*cel.Type{cel.ListType(cel.IntType)}, cel.IntType, cel.UnaryBinding(sum(types.Int(0)))),
		cel.MemberOverload("list_double_sum", []*cel.Type{cel.ListType(cel.DoubleType)}, cel.DoubleType, cel.UnaryBinding(sum(types.Double(0)))),
	)
}

// analyse lists the declared variables an expression reads (a field read
// through self counts as the field) and whether it reaches below them.
func analyse(a *ast.AST, vars map[string]model.ExprType) ([]string, bool) {
	refs := a.ReferenceMap()
	seen := map[string]bool{}
	deep := false
	ast.PostOrderVisit(a.Expr(), ast.NewExprVisitor(func(e ast.Expr) {
		switch e.Kind() {
		case ast.ComprehensionKind:
			deep = true
		case ast.IdentKind:
			if r, ok := refs[e.ID()]; ok && r.Value == nil {
				if _, declared := vars[e.AsIdent()]; declared && e.AsIdent() != model.VarSelf {
					seen[e.AsIdent()] = true
				}
			}
		case ast.SelectKind:
			sel := e.AsSelect()
			op := sel.Operand()
			if op.Kind() == ast.IdentKind && op.AsIdent() == model.VarSelf {
				seen[sel.FieldName()] = true
				return
			}
			deep = true
		case ast.CallKind:
			if e.AsCall().FunctionName() == operators.Index {
				deep = true
			}
		}
	}))
	out := make([]string, 0, len(seen))
	for n := range seen {
		out = append(out, n)
	}
	slices.Sort(out)
	return out, deep
}
