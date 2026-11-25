package gen

// CEL to TLA+: the builtins, conversions and arithmetic on integers, decimals and doubles, with rounding.

import (
	"math"
	"math/big"
	"slices"

	"cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/common/operators"
	"cel.dev/cel-go/common/types"

	"github.com/SandwichLabs/domainforge/internal/decimal"
	"github.com/SandwichLabs/domainforge/internal/expr"
)

// builtin translates size, int, double and sum.
func (t *tlaTr) builtin(e ast.Expr, fn string, args []ast.Expr) (string, string) {
	switch fn {
	case "size":
		if len(args) != 1 || t.typeOf(args[0]).Kind() != types.ListKind {
			return "", whyString
		}
		if !t.countOK[e.ID()] {
			t.countMeets()
		}
		x, why := t.value(args[0])
		if why != "" {
			return "", why
		}
		return "Len(" + x + ")", ""
	case "int":
		return t.toInt(args)
	case "decimal":
		return t.toDecimal(e, args)
	case "double":
		return t.toDouble(e, args)
	case "sum":
		x, why := t.sum(args)
		if k, ok := t.units[args[0].ID()]; ok && why == "" {
			t.units[e.ID()] = k
		}
		return x, why
	}
	return "", whyDyn
}

// toInt is int(x): an int as itself, a decimal truncated toward zero.
func (t *tlaTr) toInt(args []ast.Expr) (string, string) {
	if len(args) != 1 {
		return "", whyDyn
	}
	x, why := t.value(args[0])
	if why != "" {
		return "", why
	}
	switch numKind(t.typeOf(args[0])) {
	case numInt:
		return x, ""
	case numDec:
		if t.m.scale < 0 {
			return "", whyDecimal
		}
		t.arithmetic()
		switch k := t.k(args[0]); k {
		case 0:
			return x, ""
		case 1:
			return "TDiv(" + x + ", Scale)", ""
		default:
			return "TDiv(" + x + ", " + pow10(k*t.m.scale).String() + ")", ""
		}
	}
	return "", whyType(t.typeOf(args[0]))
}

// toDecimal is decimal(x): a string literal as its value, an int or a
// decimal exactly, a double on the grid (a whole number) as itself.
func (t *tlaTr) toDecimal(e ast.Expr, args []ast.Expr) (string, string) {
	if len(args) != 1 || t.m.scale < 0 {
		return "", whyDecimal
	}
	if sv, ok := args[0].AsLiteral().(types.String); ok && args[0].Kind() == ast.LiteralKind {
		d, err := decimal.Parse(string(sv))
		if err != nil {
			return "", whyDyn // CEL errs
		}
		return t.decimalLiteral(e, d)
	}
	x, why := t.value(args[0])
	if why != "" {
		return "", why
	}
	switch at := t.typeOf(args[0]); {
	case numKind(at) == numInt:
		t.units[e.ID()] = 0
		return x, ""
	case isDecimal(at):
		t.units[e.ID()] = t.k(args[0])
		return x, ""
	case at.Kind() == types.DoubleKind:
		// The shortest text of a whole double is that number; any other
		// double is not exact.
		if w, ok := t.whole[args[0].ID()]; ok {
			t.whole[e.ID()] = w
			return x, ""
		}
		return "", whyRounding
	}
	return "", whyType(t.typeOf(args[0]))
}

// toDouble is double(x): an int scaled, a decimal on the grid as itself.
func (t *tlaTr) toDouble(e ast.Expr, args []ast.Expr) (string, string) {
	if len(args) != 1 || t.m.scale < 0 {
		return "", whyDecimal
	}
	x, why := t.value(args[0])
	if why != "" {
		return "", why
	}
	switch numKind(t.typeOf(args[0])) {
	case numInt:
		t.whole[e.ID()] = x
		t.arithmetic()
		return "(" + paren(x) + " * Scale)", ""
	case numDec:
		if t.k(args[0]) != 1 {
			return "", whyRounding // finer than the grid doubles are written on
		}
		return x, ""
	}
	return "", whyType(t.typeOf(args[0]))
}

