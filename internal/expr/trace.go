package expr

// Traces (docs/project-behaviour.md, Why a rule failed: traces): a second
// evaluation of an expression by its own program, which records each
// sub-expression's value (cel-go's OptTrackState), walked over the checked
// AST into model.Trace's flat list. The verdict never comes from here: the
// production program and its options are untouched, and model.TraceResult
// drops a trace whose root disagrees with the verdict.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/common/operators"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
	"cel.dev/cel-go/common/types/traits"
	"cel.dev/cel-go/interpreter"

	"github.com/SandwichLabs/domainforge/internal/exprlex"
	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/textsafe"
)

// Limits of the value writer.
const (
	// maxTraceMapKeys is the most keys of a map value the writer sorts;
	// past it the value is shown as its size.
	maxTraceMapKeys = 1024
	// maxTraceError is the most code points of a node's error.
	maxTraceError = 512
)

var _ model.Tracer = (*compiled)(nil)

// traceProg is an expression's trace program, built on first use: the
// same source checked as compile checks it, in an environment that also
// records macro calls (all, exists, has…), with the production program's
// options plus state tracking.
type traceProg struct {
	once  sync.Once
	build func() (*cel.Ast, *cel.Env, error)
	prg   cel.Program
	a     *ast.AST
	src   []rune
	toks  []exprlex.Token
	err   error
	// vars and objects are the declared types, for a node that reads a
	// field: a date field's value is written as its day.
	vars    map[string]*model.ExprType
	objects map[string][]model.ExprField
}

func (tp *traceProg) make() {
	checked, env, err := tp.build()
	if err != nil {
		tp.err = err
		return
	}
	tp.prg, tp.err = env.Program(checked, append(programOptions(), cel.EvalOptions(cel.OptTrackState))...)
	tp.a = checked.NativeRep()
	tp.src = []rune(checked.Source().Content())
	tp.toks = exprlex.Scan(tp.src)
}

// traceEnv is env(vars) over a base that records macro calls, for the
// trace program only.
func (s *scope) traceEnv(vars []model.ExprVar) (*cel.Env, error) {
	s.traceMu.Lock()
	defer s.traceMu.Unlock()
	if s.traceScope == nil {
		base, err := s.base.Extend(cel.EnableMacroCallTracking())
		if err != nil {
			return nil, err
		}
		s.traceScope = &scope{base: base, objects: s.objects, envs: map[string]*cel.Env{}}
	}
	return s.traceScope.env(vars)
}

func newTraceProg(s *scope, vars []model.ExprVar, src string, check func(*types.Type) string, what string, rootWant *types.Type) *traceProg {
	types := make(map[string]*model.ExprType, len(vars))
	for i := range vars {
		types[vars[i].Name] = &vars[i].Type
	}
	return &traceProg{vars: types, objects: s.objects, build: func() (*cel.Ast, *cel.Env, error) {
		env, err := s.traceEnv(vars)
		if err != nil {
			return nil, nil, err
		}
		checked, issues := checkSrc(env, src, check, what, rootWant)
		if issues != nil {
			return nil, nil, fmt.Errorf("the trace's check disagreed: %s", issues[0].Message)
		}
		return checked, env, nil
	}}
}

// Trace evaluates the expression on bound values with its trace program
// (model.Tracer), under the same cost and time limits as Eval.
func (c *compiled) Trace(ctx context.Context, vars map[string]any) (*model.Trace, error) {
	tp := c.trace
	if tp == nil {
		return nil, errors.New("the expression has no trace program")
	}
	tp.once.Do(tp.make)
	if tp.err != nil {
		return nil, tp.err
	}
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	out, det, err := tp.prg.ContextEval(ctx, vars)
	var st interpreter.EvalState
	if det != nil {
		st = det.State()
	}
	root := out
	if err != nil {
		root = types.WrapErr(err)
	}
	return buildTrace(tp, st, root), nil
}

// tnode is a node before the caps.
type tnode struct {
	parent, depth int
	start, end    int
	op            string
	state         string
	val           ref.Val
	err           string
	logic         string // &&, ||, ?: or comprehension: how decided spreads
	kids          []int
	decided       bool
	text          string
	textCut       bool
	raw           []byte
	shown         string
	valueCut      bool
	opaque        bool
	sortList      bool // a list built over a map: written sorted
	line          string
	typ           *model.ExprType // the declared type of a field it reads, else nil
}

type walker struct {
	tp    *traceProg
	info  *ast.SourceInfo
	st    interpreter.EvalState
	nodes []tnode
	spans map[int64][2]int
}

