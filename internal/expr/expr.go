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
	"sync"
	"time"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/common/operators"
	"cel.dev/cel-go/common/overloads"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
	"cel.dev/cel-go/common/types/traits"
	"cel.dev/cel-go/ext"

	"github.com/SandwichLabs/domainforge/internal/decimal"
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
	opts := []cel.EnvOption{
		cel.CustomTypeProvider(p),
		cel.CustomTypeAdapter(p),
		cel.ParserExpressionSizeLimit(MaxSize),
		cel.ParserRecursionLimit(MaxNesting),
		cel.CrossTypeNumericComparisons(true),
		ext.Strings(),
		ext.Math(),
		ext.Lists(ext.ListsMaxRangeSize(maxRange)), // lists.range is refused: see growthFunctions
		sumFunction(),
		fixedZoneTimestamps(),
	}
	base, err := cel.NewEnv(append(opts, decimalFunctions()...)...)
	if err != nil {
		return nil, fmt.Errorf("build the expression environment: %w", err)
	}
	return &scope{base: base, objects: objects, envs: map[string]*cel.Env{}}, nil
}

// scope compiles expressions against one project's types. It caches the
// environment for each set of variables (each object), so validating many
// rules of one object extends the base environment once. It is safe for
// concurrent use (model.Scope's compile memo may be filled from several
// goroutines).
type scope struct {
	base    *cel.Env
	objects map[string][]model.ExprField
	envMu   sync.Mutex
	envs    map[string]*cel.Env
	// traceScope is the trace programs' scope (trace.go): this one's base
	// recording macro calls, built on the first trace.
	traceMu    sync.Mutex
	traceScope *scope
}

func (s *scope) env(vars []model.ExprVar) (*cel.Env, error) {
	var key strings.Builder
	opts := make([]cel.EnvOption, 0, len(vars))
	for _, v := range vars {
		fmt.Fprintf(&key, "%s:%s;", v.Name, typeKey(v.Type))
		opts = append(opts, cel.Variable(v.Name, celType(v.Type)))
	}
	s.envMu.Lock()
	defer s.envMu.Unlock()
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
	c, issues := s.compile(vars, src, func(out *types.Type) string {
		if !out.IsExactType(types.BoolType) && !out.IsExactType(types.DynType) {
			return fmt.Sprintf("the expression is a %s, not a bool: a rule or guard must be true or false", out)
		}
		return ""
	}, "a rule or guard", nil)
	if c == nil {
		return nil, issues
	}
	return c, nil
}

// CompileValue type-checks src as a value assignable to a field of type
// want (a transition's effect).
func (s *scope) CompileValue(vars []model.ExprVar, src string, want model.ExprType) (model.ValueExpression, []model.ExprIssue) {
	c, issues := s.compile(vars, src, valueCheck(want), "an effect", celType(want))
	if c == nil {
		return nil, issues
	}
	return c, nil
}

// compileSrc type-checks src with the decimal rules (checkDecimals) and
// words its issues.
func compileSrc(env *cel.Env, src string, rootWant *types.Type) (*cel.Ast, []model.ExprIssue) {
	checked, iss, err := checkDecimals(env, src, rootWant)
	if err != nil {
		return nil, []model.ExprIssue{{Message: err.Error(), Line: 1, Column: 1}}
	}
	if iss != nil && iss.Err() != nil {
		var out []model.ExprIssue
		for _, e := range iss.Errors() {
			out = append(out, model.ExprIssue{Message: decimalHint(e.Message), Line: e.Location.Line(), Column: e.Location.Column() + 1,
				EventField: eventFieldAt(env, src, e.ExprID)})
		}
		return nil, out
	}
	return checked, nil
}

// eventFieldAt is F when the expression id of src (as the parser numbers
// it: parsing is deterministic, and the checker keeps the parser's IDs)
// is a select event.F; "" otherwise.
func eventFieldAt(env *cel.Env, src string, id int64) string {
	if id == 0 {
		return ""
	}
	parsed, iss := env.Parse(src)
	if iss != nil && iss.Err() != nil {
		return ""
	}
	field := ""
	ast.PreOrderVisit(parsed.NativeRep().Expr(), ast.NewExprVisitor(func(e ast.Expr) {
		if field != "" || e.ID() != id || e.Kind() != ast.SelectKind {
			return
		}
		sel := e.AsSelect()
		if op := sel.Operand(); !sel.IsTestOnly() && op.Kind() == ast.IdentKind && op.AsIdent() == "event" {
			field = sel.FieldName()
		}
	}))
	return field
}

