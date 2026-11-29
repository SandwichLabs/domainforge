package tlacheck

import (
	"context"
	"slices"
	"time"
)

// yieldEvery is how often a run calls Options.Yield.
const yieldEvery = 50 * time.Millisecond

// machine evaluates expressions and enumerates actions over one state at a
// time. It is single-threaded; a run makes one.
type machine struct {
	sp     *Spec
	lim    Limits
	consts []Value
	cache  []Value // constant definitions without parameters, by id
	busy   []bool
	over   map[*Def]*Def // definitions the .cfg replaces (Def <- Other)

	cur      []Value // the current state (nil: no state, as for ASSUME)
	next     []Value // the next state being built; nil slots are unassigned
	initMode bool    // Init: unprimed variables are the ones being built

	depth     int // nested operator calls
	edepth    int // nested evaluation
	steps     uint64
	clock     func() time.Time
	deadline  time.Time
	ctx       context.Context // nil: never canceled
	yield     func()          // Options.Yield
	lastYield time.Time       // when it last yielded
	at        Expr            // the last application evaluated, for an error's position
	atStack   []Value
	boolSet   *SetVal
}

// env is a frame of bound values: an operator's arguments, a quantifier's
// names, a LET's definitions.
type env struct {
	parent *env
	vals   []Value
}

// env1 is a frame of one value, allocated with it.
type env1 struct {
	env
	one [1]Value
}

func (e *env) get(up, idx int) Value {
	for range up {
		e = e.parent
	}
	return e.vals[idx]
}

// letSlot is a LET definition in its frame: a lazily evaluated value, or
// an operator with parameters.
type letSlot struct {
	def   *Def
	env   *env
	val   Value
	state uint8 // 0 not evaluated, 1 being evaluated, 2 done
}

func (*letSlot) vkind() vkind { return kOp }

// opValue is an operator passed as an argument (LAMBDA, or a definition).
type opValue struct {
	arity int
	call  func([]Value) Value
}

func (*opValue) vkind() vkind { return kOp }

func newMachine(sp *Spec, lim Limits, clock func() time.Time) *machine {
	m := &machine{
		sp:    sp,
		lim:   lim,
		cache: make([]Value, len(sp.topDefs)),
		busy:  make([]bool, len(sp.topDefs)),
		clock: clock,
	}
	m.boolSet = &SetVal{elems: []Value{Bool(false), Bool(true)}}
	if lim.MaxTime > 0 {
		m.deadline = clock().Add(lim.MaxTime)
	}
	return m
}

func (m *machine) checkSize(n int64, what string) {
	if n > m.lim.MaxSetSize {
		panic(evalPanic{errSpace("%s has %d elements, over the cap of %d", what, n, m.lim.MaxSetSize)})
	}
}

// tick counts work, and stops the run past its time.
func (m *machine) tick() {
	m.steps++
	if m.steps&0x3FF != 0 {
		return
	}
	if !m.deadline.IsZero() && m.clock().After(m.deadline) {
		// A cap on the run, not an error at a place: no position.
		panic(bail{errf(CodeTimeout, "the run took longer than its cap of %s", m.lim.MaxTime)})
	}
	if m.yield != nil {
		// On elapsed time, not steps: a step can be long.
		if now := m.clock(); now.Sub(m.lastYield) >= yieldEvery {
			m.yield()
			m.lastYield = m.clock()
		}
	}
	if m.ctx != nil && m.ctx.Err() != nil {
		panic(bail{errf(CodeCanceled, "the run was canceled")})
	}
}

func (m *machine) varName(idx int) string { return m.sp.vars[idx].Name }

func (m *machine) readVar(idx int, primed bool) Value {
	switch {
	case m.initMode:
		if primed {
			throw(CodeEval, "%s' in Init", m.varName(idx))
		}
		if v := m.next[idx]; v != nil {
			return v
		}
		throw(CodeEval, "%s is read in Init before it is given a value", m.varName(idx))
	case primed:
		if m.next == nil {
			throw(CodeEval, "%s' outside an action", m.varName(idx))
		}
		if v := m.next[idx]; v != nil {
			return v
		}
		throw(CodeEval, "%s' is read before it is given a value", m.varName(idx))
	case m.cur == nil:
		throw(CodeEval, "the variable %s in a constant expression", m.varName(idx))
	}
	return m.cur[idx]
}

func (m *machine) evalBool(e Expr, en *env) bool {
	v := m.eval(e, en)
	b, ok := v.(Bool)
	if !ok {
		m.at = e
		throw(CodeEval, "a %s (%s) where a boolean is expected", kindName(v), short(v))
	}
	return bool(b)
}

