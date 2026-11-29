package core

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/contract/contracttest"
	"github.com/SandwichLabs/domainforge/internal/gen"
	"github.com/SandwichLabs/domainforge/internal/tlacheck"
)

// tlaDeps is the checkout example with the tla target enabled and
// decimal_scale 2, as tla-check.sh sets it up.
func tlaDeps(t *testing.T) (string, Deps) {
	t.Helper()
	dir := copyTree(t)
	d := storeDeps(t, dir)
	ctx := context.Background()
	_, err := GenEnable().Run(ctx, d, GenToggleIn{Target: "tla"})
	require.NoError(t, err)
	_, err = GenSet().Run(ctx, d, GenSetIn{Target: "tla", Key: "decimal_scale", Value: "2"})
	require.NoError(t, err)
	return dir, d
}

// fixtureDeps is a project made from one of internal/gen's tla fixtures (an
// apply document), with the tla target enabled.
func fixtureDeps(t *testing.T, name string, settings map[string]string) Deps {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	d := storeDeps(t, dir)
	_, err := Init().Run(ctx, d, InitIn{Name: "Fx"})
	require.NoError(t, err)
	doc, err := os.ReadFile(filepath.Join("..", "gen", "testdata", "tla", name+".yaml"))
	require.NoError(t, err)
	_, err = Apply().Run(ctx, d, ApplyIn{Document: string(doc)})
	require.NoError(t, err)
	_, err = GenEnable().Run(ctx, d, GenToggleIn{Target: "tla"})
	require.NoError(t, err)
	for k, v := range settings {
		_, err = GenSet().Run(ctx, d, GenSetIn{Target: "tla", Key: k, Value: v})
		require.NoError(t, err)
	}
	return d
}

// expectOf is scripts/tla-expect.txt's lines for one project, by "FILE.cfg
// NAME": verdict, states, depth.
func expectOf(t *testing.T, project string) map[string][3]string {
	t.Helper()
	f, err := os.Open(filepath.Join("..", "..", "scripts", "tla-expect.txt"))
	require.NoError(t, err)
	defer f.Close()
	out := map[string][3]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line, _, _ := strings.Cut(sc.Text(), "#")
		fs := strings.Fields(line)
		if len(fs) < 4 || !strings.HasPrefix(fs[0], project+"/") {
			continue
		}
		depth := ""
		if len(fs) > 4 {
			depth = strings.TrimPrefix(fs[4], "depth=")
		}
		out[strings.TrimPrefix(fs[0], project+"/")+" "+fs[2]] = [3]string{fs[1], strings.TrimPrefix(fs[3], "states="), depth}
	}
	require.NoError(t, sc.Err())
	return out
}

// gen check on the checkout example is what TLC reported for it
// (scripts/tla-expect.txt): every check, its verdict, a holding check's
// distinct states and a violated invariant's depth; the checks are the
// generator's, and every one passes.
func TestGenCheck_CheckoutAgreesWithTLC(t *testing.T) {
	t.Parallel()
	_, d := tlaDeps(t)
	res, err := GenCheck().Run(context.Background(), d, GenCheckIn{Workers: 2})
	require.NoError(t, err)
	out := res.Data
	want := expectOf(t, "checkout")
	got := map[string][3]string{}
	for _, m := range out.Modules {
		for _, c := range m.Checks {
			if c.Derived {
				// No .cfg names it: the rules module's two parts (R-001 reads
				// no field), every rule at once reached exactly when each is.
				assert.Equal(t, "Ordering_Order_rules", m.Module)
				assert.Equal(t, "Satisfiable_All", c.Name)
				assert.Equal(t, []string{"Satisfiable_R001", "Satisfiable_R002"}, c.Of)
				assert.Equal(t, "violated", c.Verdict)
				assert.Len(t, c.Trace, 2, "each part's initial state")
				assert.Equal(t, []int{1, 2}, []int{c.Trace[0].Index, c.Trace[1].Index})
				assert.True(t, c.Passed)
				continue
			}
			key := filepath.Base(c.Config) + " " + c.Name
			states, depth := fmt.Sprint(c.States), ""
			if c.Verdict == "violated" && c.Kind == "invariant" {
				states, depth = want[key][1], fmt.Sprint(c.Depth) // a partial count is TLC's order's
				assert.Len(t, c.Trace, c.Depth, key)
				assert.Equal(t, "", c.Trace[0].Action, "%s starts in an initial state", key)
			}
			got[key] = [3]string{c.Verdict, states, depth}
			assert.True(t, c.Passed, key)
		}
	}
	assert.Equal(t, want, got)
	assert.True(t, out.Passed)
	assert.True(t, out.Stale, "gen/tla is not written in the copy")
	assert.Equal(t, GenCheckTotals{Checks: 28, Holds: 11, Reached: 17}, out.Totals)
	for _, m := range out.Modules {
		// R-001 is exact (Money.amount has scale 2): no module has an
		// unknown (issue #59 items 4-5).
		assert.Equal(t, "trustworthy", m.Trust, m.Module)
		assert.Zero(t, m.Unknowns, m.Module)
		assert.NotEmpty(t, m.URI, m.Module)
	}
	assert.Equal(t, []string{CodeTLAStale}, contracttest.CodesOf(res.Problems))
}

