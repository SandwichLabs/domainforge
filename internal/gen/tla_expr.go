package gen

import (
	"math"
	"math/big"
	"slices"
	"strconv"
	"strings"

	"cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/common/operators"
	"cel.dev/cel-go/common/types"

	"github.com/SandwichLabs/domainforge/internal/model"
)

// CEL to TLA+. A rule or guard is type-checked by CEL itself
// (internal/expr's Checker, the environment validate uses) and its checked
// AST translated node by node, dispatching on CEL's types: no text is
// pattern-matched. The subset that maps cleanly is translated (booleans,
// integers, comparisons and arithmetic, string equality, enums, field
// selection, list literals, in, size, sum, and the all, exists,
// exists_one, map and filter macros over lists); decimals and doubles
// only with decimal_scale (scaled integers). Anything else is lifted to
// the nearest boolean around it, which becomes an unknown: a fresh
// boolean (u_1…) that the specification leaves free, so a check explores
// both values. The finding gen.tla_untranslated says which expression
// and why.

// Caps on one expression's translation.
const (
	tlaMaxUnknowns = 12 // past it the whole expression is one unknown (each doubles the states explored)
	tlaMaxLiterals = 32 // string literals a module adds to its Strings pool
	tlaMaxLiteral  = 64 // bytes of one such literal
)

// tlaEnv is what an expression's names mean in the module.
type tlaEnv struct {
	self      *model.Object     // the object whose fields the expression names bare
	selfText  string            // the TLA+ value of self (a record), or "" when self cannot be used whole
	selfVar   string            // the record variable or parameter holding self's fields
	status    map[string]string // the self fields that are a machine's state: the state variable
	event     *model.Object     // a guard's event, nil for a rule
	eventText string            // the bound payload
}

// tlaResult is one translated expression.
type tlaResult struct {
	text     string   // a TLA+ boolean, fully parenthesised
	unknowns []string // the free booleans it uses
	reasons  []string // why parts were not translated
	rounding bool     // it rounds scaled decimals
	event    bool     // it reads the event (so its payload is bound)
}

type tlaTr struct {
	m     *tlaModule
	a     *ast.AST
	byID  map[int64]ast.Expr
	env   tlaEnv
	bound map[string]string
	res   tlaResult
}

// translate type-checks src over vars and translates it in env.
func (m *tlaModule) translate(vars []model.ExprVar, src string, env tlaEnv) tlaResult {
	if strings.TrimSpace(src) == "" {
		return tlaResult{text: "TRUE"}
	}
	ck := m.g.checker()
	if ck == nil {
		return m.unknownResult("expressions cannot be checked")
	}
	a, iss := ck.Check(vars, src)
	if len(iss) > 0 {
		return m.unknownResult("it does not type-check")
	}
	t := &tlaTr{m: m, a: a, byID: map[int64]ast.Expr{}, env: env, bound: map[string]string{}}
	ast.PreOrderVisit(a.Expr(), ast.NewExprVisitor(func(e ast.Expr) { t.byID[e.ID()] = e }))
	t.res.text = t.boolOf(a.Expr())
	if len(t.res.unknowns) > tlaMaxUnknowns {
		// Names it took and literals it pooled stay unused: harmless.
		return m.unknownResult(t.res.reasons...)
	}
	return t.res
}

// unknownResult is an expression translated as one unknown.
func (m *tlaModule) unknownResult(reasons ...string) tlaResult {
	u := m.unknown()
	return tlaResult{text: u, unknowns: []string{u}, reasons: slices.Compact(slices.Clone(reasons))}
}

func (t *tlaTr) reason(r string) {
	if !slices.Contains(t.res.reasons, r) {
		t.res.reasons = append(t.res.reasons, r)
	}
}

// boolOf translates a boolean, or makes it an unknown.
func (t *tlaTr) boolOf(e ast.Expr) string {
	s, why := t.tr(e)
	if why == "" {
		return s
	}
	t.reason(why)
	u := t.m.unknown()
	t.res.unknowns = append(t.res.unknowns, u)
	return u
}

