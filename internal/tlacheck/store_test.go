package tlacheck

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Every kind of value survives the store's encoding: decoded, it equals
// what was encoded, and encodes to the same bytes again; lazy sets come
// back as finite sets. With the run's string table and without it, and
// with strings the table does not hold.
func TestStore_EncodingRoundTrips(t *testing.T) {
	exprs := []string{
		`TRUE`, `FALSE`, `0`, `-1`, `2147483647`, `-2147483647 - 1`, `300`,
		`"a"`, `""`, `"not in the table"`, `"üñí"`,
		`<< >>`, `<<1, "a", TRUE>>`, `<<<<1>>, << >>>>`,
		`[a |-> 1, b |-> "x"]`, `[b |-> [c |-> <<1>>], a |-> {}]`,
		`[x \in {2, 5} |-> x * 2]`, `[x \in {<<1>>, <<2>>} |-> {x}]`,
		`{}`, `{1, 2, 3}`, `{"b", "a"}`, `{{1}, {}}`, `{[a |-> 1], [a |-> 2]}`,
		`1..4`, `{x \in 1..9 : x % 3 = 0}`, `{x * x : x \in -2..2}`, `UNION {{1}, {2, 3}}`,
		`[a : {1, 2}, b : BOOLEAN]`, `[{1, 2} -> {"p", "q"}]`, `{1} \cup {2}`, `(1..5) \ {3}`,
		`<<{x \in 1..3 : x > 1}, [k \in {"a"} |-> 1..2]>>`,
	}
	tables := map[string]*strTable{
		"no table":   nil,
		"with table": newStrTable([]string{"a", "b", "x", "p", "q", "k", "c"}),
	}
	for name, tab := range tables {
		for _, expr := range exprs {
			v, err := evalConst("", expr, Limits{})
			require.NoError(t, err, expr)
			enc := encoder{strs: tab}
			b := slices.Clone(enc.state([]Value{v, Int(7)}))
			got := newDecoder(tab).state(b, nil)
			require.Len(t, got, 2, "%s: %s", name, expr)
			assert.Equal(t, 0, compare(v, got[0]), "%s: %s decodes to %s", name, expr, Format(got[0]))
			assert.Equal(t, Format(v), Format(got[0]), "%s: %s", name, expr)
			again := encoder{strs: tab}
			assert.Equal(t, b, again.state(got), "%s: %s encodes again to the same bytes", name, expr)
		}
	}
}

// Equal values in any form have equal encodings; distinct ones distinct.
func TestStore_EncodingIsCanonical(t *testing.T) {
	enc := func(expr string) string {
		v, err := evalConst("", expr, Limits{})
		require.NoError(t, err, expr)
		e := encoder{strs: newStrTable([]string{"a"})}
		return string(e.state([]Value{v}))
	}
	for _, pair := range [][2]string{
		{`<<1, 2>>`, `[i \in {1, 2} |-> i]`},
		{`[a |-> 1, b |-> 2]`, `[x \in {"b", "a"} |-> IF x = "a" THEN 1 ELSE 2]`},
		{`{1, 2, 3}`, `1..3`},
		{`{1, 2, 3}`, `{3} \cup {1, 2}`},
		{`{2, 4}`, `{x \in 1..5 : x % 2 = 0}`},
		{`{}`, `{x \in {1} : FALSE}`},
		{`<< >>`, `[x \in {} |-> 1]`},
	} {
		assert.Equal(t, enc(pair[0]), enc(pair[1]), "%s = %s", pair[0], pair[1])
	}
	for _, pair := range [][2]string{
		{`<<1, 2>>`, `<<2, 1>>`}, {`"1"`, `1`}, {`{}`, `<< >>`}, {`"a"`, `"b"`},
		{`[a |-> 1]`, `[b |-> 1]`}, {`{<<1>>}`, `{1}`}, {`TRUE`, `1`},
	} {
		assert.NotEqual(t, enc(pair[0]), enc(pair[1]), "%s /= %s", pair[0], pair[1])
	}
}