func buildTrace(tp *traceProg, st interpreter.EvalState, root ref.Val) *model.Trace {
	w := &walker{tp: tp, info: tp.a.SourceInfo(), st: st, spans: map[int64][2]int{}}
	w.visit(tp.a.Expr(), -1, 0, root)
	w.decide(0)
	return w.finish()
}

func (w *walker) state(e ast.Expr) (ref.Val, bool) {
	if w.st == nil {
		return nil, false
	}
	return w.st.Value(e.ID())
}

// push adds a node for e with value v (nil: skipped).
func (w *walker) push(e ast.Expr, parent, depth int, v ref.Val) int {
	lo, hi := w.span(e)
	n := tnode{parent: parent, depth: depth, op: w.op(e), start: lo, end: hi, typ: w.declType(e, 0)}
	switch {
	case v == nil:
		n.state = model.TraceSkipped
	case types.IsError(v):
		n.state, n.val = model.TraceError, v
		n.err = textsafe.ClipRunes(errorText(v), maxTraceError)
	default:
		n.state, n.val = model.TraceValue, v
	}
	w.nodes = append(w.nodes, n)
	i := len(w.nodes) - 1
	if parent >= 0 {
		w.nodes[parent].kids = append(w.nodes[parent].kids, i)
	}
	return i
}

func errorText(v ref.Val) string {
	if e, ok := v.(*types.Err); ok {
		return evalError(e).Error()
	}
	return fmt.Sprint(v.Value())
}

// visit lists e, which has a value (or an error) v, and what is under it.
func (w *walker) visit(e ast.Expr, parent, depth int, v ref.Val) {
	i := w.push(e, parent, depth, v)
	if mc, ok := w.info.GetMacroCall(e.ID()); ok {
		call := mc.AsCall()
		switch {
		case call.FunctionName() == "has":
			return // one node: has(x.f)
		case e.Kind() == ast.ComprehensionKind:
			// One node and its range: the inside's values are those of
			// whichever iteration wrote them last.
			w.nodes[i].logic = "comprehension"
			if call.IsMemberFunction() {
				if t := findID(e, call.Target().ID()); t != nil {
					w.child(t, i, depth)
					w.mapOrder(i, t)
				}
			}
			return
		}
	}
	switch e.Kind() {
	case ast.ComprehensionKind:
		w.nodes[i].logic = "comprehension"
		w.child(e.AsComprehension().IterRange(), i, depth)
		w.mapOrder(i, e.AsComprehension().IterRange())
		return
	case ast.CallKind:
		switch fn := e.AsCall().FunctionName(); fn {
		case operators.LogicalAnd, operators.LogicalOr:
			w.nodes[i].logic = w.nodes[i].op
			for _, x := range flatten(e, fn) {
				if xv, ok := w.state(x); ok {
					w.visit(x, i, depth+1, xv)
				} else {
					w.push(x, i, depth+1, nil)
				}
			}
			return
		case operators.Conditional:
			w.nodes[i].logic = "?:"
			w.conditional(e, i, depth+1, v)
			return
		}
	}
	for _, c := range traceChildren(e) {
		w.child(c, i, depth)
	}
}

// mapOrder marks comprehension i's value for sorting when it is a list
// built over a map (m.map(k, k)): its order is a map's iteration order,
// which is not fixed.
func (w *walker) mapOrder(i int, rng ast.Expr) {
	rv, ok := w.state(rng)
	n := &w.nodes[i]
	if ok && isMapper(rv) && n.state == model.TraceValue && isLister(n.val) {
		n.sortList = true
	}
}

// child lists c under parent when it has a value; one without is part of
// a fused attribute (order in order.total, 10 in items[10]) or an
// argument that a strict call's error left unevaluated: not listed, but
// what is under it with a value is, under parent.
func (w *walker) child(c ast.Expr, parent, depth int) {
	if v, ok := w.state(c); ok {
		w.visit(c, parent, depth+1, v)
		return
	}
	if _, ok := w.info.GetMacroCall(c.ID()); ok && c.Kind() == ast.ComprehensionKind {
		return // never inside a loop
	}
	for _, g := range traceChildren(c) {
		w.child(g, parent, depth)
	}
}

