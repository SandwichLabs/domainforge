package expr

// Checking an expression with decimals: the literal rule's two passes, and the rewrite of operator calls into private functions.

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/common/operators"
	"cel.dev/cel-go/common/overloads"
	"cel.dev/cel-go/common/types"

	"github.com/SandwichLabs/domainforge/internal/decimal"
)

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
	if t == nil || depth > MaxEqualDepth {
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
	if t == nil || depth > MaxEqualDepth {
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
	if t == nil || depth > MaxEqualDepth {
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