// A violated check that should hold fails the gate (exit 1, data null,
// tla.violated naming the check, its depth and its actions), with the
// result for the CLI's text output; --report returns the same result as
// data at exit 0. A violated InBounds makes the module's other results
// optimistic. The effects fixture: Leaky1's and Leaky2's counters leave
// their bounds.
func TestGenCheck_GateAndReport(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	d := fixtureDeps(t, "effects", nil)
	_, err := GenCheck().Run(ctx, d, GenCheckIn{Modules: []string{"Fx_Leaky2_lifecycle"}})
	require.Error(t, err)
	assert.Equal(t, contract.ExitInvalid, contract.ExitCode(err))
	var cf *CheckFailure
	require.True(t, errors.As(err, &cf))
	report, ok := cf.Report.(GenCheckOut)
	require.True(t, ok)
	assert.False(t, report.Passed)
	ps := contract.ProblemsOf(err)
	require.GreaterOrEqual(t, len(ps), 2)
	assert.Equal(t, CodeTLAViolated, ps[0].Code)
	assert.Contains(t, ps[0].Message, "InBounds of Fx_Leaky2_lifecycle is violated at depth 2: Init -> ")
	assert.Equal(t, "gen/tla/Fx_Leaky2_lifecycle.cfg", ps[0].Location)
	assert.NotEmpty(t, ps[0].URI)
	assert.Contains(t, ps[1].Message, "NoTrap of Fx_Leaky2_lifecycle is violated at depth 1")

	res, err := GenCheck().Run(ctx, d, GenCheckIn{Modules: []string{"Fx_Leaky2_lifecycle"}, Report: true})
	require.NoError(t, err)
	assert.Equal(t, report, res.Data, "the report is the gate's result")
	require.Len(t, res.Data.Modules, 1)
	m := res.Data.Modules[0]
	assert.True(t, m.Bounded)
	assert.Equal(t, "optimistic", m.Trust, "InBounds is violated")
	byName := map[string]GenCheckRun{}
	for _, c := range m.Checks {
		byName[c.Name] = c
	}
	assert.Equal(t, "violated", byName["InBounds"].Verdict)
	assert.Equal(t, "holds", byName["AlwaysTerminates"].Verdict)
	assert.Equal(t, int64(4), byName["AlwaysTerminates"].States)
	assert.Equal(t, "optimistic", byName["NoDeadEnd"].Trust)
	assert.Equal(t, "violated", byName["NoTrap"].Verdict)
	assert.Equal(t, 2, res.Data.Totals.Violated, "InBounds and NoTrap")
	assert.Contains(t, contracttest.CodesOf(res.Problems), CodeTLAViolated, "the findings are problems of the report too")

	// A module whose InBounds holds and has no unknowns is trustworthy.
	res, err = GenCheck().Run(ctx, d, GenCheckIn{Report: true})
	require.NoError(t, err)
	trust := map[string]string{}
	for _, m := range res.Data.Modules {
		trust[m.Module] = m.Trust
	}
	assert.Equal(t, "optimistic", trust["Fx_Leaky1_lifecycle"])
	assert.Contains(t, trust, "Fx_Counter_lifecycle")
}

// Refusals before anything is checked: the target not enabled (exit 2,
// hint gen enable tla), a module the target does not generate (exit 3,
// listing them), a negative cap (exit 2).
func TestGenCheck_Refusals(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, err := GenCheck().Run(ctx, storeDeps(t, copyTree(t)), GenCheckIn{})
	require.Error(t, err)
	assert.Equal(t, contract.ExitUsage, contract.ExitCode(err))
	ps := contract.ProblemsOf(err)
	assert.Equal(t, CodeTLADisabled, ps[0].Code)
	assert.Equal(t, "domainforge gen enable tla", ps[0].Hint)

	_, d := tlaDeps(t)
	_, err = GenCheck().Run(ctx, d, GenCheckIn{Modules: []string{"Nope"}})
	require.Error(t, err)
	assert.Equal(t, contract.ExitNotFound, contract.ExitCode(err))
	assert.Contains(t, contract.ProblemsOf(err)[0].Message, "Ordering_PlaceOrder")

	_, err = GenCheck().Run(ctx, d, GenCheckIn{MaxStates: -1})
	assert.Equal(t, contract.ExitUsage, contract.ExitCode(err))
}

