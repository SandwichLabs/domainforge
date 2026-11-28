package expr

// The decimal value at run time: conversions, arithmetic, comparison, equality and membership.

import (
	"fmt"
	"reflect"

	"cel.dev/cel-go/common/operators"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
	"cel.dev/cel-go/common/types/traits"

	"github.com/SandwichLabs/domainforge/internal/decimal"
)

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

// MaxEqualDepth bounds decDeepEqual's nesting (a payload is at most 32
// levels deep).
const MaxEqualDepth = 64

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
	if depth > MaxEqualDepth {
		return types.NewErr("values nest more than %d levels deep", MaxEqualDepth)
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
