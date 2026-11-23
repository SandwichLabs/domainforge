package tlacheck

import (
	"context"
	"slices"
	"sync"
	"time"
)

// Verdict is a run's outcome.
type Verdict string

const (
	Holds    Verdict = "holds"    // the whole state space explored, every check holds
	Violated Verdict = "violated" // a check is violated: Result.Check
)

// Result is a finished run.
type Result struct {
	Verdict Verdict
	// Check is the check violated, or the one checked ("" for none).
	Check string
	// Kind is "invariant", "property" or "".
	Kind string
	// Distinct is the number of distinct states found in the model (states
	// a CONSTRAINT drops are not counted). For a holding run and a violated
	// property, the whole state space's.
	Distinct int64
	// Initial is true when an initial state violates the invariant: TLC
	// reports no count then.
	Initial bool
	// Depth is a violated invariant's shortest trace's length in states.
	Depth int
	// Trace is the counterexample: for an invariant, the shortest path to
	// the violating state; for a property, a path to a cycle, which starts
	// at Loop (the last state then steps back to Trace[Loop], or stutters
	// when Stutter).
	Trace   []Step
	Loop    int
	Stutter bool
	// Generated counts the successor states computed.
	Generated int64
	// Workers is how many workers explored the state space. The result
	// does not depend on it: each BFS level's successors are merged in one
	// fixed order.
	Workers int
	// Memory is the most memory the stored states took, in bytes, as
	// counted for Limits.MaxMemory.
	Memory int64
}

// Step is one state of a trace and the action that reached it ("" for an
// initial state).
type Step struct {
	Action string `json:"action"`
	Line   int    `json:"line,omitempty"`
	State  []Var  `json:"state"`
}

// Var is a variable's value, printed as TLA+.
type Var struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// Options are a run's settings.
type Options struct {
	Limits Limits
	// Clock is the time source for MaxTime (nil: time.Now).
	Clock func() time.Time
	// Workers is how many goroutines expand each BFS level (0 or 1: one).
	// Every count, verdict and trace is the same at any number.
	Workers int
	// Context, when set, stops the run once it is done (CodeCanceled).
	Context context.Context
	// Yield, when set, is called about every 50 ms of a run, from its
	// goroutines: the playground's lets the worker's event loop run, so a
	// cancel can reach a long check.
	Yield func()
}

// action is a disjunct of Next, named as TLC names it: by the definition
// it is (or is inside).
type action struct {
	name string
	line int
	expr Expr
	env  *env
}

// fairness is WF_vars(A).
type fairness struct {
	expr Expr
	next bool // A is Next itself
}

type run struct {
	m           *machine
	sp          *Spec
	cfg         *Config
	lim         Limits
	init        Expr
	next        Expr
	actions     []action
	fair        []fairness
	invariants  []*Def
	properties  []*Def
	constraints []*Def

	// The states found (store.go), the first id of each BFS level (an
	// initial state is at depth 1), and the strings states intern.
	st      *store
	levels  []int32
	strs    *strTable
	enc     encoder  // the main machine's
	dec     *decoder // the main machine's
	workers int
	peak    int64     // the most memory counted
	edges   [][]int32 // in-model successors other than the state itself (liveness only)
	edgeMem int64     // the bytes the edges take, as counted
	liveMem int64     // the bytes liveness takes beside the edges, as counted
	moves   []bool    // a successor other than the state itself, in the model or not
	wantLiv bool
	res     Result
}

// Check runs the model checker on sp with cfg.
func Check(sp *Spec, cfg *Config, opts Options) (res *Result, err error) {
	lim := opts.Limits.withDefaults()
	clock := opts.Clock
	if clock == nil {
		clock = time.Now
	} else {
		// The workers read it concurrently; a caller's clock need not be
		// safe for that.
		var mu sync.Mutex
		given := clock
		clock = func() time.Time {
			mu.Lock()
			defer mu.Unlock()
			return given()
		}
	}
	r := &run{sp: sp, cfg: cfg, lim: lim, m: newMachine(sp, lim, clock), st: newStore(), workers: max(1, opts.Workers)}
	r.m.ctx, r.m.yield = opts.Context, opts.Yield
	defer func() {
		if x := recover(); x != nil {
			res, err = nil, recovered(r.m, x)
		}
	}()
	if err := r.setup(); err != nil {
		return nil, err
	}
	r.strs = newStrTable(r.runStrings())
	r.enc = encoder{strs: r.strs}
	r.dec = newDecoder(r.strs)
	r.assumes()
	if err := r.search(); err != nil {
		return nil, err
	}
	return &r.res, nil
}