// The model's errors block the check (gen.blocked, exit 1): what it
// generates then is not the model's.
func TestGenCheck_BlockedByModelErrors(t *testing.T) {
	t.Parallel()
	dir, d := tlaDeps(t)
	path := filepath.Join(dir, "contexts", "ordering", "objects", "order.yaml")
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, []byte(strings.Replace(string(data), "type: Money", "type: NoSuchType", 1)), 0o600))
	_, err = GenCheck().Run(context.Background(), d, GenCheckIn{})
	require.Error(t, err)
	assert.Equal(t, contract.ExitInvalid, contract.ExitCode(err))
	assert.Equal(t, CodeGenBlocked, contract.ProblemsOf(err)[0].Code)
}

// Caps: a check over its state cap is not finished (verdict error, the
// checker's tla.too_large) and fails the gate; options over the platform's
// caps (Deps.CheckCaps, the playground's) are clamped, with an info; a run
// whose time budget is spent leaves the rest unchecked, which fails too.
func TestGenCheck_Caps(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, d := tlaDeps(t)
	res, err := GenCheck().Run(ctx, d, GenCheckIn{Modules: []string{"Ordering_PlaceOrder"}, MaxStates: 100, Report: true})
	require.NoError(t, err)
	assert.False(t, res.Data.Passed)
	c := res.Data.Modules[0].Checks[0]
	assert.Equal(t, "error", c.Verdict)
	assert.Equal(t, "tla.too_large", c.Problem)
	assert.False(t, c.Passed)
	assert.Contains(t, contracttest.CodesOf(res.Problems), CodeTLACheckFail)

	d.CheckCaps = &CheckCaps{MaxStates: 1000, MaxMemoryMB: 64, TimeoutSecs: 30, Workers: 1}
	res, err = GenCheck().Run(ctx, d, GenCheckIn{Modules: []string{"Payments_Payment_lifecycle"}, MaxStates: 1_000_000, Workers: 8})
	require.NoError(t, err)
	assert.Equal(t, GenCheckLimits{MaxStates: 1000, MaxMemoryMB: 64, Timeout: 30, Workers: 1}, res.Data.Limits)
	clamped := 0
	for _, p := range res.Problems {
		if p.Code == CodeTLAClamped {
			clamped++
			assert.Equal(t, contract.SeverityInfo, p.Severity)
		}
	}
	assert.Equal(t, 2, clamped, "max_states and workers were given over the caps; the defaults are clamped silently")
	assert.True(t, res.Data.Passed)

	// A clock past the budget after the first check: every later check is
	// unchecked.
	start := time.Unix(1_000_000, 0)
	reads := 0
	d.CheckCaps = nil
	d.checkClock = func() time.Time {
		reads++
		if reads > 3 {
			return start.Add(time.Hour)
		}
		return start
	}
	res, err = GenCheck().Run(ctx, d, GenCheckIn{Modules: []string{"Payments_Payment_lifecycle"}, Timeout: 60, Report: true})
	require.NoError(t, err)
	assert.False(t, res.Data.Passed)
	last := res.Data.Modules[0].Checks[len(res.Data.Modules[0].Checks)-1]
	assert.Equal(t, "unchecked", last.Verdict)
	assert.Equal(t, "unknown", last.Trust)
	assert.Positive(t, res.Data.Totals.Errors)
	n := 0
	for _, p := range res.Problems {
		if p.Code == CodeTLAUnchecked {
			n++
			assert.Contains(t, p.Message, "--timeout 60 seconds")
		}
	}
	assert.Equal(t, 1, n, "one summary for what the budget left")
}

