package tlacheck

import (
	"slices"
	"sync"
	"sync/atomic"
)

// The search is breadth first and level synchronous (issue #50, phase 2).
// A level's states are expanded in rounds; within a round, workers (each
// with its own machine, decoder and encoder: they share nothing mutable)
// take chunks of consecutive states, generate their successors, encode
// them and drop those already stored (the store is read-only while they
// run), check the invariants of the rest, and write candidates in the
// order they were generated. The round's chunks are then merged in chunk
// order, one at a time, which assigns ids exactly as a one-worker FIFO
// search does: so ids, parents, counts, the violation found, its trace and
// Generated are the same at any number of workers. An event (a violated
// invariant, an error, a deadlock) belongs to a state; the earliest state's
// wins, as on one worker.

const (
	chunkStates = 16  // states a worker takes at once
	roundChunks = 256 // chunks in a round: a constant, so rounds, each chunk's share of the memory cap and the buffers kept do not depend on the workers
)

// candidate is a successor a worker kept: one not already stored, one
// stored that liveness needs as an edge, or one a CONSTRAINT drops that
// violates an invariant.
type candidate struct {
	head    int32 // the state expanded
	via     int16
	self    bool  // equal to head
	inModel bool  // the CONSTRAINTs hold
	known   int32 // its id when already stored, else -1
	fp      uint64
	off, n  int32 // its encoding in the chunk's buf
	gen     int64 // successors generated in the chunk up to this one, it included
	violate *Def  // the invariant it violates, if any
}

type eventKind uint8

const (
	evNone eventKind = iota
	evViolation
	evDeadlock
	evError
)

// chunk is one worker's output for states [lo, hi).
type chunk struct {
	lo, hi int32
	cands  []candidate
	buf    []byte
	gen    int64
	ev     eventKind
	evAt   int32 // the state of the event
	err    error
	panic  any // a panic that is not the checker's (a bug): re-raised on the caller's goroutine
	budget *roundBudget
}

// roundBudget is what a round's candidates may take: the memory the cap
// leaves beside the stored states. Workers count into it as they keep
// candidates; past it the round stops, and (with several workers) runs
// again on one, against the same budget, so the candidate that crosses it,
// and the error, are the same at any number of workers.
type roundBudget struct {
	left  int64
	lo, n int32 // the round's states
	used  atomic.Int64
	full  atomic.Bool
}

const candidateBytes = 64 // a candidate's size, as counted

func (c *chunk) reset(lo, hi int32, budget *roundBudget) {
	c.lo, c.hi, c.budget = lo, hi, budget
	c.cands = c.cands[:0]
	c.buf = c.buf[:0]
	c.gen = 0
	c.ev, c.evAt, c.err, c.panic = evNone, -1, nil, nil
}

// memory is what the chunk's candidates take, as counted: their length,
// not the buffers' capacity, which depends on what earlier rounds (or an
// aborted parallel pass) left, so the count is the same at any number of
// workers.
func (c *chunk) memory() int64 {
	return int64(len(c.cands))*candidateBytes + int64(len(c.buf))
}

type worker struct {
	r    *run
	m    *machine
	enc  encoder
	dec  *decoder
	cur  []Value
	segs []int
	next []Value
}

func (r *run) newWorker(m *machine) *worker {
	return &worker{r: r, m: m, enc: encoder{strs: r.strs}, dec: newDecoder(r.strs), next: make([]Value, len(r.sp.vars))}
}

