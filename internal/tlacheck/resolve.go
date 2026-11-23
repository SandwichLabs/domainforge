package tlacheck

import (
	"errors"
	"fmt"
	"io/fs"
	"slices"
)

// Reader returns a module's text by its name (the file Name.tla). A
// missing module is an error wrapping fs.ErrNotExist.
type Reader func(module string) ([]byte, error)

// Spec is a loaded specification: a main module and the modules it
// extends, parsed, with every name resolved.
type Spec struct {
	Main    string
	Modules []string // the user modules loaded, dependencies first

	vars    []decl
	consts  []decl
	defs    map[string]*Def
	topDefs []*Def
	assumes []Expr
	// strs are the strings and identifiers the modules spell, sorted: the
	// strings a state can hold (the store interns them).
	strs []string
}

// Variables returns the state variables' names, in declaration order.
func (s *Spec) Variables() []string {
	out := make([]string, len(s.vars))
	for i, v := range s.vars {
		out[i] = v.Name
	}
	return out
}

// Load reads, parses and resolves a main module and what it extends.
func Load(main string, read Reader, lim Limits) (*Spec, error) {
	lim = lim.withDefaults()
	ld := &loader{read: read, lim: lim, parsed: map[string]*moduleAST{}, std: map[string]bool{}, strs: map[string]bool{}}
	if err := ld.visit(main, nil, Pos{Module: main, Line: 1, Col: 1}); err != nil {
		return nil, err
	}
	sp := &Spec{Main: main, Modules: ld.order, defs: map[string]*Def{}}
	for s := range ld.strs {
		sp.strs = append(sp.strs, s)
	}
	slices.Sort(sp.strs)
	r := &resolver{sp: sp, global: map[string]ref{}, infix: map[string]builtinID{}, lim: lim}
	if err := r.declare(ld); err != nil {
		return nil, err
	}
	if err := r.resolveAll(); err != nil {
		return nil, err
	}
	r.levels()
	return sp, nil
}

type loader struct {
	read   Reader
	lim    Limits
	parsed map[string]*moduleAST
	order  []string
	std    map[string]bool
	stdOrd []string
	strs   map[string]bool
}

func (ld *loader) visit(name string, stack []string, at Pos) error {
	if stdModule(name) {
		if !ld.std[name] {
			ld.std[name] = true
			ld.stdOrd = append(ld.stdOrd, name)
		}
		return nil
	}
	if slices.Contains(stack, name) {
		return errAt(CodeParse, at, "module %s extends itself (through %v)", name, stack)
	}
	if _, ok := ld.parsed[name]; ok {
		return nil
	}
	switch name {
	case "Reals", "RealTime", "Bags", "Json", "Randomization", "TLCExt", "Toolbox", "Apalache":
		return errAt(CodeUnsupported, at, "the module %s is outside the subset (Naturals, Integers, Sequences, FiniteSets, TLC and user modules)", name)
	}
	if len(ld.parsed) >= ld.lim.MaxModules {
		return errAt(CodeTooLarge, at, "more than %d modules", ld.lim.MaxModules)
	}
	src, err := ld.read(name)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return errAt(CodeModuleNotFound, at, "no module %s (no file %s.tla)", name, name)
		}
		return errAt(CodeModuleNotFound, at, "module %s: %v", name, err)
	}
	toks, err := lex(name, string(src), ld.lim)
	if err != nil {
		return err
	}
	m, err := parseModule(name, toks, ld.lim)
	if err != nil {
		return err
	}
	for _, t := range toks {
		if t.kind == tkStr || t.kind == tkIdent {
			ld.strs[t.text] = true
		}
	}
	ld.parsed[name] = m
	for _, e := range m.Extends {
		if err := ld.visit(e, append(stack, name), m.P); err != nil {
			return err
		}
	}
	ld.order = append(ld.order, name)
	return nil
}

type rscope struct {
	names []string
	lets  []*Def // the LET's definitions, slot by slot; nil for other frames
	done  int    // the LET's definitions resolved so far: the ones visible
}

type resolver struct {
	sp     *Spec
	global map[string]ref
	infix  map[string]builtinID
	scopes []*rscope
	except int
	depth  int
	lim    Limits
	// current is the top-level definition being resolved: a definition is
	// used only after it (TLA+'s rule), unless declared RECURSIVE.
	current int
}

func (r *resolver) fail(at Pos, code, format string, args ...any) {
	panic(bail{errAt(code, at, format, args...)})
}