// recovered turns a panic of the evaluator (evalPanic, bail) on machine m
// into the error it carries, with m's position when it has none; any other
// panic is a bug and goes on.
func recovered(m *machine, x any) error {
	switch p := x.(type) {
	case evalPanic:
		e := p.err
		if m.at != nil && e.Line == 0 {
			at := m.at.pos()
			e.Module, e.Line, e.Col = at.Module, at.Line, at.Col
		}
		return e
	case bail:
		return p.err
	}
	panic(x)
}

// runStrings are the strings a state may hold: the modules' and the
// .cfg's.
func (r *run) runStrings() []string {
	out := slices.Clone(r.sp.strs)
	var walk func(v *CfgValue)
	walk = func(v *CfgValue) {
		if v == nil {
			return
		}
		if v.Kind == "string" || v.Kind == "model" {
			out = append(out, v.Str)
		}
		for _, e := range v.Elems {
			walk(e)
		}
	}
	for _, c := range r.cfg.Constants {
		walk(c.Value)
	}
	return out
}

func (r *run) def(name, what string, at Pos) *Def {
	d, ok := r.sp.defs[name]
	if !ok {
		panic(bail{errAt(CodeConfig, at, "the .cfg's %s %s is not defined in the specification", what, name)})
	}
	return d
}

func cfgPos(name string) Pos { return Pos{Module: name + ".cfg", Line: 1, Col: 1} }

func (r *run) setup() error {
	sp, cfg := r.sp, r.cfg
	at := cfgPos(sp.Main)
	if err := r.bindConstants(r.m); err != nil {
		return err
	}
	// The behaviour: SPECIFICATION, or INIT and NEXT.
	switch {
	case cfg.Spec != "":
		if cfg.Init != "" || cfg.Next != "" {
			return errAt(CodeConfig, at, "the .cfg names both SPECIFICATION and INIT or NEXT")
		}
		if err := r.spec(r.def(cfg.Spec, "SPECIFICATION", at)); err != nil {
			return err
		}
	case cfg.Init != "" && cfg.Next != "":
		r.init = r.def(cfg.Init, "INIT", at).Body
		nd := r.def(cfg.Next, "NEXT", at)
		r.next = &Ident{P: nd.P, Name: nd.Name, ref: ref{kind: refDef, def: nd}}
	default:
		return errAt(CodeConfig, at, "the .cfg names no SPECIFICATION (nor INIT and NEXT)")
	}
	if len(sp.vars) == 0 {
		return errAt(CodeUnsupported, at, "a specification with no variables")
	}
	if err := r.bindChecks(at); err != nil {
		return err
	}
	r.splitActions(r.next, "", 0, nil)
	if len(r.actions) > 1<<15-1 {
		return errAt(CodeTooLarge, at, "Next has more than %d actions", 1<<15-1)
	}
	return nil
}

// bindConstants gives each CONSTANT its value from the .cfg on machine m,
// and records the definitions it replaces (Def <- Other).
func (r *run) bindConstants(m *machine) error {
	sp := r.sp
	m.consts = make([]Value, len(sp.consts))
	m.over = map[*Def]*Def{}
	subst := make([]*Def, len(sp.consts))
	set := make([]bool, len(sp.consts))
	for _, c := range r.cfg.Constants {
		idx := slices.IndexFunc(sp.consts, func(d decl) bool { return d.Name == c.Name })
		if idx < 0 {
			d, ok := sp.defs[c.Name]
			if !ok || c.Subst == "" {
				return errAt(CodeConfig, c.P, "the .cfg sets %s, which is no CONSTANT of the specification", c.Name)
			}
			o := r.def(c.Subst, "substitution", c.P)
			if len(o.Params) != len(d.Params) {
				return errAt(CodeConfig, c.P, "%s <- %s: they take %d and %d arguments", c.Name, c.Subst, len(d.Params), len(o.Params))
			}
			m.over[d] = o
			continue
		}
		set[idx] = true
		if c.Value != nil {
			m.consts[idx] = c.Value.value()
			continue
		}
		d := r.def(c.Subst, "substitution", c.P)
		if len(d.Params) > 0 {
			return errAt(CodeConfig, c.P, "%s <- %s: %s takes arguments", c.Name, c.Subst, c.Subst)
		}
		subst[idx] = d
	}
	for i, c := range sp.consts {
		if !set[i] {
			return errAt(CodeConfig, c.P, "the CONSTANT %s has no value in the .cfg", c.Name)
		}
	}
	for i, d := range subst {
		if d != nil {
			m.consts[i] = m.eval(&Ident{P: d.P, Name: d.Name, ref: ref{kind: refDef, def: d}}, nil)
		}
	}
	return nil
}

