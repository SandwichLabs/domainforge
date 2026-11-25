package gen

import (
	"fmt"
	"math/big"
	"slices"
	"strings"

	"cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/common/operators"
	"cel.dev/cel-go/common/types"

	"github.com/SandwichLabs/domainforge/internal/expr"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// Exact decimals in TLA+ (generation.md, Exact decimals and time ticks).
// The module has one scale (decimalScale): every decimal field is an
// integer in units of 10^-scale, a field whose declared scale is smaller
// ranging over the multiples it can hold. An expression's units are a
// multiple k of the scale (tlaTr.units), so +, -, * and comparisons are
// integer operations, exact.

// pow10 is 10^n (1 for n <= 0).
func pow10(n int) *big.Int { return new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(n)), nil) }

// scaledRat is the decimal text v (white space around it trimmed) in units
// of 10^-sc, false when v is not a number.
func scaledRat(v string, sc int) (*big.Rat, bool) {
	r, ok := new(big.Rat).SetString(strings.TrimSpace(v))
	if !ok {
		return nil, false
	}
	return r.Mul(r, new(big.Rat).SetInt(pow10(sc))), true
}

// decimalScale is the module scale: the largest of decimal_scale and the
// declared scales (at most tlaMaxScale) of the model's decimal fields; -1
// when neither gives one.
func decimalScale(p *model.Project, setting int) int {
	sc := setting
	for _, c := range p.Contexts {
		for _, o := range c.Objects {
			for _, f := range o.Fields {
				if s := declaredScale(f); s > sc {
					sc = s
				}
			}
		}
	}
	return sc
}

// declaredScale is f's scale when f is a decimal (or a list of them) whose
// scale the module can hold, else -1.
func declaredScale(f *model.Field) int {
	if f == nil || f.Scale == nil || *f.Scale > tlaMaxScale {
		return -1
	}
	if ft, err := model.ParseType(f.Type); err != nil || ft.Primitive != "decimal" {
		return -1
	}
	return *f.Scale
}

// looseField reports whether f is a number, or a decimal without a scale
// the module holds: its values are explored only on the module's grid, a
// bound, never all of its values.
func (m *tlaModule) looseField(f *model.Field) bool {
	ft, err := model.ParseType(f.Type)
	if err != nil {
		return false
	}
	switch ft.Primitive {
	case "number":
		return true
	case "decimal":
		return declaredScale(f) < 0
	}
	return false
}

// unmodelledNumber reports whether f is a number or decimal the module does
// not model: decimal_scale is off, and f has no declared scale.
func (m *tlaModule) unmodelledNumber(f *model.Field) bool {
	if f == nil {
		return false
	}
	ft, err := model.ParseType(f.Type)
	if err != nil || ft.Primitive != "number" && ft.Primitive != "decimal" {
		return false
	}
	return m.scale < 0 || m.b.scale < 0 && declaredScale(f) < 0
}

// multiplesOf is the set of a declared decimal field whose scale sc is
// below the module's: the multiples of 10^-sc it holds, Ints of them
// within its bounds (a scale-1 field at scale 2 ranges over 0.1's
// multiples, {-20, …, 30} for Ints -2..3, not over Ints in hundredths,
// where only 0 is one), with the literals it meets that are multiples.
func (m *tlaModule) multiplesOf(o *model.Object, f *model.Field, sc int) string {
	k := pow10(m.scale - sc).String()
	d := m.rangeDomOr(o, f, m.scale, true)
	// Its own units: IntMin..IntMax within its bounds (not Ints, whose
	// literals are in the module's units: scaled, they could pass TLC's
	// integers).
	from, to := "IntMin", "IntMax"
	lo, hi := m.fieldBounds(f, sc)
	if lo != nil {
		from = "Max2(IntMin, " + intLit(lo.Int64()) + ")"
	}
	if hi != nil {
		to = "Min2(IntMax, " + intLit(hi.Int64()) + ")"
	}
	l, h := int64(m.b.intMin), int64(m.b.intMax)
	if lo != nil && lo.IsInt64() {
		l = max(l, lo.Int64())
	}
	if hi != nil && hi.IsInt64() {
		h = min(h, hi.Int64())
	}
	set := "{x \\in (" + d + " \\cup {x * " + k + " : x \\in " + from + ".." + to + "}) : x % " + k + " = 0}"
	if l > h {
		loS, hiS := m.fieldBounds(f, m.scale)
		if !m.within(loS, hiS) {
			m.empty(o, f, fmt.Sprintf("its min and max leave none of the integers %d..%d and the expressions' literals", m.b.intMin, m.b.intMax))
		}
	}
	m.asserts = append(m.asserts, "ASSUME "+set+" /= {}")
	return set
}