// A canceled context stops the run, before the first check or between
// two: the command's error is the context's (the CLI's run.cancelled, exit
// 4, as for any canceled command), never a result with verdicts it did not
// reach. The time budget, by contrast, reports: the checks it left are one
// tla.unchecked naming --timeout's value (TestGenCheck_Caps).
func TestGenCheck_Canceled(t *testing.T) {
	t.Parallel()
	_, d := tlaDeps(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := GenCheck().Run(ctx, d, GenCheckIn{Modules: []string{"Ordering_PlaceOrder"}, Report: true})
	require.ErrorIs(t, err, context.Canceled)

	// Between checks: half way through the clock's reads.
	total := 0
	d.checkClock = func() time.Time { total++; return time.Now() }
	in := GenCheckIn{Report: true, Workers: 1}
	_, err = GenCheck().Run(context.Background(), d, in)
	require.NoError(t, err)
	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	reads := 0
	d.checkClock = func() time.Time {
		reads++
		if reads == total/2 {
			cancel()
		}
		return time.Now()
	}
	_, err = GenCheck().Run(ctx, d, in)
	require.ErrorIs(t, err, context.Canceled)
	assert.Less(t, reads, total, "the run stopped early")
}

// The same result at any number of workers, partial counts and traces
// included.
func TestGenCheck_WorkersDoNotChangeTheResult(t *testing.T) {
	t.Parallel()
	_, d := tlaDeps(t)
	one, err := GenCheck().Run(context.Background(), d, GenCheckIn{Workers: 1})
	require.NoError(t, err)
	many, err := GenCheck().Run(context.Background(), d, GenCheckIn{Workers: 4})
	require.NoError(t, err)
	a, b := one.Data, many.Data
	a.Limits.Workers, b.Limits.Workers = 0, 0
	assert.Equal(t, a, b)
}

// A model with nothing the tla target models checks nothing and says so;
// it passes (there is no check to fail).
func TestGenCheck_NothingToCheck(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := t.TempDir()
	d := storeDeps(t, dir)
	_, err := Init().Run(ctx, d, InitIn{Name: "Empty"})
	require.NoError(t, err)
	_, err = GenEnable().Run(ctx, d, GenToggleIn{Target: "tla"})
	require.NoError(t, err)
	res, err := GenCheck().Run(ctx, d, GenCheckIn{})
	require.NoError(t, err)
	assert.True(t, res.Data.Passed)
	assert.Empty(t, res.Data.Modules)
	assert.Contains(t, contracttest.CodesOf(res.Problems), CodeTLANothing)
}

// A .cfg's invariants run together (each violated one taken out and the
// rest run again) give exactly what a run of each alone gives: verdicts,
// counts (partial ones too), depths and traces. The checkout example and
// the effects fixture (violations of checks that should hold, a
// CONSTRAINT, liveness).
func TestGenCheck_GroupedRunsEqualRunsAlone(t *testing.T) {
	t.Parallel()
	for name, d := range map[string]Deps{"checkout": second(tlaDeps(t)), "effects": fixtureDeps(t, "effects", nil)} {
		in := GenCheckIn{Report: true, Workers: 2}
		grouped, err := GenCheck().Run(context.Background(), d, in)
		require.NoError(t, err, name)
		opts, _, err := checkOptions(d, in)
		require.NoError(t, err)
		alone := runAlone(t, d, opts)
		assert.Equal(t, alone, grouped.Data.Modules, name)
	}
}

func second[A, B any](_ A, b B) B { return b }

// runAlone is gen check with every check in a run of its own.
func runAlone(t *testing.T, d Deps, opts CheckCaps) []GenCheckModule {
	t.Helper()
	return runModules(t, d, opts, true, nil)
}

// runModules checks every module the way gen check does (alone: one run a
// check), after mutate edits the generated files.
func runModules(t *testing.T, d Deps, opts CheckCaps, alone bool, mutate func(map[string][]byte)) []GenCheckModule {
	t.Helper()
	p, _, err := loadProject(d)
	require.NoError(t, err)
	cfgs, err := genResolveTLA(p)
	require.NoError(t, err)
	out, err := d.generate(p, cfgs)
	require.NoError(t, err)
	data := map[string][]byte{}
	for _, f := range out.Files {
		data[filepath.Base(f.Path)] = f.Data
	}
	if mutate != nil {
		mutate(data)
	}
	ck := &checker{ctx: context.Background(), data: data, opts: opts, now: time.Now, deadline: time.Now().Add(time.Hour), alone: alone}
	var mods []GenCheckModule
	for _, m := range checkedModules(out) {
		mods = append(mods, ck.module(m))
	}
	return mods
}

// A module the generator refuses is a module not checked: tla.unchecked,
// an error, so the gate fails (a gate never passes on what it did not
// check).
func TestGenCheck_RefusedModuleIsUnchecked(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	d := storeDeps(t, t.TempDir())
	_, err := Init().Run(ctx, d, InitIn{Name: "C"})
	require.NoError(t, err)
	doc := `contexts:
  - name: Shop
    objects:
      - name: Cart
        kind: aggregate
        fields:
          - {name: id, type: uuid, identity: true}
          - {name: status, type: integer}
        machines:
          - name: lifecycle
            field: status
            states:
              - {name: Open, initial: true}
              - {name: Paid, terminal: true}
            transitions:
              - {from: Open, to: Paid, event: CartPaid}
      - {name: CartPaid, kind: event}
`
	_, err = Apply().Run(ctx, d, ApplyIn{Document: doc})
	require.NoError(t, err)
	_, err = GenEnable().Run(ctx, d, GenToggleIn{Target: "tla"})
	require.NoError(t, err)
	_, err = GenCheck().Run(ctx, d, GenCheckIn{})
	require.Error(t, err)
	assert.Equal(t, contract.ExitInvalid, contract.ExitCode(err))
	ps := contract.ProblemsOf(err)
	assert.Equal(t, CodeTLAUnchecked, ps[0].Code)
	assert.Contains(t, ps[0].Message, "the module Shop_Cart_lifecycle is not checked: ")
	assert.Contains(t, ps[0].Message, "gen.tla_state_collision")
	assert.NotEmpty(t, ps[0].URI)
	// Named with --module: the same, never tla.unknown_module.
	_, err = GenCheck().Run(ctx, d, GenCheckIn{Modules: []string{"Shop_Cart_lifecycle"}})
	require.Error(t, err)
	assert.Equal(t, contract.ExitInvalid, contract.ExitCode(err))
	assert.Equal(t, CodeTLAUnchecked, contract.ProblemsOf(err)[0].Code)
}

// Near the memory cap the result is the same at any number of workers:
// the checkout example's flow at decimal_scale 2 with 2, 16 and 32 MiB, at
// 8 and 32 workers (clamped to the CPUs there are, still several).
func TestGenCheck_MemoryCapDoesNotDependOnWorkers(t *testing.T) {
	t.Parallel()
	_, d := tlaDeps(t)
	d.CheckCaps = &CheckCaps{Workers: 64}
	for _, mb := range []int{2, 16, 32} {
		var want []GenCheckModule
		for _, w := range []int{8, 32} {
			res, err := GenCheck().Run(context.Background(), d, GenCheckIn{Modules: []string{"Ordering_PlaceOrder"}, MaxMemoryMB: mb, Workers: w, Report: true})
			require.NoError(t, err)
			if want == nil {
				want = res.Data.Modules
				continue
			}
			assert.Equal(t, want, res.Data.Modules, "%d MiB at %d workers", mb, w)
		}
	}
}

// A trace in a result is capped: past MaxTraceSteps states only the first
// and last halves are kept, each numbered by its place in the whole trace,
// and a value past MaxTraceValue bytes is cut (on a rune boundary) and
// ends in ...; truncated says so.
func TestGenCheck_TraceCaps(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("é", MaxTraceValue) // two bytes a rune
	var trace []tlacheck.Step
	for i := range 500 {
		trace = append(trace, tlacheck.Step{Action: fmt.Sprint("A", i), State: []tlacheck.Var{{Name: "x", Value: fmt.Sprint(i)}, {Name: "big", Value: long}}})
	}
	steps, cut := traceSteps(trace)
	assert.True(t, cut)
	require.Len(t, steps, MaxTraceSteps)
	assert.Equal(t, 1, steps[0].Index)
	assert.Equal(t, MaxTraceSteps/2, steps[MaxTraceSteps/2-1].Index)
	assert.Equal(t, 500-MaxTraceSteps/2+1, steps[MaxTraceSteps/2].Index)
	assert.Equal(t, 500, steps[len(steps)-1].Index)
	big := steps[0].Changed[1].Value
	assert.LessOrEqual(t, len(big), MaxTraceValue)
	assert.True(t, strings.HasSuffix(big, "..."))
	assert.True(t, utf8.ValidString(big))
	short, cut := traceSteps(trace[:3:3])
	assert.Len(t, short, 3)
	assert.True(t, cut, "the long value alone cuts it")
	small, cut := traceSteps([]tlacheck.Step{{State: []tlacheck.Var{{Name: "x", Value: "1"}}}})
	assert.False(t, cut)
	assert.Len(t, small, 1)
}

// Each template's gen check, pinned: commerce and booking pass,
// event-sourced fails on AlwaysTerminates (its account can be frozen and
// unfrozen forever: the hint turns liveness off), crud and blank have
// nothing to check.
func TestGenCheck_Templates(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, tc := range []struct {
		template string
		passed   bool
		checks   int
		code     string
	}{
		{"commerce", true, 28, ""},
		{"booking", true, 10, ""},
		{"event-sourced", false, 14, CodeTLAViolated},
		{"crud", true, 0, CodeTLANothing},
		{"blank", true, 0, CodeTLANothing},
	} {
		d := storeDeps(t, t.TempDir())
		_, err := Init().Run(ctx, d, InitIn{Name: "T", Template: tc.template})
		require.NoError(t, err, tc.template)
		_, err = GenEnable().Run(ctx, d, GenToggleIn{Target: "tla"})
		require.NoError(t, err)
		res, err := GenCheck().Run(ctx, d, GenCheckIn{Report: true, Workers: 2})
		require.NoError(t, err, tc.template)
		assert.Equal(t, tc.passed, res.Data.Passed, tc.template)
		assert.Equal(t, tc.checks, res.Data.Totals.Checks, tc.template)
		if tc.code != "" {
			assert.Contains(t, contracttest.CodesOf(res.Problems), tc.code, tc.template)
		}
		if tc.template == "event-sourced" {
			assert.Equal(t, 1, res.Data.Totals.Violated)
			for _, p := range res.Problems {
				if p.Code == CodeTLAViolated {
					assert.Contains(t, p.Message, "AlwaysTerminates of Accounts_Account_lifecycle")
					assert.Equal(t, "domainforge gen set tla liveness false", p.Hint)
				}
			}
		}
	}
}

// A gen/tla written and current is not stale; a module or .cfg there the
// target would not write (a hand copy) makes it stale, named.
func TestGenCheck_StaleOrphan(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir, d := tlaDeps(t)
	_, err := GenTla().Run(ctx, d, GenTargetIn{})
	require.NoError(t, err)
	res, err := GenCheck().Run(ctx, d, GenCheckIn{Modules: []string{"Payments_Payment_lifecycle"}})
	require.NoError(t, err)
	assert.False(t, res.Data.Stale)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "gen", "tla", "Ghost.tla"), []byte("---- MODULE Ghost ----\n====\n"), 0o600))
	res, err = GenCheck().Run(ctx, d, GenCheckIn{Modules: []string{"Payments_Payment_lifecycle"}})
	require.NoError(t, err)
	assert.True(t, res.Data.Stale)
	for _, p := range res.Problems {
		if p.Code == CodeTLAStale {
			assert.Contains(t, p.Message, "Ghost.tla")
		}
	}
	assert.Contains(t, contracttest.CodesOf(res.Problems), CodeTLAStale)
}