// eval evaluates e. Its depth, every kind of nesting together, is capped:
// the stack is the one bound MaxNesting and MaxCallDepth do not give alone.
func (m *machine) eval(e Expr, en *env) Value {
	m.edepth++
	if m.edepth > m.lim.MaxEvalDepth {
		panic(bail{errAt(CodeTooLarge, e.pos(), "evaluation nested more than %d deep", m.lim.MaxEvalDepth)})
	}
	v := m.eval1(e, en)
	m.edepth--
	return v
}

func (m *machine) eval1(e Expr, en *env) Value {
	switch e := e.(type) {
	case *NumLit:
		return checkInt(e.V)
	case *StrLit:
		if e.val != nil {
			return e.val
		}
		return Str(e.V)
	case *BoolLit:
		return Bool(e.V)
	case *SetConst:
		if e.Name == "BOOLEAN" {
			return m.boolSet
		}
		return &InfSet{name: "STRING"}
	case *Ident:
		return m.ident(e, en)
	case *OpApp:
		return m.opApp(e, en)
	case *Junction:
		for _, it := range e.Items {
			b := m.evalBool(it, en)
			if b == e.Or {
				return Bool(b)
			}
		}
		return Bool(!e.Or)
	case *IfExpr:
		if m.evalBool(e.Cond, en) {
			return m.eval(e.Then, en)
		}
		return m.eval(e.Else, en)
	case *CaseExpr:
		return m.eval(m.caseArm(e, en), en)
	case *LetExpr:
		return m.eval(e.Body, m.letFrame(e, en))
	case *Quant:
		return Bool(m.quant(e, en))
	case *BoxAction, *AngleAction, *Fair:
		m.at = e
		throw(CodeUnsupported, "a temporal formula where a value is expected")
	case *Lambda:
		return m.lambda(e, en)
	}
	return m.evalData(e, en)
}

// caseArm is the value of the first CASE arm whose guard holds, or OTHER.
func (m *machine) caseArm(e *CaseExpr, en *env) Expr {
	for _, a := range e.Arms {
		if m.evalBool(a.Guard, en) {
			return a.Val
		}
	}
	if e.Other == nil {
		m.at = e
		throw(CodeEval, "no arm of the CASE applies")
	}
	return e.Other
}

// evalData evaluates the expressions that build values: sets, tuples,
// records, functions.
func (m *machine) evalData(e Expr, en *env) Value {
	switch e := e.(type) {
	case *SetEnum:
		return newSet(m.args(e.Elems, en))
	case *SetFilter:
		return m.filter(e, en)
	case *SetMap:
		return m.setMap(e, en)
	case *TupleLit:
		return Tuple(m.args(e.Elems, en))
	case *RecordLit:
		if e.sorted == nil {
			return mkRecord(e.Names, m.args(e.Vals, en))
		}
		vals := make([]Value, len(e.slot))
		for j, x := range e.Vals {
			vals[e.slot[j]] = m.eval(x, en)
		}
		return &Record{Names: e.sorted, Vals: vals}
	case *RecordSet:
		sets := m.args(e.Sets, en)
		for _, s := range sets {
			asSet(s)
		}
		r := mkRecord(e.Names, sets)
		return &RecordSetV{names: r.Names, sets: r.Vals, sz: m}
	case *FuncCons:
		return m.funcCons(e, en)
	case *FuncSet:
		d, r := m.eval(e.Dom, en), m.eval(e.Rng, en)
		asSet(d)
		asSet(r)
		return &FuncSetV{dom: d, rng: r, sz: m}
	case *Except:
		v := m.eval(e.Fn, en)
		for _, u := range e.Updates {
			v = m.update(v, u.Path, u.Val, en)
		}
		return v
	case *At:
		return m.atStack[len(m.atStack)-1]
	case *FuncApp:
		return m.funcApp(e, en)
	case *FieldAcc:
		r := m.eval(e.Rec, en)
		m.at = e
		if r.vkind() != kFcn {
			throw(CodeEval, "the field %s of a %s (%s)", e.Field, kindName(r), short(r))
		}
		var v Value
		var ok bool
		if rec, isRec := r.(*Record); isRec {
			v, ok = rec.field(e.Field)
		} else {
			v, ok = apply(r, Str(e.Field))
		}
		if !ok {
			throw(CodeEval, "%s has no field %s", short(r), e.Field)
		}
		return v
	}
	m.at = e
	throw(CodeEval, "an expression the evaluator does not know (%T)", e)
	return nil
}