// sum translates <list>.sum() over integers or scaled decimals.
func (t *tlaTr) sum(args []ast.Expr) (string, string) {
	if len(args) != 1 {
		return "", whyDyn
	}
	ty := t.typeOf(args[0])
	if ty.Kind() != types.ListKind || len(ty.Parameters()) != 1 {
		return "", whyDyn
	}
	switch elem := ty.Parameters()[0]; {
	case numKind(elem) == numInt:
	case isDecimal(elem):
		if t.m.scale < 0 {
			return "", whyDecimal
		}
		if t.loose[args[0].ID()] {
			return "", whyRounding
		}
	case numKind(elem) == numDec:
		if t.m.scale < 0 {
			return "", whyDecimal
		}
		return "", whyRounding // a sum of doubles rounds at each step
	default:
		return "", whyDyn
	}
	t.arithmetic()
	x, why := t.value(args[0])
	if why != "" {
		return "", why
	}
	return "SumSeq(" + x + ")", ""
}

// numbers translates two numbers for a comparison: an integer beside a
// double is scaled.
func (t *tlaTr) numbers(a, b ast.Expr) (string, string, string) {
	if isTime(t.typeOf(a)) && isTime(t.typeOf(b)) {
		if !t.m.ticksOn() {
			return "", "", whyTime
		}
		x, why := t.value(a)
		if why != "" {
			return "", "", why
		}
		y, why := t.value(b)
		if why != "" {
			return "", "", why
		}
		return x, y, ""
	}
	ka, kb := numKind(t.typeOf(a)), numKind(t.typeOf(b))
	if ka == numNone || kb == numNone {
		k := t.typeOf(a)
		if ka != numNone {
			k = t.typeOf(b)
		}
		return "", "", whyType(k)
	}
	if (ka == numDec || kb == numDec) && t.m.scale < 0 {
		return "", "", whyDecimal
	}
	x, why := t.value(a)
	if why != "" {
		return "", "", why
	}
	y, why := t.value(b)
	if why != "" {
		return "", "", why
	}
	ua, ub := t.k(a), t.k(b)
	// A value explored only on the grid (loose) meets nothing finer: a
	// CEL value off the grid could, and the verdict would be trusted.
	if t.loose[a.ID()] && ub > ua || t.loose[b.ID()] && ua > ub {
		return "", "", whyRounding
	}
	if ua < ub {
		x = scaleBy(x, ub-ua)
		t.arithmetic()
		t.m.checkMagnitudeAt(t, a, ub)
	}
	if ub < ua {
		y = scaleBy(y, ua-ub)
		t.arithmetic()
		t.m.checkMagnitudeAt(t, b, ua)
	}
	t.meet(a, b)
	t.meet(b, a)
	return x, y, ""
}

// meet records a literal (lit, after folding a minus) in the units of
// the domain it is compared or combined with (other): a decimal beside an
// integer in integer units (the integers around it), an integer beside a
// decimal in units of the scale; through int(d), double(i) and a product
// with a literal factor, in the units of the operand inside.
func (t *tlaTr) meet(lit, other ast.Expr) {
	r, ok := t.litRat(lit)
	if !ok {
		return
	}
	if t.k(lit) > 1 {
		return // finer than the grid: rescaled, not a value of the domain
	}
	for depth := 0; depth < 4; depth++ {
		switch numKind(t.typeOf(other)) {
		case numInt:
			t.recordRat(r, 0)
		case numDec:
			if t.k(other) == 1 {
				t.recordRat(r, t.m.scale)
			}
		}
		if other.Kind() != ast.CallKind {
			return
		}
		c := other.AsCall()
		args := c.Args()
		if c.IsMemberFunction() {
			args = append([]ast.Expr{c.Target()}, args...)
		}
		fn := c.FunctionName()
		if op, ok := expr.PrivateOperator(fn); ok {
			fn = op
		}
		switch {
		case (fn == "int" || fn == "double" || fn == "decimal") && len(args) == 1:
			other = args[0]
		case fn == operators.Multiply && len(args) == 2:
			if k, ok := t.litRat(args[1]); ok && k.Sign() != 0 {
				r, other = new(big.Rat).Quo(r, k), args[0]
			} else if k, ok := t.litRat(args[0]); ok && k.Sign() != 0 {
				r, other = new(big.Rat).Quo(r, k), args[1]
			} else {
				return
			}
		default:
			return
		}
	}
}