func (t *tlaTr) typeOf(e ast.Expr) *types.Type {
	if ty := t.a.GetType(e.ID()); ty != nil {
		return ty
	}
	return types.DynType
}

// Reasons a part is not translated.
const (
	whyDecimal   = "decimals and doubles (set decimal_scale to translate them as scaled integers)"
	whyString    = "string functions or ordering"
	whyTime      = "timestamps and durations"
	whyDyn       = "values whose type is not known (dyn), maps or null"
	whyIndex     = "list indexing"
	whyDivision  = "division by anything but a non-zero integer literal"
	whyLiteral   = "a string literal TLA+ cannot write (not printable ASCII, longer than 64 bytes, or past 32 in the module)"
	whyRecursive = "a value of a recursive object type"
	whyWhole     = "the whole object (self) where its fields are separate variables"
	whyMacro     = "a comprehension other than all, exists, exists_one, map or filter over a list"
)

func whyType(ty *types.Type) string {
	switch ty.Kind() {
	case types.DoubleKind:
		return whyDecimal
	case types.TimestampKind, types.DurationKind:
		return whyTime
	case types.StringKind:
		return whyString
	}
	return whyDyn
}

func simple(s string) bool {
	return !strings.ContainsAny(s, " ()")
}

func paren(s string) string {
	if simple(s) {
		return s
	}
	return "(" + s + ")"
}

func (t *tlaTr) tr(e ast.Expr) (string, string) {
	switch e.Kind() {
	case ast.LiteralKind:
		return t.literal(e)
	case ast.IdentKind:
		return t.ident(e.AsIdent())
	case ast.SelectKind:
		return t.sel(e)
	case ast.ListKind:
		var items []string
		for _, el := range e.AsList().Elements() {
			s, why := t.value(el)
			if why != "" {
				return "", why
			}
			items = append(items, s)
		}
		if len(items) == 0 {
			return "<< >>", ""
		}
		return "<<" + strings.Join(items, ", ") + ">>", ""
	case ast.CallKind:
		return t.call(e)
	case ast.ComprehensionKind:
		return t.comprehension(e)
	}
	return "", whyDyn
}

// value translates a non-boolean, or a boolean value inside one (a list
// item): a boolean part may not become an unknown there.
func (t *tlaTr) value(e ast.Expr) (string, string) {
	return t.tr(e)
}

func (t *tlaTr) literal(e ast.Expr) (string, string) {
	switch v := e.AsLiteral().(type) {
	case types.Bool:
		if v {
			return "TRUE", ""
		}
		return "FALSE", ""
	case types.Int:
		return intLit(int64(v)), ""
	case types.Uint:
		if uint64(v) > math.MaxInt64 {
			return "", whyDyn
		}
		return intLit(int64(v)), ""
	case types.Double:
		s, exact, ok := t.m.scaleLiteral(float64(v))
		if !ok {
			return "", whyDecimal
		}
		if !exact {
			t.res.rounding = true
		}
		return s, ""
	case types.String:
		lit, ok := t.m.stringLiteral(string(v))
		if !ok {
			return "", whyLiteral
		}
		return lit, ""
	}
	return "", whyDyn
}

func intLit(v int64) string {
	if v < 0 {
		return "(" + strconv.FormatInt(v, 10) + ")"
	}
	return strconv.FormatInt(v, 10)
}

// ident is a name the expression reads: a loop variable, one of self's
// fields, self or event.
func (t *tlaTr) ident(name string) (string, string) {
	if b, ok := t.bound[name]; ok {
		return b, ""
	}
	if t.env.self != nil && model.FieldNamed(t.env.self, name) != nil {
		return t.field(t.env.self, name)
	}
	switch {
	case name == model.VarSelf && t.env.self != nil:
		if t.env.selfText == "" {
			return "", whyWhole
		}
		if !t.m.useAll(t.env.self) {
			return "", whyRecursive
		}
		return t.env.selfText, ""
	case name == model.VarEvent && t.env.event != nil:
		if !t.m.useAll(t.env.event) {
			return "", whyRecursive
		}
		t.res.event = true
		return t.env.eventText, ""
	}
	return "", whyDyn
}