// valueCheck is CompileValue's check of an effect's type: assignable to
// a field of type want.
func valueCheck(want model.ExprType) func(*types.Type) string {
	return func(out *types.Type) string {
		if !assignable(want, out) {
			return fmt.Sprintf("the expression gives %s; the field holds %s", typeName(out), typeName(celType(want)))
		}
		return ""
	}
}

// checkSrc type-checks src in env as compile does, without building a
// program: the decimal rules with rootWant, the result type's check, and
// the growth functions refused.
func checkSrc(env *cel.Env, src string, check func(*types.Type) string, what string, rootWant *types.Type) (*cel.Ast, []model.ExprIssue) {
	checked, issues := compileSrc(env, src, rootWant)
	if issues != nil {
		return nil, issues
	}
	if msg := check(checked.OutputType()); msg != "" {
		return nil, []model.ExprIssue{{Message: msg, Line: 1, Column: 1}}
	}
	if bad := growthCalls(checked.NativeRep()); len(bad) > 0 {
		return nil, []model.ExprIssue{{Line: 1, Column: 1, Message: fmt.Sprintf(
			"%s cannot be used in %s: it can build values far larger than its input, so evaluation could exhaust memory",
			strings.Join(bad, ", "), what)}}
	}
	return checked, nil
}

// program builds the program compile evaluates (the cost limit and
// trackers); Checker.CheckValue builds it too, so the two refuse alike.
func program(env *cel.Env, checked *cel.Ast) (cel.Program, error) {
	return env.Program(checked, programOptions()...)
}

// programOptions are the program's limits: the trace program (trace.go)
// adds state tracking to these, so the two never differ in what they allow.
func programOptions() []cel.ProgramOption {
	return []cel.ProgramOption{
		cel.CostLimit(CostLimit),
		cel.CostTrackerOptions(decimalCostTrackers()...),
		cel.InterruptCheckFrequency(100),
	}
}

func (s *scope) compile(vars []model.ExprVar, src string, check func(*types.Type) string, what string, rootWant *types.Type) (*compiled, []model.ExprIssue) {
	env, err := s.env(vars)
	if err != nil {
		return nil, []model.ExprIssue{{Message: err.Error()}}
	}
	checked, issues := checkSrc(env, src, check, what, rootWant)
	if issues != nil {
		return nil, issues
	}
	prg, err := program(env, checked)
	if err != nil {
		return nil, []model.ExprIssue{{Message: err.Error()}}
	}
	types := map[string]model.ExprType{}
	for _, v := range vars {
		types[v.Name] = v.Type
	}
	dEq, dField := doubleEquality(checked.NativeRep())
	c := &compiled{prg: prg, doubleEq: dEq, doubleField: dField, trace: newTraceProg(s, vars, src, check, what, rootWant)}
	c.fields, c.deep = analyse(checked.NativeRep(), types)
	c.roots = absentRoots(checked.NativeRep(), types)
	c.state = &stateProgram{env: env, ast: checked}
	if root := checked.NativeRep().Expr(); root.Kind() == ast.LiteralKind {
		if v, err := native(root.AsLiteral()); err == nil {
			c.constant, c.isConst = v, true
		}
	}
	return c, nil
}

// typeName says a CEL type for people: an int, a timestamp, a list of
// strings, Ordering.Money.
func typeName(t *types.Type) string {
	switch t.Kind() {
	case types.IntKind:
		return "an int"
	case types.UintKind:
		return "an unsigned int"
	case types.DoubleKind:
		return "a double (number)"
	case types.OpaqueKind:
		if t.IsExactType(DecimalType) {
			return "a decimal"
		}
	case types.StringKind:
		return "a string"
	case types.BoolKind:
		return "a bool"
	case types.TimestampKind:
		return "a timestamp"
	case types.DurationKind:
		return "a duration"
	case types.NullTypeKind:
		return "null"
	case types.ListKind:
		return "a list of " + strings.TrimPrefix(strings.TrimPrefix(typeName(t.Parameters()[0]), "a "), "an ")
	case types.MapKind:
		return "a map"
	case types.StructKind:
		return t.TypeName()
	}
	return t.String()
}