// The seen-set is exact: two states with one fingerprint are both kept,
// and each is found by its own bytes (a collision costs a comparison,
// never a state).
func TestStore_FingerprintCollisionsNeverMergeStates(t *testing.T) {
	s := newStore()
	const fp = 0xDEADBEEF
	a, b := []byte{encInt, 2}, []byte{encInt, 4}
	ia := s.add(fp, a, -1, -1)
	require.Equal(t, int32(-1), s.find(fp, b), "b has a's fingerprint but is not stored")
	ib := s.add(fp, b, ia, 0)
	assert.NotEqual(t, ia, ib)
	assert.Equal(t, ia, s.find(fp, a))
	assert.Equal(t, ib, s.find(fp, b))
	assert.Equal(t, a, s.enc(ia))
	assert.Equal(t, b, s.enc(ib))
	assert.Equal(t, int32(-1), s.find(fp+1, a), "the same bytes under another fingerprint are not looked at")
}

// Many states, through the table's growth and across arena chunks (one
// encoding larger than a chunk among them): each is found, by id, as
// stored.
func TestStore_GrowsAndFindsEveryState(t *testing.T) {
	s := newStore()
	var encs [][]byte
	for i := range 50_000 {
		b := fmt.Appendf(nil, "state %d", i)
		if i == 1234 {
			b = append(b, make([]byte, 3*arenaChunk)...)
		}
		encs = append(encs, b)
		require.Equal(t, int32(i), s.add(hashBytes(b), b, int32(i-1), int16(i%7)))
	}
	assert.Equal(t, 50_000, s.len())
	for i, b := range encs {
		require.Equal(t, int32(i), s.find(hashBytes(b), b))
		require.Equal(t, b, s.enc(int32(i)))
		require.Equal(t, int32(i-1), s.parent[i])
	}
	assert.Equal(t, int32(-1), s.find(hashBytes([]byte("nope")), []byte("nope")))
	assert.Greater(t, s.memory(), int64(3*arenaChunk), "the memory counted includes the arena")
}

// A successor's encoding reuses the bytes of the variables it leaves as
// they were, and is the same as encoding it whole.
func TestStore_SuccessorReusesUnchangedVariables(t *testing.T) {
	tab := newStrTable([]string{"a"})
	enc := encoder{strs: tab}
	cur := []Value{Int(1), &Record{Names: []string{"a"}, Vals: []Value{Str("a")}}, Tuple{Int(1)}, &SetVal{elems: []Value{Int(2)}}}
	curEnc := slices.Clone(enc.state(cur))
	dec := newDecoder(tab)
	vals, segs := dec.stateSegs(curEnc, nil, nil)
	require.Len(t, segs, len(cur)+1)
	next := slices.Clone(vals)
	next[0] = Int(2)
	whole := encoder{strs: tab}
	assert.Equal(t, whole.state(next), enc.successor(next, vals, curEnc, segs))
	assert.True(t, sameValue(vals[1], next[1]))
	assert.False(t, sameValue(vals[0], next[0]))
	assert.False(t, sameValue(Tuple{Int(1)}, Tuple{Int(1)}), "equal but not the same: encoded afresh")
}

// allocsPerStateMax bounds TestCheck_AllocationsPerState (measured: see its log).
const allocsPerStateMax = 25.0 // 13.8 at phase 2