// Grouped runs equal runs alone on the hostile fixture too, when an
// invariant of a group cannot be evaluated (a division by zero put into a
// module's TypeOK: the group's run fails and each of the rest runs alone)
// and when a state cap is hit mid-group.
func TestGenCheck_GroupedRunsEqualRunsAloneOnFailures(t *testing.T) {
	t.Parallel()
	d := fixtureDeps(t, "hostile", map[string]string{"decimal_scale": "1"})
	opts, _, err := checkOptions(d, GenCheckIn{Workers: 2})
	require.NoError(t, err)
	broken := ""
	// The first module by name with a TypeOK, so every run breaks the
	// same one (a map's order would pick a different module each run).
	mutate := func(data map[string][]byte) {
		for _, name := range slices.Sorted(maps.Keys(data)) {
			b := data[name]
			if (broken == "" || name == broken) && strings.HasSuffix(name, ".tla") && strings.Contains(string(b), "\nTypeOK ==") {
				broken = name
				data[name] = []byte(strings.Replace(string(b), "\nTypeOK ==", "\nTypeOK == (1 \\div 0 = 0) /\\", 1))
				return
			}
		}
	}
	grouped := runModules(t, d, opts, false, mutate)
	alone := runModules(t, d, opts, true, mutate)
	require.NotEmpty(t, broken)
	assert.Equal(t, alone, grouped, "an erroring invariant in %s", broken)
	var errsIn []string
	typeOK := false
	for _, m := range grouped {
		for _, c := range m.Checks {
			if c.Verdict == "error" {
				errsIn = append(errsIn, m.Module)
				typeOK = typeOK || c.Name == "TypeOK"
			}
		}
	}
	require.NotEmpty(t, errsIn)
	assert.True(t, typeOK, "the broken TypeOK errs")
	for _, mod := range errsIn {
		assert.Equal(t, strings.TrimSuffix(broken, ".tla"), mod, "errors sit in the broken module only")
	}

	opts.MaxStates = 40
	grouped = runModules(t, d, opts, false, nil)
	alone = runModules(t, d, opts, true, nil)
	assert.Equal(t, alone, grouped, "a cap hit mid-group")
	capped := 0
	for _, m := range grouped {
		for _, c := range m.Checks {
			if c.Problem == "tla.too_large" {
				capped++
			}
		}
	}
	assert.Positive(t, capped)
}