// conditional lists c ? a : b: the condition, the branch taken (with the
// whole's value when cel-go recorded none for it, as for a fused field
// read) and the other branch skipped.
func (w *walker) conditional(e ast.Expr, i, depth int, v ref.Val) {
	args := e.AsCall().Args()
	if len(args) != 3 {
		return
	}
	cond, then, els := args[0], args[1], args[2]
	cv, cok := w.state(cond)
	tv, tok := w.state(then)
	ev, eok := w.state(els)
	taken := -1
	switch {
	case cok && cv == types.True:
		taken = 1
	case cok && cv == types.False:
		taken = 2
	case !cok && tok && !eok:
		taken, cv, cok = 1, types.True, true
	case !cok && eok && !tok:
		taken, cv, cok = 2, types.False, true
	}
	if cok {
		w.visit(cond, i, depth, cv)
	}
	if taken < 0 {
		return
	}
	branch := func(x ast.Expr, xv ref.Val, ok bool, isTaken bool) {
		switch {
		case !isTaken:
			w.push(x, i, depth, nil)
		case ok:
			w.visit(x, i, depth, xv)
		case v != nil:
			w.visit(x, i, depth, v)
		}
	}
	branch(then, tv, tok, taken == 1)
	branch(els, ev, eok, taken == 2)
}

// flatten lists the operands of a chain of one logical operator (the
// parser balances a && b && c && d), in source order.
func flatten(e ast.Expr, fn string) []ast.Expr {
	var out []ast.Expr
	for _, a := range e.AsCall().Args() {
		if a.Kind() == ast.CallKind && a.AsCall().FunctionName() == fn {
			out = append(out, flatten(a, fn)...)
			continue
		}
		out = append(out, a)
	}
	return out
}

// traceChildren are the sub-expressions a trace lists under e: a call's
// target and arguments, a list's elements, a map's keys and values, a
// selection's operand; a comprehension's range only.
func traceChildren(e ast.Expr) []ast.Expr {
	if e.Kind() == ast.ComprehensionKind {
		return []ast.Expr{e.AsComprehension().IterRange()}
	}
	return children(e)
}

// findID finds the expression with id under e (outside loops' insides
// too: a macro's target sits in its expansion).
func findID(e ast.Expr, id int64) ast.Expr {
	var found ast.Expr
	ast.PreOrderVisit(e, ast.NewExprVisitor(func(x ast.Expr) {
		if found == nil && x.ID() == id {
			found = x
		}
	}))
	return found
}

// traceOps names CEL's operators as written.
var traceOps = map[string]string{
	operators.LogicalAnd: "&&", operators.LogicalOr: "||", operators.LogicalNot: "!", operators.Negate: "-",
	operators.Conditional: "?:", operators.Index: "[]", operators.In: "in",
	operators.Equals: "==", operators.NotEquals: "!=", operators.Less: "<", operators.LessEquals: "<=",
	operators.Greater: ">", operators.GreaterEquals: ">=", operators.Add: "+", operators.Subtract: "-",
	operators.Multiply: "*", operators.Divide: "/", operators.Modulo: "%",
}

// op is e's operator or function as the user wrote it.
func (w *walker) op(e ast.Expr) string {
	if mc, ok := w.info.GetMacroCall(e.ID()); ok {
		call := mc.AsCall()
		name := call.FunctionName()
		if e.Kind() != ast.ComprehensionKind && call.IsMemberFunction() && call.Target().Kind() == ast.IdentKind {
			return call.Target().AsIdent() + "." + name // math.greatest
		}
		return name
	}
	switch e.Kind() {
	case ast.LiteralKind:
		return "literal"
	case ast.ListKind:
		return "list"
	case ast.MapKind, ast.StructKind:
		return "object"
	case ast.ComprehensionKind:
		return "comprehension"
	case ast.SelectKind:
		if e.AsSelect().IsTestOnly() {
			return "has"
		}
	case ast.CallKind:
		fn := e.AsCall().FunctionName()
		if op, ok := PrivateOperator(fn); ok {
			fn = op
		}
		if op, ok := traceOps[fn]; ok {
			return op
		}
		return fn
	}
	return ""
}

