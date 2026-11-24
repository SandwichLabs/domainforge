package expr

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"unicode"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/common/cost"
	"cel.dev/cel-go/common/operators"
	"cel.dev/cel-go/common/overloads"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
	"cel.dev/cel-go/common/types/traits"

	"github.com/SandwichLabs/domainforge/internal/decimal"
)

// Exact decimals (project-format.md, Exact decimals). A `decimal` field is
// a value of the opaque CEL type decimal. CEL's operators dispatch on the
// first operand's traits at run time, so an overload on a new type cannot
// be bound to them (int + decimal would reach Int.Add): the overloads below
// are declarations for the type checker only, and after checking every
// operator call that a decimal (or a dyn) can reach is rewritten into a
// call of a private bound function (@dec.add…), which handles every pair
// of operand types. A fractional literal's type is settled before that by
// expected-type propagation (literalTypes): a decimal, except where it
// meets a double.

// DecimalType is the CEL type of an exact decimal.
var DecimalType = types.NewOpaqueType("decimal")

// decVal is a decimal as a CEL value.
type decVal struct{ d decimal.Decimal }

func (v decVal) ConvertToNative(t reflect.Type) (any, error) {
	switch {
	case t == reflect.TypeOf(decimal.Decimal{}), t.Kind() == reflect.Interface:
		return v.d, nil
	case t.Kind() == reflect.Float64:
		return v.d.Float64(), nil
	case t.Kind() == reflect.String:
		return v.d.String(), nil
	}
	return nil, fmt.Errorf("a decimal cannot be converted to %v", t)
}

func (v decVal) ConvertToType(t ref.Type) ref.Val {
	switch t {
	case DecimalType:
		return v
	case types.TypeType:
		return DecimalType
	case types.StringType:
		return types.String(v.d.String())
	case types.DoubleType:
		return types.Double(v.d.Float64())
	case types.IntType:
		n, err := v.d.Int64()
		if err != nil {
			return types.NewErr("%v", err)
		}
		return types.Int(n)
	}
	return types.NewErr("a decimal cannot be converted to %s", t.TypeName())
}

// Equal is value equality with another decimal, or an int (exactly, as
// under dyn). A decimal beside a double is an error, never a silent false
// (dyn(d) == x with x a double holding 0.5).
func (v decVal) Equal(other ref.Val) ref.Val {
	switch o := other.(type) {
	case decVal:
		return types.Bool(v.d.Cmp(o.d) == 0)
	case types.Int, types.Uint:
		x, e := toDec(o)
		if e != nil {
			return e
		}
		return types.Bool(v.d.Cmp(x) == 0)
	case types.Double:
		return types.NewErr("a decimal compares only with a decimal, not a double: write decimal(x) for %v", other.Value())
	}
	return types.False
}

func (v decVal) Type() ref.Type { return DecimalType }
func (v decVal) Value() any     { return v.d }

// toDec converts an operand of a decimal operator: a decimal, an int
// exactly, a double by its shortest text (decimal(x)).
func toDec(v ref.Val) (decimal.Decimal, ref.Val) {
	switch x := v.(type) {
	case decVal:
		return x.d, nil
	case types.Int:
		return decimal.FromInt(int64(x)), nil
	case types.Uint:
		d, err := decimal.Parse(fmt.Sprint(uint64(x)))
		if err != nil {
			return decimal.Zero, types.NewErr("%v", err)
		}
		return d, nil
	case types.Double:
		d, err := decimal.FromFloat(float64(x))
		if err != nil {
			return decimal.Zero, types.NewErr("the double %v is outside the decimal range (at most 38 digits and 38 places): it cannot meet a decimal", float64(x))
		}
		return d, nil
	case *types.Err, *types.Unknown:
		return decimal.Zero, v
	}
	return decimal.Zero, types.NewErr("no such overload: a decimal with %s", v.Type().TypeName())
}

func isDec(vs ...ref.Val) bool {
	for _, v := range vs {
		if _, ok := v.(decVal); ok {
			return true
		}
	}
	return false
}

func decResult(d decimal.Decimal, err error) ref.Val {
	if err != nil {
		return types.NewErr("%v", err)
	}
	return decVal{d}
}

// decArith is a binary arithmetic operator over any operand types: exact
// for a decimal on either side, CEL's own otherwise (a dyn call).
func decArith(op string) func(a, b ref.Val) ref.Val {
	return func(a, b ref.Val) ref.Val {
		if !isDec(a, b) {
			switch op {
			case operators.Add:
				if x, ok := a.(traits.Adder); ok {
					return x.Add(b)
				}
			case operators.Subtract:
				if x, ok := a.(traits.Subtractor); ok {
					return x.Subtract(b)
				}
			case operators.Multiply:
				if x, ok := a.(traits.Multiplier); ok {
					return x.Multiply(b)
				}
			}
			return types.NewErr("no such overload: %s", op)
		}
		x, e := toDec(a)
		if e != nil {
			return e
		}
		y, e := toDec(b)
		if e != nil {
			return e
		}
		switch op {
		case operators.Add:
			return decResult(x.Add(y))
		case operators.Subtract:
			return decResult(x.Sub(y))
		}
		return decResult(x.Mul(y))
	}
}

func decNeg(a ref.Val) ref.Val {
	if d, ok := a.(decVal); ok {
		return decVal{d.d.Neg()}
	}
	if x, ok := a.(traits.Negater); ok {
		return x.Negate()
	}
	return types.NewErr("no such overload: -_")
}

// decCompare is an ordering operator over any operand types.
func decCompare(op string) func(a, b ref.Val) ref.Val {
	return func(a, b ref.Val) ref.Val {
		var c int
		if isDec(a, b) {
			x, e := toDec(a)
			if e != nil {
				return e
			}
			y, e := toDec(b)
			if e != nil {
				return e
			}
			c = x.Cmp(y)
		} else {
			cmp, ok := a.(traits.Comparer)
			if !ok {
				return types.NewErr("no such overload: %s", op)
			}
			r := cmp.Compare(b)
			n, ok := r.(types.Int)
			if !ok {
				return r
			}
			c = int(n)
		}
		switch op {
		case operators.Less:
			return types.Bool(c < 0)
		case operators.LessEquals:
			return types.Bool(c <= 0)
		case operators.Greater:
			return types.Bool(c > 0)
		}
		return types.Bool(c >= 0)
	}
}