// field is self's field name: its state variable, or a selection of the
// record that holds self's fields.
func (t *tlaTr) field(o *model.Object, name string) (string, string) {
	if v, ok := t.env.status[name]; ok {
		return v, ""
	}
	if t.m.g.recursive[o] {
		return "", whyRecursive
	}
	return t.env.selfVar + "." + t.m.recField(o, name), ""
}

func (t *tlaTr) isVar(e ast.Expr, name string) bool {
	if e.Kind() != ast.IdentKind || e.AsIdent() != name {
		return false
	}
	if _, ok := t.bound[name]; ok {
		return false
	}
	return t.env.self == nil || model.FieldNamed(t.env.self, name) == nil
}

func (t *tlaTr) sel(e ast.Expr) (string, string) {
	s := e.AsSelect()
	op := s.Operand()
	if s.IsTestOnly() {
		// has(x.f): every field of a modelled value has a value.
		if o := t.m.objectOf(t.typeOf(op)); o != nil && model.FieldNamed(o, s.FieldName()) != nil {
			return "TRUE", ""
		}
		return "", whyDyn
	}
	switch {
	case t.env.self != nil && t.isVar(op, model.VarSelf):
		if model.FieldNamed(t.env.self, s.FieldName()) == nil {
			return "", whyDyn
		}
		return t.field(t.env.self, s.FieldName())
	case t.env.event != nil && t.isVar(op, model.VarEvent):
		if model.FieldNamed(t.env.event, s.FieldName()) == nil || t.m.g.recursive[t.env.event] {
			return "", whyDyn
		}
		t.res.event = true
		return t.env.eventText + "." + t.m.recField(t.env.event, s.FieldName()), ""
	}
	o := t.m.objectOf(t.typeOf(op))
	if o == nil || model.FieldNamed(o, s.FieldName()) == nil {
		return "", whyDyn
	}
	if t.m.g.recursive[o] {
		return "", whyRecursive
	}
	x, why := t.value(op)
	if why != "" {
		return "", why
	}
	return paren(x) + "." + t.m.recField(o, s.FieldName()), ""
}

// numeric kinds
const (
	numNone = iota
	numInt
	numDec
)

func numKind(ty *types.Type) int {
	switch ty.Kind() {
	case types.IntKind, types.UintKind:
		return numInt
	case types.DoubleKind:
		return numDec
	}
	return numNone
}

func (t *tlaTr) call(e ast.Expr) (string, string) {
	c := e.AsCall()
	args := c.Args()
	if c.IsMemberFunction() {
		args = append([]ast.Expr{c.Target()}, args...)
	}
	fn := c.FunctionName()
	switch fn {
	case operators.LogicalAnd, operators.LogicalOr:
		op := " /\\ "
		if fn == operators.LogicalOr {
			op = " \\/ "
		}
		return "(" + t.boolOf(args[0]) + op + t.boolOf(args[1]) + ")", ""
	case operators.LogicalNot:
		return "(~" + paren(t.boolOf(args[0])) + ")", ""
	case operators.NotStrictlyFalse:
		return t.tr(args[0])
	case operators.Conditional:
		cond := t.boolOf(args[0])
		var a, b, why string
		if t.typeOf(e).Kind() == types.BoolKind {
			a, b = t.boolOf(args[1]), t.boolOf(args[2])
		} else {
			if a, why = t.value(args[1]); why != "" {
				return "", why
			}
			if b, why = t.value(args[2]); why != "" {
				return "", why
			}
		}
		return "(IF " + cond + " THEN " + a + " ELSE " + b + ")", ""
	case operators.Equals, operators.NotEquals:
		return t.equality(args[0], args[1], fn == operators.NotEquals)
	case operators.Less, operators.LessEquals, operators.Greater, operators.GreaterEquals:
		x, y, why := t.numbers(args[0], args[1])
		if why != "" {
			return "", why
		}
		op := map[string]string{operators.Less: "<", operators.LessEquals: "<=", operators.Greater: ">", operators.GreaterEquals: ">="}[fn]
		return "(" + x + " " + op + " " + y + ")", ""
	case operators.Add, operators.Subtract, operators.Multiply:
		return t.arith(e, fn, args)
	case operators.Divide, operators.Modulo:
		if numKind(t.typeOf(e)) != numInt || args[1].Kind() != ast.LiteralKind {
			return "", whyDivision
		}
		d, why := t.literal(args[1])
		if why != "" || d == "0" {
			return "", whyDivision
		}
		x, why := t.value(args[0])
		if why != "" {
			return "", why
		}
		name := "TDiv"
		if fn == operators.Modulo {
			name = "TMod"
		}
		return name + "(" + x + ", " + d + ")", ""
	case operators.Negate:
		if numKind(t.typeOf(e)) == numNone || numKind(t.typeOf(e)) == numDec && t.m.scale < 0 {
			return "", whyType(t.typeOf(e))
		}
		x, why := t.value(args[0])
		if why != "" {
			return "", why
		}
		return "(-" + paren(x) + ")", ""
	case operators.In:
		return t.in(args[0], args[1])
	case operators.Index, operators.OptIndex, operators.OptSelect:
		return "", whyIndex
	case "size", "int", "double", "sum":
		return t.builtin(fn, args)
	}
	return t.unsupported(e, fn, args)
}