func (r *resolver) declare(ld *loader) error {
	for _, std := range ld.stdOrd {
		for _, op := range stdOps(std) {
			if !isLetter(op.name[0]) {
				r.infix[op.name] = op.id
				continue
			}
			r.global[op.name] = ref{kind: refBuiltin, builtin: op.id, idx: op.arity}
		}
	}
	for _, name := range ld.order {
		if err := r.declareModule(ld.parsed[name]); err != nil {
			return err
		}
	}
	return nil
}

func (r *resolver) add(at Pos, name string, rf ref) error {
	if old, ok := r.global[name]; ok {
		what := "a standard module's operator"
		if old.kind != refBuiltin {
			what = "another declaration"
		}
		return errAt(CodeParse, at, "%s is defined twice (it is %s)", name, what)
	}
	r.global[name] = rf
	return nil
}

func (r *resolver) declareModule(m *moduleAST) error {
	for _, c := range m.Constants {
		if c.Arity > 0 {
			return errAt(CodeUnsupported, c.P, "constant operators (%s(_)) are outside the subset", c.Name)
		}
		if err := r.add(c.P, c.Name, ref{kind: refConst, idx: len(r.sp.consts)}); err != nil {
			return err
		}
		r.sp.consts = append(r.sp.consts, c)
	}
	for _, v := range m.Variables {
		if err := r.add(v.P, v.Name, ref{kind: refVar, idx: len(r.sp.vars)}); err != nil {
			return err
		}
		r.sp.vars = append(r.sp.vars, v)
	}
	rec := map[string]decl{}
	for _, d := range m.Recursive {
		rec[d.Name] = d
	}
	for _, d := range m.Defs {
		if len(r.sp.topDefs) >= r.lim.MaxDefinitions {
			return errAt(CodeTooLarge, d.P, "more than %d definitions", r.lim.MaxDefinitions)
		}
		if rd, ok := rec[d.Name]; ok {
			if rd.Arity != len(d.Params) {
				return errAt(CodeParse, d.P, "%s is declared RECURSIVE with %d arguments and defined with %d", d.Name, rd.Arity, len(d.Params))
			}
			d.Recursive = true
			delete(rec, d.Name)
			if len(d.Params) == 0 {
				return errAt(CodeUnsupported, d.P, "RECURSIVE definitions with no arguments (%s)", d.Name)
			}
		}
		d.id = len(r.sp.topDefs)
		if err := r.add(d.P, d.Name, ref{kind: refDef, def: d}); err != nil {
			return err
		}
		r.sp.topDefs = append(r.sp.topDefs, d)
		r.sp.defs[d.Name] = d
	}
	for name, d := range rec {
		return errAt(CodeParse, d.P, "%s is declared RECURSIVE but never defined", name)
	}
	r.sp.assumes = append(r.sp.assumes, m.Assumes...)
	return nil
}

func (r *resolver) resolveAll() (err error) {
	defer func() {
		if x := recover(); x != nil {
			b, ok := x.(bail)
			if !ok {
				panic(x)
			}
			err = b.err
		}
	}()
	for _, d := range r.sp.topDefs {
		r.scopes = nil
		r.current = d.id
		if len(d.Params) > 0 {
			r.scopes = []*rscope{{names: d.Params}}
		}
		r.expr(d.Body)
	}
	r.current = len(r.sp.topDefs)
	for _, a := range r.sp.assumes {
		r.scopes = nil
		r.expr(a)
	}
	return nil
}

func (r *resolver) lookup(name string) (ref, bool) {
	for i := len(r.scopes) - 1; i >= 0; i-- {
		s := r.scopes[i]
		for j := len(s.names) - 1; j >= 0; j-- {
			if s.names[j] != name {
				continue
			}
			up := len(r.scopes) - 1 - i
			if s.lets != nil {
				d := s.lets[j]
				if j >= s.done && !d.Recursive {
					r.fail(d.P, CodeParse, "%s is used before it is defined (or by itself: RECURSIVE declares that)", name)
				}
				return ref{kind: refDef, def: d, let: true, up: up, idx: j}, true
			}
			return ref{kind: refBound, up: up, idx: j}, true
		}
	}
	rf, ok := r.global[name]
	if ok && rf.kind == refDef && rf.def.id >= r.current && !rf.def.Recursive {
		r.fail(rf.def.P, CodeParse, "%s is used before it is defined (or by itself: RECURSIVE declares that)", name)
	}
	return rf, ok
}