// decEqual is == over any operand types: a decimal beside a double errs
// (Equal), whichever side it is on, also inside lists and maps (CEL's
// own list and map equality would drop the error: [d] == dyn([x]) would
// be true), so container equality is decDeepEqual's.
func decEqual(a, b ref.Val) ref.Val {
	return decDeepEqual(a, b, 0)
}

// maxEqualDepth bounds decDeepEqual's nesting (a payload is at most 32
// levels deep).
const maxEqualDepth = 64

// decDeepEqual is value equality, symmetric in a and b: a decimal equals
// a decimal or an int exactly and errs beside a double; lists and maps
// compare element by element, and an element's error is the result,
// never a silent true or false.
func decDeepEqual(a, b ref.Val, depth int) ref.Val {
	if types.IsUnknownOrError(a) {
		return a
	}
	if types.IsUnknownOrError(b) {
		return b
	}
	if depth > maxEqualDepth {
		return types.NewErr("values nest more than %d levels deep", maxEqualDepth)
	}
	if _, ok := b.(decVal); ok {
		if _, isDecA := a.(decVal); !isDecA {
			a, b = b, a
		}
	}
	if isDec(a) {
		return a.Equal(b)
	}
	la, aList := a.(traits.Lister)
	lb, bList := b.(traits.Lister)
	if aList && bList {
		return listEqual(la, lb, depth)
	}
	ma, aMap := a.(traits.Mapper)
	mb, bMap := b.(traits.Mapper)
	if aMap && bMap {
		return mapEqual(ma, mb, depth)
	}
	return types.Equal(a, b)
}

// joinEqual folds one element's equality into a container's: an error
// is the result, a false makes it false.
func joinEqual(out, r ref.Val) (ref.Val, bool) {
	if types.IsUnknownOrError(r) {
		return r, true
	}
	if r != types.True {
		return types.False, false
	}
	return out, false
}

func listEqual(la, lb traits.Lister, depth int) ref.Val {
	if la.Size() != lb.Size() {
		return types.False
	}
	out := ref.Val(types.True)
	n, _ := la.Size().(types.Int)
	for i := types.Int(0); i < n; i++ {
		var stop bool
		if out, stop = joinEqual(out, decDeepEqual(la.Get(i), lb.Get(i), depth+1)); stop {
			return out
		}
	}
	return out
}

func mapEqual(ma, mb traits.Mapper, depth int) ref.Val {
	if ma.Size() != mb.Size() {
		return types.False
	}
	out := ref.Val(types.True)
	for it := ma.Iterator(); it.HasNext() == types.True; {
		k := it.Next()
		vb, found := mb.Find(k)
		if !found {
			out = types.False
			continue
		}
		va, _ := ma.Find(k)
		var stop bool
		if out, stop = joinEqual(out, decDeepEqual(va, vb, depth+1)); stop {
			return out
		}
	}
	return out
}

func decNotEqual(a, b ref.Val) ref.Val {
	r := decEqual(a, b)
	if bv, ok := r.(types.Bool); ok {
		return !bv
	}
	return r
}

// decIn is `in` over a list (its elements, decEqual's equality) or a
// map (its keys: a decimal equals an int key exactly).
func decIn(a, b ref.Val) ref.Val {
	if types.IsUnknownOrError(b) {
		return b
	}
	var it traits.Iterator
	switch c := b.(type) {
	case traits.Lister:
		it = c.Iterator()
	case traits.Mapper:
		if !isDec(a) {
			return c.Contains(a)
		}
		it = c.Iterator()
	default:
		return types.NewErr("no such overload: in")
	}
	for it.HasNext() == types.True {
		r := decEqual(a, it.Next())
		if types.IsError(r) || r == types.True {
			return r
		}
	}
	return types.False
}

// privateFns maps an operator to the private function the rewrite calls.
var privateFns = map[string]string{
	operators.Add: "@dec.add", operators.Subtract: "@dec.sub", operators.Multiply: "@dec.mul",
	operators.Negate: "@dec.neg",
	operators.Less:   "@dec.lt", operators.LessEquals: "@dec.le", operators.Greater: "@dec.gt", operators.GreaterEquals: "@dec.ge",
	operators.Equals: "@dec.eq", operators.NotEquals: "@dec.ne", operators.In: "@dec.in",
}

// PrivateOperator is the CEL operator a private decimal function stands
// for (@dec.add is _+_), for translators of the checked AST.
func PrivateOperator(fn string) (string, bool) {
	for op, p := range privateFns {
		if p == fn {
			return op, true
		}
	}
	return "", false
}

