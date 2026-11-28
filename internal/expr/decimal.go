package expr

import (
	"slices"
	"strings"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/cost"
	"cel.dev/cel-go/common/operators"
	"cel.dev/cel-go/common/overloads"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
	"cel.dev/cel-go/common/types/traits"

	"github.com/SandwichLabs/domainforge/internal/decimal"
)

// Exact decimals (project-behaviour.md, Exact decimals). A `decimal` field is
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
	if depth > MaxEqualDepth {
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