func (m *machine) funcApp(e *FuncApp, en *env) Value {
	f := m.eval(e.Fn, en)
	var x Value
	if len(e.Args) == 1 {
		x = m.eval(e.Args[0], en)
	} else {
		x = Tuple(m.args(e.Args, en))
	}
	m.at = e
	v, ok := apply(f, x)
	if !ok {
		throw(CodeEval, "%s applied to %s, which is not in its domain", short(f), short(x))
	}
	return v
}

// slotOf is the LET definition a reference names, in its frame.
func slotOf(en *env, rf *ref) *letSlot {
	s, ok := en.get(rf.up, rf.idx).(*letSlot)
	if !ok {
		throw(CodeEval, "a LET definition's frame does not hold it")
	}
	return s
}

// primedVar is the variable of x'.
func primedVar(e *OpApp) int {
	id, ok := e.Args[0].(*Ident)
	if !ok {
		throw(CodeUnsupported, "priming an expression other than a variable")
	}
	return id.ref.idx
}

func (m *machine) letFrame(e *LetExpr, en *env) *env {
	frame := &env{parent: en, vals: make([]Value, len(e.Defs))}
	for i, d := range e.Defs {
		frame.vals[i] = &letSlot{def: d, env: frame}
	}
	return frame
}

func (m *machine) lambda(l *Lambda, en *env) *opValue {
	return &opValue{arity: len(l.Params), call: func(args []Value) Value {
		return m.eval(l.Body, &env{parent: en, vals: args})
	}}
}

func (m *machine) defOp(d *Def, defEnv *env) *opValue {
	return &opValue{arity: len(d.Params), call: func(args []Value) Value {
		return m.callDef(d, args, defEnv)
	}}
}

func (m *machine) args(es []Expr, en *env) []Value {
	if len(es) == 0 {
		return nil
	}
	vs := make([]Value, len(es))
	for i, a := range es {
		vs[i] = m.eval(a, en)
	}
	return vs
}

func (m *machine) ident(e *Ident, en *env) Value {
	rf := &e.ref
	switch rf.kind {
	case refVar:
		return m.readVar(rf.idx, false)
	case refConst:
		return m.consts[rf.idx]
	case refBound:
		return en.get(rf.up, rf.idx)
	case refBuiltin:
		if rf.builtin == bSelectSeq {
			s := m.eval(e.Args[0], en)
			var op *opValue
			switch a := e.Args[1].(type) {
			case *Lambda:
				op = m.lambda(a, en)
			case *Ident:
				op = m.defRefOp(a, en)
			}
			m.at = e
			return m.callBuiltin(bSelectSeq, []Value{s, op})
		}
		args := m.args(e.Args, en)
		m.at = e
		return m.callBuiltin(rf.builtin, args)
	case refDef:
		if rf.let {
			slot := slotOf(en, rf)
			if len(slot.def.Params) > 0 {
				return m.callDef(slot.def, m.args(e.Args, en), slot.env)
			}
			return m.force(slot)
		}
		d := rf.def
		if d.constant && m.over[d] == nil {
			return m.constDef(d)
		}
		args := m.args(e.Args, en)
		m.at = e
		return m.callDef(d, args, nil)
	}
	m.at = e
	throw(CodeEval, "unresolved name %s", e.Name)
	return nil
}

func (m *machine) defRefOp(a *Ident, en *env) *opValue {
	if a.ref.let {
		slot := slotOf(en, &a.ref)
		return m.defOp(slot.def, slot.env)
	}
	return m.defOp(a.ref.def, nil)
}

func (m *machine) force(s *letSlot) Value {
	switch s.state {
	case 2:
		return s.val
	case 1:
		throw(CodeEval, "the LET definition %s refers to itself", s.def.Name)
	}
	s.state = 1
	s.val = m.eval(s.def.Body, s.env)
	s.state = 2
	return s.val
}

func (m *machine) constDef(d *Def) Value {
	if v := m.cache[d.id]; v != nil {
		return v
	}
	if m.busy[d.id] {
		throw(CodeEval, "the definition %s refers to itself", d.Name)
	}
	m.busy[d.id] = true
	save := m.cur
	saveNext, saveInit := m.next, m.initMode
	m.cur, m.next, m.initMode = nil, nil, false
	v := m.eval(d.Body, nil)
	m.cur, m.next, m.initMode = save, saveNext, saveInit
	m.busy[d.id] = false
	m.cache[d.id] = v
	return v
}

