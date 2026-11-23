package tlacheck

import "slices"

// Liveness: <>P under weak fairness, with no tableau. A behaviour of
// Init /\ [][Next]_vars /\ WF_vars(A) /\ ... violates <>P when it stays in
// ~P states forever: a path from an initial state through ~P states to a
// cycle of ~P states (a state stuttering forever is a cycle too) that is
// fair. The cycle is a strongly connected component of the ~P states
// reachable that way, taken whole: WF_vars(A) holds on it when one of its
// states has no A step that changes the variables (ENABLED <<A>>_vars is
// false there; successors a CONSTRAINT drops count, as in TLC), or one of
// its edges is such a step. A state alone is a cycle by stuttering, fair
// when every A is disabled there. The graph is TLC's: states and edges in
// the model, the CONSTRAINT's.

func (r *run) liveness(p *Def) bool {
	m := r.m
	P, _ := eventually(p)
	n := len(r.states)
	notP := make([]bool, n)
	for i, s := range r.states {
		m.cur, m.next = s, nil
		notP[i] = !m.evalBool(P, nil)
	}
	// The ~P states reachable from an initial ~P state through ~P states,
	// with a parent for the trace.
	inR := make([]bool, n)
	from := make([]int32, n)
	var queue []int32
	for i := range n {
		if r.parent[i] == -1 && notP[i] {
			inR[i] = true
			from[i] = -1
			queue = append(queue, int32(i))
		}
	}
	for q := 0; q < len(queue); q++ {
		s := queue[q]
		for _, t := range r.edges[s] {
			if notP[t] && !inR[t] {
				inR[t] = true
				from[t] = s
				queue = append(queue, t)
			}
		}
	}
	if len(queue) == 0 {
		return false
	}
	fc := &fairCheck{r: r, enabled: make([]map[int32]bool, len(r.fair)), steps: make([]map[int32]map[uint64]bool, len(r.fair))}
	for j := range r.fair {
		fc.enabled[j] = map[int32]bool{}
		fc.steps[j] = map[int32]map[uint64]bool{}
	}
	for _, comp := range sccs(n, inR, func(s int32) []int32 { return r.edges[s] }) {
		witness, ok := fc.fair(comp)
		if !ok {
			continue
		}
		entry := comp[0]
		for _, s := range comp {
			if r.depth[s] < r.depth[entry] {
				entry = s
			}
		}
		r.res.Verdict, r.res.Check, r.res.Kind = Violated, p.Name, "property"
		r.res.Distinct = int64(n)
		r.res.Trace, r.res.Loop, r.res.Stutter = r.lasso(entry, from, comp, witness)
		return true
	}
	return false
}

type fairCheck struct {
	r       *run
	enabled []map[int32]bool
	steps   []map[int32]map[uint64]bool
}

// isEnabled is ENABLED <<A_j>>_vars in state s.
func (fc *fairCheck) isEnabled(j int, s int32) bool {
	r := fc.r
	if r.fair[j].next {
		return r.moves[s]
	}
	if v, ok := fc.enabled[j][s]; ok {
		return v
	}
	v := len(fc.successors(j, s)) > 0
	fc.enabled[j][s] = v
	return v
}

// successors are the fingerprints of A_j's successors of s other than s.
func (fc *fairCheck) successors(j int, s int32) map[uint64]bool {
	if v, ok := fc.steps[j][s]; ok {
		return v
	}
	r, m := fc.r, fc.r.m
	cur := r.states[s]
	self := fingerprint(cur)
	out := map[uint64]bool{}
	next := make([]Value, len(cur))
	m.cur, m.next = cur, next
	m.act(r.fair[j].expr, nil, func() bool {
		if !slices.Contains(next, nil) {
			if fp := fingerprint(next); fp != self {
				out[fp] = true
			}
		}
		return false
	})
	m.next = nil
	fc.steps[j][s] = out
	return out
}

// isStep is whether s -> t is an <<A_j>>_vars step.
func (fc *fairCheck) isStep(j int, s, t int32) bool {
	if fc.r.fair[j].next {
		return true
	}
	return fc.successors(j, s)[fingerprint(fc.r.states[t])]
}

// witness says, per fairness condition, how a cycle through the component
// satisfies it: a state where A is disabled (to == -1), or an A step.
type witness struct{ from, to int32 }

func (fc *fairCheck) fair(comp []int32) ([]witness, bool) {
	r := fc.r
	in := map[int32]bool{}
	for _, s := range comp {
		in[s] = true
	}
	var ws []witness
	for j := range r.fair {
		found := false
		for _, s := range comp {
			if !fc.isEnabled(j, s) {
				ws = append(ws, witness{s, -1})
				found = true
				break
			}
		}
		if !found && len(comp) > 1 {
		edges:
			for _, s := range comp {
				for _, t := range r.edges[s] {
					if in[t] && fc.isStep(j, s, t) {
						ws = append(ws, witness{s, t})
						found = true
						break edges
					}
				}
			}
		}
		if !found {
			return nil, false
		}
	}
	return ws, true
}