// litRat is a numeric literal's value, with a minus folded in.
func (t *tlaTr) litRat(e ast.Expr) (*big.Rat, bool) {
	neg := false
	if e.Kind() == ast.CallKind && e.AsCall().FunctionName() == operators.Negate && len(e.AsCall().Args()) == 1 {
		neg, e = true, e.AsCall().Args()[0]
	}
	if e.Kind() != ast.LiteralKind {
		return nil, false
	}
	var r *big.Rat
	switch v := e.AsLiteral().(type) {
	case types.Int:
		r = big.NewRat(int64(v), 1)
	case types.Uint:
		if uint64(v) > math.MaxInt64 {
			return nil, false
		}
		r = big.NewRat(int64(v), 1)
	case types.Double:
		var ok bool
		if r, ok = decimalRat(float64(v)); !ok {
			return nil, false
		}
	default:
		d, ok := expr.DecimalLiteral(e.AsLiteral())
		if !ok {
			return nil, false
		}
		if r, ok = new(big.Rat).SetString(d.String()); !ok {
			return nil, false
		}
	}
	if neg {
		r.Neg(r)
	}
	return r, true
}

// recordRat records r in units of 10^-scale: itself when whole there,
// else the whole numbers on either side.
func (t *tlaTr) recordRat(r *big.Rat, scale int) {
	if scale < 0 {
		return
	}
	x := new(big.Rat).Mul(r, new(big.Rat).SetInt(pow10(scale)))
	q := new(big.Int).Quo(x.Num(), x.Denom())
	if !q.IsInt64() || !tlcRange(q.Int64()) {
		if l := "the literal " + x.FloatString(0); !slices.Contains(t.m.outRange, l) {
			t.m.outRange = append(t.m.outRange, l)
		}
		return
	}
	n := q.Int64()
	if x.IsInt() {
		t.nums = append(t.nums, n)
		return
	}
	t.nums = append(t.nums, n, n+int64(x.Sign()))
}

func (t *tlaTr) arith(e ast.Expr, fn string, args []ast.Expr) (string, string) {
	ty := t.typeOf(e)
	op := map[string]string{operators.Add: "+", operators.Subtract: "-", operators.Multiply: "*"}[fn]
	switch {
	case ty.Kind() == types.ListKind && fn == operators.Add:
		x, why := t.value(args[0])
		if why != "" {
			return "", why
		}
		y, why := t.value(args[1])
		if why != "" {
			return "", why
		}
		if decList(ty) > 0 {
			var k int
			if x, y, k, why = t.align(args[0], args[1], x, y); why != "" {
				return "", why
			}
			t.units[e.ID()] = k
		}
		return "(" + x + " \\o " + y + ")", ""
	case ty.Kind() == types.UintKind && fn == operators.Subtract:
		return "", whyUint // CEL errors below zero
	case isTime(ty) && op != "*":
		return t.timeArith(op, args)
	case numKind(ty) == numInt:
		t.arithmetic()
		x, y, why := t.numbers(args[0], args[1])
		if why != "" {
			return "", why
		}
		return "(" + x + " " + op + " " + y + ")", ""
	case isDecimal(ty):
		return t.decimalArith(e, op, args)
	case numKind(ty) == numDec:
		// CEL's doubles are binary floating point: 0.1 + 0.2 is not 0.3,
		// nor is 3.0 * 0.1. A sum, difference or product is exact only
		// when both sides are whole numbers (double(n), 2.0), and is then
		// one too; any other is an unknown.
		t.arithmetic()
		if _, _, why := t.numbers(args[0], args[1]); why != "" {
			return "", why
		}
		wx, okx := t.whole[args[0].ID()]
		wy, oky := t.whole[args[1].ID()]
		if !okx || !oky {
			return "", whyRounding
		}
		w := "(" + wx + " " + op + " " + wy + ")"
		t.whole[e.ID()] = w
		return "(" + w + " * Scale)", ""
	}
	return "", whyType(ty)
}

// decimalArith is +, - or * of CEL's exact decimals: integer arithmetic
// on the operands in their units, rescaled to the larger for + and -,
// their units summed for *. Exact, unless an operand is loose (it reads a
// field explored only on the grid) or a double that is not a whole
// number (decimal(x) of a binary double).
func (t *tlaTr) decimalArith(e ast.Expr, op string, args []ast.Expr) (string, string) {
	if t.m.scale < 0 {
		return "", whyDecimal
	}
	t.arithmetic()
	var xs [2]string
	var ks [2]int
	for i, a := range args[:2] {
		if t.loose[a.ID()] {
			return "", whyRounding
		}
		x, why := t.value(a)
		if why != "" {
			return "", why
		}
		if ty := t.typeOf(a); ty.Kind() == types.DoubleKind {
			if _, whole := t.whole[a.ID()]; !whole {
				return "", whyRounding
			}
		}
		xs[i], ks[i] = x, t.k(a)
	}
	k := max(ks[0], ks[1])
	if op == "*" {
		k = ks[0] + ks[1]
	} else {
		xs[0], xs[1] = scaleBy(xs[0], k-ks[0]), scaleBy(xs[1], k-ks[1])
	}
	if k*max(t.m.scale, 0) > tlaMaxPlaces {
		return "", whyPlaces
	}
	t.units[e.ID()] = k
	t.m.checkMagnitude(t, e)
	return "(" + xs[0] + " " + op + " " + xs[1] + ")", ""
}