// decimalFunctions declares the type, its operators for checking, the
// private bound functions, conversions and the decimals library.
func decimalFunctions() []cel.EnvOption {
	d, i, x := DecimalType, cel.IntType, cel.DoubleType
	pairs := [][2]*cel.Type{{d, d}, {d, i}, {i, d}, {d, x}, {x, d}}
	// An ordering also takes a uint, as CEL's mixed comparisons do
	// (uint(n) > 0.5): exactly.
	ordered := append(slices.Clone(pairs), [2]*cel.Type{d, cel.UintType}, [2]*cel.Type{cel.UintType, d})
	var opts []cel.EnvOption
	opts = append(opts, cel.Types(DecimalType))
	decl := func(op, name string, out *cel.Type) cel.EnvOption {
		var ovs []cel.FunctionOpt
		ps := pairs
		if out == cel.BoolType {
			ps = ordered
		}
		for _, p := range ps {
			ovs = append(ovs, cel.Overload(name+"_"+typeSuffix(p[0])+"_"+typeSuffix(p[1]), []*cel.Type{p[0], p[1]}, out))
		}
		return cel.Function(op, ovs...)
	}
	opts = append(opts,
		decl(operators.Add, "add", d), decl(operators.Subtract, "subtract", d), decl(operators.Multiply, "multiply", d),
		decl(operators.Less, "less", cel.BoolType), decl(operators.LessEquals, "less_equals", cel.BoolType),
		decl(operators.Greater, "greater", cel.BoolType), decl(operators.GreaterEquals, "greater_equals", cel.BoolType),
		cel.Function(operators.Negate, cel.Overload("negate_decimal", []*cel.Type{d}, d)),
	)
	bin := func(name string, fn func(a, b ref.Val) ref.Val) cel.EnvOption {
		return cel.Function(name, cel.Overload(name, []*cel.Type{cel.DynType, cel.DynType}, cel.DynType, cel.BinaryBinding(fn)))
	}
	for _, op := range []string{operators.Add, operators.Subtract, operators.Multiply} {
		opts = append(opts, bin(privateFns[op], decArith(op)))
	}
	for _, op := range []string{operators.Less, operators.LessEquals, operators.Greater, operators.GreaterEquals} {
		opts = append(opts, bin(privateFns[op], decCompare(op)))
	}
	opts = append(opts,
		bin(privateFns[operators.Equals], decEqual), bin(privateFns[operators.NotEquals], decNotEqual),
		bin(privateFns[operators.In], decIn),
		cel.Function(privateFns[operators.Negate], cel.Overload(privateFns[operators.Negate], []*cel.Type{cel.DynType}, cel.DynType, cel.UnaryBinding(decNeg))),
		// A decimal literal, before the rewrite folds it into a constant.
		cel.Function(decLitFn, cel.Overload(decLitFn, []*cel.Type{cel.StringType}, d, cel.UnaryBinding(func(v ref.Val) ref.Val {
			s, _ := v.(types.String)
			return decResult(decimal.Parse(string(s)))
		}))),
		// A literal-only subtree in the first pass (never evaluated).
		cel.Function(placeholderFn, cel.Overload(placeholderFn, []*cel.Type{cel.IntType}, cel.DynType)),
		cel.Function("decimal",
			cel.Overload("decimal_decimal", []*cel.Type{d}, d, cel.UnaryBinding(func(v ref.Val) ref.Val { return v })),
			cel.Overload("int_to_decimal", []*cel.Type{i}, d, cel.UnaryBinding(convDec)),
			cel.Overload("double_to_decimal", []*cel.Type{x}, d, cel.UnaryBinding(convDec)),
			cel.Overload("string_to_decimal", []*cel.Type{cel.StringType}, d, cel.UnaryBinding(func(v ref.Val) ref.Val {
				s, _ := v.(types.String)
				return decResult(decimal.Parse(string(s)))
			})),
		),
		cel.Function(overloads.TypeConvertDouble, cel.Overload("decimal_to_double", []*cel.Type{d}, x, cel.UnaryBinding(func(v ref.Val) ref.Val {
			return v.ConvertToType(types.DoubleType)
		}))),
		cel.Function(overloads.TypeConvertInt, cel.Overload("decimal_to_int", []*cel.Type{d}, i, cel.UnaryBinding(func(v ref.Val) ref.Val {
			return v.ConvertToType(types.IntType)
		}))),
		cel.Function(overloads.TypeConvertString, cel.Overload("decimal_to_string", []*cel.Type{d}, cel.StringType, cel.UnaryBinding(func(v ref.Val) ref.Val {
			return v.ConvertToType(types.StringType)
		}))),
		cel.Function("math.abs", cel.Overload("math_abs_decimal", []*cel.Type{d}, d, cel.UnaryBinding(func(v ref.Val) ref.Val {
			dv, _ := v.(decVal)
			return decVal{dv.d.Abs()}
		}))),
		cel.Function("math.sign", cel.Overload("math_sign_decimal", []*cel.Type{d}, d, cel.UnaryBinding(func(v ref.Val) ref.Val {
			dv, _ := v.(decVal)
			return decVal{decimal.FromInt(int64(dv.d.Sign()))}
		}))),
	)
	round := func(args ...ref.Val) ref.Val {
		v, e := toDec(args[0])
		if e != nil {
			return e
		}
		n, mode, e := placesMode(args[1:])
		if e != nil {
			return e
		}
		return decResult(v.Round(n, mode))
	}
	divide := func(args ...ref.Val) ref.Val {
		a, e := toDec(args[0])
		if e != nil {
			return e
		}
		b, e := toDec(args[1])
		if e != nil {
			return e
		}
		n, mode, e := placesMode(args[2:])
		if e != nil {
			return e
		}
		return decResult(a.Div(b, n, mode))
	}
	var rov, dov []cel.FunctionOpt
	for _, a := range []*cel.Type{d, i} {
		rov = append(rov,
			cel.Overload("decimals_round_"+typeSuffix(a), []*cel.Type{a, i}, d, cel.FunctionBinding(round)),
			cel.Overload("decimals_round_"+typeSuffix(a)+"_mode", []*cel.Type{a, i, cel.StringType}, d, cel.FunctionBinding(round)))
		for _, b := range []*cel.Type{d, i} {
			dov = append(dov,
				cel.Overload("decimals_divide_"+typeSuffix(a)+"_"+typeSuffix(b), []*cel.Type{a, b, i}, d, cel.FunctionBinding(divide)),
				cel.Overload("decimals_divide_"+typeSuffix(a)+"_"+typeSuffix(b)+"_mode", []*cel.Type{a, b, i, cel.StringType}, d, cel.FunctionBinding(divide)))
		}
	}
	opts = append(opts, cel.Function(RoundFn, rov...), cel.Function(DivideFn, dov...))
	opts = append(opts, cel.Function("sum",
		cel.MemberOverload("list_decimal_sum", []*cel.Type{cel.ListType(d)}, d, cel.UnaryBinding(func(arg ref.Val) ref.Val {
			l, ok := arg.(traits.Lister)
			if !ok {
				return types.NewErr("sum() needs a list")
			}
			acc := decimal.Zero
			for it := l.Iterator(); it.HasNext() == types.True; {
				v, e := toDec(it.Next())
				if e != nil {
					return e
				}
				var err error
				if acc, err = acc.Add(v); err != nil {
					return types.NewErr("%v", err)
				}
			}
			return decVal{acc}
		}))))
	return opts
}

// The decimals library's functions.
const (
	RoundFn  = "decimals.round"
	DivideFn = "decimals.divide"
)

const (
	decLitFn      = "@dec.lit"
	placeholderFn = "@dec.placeholder"
)

func typeSuffix(t *cel.Type) string {
	switch t {
	case DecimalType:
		return "decimal"
	case cel.IntType:
		return "int"
	case cel.UintType:
		return "uint"
	}
	return "double"
}

func convDec(v ref.Val) ref.Val {
	d, e := toDec(v)
	if e != nil {
		return e
	}
	return decVal{d}
}

func placesMode(args []ref.Val) (int, decimal.Mode, ref.Val) {
	n, ok := args[0].(types.Int)
	if !ok {
		return 0, 0, types.NewErr("decimal places must be an int")
	}
	mode := decimal.HalfUp
	if len(args) > 1 {
		s, _ := args[1].(types.String)
		m, ok := decimal.ParseMode(string(s))
		if !ok {
			return 0, 0, types.NewErr("rounding mode %q: one of %s", string(s), strings.Join(decimal.Modes(), ", "))
		}
		mode = m
	}
	return int(n), mode, nil
}