// coarserBound is the largest |value| a declared field with a scale below
// the module's reaches (its own multiples: IntMax × 10^(S - its scale)),
// or 0.
func (m *tlaModule) coarserBound() *big.Int {
	out := new(big.Int)
	ints := big.NewInt(int64(max(-m.b.intMin, m.b.intMax, 1)))
	for _, c := range m.g.p.Contexts {
		for _, o := range c.Objects {
			for _, f := range o.Fields {
				if sc := declaredScale(f); sc >= 0 && sc < m.scale {
					if v := new(big.Int).Mul(ints, pow10(m.scale-sc)); v.Cmp(out) > 0 {
						out = v
					}
				}
			}
		}
	}
	return out
}

// checkMagnitude records an exact decimal expression whose largest value
// is checked against TLC's integers once the module's Ints is known: a
// product of the bounds can pass 2^31-1, and the module is then refused
// (gen.tla_out_of_range) rather than TLC stopping on an overflow.
func (m *tlaModule) checkMagnitude(t *tlaTr, e ast.Expr) {
	m.magnitudes = append(m.magnitudes, tlaMag{t: t, e: e, at: -1, mul: 1})
}

// checkMagnitudeAt records e's value written in units k (an operand a
// comparison, a list or a conditional rescales to a finer one).
func (m *tlaModule) checkMagnitudeAt(t *tlaTr, e ast.Expr, k int) {
	if k > t.k(e) {
		m.magnitudes = append(m.magnitudes, tlaMag{t: t, e: e, at: k, mul: 1})
	}
}

// checkMagnitudeTimes records e's value times mul (a duration's ticks
// written in seconds), named what.
func (m *tlaModule) checkMagnitudeTimes(t *tlaTr, e ast.Expr, mul int64, what string) {
	m.magnitudes = append(m.magnitudes, tlaMag{t: t, e: e, at: -1, mul: mul, what: what})
}

// tlaMag is an expression whose largest value is checked: in units at (its
// own when -1), times mul.
type tlaMag struct {
	t    *tlaTr
	e    ast.Expr
	at   int
	mul  int64
	what string
}

// magnitudeProblems adds to outRange each recorded expression whose value
// may pass TLC's integers within the bounds.
func (m *tlaModule) magnitudeProblems() {
	if len(m.magnitudes) == 0 {
		return
	}
	bound := big.NewInt(int64(max(-m.b.intMin, m.b.intMax, 1)))
	for _, v := range m.lits() {
		if a := new(big.Int).Abs(big.NewInt(v)); a.Cmp(bound) > 0 {
			bound = a
		}
	}
	if c := m.coarserBound(); c.Cmp(bound) > 0 {
		bound = c
	}
	for _, mg := range m.magnitudes {
		k := mg.t.k(mg.e)
		v := mg.t.mag(mg.e, bound, 0)
		if mg.at >= 0 {
			v, k = mg.t.magAt(mg.e, mg.at, bound, 0), mg.at
		}
		v.Mul(v, big.NewInt(mg.mul))
		if v.Cmp(big.NewInt(tlcMax)) > 0 {
			l := "a decimal value up to " + v.String() + " (in units of 10^-" + fmt.Sprint(k*max(m.scale, 0)) + ")"
			if mg.what != "" {
				l = mg.what + " up to " + v.String()
			}
			if len(m.outRange) < 4 && !slices.Contains(m.outRange, l) {
				m.outRange = append(m.outRange, l)
			}
		}
	}
	m.magnitudes = nil
}