// bindChecks finds the invariants, constraints and properties: state
// predicates, and properties <>P.
func (r *run) bindChecks(at Pos) error {
	statePred := func(name, what string) (*Def, error) {
		d := r.def(name, what, at)
		if len(d.Params) > 0 || d.level > 1 {
			return nil, errAt(CodeUnsupported, d.P, "the %s %s is not a state predicate (action and temporal ones are outside the subset)", what, name)
		}
		return d, nil
	}
	for _, name := range r.cfg.Invariants {
		d, err := statePred(name, "INVARIANT")
		if err != nil {
			return err
		}
		r.invariants = append(r.invariants, d)
	}
	for _, name := range r.cfg.Constraints {
		d, err := statePred(name, "CONSTRAINT")
		if err != nil {
			return err
		}
		r.constraints = append(r.constraints, d)
	}
	for _, name := range r.cfg.Properties {
		d := r.def(name, "PROPERTY", at)
		if _, err := eventually(d); err != nil {
			return err
		}
		r.properties = append(r.properties, d)
	}
	r.wantLiv = len(r.properties) > 0
	return nil
}

// eventually returns P of a property <>P, P a state predicate: the one
// temporal property of the subset.
func eventually(d *Def) (Expr, error) {
	if len(d.Params) == 0 {
		if op, ok := d.Body.(*OpApp); ok && op.Op == "<>" {
			if lv := levelOf(op.Args[0]); lv <= 1 {
				return op.Args[0], nil
			}
		}
	}
	return nil, errAt(CodeUnsupported, d.P, "the property %s is not <>P with P a state predicate: other temporal properties are outside the subset", d.Name)
}

// levelOf is an expression's level once the specification is resolved.
func levelOf(e Expr) int {
	r := &resolver{}
	return r.level(e)
}

// spec reads Spec == Init /\ [][Next]_vars /\ WF_vars(A) /\ ...
func (r *run) spec(d *Def) error {
	for _, p := range conjuncts(d.Body, nil) {
		if err := r.specPart(p); err != nil {
			return err
		}
	}
	if r.init == nil || r.next == nil {
		return errAt(CodeUnsupported, d.P, "the specification %s is not Init /\\ [][Next]_vars", d.Name)
	}
	for i := range r.fair {
		r.fair[i].next = sameAction(r.fair[i].expr, r.next)
	}
	return nil
}

// conjuncts flattens a specification's /\, through temporal definitions.
func conjuncts(e Expr, out []Expr) []Expr {
	if j, ok := e.(*Junction); ok && !j.Or {
		for _, it := range j.Items {
			out = conjuncts(it, out)
		}
		return out
	}
	if id, ok := e.(*Ident); ok && id.ref.kind == refDef && !id.ref.let && len(id.Args) == 0 && id.ref.def.level == 3 {
		return conjuncts(id.ref.def.Body, out)
	}
	return append(out, e)
}

func (r *run) specPart(p Expr) error {
	outside := errAt(CodeUnsupported, p.pos(), "the specification's conjunct is outside the subset (Init /\\ [][Next]_vars /\\ WF_vars(A))")
	switch e := p.(type) {
	case *OpApp:
		b, ok := e.Args[0].(*BoxAction)
		if e.Op != "[]" || !ok {
			return outside
		}
		if r.next != nil {
			return errAt(CodeUnsupported, e.P, "a specification with two [][A]_v")
		}
		if err := r.allVars(b.Sub, "[][A]_v"); err != nil {
			return err
		}
		r.next = b.Action
	case *Fair:
		if e.Strong {
			return errAt(CodeUnsupported, e.P, "SF_ (strong fairness) is outside the subset")
		}
		if err := r.allVars(e.Sub, "WF_v"); err != nil {
			return err
		}
		r.fair = append(r.fair, fairness{expr: e.Action})
	default:
		if levelOf(p) > 1 || r.init != nil {
			return outside
		}
		r.init = p
	}
	return nil
}

