package expr

// Traces (docs/project-behaviour.md, Why a rule failed: traces): a second
// evaluation of an expression by its own program, which records each
// sub-expression's value (cel-go's OptTrackState), walked over the checked
// AST into model.Trace's flat list. The verdict never comes from here: the
// production program and its options are untouched, and model.TraceResult
// drops a trace whose root disagrees with the verdict.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/common/operators"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
	"cel.dev/cel-go/common/types/traits"
	"cel.dev/cel-go/interpreter"

	"github.com/SandwichLabs/domainforge/internal/model"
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
	toks  []token
	err   error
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
	tp.toks = scanTokens(tp.src)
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
	return &traceProg{build: func() (*cel.Ast, *cel.Env, error) {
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
	n := tnode{parent: parent, depth: depth, op: w.op(e), start: lo, end: hi}
	switch {
	case v == nil:
		n.state = model.TraceSkipped
	case types.IsError(v):
		n.state, n.val = model.TraceError, v
		n.err = clipRunes(errorText(v), maxTraceError)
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

// span is e's text in the source, [start, end) in code points: built from
// the tokens at the anchors cel-go records (a token's start, never its
// stop), then widened over brackets the text opens or closes.
func (w *walker) span(e ast.Expr) (int, int) {
	lo, hi := w.tokSpan(e)
	if lo < 0 {
		if r, ok := w.info.GetOffsetRange(e.ID()); ok && int(r.Start) <= len(w.tp.src) {
			return int(r.Start), int(r.Start)
		}
		return 0, 0
	}
	return w.tp.toks[lo].start, w.tp.toks[hi].end
}

// anchor is the index of the token at e's recorded offset, or -1.
func (w *walker) anchor(id int64) int {
	r, ok := w.info.GetOffsetRange(id)
	if !ok {
		return -1
	}
	return tokenAt(w.tp.toks, int(r.Start))
}

func (w *walker) tokSpan(e ast.Expr) (int, int) { //nolint:gocognit // one flat case per kind of expression
	if s, ok := w.spans[e.ID()]; ok {
		return s[0], s[1]
	}
	lo, hi := -1, -1
	join := func(a, b int) {
		if a < 0 || b < 0 {
			return
		}
		if lo < 0 || a < lo {
			lo = a
		}
		if b > hi {
			hi = b
		}
	}
	toks := w.tp.toks
	a := w.anchor(e.ID())
	closer := func(i int) int {
		if i >= 0 && toks[i].kind == tokOpen && toks[i].match >= 0 {
			return toks[i].match
		}
		return i
	}
	if mc, ok := w.info.GetMacroCall(e.ID()); ok {
		call := mc.AsCall()
		if call.IsMemberFunction() {
			join(w.tokSpan(call.Target()))
			join(a, closer(a))
		} else {
			join(w.nameStart(a), closer(a))
		}
	} else {
		switch e.Kind() {
		case ast.IdentKind:
			join(a, a)
		case ast.LiteralKind:
			join(a, a)
			if a >= 0 && toks[a].kind == tokMinus && a+1 < len(toks) && toks[a+1].kind == tokNumber {
				join(a+1, a+1) // -1: one literal
			}
		case ast.SelectKind:
			join(w.tokSpan(e.AsSelect().Operand()))
			join(a, a)
			if a >= 0 && toks[a].kind == tokDot && a+1 < len(toks) && toks[a+1].kind == tokIdent {
				join(a+1, a+1)
			}
		case ast.CallKind:
			for _, c := range children(e) {
				join(w.tokSpan(c))
			}
			call := e.AsCall()
			switch {
			case a >= 0 && toks[a].kind == tokOpen && !call.IsMemberFunction() && call.FunctionName() != operators.Index:
				join(w.nameStart(a), closer(a)) // size(…), math.abs(…)
			default:
				join(a, closer(a))
			}
		case ast.ListKind, ast.MapKind:
			for _, c := range children(e) {
				join(w.tokSpan(c))
			}
			join(a, closer(a))
		case ast.StructKind:
			for _, c := range children(e) {
				join(w.tokSpan(c))
			}
			join(w.nameStart(a), closer(a))
		case ast.ComprehensionKind:
			join(w.tokSpan(e.AsComprehension().IterRange()))
			join(a, closer(a))
		}
	}
	lo, hi = balance(toks, lo, hi)
	w.spans[e.ID()] = [2]int{lo, hi}
	return lo, hi
}

// nameStart moves a global call's start from its ( back over its name
// (size, math.greatest); the ( itself when no name precedes it.
func (w *walker) nameStart(a int) int {
	toks := w.tp.toks
	if a < 0 {
		return a
	}
	j := a
	for j-1 >= 0 && toks[j-1].kind == tokIdent {
		j--
		if j-2 >= 0 && toks[j-1].kind == tokDot && toks[j-2].kind == tokIdent {
			j--
			continue
		}
		break
	}
	return j
}

// balance widens [lo, hi] until every bracket in it has its match in it:
// a closer whose opener is before lo ((a + b) * c) pulls lo back, an
// opener whose closer is after hi pushes hi on.
func balance(toks []token, lo, hi int) (int, int) {
	if lo < 0 {
		return lo, hi
	}
	for changed := true; changed; {
		changed = false
		for i := lo; i <= hi; i++ {
			m := toks[i].match
			switch {
			case m < 0:
			case m < lo:
				lo, changed = m, true
			case m > hi:
				hi, changed = m, true
			}
		}
	}
	return lo, hi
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
			n.raw, n.shown, n.valueCut, n.opaque = writeValue(n.val, model.MaxSimValue)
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

// oneLine is src[lo:hi] on one line, for the why and text output: a run
// of whitespace (or a comment's line break) outside string literals is
// one space; inside a string literal nothing is collapsed, and a line
// break or tab is written escaped (\n, \t), so two strings that differ
// only in their spaces never read alike.
func oneLine(src []rune, toks []token, lo, hi int) string {
	var b strings.Builder
	space := false
	i := lo
	flush := func() {
		if space && b.Len() > 0 {
			b.WriteByte(' ')
		}
		space = false
	}
	for _, t := range toks {
		if t.end <= lo || t.start >= hi {
			continue
		}
		for ; i < t.start; i++ { // between tokens: whitespace and comments
			if src[i] == ' ' || src[i] == '\t' || src[i] == '\n' || src[i] == '\r' || src[i] == '\f' || src[i] == '\v' {
				space = true
				continue
			}
			flush()
			b.WriteRune(src[i])
		}
		flush()
		for i = max(t.start, lo); i < min(t.end, hi); i++ {
			switch c := src[i]; {
			case t.kind == tokString && c == '\n':
				b.WriteString(`\n`)
			case t.kind == tokString && c == '\r':
				b.WriteString(`\r`)
			case t.kind == tokString && c == '\t':
				b.WriteString(`\t`)
			default:
				b.WriteRune(c)
			}
		}
	}
	return b.String()
}

// comparisons are the operators a why clause names with their operands.
var comparisons = []string{"==", "!=", "<", "<=", ">", ">=", "in"}

// maxWhyOperand is the most code points of an operand's text in a clause.
const maxWhyOperand = 40

// why words what decided the result, in source order, at most
// MaxTraceWhy clauses of one line each, walking the decided tree from the
// root:
//   - an error nearest the leaves: "TEXT could not be evaluated: ERROR";
//   - a comparison with no decided comparison under it: "TEXT is VALUE
//     (OPERAND = VALUE, …)", constants (literals, calls on literals) left
//     out; a ! over one: "!(X) is VALUE (X is VALUE, OPERAND = VALUE)";
//   - a node whose decided children are all reads or constants: worded
//     as a comparison is;
//   - any other node names its decided reads ("a || n > 5 is false (a =
//     false)"), then each decided child that is not a read has its own.
func why(nodes []model.TraceNode) []string { //nolint:gocognit // one walk, one case per kind of clause
	kids := make([][]int, len(nodes))
	for i, n := range nodes {
		if n.Parent > 0 {
			kids[n.Parent-1] = append(kids[n.Parent-1], i)
		}
	}
	// constant: a literal, or a node whose children are all constants;
	// below: a decided comparison is under the node.
	constant := make([]bool, len(nodes))
	below := make([]bool, len(nodes))
	isCmp := func(i int) bool { return nodes[i].Decided && slices.Contains(comparisons, nodes[i].Op) }
	for i := len(nodes) - 1; i >= 0; i-- {
		constant[i] = nodes[i].Op == "literal" ||
			len(kids[i]) > 0 && !slices.ContainsFunc(kids[i], func(k int) bool { return !constant[k] })
		below[i] = slices.ContainsFunc(kids[i], func(k int) bool { return isCmp(k) || below[k] })
	}
	leaf := func(k int) bool { return len(kids[k]) == 0 || constant[k] }
	cmpClause := func(k int) bool { return isCmp(k) && !below[k] && !constant[k] }
	text := func(k int) string { return lineOf(nodes[k]) }
	operands := func(ks []int) []string {
		var parts []string
		for _, k := range ks {
			if !constant[k] && nodes[k].State == model.TraceValue {
				t, _ := cutMiddle([]rune(text(k)), maxWhyOperand)
				parts = append(parts, t+" = "+nodes[k].Shown)
			}
		}
		return parts
	}
	var out []string
	add := func(c string, parts []string) {
		if len(parts) > 0 {
			c += " (" + strings.Join(parts, ", ") + ")"
		}
		out = append(out, clipRunes(c, model.MaxTraceWhyText))
	}
	var emit func(i int)
	emit = func(i int) {
		if len(out) >= model.MaxTraceWhy {
			return
		}
		n := nodes[i]
		var decided []int
		for _, k := range kids[i] {
			if nodes[k].Decided {
				decided = append(decided, k)
			}
		}
		is := text(i) + " is " + n.Shown
		switch {
		case n.State == model.TraceError:
			errs := 0
			for _, k := range decided {
				if nodes[k].State == model.TraceError {
					errs++
					emit(k)
				}
			}
			if errs == 0 {
				add(text(i)+" could not be evaluated: "+strings.Join(strings.Fields(n.Error), " "), nil)
			}
			return
		case constant[i]:
			return
		case leaf(i):
			if i == 0 {
				add(is, nil) // the whole is a read
			}
			return
		case n.Op == "!" && len(decided) == 1 && cmpClause(decided[0]):
			k := decided[0]
			var ks []int
			for _, g := range kids[k] {
				if nodes[g].Decided {
					ks = append(ks, g)
				}
			}
			add(is, append([]string{text(k) + " is " + nodes[k].Shown}, operands(ks)...))
			return
		case cmpClause(i):
			add(is, operands(decided))
			return
		}
		var reads, others []int
		for _, k := range decided {
			if leaf(k) {
				reads = append(reads, k)
			} else {
				others = append(others, k)
			}
		}
		if len(others) == 0 {
			add(is, operands(decided))
			return
		}
		if parts := operands(reads); len(parts) > 0 {
			add(is, parts)
		}
		for _, k := range others {
			emit(k)
		}
	}
	if len(nodes) > 0 {
		emit(0)
	}
	return out
}

// lineOf is a node's text on one line (TextLine; Text when there is none).
func lineOf(n model.TraceNode) string {
	if n.TextLine != "" {
		return n.TextLine
	}
	return strings.Join(strings.Fields(n.Text), " ")
}

// cutMiddle is s, or, past n code points, its first n/2-1 and last n/2
// with … between.
func cutMiddle(s []rune, n int) (string, bool) {
	if len(s) <= n {
		return string(s), false
	}
	head, tail := n/2-1, n/2
	return string(s[:head]) + "…" + string(s[len(s)-tail:]), true
}

// clipRunes cuts s to n code points, the last one …
func clipRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n-1]) + "…"
}

// writeValue writes a CEL value as JSON, as model.PayloadValue writes a
// bound value (a decimal and a timestamp as text, a duration as 1h30m,
// map keys sorted), within max bytes: it walks the value and stops at the
// budget, never marshalling a large value whole. A value past it is
// text, cut; one with no payload form is "<its type>", opaque. shown is
// the value for people: a decimal, a timestamp or a duration without
// quotes.
func writeValue(v ref.Val, max int) (raw []byte, shown string, cut, opaque bool) {
	vw := &valueWriter{max: max}
	vw.write(v, 0)
	if vw.cut {
		b := vw.b
		if len(b) > max {
			b = b[:max]
		}
		for len(b) > 0 && !utf8.Valid(b) {
			b = b[:len(b)-1] // never split a UTF-8 sequence
		}
		text := string(b) + fmt.Sprintf("… (truncated: over %d bytes)", max)
		raw = jsonString(text)
		return raw, text, true, vw.opaque
	}
	shown = string(vw.b)
	switch x := v.(type) {
	case decVal:
		shown = x.d.String()
	case types.Timestamp, types.Duration:
		shown = vw.text
	case types.Double:
		if f := float64(x); math.IsNaN(f) || math.IsInf(f, 0) {
			shown = vw.text
		}
	}
	if vw.opaque && len(vw.b) > 0 && vw.b[0] == '"' {
		shown = vw.text
	}
	return vw.b, shown, false, vw.opaque
}

// writeSorted writes a list as writeValue does, its elements sorted by
// their JSON: a list a comprehension built over a map, whose order is the
// map's iteration order, so a trace is the same every run.
func writeSorted(l traits.Lister, max int) (raw []byte, shown string, cut, opaque bool) {
	size, _ := l.Size().(types.Int)
	if size > maxTraceMapKeys {
		text := fmt.Sprintf("a list of %d items… (truncated: over %d bytes)", size, max)
		raw = jsonString(text)
		return raw, text, true, false
	}
	elems := make([]string, 0, size)
	for it := l.Iterator(); it.HasNext() == types.True; {
		r, _, c, o := writeValue(it.Next(), max)
		elems = append(elems, string(r))
		cut, opaque = cut || c, opaque || o
	}
	slices.Sort(elems)
	b := []byte("[" + strings.Join(elems, ",") + "]")
	if len(b) > max {
		b = b[:max]
		for len(b) > 0 && !utf8.Valid(b) {
			b = b[:len(b)-1]
		}
		text := string(b) + fmt.Sprintf("… (truncated: over %d bytes)", max)
		raw = jsonString(text)
		return raw, text, true, opaque
	}
	return b, string(b), cut, opaque
}

// jsonString quotes s as JSON, without HTML escapes (the CLI's output
// has none).
func jsonString(s string) []byte {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
}

type valueWriter struct {
	b      []byte
	max    int
	cut    bool
	opaque bool
	text   string // the last scalar written as text, unquoted
}

func (vw *valueWriter) full() bool {
	if len(vw.b) > vw.max {
		vw.cut = true
	}
	return vw.cut
}

func (vw *valueWriter) str(s string) {
	vw.text = s
	if len(s) > vw.max+1 {
		s = s[:vw.max+1] // the rest is past the budget anyway
		for len(s) > 0 && !utf8.ValidString(s) {
			s = s[:len(s)-1]
		}
		vw.cut = true
	}
	vw.b = append(vw.b, jsonString(s)...)
	vw.full()
}

func (vw *valueWriter) write(v ref.Val, depth int) {
	if vw.full() {
		return
	}
	if depth > MaxNesting {
		vw.cut = true
		return
	}
	switch x := v.(type) {
	case types.String:
		vw.str(string(x))
	case types.Bool:
		vw.b = strconv.AppendBool(vw.b, bool(x))
	case types.Null:
		vw.b = append(vw.b, "null"...)
	case types.Int:
		vw.b = strconv.AppendInt(vw.b, int64(x), 10)
	case types.Uint:
		vw.b = strconv.AppendUint(vw.b, uint64(x), 10)
	case types.Double:
		f := float64(x)
		switch {
		case math.IsNaN(f):
			vw.str("NaN")
		case math.IsInf(f, 1):
			vw.str("+Inf")
		case math.IsInf(f, -1):
			vw.str("-Inf")
		default:
			n, _ := json.Marshal(f)
			vw.b = append(vw.b, n...)
		}
	case decVal:
		vw.str(x.d.String())
	case types.Timestamp:
		vw.str(x.UTC().Format(time.RFC3339Nano))
	case types.Duration:
		vw.str(x.Duration.String())
	default:
		l, isList := v.(traits.Lister)
		m, isMap := v.(traits.Mapper)
		switch {
		case isList:
			vw.list(l, depth)
		case isMap:
			vw.mapping(m, depth)
		default:
			vw.opaque = true
			vw.str("<" + v.Type().TypeName() + ">")
		}
	}
	vw.full()
}

func isLister(v ref.Val) bool { _, ok := v.(traits.Lister); return ok }
func isMapper(v ref.Val) bool { _, ok := v.(traits.Mapper); return ok }

func (vw *valueWriter) list(l traits.Lister, depth int) {
	vw.b = append(vw.b, '[')
	first := true
	for it := l.Iterator(); it.HasNext() == types.True; {
		if vw.full() {
			return
		}
		if !first {
			vw.b = append(vw.b, ',')
		}
		first = false
		vw.write(it.Next(), depth+1)
	}
	vw.b = append(vw.b, ']')
}

func (vw *valueWriter) mapping(m traits.Mapper, depth int) {
	size, _ := m.Size().(types.Int)
	if size > maxTraceMapKeys {
		vw.cut = true
		vw.b = append(vw.b, fmt.Sprintf("a map of %d keys", size)...)
		return
	}
	keys := make([]string, 0, size)
	for it := m.Iterator(); it.HasNext() == types.True; {
		k, ok := it.Next().(types.String)
		if !ok {
			vw.opaque = true
			vw.str("<map>")
			return
		}
		keys = append(keys, string(k))
	}
	slices.Sort(keys)
	vw.b = append(vw.b, '{')
	for i, k := range keys {
		if vw.full() {
			return
		}
		if i > 0 {
			vw.b = append(vw.b, ',')
		}
		vw.str(k)
		vw.b = append(vw.b, ':')
		val, _ := m.Find(types.String(k))
		if val == nil {
			val = types.NullValue
		}
		vw.write(val, depth+1)
	}
	vw.b = append(vw.b, '}')
}
