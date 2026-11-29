package gen

import (
	"maps"
	"math"
	"math/big"
	"slices"
	"strconv"
	"strings"

	"cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/common/operators"
	"cel.dev/cel-go/common/types"

	"github.com/SandwichLabs/domainforge/internal/decimal"
	"github.com/SandwichLabs/domainforge/internal/expr"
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
	// present, when set, is the presence flag of self's optional field
	// name an effect sets ("" for any other field): the record's field
	// that says it is known written (docs/tla.md, Effects in TLA+).
	present func(name string) string
	// atoms asks for the translated text's atoms (a rules module's groups
	// and classes, tla_rules.go).
	atoms bool
}

// tlaResult is one translated expression.
type tlaResult struct {
	text     string   // a TLA+ boolean, fully parenthesised
	unknowns []string // the free booleans it uses
	reasons  []string // why parts were not translated
	event    bool     // it reads the event (so its payload is bound)
	// conds maps each unknown that stands only for reads of optional
	// fields not known written to the condition (their presence flags)
	// under which the expression is exact instead.
	conds map[string]string
	// atoms are the text's atoms, when env.atoms asks (tla_rules.go).
	atoms []tlaAtom
}

// presenceOnly is the condition under which every unknown of r is
// unused (each stands only for reads of fields not known written), or
// "" when some unknown stands for anything else.
func (r tlaResult) presenceOnly() string {
	var all []string
	for _, u := range r.unknowns {
		c, ok := r.conds[u]
		if !ok {
			return ""
		}
		if !slices.Contains(all, c) {
			all = append(all, c)
		}
	}
	return conj(all...)
}