// assignable reports whether a value of CEL type got can be set into a
// field of type want: the same type, an int into a double, the object's
// type or a map (checked field by field when it is evaluated) for an
// embedded object, a list of assignable elements, or dyn.
func assignable(want model.ExprType, got *types.Type) bool {
	if got.IsExactType(types.DynType) || want.Kind == model.ExprDyn {
		return true
	}
	switch want.Kind {
	case model.ExprDouble:
		return got.IsExactType(types.DoubleType) || got.IsExactType(types.IntType) || got.IsExactType(DecimalType)
	case model.ExprDecimal:
		return got.IsExactType(DecimalType) || got.IsExactType(types.IntType) || got.IsExactType(types.DoubleType)
	case model.ExprObject:
		if got.Kind() == types.MapKind {
			k := got.Parameters()[0]
			return k.IsExactType(types.StringType) || k.IsExactType(types.DynType)
		}
		return got.IsExactType(types.NewObjectType(want.Object))
	case model.ExprList:
		if got.Kind() != types.ListKind {
			return false
		}
		if want.Elem == nil {
			return true
		}
		return assignable(*want.Elem, got.Parameters()[0])
	}
	return got.IsExactType(celType(want))
}

type compiled struct {
	prg      cel.Program
	fields   []string
	deep     bool
	constant any
	isConst  bool
	doubleEq bool
	// doubleField is the object field a double comparison reads, when it
	// is one by name (self.x too): validate's hint names it.
	doubleField string
	trace       *traceProg // built on the first Trace
	// roots are the read chains' root fields by node ID (absentRoots).
	roots map[int64][]absentRoot
	state *stateProgram // the program tracking state, for a fused conditional's branch
}

// DoubleEquality reports whether the expression compares doubles (a
// number field) with == or !=: binary doubles rarely equal what the text
// says, so validate suggests a decimal field.
func (c *compiled) DoubleEquality() bool { return c.doubleEq }

// DoubleEqualityField is the object field such a comparison reads, "" when
// it reads none by name.
func (c *compiled) DoubleEqualityField() string { return c.doubleField }

func (c *compiled) Fields() []string      { return c.fields }
func (c *compiled) Deep() bool            { return c.deep }
func (c *compiled) Constant() (any, bool) { return c.constant, c.isConst }

// EvalValue evaluates the expression and returns its value as plain Go.
func (c *compiled) EvalValue(ctx context.Context, vars map[string]any) (any, error) {
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	out, _, err := c.prg.ContextEval(ctx, vars)
	if err != nil {
		return nil, evalError(err)
	}
	return native(out)
}

// native converts a CEL value to plain Go: strings, int64, float64, bool,
// nil, time.Time, time.Duration, []any and map[string]any.
func native(v ref.Val) (any, error) {
	return nativeAt(v, 0)
}

func nativeAt(v ref.Val, depth int) (any, error) {
	if depth > MaxNesting {
		return nil, errors.New("the value nests too deeply")
	}
	switch x := v.(type) {
	case types.String:
		return string(x), nil
	case types.Int:
		return int64(x), nil
	case types.Uint:
		if uint64(x) > 1<<63-1 {
			return nil, fmt.Errorf("%d is too large for an integer", uint64(x))
		}
		return int64(x), nil
	case types.Double:
		return float64(x), nil
	case decVal:
		return x.d, nil
	case types.Bool:
		return bool(x), nil
	case types.Null:
		return nil, nil
	case types.Timestamp:
		return x.Time, nil
	case types.Duration:
		return x.Duration, nil
	case *types.Err:
		return nil, evalError(x)
	}
	if l, ok := v.(traits.Lister); ok {
		out := []any{}
		for it := l.Iterator(); it.HasNext() == types.True; {
			e, err := nativeAt(it.Next(), depth+1)
			if err != nil {
				return nil, err
			}
			out = append(out, e)
		}
		return out, nil
	}
	if m, ok := v.(traits.Mapper); ok {
		out := map[string]any{}
		for it := m.Iterator(); it.HasNext() == types.True; {
			k := it.Next()
			ks, ok := k.(types.String)
			if !ok {
				return nil, fmt.Errorf("a map key %v is not a string", k.Value())
			}
			e, err := nativeAt(m.Get(k), depth+1)
			if err != nil {
				return nil, err
			}
			out[string(ks)] = e
		}
		return out, nil
	}
	return nil, fmt.Errorf("a value of type %s cannot be stored in a field", v.Type())
}

// Eval evaluates the expression; the model has converted vars to their
// declared types (model.Check.Bind).
func (c *compiled) Eval(ctx context.Context, vars map[string]any) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	out, _, err := c.prg.ContextEval(ctx, vars)
	if err != nil {
		return false, c.absentField(ctx, err, evalError(err), vars)
	}
	b, ok := out.Value().(bool)
	if !ok {
		return false, fmt.Errorf("it gave %v, not true or false", out.Value())
	}
	return b, nil
}