// numericOps are the operators a literal-only subtree is made of.
var numericOps = []string{operators.Add, operators.Subtract, operators.Multiply, operators.Divide, operators.Modulo, operators.Negate}

// literalOnly reports whether e is made of numeric literals and numeric
// operators only, and whether it holds a fractional (double) literal.
func literalOnly(e ast.Expr) (only, fractional bool) {
	switch e.Kind() {
	case ast.LiteralKind:
		switch e.AsLiteral().(type) {
		case types.Double:
			return true, true
		case types.Int, types.Uint:
			return true, false
		}
		return false, false
	case ast.CallKind:
		c := e.AsCall()
		if c.IsMemberFunction() || !slices.Contains(numericOps, c.FunctionName()) {
			return false, false
		}
		for _, a := range c.Args() {
			o, f := literalOnly(a)
			if !o {
				return false, false
			}
			fractional = fractional || f
		}
		return true, fractional
	}
	return false, false
}

// literalRoots lists the maximal literal-only subtrees with a fractional
// literal, by id, in pre-order.
func literalRoots(root ast.Expr) []ast.Expr {
	var out []ast.Expr
	var walk func(e ast.Expr)
	walk = func(e ast.Expr) {
		if only, frac := literalOnly(e); only {
			if frac {
				out = append(out, e)
			}
			return
		}
		for _, c := range children(e) {
			walk(c)
		}
	}
	walk(root)
	return out
}

// children are an expression's direct sub-expressions.
func children(e ast.Expr) []ast.Expr {
	switch e.Kind() {
	case ast.CallKind:
		c := e.AsCall()
		var out []ast.Expr
		if c.IsMemberFunction() {
			out = append(out, c.Target())
		}
		return append(out, c.Args()...)
	case ast.ListKind:
		return e.AsList().Elements()
	case ast.MapKind:
		var out []ast.Expr
		for _, en := range e.AsMap().Entries() {
			me := en.AsMapEntry()
			out = append(out, me.Key(), me.Value())
		}
		return out
	case ast.StructKind:
		var out []ast.Expr
		for _, f := range e.AsStruct().Fields() {
			out = append(out, f.AsStructField().Value())
		}
		return out
	case ast.SelectKind:
		return []ast.Expr{e.AsSelect().Operand()}
	case ast.ComprehensionKind:
		c := e.AsComprehension()
		return []ast.Expr{c.IterRange(), c.AccuInit(), c.LoopCondition(), c.LoopStep(), c.Result()}
	}
	return nil
}

// parents maps each expression id to its parent.
func parents(root ast.Expr) map[int64]ast.Expr {
	out := map[int64]ast.Expr{}
	var walk func(e ast.Expr)
	walk = func(e ast.Expr) {
		for _, c := range children(e) {
			out[c.ID()] = e
			walk(c)
		}
	}
	walk(root)
	return out
}

// decimalCapable are the functions whose arguments may be decimals.
var decimalCapable = []string{"decimal", RoundFn, DivideFn, "math.abs", "math.sign",
	overloads.TypeConvertInt, overloads.TypeConvertDouble, overloads.TypeConvertString, overloads.TypeConvertDyn, "sum"}

// literalTypes decides, for each literal-only root (a placeholder in the
// first pass's checked AST), whether it is a double (it meets a double)
// or a decimal: expected-type propagation through operators, lists, in,
// ?: and function arguments (project-format.md, Exact decimals).
func literalTypes(checked *ast.AST, ph map[int64]bool, rootWant *types.Type) map[int64]bool {
	lc := litCtx{checked: checked, par: parents(checked.Expr()), ph: ph, rootWant: rootWant}
	out := map[int64]bool{}
	for id := range ph {
		out[id] = lc.wantDouble(placeholderExpr(checked.Expr(), id), 0)
	}
	return out
}

// litCtx is the first pass's checked AST, read for literal typing.
type litCtx struct {
	checked  *ast.AST
	par      map[int64]ast.Expr
	ph       map[int64]bool
	rootWant *types.Type
}

func isDoubleType(t *types.Type) bool { return t != nil && t.IsExactType(types.DoubleType) }

func isListDouble(t *types.Type) bool {
	return t != nil && t.Kind() == types.ListKind && isDoubleType(t.Parameters()[0])
}

// known is e's type, nil when it is a placeholder or dyn. The first pass
// types a placeholder dyn, which hides a double behind what it reaches,
// so known looks through: an operator, a ?: branch, a function whose
// result follows its argument (math.abs, sum, dyn) over a double is a
// double although the first pass typed it dyn (x + 0.1, b ? 0.5 : x,
// math.abs(x - 0.25), math.greatest(x, 0.5)); a list + a list of doubles
// is one; a map or filter is a list of its body's type; a comprehension's
// variable is its range's element.
func (lc litCtx) known(e ast.Expr) *types.Type {
	return lc.knownAt(e, 0)
}

func (lc litCtx) knownAt(e ast.Expr, depth int) *types.Type {
	if lc.ph[e.ID()] || depth > MaxNesting*2 {
		return nil
	}
	t := lc.checked.GetType(e.ID())
	if t != nil && !t.IsExactType(types.DynType) && !hasDyn(t) {
		return t
	}
	switch e.Kind() {
	case ast.IdentKind:
		return lc.binderType(e, depth)
	case ast.ComprehensionKind:
		return lc.comprehensionType(e, depth)
	case ast.ListKind:
		for _, el := range e.AsList().Elements() {
			if et := lc.knownAt(el, depth+1); et != nil {
				return types.NewListType(et)
			}
		}
		return nil
	case ast.CallKind:
	default:
		return nil
	}
	c := e.AsCall()
	fn := c.FunctionName()
	args := children(e)
	switch {
	case fn == operators.Conditional:
		args = c.Args()[1:]
	case fn == operators.Add:
		for _, a := range args {
			if at := lc.knownAt(a, depth+1); at != nil && at.Kind() == types.ListKind {
				return at
			}
		}
	case slices.Contains(numericOps, fn), fn == "math.abs", fn == "math.sign", fn == "sum", fn == overloads.TypeConvertDyn:
	case slices.Contains(decimalCapable, fn):
		return nil
	}
	for _, a := range args {
		at := lc.knownAt(a, depth+1)
		if isDoubleType(at) || fn == "sum" && isListDouble(at) {
			return types.DoubleType
		}
	}
	return nil
}