// lasso is the counterexample: a path through ~P states to entry, then a
// cycle through the component that meets each witness, back to entry.
func (r *run) lasso(entry int32, from []int32, comp []int32, ws []witness) ([]Step, int, bool) {
	var prefix []int32
	for s := entry; s >= 0; s = from[s] {
		prefix = append(prefix, s)
	}
	slices.Reverse(prefix)
	steps := r.idSteps(prefix)
	loop := len(steps) - 1
	if len(comp) == 1 {
		return steps, loop, true
	}
	in := map[int32]bool{}
	for _, s := range comp {
		in[s] = true
	}
	at := entry
	var cycle []int32
	visit := func(to int32) {
		p := r.route(at, to, in)
		cycle = append(cycle, p[1:]...)
		at = to
	}
	for _, w := range ws {
		visit(w.from)
		if w.to >= 0 {
			visit(w.to)
		}
	}
	visit(entry)
	if len(cycle) == 0 { // the witnesses were all at entry: any way round
		for _, t := range r.edges[entry] {
			if in[t] {
				visit(t)
				visit(entry)
				break
			}
		}
	}
	return append(steps, r.idSteps(cycle)...), loop, false
}

// route is a shortest path from a to b inside the component (a itself when
// a == b and the path is empty).
func (r *run) route(a, b int32, in map[int32]bool) []int32 {
	if a == b {
		return []int32{a}
	}
	prev := map[int32]int32{a: -1}
	queue := []int32{a}
	for q := 0; q < len(queue); q++ {
		s := queue[q]
		for _, t := range r.edges[s] {
			if !in[t] {
				continue
			}
			if _, ok := prev[t]; ok {
				continue
			}
			prev[t] = s
			if t == b {
				var p []int32
				for x := b; x >= 0; x = prev[x] {
					p = append(p, x)
				}
				slices.Reverse(p)
				return p
			}
			queue = append(queue, t)
		}
	}
	return []int32{a}
}

// idSteps prints states by id, each with the action of the step into it
// from the one before (by a BFS parent, or found by running the actions).
func (r *run) idSteps(ids []int32) []Step {
	out := make([]Step, len(ids))
	for k, s := range ids {
		name, line := "", 0
		if k > 0 {
			name, line = r.actionBetween(ids[k-1], s)
		}
		out[k] = r.step(name, line, r.states[s])
	}
	return out
}

func (r *run) actionBetween(s, t int32) (string, int) {
	if r.parent[t] == s && r.via[t] >= 0 {
		a := r.actions[r.via[t]]
		return a.name, a.line
	}
	m := r.m
	want := fingerprint(r.states[t])
	next := make([]Value, len(r.states[s]))
	for _, a := range r.actions {
		found := false
		m.cur, m.next = r.states[s], next
		m.act(a.expr, a.env, func() bool {
			if !slices.Contains(next, nil) && fingerprint(next) == want {
				found = true
				return true
			}
			return false
		})
		m.next = nil
		if found {
			return a.name, a.line
		}
	}
	return "", 0
}

// sccs is Tarjan's algorithm, iterative, over the vertices in: each
// strongly connected component, in reverse topological order.
func sccs(n int, in []bool, succ func(int32) []int32) [][]int32 {
	t := &tarjan{index: make([]int32, n), low: make([]int32, n), onStack: make([]bool, n), succ: succ, in: in}
	for i := range t.index {
		t.index[i] = -1
	}
	for root := range n {
		if in[root] && t.index[root] < 0 {
			t.from(int32(root))
		}
	}
	return t.out
}

type tarjan struct {
	index, low []int32
	onStack    []bool
	stack      []int32
	out        [][]int32
	next       int32
	succ       func(int32) []int32
	in         []bool
}

type tarjanFrame struct {
	v int32
	i int
}

func (t *tarjan) visit(v int32) {
	t.index[v], t.low[v] = t.next, t.next
	t.next++
	t.stack = append(t.stack, v)
	t.onStack[v] = true
}

func (t *tarjan) from(root int32) {
	call := []tarjanFrame{{v: root}}
	t.visit(root)
	for len(call) > 0 {
		f := &call[len(call)-1]
		if es := t.succ(f.v); f.i < len(es) {
			w := es[f.i]
			f.i++
			switch {
			case !t.in[w]:
			case t.index[w] < 0:
				t.visit(w)
				call = append(call, tarjanFrame{v: w})
			case t.onStack[w]:
				t.low[f.v] = min(t.low[f.v], t.index[w])
			}
			continue
		}
		v := f.v
		call = call[:len(call)-1]
		if len(call) > 0 {
			p := call[len(call)-1].v
			t.low[p] = min(t.low[p], t.low[v])
		}
		if t.low[v] == t.index[v] {
			t.pop(v)
		}
	}
}

func (t *tarjan) pop(v int32) {
	var comp []int32
	for {
		w := t.stack[len(t.stack)-1]
		t.stack = t.stack[:len(t.stack)-1]
		t.onStack[w] = false
		comp = append(comp, w)
		if w == v {
			break
		}
	}
	t.out = append(t.out, comp)
}