// The specifications of the determinism tests: holding, violating, a
// deadlock, a CONSTRAINT, and liveness.
var determinismCases = []struct{ name, src, cfg string }{
	{"holds", mod(`VARIABLES x, y
Init == x = 0 /\ y = 0
Next == \/ x < 30 /\ x' = x + 1 /\ UNCHANGED y
        \/ y < 30 /\ y' = y + 1 /\ UNCHANGED x
        \/ x > 0 /\ y > 0 /\ x' = x - 1 /\ y' = y - 1
Inv == x + y <= 60
Spec == Init /\ [][Next]_<<x, y>>`), cfgOf("INVARIANT Inv")},
	{"violated", mod(`VARIABLES x, y
Init == x = 0 /\ y = 0
Next == \/ x < 40 /\ x' = x + 1 /\ UNCHANGED y
        \/ y < 40 /\ y' = (y + x) % 41 /\ UNCHANGED x
Inv == ~(x = 37 /\ y = 3)
Spec == Init /\ [][Next]_<<x, y>>`), cfgOf("INVARIANT Inv")},
	{"deadlock", mod(`VARIABLES x, y
Init == x = 0 /\ y \in 0..20
Next == x < 25 /\ x' = x + 1 /\ UNCHANGED y
Spec == Init /\ [][Next]_<<x, y>>`), "SPECIFICATION Spec\n"},
	{"constraint", mod(`VARIABLES x, y
Init == x = 0 /\ y = 0
Next == \/ x' = x + 1 /\ UNCHANGED y
        \/ y' = y + 2 /\ UNCHANGED x
Small == x <= 30 /\ y <= 30
Inv == x + y < 100
Spec == Init /\ [][Next]_<<x, y>>`), cfgOf("CONSTRAINT Small", "INVARIANT Inv")},
	{"liveness", mod(`VARIABLES x, y
Init == x = 0 /\ y \in 0..9
Next == \/ x < 20 /\ x' = x + 1 /\ UNCHANGED y
        \/ x = 20 /\ y > 0 /\ y' = y - 1 /\ UNCHANGED x
Done == x = 20 /\ y = 0
Spec == Init /\ [][Next]_<<x, y>> /\ WF_<<x, y>>(Next)
Live == <>Done`), cfgOf("PROPERTY Live")},
	{"liveness violated", mod(`VARIABLES x
Init == x = 0
Next == x' = (x + 1) % 50
Spec == Init /\ [][Next]_x /\ WF_x(Next)
Live == <>(x = 99)`), cfgOf("PROPERTY Live")},
}

// The parallel search's results do not depend on the number of workers:
// counts, verdicts, depths, traces, Generated and errors are identical,
// because each level's successors are merged in one fixed order (and
// identical to the one-worker search's, which is a FIFO BFS).
func TestCheck_ParallelIsDeterministic(t *testing.T) {
	for _, tc := range determinismCases {
		var first *Result
		var firstErr error
		for _, w := range []int{1, 2, 3, 8, 33} {
			res, err := checkSrc(t, tc.src, tc.cfg, Options{Workers: w})
			if w == 1 {
				first, firstErr = res, err
				continue
			}
			if firstErr != nil {
				require.Error(t, err, "%s at %d workers", tc.name, w)
				assert.Equal(t, firstErr.Error(), err.Error(), "%s at %d workers", tc.name, w)
				continue
			}
			require.NoError(t, err, "%s at %d workers", tc.name, w)
			got, want := *res, *first
			got.Workers, want.Workers = 0, 0
			got.Memory, want.Memory = 0, 0
			assert.Equal(t, want, got, "%s at %d workers", tc.name, w)
		}
		if tc.name == "deadlock" {
			requireCode(t, firstErr, CodeDeadlock)
		} else {
			require.NoError(t, firstErr, tc.name)
		}
	}
	// Near the memory cap too: rounds and each chunk's share of the cap
	// are constants, so the run stops (or not) at the same place, with the
	// same message, at any number of workers.
	wide := mod("VARIABLES x, y\nInit == x = 0 /\\ y = 0\nNext == x' \\in 0..60 /\\ y' \\in 0..60\nSpec == Init /\\ [][Next]_<<x, y>>")
	for _, mem := range []int64{24 << 20, 1300 << 10, 1100 << 10, 1 << 20} {
		var want string
		for _, w := range []int{1, 8, 16, 33} {
			res, err := checkSrc(t, wide, cfgOf(), Options{Workers: w, Limits: Limits{MaxMemory: mem}})
			got := ""
			if err != nil {
				got = err.Error()
			} else {
				got = fmt.Sprint(res.Verdict, res.Distinct, res.Generated)
			}
			assert.NotContains(t, got, "-", "never a negative share")
			if w == 1 {
				want = got
				continue
			}
			assert.Equal(t, want, got, "%d bytes at %d workers", mem, w)
		}
	}
}