func hasDyn(t *types.Type) bool {
	for _, p := range t.Parameters() {
		if p.IsExactType(types.DynType) || hasDyn(p) {
			return true
		}
	}
	return false
}

// binderType is a comprehension variable's type, its range's element, or
// nil when e is no comprehension's variable.
func (lc litCtx) binderType(e ast.Expr, depth int) *types.Type {
	name := e.AsIdent()
	child := e
	for p, ok := lc.par[e.ID()]; ok; p, ok = lc.par[p.ID()] {
		if p.Kind() == ast.ComprehensionKind {
			c := p.AsComprehension()
			if c.IterRange().ID() != child.ID() && c.IterVar() == name {
				if rt := lc.knownAt(c.IterRange(), depth+1); rt != nil && rt.Kind() == types.ListKind {
					return rt.Parameters()[0]
				}
				return nil
			}
		}
		child = p
	}
	return nil
}

// comprehensionType is a map's or filter's list type from its body (the
// loop step accu + [body], under a filter's or a map's condition).
func (lc litCtx) comprehensionType(e ast.Expr, depth int) *types.Type {
	step := e.AsComprehension().LoopStep()
	if step.Kind() == ast.CallKind && step.AsCall().FunctionName() == operators.Conditional && len(step.AsCall().Args()) == 3 {
		step = step.AsCall().Args()[1]
	}
	if step.Kind() != ast.CallKind || step.AsCall().FunctionName() != operators.Add || len(step.AsCall().Args()) != 2 {
		return nil
	}
	l := step.AsCall().Args()[1]
	if l.Kind() != ast.ListKind || len(l.AsList().Elements()) != 1 {
		return nil
	}
	if et := lc.knownAt(l.AsList().Elements()[0], depth+1); et != nil {
		return types.NewListType(et)
	}
	return nil
}

// firstKnown is the type of the first of es (but skip) whose type is known.
func (lc litCtx) firstKnown(es []ast.Expr, skip int64) *types.Type {
	for _, s := range es {
		if s.ID() == skip {
			continue
		}
		if t := lc.known(s); t != nil {
			return t
		}
	}
	return nil
}

// wantDouble reports whether the literal-only e meets a double.
func (lc litCtx) wantDouble(e ast.Expr, depth int) bool {
	if depth > MaxNesting*2 {
		return false
	}
	p, ok := lc.par[e.ID()]
	if !ok {
		return isDoubleType(lc.rootWant)
	}
	switch p.Kind() {
	case ast.ListKind:
		if t := lc.firstKnown(p.AsList().Elements(), e.ID()); t != nil {
			return isDoubleType(t)
		}
		return lc.listWantsDouble(p, depth)
	case ast.CallKind:
		return lc.argWantsDouble(p, e, depth)
	}
	return false
}

// listWantsDouble is the context of a list of literals only: the left of
// the in it is the right of, or the list it equals.
func (lc litCtx) listWantsDouble(l ast.Expr, depth int) bool {
	pp, ok := lc.par[l.ID()]
	if !ok || pp.Kind() != ast.CallKind {
		return false
	}
	args := pp.AsCall().Args()
	switch pp.AsCall().FunctionName() {
	case operators.In:
		if len(args) == 2 && args[1].ID() == l.ID() {
			if t := lc.known(args[0]); t != nil {
				return isDoubleType(t)
			}
			return lc.ph[args[0].ID()] && lc.wantDouble(args[0], depth+1)
		}
	case operators.Equals, operators.NotEquals, operators.Add:
		if isListDouble(lc.firstKnown(args, l.ID())) {
			return true
		}
		// A list joined to another, or compared with one, that meets a
		// double ([2.5] in xs + [2.5] == …, or both literal lists).
		return pp.AsCall().FunctionName() == operators.Add && lc.wantDouble(pp, depth+1)
	}
	return false
}

// argWantsDouble is the context of e, an argument of the call p.
func (lc litCtx) argWantsDouble(p, e ast.Expr, depth int) bool {
	c := p.AsCall()
	args := c.Args()
	var others []ast.Expr
	if c.IsMemberFunction() {
		others = append(others, c.Target())
	}
	for _, a := range args {
		if a.ID() != e.ID() {
			others = append(others, a)
		}
	}
	switch fn := c.FunctionName(); fn {
	case operators.Conditional:
		if len(args) == 3 && args[0].ID() == e.ID() {
			return false
		}
		if t := lc.firstKnown(args[1:], e.ID()); t != nil {
			return isDoubleType(t)
		}
		return lc.wantDouble(p, depth+1)
	case operators.In:
		return len(args) == 2 && args[0].ID() == e.ID() && isListDouble(lc.known(args[1]))
	case operators.Add, operators.Subtract, operators.Multiply, operators.Divide, operators.Modulo,
		operators.Less, operators.LessEquals, operators.Greater, operators.GreaterEquals,
		operators.Equals, operators.NotEquals:
		return isDoubleType(lc.firstKnown(others, -1))
	default:
		for _, o := range others {
			if isDoubleType(lc.known(o)) {
				return true
			}
		}
		return !slices.Contains(decimalCapable, fn)
	}
}

func placeholderExpr(root ast.Expr, id int64) ast.Expr {
	var found ast.Expr
	var walk func(e ast.Expr)
	walk = func(e ast.Expr) {
		if found != nil {
			return
		}
		if e.ID() == id {
			found = e
			return
		}
		for _, c := range children(e) {
			walk(c)
		}
	}
	walk(root)
	return found
}

// literalText is a double literal's decimal text, recovered from the
// source (the parser's double has lost it). CEL's offsets count code
// points, and a literal's range starts at its first character: a minus
// the parser folded in (`- 0.5`, `-\t0.5`, a comment between) and then
// the number's token, read to its end (the range's stop is not reliable).
// Text that cannot be recovered is an error, never the double's rounding.
func literalText(src []rune, info *ast.SourceInfo, e ast.Expr) (decimal.Decimal, error) {
	dv, _ := e.AsLiteral().(types.Double)
	f := float64(dv)
	r, ok := info.GetOffsetRange(e.ID())
	if !ok || r.Start < 0 || int(r.Start) >= len(src) {
		return decimal.Zero, fmt.Errorf("the literal %v: its text is not in the expression", f)
	}
	text, ok := numberToken(src[r.Start:])
	if !ok {
		return decimal.Zero, fmt.Errorf("the literal %v: its text cannot be read", f)
	}
	d, err := decimal.Parse(text)
	if err != nil {
		return decimal.Zero, fmt.Errorf("the literal %s: %w", text, err)
	}
	if d.Float64() != f {
		return decimal.Zero, fmt.Errorf("the literal %s: its text does not read as the number %v", text, f)
	}
	return d, nil
}