func (r *resolver) push(s *rscope) { r.scopes = append(r.scopes, s) }
func (r *resolver) pop()           { r.scopes = r.scopes[:len(r.scopes)-1] }

func names(bs []Bound) []string {
	var out []string
	for _, b := range bs {
		out = append(out, b.Names...)
	}
	return out
}

func (r *resolver) bounds(bs []Bound) {
	for _, b := range bs {
		r.expr(b.Set)
	}
}

func (r *resolver) expr(e Expr) {
	r.depth++
	if r.depth > r.lim.MaxNesting*4 {
		r.fail(e.pos(), CodeTooLarge, "expressions nested more than %d deep", r.lim.MaxNesting*4)
	}
	defer func() { r.depth-- }()
	switch e := e.(type) {
	case *NumLit, *StrLit, *BoolLit, *SetConst:
	case *Ident:
		r.ident(e)
	case *OpApp:
		r.opApp(e)
	case *Junction:
		for _, it := range e.Items {
			r.expr(it)
		}
	case *IfExpr:
		r.expr(e.Cond)
		r.expr(e.Then)
		r.expr(e.Else)
	case *CaseExpr:
		for _, a := range e.Arms {
			r.expr(a.Guard)
			r.expr(a.Val)
		}
		if e.Other != nil {
			r.expr(e.Other)
		}
	case *LetExpr:
		r.let(e)
	case *Quant:
		r.binder(e.Bounds, e.Body)
	case *SetEnum:
		for _, x := range e.Elems {
			r.expr(x)
		}
	case *SetFilter:
		r.expr(e.Set)
		r.push(&rscope{names: []string{e.Name}})
		r.expr(e.Pred)
		r.pop()
	case *SetMap:
		r.binder(e.Bounds, e.Elem)
	case *TupleLit:
		for _, x := range e.Elems {
			r.expr(x)
		}
	case *RecordLit:
		for _, x := range e.Vals {
			r.expr(x)
		}
	case *RecordSet:
		for _, x := range e.Sets {
			r.expr(x)
		}
	case *FuncCons:
		r.binder(e.Bounds, e.Body)
	case *FuncSet:
		r.expr(e.Dom)
		r.expr(e.Rng)
	case *Except:
		r.exceptExpr(e)
	case *At:
		if r.except == 0 {
			r.fail(e.P, CodeParse, "@ outside the value of an EXCEPT")
		}
	case *FuncApp:
		r.expr(e.Fn)
		for _, a := range e.Args {
			r.expr(a)
		}
	case *FieldAcc:
		r.expr(e.Rec)
	case *Lambda:
		r.fail(e.P, CodeUnsupported, "LAMBDA as an argument of anything but SelectSeq")
	case *BoxAction:
		r.expr(e.Action)
		r.expr(e.Sub)
	case *AngleAction:
		r.expr(e.Action)
		r.expr(e.Sub)
	case *Fair:
		if e.Strong {
			r.fail(e.P, CodeUnsupported, "SF_ (strong fairness) is outside the subset")
		}
		r.expr(e.Sub)
		r.expr(e.Action)
	default:
		r.fail(e.pos(), CodeParse, "an expression the checker does not know (%T)", e)
	}
}

// binder resolves bounds' sets outside the names they bind, then body.
func (r *resolver) binder(bs []Bound, body Expr) {
	r.bounds(bs)
	r.push(&rscope{names: names(bs)})
	r.expr(body)
	r.pop()
}

func (r *resolver) exceptExpr(e *Except) {
	r.expr(e.Fn)
	for _, u := range e.Updates {
		for _, s := range u.Path {
			if s.Index != nil {
				r.expr(s.Index)
			}
		}
		r.except++
		r.expr(u.Val)
		r.except--
	}
}

func (r *resolver) let(e *LetExpr) {
	// Merge RECURSIVE declarations into their definitions.
	var defs []*Def
	rec := map[string]*Def{}
	for _, d := range e.Defs {
		if d.Recursive && d.Body == nil {
			rec[d.Name] = d
			continue
		}
		if rd, ok := rec[d.Name]; ok {
			if len(rd.Params) != len(d.Params) {
				r.fail(d.P, CodeParse, "%s is declared RECURSIVE with %d arguments and defined with %d", d.Name, len(rd.Params), len(d.Params))
			}
			d.Recursive = true
			delete(rec, d.Name)
		}
		defs = append(defs, d)
	}
	for name, d := range rec {
		r.fail(d.P, CodeParse, "%s is declared RECURSIVE but never defined", name)
	}
	e.Defs = defs
	s := &rscope{lets: defs}
	for i, d := range defs {
		d.slot = i
		d.let = true
		s.names = append(s.names, d.Name)
	}
	r.push(s)
	for i, d := range defs {
		if d.Recursive && len(d.Params) == 0 {
			r.fail(d.P, CodeUnsupported, "RECURSIVE definitions with no arguments (%s)", d.Name)
		}
		s.done = i
		if len(d.Params) > 0 {
			r.push(&rscope{names: d.Params})
			r.expr(d.Body)
			r.pop()
		} else {
			r.expr(d.Body)
		}
	}
	s.done = len(defs)
	r.expr(e.Body)
	r.pop()
}