type tlaTr struct {
	m     *tlaModule
	a     *ast.AST
	byID  map[int64]ast.Expr
	env   tlaEnv
	bound map[string]string
	res   tlaResult
	// binders counts the comprehensions being translated around the
	// current node (boolOf).
	binders int
	// whole maps a decimal expression known to hold a whole number to
	// that number as an integer (double(n), 2.0), so a product with it
	// stays exact.
	whole map[int64]string
	// units maps an exact decimal expression to its units: k means
	// integers in units of 10^-(k × the module's scale) (a field and a
	// literal at the scale are 1, an int 0, a product the sum); absent is
	// 1 for a decimal or double, 0 for an int.
	units map[int64]int
	// loose marks an expression that reads a decimal field with no
	// declared scale (or a number): its values are explored only on the
	// module's grid, a bound, so arithmetic on it, or a comparison with
	// anything finer than the grid, is not exact (gen.tla_rounding):
	// undeclared places never produce a trusted verdict.
	loose map[int64]bool
	// mapUnits carries a map comprehension's body units out of macro.
	mapUnits int
	// boundUnits are the units of the comprehension variables in scope
	// (their range's elements: a map's body units, a list literal's).
	boundUnits map[string]int
	// divs are the conditions (divisor /= 0) of the divisions translated
	// so far that may divide by zero: the nearest spine boolean is exact
	// when they hold, and the unknown otherwise (CEL errs).
	divs []string
	// spine is set while the node being translated sits on the boolean
	// spine: the root, an operand of &&, || or !, a branch of a boolean
	// conditional. Only there may a failing boolean become an unknown
	// (boolOf); anywhere else (a condition, a comparison's or in's
	// operand, a list item) the failure goes up to the nearest spine
	// position. A CEL error under &&, || and ! is absorbed or passed on
	// like a free boolean; under any other operator it is not.
	spine bool
	// The atoms (env.atoms): those translated so far, the one being
	// translated (nil outside one), and the size() calls a comparison
	// lets meet only literals and counts.
	atoms   []tlaAtom
	cur     *tlaAtom
	countOK map[int64]bool
	// conjOf maps each node of a rule's top-level && conjuncts (two or
	// more) to the conjunct's number, from 1 (env.atoms; the advice of
	// tla_split.go).
	conjOf map[int64]int
	// nums are the numeric literals translated so far, in the units of
	// the domains they meet; committed to the module with the result.
	nums []int64
	// present are the presence flags of the optional fields read so far
	// (env.present): the nearest spine boolean outside every binder is
	// exact when they hold, and the unknown otherwise.
	present []string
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
	t := &tlaTr{m: m, a: a, byID: map[int64]ast.Expr{}, env: env, bound: map[string]string{}, whole: map[int64]string{}, spine: true,
		countOK: map[int64]bool{}, units: map[int64]int{}, loose: map[int64]bool{}, boundUnits: map[string]int{}}
	ast.PreOrderVisit(a.Expr(), ast.NewExprVisitor(func(e ast.Expr) { t.byID[e.ID()] = e }))
	t.markLoose()
	if env.atoms {
		t.markConjuncts(a.Expr())
		m.readHook = t.onRead
		defer func() { m.readHook = nil }()
	}
	t.res.text, _ = t.boolOf(a.Expr())
	t.res.atoms = t.atoms
	if t.res.event && !strings.Contains(t.res.text, env.eventText) {
		t.res.event = false // read only in a part that became an unknown
	}
	if len(t.res.unknowns) > tlaMaxUnknowns {
		// Names it took and literals it pooled stay unused: harmless, and
		// not counted as the module's.
		m.unused += len(t.res.unknowns)
		return m.unknownResult(t.res.reasons...) // no atoms: it reads nothing
	}
	for _, n := range t.nums {
		m.number(n)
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

// boolOf translates a boolean, or makes it an unknown. Inside a
// comprehension's body (binders > 0) it never does: one boolean would
// stand for every element's value at once, which under-approximates
// (xs.filter(v, f(v)) with f unknown is not "all or none of xs"). There
// the failure goes up, and the whole comprehension becomes the unknown at
// the nearest boolean outside every binder.
func (t *tlaTr) boolOf(e ast.Expr) (string, string) {
	mark, pmark, amark, dmark := len(t.nums), len(t.present), len(t.atoms), len(t.divs)
	s, why := t.tr(e)
	if t.binders > 0 || !t.spine {
		return s, why
	}
	if why == "" && (len(t.present) > pmark || len(t.divs) > dmark) {
		// Exact once every optional field it reads is known written and
		// no divisor is zero; else the unknown it would have been.
		cond := conj(append(slices.Clone(t.present[pmark:]), t.divs[dmark:]...)...)
		if len(t.present) > pmark {
			t.reason(whyPresence)
		}
		if len(t.divs) > dmark {
			t.reason(whyZeroDivision)
		}
		t.present, t.divs = t.present[:pmark], t.divs[:dmark]
		u := t.m.unknown()
		t.res.unknowns = append(t.res.unknowns, u)
		if t.res.conds == nil {
			t.res.conds = map[string]string{}
		}
		t.res.conds[u] = cond
		return "(IF " + cond + " THEN " + s + " ELSE " + u + ")", ""
	}
	if why == "" {
		return s, why
	}
	t.nums = t.nums[:mark] // literals of a part that is not translated do not count
	t.present, t.divs = t.present[:pmark], t.divs[:dmark]
	t.atoms = t.atoms[:amark] // nor its atoms: what it reads is not read
	t.reason(why)
	u := t.m.unknown()
	t.res.unknowns = append(t.res.unknowns, u)
	return u, ""
}

// presentRead is the flag that makes a read of self's optional field
// name exact (recorded for the nearest spine boolean), or "" when it is
// not tracked.
func (t *tlaTr) presentRead(name string) string {
	if t.env.present == nil {
		return ""
	}
	flag := t.env.present(name)
	if flag != "" && !slices.Contains(t.present, flag) {
		t.present = append(t.present, flag)
	}
	return flag
}

func (t *tlaTr) typeOf(e ast.Expr) *types.Type {
	if ty := t.a.GetType(e.ID()); ty != nil {
		return ty
	}
	return types.DynType
}

// Reasons a part is not translated.
const (
	whyDecimal      = "decimals and doubles (set decimal_scale to translate them as scaled integers)"
	whyString       = "string functions or ordering"
	whyTime         = "timestamps and durations"
	whyDyn          = "values whose type is not known (dyn), maps or null"
	whyIndex        = "list indexing"
	whyDivision     = "division by anything but a non-zero integer literal"
	whyLiteral      = "a string literal longer than 64 bytes, or past 32 in the module"
	whyRecursive    = "a value of a recursive object type"
	whyWhole        = "the whole object (self) where its fields are separate variables"
	whyMacro        = "a comprehension other than all, exists, exists_one, map or filter over a list"
	whyUint         = "unsigned subtraction, which is an error in CEL below zero"
	whyPresence     = "a field that is not required which an effect sets: exact once it is known written"
	whyOptional     = "a field that is not required, which a value may leave out (reading it then is an error, which blocks a guard and fails a rule)"
	whyZeroDivision = "a decimal division by a value that may be zero (CEL errs): exact when it is not"
	whyPlacesEffect = "a decimal value with more places than its field holds (CEL errs past a declared scale)"
	whyPlaces       = "decimal arithmetic past 9 places at the module's scale (past TLC's integers)"
	whyRounding     = "decimal arithmetic CEL's binary doubles may round (a sum, difference or product that is not of whole numbers, a sum() of doubles), or a literal or decimal enum value finer than decimal_scale"
)

// required reports whether every value of f's object has f: a required
// or identity field. Any other may be left out.
func required(f *model.Field) bool { return f != nil && (f.Required || f.Identity) }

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

// tr translates e; with env.atoms, a node that is no connective and not
// already inside an atom is one (tla_rules.go).
func (t *tlaTr) tr(e ast.Expr) (string, string) {
	if t.env.atoms && t.cur == nil && !t.connective(e) {
		a := &tlaAtom{conj: t.conjOf[e.ID()]}
		t.cur = a
		s, why := t.trNode(e)
		t.cur = nil
		if why == "" {
			t.atoms = append(t.atoms, *a)
		}
		return s, why
	}
	return t.trNode(e)
}

func (t *tlaTr) trNode(e ast.Expr) (string, string) {
	if t.spine && !t.spineOp(e) {
		t.spine = false
		defer func() { t.spine = true }()
	}
	switch e.Kind() {
	case ast.LiteralKind:
		return t.literal(e)
	case ast.IdentKind:
		if k, ok := t.boundUnits[e.AsIdent()]; ok && t.bound[e.AsIdent()] != "" {
			t.units[e.ID()] = k
		}
		return t.ident(e.AsIdent())
	case ast.SelectKind:
		return t.sel(e)
	case ast.ListKind:
		var items []string
		els := e.AsList().Elements()
		for _, el := range els {
			s, why := t.value(el)
			if why != "" {
				return "", why
			}
			items = append(items, s)
		}
		if len(items) == 0 {
			return "<< >>", ""
		}
		if levels := decList(t.typeOf(e)); levels > 0 {
			// Decimal items in one unit, the finest of them.
			k := 0
			for _, el := range els {
				k = max(k, t.k(el))
			}
			for i, el := range els {
				if t.loose[el.ID()] && k > t.k(el) {
					return "", whyRounding
				}
				if k > t.k(el) {
					t.arithmetic()
					t.m.checkMagnitudeAt(t, el, k)
				}
				items[i] = t.rescale(items[i], levels-1, k-t.k(el))
			}
			t.units[e.ID()] = k
		}
		return "<<" + strings.Join(items, ", ") + ">>", ""
	case ast.CallKind:
		return t.call(e)
	case ast.ComprehensionKind:
		return t.comprehension(e)
	}
	return "", whyDyn
}

// spineOp reports whether e passes the spine on to its operands: &&,
// ||, ! and a boolean conditional (to its branches, not its condition).
func (t *tlaTr) spineOp(e ast.Expr) bool {
	if e.Kind() != ast.CallKind {
		return false
	}
	switch e.AsCall().FunctionName() {
	case operators.LogicalAnd, operators.LogicalOr, operators.LogicalNot:
		return true
	case operators.Conditional:
		return t.typeOf(e).Kind() == types.BoolKind
	}
	return false
}

// value translates a value that is not itself a boolean condition: an
// operand, a list item, a map's body. A failure goes up (a boolean
// inside it never becomes an unknown on its own).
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
		t.nums = append(t.nums, int64(v))
		t.numeral(int64(v))
		return intLit(int64(v)), ""
	case types.Uint:
		if uint64(v) > math.MaxInt64 {
			return "", whyDyn
		}
		t.nums = append(t.nums, int64(v))
		t.numeral(int64(v))
		return intLit(int64(v)), ""
	case types.Double:
		n, whole, why := t.m.scaleLiteral(float64(v))
		if why != "" {
			return "", why
		}
		t.nums = append(t.nums, n)
		t.numeral(n)
		if whole != "" {
			t.whole[e.ID()] = whole
		}
		return intLit(n), ""
	case types.String:
		lit, ok := t.m.stringLiteral(string(v))
		if !ok {
			return "", whyLiteral
		}
		return lit, ""
	}
	if d, ok := expr.DecimalLiteral(e.AsLiteral()); ok {
		return t.decimalLiteral(e, d)
	}
	return "", whyDyn
}