// numberToken reads a float literal at the start of s: an optional minus,
// whitespace and // comments after it, then digits, a point, digits and
// an exponent.
func numberToken(s []rune) (string, bool) {
	var b strings.Builder
	i := 0
	if i < len(s) && s[i] == '-' {
		b.WriteRune('-')
		i++
		for i < len(s) {
			switch {
			case unicode.IsSpace(s[i]):
				i++
			case s[i] == '/' && i+1 < len(s) && s[i+1] == '/':
				for i < len(s) && s[i] != '\n' {
					i++
				}
			default:
				goto number
			}
		}
	}
number:
	start := i
	digitsAt := func() {
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			i++
		}
	}
	digitsAt()
	if i < len(s) && s[i] == '.' {
		i++
		digitsAt()
	}
	if i < len(s) && (s[i] == 'e' || s[i] == 'E') {
		i++
		if i < len(s) && (s[i] == '+' || s[i] == '-') {
			i++
		}
		digitsAt()
	}
	if i == start {
		return "", false
	}
	b.WriteString(string(s[start:i]))
	return b.String(), true
}

// rewriteLiterals replaces each double literal under e with a decimal
// literal call, @dec.lit("text").
func rewriteLiterals(src []rune, a *ast.AST, e ast.Expr, next *int64) error {
	fac := ast.NewExprFactory()
	var err error
	var walk func(x ast.Expr)
	walk = func(x ast.Expr) {
		if err != nil {
			return
		}
		if x.Kind() == ast.LiteralKind {
			if _, ok := x.AsLiteral().(types.Double); ok {
				var d decimal.Decimal
				if d, err = literalText(src, a.SourceInfo(), x); err != nil {
					return
				}
				*next++
				x.SetKindCase(fac.NewCall(x.ID(), decLitFn, fac.NewLiteral(*next, types.String(d.String()))))
			}
			return
		}
		for _, c := range children(x) {
			walk(c)
		}
	}
	walk(e)
	return err
}

// checkDecimals type-checks src in env with the literal rule. An
// expression in which no decimal appears and which reads a double (a
// number field, double(…), a math result) is checked as before this type
// existed, every literal a double, so an existing rule on numbers keeps
// its meaning whatever its shape. Any other goes through two passes: a
// first with each literal-only subtree as a placeholder settles which are
// decimals; a second checks the source with those literals as decimals.
// rootWant is the type an effect's value is assigned to (nil for a rule
// or guard).
func checkDecimals(env *cel.Env, src string, rootWant *types.Type) (*cel.Ast, *cel.Issues, error) {
	parsed, iss := env.Parse(src)
	if iss != nil && iss.Err() != nil {
		return nil, iss, nil
	}
	roots := literalRoots(parsed.NativeRep().Expr())
	if len(roots) == 0 {
		return checkRewrite(env, parsed)
	}
	if !IsDecimalType(rootWant) {
		if plain, ok, err := checkPlain(env, parsed, roots); ok || err != nil {
			return plain, nil, err
		}
		if parsed, iss = env.Parse(src); iss != nil && iss.Err() != nil {
			return nil, iss, nil
		}
		roots = literalRoots(parsed.NativeRep().Expr())
	}
	decimals, firstIss := decimalLiterals(env, parsed, roots, rootWant)
	parsed, iss = env.Parse(src)
	if iss != nil && iss.Err() != nil {
		return nil, iss, nil
	}
	next := ast.MaxID(parsed.NativeRep())
	for _, r := range literalRoots(parsed.NativeRep().Expr()) {
		if decimals == nil || decimals[r.ID()] {
			if err := rewriteLiterals([]rune(src), parsed.NativeRep(), r, &next); err != nil {
				return nil, nil, err
			}
		}
	}
	checked, iss, err := checkRewrite(env, parsed)
	if decimals == nil && iss != nil && iss.Err() != nil && !sameFirstError(iss, firstIss) {
		// The first pass's error is the expression's own; at the same
		// place, the decimal pass words it with the literals' types.
		return nil, firstIss, nil
	}
	return checked, iss, err
}

// sameFirstError reports whether two checks' first errors are at one
// place.
func sameFirstError(a, b *cel.Issues) bool {
	ea, eb := a.Errors(), b.Errors()
	return len(ea) > 0 && len(eb) > 0 && ea[0].Location.Line() == eb[0].Location.Line() && ea[0].Location.Column() == eb[0].Location.Column()
}

// checkPlain checks parsed with every literal a double, and keeps the
// result (ok) when no decimal appears in it and it reads a double.
func checkPlain(env *cel.Env, parsed *cel.Ast, roots []ast.Expr) (*cel.Ast, bool, error) {
	plain, iss := env.Check(parsed)
	if iss != nil && iss.Err() != nil || mentionsDecimal(plain.NativeRep()) || readsDyn(plain.NativeRep()) ||
		!readsDouble(plain.NativeRep(), roots) {
		return nil, false, nil
	}
	if err := rewriteDecimalCalls(plain.NativeRep()); err != nil {
		return nil, false, err
	}
	return plain, true, nil
}

// decimalLiterals is the first pass: each literal-only root a placeholder,
// checked, and the ids of the roots that are decimals. When it fails, nil
// and its issues: the placeholders are dyn, so its errors do not depend on
// how the literals are typed (an undeclared name), and are reported unless
// the literals as decimals check (a placeholder is looser than a literal,
// but some functions take no dyn list).
func decimalLiterals(env *cel.Env, parsed *cel.Ast, roots []ast.Expr, rootWant *types.Type) (map[int64]bool, *cel.Issues) {
	next := ast.MaxID(parsed.NativeRep())
	fac := ast.NewExprFactory()
	ph := map[int64]bool{}
	for _, r := range roots {
		ph[r.ID()] = true
		next++
		r.SetKindCase(fac.NewCall(r.ID(), placeholderFn, fac.NewLiteral(next, types.Int(next))))
	}
	first, iss := env.Check(parsed)
	if iss != nil && iss.Err() != nil {
		return nil, iss
	}
	decimals := map[int64]bool{}
	for id, dbl := range literalTypes(first.NativeRep(), ph, rootWant) {
		if !dbl {
			decimals[id] = true
		}
	}
	return decimals, nil
}