// A derived Satisfiable_All is reached exactly when every check it is of
// is (their traces joined), holds when one holds, and otherwise takes the
// first other verdict, with no trace.
func TestGenCheck_DerivedSatisfiableAll(t *testing.T) {
	t.Parallel()
	step := func(v string) GenCheckStep {
		return GenCheckStep{Index: 1, Changed: []GenCheckVar{{Name: "part", Value: v}}}
	}
	a := GenCheckRun{Name: "A", Verdict: "violated", States: 1, Trace: []GenCheckStep{step(`"Part_A"`)}, Config: "M.witness.cfg"}
	b := GenCheckRun{Name: "B", Verdict: "violated", States: 2, Trace: []GenCheckStep{step(`"Part_B"`)}, Config: "M.witness.cfg"}
	dv := gen.TLADerived{Name: "Satisfiable_All", Of: []string{"A", "B"}}
	r := derive(dv, []GenCheckRun{a, b})
	assert.Equal(t, "violated", r.Verdict)
	assert.True(t, r.Derived && r.Passed)
	assert.Equal(t, []int{1, 2}, []int{r.Trace[0].Index, r.Trace[1].Index})
	assert.Equal(t, 2, r.Depth)
	assert.Equal(t, int64(3), r.States)

	held := b
	held.Verdict, held.States, held.Trace = "holds", 7, []GenCheckStep{}
	r = derive(dv, []GenCheckRun{a, held})
	assert.Equal(t, GenCheckRun{Name: "Satisfiable_All", Kind: "invariant", Config: "M.witness.cfg", Expect: "violated", Verdict: "holds",
		Passed: true, States: 7, Message: "B holds", Trace: []GenCheckStep{}, Loop: -1, Derived: true, Of: []string{"A", "B"}}, r)

	failed := b
	failed.Verdict, failed.Problem, failed.Message = "error", "tla.too_large", "past the cap"
	r = derive(dv, []GenCheckRun{a, failed})
	assert.Equal(t, "error", r.Verdict)
	assert.Equal(t, "tla.too_large", r.Problem)
	assert.False(t, r.Passed)
	assert.Empty(t, r.Trace)

	r = derive(dv, []GenCheckRun{failed, held})
	assert.Equal(t, GenCheckRun{Name: "Satisfiable_All", Kind: "invariant", Config: "M.witness.cfg", Expect: "violated", Verdict: "holds",
		Passed: true, States: 7, Message: "B holds", Trace: []GenCheckStep{}, Loop: -1, Derived: true, Of: []string{"A", "B"}}, r,
		"a part that cannot hold decides it, whatever the others: no stale problem")
}

