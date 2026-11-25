package gen

// CEL to TLA+: comparisons, equality, membership, comprehensions and macros.

import (
	"strings"

	"cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/common/operators"
	"cel.dev/cel-go/common/types"

	"github.com/SandwichLabs/domainforge/internal/model"
)

// comparable reports whether values of ty can be compared with = in the
// module: booleans, integers, strings, scaled decimals, and lists and
// objects of those (an object's every field then counts as read).
func (t *tlaTr) comparable(ty *types.Type) string {
	switch ty.Kind() {
	case types.BoolKind, types.IntKind, types.UintKind, types.StringKind:
		return ""
	case types.DoubleKind:
		if t.m.scale < 0 {
			return whyDecimal
		}
		return ""
	case types.OpaqueKind:
		if isDecimal(ty) && t.m.scale >= 0 {
			return ""
		}
		return whyDecimal
	case types.TimestampKind, types.DurationKind:
		if t.m.ticksOn() {
			return ""
		}
		return whyTime
	case types.ListKind:
		if len(ty.Parameters()) != 1 {
			return whyDyn
		}
		return t.comparable(ty.Parameters()[0])
	case types.StructKind:
		o := t.m.objectOf(ty)
		if o == nil {
			return whyDyn
		}
		if t.m.g.recursive[o] {
			return whyRecursive
		}
		return t.m.comparableObject(o, map[*model.Object]bool{})
	}
	return whyType(ty)
}

func (t *tlaTr) equality(a, b ast.Expr, not bool) (string, string) {
	op := " = "
	if not {
		op = " /= "
	}
	ta, tb := t.typeOf(a), t.typeOf(b)
	if numKind(ta) != numNone && numKind(tb) != numNone || isTime(ta) && isTime(tb) {
		t.allowCounts(a, b)
		x, y, why := t.numbers(a, b)
		if why != "" {
			return "", why
		}
		return "(" + x + op + y + ")", ""
	}
	if why := t.comparable(ta); why != "" {
		return "", why
	}
	if why := t.comparable(tb); why != "" {
		return "", why
	}
	for _, ty := range []*types.Type{ta, tb} {
		if o := t.m.objectOf(ty); o != nil {
			t.m.useAll(o)
		}
		t.m.useElems(ty)
	}
	x, why := t.value(a)
	if why != "" {
		return "", why
	}
	y, why := t.value(b)
	if why != "" {
		return "", why
	}
	if decList(ta) > 0 {
		if x, y, _, why = t.align(a, b, x, y); why != "" {
			return "", why
		}
	}
	return "(" + x + op + y + ")", ""
}

func (t *tlaTr) in(x, l ast.Expr) (string, string) {
	lt := t.typeOf(l)
	if lt.Kind() != types.ListKind || len(lt.Parameters()) != 1 {
		return "", whyDyn
	}
	if why := t.comparable(lt.Parameters()[0]); why != "" {
		return "", why
	}
	if why := t.comparable(t.typeOf(x)); why != "" {
		return "", why
	}
	t.m.useElems(lt)
	if o := t.m.objectOf(t.typeOf(x)); o != nil {
		t.m.useAll(o)
	}
	xs, why := t.value(x)
	if why != "" {
		return "", why
	}
	if l.Kind() == ast.ListKind {
		return t.inLiteral(x, xs, l.AsList().Elements())
	}
	ls, why := t.value(l)
	if why != "" {
		return "", why
	}
	if decList(t.typeOf(x)) >= 0 {
		// The list's elements in the element's units, or the element in
		// theirs: whichever is finer.
		kx, kl := t.k(x), t.k(l)
		if t.loose[x.ID()] && kl > kx || t.loose[l.ID()] && kx > kl {
			return "", whyRounding
		}
		if kx != kl {
			t.arithmetic()
			t.m.checkMagnitudeAt(t, x, max(kx, kl))
			t.m.checkMagnitudeAt(t, l, max(kx, kl))
		}
		xs = t.rescale(xs, decList(t.typeOf(x)), kl-kx)
		ls = t.rescale(ls, decList(lt), kx-kl)
	}
	return "InSeq(" + xs + ", " + ls + ")", ""
}

// inLiteral is x in a list literal (x translated as xs): a set, decimals
// in the finest units of x and the items.
func (t *tlaTr) inLiteral(x ast.Expr, xs string, els []ast.Expr) (string, string) {
	var items []string
	k := t.k(x)
	for _, el := range els {
		s, why := t.value(el)
		if why != "" {
			return "", why
		}
		items = append(items, s)
		k = max(k, t.k(el))
	}
	if levels := decList(t.typeOf(x)); levels >= 0 {
		if t.loose[x.ID()] && k > t.k(x) {
			return "", whyRounding
		}
		t.m.checkMagnitudeAt(t, x, k)
		xs = t.rescale(xs, levels, k-t.k(x))
		for i, el := range els {
			if t.loose[el.ID()] && k > t.k(el) {
				return "", whyRounding
			}
			t.m.checkMagnitudeAt(t, el, k)
			items[i] = t.rescale(items[i], levels, k-t.k(el))
			t.meet(el, x)
		}
		if k != t.k(x) {
			t.arithmetic()
		}
	}
	return "(" + xs + " \\in {" + strings.Join(items, ", ") + "})", ""
}