func (r *resolver) ident(e *Ident) {
	rf, ok := r.lookup(e.Name)
	if !ok {
		r.fail(e.P, CodeParse, "unknown name %s", e.Name)
	}
	e.ref = rf
	switch rf.kind {
	case refVar, refConst, refBound:
		if len(e.Args) > 0 {
			r.fail(e.P, CodeParse, "%s takes no arguments", e.Name)
		}
	case refDef:
		if len(e.Args) != len(rf.def.Params) {
			r.fail(e.P, CodeParse, "%s takes %d arguments, not %d", e.Name, len(rf.def.Params), len(e.Args))
		}
	case refBuiltin:
		if rf.builtin == bTLC {
			r.fail(e.P, CodeUnsupported, "the TLC module's %s is outside the subset", e.Name)
		}
		if len(e.Args) != rf.idx {
			r.fail(e.P, CodeParse, "%s takes %d arguments, not %d", e.Name, rf.idx, len(e.Args))
		}
		if rf.builtin == bSelectSeq {
			r.expr(e.Args[0])
			switch a := e.Args[1].(type) {
			case *Lambda:
				if len(a.Params) != 1 {
					r.fail(a.P, CodeParse, "SelectSeq's test takes one argument")
				}
				r.push(&rscope{names: a.Params})
				r.expr(a.Body)
				r.pop()
			case *Ident:
				fr, ok := r.lookup(a.Name)
				if !ok || fr.kind != refDef || len(fr.def.Params) != 1 || len(a.Args) != 0 {
					r.fail(a.P, CodeParse, "SelectSeq's test must be LAMBDA x : P or an operator of one argument")
				}
				a.ref = fr
			default:
				r.fail(a.pos(), CodeParse, "SelectSeq's test must be LAMBDA x : P or an operator of one argument")
			}
			return
		}
	}
	for _, a := range e.Args {
		r.expr(a)
	}
}