// A derived row without a verdict is its checks' error: not counted again
// in the totals' errors, nor in tla.unchecked's count.
func TestGenCheck_DerivedErrorIsNotCountedTwice(t *testing.T) {
	t.Parallel()
	ck := &checker{}
	failed := GenCheckRun{Name: "A", Verdict: "unchecked", Message: "the time budget"}
	ck.tally(failed)
	gm := GenCheckModule{Checks: []GenCheckRun{failed}}
	ck.addDerived(&gm, []gen.TLADerived{{Name: "Satisfiable_All", Of: []string{"A"}}})
	require.Len(t, gm.Checks, 2)
	assert.Equal(t, "unchecked", gm.Checks[1].Verdict)
	assert.Equal(t, GenCheckTotals{Checks: 1, Errors: 1}, ck.totals)
	p, ok := uncheckedSummary([]GenCheckModule{gm}, 30)
	require.True(t, ok)
	assert.Contains(t, p.Message, "1 check")
}

// A group verdict left unchecked (the over-cap fallback) is counted in
// the totals as unchecked, so the summary says so beside its passes.
func TestGenCheck_GroupUncheckedIsCounted(t *testing.T) {
	t.Parallel()
	ck := &checker{}
	held := GenCheckRun{Name: "Satisfiable_R001", Expect: "violated", Verdict: "violated", Passed: true}
	ck.tally(held)
	gm := GenCheckModule{Checks: []GenCheckRun{held}}
	ck.addDerived(&gm, []gen.TLADerived{{Name: "Satisfiable_Group_R001", Unchecked: "past the record cap"},
		{Name: "Satisfiable_All", Unchecked: "past the record cap"}})
	assert.Equal(t, GenCheckTotals{Checks: 3, Reached: 1, Unchecked: 2}, ck.totals)
}