// unsupported says why a call is not translated.
func (t *tlaTr) unsupported(e ast.Expr, fn string, args []ast.Expr) (string, string) {
	for _, a := range args {
		if k := t.typeOf(a).Kind(); k == types.TimestampKind || k == types.DurationKind {
			return "", whyTime
		}
	}
	if len(args) > 0 && t.typeOf(args[0]).Kind() == types.StringKind {
		return "", whyString
	}
	if numKind(t.typeOf(e)) == numDec {
		return "", whyDecimal
	}
	return "", "the function " + fn + "()"
}

// builtin translates size, int, double and sum.
func (t *tlaTr) builtin(fn string, args []ast.Expr) (string, string) {
	switch fn {
	case "size":
		if len(args) != 1 || t.typeOf(args[0]).Kind() != types.ListKind {
			return "", whyString
		}
		x, why := t.value(args[0])
		if why != "" {
			return "", why
		}
		return "Len(" + x + ")", ""
	case "int":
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
			return "TDiv(" + x + ", Scale)", ""
		}
		return "", whyType(t.typeOf(args[0]))
	case "double":
		if len(args) != 1 || t.m.scale < 0 {
			return "", whyDecimal
		}
		x, why := t.value(args[0])
		if why != "" {
			return "", why
		}
		switch numKind(t.typeOf(args[0])) {
		case numInt:
			return "(" + paren(x) + " * Scale)", ""
		case numDec:
			return x, ""
		}
		return "", whyType(t.typeOf(args[0]))
	case "sum":
		return t.sum(args)
	}
	return "", whyDyn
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
	switch numKind(ty.Parameters()[0]) {
	case numInt:
	case numDec:
		if t.m.scale < 0 {
			return "", whyDecimal
		}
	default:
		return "", whyDyn
	}
	x, why := t.value(args[0])
	if why != "" {
		return "", why
	}
	return "SumSeq(" + x + ")", ""
}