// The hand-written specifications small enough for go test (docs/specs,
// scope H of issue #50): every order-free number scripts/tla-expect.txt
// records from TLC, at one worker and at several, and the several-worker
// run equal to the one-worker run, its violated invariants' partial counts
// too. The large runs are tla-check.sh's (TLA_CHECKER=both).
func TestCheck_SmallHandWrittenSpecsAgreeWithTLC(t *testing.T) {
	dir := filepath.Join("..", "..", "docs", "specs")
	expect := map[string][3]string{}
	data, err := os.ReadFile(filepath.Join("..", "..", "scripts", "tla-expect.txt"))
	require.NoError(t, err)
	for l := range strings.SplitSeq(string(data), "\n") {
		l, _, _ = strings.Cut(l, "#")
		f := strings.Fields(l)
		if len(f) < 4 || !strings.HasPrefix(f[0], "specs/") {
			continue
		}
		depth := ""
		if len(f) > 4 {
			depth = strings.TrimPrefix(f[4], "depth=")
		}
		expect[strings.TrimPrefix(f[0], "specs/")+" "+f[2]] = [3]string{f[1], strings.TrimPrefix(f[3], "states="), depth}
	}
	small := []string{
		"PageSwitch.cfg Agree", "PageSwitch.cfg NoOtherProjectSnapshot", "PageSwitch.cfg TypeOK",
		"PageSwitch.cfg Witness_Closed", "PageSwitch.cfg Witness_Dropped", "PageSwitch.before.cfg NoOtherProjectSnapshot",
		"OpfsProjects.removefail.cfg TypeOK", "OpfsProjects.removefail.cfg NoProjectLost",
		"OpfsProjects.before.cfg NoTornProject", "OpfsProjects.before.cfg WritableOnlyOnProjects",
		"OpfsProjects.read.cfg Witness_Export", "SessionSwitch.cfg Witness_Switched",
		"DiskProjects.before.cfg NoLostUpdate", "DiskProjects.before.cfg NoTornRead",
		"DiskProjects.cachebefore.cfg LoadSeesDisk", "DiskProjects.cfg Witness_MidConflict",
	}
	if testing.Short() {
		small = small[:6]
	}
	read := func(name string) ([]byte, error) { return os.ReadFile(filepath.Join(dir, name+".tla")) }
	for _, key := range small {
		want, ok := expect[key]
		require.True(t, ok, "%s is in scripts/tla-expect.txt", key)
		cfgName, check, _ := strings.Cut(key, " ")
		module, _, _ := strings.Cut(cfgName, ".")
		sp, err := Load(module, read, Limits{})
		require.NoError(t, err, key)
		text, err := os.ReadFile(filepath.Join(dir, cfgName))
		require.NoError(t, err)
		var b strings.Builder
		for l := range strings.SplitSeq(string(text), "\n") {
			if strings.HasPrefix(l, "INVARIANT ") || strings.HasPrefix(l, "PROPERTY ") {
				continue
			}
			b.WriteString(l + "\n")
			if l == "SPECIFICATION Spec" {
				b.WriteString("INVARIANT " + check + "\n")
			}
		}
		cfg, err := ParseConfig(cfgName, []byte(b.String()), Limits{})
		require.NoError(t, err, key)
		one, err := Check(sp, cfg, Options{Workers: 1})
		require.NoError(t, err, key)
		many, err := Check(sp, cfg, Options{Workers: 6})
		require.NoError(t, err, key)
		got := [3]string{string(one.Verdict), fmt.Sprint(one.Distinct), ""}
		if one.Verdict == Violated {
			got[2] = fmt.Sprint(one.Depth)
			got[1] = want[1] // a violated invariant's partial count is TLC's order's
			require.Len(t, one.Trace, one.Depth, key)
		}
		assert.Equal(t, want, got, key)
		one.Workers, many.Workers, one.Memory, many.Memory = 0, 0, 0, 0
		assert.Equal(t, *one, *many, "%s: the same at 1 and 6 workers", key)
	}
}

