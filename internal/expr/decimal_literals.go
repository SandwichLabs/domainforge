package expr

// Fractional literals: which literal-only subtrees are decimals (expected-type propagation), and their text.

import (
	"fmt"
	"slices"
	"strings"
	"unicode"

	"cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/common/operators"
	"cel.dev/cel-go/common/overloads"
	"cel.dev/cel-go/common/types"

	"github.com/SandwichLabs/domainforge/internal/decimal"
)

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
// ?: and function arguments (project-behaviour.md, Exact decimals).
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