// checkRewrite checks a parsed expression and rewrites its decimal calls.
func checkRewrite(env *cel.Env, parsed *cel.Ast) (*cel.Ast, *cel.Issues, error) {
	checked, iss := env.Check(parsed)
	if iss != nil && iss.Err() != nil {
		return nil, iss, nil
	}
	if err := rewriteDecimalCalls(checked.NativeRep()); err != nil {
		return nil, nil, err
	}
	return checked, nil, nil
}

// readsDyn reports whether a checked AST reads a variable or field of a
// type that is or holds dyn: it may hold a decimal at run time (v == 0.5
// with v a decimal under dyn), so its literals follow the decimal rule. A
// dyn(…) call is not one: its argument's type is known.
func readsDyn(a *ast.AST) bool {
	found := false
	ast.PreOrderVisit(a.Expr(), ast.NewExprVisitor(func(e ast.Expr) {
		if found || e.Kind() != ast.IdentKind && e.Kind() != ast.SelectKind {
			return
		}
		if t := a.GetType(e.ID()); t != nil && (t.IsExactType(types.DynType) || hasDyn(t)) {
			found = true
		}
	}))
	return found
}

// mentionsDecimal reports whether any expression of a checked AST is of a
// type that is or holds a decimal.
func mentionsDecimal(a *ast.AST) bool {
	found := false
	ast.PreOrderVisit(a.Expr(), ast.NewExprVisitor(func(e ast.Expr) {
		if !found && holdsDecimal(a.GetType(e.ID()), 0) {
			found = true
		}
	}))
	return found
}

func holdsDecimal(t *types.Type, depth int) bool {
	if t == nil || depth > maxEqualDepth {
		return false
	}
	if t.IsExactType(DecimalType) {
		return true
	}
	return slices.ContainsFunc(t.Parameters(), func(p *types.Type) bool { return holdsDecimal(p, depth+1) })
}

// readsDouble reports whether a checked AST reads a double: a variable
// or field of a double type (or a list or map of them), a function's
// double result (double(i), math.sqrt), or a comprehension's variable
// over such a range; not one of its literals, nor what only they make
// ((b ? 0.5 : 1.5), [0.5, 1.5].exists(a, …)).
func readsDouble(a *ast.AST, roots []ast.Expr) bool {
	rd := doubleReader{a: a, skip: map[int64]bool{}}
	for _, r := range roots {
		rd.skip[r.ID()] = true
	}
	return rd.reads(a.Expr(), nil, 0)
}

type doubleReader struct {
	a    *ast.AST
	skip map[int64]bool
}

// followsArg are the functions whose result is a double only of a double.
var followsArg = []string{"sum", "math.abs", "math.sign", overloads.TypeConvertDyn}

func (rd doubleReader) reads(e ast.Expr, binders map[string]bool, depth int) bool {
	if rd.skip[e.ID()] || depth > MaxNesting*4 {
		return false
	}
	switch e.Kind() {
	case ast.LiteralKind:
		return false
	case ast.IdentKind:
		if d, ok := binders[e.AsIdent()]; ok {
			return d
		}
		return holdsDouble(rd.a.GetType(e.ID()), 0)
	case ast.SelectKind:
		return holdsDouble(rd.a.GetType(e.ID()), 0) || rd.reads(e.AsSelect().Operand(), binders, depth+1)
	case ast.ComprehensionKind:
		return rd.comprehension(e.AsComprehension(), binders, depth)
	case ast.CallKind:
		// A function's double result is read, unless it follows its
		// argument (sum, math.abs: a double only of a double).
		if fn := e.AsCall().FunctionName(); !strings.HasPrefix(fn, "_") && !strings.HasPrefix(fn, "@") &&
			!slices.Contains(followsArg, fn) && holdsDouble(rd.a.GetType(e.ID()), 0) {
			return true
		}
	}
	return slices.ContainsFunc(children(e), func(c ast.Expr) bool { return rd.reads(c, binders, depth+1) })
}

func (rd doubleReader) comprehension(c ast.ComprehensionExpr, binders map[string]bool, depth int) bool {
	r := rd.reads(c.IterRange(), binders, depth+1)
	if r {
		return true
	}
	inner := maps.Clone(binders)
	if inner == nil {
		inner = map[string]bool{}
	}
	inner[c.IterVar()] = false
	if c.HasIterVar2() {
		inner[c.IterVar2()] = false
	}
	inner[c.AccuVar()] = false
	return slices.ContainsFunc([]ast.Expr{c.AccuInit(), c.LoopCondition(), c.LoopStep(), c.Result()},
		func(x ast.Expr) bool { return rd.reads(x, inner, depth+1) })
}

func holdsDouble(t *types.Type, depth int) bool {
	if t == nil || depth > maxEqualDepth {
		return false
	}
	if t.IsExactType(types.DoubleType) {
		return true
	}
	return slices.ContainsFunc(t.Parameters(), func(p *types.Type) bool { return holdsDouble(p, depth+1) })
}

// rewriteDecimalCalls rewrites each operator call that a decimal or a dyn
// operand reaches into its private function, folds decimal literals into
// constants, and refuses what the checker cannot see: decimals' places
// and modes that are not literals, a decimal under dyn compared with
// another number.
func rewriteDecimalCalls(a *ast.AST) error {
	var err error
	var walk func(e ast.Expr)
	walk = func(e ast.Expr) {
		for _, c := range children(e) {
			walk(c)
		}
		if err != nil || e.Kind() != ast.CallKind {
			return
		}
		switch fn := e.AsCall().FunctionName(); fn {
		case decLitFn:
			err = foldDecimalLiteral(a, e)
		case RoundFn, DivideFn:
			err = checkRoundingArgs(fn, e.AsCall().Args())
		default:
			err = rewriteOperator(a, e)
		}
	}
	walk(a.Expr())
	return err
}

// foldDecimalLiteral replaces @dec.lit("text") with its constant.
func foldDecimalLiteral(a *ast.AST, e ast.Expr) error {
	s, _ := e.AsCall().Args()[0].AsLiteral().(types.String)
	d, err := decimal.Parse(string(s))
	if err != nil {
		return err
	}
	e.SetKindCase(ast.NewExprFactory().NewLiteral(e.ID(), decVal{d}))
	a.SetReference(e.ID(), nil)
	return nil
}