// comprehension translates a macro CEL expanded, recovered from the macro
// calls the checker recorded.
func (t *tlaTr) comprehension(e ast.Expr) (string, string) {
	mc, ok := t.a.SourceInfo().GetMacroCall(e.ID())
	if !ok || mc.Kind() != ast.CallKind {
		return "", whyMacro
	}
	call := mc.AsCall()
	comp := e.AsComprehension()
	if comp.HasIterVar2() {
		return "", whyMacro
	}
	rng := comp.IterRange()
	rt := t.typeOf(rng)
	if rt.Kind() != types.ListKind {
		return "", whyMacro
	}
	args := call.Args()
	expanded := func(i int) ast.Expr {
		if i >= len(args) {
			return nil
		}
		if x, ok := t.byID[args[i].ID()]; ok {
			return x
		}
		return args[i]
	}
	r, why := t.value(rng)
	if why != "" {
		return "", why
	}
	t.mapUnits = -1
	ku, hadU := t.boundUnits[comp.IterVar()]
	if decList(rt) > 0 {
		t.boundUnits[comp.IterVar()] = t.k(rng)
	} else {
		delete(t.boundUnits, comp.IterVar())
	}
	out, why := t.macro(call.FunctionName(), comp.IterVar(), r, len(args), expanded)
	if hadU {
		t.boundUnits[comp.IterVar()] = ku
	} else {
		delete(t.boundUnits, comp.IterVar())
	}
	if why == "" && t.mapUnits >= 0 && call.FunctionName() == operators.Map {
		t.units[e.ID()] = t.mapUnits
	}
	if why == "" && call.FunctionName() == operators.Filter && decList(rt) > 0 {
		t.units[e.ID()] = t.k(rng)
	}
	return out, why
}

// macro translates a comprehension macro over the list r (translated),
// binding v; expanded(i) is its i-th argument as CEL expanded it.
func (t *tlaTr) macro(name, v, r string, nargs int, expanded func(int) ast.Expr) (string, string) {
	with := func(f func(b string) (string, string)) (string, string) {
		b := t.m.names.take(v)
		old, had := t.bound[v]
		t.bound[v] = b
		t.binders++
		defer func() {
			t.binders--
			if had {
				t.bound[v] = old
			} else {
				delete(t.bound, v)
			}
		}()
		return f(b)
	}
	// pred is the body as a boolean: a failure in it fails the whole
	// comprehension (boolOf never lifts inside a binder).
	pred := func(x ast.Expr, wrap func(b, p string) string) (string, string) {
		return with(func(b string) (string, string) {
			p, why := t.boolOf(x)
			if why != "" {
				return "", why
			}
			return wrap(b, p), ""
		})
	}
	switch {
	case (name == operators.All || name == operators.Exists) && nargs == 2:
		q := "\\A"
		if name == operators.Exists {
			q = "\\E"
		}
		return pred(expanded(1), func(b, p string) string { return "(" + q + " " + b + " \\in Range(" + r + ") : " + p + ")" })
	case name == operators.ExistsOne && nargs == 2:
		rs, i := t.m.names.take("rs"), t.m.names.take("i")
		t.numeral(1)
		return pred(expanded(1), func(b, p string) string {
			return "(LET " + rs + " == " + r + " IN (Cardinality({" + i + " \\in DOMAIN " + rs + " : LET " + b + " == " + rs + "[" + i + "] IN " + p + "}) = 1))"
		})
	case name == operators.Filter && nargs == 2:
		return pred(expanded(1), func(b, p string) string { return "SelectSeq(" + r + ", LAMBDA " + b + " : " + p + ")" })
	case name == operators.Map && (nargs == 2 || nargs == 3):
		src := r
		if nargs == 3 {
			s, why := pred(expanded(1), func(b, p string) string { return "SelectSeq(" + r + ", LAMBDA " + b + " : " + p + ")" })
			if why != "" {
				return "", why
			}
			src = s
		}
		rs, i := t.m.names.take("rs"), t.m.names.take("i")
		return with(func(b string) (string, string) {
			bx := expanded(nargs - 1)
			body, why := t.value(bx)
			if why != "" {
				return "", why
			}
			if isDecimal(t.typeOf(bx)) {
				t.mapUnits = t.k(bx)
			}
			return "(LET " + rs + " == " + src + " IN [" + i + " \\in DOMAIN " + rs + " |-> LET " + b + " == " + rs + "[" + i + "] IN " + body + "])", ""
		})
	}
	return "", whyMacro
}