// rounding is decimals.round(d, n[, mode]) and decimals.divide(a, b, n[,
// mode]): integer division rounded by the mode's prelude operator, the
// result at the least units that hold n places. A divisor that is not a
// non-zero literal may be zero, where CEL errs: exact when it is not, the
// spine's unknown otherwise (as a presence flag is).
func (t *tlaTr) rounding(e ast.Expr, fn string, args []ast.Expr) (string, string) {
	sc := t.m.scale
	n, at, mode, ok := roundingArgs(fn, args)
	switch {
	case sc < 0:
		return "", whyDecimal
	case !ok:
		return "", whyDyn
	case n > sc && sc == 0:
		return "", whyRounding
	}
	kOut := 1
	if n > sc {
		kOut = (n + sc - 1) / sc
	}
	var xs []string
	var ks []int
	for _, a := range args[:at] {
		if t.loose[a.ID()] {
			return "", whyRounding
		}
		x, why := t.value(a)
		if why != "" {
			return "", why
		}
		xs, ks = append(xs, x), append(ks, t.k(a))
	}
	if kOut*sc > tlaMaxPlaces || ks[0]*sc > tlaMaxPlaces+n {
		return "", whyPlaces
	}
	if fn == expr.RoundFn && ks[0]*sc <= n {
		// No more places than n: nothing to round.
		t.units[e.ID()] = ks[0]
		return xs[0], ""
	}
	t.arithmetic()
	t.m.usesRound = true
	// value × 10^n as an integer, rounded: num / den.
	num, den := xs[0], pow10(ks[0]*sc-max(n, 0)).String()
	if fn == expr.DivideFn {
		var why string
		if num, den, why = t.divisionTerms(args, xs, ks, n); why != "" {
			return "", why
		}
	}
	t.units[e.ID()] = kOut
	t.m.checkMagnitude(t, e)
	return mulPow(mode+"("+num+", "+den+")", kOut*sc-n), ""
}

// roundingArgs reads decimals.round's and decimals.divide's places (an
// int literal), the index of the places, and the mode's operator.
func roundingArgs(fn string, args []ast.Expr) (n, at int, mode string, ok bool) {
	at = 1
	if fn == expr.DivideFn {
		at = 2
	}
	if len(args) <= at {
		return 0, at, "", false
	}
	nl, isInt := args[at].AsLiteral().(types.Int)
	if args[at].Kind() != ast.LiteralKind || !isInt {
		return 0, at, "", false
	}
	mode = "RoundHalfUp"
	if len(args) > at+1 {
		if ms, isStr := args[at+1].AsLiteral().(types.String); isStr && string(ms) == "half_even" {
			mode = "RoundHalfEven"
		}
	}
	return int(nl), at, mode, true
}

// divisionTerms are a/b × 10^n as numerator and denominator
// (A/B × 10^(n + kb·sc − ka·sc)); a divisor that may be zero adds its
// condition to the spine's (CEL errs there).
func (t *tlaTr) divisionTerms(args []ast.Expr, xs []string, ks []int, n int) (string, string, string) {
	sc := t.m.scale
	num, den := xs[0], xs[1]
	if args[1].Kind() != ast.LiteralKind {
		if t.binders > 0 {
			return "", "", whyDivision
		}
		t.divs = append(t.divs, "("+xs[1]+" /= 0)")
	} else if lit, ok := t.litRat(args[1]); !ok || lit.Sign() == 0 {
		return "", "", whyDivision
	}
	if ex := n + ks[1]*sc - ks[0]*sc; ex >= 0 {
		num = mulPow(num, ex)
	} else {
		den = mulPow(den, -ex)
	}
	return num, den, ""
}

// mulPow writes x × 10^n (n ≥ 0) with a literal factor.
func mulPow(x string, n int) string {
	if n <= 0 {
		return x
	}
	return "(" + paren(x) + " * " + pow10(n).String() + ")"
}