// decimalLiteral writes an exact decimal literal as an integer in units of
// 10^-(k × scale), k the least that holds its places (1 for one on the
// module's grid).
func (t *tlaTr) decimalLiteral(e ast.Expr, d decimal.Decimal) (string, string) {
	sc := t.m.scale
	if sc < 0 {
		return "", whyDecimal
	}
	k := 1
	if p := d.Places(); p > sc {
		if sc == 0 {
			return "", whyRounding
		}
		k = (p + sc - 1) / sc
	}
	if k*sc > tlaMaxPlaces {
		return "", whyPlaces
	}
	c, places := d.Parts()
	c.Mul(c, pow10(k*sc-places))
	if !c.IsInt64() || !tlcRange(c.Int64()) {
		if l := "the literal " + d.String(); !slices.Contains(t.m.outRange, l) {
			t.m.outRange = append(t.m.outRange, l)
		}
		return "", ""
	}
	n := c.Int64()
	t.units[e.ID()] = k
	if k == 1 {
		t.nums = append(t.nums, n)
		t.numeral(n)
		if d.IsInt() {
			if w, err := d.Int64(); err == nil {
				t.whole[e.ID()] = intLit(w)
			}
		}
	}
	return intLit(n), ""
}

// tlaMaxPlaces bounds the places an exact decimal expression is written
// at: 10^9 times a value of the bounds is near TLC's integers.
const tlaMaxPlaces = 9