func (m *machine) callDef(d *Def, args []Value, defEnv *env) Value {
	if o := m.over[d]; o != nil {
		d = o
	}
	m.depth++
	if m.depth > m.lim.MaxCallDepth {
		throw(CodeTooLarge, "operator calls nested more than %d deep (in %s)", m.lim.MaxCallDepth, d.Name)
	}
	en := defEnv
	if len(d.Params) > 0 {
		en = &env{parent: defEnv, vals: args}
	}
	v := m.eval(d.Body, en)
	m.depth--
	return v
}

func (m *machine) opApp(e *OpApp, en *env) Value {
	switch e.Op {
	case "'":
		return m.readVar(primedVar(e), true)
	case "~":
		return Bool(!m.evalBool(e.Args[0], en))
	case "=>":
		if !m.evalBool(e.Args[0], en) {
			return Bool(true)
		}
		return Bool(m.evalBool(e.Args[1], en))
	case "<=>":
		return Bool(m.evalBool(e.Args[0], en) == m.evalBool(e.Args[1], en))
	case "=", "/=":
		a, b := m.eval(e.Args[0], en), m.eval(e.Args[1], en)
		m.at = e
		return Bool(equal(a, b) == (e.Op == "="))
	case `\in`, `\notin`:
		a, b := m.eval(e.Args[0], en), m.eval(e.Args[1], en)
		m.at = e
		return Bool(asSet(b).member(a) == (e.Op == `\in`))
	case `\subseteq`, `\supseteq`:
		a, b := m.eval(e.Args[0], en), m.eval(e.Args[1], en)
		if e.Op == `\supseteq` {
			a, b = b, a
		}
		m.at = e
		return Bool(subsetEq(a, b))
	case `\subset`, `\supset`:
		a, b := m.eval(e.Args[0], en), m.eval(e.Args[1], en)
		if e.Op == `\supset` {
			a, b = b, a
		}
		m.at = e
		return Bool(subsetEq(a, b) && !setEqual(a, b))
	case `\cup`, `\cap`, `\`:
		a, b := m.eval(e.Args[0], en), m.eval(e.Args[1], en)
		m.at = e
		return m.setOp(e.Op, a, b)
	case "UNION":
		s := m.eval(e.Args[0], en)
		asSet(s)
		return &UnionV{of: s, sz: m}
	case "DOMAIN":
		f := m.eval(e.Args[0], en)
		m.at = e
		if t, ok := f.(Tuple); ok {
			return &Interval{lo: 1, hi: int64(len(t)), sz: m}
		}
		return &SetVal{elems: fcnDomain(f)}
	case "ENABLED":
		return Bool(m.enabled(e.Args[0], en))
	case "UNCHANGED":
		vars := m.unchangedVars(e.Args[0], en, nil)
		for _, idx := range vars {
			if !equal(m.readVar(idx, true), m.readVar(idx, false)) {
				return Bool(false)
			}
		}
		return Bool(true)
	case "[]", "<>":
		m.at = e
		throw(CodeUnsupported, "the temporal operator %s where a value is expected", e.Op)
	}
	if e.builtin != bNone {
		args := m.args(e.Args, en)
		m.at = e
		return m.callBuiltin(e.builtin, args)
	}
	m.at = e
	throw(CodeUnsupported, "the operator %s is outside the subset", e.Op)
	return nil
}

// setOp is \cup, \cap or \: computed when both sets are finite and
// normalised, lazy otherwise.
func (m *machine) setOp(op string, a, b Value) Value {
	sa, sb := asSet(a), asSet(b)
	fa, oka := sa.(*SetVal)
	fb, okb := sb.(*SetVal)
	if !oka || !okb {
		return &BinSetV{op: op, a: a, b: b, sz: m}
	}
	switch op {
	case `\cup`:
		m.checkSize(int64(len(fa.elems)+len(fb.elems)), "a union")
		return newSet(append(slices.Clone(fa.elems), fb.elems...))
	case `\cap`:
		var out []Value
		for _, v := range fa.elems {
			if fb.member(v) {
				out = append(out, v)
			}
		}
		return &SetVal{elems: out}
	}
	var out []Value
	for _, v := range fa.elems {
		if !fb.member(v) {
			out = append(out, v)
		}
	}
	return &SetVal{elems: out}
}

// boundSets evaluates bounds to one element list per name.
func (m *machine) boundSets(bs []Bound, en *env) [][]Value {
	var out [][]Value
	for _, b := range bs {
		s := m.eval(b.Set, en)
		m.at = b.Set
		elems := asSet(s).raw()
		for range b.Names {
			out = append(out, elems)
		}
	}
	return out
}

// each calls f with a fresh frame for every choice of the bound names'
// values; f returns true to stop.
func (m *machine) each(sets [][]Value, en *env, f func(*env) bool) bool {
	vals := make([]Value, len(sets))
	var rec func(i int) bool
	rec = func(i int) bool {
		if i == len(sets) {
			if len(vals) == 1 {
				// One allocation for the frame and its value.
				fr := &env1{env: env{parent: en}}
				fr.one[0] = vals[0]
				fr.vals = fr.one[:]
				return f(&fr.env)
			}
			return f(&env{parent: en, vals: slices.Clone(vals)})
		}
		for _, v := range sets[i] {
			m.tick()
			vals[i] = v
			if rec(i + 1) {
				return true
			}
		}
		return false
	}
	return rec(0)
}

func (m *machine) quant(e *Quant, en *env) bool {
	sets := m.boundSets(e.Bounds, en)
	found := m.each(sets, en, func(fr *env) bool {
		return m.evalBool(e.Body, fr) != e.All
	})
	return found != e.All
}

func (m *machine) filter(e *SetFilter, en *env) Value {
	base := m.eval(e.Set, en)
	asSet(base)
	pred := func(v Value) bool {
		return m.evalBool(e.Pred, &env{parent: en, vals: []Value{v}})
	}
	if e.lazy {
		return &FilterV{base: base, pred: pred, sz: m}
	}
	var out []Value
	for _, v := range normal(base) {
		m.tick()
		if pred(v) {
			out = append(out, v)
		}
	}
	return &SetVal{elems: out}
}

func (m *machine) setMap(e *SetMap, en *env) Value {
	sets := m.boundSets(e.Bounds, en)
	n := int64(1)
	for _, s := range sets {
		n = mulCap(n, int64(len(s)))
	}
	m.checkSize(n, "a set {e : x \\in S}")
	out := make([]Value, 0, n)
	m.each(sets, en, func(fr *env) bool {
		out = append(out, m.eval(e.Elem, fr))
		return false
	})
	return &MapV{elems: out}
}

func (m *machine) funcCons(e *FuncCons, en *env) Value {
	var sets [][]Value
	for _, b := range e.Bounds {
		s := m.eval(b.Set, en)
		m.at = b.Set
		elems := normal(s)
		for range b.Names {
			sets = append(sets, elems)
		}
	}
	n := int64(1)
	for _, s := range sets {
		n = mulCap(n, int64(len(s)))
	}
	m.checkSize(n, "a function [x \\in S |-> e]")
	dom := make([]Value, 0, n)
	vals := make([]Value, 0, n)
	m.each(sets, en, func(fr *env) bool {
		if len(sets) == 1 {
			dom = append(dom, fr.vals[0])
		} else {
			dom = append(dom, Tuple(slices.Clone(fr.vals)))
		}
		vals = append(vals, m.eval(e.Body, fr))
		return false
	})
	return mkFcn(dom, vals)
}

// update is one EXCEPT clause: the value at path replaced by val, with @
// the value there before. A path outside the function's domain changes
// nothing, as [f EXCEPT ![x] = e] is defined on DOMAIN f.
func (m *machine) update(v Value, path []ExceptStep, val Expr, en *env) Value {
	if len(path) == 0 {
		m.atStack = append(m.atStack, v)
		nv := m.eval(val, en)
		m.atStack = m.atStack[:len(m.atStack)-1]
		return nv
	}
	var key Value
	if path[0].Index == nil {
		key = Str(path[0].Field)
		if v.vkind() != kFcn {
			throw(CodeEval, "EXCEPT !.%s of a %s (%s)", path[0].Field, kindName(v), short(v))
		}
	} else {
		key = m.eval(path[0].Index, en)
	}
	old, ok := apply(v, key)
	if !ok {
		return v
	}
	nv := m.update(old, path[1:], val, en)
	switch f := v.(type) {
	case Tuple:
		n, _ := key.(Int)
		t := slicesCloneTuple(f)
		t[int(n)-1] = nv
		return t
	case *Record:
		name, _ := key.(Str)
		i, _ := slices.BinarySearch(f.Names, string(name))
		vals := slices.Clone(f.Vals)
		vals[i] = nv
		return &Record{Names: f.Names, Vals: vals}
	case *Fcn:
		i, _ := slices.BinarySearchFunc(f.Dom, key, compare)
		vals := slices.Clone(f.Vals)
		vals[i] = nv
		return &Fcn{Dom: f.Dom, Vals: vals}
	}
	return v
}