func (r *resolver) opApp(e *OpApp) {
	switch e.Op {
	case "'":
		id, ok := e.Args[0].(*Ident)
		if !ok || id.Args != nil {
			r.fail(e.P, CodeUnsupported, "priming an expression other than a variable")
		}
		r.ident(id)
		if id.ref.kind != refVar {
			r.fail(e.P, CodeUnsupported, "priming %s, which is no variable", id.Name)
		}
		return
	case "SUBSET":
		r.fail(e.P, CodeUnsupported, "SUBSET is outside the subset")
	case "~>", "-+->":
		r.fail(e.P, CodeUnsupported, "the temporal operator %s is outside the subset", e.Op)
	case "=", "/=", `\in`, `\notin`, `\subseteq`, `\subset`, `\supseteq`, `\supset`, `\cup`, `\cap`, `\`,
		"=>", "<=>", "~", "ENABLED", "UNCHANGED", "UNION", "DOMAIN", "[]", "<>", `/\`, `\/`:
	case "-.":
		id, ok := r.infix["-."]
		if !ok {
			r.fail(e.P, CodeParse, "unary - needs EXTENDS Integers")
		}
		e.builtin = id
	default:
		id, ok := r.infix[e.Op]
		if !ok {
			switch e.Op {
			case "+", "-", "*", `\div`, "%", "^", "<", ">", "<=", ">=", "..":
				r.fail(e.P, CodeParse, "%s needs EXTENDS Naturals or Integers", e.Op)
			case `\o`:
				r.fail(e.P, CodeParse, "\\o needs EXTENDS Sequences")
			}
			r.fail(e.P, CodeUnsupported, "the operator %s is outside the subset", e.Op)
		}
		if id == bTLC {
			r.fail(e.P, CodeUnsupported, "the TLC module's %s is outside the subset", e.Op)
		}
		e.builtin = id
	}
	for _, a := range e.Args {
		r.expr(a)
	}
}

// Levels: 0 constant, 1 state, 2 action, 3 temporal. A definition with no
// parameters whose level is 0 is evaluated once (TLC does the same).

func (r *resolver) levels() {
	for range 64 {
		changed := false
		for _, d := range r.sp.topDefs {
			l := r.level(d.Body)
			if l != d.level {
				d.level = l
				changed = true
			}
		}
		if !changed {
			break
		}
	}
	for _, d := range r.sp.topDefs {
		d.constant = len(d.Params) == 0 && d.level == 0
		markFilters(d.Body, r)
	}
	for _, a := range r.sp.assumes {
		markFilters(a, r)
	}
}

func markFilters(e Expr, r *resolver) {
	walk(e, func(x Expr) {
		if f, ok := x.(*SetFilter); ok {
			f.lazy = max(r.level(f.Set), r.level(f.Pred)) == 0
		}
	})
}

func (r *resolver) level(e Expr) int {
	l := 0
	switch e := e.(type) {
	case *Ident:
		switch e.ref.kind {
		case refVar:
			l = 1
		case refDef:
			if e.ref.let {
				l = r.letLevel(e.ref.def)
			} else {
				l = e.ref.def.level
			}
		}
		for _, a := range e.Args {
			l = max(l, r.level(a))
		}
		return l
	case *OpApp:
		switch e.Op {
		case "'":
			return 2
		case "UNCHANGED":
			return 2
		case "ENABLED":
			return 1
		case "[]", "<>":
			return 3
		}
	case *BoxAction, *AngleAction, *Fair:
		return 3
	case *LetExpr:
		return r.level(e.Body)
	}
	walkChildren(e, func(c Expr) { l = max(l, r.level(c)) })
	return l
}

func (r *resolver) letLevel(d *Def) int {
	if d.level < 0 {
		return 0 // being computed (a RECURSIVE LET definition)
	}
	if d.lvlDone {
		return d.level
	}
	d.level = -1
	l := r.level(d.Body)
	d.level = l
	d.lvlDone = true
	return l
}

// walk calls f on e and every expression inside it.
func walk(e Expr, f func(Expr)) {
	f(e)
	walkChildren(e, func(c Expr) { walk(c, f) })
}

func walkChildren(e Expr, f func(Expr)) {
	each := func(es []Expr) {
		for _, x := range es {
			f(x)
		}
	}
	bounds := func(bs []Bound) {
		for _, b := range bs {
			f(b.Set)
		}
	}
	switch e := e.(type) {
	case *Ident:
		each(e.Args)
	case *OpApp:
		each(e.Args)
	case *Junction:
		each(e.Items)
	case *IfExpr:
		each([]Expr{e.Cond, e.Then, e.Else})
	case *CaseExpr:
		for _, a := range e.Arms {
			f(a.Guard)
			f(a.Val)
		}
		if e.Other != nil {
			f(e.Other)
		}
	case *LetExpr:
		for _, d := range e.Defs {
			f(d.Body)
		}
		f(e.Body)
	case *Quant:
		bounds(e.Bounds)
		f(e.Body)
	case *SetMap:
		bounds(e.Bounds)
		f(e.Elem)
	case *FuncCons:
		bounds(e.Bounds)
		f(e.Body)
	case *Except:
		f(e.Fn)
		for _, u := range e.Updates {
			for _, s := range u.Path {
				if s.Index != nil {
					f(s.Index)
				}
			}
			f(u.Val)
		}
	default:
		each(dataChildren(e))
	}
}

// dataChildren are the subexpressions of the remaining kinds.
func dataChildren(e Expr) []Expr {
	switch e := e.(type) {
	case *SetEnum:
		return e.Elems
	case *SetFilter:
		return []Expr{e.Set, e.Pred}
	case *TupleLit:
		return e.Elems
	case *RecordLit:
		return e.Vals
	case *RecordSet:
		return e.Sets
	case *FuncSet:
		return []Expr{e.Dom, e.Rng}
	case *FuncApp:
		return append([]Expr{e.Fn}, e.Args...)
	case *FieldAcc:
		return []Expr{e.Rec}
	case *Lambda:
		return []Expr{e.Body}
	case *BoxAction:
		return []Expr{e.Action, e.Sub}
	case *AngleAction:
		return []Expr{e.Action, e.Sub}
	case *Fair:
		return []Expr{e.Sub, e.Action}
	}
	return nil
}

func (d *Def) String() string { return fmt.Sprintf("%s (%s)", d.Name, d.P) }