// decide marks the nodes that determined node i's value, top down
// (docs/project-behaviour.md, Why a rule failed: traces).
func (w *walker) decide(i int) {
	n := &w.nodes[i]
	n.decided = true
	kids := slices.Clone(n.kids)
	pick := func(keep func(k *tnode) bool) []int {
		var out []int
		for _, k := range kids {
			if keep(&w.nodes[k]) {
				out = append(out, k)
			}
		}
		return out
	}
	isErr := func(k *tnode) bool { return k.state == model.TraceError }
	var chosen []int
	switch {
	case n.state == model.TraceError:
		chosen = pick(isErr)
		if n.logic == "?:" && len(chosen) == 0 {
			chosen = pick(func(k *tnode) bool { return k.state != model.TraceSkipped })
		}
	case n.logic == "&&" || n.logic == "||":
		decisive := types.Bool(n.logic == "||") // || is decided by its true operands
		if n.val == decisive {
			chosen = pick(func(k *tnode) bool { return k.state == model.TraceValue && k.val == decisive })
			if len(chosen) == 0 {
				chosen = pick(isErr)
			}
		} else {
			chosen = pick(func(k *tnode) bool { return k.state != model.TraceSkipped })
		}
	default: // ?: (the condition and the branch taken), a comprehension's range, any other node's operands
		chosen = pick(func(k *tnode) bool { return k.state != model.TraceSkipped })
	}
	for _, k := range chosen {
		w.decide(k)
	}
}

// finish writes the nodes' text and values, applies the caps (the
// decided nodes first), renumbers them in pre-order and words the why.
func (w *walker) finish() *model.Trace {
	src := w.tp.src
	t := &model.Trace{Source: string(src)}
	for i := range w.nodes {
		n := &w.nodes[i]
		lo, hi := max(0, min(n.start, len(src))), max(0, min(n.end, len(src)))
		if hi < lo {
			hi = lo
		}
		n.start, n.end = lo, hi
		n.text, n.textCut = cutMiddle(src[lo:hi], model.MaxTraceText)
		n.line, _ = cutMiddle([]rune(oneLine(src, w.tp.toks, lo, hi)), model.MaxTraceText)
		switch {
		case n.state == model.TraceValue && n.sortList:
			l, _ := n.val.(traits.Lister) // mapOrder checked it
			n.raw, n.shown, n.valueCut, n.opaque = writeSorted(l, model.MaxSimValue)
		case n.state == model.TraceValue:
			n.raw, n.shown, n.valueCut, n.opaque = writeValue(n.val, model.MaxSimValue, n.typ, w.tp.objects)
		}
	}
	keep := make([]bool, len(w.nodes))
	count, bytes := 0, 0
	add := func(i int) bool {
		n := &w.nodes[i]
		size := len(n.text) + len(n.raw) + len(n.err)
		switch {
		case count >= model.MaxTraceNodes:
			t.Truncated = model.TraceCutNodes
			return false
		case bytes+size > model.MaxTraceBytes:
			t.Truncated = model.TraceCutBytes
			return false
		}
		keep[i] = true
		count++
		bytes += size
		return true
	}
	full := true
	for i := range w.nodes {
		if w.nodes[i].decided && !add(i) {
			full = false
			break
		}
	}
	if full {
		for i := range w.nodes {
			if !w.nodes[i].decided && !add(i) {
				break
			}
		}
	}
	ids := make([]int, len(w.nodes))
	for i := range w.nodes {
		if !keep[i] {
			continue
		}
		n := &w.nodes[i]
		ids[i] = len(t.Nodes) + 1
		tn := model.TraceNode{ID: ids[i], Depth: n.depth, Start: n.start, End: n.end, Text: n.text, TextCut: n.textCut, TextLine: n.line,
			Op: n.op, State: n.state, Error: n.err, Decided: n.decided, ValueCut: n.valueCut, Opaque: n.opaque, Shown: n.shown}
		if n.parent >= 0 {
			tn.Parent = ids[n.parent]
		}
		if n.state == model.TraceValue {
			var v any = json.RawMessage(n.raw)
			tn.Value = &v
		}
		t.Nodes = append(t.Nodes, tn)
	}
	t.Why = why(t.Nodes)
	return t
}

// declType is the declared type of what e reads: a variable (a field by
// name, self, event), a field of an object it reads, an element of a list
// it reads; nil for anything computed (docs/contract.md, Dates and other
// values: only a read of a declared date is written as a day).
func (w *walker) declType(e ast.Expr, depth int) *model.ExprType {
	if depth > MaxNesting {
		return nil
	}
	switch e.Kind() {
	case ast.IdentKind:
		return w.tp.vars[e.AsIdent()]
	case ast.SelectKind:
		sel := e.AsSelect()
		if sel.IsTestOnly() {
			return nil
		}
		return declaredField(w.tp.objects, w.declType(sel.Operand(), depth+1), sel.FieldName())
	case ast.CallKind:
		call := e.AsCall()
		if call.FunctionName() == operators.Index && len(call.Args()) == 2 {
			if t := w.declType(call.Args()[0], depth+1); t != nil && t.Kind == model.ExprList {
				return t.Elem
			}
		}
	}
	return nil
}
