package tlacheck

// Actions, as TLC evaluates them: conjuncts left to right; the first
// x' = e of an unassigned x' assigns it and a later one compares;
// x' \in S branches over S; UNCHANGED x is x' = x; \/, \E, IF, CASE, LET
// and operator calls branch or descend; anything else is a condition. Init
// is the same with the unprimed variables. ENABLED A holds when A has a
// way to hold from the state.

// act enumerates the ways e holds, assigning m.next in place (undone on
// the way back) and calling k for each; k returns true to stop, and act
// returns true when stopped.
func (m *machine) act(e Expr, en *env, k func() bool) bool {
	m.tick()
	m.edepth++
	if m.edepth > m.lim.MaxEvalDepth {
		panic(bail{errAt(CodeTooLarge, e.pos(), "evaluation nested more than %d deep", m.lim.MaxEvalDepth)})
	}
	stop := m.act1(e, en, k)
	m.edepth--
	return stop
}

func (m *machine) act1(e Expr, en *env, k func() bool) bool {
	switch e := e.(type) {
	case *Junction:
		if e.Or {
			for _, it := range e.Items {
				if m.act(it, en, k) {
					return true
				}
			}
			return false
		}
		return m.conj(e.Items, 0, en, k)
	case *Quant:
		if !e.All {
			sets := m.boundSets(e.Bounds, en)
			return m.each(sets, en, func(fr *env) bool { return m.act(e.Body, fr, k) })
		}
	case *IfExpr:
		if m.evalBool(e.Cond, en) {
			return m.act(e.Then, en, k)
		}
		return m.act(e.Else, en, k)
	case *CaseExpr:
		return m.act(m.caseArm(e, en), en, k)
	case *LetExpr:
		return m.act(e.Body, m.letFrame(e, en), k)
	case *Ident:
		if e.ref.kind == refDef {
			return m.actCall(e, en, k)
		}
	case *OpApp:
		if stop, ok := m.actOp(e, en, k); ok {
			return stop
		}
	}
	if m.evalBool(e, en) {
		return k()
	}
	return false
}

// actOp is x' = e, x' \in S and UNCHANGED; ok is false for any other
// operator, a condition.
func (m *machine) actOp(e *OpApp, en *env, k func() bool) (stop, ok bool) {
	switch e.Op {
	case "=":
		if idx, ok := m.target(e.Args[0]); ok {
			v := m.eval(e.Args[1], en)
			return m.assign(idx, v, k), true
		}
	case `\in`:
		if idx, ok := m.target(e.Args[0]); ok && m.next[idx] == nil {
			s := m.eval(e.Args[1], en)
			m.at = e
			for _, v := range asSet(s).raw() {
				m.tick()
				if m.assign(idx, v, k) {
					return true, true
				}
			}
			return false, true
		}
	case "UNCHANGED":
		if m.initMode {
			m.at = e
			throw(CodeEval, "UNCHANGED in Init")
		}
		return m.unchanged(m.unchangedVars(e.Args[0], en, nil), 0, k), true
	}
	return false, false
}

func (m *machine) conj(items []Expr, i int, en *env, k func() bool) bool {
	if i == len(items) {
		return k()
	}
	return m.act(items[i], en, func() bool { return m.conj(items, i+1, en, k) })
}

// actCall descends into a definition that is an action; one of a lower
// level is a condition.
func (m *machine) actCall(e *Ident, en *env, k func() bool) bool {
	rf := &e.ref
	d := rf.def
	var defEnv *env
	if rf.let {
		slot := slotOf(en, rf)
		d, defEnv = slot.def, slot.env
	} else if o := m.over[d]; o != nil {
		d = o
	}
	// An action assigns only from level 2 (level 1 in Init).
	if d.level < 2 && !(m.initMode && d.level == 1) {
		if m.evalBool(e, en) {
			return k()
		}
		return false
	}
	args := m.args(e.Args, en)
	body := defEnv
	if len(d.Params) > 0 {
		body = &env{parent: defEnv, vals: args}
	}
	m.depth++
	if m.depth > m.lim.MaxCallDepth {
		throw(CodeTooLarge, "operator calls nested more than %d deep (in %s)", m.lim.MaxCallDepth, d.Name)
	}
	stop := m.act(d.Body, body, k)
	m.depth--
	return stop
}

// target is the variable an "x' = e" or "x' \in S" can assign: x' in an
// action, x in Init.
func (m *machine) target(lhs Expr) (int, bool) {
	if m.initMode {
		if id, ok := lhs.(*Ident); ok && id.ref.kind == refVar {
			return id.ref.idx, true
		}
		return 0, false
	}
	if p, ok := lhs.(*OpApp); ok && p.Op == "'" && m.next != nil {
		return primedVar(p), true
	}
	return 0, false
}

func (m *machine) assign(idx int, v Value, k func() bool) bool {
	if old := m.next[idx]; old != nil {
		if equal(old, v) {
			return k()
		}
		return false
	}
	m.next[idx] = v
	stop := k()
	m.next[idx] = nil
	return stop
}

func (m *machine) unchanged(vars []int, i int, k func() bool) bool {
	if i == len(vars) {
		return k()
	}
	idx := vars[i]
	return m.assign(idx, m.readVar(idx, false), func() bool { return m.unchanged(vars, i+1, k) })
}

// unchangedVars lists the variables of UNCHANGED e: a variable, a tuple of
// them, or a definition of one.
func (m *machine) unchangedVars(e Expr, en *env, out []int) []int {
	switch e := e.(type) {
	case *Ident:
		switch e.ref.kind {
		case refVar:
			return append(out, e.ref.idx)
		case refDef:
			if len(e.Args) == 0 {
				if e.ref.let {
					slot := slotOf(en, &e.ref)
					return m.unchangedVars(slot.def.Body, slot.env, out)
				}
				return m.unchangedVars(e.ref.def.Body, nil, out)
			}
		}
	case *TupleLit:
		for _, x := range e.Elems {
			out = m.unchangedVars(x, en, out)
		}
		return out
	}
	m.at = e
	throw(CodeUnsupported, "UNCHANGED of an expression other than variables and tuples of them")
	return nil
}

// enabled is ENABLED e in the current state.
func (m *machine) enabled(e Expr, en *env) bool {
	if m.cur == nil || m.initMode {
		throw(CodeEval, "ENABLED outside a state")
	}
	saved := m.next
	m.next = make([]Value, len(m.sp.vars))
	found := m.act(e, en, func() bool { return true })
	m.next = saved
	return found
}