// A level of huge fan-out stops at the memory cap while its successors are
// being generated, before they exhaust memory: a round's candidates have
// what the cap leaves beside the stored states. The same error at any
// number of workers.
func TestCheck_FanOutBombStopsAtTheMemoryCap(t *testing.T) {
	bomb := mod("VARIABLES x, y\nInit == x = 0 /\\ y = 0\nNext == x' \\in 0..3000 /\\ y' \\in 0..3000\nSpec == Init /\\ [][Next]_<<x, y>>")
	var msgs []string
	for _, w := range []int{1, 4} {
		_, err := checkSrc(t, bomb, cfgOf(), Options{Workers: w, Limits: Limits{MaxMemory: 64 << 20}})
		requireCode(t, err, CodeTooLarge, "%d workers", w)
		assert.Contains(t, err.Error(), "bytes", "%d workers", w)
		msgs = append(msgs, err.Error())
	}
	assert.Equal(t, msgs[0], msgs[1])
}

// Allocation regression: the search allocates a bounded number of times
// per distinct state (decoding it, evaluating its successors), counted,
// not timed. A change that brings back a value tree per stored state, or
// an allocation per generated successor's bytes, fails this.
func TestCheck_AllocationsPerState(t *testing.T) {
	tc := determinismCases[0]
	sp, err := loadSrc(tc.src, Limits{})
	require.NoError(t, err)
	cfg, err := ParseConfig("M.cfg", []byte(tc.cfg), Limits{})
	require.NoError(t, err)
	var states int64
	allocs := testing.AllocsPerRun(3, func() {
		res, err := Check(sp, cfg, Options{Workers: 1})
		require.NoError(t, err)
		states = res.Distinct
	})
	require.Equal(t, int64(961), states)
	perState := allocs / float64(states)
	t.Logf("%.1f allocations per state", perState)
	assert.Less(t, perState, allocsPerStateMax)
}

func BenchmarkCheck_Search(b *testing.B) {
	tc := determinismCases[0]
	sp, err := loadSrc(tc.src, Limits{})
	require.NoError(b, err)
	cfg, err := ParseConfig("M.cfg", []byte(tc.cfg), Limits{})
	require.NoError(b, err)
	for _, w := range []int{1, 4} {
		b.Run(fmt.Sprintf("workers=%d", w), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				res, err := Check(sp, cfg, Options{Workers: w})
				require.NoError(b, err)
				b.ReportMetric(float64(res.Distinct), "states")
			}
		})
	}
}

// A canceled context stops a run that would otherwise take long, with
// tla.cancelled, at any number of workers.
func TestCheck_Canceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	big := mod("VARIABLES x, y\nInit == x = 0 /\\ y = 0\nNext == x' \\in 0..2000 /\\ y' \\in 0..2000\nSpec == Init /\\ [][Next]_<<x, y>>")
	for _, w := range []int{1, 3} {
		_, err := checkSrc(t, big, cfgOf(), Options{Workers: w, Context: ctx})
		requireCode(t, err, CodeCanceled, "%d workers", w)
	}
}