// A too_large check of a rules module names the rules whose top-level &&
// conjuncts would be more parts as separate rules (issue #128), through
// textsafe.Echo and capped; no rule to split, no advice.
func TestGenCheck_SplitAdvice(t *testing.T) {
	t.Parallel()
	assert.Empty(t, splitAdvice(nil))
	one := splitAdvice([]gen.TLASplit{{Rule: "R-1", Conjuncts: 3}})
	assert.Contains(t, one, `"R-1" (3 conjuncts)`)
	assert.NotContains(t, one, "more")

	var many []gen.TLASplit
	for i := range maxSplitNamed + 7 {
		many = append(many, gen.TLASplit{Rule: fmt.Sprintf("R-%d", i), Conjuncts: 2})
	}
	msg := splitAdvice(many)
	assert.Equal(t, maxSplitNamed, strings.Count(msg, "conjuncts)"))
	assert.Contains(t, msg, " and 7 more")

	// The bytes are capped too: long names stop the list early, and the
	// whole stays well under the playground's 600-character cut with the
	// checker's own message (about 250 bytes at the longest).
	var long []gen.TLASplit
	for i := range 4 {
		long = append(long, gen.TLASplit{Rule: strings.Repeat("\x1b", 40) + strconv.Itoa(i), Conjuncts: 99})
	}
	capped := splitAdvice(long)
	assert.LessOrEqual(t, len(capped), len(splitPrefix)+maxSplitBytes)
	assert.Contains(t, capped, " more", "what did not fit is counted")
	assert.True(t, strings.HasSuffix(capped, " more"))

	hostile := splitAdvice([]gen.TLASplit{{Rule: "R\n\x1b[31m\"x" + strings.Repeat("é", 200), Conjuncts: 2}})
	assert.NotContains(t, hostile, "\n")
	assert.NotContains(t, hostile, "\x1b")
	assert.Less(t, len(hostile), 400)
}

// Through gen check: the issue's rule is named on every too_large row of
// its module (the playground's Check tab shows a row's message), the
// hint stays the command line, and a bridged rule is not named.
func TestGenCheck_SplitAdviceEndToEnd(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	run := func(rules string) GenCheckOut {
		dir := t.TempDir()
		d := storeDeps(t, dir)
		_, err := Init().Run(ctx, d, InitIn{Name: "Fx"})
		require.NoError(t, err)
		doc := "contexts:\n  - name: C\n    objects:\n      - name: T\n        kind: aggregate\n        fields:\n"
		for _, f := range []string{"a", "b", "c", "d", "e", "f"} {
			doc += "          - {name: " + f + ", type: integer, required: true}\n"
		}
		_, err = Apply().Run(ctx, d, ApplyIn{Document: doc + "        rules:\n" + rules})
		require.NoError(t, err)
		_, err = GenEnable().Run(ctx, d, GenToggleIn{Target: "tla"})
		require.NoError(t, err)
		res, err := GenCheck().Run(ctx, d, GenCheckIn{Modules: []string{"C_T_rules"}, MaxStates: 1000, Report: true})
		require.NoError(t, err)
		for _, p := range res.Problems {
			if p.Code == CodeTLACheckFail {
				assert.Equal(t, "domainforge gen check --module C_T_rules --max-states N --max-memory-mb N --timeout S", p.Hint)
			}
		}
		return res.Data
	}
	issue := `          - {id: R-001, expression: "a == b + 1 && c == d * 2 && e == f - 1"}` + "\n"
	got := run(issue)
	n := 0
	for _, c := range got.Modules[0].Checks {
		if c.Problem == "tla.too_large" {
			n++
			assert.Contains(t, c.Message, `"R-001" (3 conjuncts)`)
		}
	}
	assert.Positive(t, n)

	bridged := run(issue + `          - {id: R-002, expression: "a == c && c == e"}` + "\n")
	for _, c := range bridged.Modules[0].Checks {
		assert.NotContains(t, c.Message, "conjuncts")
	}
}

// The advice goes to a check that stopped on the size of its state space
// (spaceCap), not to one that hit a cap on nesting, depth, tokens,
// definitions or actions, nor to a timeout, an unchecked check or a
// verdict; so tla.unchecked's summary never quotes it.
func TestGenCheck_SplitAdviceOnlyForSpace(t *testing.T) {
	t.Parallel()
	splits := []gen.TLASplit{{Rule: "R-001", Conjuncts: 3}}
	runs := []GenCheckRun{
		{Name: "states", Verdict: "error", Problem: "tla.too_large", Message: "m", spaceCap: true},
		{Name: "nesting", Verdict: "error", Problem: "tla.too_large", Message: "m"},
		{Name: "timeout", Verdict: "unchecked", Problem: CodeTLAUnchecked, Message: "m", spaceCap: false},
		{Name: "not reached", Verdict: "unchecked", Problem: CodeTLAUnchecked, Message: "m"},
		{Name: "holds", Verdict: "holds", Message: "m"},
	}
	adviseSplits(runs, splits)
	got := map[string]bool{}
	for _, r := range runs {
		got[r.Name] = strings.Contains(r.Message, "R-001")
	}
	pr, ok := uncheckedSummary([]GenCheckModule{{Checks: runs}}, 30)
	require.True(t, ok)
	assert.NotContains(t, pr.Message, "R-001")
	assert.Equal(t, map[string]bool{"states": true, "nesting": false, "timeout": false, "not reached": false, "holds": false}, got)
}