// workerMachines makes n more workers' machines (worker 0 runs on r.m),
// each with its own constants: no value is shared between machines.
func (r *run) workerMachines(n int) ([]*machine, error) {
	var out []*machine
	for range n {
		m := newMachine(r.sp, r.lim, r.m.clock)
		m.deadline, m.ctx, m.yield = r.m.deadline, r.m.ctx, r.m.yield
		if err := r.bindConstants(m); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, nil
}

// stopAt is the least state with an event so far (a chunk after it need
// not run).
type stopAt struct{ v atomic.Int32 }

func (s *stopAt) lower(id int32) {
	for {
		old := s.v.Load()
		if id >= old || s.v.CompareAndSwap(old, id) {
			return
		}
	}
}

func (r *run) search() error {
	if stop, state := r.initial(); stop != nil {
		r.res = Result{Verdict: Violated, Check: stop.Name, Kind: "invariant", Initial: true, Depth: 1,
			Distinct: int64(r.st.len()), Trace: []Step{r.step("", 0, state)}}
		return nil
	}
	if r.st.len() == 0 {
		return errf(CodeNoState, "the specification has no initial state in the model: a check would hold vacuously")
	}
	if done, err := r.explore(); done || err != nil {
		r.finish()
		return err
	}
	r.finish()
	r.res.Distinct = int64(r.st.len())
	r.res.Verdict = Holds
	if len(r.cfg.Invariants)+len(r.cfg.Properties) == 1 {
		if len(r.cfg.Invariants) == 1 {
			r.res.Check, r.res.Kind = r.cfg.Invariants[0], "invariant"
		} else {
			r.res.Check, r.res.Kind = r.cfg.Properties[0], "property"
		}
	}
	for _, p := range r.properties {
		if r.liveness(p) {
			break
		}
	}
	r.finish()
	return nil
}

// explore runs the BFS level by level, a round at a time. done is true
// when an invariant is violated (r.res says which).
func (r *run) explore() (done bool, err error) {
	// Worker 0 runs on r.m; the others' machines are made when a round
	// first has chunks for them.
	workers := []*worker{r.newWorker(r.m)}
	const perRound = roundChunks
	chunks := make([]chunk, perRound)
	r.levels = []int32{0}
	for lo := int32(0); lo < int32(r.st.len()); {
		hi := int32(r.st.len())
		for rlo := lo; rlo < hi; {
			// A round's candidates may take what the cap leaves beside the
			// stored states, so a level of huge fan-out fails at the cap
			// before its candidates exhaust memory.
			start := rlo
			n := 0
			for ; n < perRound && rlo < hi; n++ {
				rlo = min(hi, rlo+chunkStates)
			}
			round := func() *roundBudget {
				rb := &roundBudget{left: max(0, r.lim.MaxMemory-r.memory()), lo: start, n: rlo - start}
				at := start
				for i := range n {
					chunks[i].reset(at, min(rlo, at+chunkStates), rb)
					at = chunks[i].hi
				}
				return rb
			}
			if workers, err = r.moreWorkers(workers, min(r.workers, n)); err != nil {
				return true, err
			}
			rb := round()
			r.expandRound(workers[:min(len(workers), n)], chunks[:n])
			if rb.full.Load() && len(workers) > 1 && n > 1 {
				for i := range n {
					chunks[i].cands, chunks[i].buf = nil, nil // what the aborted pass grew
				}
				round()
				r.expandRound(workers[:1], chunks[:n])
			}
			if done, err := r.merge(chunks[:n]); done || err != nil {
				return true, err
			}
		}
		lo = hi
		if lo < int32(r.st.len()) {
			r.levels = append(r.levels, lo)
		}
	}
	return false, nil
}

// moreWorkers grows the workers to want.
func (r *run) moreWorkers(workers []*worker, want int) ([]*worker, error) {
	if len(workers) >= want {
		return workers, nil
	}
	ms, err := r.workerMachines(want - len(workers))
	if err != nil {
		return workers, err
	}
	for _, m := range ms {
		workers = append(workers, r.newWorker(m))
	}
	return workers, nil
}

func (r *run) finish() {
	r.res.Workers = r.workers
	r.res.Memory = r.peak
}

// expandRound runs the round's chunks on the workers.
func (r *run) expandRound(workers []*worker, chunks []chunk) {
	var stop stopAt
	stop.v.Store(1<<31 - 1)
	if len(workers) == 1 {
		for i := range chunks {
			workers[0].expandChunk(&chunks[i], &stop)
		}
		return
	}
	var next atomic.Int32
	var wg sync.WaitGroup
	for _, w := range workers {
		wg.Go(func() {
			for {
				i := int(next.Add(1)) - 1
				if i >= len(chunks) {
					return
				}
				if chunks[i].lo > stop.v.Load() {
					continue
				}
				w.expandChunk(&chunks[i], &stop)
			}
		})
	}
	wg.Wait()
}

// expandChunk expands the chunk's states in order, stopping at the first
// event.
func (w *worker) expandChunk(c *chunk, stop *stopAt) {
	for s := c.lo; s < c.hi; s++ {
		if s > stop.v.Load() {
			return
		}
		ev, err := w.expandSafe(c, s)
		if ev != evNone {
			c.ev, c.evAt, c.err = ev, s, err
			stop.lower(s)
			return
		}
	}
}

func (w *worker) expandSafe(c *chunk, s int32) (ev eventKind, err error) {
	defer func() {
		if x := recover(); x != nil {
			switch x.(type) {
			case evalPanic, bail:
				err = recovered(w.m, x)
			default:
				// Not the checker's: carried to merge, which re-panics on
				// the caller's goroutine (a goroutine's panic would kill
				// the process past any recover of the caller's).
				c.panic = x
			}
			ev = evError
			w.m.cur, w.m.next = nil, nil
			w.m.depth, w.m.edepth, w.m.initMode = 0, 0, false
			w.m.atStack = w.m.atStack[:0]
		}
	}()
	return w.expand(c, s), nil
}

// expand generates state s's successors, action by action.
func (w *worker) expand(c *chunk, s int32) eventKind {
	r, m := w.r, w.m
	curEnc := r.st.enc(s)
	w.cur, w.segs = w.dec.stateSegs(curEnc, w.cur, w.segs)
	cur, next := w.cur, w.next
	any := false
	violated := false
	for ai, a := range r.actions {
		clear(next)
		m.cur, m.next = cur, next
		m.act(a.expr, a.env, func() bool {
			if i := slices.Index(next, nil); i >= 0 {
				throw(CodeEval, "a successor state of %s does not give the variable %s a value", a.name, m.varName(i))
			}
			any = true
			c.gen++
			// The candidate is evaluated in place, and copied only to be kept.
			m.cur, m.next = next, nil
			stop := w.successor(c, s, curEnc, int16(ai))
			m.cur, m.next = cur, next
			violated = stop
			return stop
		})
		if violated {
			m.cur, m.next = nil, nil
			return evViolation
		}
	}
	m.cur, m.next = nil, nil
	if !any && r.cfg.CheckDeadlock {
		return evDeadlock
	}
	return evNone
}

// successor handles one successor of s (the state m.cur now): dropped when
// stored before, unless liveness needs the edge; otherwise kept as a
// candidate, its invariants checked (every time for one a CONSTRAINT
// drops, as TLC does). stop is true when it violates one.
func (w *worker) successor(c *chunk, s int32, curEnc []byte, via int16) (stop bool) {
	r, m := w.r, w.m
	b := w.enc.successor(m.cur, w.cur, curEnc, w.segs)
	self := sameEncoding(b, curEnc)
	if r.wantLiv && !self {
		r.moves[s] = true
	}
	cd := candidate{head: s, via: via, self: self, known: -1}
	if !r.inModel(m) {
		if inv := r.violated(m); inv != nil {
			cd.violate = inv
			w.keep(c, &cd, b)
			return true
		}
		return false
	}
	cd.inModel = true
	fp := hashBytes(b)
	cd.fp = fp
	if id := r.st.find(fp, b); id >= 0 {
		if r.wantLiv && !self {
			cd.known = id
			w.keep(c, &cd, nil)
		}
		return false
	}
	if inv := r.violated(m); inv != nil {
		cd.violate = inv
		w.keep(c, &cd, b)
		return true
	}
	w.keep(c, &cd, b)
	return false
}

func (w *worker) keep(c *chunk, cd *candidate, b []byte) {
	if rb := c.budget; rb.used.Add(int64(candidateBytes+len(b))) > rb.left {
		rb.full.Store(true)
		panic(bail{errf(CodeTooLarge, "the new successors of the %d states from state %d take more than the %d bytes the memory cap of %d bytes leaves beside the %d states found",
			rb.n, rb.lo, rb.left, w.r.lim.MaxMemory, w.r.st.len())})
	}
	if len(c.buf)+len(b) > 1<<31-1 { // a candidate's offset is int32
		panic(bail{errf(CodeTooLarge, "the new successors of %d states take more than 2 GiB", c.hi-c.lo)})
	}
	cd.gen = c.gen
	cd.off, cd.n = int32(len(c.buf)), int32(len(b))
	c.buf = append(c.buf, b...)
	c.cands = append(c.cands, *cd)
}

// merge adds the round's candidates in chunk order. done is true when the
// run has its result (a violated invariant).
func (r *run) merge(chunks []chunk) (done bool, err error) {
	var roundMem int64
	for i := range chunks {
		roundMem += chunks[i].memory()
	}
	for i := range chunks {
		c := &chunks[i]
		for k := range c.cands {
			cd := &c.cands[k]
			id := cd.known
			b := c.buf[cd.off : cd.off+cd.n]
			if cd.inModel && id < 0 {
				// A candidate that violates is always new here: an earlier
				// one of the same state would have violated first.
				if id = r.st.find(cd.fp, b); id < 0 {
					id = r.addState(cd.fp, b, cd.head, cd.via, roundMem)
				}
			}
			if r.wantLiv && cd.inModel && !cd.self {
				r.edges[cd.head] = append(r.edges[cd.head], id)
				r.edgeMem += 4
			}
			if cd.violate != nil {
				r.res.Generated += cd.gen
				trace := append(r.path(cd.head), r.step(r.actions[cd.via].name, r.actions[cd.via].line, r.dec.state(b, nil)))
				r.res = Result{Verdict: Violated, Check: cd.violate.Name, Kind: "invariant", Depth: r.depthOf(cd.head) + 1,
					Distinct: int64(r.st.len()), Trace: trace, Generated: r.res.Generated}
				return true, nil
			}
		}
		switch c.ev {
		case evDeadlock:
			return true, &Error{Code: CodeDeadlock, Message: "a state with no successor (a deadlock; CHECK_DEADLOCK FALSE turns the check off)"}
		case evError:
			if c.panic != nil {
				panic(c.panic)
			}
			return true, c.err
		}
		r.res.Generated += c.gen
	}
	return false, nil
}

// addState stores a new state, within the caps on states and memory
// (extra is memory the round's buffers take beside the store).
func (r *run) addState(fp uint64, b []byte, parent int32, via int16, extra int64) int32 {
	if int64(r.st.len()) >= r.lim.MaxStates {
		panic(bail{errf(CodeTooLarge, "more than %d distinct states (the cap)", r.lim.MaxStates)})
	}
	id := r.st.add(fp, b, parent, via)
	if r.wantLiv {
		r.edges = append(r.edges, nil)
		r.moves = append(r.moves, false)
	}
	if id&0xFF == 0 || len(b) > 4096 {
		mem := r.memory() + extra
		r.peak = max(r.peak, mem)
		if mem > r.lim.MaxMemory {
			panic(bail{errf(CodeTooLarge, "the states found take more than %d bytes (the cap), at %d states", r.lim.MaxMemory, r.st.len())})
		}
	}
	return id
}

// spend counts memory liveness takes beside the store against the cap.
func (r *run) spend(n int64) {
	r.liveMem += n
	if mem := r.memory(); mem > r.lim.MaxMemory {
		r.peak = max(r.peak, mem)
		panic(bail{errf(CodeTooLarge, "the states found and the liveness check's bookkeeping take more than %d bytes (the cap), at %d states", r.lim.MaxMemory, r.st.len())})
	}
	r.peak = max(r.peak, r.memory())
}

// memory is the bytes the stored states take, as counted.
func (r *run) memory() int64 {
	mem := r.st.memory() + r.liveMem
	if r.wantLiv {
		mem += int64(cap(r.edges))*24 + int64(cap(r.moves)) + r.edgeMem
	}
	return mem
}

// initial generates the initial states, checking each new one (and each a
// CONSTRAINT drops) against the invariants, as TLC does.
func (r *run) initial() (stop *Def, state []Value) {
	m := r.m
	m.cur, m.next, m.initMode = nil, make([]Value, len(r.sp.vars)), true
	defer func() { m.next, m.initMode = nil, false }()
	m.act(r.init, nil, func() bool {
		if i := slices.Index(m.next, nil); i >= 0 {
			throw(CodeEval, "an initial state does not give the variable %s a value", m.varName(i))
		}
		vals := slices.Clone(m.next)
		saveNext := m.next
		m.cur, m.next, m.initMode = vals, nil, false
		defer func() { m.cur, m.next, m.initMode = nil, saveNext, true }()
		fresh := true
		if r.inModel(m) {
			b := r.enc.state(vals)
			fp := hashBytes(b)
			if r.st.find(fp, b) >= 0 {
				fresh = false
			} else {
				r.addState(fp, b, -1, -1, 0)
			}
		}
		if fresh {
			if inv := r.violated(m); inv != nil {
				stop, state = inv, vals
				return true
			}
		}
		return false
	})
	return stop, state
}