// k is an expression's units (see units).
func (t *tlaTr) k(e ast.Expr) int {
	if k, ok := t.units[e.ID()]; ok {
		return k
	}
	if numKind(t.typeOf(e)) == numInt {
		return 0
	}
	return 1
}

// scaleBy writes x times Scale^d (x in units k, the result in k + d).
func scaleBy(x string, d int) string {
	if d <= 0 {
		return x
	}
	f := "Scale"
	for i := 1; i < d; i++ {
		f = "(" + f + " * Scale)"
	}
	if !strings.HasPrefix(x, "(") || !strings.HasSuffix(x, ")") {
		x = paren(x)
	}
	return "(" + x + " * " + f + ")"
}

// markLoose marks every expression that reads a loose field (a number,
// or a decimal with no declared scale the module can hold), from the
// checked types alone: a comprehension's variable over a loose range is
// loose in its body (us.exists(a, a == 0.25), ps.map(l, l.p).exists(…)),
// and a variable shadows a field of its name.
func (t *tlaTr) markLoose() {
	t.looseWalk(t.a.Expr(), nil, 0)
}

// looseWalk marks e and what under it reads a loose field, binders the
// comprehension variables in scope (true: over a loose range).
func (t *tlaTr) looseWalk(e ast.Expr, binders map[string]bool, depth int) bool {
	if depth > 4*expr.MaxNesting {
		t.loose[e.ID()] = true // past any real nesting: assume the worst
		return true
	}
	loose := false
	switch e.Kind() {
	case ast.IdentKind:
		if l, ok := binders[e.AsIdent()]; ok {
			loose = l
		} else if t.env.self != nil {
			loose = t.looseRead(model.FieldNamed(t.env.self, e.AsIdent()))
		}
	case ast.SelectKind:
		loose = t.looseRead(t.selectedField(e, binders))
	case ast.ComprehensionKind:
		loose = t.looseComprehension(e.AsComprehension(), binders, depth)
	}
	if e.Kind() != ast.ComprehensionKind {
		for _, c := range exprChildren(e) {
			if t.looseWalk(c, binders, depth+1) {
				loose = true
			}
		}
	}
	if loose {
		t.loose[e.ID()] = true
	}
	return loose
}

func (t *tlaTr) looseRead(f *model.Field) bool { return f != nil && t.m.looseField(f) }