func sameAction(a, b Expr) bool {
	ia, ok1 := a.(*Ident)
	ib, ok2 := b.(*Ident)
	return ok1 && ok2 && ia.ref.kind == refDef && ib.ref.kind == refDef && ia.ref.def == ib.ref.def &&
		len(ia.Args) == 0 && len(ib.Args) == 0 && !ia.ref.let
}

// allVars checks that a subscript is every variable (a tuple of them, a
// definition of one, or the one variable): the rules for stuttering and
// fairness here depend on it.
func (r *run) allVars(sub Expr, what string) error {
	var got []int
	var collect func(e Expr) bool
	collect = func(e Expr) bool {
		switch e := e.(type) {
		case *Ident:
			if e.ref.kind == refVar {
				got = append(got, e.ref.idx)
				return true
			}
			if e.ref.kind == refDef && !e.ref.let && len(e.Args) == 0 {
				return collect(e.ref.def.Body)
			}
		case *TupleLit:
			for _, x := range e.Elems {
				if !collect(x) {
					return false
				}
			}
			return true
		}
		return false
	}
	ok := collect(sub)
	slices.Sort(got)
	got = slices.Compact(got)
	if !ok || len(got) != len(r.sp.vars) {
		return errAt(CodeUnsupported, sub.pos(), "the subscript of %s is not every variable (a tuple of all of them)", what)
	}
	return nil
}

// splitActions names Next's disjuncts by the definitions they are.
func (r *run) splitActions(e Expr, name string, line int, en *env) {
	switch x := e.(type) {
	case *Junction:
		if x.Or {
			for _, it := range x.Items {
				r.splitActions(it, name, line, en)
			}
			return
		}
	case *Ident:
		if x.ref.kind == refDef && !x.ref.let && len(x.Args) == 0 {
			d := x.ref.def
			if o := r.m.over[d]; o != nil {
				d = o
			}
			r.splitActions(d.Body, d.Name, d.P.Line, nil)
			return
		}
	}
	if name == "" {
		name, line = "Next", e.pos().Line
	}
	r.actions = append(r.actions, action{name: name, line: line, expr: e, env: en})
}

func (r *run) assumes() {
	m := r.m
	for _, a := range r.sp.assumes {
		v := m.eval(a, nil)
		b, ok := v.(Bool)
		if !ok || !bool(b) {
			p := a.pos()
			panic(bail{errAt(CodeAssume, p, "the ASSUME at %s is %s", p, short(v))})
		}
	}
}

// holds evaluates a state predicate on the state m.cur.
func holds(m *machine, d *Def) bool {
	return m.evalBool(d.Body, nil)
}

func (r *run) inModel(m *machine) bool {
	for _, c := range r.constraints {
		if !holds(m, c) {
			return false
		}
	}
	return true
}

// violated returns the first invariant the state m.cur violates.
func (r *run) violated(m *machine) *Def {
	for _, inv := range r.invariants {
		if !holds(m, inv) {
			return inv
		}
	}
	return nil
}

// state is state id's values, decoded.
func (r *run) state(id int32) []Value {
	return r.dec.state(r.st.enc(id), nil)
}

// depthOf is state id's BFS depth (an initial state's is 1).
func (r *run) depthOf(id int32) int {
	lv, found := slices.BinarySearch(r.levels, id)
	if !found {
		lv--
	}
	return lv + 1
}

// path is the trace from an initial state to state id.
func (r *run) path(id int32) []Step {
	var ids []int32
	for i := id; i >= 0; i = r.st.parent[i] {
		ids = append(ids, i)
	}
	slices.Reverse(ids)
	out := make([]Step, len(ids))
	for k, i := range ids {
		name, line := "", 0
		if v := r.st.via[i]; v >= 0 {
			name, line = r.actions[v].name, r.actions[v].line
		}
		out[k] = r.step(name, line, r.state(i))
	}
	return out
}

func (r *run) step(action string, line int, vals []Value) Step {
	s := Step{Action: action, Line: line, State: make([]Var, len(vals))}
	for i, v := range vals {
		s.State[i] = Var{Name: r.sp.vars[i].Name, Value: Format(v)}
	}
	return s
}