// mag bounds |e| in its units, given bound, the largest |value| of a
// field's domain (Ints and the enum values).
func (t *tlaTr) mag(e ast.Expr, bound *big.Int, depth int) *big.Int {
	if depth > 64 {
		return new(big.Int).Set(bound)
	}
	switch e.Kind() {
	case ast.LiteralKind:
		if r, ok := t.litRat(e); ok {
			r.Abs(r)
			if numKind(t.typeOf(e)) == numDec {
				r.Mul(r, new(big.Rat).SetInt(pow10(t.k(e)*max(t.m.scale, 0))))
			}
			q := new(big.Int).Quo(r.Num(), r.Denom())
			return q.Add(q, big.NewInt(1))
		}
	case ast.CallKind:
		if v := t.magCall(e, bound, depth); v != nil {
			return v
		}
	case ast.ComprehensionKind:
		if body := t.mapBody(e); body != nil {
			return t.mag(body, bound, depth+1)
		}
	}
	return new(big.Int).Set(bound)
}

// magAt is |x| written in units k.
func (t *tlaTr) magAt(x ast.Expr, k int, bound *big.Int, depth int) *big.Int {
	v := t.mag(x, bound, depth+1)
	if d := (k - t.k(x)) * max(t.m.scale, 0); d > 0 {
		v.Mul(v, pow10(d))
	}
	return v
}

// magCall bounds a call's value, or nil when only bound bounds it.
func (t *tlaTr) magCall(e ast.Expr, bound *big.Int, depth int) *big.Int {
	c := e.AsCall()
	args := c.Args()
	if c.IsMemberFunction() {
		args = append([]ast.Expr{c.Target()}, args...)
	}
	fn := c.FunctionName()
	if op, ok := expr.PrivateOperator(fn); ok {
		fn = op
	}
	k := t.k(e)
	switch {
	case (fn == operators.Add || fn == operators.Subtract) && len(args) == 2 && t.typeOf(e).Kind() != types.ListKind:
		return new(big.Int).Add(t.magAt(args[0], k, bound, depth), t.magAt(args[1], k, bound, depth))
	case fn == operators.Multiply && len(args) == 2:
		return new(big.Int).Mul(t.mag(args[0], bound, depth+1), t.mag(args[1], bound, depth+1))
	case (fn == operators.Negate || fn == "int") && len(args) == 1:
		return t.mag(args[0], bound, depth+1)
	case (fn == "double" || fn == "decimal") && len(args) == 1:
		return t.magAt(args[0], 1, bound, depth)
	case fn == operators.Conditional && len(args) == 3:
		a, b := t.magAt(args[1], k, bound, depth), t.magAt(args[2], k, bound, depth)
		if a.Cmp(b) > 0 {
			return a
		}
		return b
	case fn == "sum" && len(args) == 1:
		return new(big.Int).Mul(t.mag(args[0], bound, depth+1), big.NewInt(int64(max(t.m.b.listMax, 1))))
	case fn == "size":
		return big.NewInt(int64(tlaMaxList + 1))
	case (fn == expr.RoundFn || fn == expr.DivideFn) && len(args) >= 2:
		// The numerator, A × 10^n at most, bounds every step.
		n := 0
		for _, a := range args[1:] {
			if l, ok := a.AsLiteral().(types.Int); ok && a.Kind() == ast.LiteralKind {
				n = int(l)
			}
		}
		v := t.mag(args[0], bound, depth+1)
		return v.Mul(v, pow10(n+max(t.m.scale, 0)*max(t.k(args[min(1, len(args)-1)]), 1)))
	}
	return nil
}

// mapBody is a map comprehension's body, as CEL expanded it, or nil.
func (t *tlaTr) mapBody(e ast.Expr) ast.Expr {
	mc, ok := t.a.SourceInfo().GetMacroCall(e.ID())
	if !ok || mc.Kind() != ast.CallKind || mc.AsCall().FunctionName() != operators.Map || len(mc.AsCall().Args()) == 0 {
		return nil
	}
	args := mc.AsCall().Args()
	body := args[len(args)-1]
	if x, ok := t.byID[body.ID()]; ok {
		return x
	}
	return body
}