// limitError is an evaluation stopped at the cost or time limit: its
// message is for people, and it is model.ErrEvalLimit (errors.Is), which
// is how the model and the eval target tell it from any other error.
type limitError struct{ msg string }

func (e *limitError) Error() string        { return e.msg }
func (e *limitError) Is(target error) bool { return target == model.ErrEvalLimit }

// evalError rewords CEL's runtime errors for people. It alone matches
// cel-go's wording; a limit comes out as a limitError.
func evalError(err error) error {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "actual cost limit exceeded"):
		return &limitError{"it is too costly to evaluate (cost limit exceeded); simplify it"}
	case strings.Contains(msg, "operation interrupted"), errors.Is(err, context.DeadlineExceeded):
		return &limitError{"it took too long to evaluate; simplify it"}
	case strings.HasPrefix(msg, "no such attribute"), strings.HasPrefix(msg, "no such key"):
		return fmt.Errorf("the payload does not set a value it reads (CEL: %s)", msg)
	}
	return fmt.Errorf("CEL: %s", msg)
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
	case model.ExprDecimal:
		return DecimalType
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

// NativeToValue adapts Go values to CEL, a decimal.Decimal (a payload's
// exact number) to the decimal type.
func (p *provider) NativeToValue(v any) ref.Val {
	switch x := v.(type) {
	case decimal.Decimal:
		return decVal{x}
	case map[string]any:
		// Adapted through p, so the values inside (decimals) are too.
		return types.NewStringInterfaceMap(p, x)
	case []any:
		return types.NewDynamicList(p, x)
	}
	return p.Registry.NativeToValue(v)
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

func doubleEquality(a *ast.AST) (bool, string) {
	found, field := false, ""
	ast.PreOrderVisit(a.Expr(), ast.NewExprVisitor(func(e ast.Expr) {
		if e.Kind() != ast.CallKind {
			return
		}
		c := e.AsCall()
		if fn := c.FunctionName(); fn != operators.Equals && fn != operators.NotEquals {
			return
		}
		for _, x := range c.Args() {
			if t := a.GetType(x.ID()); t != nil && t.IsExactType(types.DoubleType) {
				found = true
				if field == "" {
					field = objectField(x)
				}
			}
		}
	}))
	return found, field
}

// objectField is the object field x reads by name: an identifier (total)
// or a select on self (self.total); "" for anything else (event.amount, a
// value object's field, a computed value).
func objectField(x ast.Expr) string {
	switch x.Kind() {
	case ast.IdentKind:
		if n := x.AsIdent(); n != "event" && n != "self" {
			return n
		}
	case ast.SelectKind:
		s := x.AsSelect()
		if op := s.Operand(); op.Kind() == ast.IdentKind && op.AsIdent() == "self" {
			return s.FieldName()
		}
	}
	return ""
}

// growthFunctions are functions the extensions provide that build values
// far larger than their input (replace with a long replacement, join of a
// long list, format, a range of any size). The cost limit is checked only
// after each operation, so one such call could allocate gigabytes first;
// they are refused at compile time instead. Everything else grows at most
// linearly with the expression, which its size limit bounds.
func growthFunctions() []string { return []string{"replace", "join", "format", "lists.range"} }

func growthCalls(a *ast.AST) []string {
	var bad []string
	ast.PreOrderVisit(a.Expr(), ast.NewExprVisitor(func(e ast.Expr) {
		if e.Kind() != ast.CallKind {
			return
		}
		name := e.AsCall().FunctionName()
		if slices.Contains(growthFunctions(), name) && !slices.Contains(bad, name+"()") {
			bad = append(bad, name+"()")
		}
	}))
	return bad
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

// fixedZoneTimestamps redeclares timestamp(string) so its value's
// location is never the host's zone: cel-go's conversion keeps
// time.Parse's location, which is the process's local zone when the
// offset is local's (eval.md, Timestamps and durations).
func fixedZoneTimestamps() cel.EnvOption {
	return cel.Function(overloads.TypeConvertTimestamp,
		cel.Overload(overloads.StringToTimestamp, []*cel.Type{cel.StringType}, cel.TimestampType,
			cel.UnaryBinding(func(v ref.Val) ref.Val {
				r := v.ConvertToType(types.TimestampType)
				if ts, ok := r.(types.Timestamp); ok {
					return types.Timestamp{Time: model.FixZone(ts.Time)}
				}
				return r
			})))
}