// numbers translates two numbers for a comparison: an integer beside a
// double is scaled.
func (t *tlaTr) numbers(a, b ast.Expr) (string, string, string) {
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
	if ka == numInt && kb == numDec {
		x = "(" + paren(x) + " * Scale)"
	}
	if ka == numDec && kb == numInt {
		y = "(" + paren(y) + " * Scale)"
	}
	return x, y, ""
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
		return "(" + x + " \\o " + y + ")", ""
	case numKind(ty) == numInt:
		x, y, why := t.numbers(args[0], args[1])
		if why != "" {
			return "", why
		}
		return "(" + x + " " + op + " " + y + ")", ""
	case numKind(ty) == numDec:
		x, y, why := t.numbers(args[0], args[1])
		if why != "" {
			return "", why
		}
		if fn == operators.Multiply {
			t.res.rounding = true
			return "((" + x + " * " + y + ") \\div Scale)", ""
		}
		return "(" + x + " " + op + " " + y + ")", ""
	}
	return "", whyType(ty)
}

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
	if numKind(ta) != numNone && numKind(tb) != numNone {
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
		var items []string
		for _, el := range l.AsList().Elements() {
			s, why := t.value(el)
			if why != "" {
				return "", why
			}
			items = append(items, s)
		}
		return "(" + xs + " \\in {" + strings.Join(items, ", ") + "})", ""
	}
	ls, why := t.value(l)
	if why != "" {
		return "", why
	}
	return "InSeq(" + xs + ", " + ls + ")", ""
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
	name := call.FunctionName()
	v := comp.IterVar()
	r, why := t.value(rng)
	if why != "" {
		return "", why
	}
	with := func(f func(b string) (string, string)) (string, string) {
		b := t.m.names.take(v)
		old, had := t.bound[v]
		t.bound[v] = b
		defer func() {
			if had {
				t.bound[v] = old
			} else {
				delete(t.bound, v)
			}
		}()
		return f(b)
	}
	pred := func(x ast.Expr) func(b string) (string, string) {
		return func(string) (string, string) { return t.boolOf(x), "" }
	}
	switch {
	case (name == operators.All || name == operators.Exists) && len(args) == 2:
		q := "\\A"
		if name == operators.Exists {
			q = "\\E"
		}
		return with(func(b string) (string, string) {
			p, _ := pred(expanded(1))(b)
			return "(" + q + " " + b + " \\in Range(" + r + ") : " + p + ")", ""
		})
	case name == operators.ExistsOne && len(args) == 2:
		rs, i := t.m.names.take("rs"), t.m.names.take("i")
		return with(func(b string) (string, string) {
			p, _ := pred(expanded(1))(b)
			return "(LET " + rs + " == " + r + " IN (Cardinality({" + i + " \\in DOMAIN " + rs + " : LET " + b + " == " + rs + "[" + i + "] IN " + p + "}) = 1))", ""
		})
	case name == operators.Filter && len(args) == 2:
		return with(func(b string) (string, string) {
			p, _ := pred(expanded(1))(b)
			return "SelectSeq(" + r + ", LAMBDA " + b + " : " + p + ")", ""
		})
	case name == operators.Map && (len(args) == 2 || len(args) == 3):
		src := r
		if len(args) == 3 {
			s, _ := with(func(b string) (string, string) {
				p, _ := pred(expanded(1))(b)
				return "SelectSeq(" + r + ", LAMBDA " + b + " : " + p + ")", ""
			})
			src = s
		}
		rs, i := t.m.names.take("rs"), t.m.names.take("i")
		return with(func(b string) (string, string) {
			body, why := t.value(expanded(len(args) - 1))
			if why != "" {
				return "", why
			}
			return "(LET " + rs + " == " + src + " IN [" + i + " \\in DOMAIN " + rs + " |-> LET " + b + " == " + rs + "[" + i + "] IN " + body + "])", ""
		})
	}
	return "", whyMacro
}

// scaleLiteral writes v as a scaled integer: exact is false when it was
// rounded (to the nearest unit of 10^-scale).
func (m *tlaModule) scaleLiteral(v float64) (string, bool, bool) {
	if m.scale < 0 || math.IsNaN(v) || math.IsInf(v, 0) {
		return "", false, false
	}
	f := new(big.Float).SetFloat64(v)
	f.Mul(f, new(big.Float).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(m.scale)), nil)))
	if f.Abs(new(big.Float).Set(f)).Cmp(big.NewFloat(1e15)) > 0 {
		return "", false, false
	}
	exact := f.IsInt()
	// Round half away from zero.
	g, _ := f.Float64()
	n := int64(math.Round(g))
	return intLit(n), exact, true
}

// stringLiteral writes s and adds it to the module's Strings pool.
func (m *tlaModule) stringLiteral(s string) (string, bool) {
	lit, ok := tlaString(s)
	if !ok || len(s) > tlaMaxLiteral {
		return "", false
	}
	if !slices.Contains(m.strs, lit) {
		if len(m.strs) >= tlaMaxLiterals {
			return "", false
		}
		m.strs = append(m.strs, lit)
	}
	return lit, true
}