// checkRoundingArgs refuses places and a mode that are not literals in
// range: the translators and the reader need them fixed by the text.
func checkRoundingArgs(fn string, args []ast.Expr) error {
	at := 1
	if fn == DivideFn {
		at = 2
	}
	if len(args) <= at {
		return nil
	}
	n, ok := args[at].AsLiteral().(types.Int)
	if args[at].Kind() != ast.LiteralKind || !ok || n < 0 || n > decimal.MaxRoundPlaces {
		return fmt.Errorf("%s: the places must be an int literal from 0 to %d", fn, decimal.MaxRoundPlaces)
	}
	if len(args) <= at+1 {
		return nil
	}
	ms, ok := args[at+1].AsLiteral().(types.String)
	if args[at+1].Kind() != ast.LiteralKind || !ok {
		return fmt.Errorf("%s: the rounding mode must be a string literal, one of %s", fn, strings.Join(decimal.Modes(), ", "))
	}
	if _, ok := decimal.ParseMode(string(ms)); !ok {
		return fmt.Errorf("%s: rounding mode %q: one of %s", fn, string(ms), strings.Join(decimal.Modes(), ", "))
	}
	return nil
}

// rewriteOperator rewrites an operator call that a decimal or a dyn
// operand reaches into its private function.
func rewriteOperator(a *ast.AST, e ast.Expr) error {
	c := e.AsCall()
	private, ok := privateFns[c.FunctionName()]
	if !ok || c.IsMemberFunction() {
		return nil
	}
	args := c.Args()
	if !slices.ContainsFunc(args, func(x ast.Expr) bool { return decOrDyn(a.GetType(x.ID())) }) {
		return nil
	}
	if fn := c.FunctionName(); fn == operators.Equals || fn == operators.NotEquals || fn == operators.In {
		if err := dynDecimalMix(a, args); err != nil {
			return err
		}
	}
	e.SetKindCase(ast.NewExprFactory().NewCall(e.ID(), private, args...))
	a.SetReference(e.ID(), ast.NewFunctionReference(private))
	return nil
}

// decOrDyn reports whether t is a decimal, a dyn, or a list or map that
// may hold one (at any depth).
func decOrDyn(t *types.Type) bool {
	return decOrDynAt(t, 0)
}

func decOrDynAt(t *types.Type, depth int) bool {
	if t == nil || depth > maxEqualDepth {
		return false
	}
	switch t.Kind() {
	case types.ListKind, types.MapKind:
		return slices.ContainsFunc(t.Parameters(), func(p *types.Type) bool { return decOrDynAt(p, depth+1) })
	}
	return t.IsExactType(DecimalType) || t.IsExactType(types.DynType)
}

// dynDecimalMix refuses dyn(d) == x where d is a decimal and x another
// number: at run time it would be an error, so it is one at check time.
func dynDecimalMix(a *ast.AST, args []ast.Expr) error {
	if len(args) != 2 {
		return nil
	}
	inner := func(e ast.Expr) *types.Type {
		if e.Kind() == ast.CallKind && e.AsCall().FunctionName() == overloads.TypeConvertDyn && len(e.AsCall().Args()) == 1 {
			return a.GetType(e.AsCall().Args()[0].ID())
		}
		return a.GetType(e.ID())
	}
	num := func(t *types.Type) bool { return t != nil && t.IsExactType(types.DoubleType) }
	l, r := inner(args[0]), inner(args[1])
	if l != nil && r != nil && (l.IsExactType(DecimalType) && num(r) || r.IsExactType(DecimalType) && num(l)) {
		return fmt.Errorf("a decimal compares only with a decimal, not a double, also under dyn(): write decimal(x)")
	}
	return nil
}

// Places reports, for translators, whether a checked AST's literal is a
// decimal, and its value.
func DecimalLiteral(v ref.Val) (decimal.Decimal, bool) {
	d, ok := v.(decVal)
	return d.d, ok
}

// IsDecimalType reports whether t is the decimal type.
func IsDecimalType(t *types.Type) bool { return t != nil && t.IsExactType(DecimalType) }

// decimalHint adds the rewrite a decimal type error needs to CEL's words.
func decimalHint(msg string) string {
	if !strings.Contains(msg, "decimal") {
		return msg
	}
	switch {
	case strings.Contains(msg, "'_/_'"), strings.Contains(msg, "'_%_'"):
		return msg + ": decimal division rounds, so it says how: decimals.divide(a, b, places[, mode])"
	case strings.Contains(msg, "'_==_'"), strings.Contains(msg, "'_!=_'"), strings.Contains(msg, "'@in'"):
		return msg + ": a decimal equals only a decimal: write decimal(x), or a literal such as 2.0"
	}
	return msg
}

// decimalCostTrackers price the calls whose work grows with their input
// in proportion to it, so the cost limit stops nested ones (a sum() of a
// thousand items inside a map over a thousand): a sum and an in by their
// list's items, an equality by the items of the containers it walks.
func decimalCostTrackers() []cost.TrackerOption {
	size := func(v ref.Val) uint64 {
		return elementCount(v, 0)
	}
	first := func(args []ref.Val, _ ref.Val) *uint64 {
		n := uint64(1)
		if len(args) > 0 {
			n += size(args[0])
		}
		return &n
	}
	second := func(args []ref.Val, _ ref.Val) *uint64 {
		n := uint64(1)
		if len(args) > 1 {
			n += size(args[1])
		}
		return &n
	}
	both := func(args []ref.Val, _ ref.Val) *uint64 {
		n := uint64(1)
		for _, a := range args {
			n += size(a)
		}
		return &n
	}
	return []cost.TrackerOption{
		cost.OverloadTracker("list_decimal_sum", first),
		cost.OverloadTracker("list_int_sum", first),
		cost.OverloadTracker("list_double_sum", first),
		cost.OverloadTracker(privateFns[operators.In], second),
		cost.OverloadTracker(privateFns[operators.Equals], both),
		cost.OverloadTracker(privateFns[operators.NotEquals], both),
	}
}

// elementCount is how many items a list or map holds, nested ones too
// (bounded: a payload is bounded, and the count stops at a million).
func elementCount(v ref.Val, depth int) uint64 {
	if depth > maxEqualDepth {
		return 0
	}
	var n uint64
	var it traits.Iterator
	switch c := v.(type) {
	case traits.Lister:
		it = c.Iterator()
		for it.HasNext() == types.True && n < 1_000_000 {
			n += 1 + elementCount(it.Next(), depth+1)
		}
	case traits.Mapper:
		it = c.Iterator()
		for it.HasNext() == types.True && n < 1_000_000 {
			k := it.Next()
			x, _ := c.Find(k)
			n += 1 + elementCount(x, depth+1)
		}
	}
	return n
}