// selectedField is the field a selection reads, when known: of an object
// type, or of self or event written by name (not a variable's).
func (t *tlaTr) selectedField(e ast.Expr, binders map[string]bool) *model.Field {
	sel := e.AsSelect()
	if o := t.m.objectOf(t.typeOf(sel.Operand())); o != nil {
		return model.FieldNamed(o, sel.FieldName())
	}
	op := sel.Operand()
	if op.Kind() != ast.IdentKind {
		return nil
	}
	if _, bound := binders[op.AsIdent()]; bound {
		return nil
	}
	switch {
	case op.AsIdent() == model.VarSelf && t.env.self != nil:
		return model.FieldNamed(t.env.self, sel.FieldName())
	case op.AsIdent() == model.VarEvent && t.env.event != nil:
		return model.FieldNamed(t.env.event, sel.FieldName())
	}
	return nil
}

// looseComprehension walks a comprehension: its variables are loose when
// its range is.
func (t *tlaTr) looseComprehension(c ast.ComprehensionExpr, binders map[string]bool, depth int) bool {
	r := t.looseWalk(c.IterRange(), binders, depth+1)
	inner := maps.Clone(binders)
	if inner == nil {
		inner = map[string]bool{}
	}
	inner[c.IterVar()] = r
	if c.HasIterVar2() {
		inner[c.IterVar2()] = r
	}
	inner[c.AccuVar()] = false
	loose := r
	for _, x := range []ast.Expr{c.AccuInit(), c.LoopCondition(), c.LoopStep(), c.Result()} {
		if t.looseWalk(x, inner, depth+1) {
			loose = true
		}
	}
	return loose
}

// decList is how many list levels ty has above a decimal (0 for a
// decimal), or -1 when it is no decimal nor list of them.
func decList(ty *types.Type) int {
	for n := 0; ty != nil && n <= 8; n++ {
		if isDecimal(ty) {
			return n
		}
		if ty.Kind() != types.ListKind || len(ty.Parameters()) != 1 {
			return -1
		}
		ty = ty.Parameters()[0]
	}
	return -1
}

// rescale writes x, a decimal or a list (levels deep) of decimals, d
// units finer: each value times Scale^d.
func (t *tlaTr) rescale(x string, levels, d int) string {
	if d <= 0 {
		return x
	}
	if levels <= 0 {
		return scaleBy(x, d)
	}
	rs, i := t.m.names.take("rs"), t.m.names.take("i")
	return "(LET " + rs + " == " + x + " IN [" + i + " \\in DOMAIN " + rs + " |-> " + t.rescale(rs+"["+i+"]", levels-1, d) + "])"
}

// align brings two decimal values (or lists of them, of one type) a and
// b, translated as x and y, to the larger of their units, which it
// returns. A loose one meets nothing finer than its grid: a CEL value
// off the grid could, and the verdict would be trusted.
func (t *tlaTr) align(a, b ast.Expr, x, y string) (string, string, int, string) {
	levels := decList(t.typeOf(a))
	ka, kb := t.k(a), t.k(b)
	if t.loose[a.ID()] && kb > ka || t.loose[b.ID()] && ka > kb {
		return "", "", 0, whyRounding
	}
	k := max(ka, kb)
	if ka != kb {
		t.arithmetic()
		t.m.checkMagnitudeAt(t, a, k)
		t.m.checkMagnitudeAt(t, b, k)
	}
	return t.rescale(x, levels, k-ka), t.rescale(y, max(levels, decList(t.typeOf(b))), k-kb), k, ""
}