// Yield is called during a long run (the playground's lets its worker's
// event loop run), and the result does not change.
func TestCheck_Yields(t *testing.T) {
	tc := struct{ src, cfg string }{mod(`VARIABLES x, y
Init == x = 0 /\ y = 0
Next == \/ x < 150 /\ x' = x + 1 /\ UNCHANGED y
        \/ y < 150 /\ y' = y + 1 /\ UNCHANGED x
Spec == Init /\ [][Next]_<<x, y>>`), cfgOf()}
	plain, err := checkSrc(t, tc.src, tc.cfg, Options{})
	require.NoError(t, err)
	var mu sync.Mutex
	yields := 0
	res, err := checkSrc(t, tc.src, tc.cfg, Options{Workers: 2, Yield: func() { mu.Lock(); yields++; mu.Unlock() }})
	require.NoError(t, err)
	assert.Positive(t, yields)
	assert.Equal(t, plain.Distinct, res.Distinct)
}

// A violated property's trace names the action of every step after the
// first, the cycle's first step included (it once printed as an initial
// state).
func TestCheck_LassoStepsAreNamed(t *testing.T) {
	src := mod("VARIABLE x\nInit == x \\in {0, 1}\nFlip == x' = 1 - x\nNext == Flip\nSpec == Init /\\ [][Next]_x /\\ WF_x(Next)\nP == <>(x = 5)")
	res, err := checkSrc(t, src, cfgOf("PROPERTY P"), Options{})
	require.NoError(t, err)
	require.Equal(t, Violated, res.Verdict)
	require.Greater(t, len(res.Trace), 1)
	assert.Equal(t, "", res.Trace[0].Action)
	for i, s := range res.Trace[1:] {
		assert.Equal(t, "Flip", s.Action, "step %d", i+2)
	}
}

// A panic that is not the checker's (a bug) raised in a worker goroutine
// reaches the caller's goroutine, where a recover sees it (the CLI's exit
// 70), never killing the process from a goroutine.
func TestCheck_WorkerPanicReachesTheCaller(t *testing.T) {
	src := mod(`VARIABLES x, y
Init == x = 0 /\ y = 0
Next == \/ x < 400 /\ x' = x + 1 /\ UNCHANGED y
        \/ y < 400 /\ y' = y + 1 /\ UNCHANGED x
Spec == Init /\ [][Next]_<<x, y>>`)
	for _, w := range []int{1, 3} {
		got := func() (x any) {
			defer func() { x = recover() }()
			_, _ = checkSrc(t, src, cfgOf(), Options{Workers: w, Yield: func() { panic("boom") }})
			return nil
		}()
		assert.Equal(t, "boom", got, "%d workers", w)
	}
}

// Liveness's bookkeeping counts against the memory cap: a property over
// a state space whose store fits stops at the cap (tla.too_large) when
// its ~P arrays and the fairness cache would not.
func TestCheck_LivenessMemoryIsCapped(t *testing.T) {
	src := mod(`VARIABLES x, y
Init == x = 0 /\ y = 0
Next == \/ x < 300 /\ x' = x + 1 /\ UNCHANGED y
        \/ y < 300 /\ y' = y + 1 /\ UNCHANGED x
Spec == Init /\ [][Next]_<<x, y>> /\ WF_<<x, y>>(Next)
Live == <>(x = 300 /\ y = 300)`)
	full, err := checkSrc(t, src, cfgOf("PROPERTY Live"), Options{})
	require.NoError(t, err)
	require.Equal(t, Holds, full.Verdict)
	// Its ~P arrays alone are about 30 bytes a state (90,601 states: 2.7 MB)
	// beyond the search's peak: a cap 1 MB under the whole peak lets the
	// search finish and stops the liveness check.
	_, err = checkSrc(t, src, cfgOf("PROPERTY Live"), Options{Limits: Limits{MaxMemory: full.Memory - 1<<20}})
	requireCode(t, err, CodeTooLarge)
	assert.Contains(t, err.Error(), "liveness")
}