// exprChildren are an expression's direct sub-expressions.
func exprChildren(e ast.Expr) []ast.Expr {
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
			out = append(out, en.AsMapEntry().Key(), en.AsMapEntry().Value())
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

// isDecimal reports whether ty is CEL's exact decimal.
func isDecimal(ty *types.Type) bool { return expr.IsDecimalType(ty) }

// unreadable says why a read of f is an unknown: it may be absent, or its
// enum is finer than the scale. "" when it reads.
func (m *tlaModule) unreadable(f *model.Field) string {
	switch {
	case !required(f):
		return whyOptional
	case m.offGrid(f):
		return whyRounding
	case m.unmodelledNumber(f):
		return whyDecimal
	}
	return ""
}

func fieldOf(o *model.Object, name string) *model.Field {
	if o == nil {
		return nil
	}
	return model.FieldNamed(o, name)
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
	f := model.FieldNamed(o, name)
	why := t.m.unreadable(f)
	if why == whyOptional && o == t.env.self && !t.m.offGrid(f) && t.presentRead(name) != "" {
		why = "" // read exactly once known written
	}
	if why != "" {
		return "", why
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
		// has(x.f): a required field is always there, and so is x when
		// every link of its chain is (translating x refuses an optional
		// one); whether another field is there is not modelled.
		o := t.m.objectOf(t.typeOf(op))
		self := t.env.self != nil && t.isVar(op, model.VarSelf)
		event := t.env.event != nil && t.isVar(op, model.VarEvent)
		switch {
		case self:
			o = t.env.self
		case event:
			o = t.env.event
		}
		switch f := fieldOf(o, s.FieldName()); {
		case f == nil:
			return "", whyDyn
		case !required(f) && self && t.presentRead(f.Name) != "":
			return "TRUE", "" // known written: there; else the spine's unknown
		case !required(f):
			return "", whyOptional
		}
		if !self && !event {
			if _, why := t.value(op); why != "" {
				return "", why
			}
		}
		return "TRUE", ""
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
		if why := t.m.unreadable(model.FieldNamed(t.env.event, s.FieldName())); why != "" {
			return "", why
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
	if why := t.m.unreadable(model.FieldNamed(o, s.FieldName())); why != "" {
		return "", why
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
	case types.OpaqueKind:
		if isDecimal(ty) {
			return numDec
		}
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
	if op, ok := expr.PrivateOperator(fn); ok {
		fn = op // the decimal rewrite's private function stands for the operator
	}
	switch fn {
	case operators.LogicalAnd, operators.LogicalOr:
		op := " /\\ "
		if fn == operators.LogicalOr {
			op = " \\/ "
		}
		x, why := t.boolOf(args[0])
		if why != "" {
			return "", why
		}
		y, why := t.boolOf(args[1])
		if why != "" {
			return "", why
		}
		return "(" + x + op + y + ")", ""
	case operators.LogicalNot:
		x, why := t.boolOf(args[0])
		if why != "" {
			return "", why
		}
		return "(~" + paren(x) + ")", ""
	case operators.NotStrictlyFalse:
		return t.tr(args[0])
	case operators.Conditional:
		return t.conditional(e, args)
	case operators.Equals, operators.NotEquals:
		return t.equality(args[0], args[1], fn == operators.NotEquals)
	case operators.Less, operators.LessEquals, operators.Greater, operators.GreaterEquals:
		t.allowCounts(args[0], args[1])
		x, y, why := t.numbers(args[0], args[1])
		if why != "" {
			return "", why
		}
		op := map[string]string{operators.Less: "<", operators.LessEquals: "<=", operators.Greater: ">", operators.GreaterEquals: ">="}[fn]
		return "(" + x + " " + op + " " + y + ")", ""
	case operators.Add, operators.Subtract, operators.Multiply:
		return t.arith(e, fn, args)
	case operators.Divide, operators.Modulo:
		k, ok := t.litRat(args[1]) // a minus folded in: n / -2
		if numKind(t.typeOf(e)) != numInt || !ok || !k.IsInt() || k.Sign() == 0 || !k.Num().IsInt64() {
			return "", whyDivision
		}
		d := intLit(k.Num().Int64())
		t.arithmetic()
		t.numeral(k.Num().Int64())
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
		return t.negate(e, args)
	case operators.In:
		return t.in(args[0], args[1])
	case operators.Index, operators.OptIndex, operators.OptSelect:
		return "", whyIndex
	case "size", "int", "double", "sum", "decimal":
		return t.builtin(e, fn, args)
	case expr.RoundFn, expr.DivideFn:
		return t.rounding(e, fn, args)
	case "timestamp", "duration":
		if s, why, ok := t.timeLiteral(fn, args); ok {
			return s, why
		}
	case "getFullYear", "getMonth", "getDate", "getDayOfMonth", "getDayOfWeek", "getHours", "getMinutes", "getSeconds":
		if s, why, ok := t.timeGetter(fn, args); ok {
			return s, why
		}
	}
	return t.unsupported(e, fn, args)
}

// negate is unary minus: of a literal, the literal (-5, a constant); of
// anything else, arithmetic.
func (t *tlaTr) negate(e ast.Expr, args []ast.Expr) (string, string) {
	if numKind(t.typeOf(e)) == numNone || numKind(t.typeOf(e)) == numDec && t.m.scale < 0 {
		return "", whyType(t.typeOf(e))
	}
	x, why := t.value(args[0])
	if why != "" {
		return "", why
	}
	if w, ok := t.whole[args[0].ID()]; ok {
		t.whole[e.ID()] = "(-" + paren(w) + ")"
	}
	if k, ok := t.units[args[0].ID()]; ok {
		t.units[e.ID()] = k
	}
	if args[0].Kind() == ast.LiteralKind && len(t.nums) > 0 {
		t.nums[len(t.nums)-1] = -t.nums[len(t.nums)-1] // -5 is the literal, not 5
		if t.cur != nil && len(t.cur.nums) > 0 {
			t.cur.nums[len(t.cur.nums)-1] = -t.cur.nums[len(t.cur.nums)-1]
		}
	} else {
		t.arithmetic()
	}
	return "(-" + paren(x) + ")", ""
}

// conditional is c ? a : b; a boolean branch may become an unknown (when
// outside any binder), a value branch may not.
func (t *tlaTr) conditional(e ast.Expr, args []ast.Expr) (string, string) {
	// The condition may not become an unknown on its own: c ? a : b is an
	// error when c is, whatever a and b are (a free c would make
	// c ? true : true true), so a condition that fails makes the whole
	// conditional fail, lifted above it.
	old := t.spine
	t.spine = false
	cond, why := t.tr(args[0])
	t.spine = old
	if why != "" {
		return "", why
	}
	branch := t.value
	if t.typeOf(e).Kind() == types.BoolKind {
		branch = t.boolOf
	}
	a, why := branch(args[1])
	if why != "" {
		return "", why
	}
	b, why := branch(args[2])
	if why != "" {
		return "", why
	}
	if decList(t.typeOf(e)) >= 0 {
		var k int
		if a, b, k, why = t.align(args[1], args[2], a, b); why != "" {
			return "", why
		}
		t.units[e.ID()] = k
	}
	return "(IF " + cond + " THEN " + a + " ELSE " + b + ")", ""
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

// scaleLiteral writes v as an integer in units of 10^-scale, decided on
// its decimal text (the shortest that reads back as v, as written in
// the expression): a literal finer than the scale is not translated.
// whole is v as an integer when v is a whole number.
func (m *tlaModule) scaleLiteral(v float64) (n int64, whole, why string) {
	if m.scale < 0 {
		return 0, "", whyDecimal
	}
	r, ok := decimalRat(v)
	if !ok {
		return 0, "", whyDecimal
	}
	if r.IsInt() && r.Num().IsInt64() && r.Num().CmpAbs(big.NewInt(1e12)) <= 0 {
		whole = intLit(r.Num().Int64())
	}
	sr := new(big.Rat).Mul(r, new(big.Rat).SetInt(pow10(m.scale)))
	if !sr.IsInt() {
		return 0, "", whyRounding
	}
	if !sr.Num().IsInt64() || !tlcRange(sr.Num().Int64()) {
		if l := "the literal " + sr.FloatString(0); !slices.Contains(m.outRange, l) {
			m.outRange = append(m.outRange, l)
		}
		return 0, "", ""
	}
	return sr.Num().Int64(), whole, ""
}

// decimalRat is v's shortest decimal text as an exact rational.
func decimalRat(v float64) (*big.Rat, bool) {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return nil, false
	}
	return new(big.Rat).SetString(strconv.FormatFloat(v, 'g', -1, 64))
}

// stringLiteral writes s through the module's one pool of string values
// (enum values, state values and literals alike, so a value TLA+ strings
// cannot hold, escaped, never meets an ASCII literal of the same text),
// and so into Strings.
func (m *tlaModule) stringLiteral(s string) (string, bool) {
	if len(s) > tlaMaxLiteral {
		return "", false
	}
	if _, ok := m.vals.by[s]; !ok && !m.g.tla().enumStrings[s] {
		if len(m.strs) >= tlaMaxLiterals {
			return "", false
		}
		m.strs = append(m.strs, s)
	}
	return m.vals.lit(s), true
}
