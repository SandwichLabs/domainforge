package core

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"path"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/gen"
	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/textsafe"
	"github.com/SandwichLabs/domainforge/internal/tlacheck"
)

// gen check (docs/tla-checking.md, Checking the TLA+): the tla target's
// modules, as the model generates them now (in memory, as gen trace
// does), each check of each .cfg run alone through internal/tlacheck, the
// Go model checker. A gate (docs/contract.md, Checks) unless report.

// Problem codes of gen check.
const (
	CodeTLAViolated  = "tla.violated"       // a check that should hold is violated (exit 1)
	CodeTLAUnreached = "tla.unreached"      // warning: a witness holds: its state (step, end, rule) is never reached within the bounds
	CodeTLAUnchecked = "tla.unchecked"      // a module or check that was not checked: the generator refused it, or the time budget ran out (exit 1)
	CodeTLAStale     = "tla.stale"          // warning: gen/tla on disk is not what the model generates now; what it generates was checked
	CodeTLANothing   = "tla.nothing"        // info: the model has no machine, flow or rule to check
	CodeTLADisabled  = "tla.disabled"       // the tla target is not enabled (exit 2; hint gen enable tla)
	CodeTLAClamped   = "tla.clamped"        // info: an option was over the platform's cap, so the cap was used
	CodeTLANoModule  = "tla.unknown_module" // --module names no module the target generates (exit 3)
	CodeTLACheckFail = "tla.check_fail"     // a check that could not be completed: the checker's own code is in the message (exit 1)
	// CodeTLAGroupUnchecked is a warning: a group of rules past the record
	// cap was checked rule by rule, so its verdict (and every rule at
	// once's) is unchecked, never a silent pass.
	CodeTLAGroupUnchecked = "tla.group_unchecked"
)

// CheckCaps are the most a gen check may take per check, whatever its
// options ask (Deps.CheckCaps): the playground sets a browser's. Zero
// fields are DefaultCheckCaps'.
type CheckCaps struct {
	MaxStates   int64
	MaxMemoryMB int64
	TimeoutSecs int // the whole run's time
	Workers     int
	// MaxSetSize and MaxEvalDepth cap one set's (or function's) elements
	// and the evaluation's nesting (zero: tlacheck's defaults, 10M and
	// 100,000); not options, the platform's only.
	MaxSetSize   int64
	MaxEvalDepth int
	// Yield, when set, is called every so often during a check (the
	// playground's yields to the worker's event loop, so a cancel lands).
	Yield func()
}

// DefaultCheckCaps are the native caps; the defaults gen check uses are
// DefaultCheckOptions.
func DefaultCheckCaps() CheckCaps {
	return CheckCaps{MaxStates: 50_000_000, MaxMemoryMB: 8 << 10, TimeoutSecs: 3600, Workers: max(1, runtime.NumCPU())}
}

// DefaultCheckOptions are gen check's defaults when an option is left out
// (each then clamped to the caps).
func DefaultCheckOptions() CheckCaps {
	return CheckCaps{MaxStates: 5_000_000, MaxMemoryMB: 2 << 10, TimeoutSecs: 300, Workers: max(1, runtime.NumCPU())}
}

// GenCheckIn is the input to gen check.
type GenCheckIn struct {
	Modules     []string `json:"modules,omitempty" flag:"module" split:"," jsonschema:"only these modules, by name as gen/tla names them (default every one)"`
	Report      bool     `json:"report,omitempty" flag:"report" jsonschema:"report every result as data at exit 0 (passed says the verdict) instead of a gate that fails on a violation"`
	MaxStates   int      `json:"max_states,omitempty" flag:"max-states" jsonschema:"the cap on one check's distinct states (default 5000000)"`
	MaxMemoryMB int      `json:"max_memory_mb,omitempty" flag:"max-memory-mb" jsonschema:"the cap on one check's stored states, in MiB as counted (default 2048)"`
	Timeout     int      `json:"timeout,omitempty" flag:"timeout" jsonschema:"the cap on the whole run's time, in seconds (default 300)"`
	Workers     int      `json:"workers,omitempty" flag:"workers" jsonschema:"the goroutines each check's search uses (default every CPU); results do not depend on it"`
}

// GenCheckOut is gen check's result.
type GenCheckOut struct {
	Passed  bool             `json:"passed" jsonschema:"no check that should hold is violated, every check ran to its end, and nothing was left unchecked"`
	Stale   bool             `json:"stale" jsonschema:"gen/tla on disk is not what the model generates now; what it generates was checked"`
	Modules []GenCheckModule `json:"modules" jsonschema:"each module checked, in generation order"`
	Totals  GenCheckTotals   `json:"totals"`
	Limits  GenCheckLimits   `json:"limits" jsonschema:"the caps each check ran under"`
}

// GenCheckTotals counts the checks by outcome.
type GenCheckTotals struct {
	Checks    int `json:"checks" jsonschema:"checks run or left unchecked"`
	Holds     int `json:"holds" jsonschema:"checks that should hold and hold"`
	Violated  int `json:"violated" jsonschema:"checks that should hold and are violated: the gate's failures"`
	Reached   int `json:"reached" jsonschema:"witnesses violated, as they should be: the state is reachable"`
	Unreached int `json:"unreached" jsonschema:"witnesses that hold: the state is never reached within the bounds"`
	Errors    int `json:"errors" jsonschema:"checks the checker could not finish (a cap, an evaluation error) or that were not run"`
	Unchecked int `json:"unchecked" jsonschema:"derived verdicts left unchecked (a group of rules past the record cap, checked rule by rule): not a pass"`
}

// GenCheckLimits are the caps a run used.
type GenCheckLimits struct {
	MaxStates   int64 `json:"max_states"`
	MaxMemoryMB int64 `json:"max_memory_mb"`
	Timeout     int   `json:"timeout" jsonschema:"the whole run's, in seconds"`
	Workers     int   `json:"workers"`
}

// GenCheckModule is one module and its checks.
type GenCheckModule struct {
	Module   string        `json:"module" jsonschema:"the module's name"`
	File     string        `json:"file" jsonschema:"its path under gen/tla"`
	Source   string        `json:"source" jsonschema:"the element it models, as the edit commands name it"`
	URI      string        `json:"uri" jsonschema:"that element's meta URI"`
	Trust    string        `json:"trust" jsonschema:"trustworthy, or optimistic: the module has unknowns or inexact effects, or its effects leave the bounds (InBounds violated or not checked)"`
	Unknowns int           `json:"unknowns" jsonschema:"unknown booleans standing for what is not translated"`
	Inexact  int           `json:"inexact" jsonschema:"effects not exactly TLA+, taking any value of their field's domain"`
	Bounded  bool          `json:"bounded" jsonschema:"effects may leave the bounds: checks are trustworthy only if InBounds holds"`
	Notes    []string      `json:"notes" jsonschema:"what the module's header says of its results"`
	Checks   []GenCheckRun `json:"checks"`
}

// GenCheckRun is one check's result.
type GenCheckRun struct {
	Name      string         `json:"name"`
	Kind      string         `json:"kind" jsonschema:"invariant or property"`
	Config    string         `json:"config" jsonschema:"the .cfg that names it"`
	Expect    string         `json:"expect" jsonschema:"holds, or violated for a witness (its violation is the trace reaching the state)"`
	Verdict   string         `json:"verdict" jsonschema:"holds, violated, error (the checker could not finish) or unchecked (the time budget ran out first)"`
	Passed    bool           `json:"passed" jsonschema:"the verdict is not a failure: a should-hold check holds, a witness either way"`
	Trust     string         `json:"trust" jsonschema:"trustworthy or optimistic (the module's trust, for this check)"`
	Source    string         `json:"source" jsonschema:"the element it checks"`
	URI       string         `json:"uri"`
	States    int64          `json:"states" jsonschema:"distinct states found: the whole state space when it holds"`
	Depth     int            `json:"depth" jsonschema:"a violated invariant's trace's length in states (the shortest); 0 otherwise"`
	Generated int64          `json:"generated" jsonschema:"successor states computed"`
	Problem   string         `json:"problem,omitempty" jsonschema:"the checker's problem code when the verdict is error"`
	Message   string         `json:"message,omitempty"`
	Trace     []GenCheckStep `json:"trace" jsonschema:"a violation's behaviour, step by step: empty when it holds"`
	Loop      int            `json:"loop" jsonschema:"for a violated property, the step its cycle goes back to (-1 for none)"`
	Stutter   bool           `json:"stutter" jsonschema:"for a violated property, the last state stutters forever"`
	Truncated bool           `json:"truncated" jsonschema:"the trace is cut: past MaxTraceSteps states only the first and last are kept (index says which), and a value past MaxTraceValue bytes ends in ..."`
	Derived   bool           `json:"derived,omitempty" jsonschema:"not run: its verdict is derived from the checks of (a rules module's Satisfiable_All over parts with disjoint fields: reached exactly when each of them is)"`
	Of        []string       `json:"of,omitempty" jsonschema:"the checks a derived check is derived from"`
	// spaceCap: the check stopped on the size of the state space (its
	// states, their memory or one set) or on the run's time inside it, so
	// a smaller module might finish (adviseSplits); not in the result.
	spaceCap bool
}

// The caps on a trace in a result (the envelope, the CLI's text, the
// playground): at most MaxTraceSteps states (the first and last halves of
// a longer one) and MaxTraceValue bytes of a value.
const (
	MaxTraceSteps = 200
	MaxTraceValue = 1 << 10
)

// GenCheckStep is a state of a trace: the action that reached it (empty
// for the initial state) and the variables it changed (all of them in the
// initial state).
type GenCheckStep struct {
	Index   int           `json:"index" jsonschema:"the state's number in the whole trace, from 1"`
	Action  string        `json:"action"`
	Line    int           `json:"line" jsonschema:"the action's line in the module; 0 for the initial state"`
	Changed []GenCheckVar `json:"changed"`
}

// GenCheckVar is a variable's value, as TLA+.
type GenCheckVar struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// GenCheck model-checks the tla target's output.
func GenCheck() Op[GenCheckIn, GenCheckOut] {
	return Op[GenCheckIn, GenCheckOut]{
		Meta: Meta{Name: "gen.check", Path: []string{"gen", "check"}, ReadOnly: true,
			Summary: "Model-check the tla target's modules with the built-in checker: each check's verdict, states and trace; a gate unless {{report}}"},
		Run: runGenCheck,
	}
}

// checkOptions resolves the input against the defaults and the caps.
func checkOptions(d Deps, in GenCheckIn) (CheckCaps, []contract.Problem, error) {
	caps := DefaultCheckCaps()
	if d.CheckCaps != nil {
		c := *d.CheckCaps
		caps = CheckCaps{MaxStates: pick64(c.MaxStates, caps.MaxStates), MaxMemoryMB: pick64(c.MaxMemoryMB, caps.MaxMemoryMB),
			TimeoutSecs: pickInt(c.TimeoutSecs, caps.TimeoutSecs), Workers: pickInt(c.Workers, caps.Workers), Yield: c.Yield,
			MaxSetSize: c.MaxSetSize, MaxEvalDepth: c.MaxEvalDepth}
	}
	def := DefaultCheckOptions()
	if in.MaxStates < 0 || in.MaxMemoryMB < 0 || in.Timeout < 0 || in.Workers < 0 {
		return CheckCaps{}, nil, usage(model.CodeBadValue, "a cap is a positive number (0 or left out: the default)", "domainforge gen check --help")
	}
	got := CheckCaps{MaxStates: pick64(int64(in.MaxStates), def.MaxStates), MaxMemoryMB: pick64(int64(in.MaxMemoryMB), def.MaxMemoryMB),
		TimeoutSecs: pickInt(in.Timeout, def.TimeoutSecs), Workers: pickInt(in.Workers, def.Workers)}
	var probs []contract.Problem
	clamp := func(name string, v *int64, limit int64, given bool) {
		if *v > limit {
			if given {
				probs = append(probs, contract.Problem{Code: CodeTLAClamped, Severity: contract.SeverityInfo,
					Message: fmt.Sprintf("%s %d is over this platform's cap of %d, so the cap was used", name, *v, limit)})
			}
			*v = limit
		}
	}
	timeout, workers := int64(got.TimeoutSecs), int64(got.Workers)
	clamp("max_states", &got.MaxStates, caps.MaxStates, in.MaxStates > 0)
	clamp("max_memory_mb", &got.MaxMemoryMB, caps.MaxMemoryMB, in.MaxMemoryMB > 0)
	clamp("timeout", &timeout, int64(caps.TimeoutSecs), in.Timeout > 0)
	clamp("workers", &workers, int64(caps.Workers), in.Workers > 0)
	got.TimeoutSecs, got.Workers, got.Yield = int(timeout), int(workers), caps.Yield
	got.MaxSetSize, got.MaxEvalDepth = caps.MaxSetSize, caps.MaxEvalDepth
	return got, probs, nil
}

func pick64(v, def int64) int64 {
	if v > 0 {
		return v
	}
	return def
}

func pickInt(v, def int) int {
	if v > 0 {
		return v
	}
	return def
}

func runGenCheck(ctx context.Context, d Deps, in GenCheckIn) (Result[GenCheckOut], error) {
	opts, probs, err := checkOptions(d, in)
	if err != nil {
		return Result[GenCheckOut]{}, err
	}
	p, files, err := loadProject(d)
	if err != nil {
		return Result[GenCheckOut]{}, err
	}
	cfgs, err := genResolveTLA(p)
	if err != nil {
		return Result[GenCheckOut]{}, err
	}
	if blocked := modelBlocked(ctx, d, p); blocked != nil {
		return Result[GenCheckOut]{}, contract.Problems(contract.ExitInvalid, []contract.Problem{*blocked})
	}
	out, err := d.generate(p, cfgs)
	if err != nil {
		return Result[GenCheckOut]{}, err
	}
	res := GenCheckOut{Modules: []GenCheckModule{},
		Limits: GenCheckLimits{MaxStates: opts.MaxStates, MaxMemoryMB: opts.MaxMemoryMB, Timeout: opts.TimeoutSecs, Workers: opts.Workers}}
	data, orphans, stale := staleFiles(files, cfgs[0].Output, out)
	res.Stale = stale
	if res.Stale {
		msg := cfgs[0].Output + " is not what the model generates now: what it generates was checked"
		if len(orphans) > 0 {
			msg += fmt.Sprintf("; the target does not write %s there", strings.Join(orphans, ", "))
		}
		probs = append(probs, contract.Problem{Code: CodeTLAStale, Severity: contract.SeverityWarning, Location: cfgs[0].Output,
			Message: msg, Hint: "domainforge gen tla"})
	}
	mods := checkedModules(out)
	refused := out.TLARefused
	if err := selectModules(&mods, &refused, in.Modules); err != nil {
		return Result[GenCheckOut]{}, err
	}
	var findings []contract.Problem
	// The generator's refusals (those asked about): a module not written
	// is a module not checked.
	for _, f := range refused {
		p := contract.Problem{Code: CodeTLAUnchecked, Severity: contract.SeverityError,
			Message: "the module " + f.Module + " is not checked: " + f.Message + " (" + f.Code + ")"}
		if f.Source != nil {
			p.Location, p.URI = f.Source.File, f.Source.URI
		}
		findings = append(findings, p)
	}
	if len(mods) == 0 && len(findings) == 0 {
		probs = append(probs, contract.Problem{Code: CodeTLANothing, Severity: contract.SeverityInfo,
			Message: "the model has no machine, flow or rule, so the tla target generates nothing to check"})
	}
	now := time.Now
	if d.checkClock != nil {
		now = d.checkClock
	}
	ck := &checker{ctx: ctx, data: data, opts: opts, now: now, testClock: d.checkClock != nil, deadline: now().Add(time.Duration(opts.TimeoutSecs) * time.Second)}
	for _, m := range mods {
		gm := ck.module(m)
		res.Modules = append(res.Modules, gm)
		findings = append(findings, ck.findings(gm)...)
	}
	if err := ctx.Err(); err != nil {
		// A canceled command is run.cancelled (exit 4), as any other
		// (docs/contract.md, Playground worker protocol): no result for what it
		// did not finish.
		return Result[GenCheckOut]{}, err
	}
	res.Totals = ck.totals
	if f, ok := uncheckedSummary(res.Modules, ck.opts.TimeoutSecs); ok {
		findings = append(findings, f)
	}
	// The gate fails on every error finding: a violation, a check not
	// finished or not run, a module the generator refused.
	gate := slices.DeleteFunc(slices.Clone(findings), func(f contract.Problem) bool { return f.Severity != contract.SeverityError })
	res.Passed = len(gate) == 0
	warnings := slices.DeleteFunc(slices.Clone(findings), func(f contract.Problem) bool { return f.Severity == contract.SeverityError })
	if !res.Passed && !in.Report {
		return Result[GenCheckOut]{}, checkFailed(res, gate, append(probs, warnings...))
	}
	return Result[GenCheckOut]{Data: res, Problems: append(probs, findings...), Next: []string{}}, nil
}

// staleFiles are the generated files by base name, the .tla and .cfg
// files in dir the target would not write, and whether dir is not what the
// model generates now (a file differs or is missing, or such an orphan).
func staleFiles(files Files, dir string, out *gen.Output) (data map[string][]byte, orphans []string, stale bool) {
	data = map[string][]byte{}
	for _, f := range out.Files {
		data[path.Base(f.Path)] = f.Data
		if cur, err := files.ReadFile(f.Path); err != nil || !bytes.Equal(cur, f.Data) {
			stale = true
		}
	}
	if entries, err := fs.ReadDir(files, dir); err == nil {
		for _, e := range entries {
			n := e.Name()
			if !e.IsDir() && (strings.HasSuffix(n, ".tla") || strings.HasSuffix(n, ".cfg")) && data[n] == nil {
				orphans = append(orphans, n)
			}
		}
	}
	return data, orphans, stale || len(orphans) > 0
}

// genResolveTLA is the tla target's configuration, alone: an error when
// it is not enabled.
func genResolveTLA(p *model.Project) ([]*gen.Config, error) {
	cfgs, err := gen.Resolve(p, nil)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(cfgs, func(c *gen.Config) bool { return c.Target.Name == gen.TargetTLA })
	if i < 0 || !cfgs[i].Enabled {
		return nil, usage(CodeTLADisabled, "the tla target is not enabled, so there is no TLA+ to check", "domainforge gen enable tla")
	}
	return cfgs[i : i+1], nil
}

// modelBlocked is gen.blocked when the model has errors: what it
// generates then is not the model's.
func modelBlocked(ctx context.Context, d Deps, p *model.Project) *contract.Problem {
	valid := genGate(validateProject(ctx, d, p))
	n, _, _ := countSeverities(valid)
	if n == 0 {
		return nil
	}
	first := valid[slices.IndexFunc(valid, func(p contract.Problem) bool { return p.Severity == contract.SeverityError })]
	return &contract.Problem{Code: CodeGenBlocked, Severity: contract.SeverityError, Location: first.Location, URI: first.URI,
		Message: fmt.Sprintf("the model has %d %s, so its TLA+ is not checked; the first: %s", n, textsafe.Plural(n, "error", "errors"), first.Message),
		Hint:    "domainforge validate"}
}

// checkedModule is a generated module to check: its .tla and what the
// generator says of it.
type checkedModule struct {
	file *gen.File
	info *gen.TLAModule
}

func checkedModules(out *gen.Output) []checkedModule {
	var mods []checkedModule
	for _, f := range out.Files {
		if f.TLA != nil && strings.HasSuffix(f.Path, ".tla") {
			mods = append(mods, checkedModule{file: f, info: f.TLA})
		}
	}
	return mods
}

// selectModules keeps the modules named (all when none is), and the
// refused ones named: a name that is neither is tla.unknown_module.
func selectModules(mods *[]checkedModule, refused *[]gen.TLARefusal, names []string) error {
	var want []string
	for _, n := range names {
		if n = strings.TrimSuffix(strings.TrimSpace(n), ".tla"); n != "" && !slices.Contains(want, n) {
			want = append(want, n)
		}
	}
	if len(want) == 0 {
		return nil
	}
	var have []string
	for _, m := range *mods {
		have = append(have, m.info.Module)
	}
	for _, r := range *refused {
		have = append(have, r.Module)
	}
	for _, n := range want {
		if !slices.Contains(have, n) {
			return contract.Fail(contract.ExitNotFound, CodeTLANoModule,
				fmt.Sprintf("the tla target generates no module %q; it generates: %s", n, strings.Join(have, ", ")), "domainforge gen check")
		}
	}
	*mods = slices.DeleteFunc(*mods, func(m checkedModule) bool { return !slices.Contains(want, m.info.Module) })
	*refused = slices.DeleteFunc(slices.Clone(*refused), func(r gen.TLARefusal) bool { return !slices.Contains(want, r.Module) })
	return nil
}

// checker runs the checks of a gen check.
type checker struct {
	ctx       context.Context
	data      map[string][]byte // the generated files by base name
	opts      CheckCaps
	now       func() time.Time
	deadline  time.Time
	totals    GenCheckTotals
	alone     bool // every check in a run of its own (tests)
	testClock bool // now is a test's clock: the checker reads it too
}

func (ck *checker) read(name string) ([]byte, error) {
	if b, ok := ck.data[name+".tla"]; ok {
		return b, nil
	}
	return nil, fmt.Errorf("no module %s: %w", name, fs.ErrNotExist)
}

func (ck *checker) limits() tlacheck.Limits {
	lim := tlacheck.DefaultLimits()
	lim.MaxStates = ck.opts.MaxStates
	lim.MaxMemory = ck.opts.MaxMemoryMB << 20
	if ck.opts.MaxSetSize > 0 {
		lim.MaxSetSize = ck.opts.MaxSetSize
	}
	if ck.opts.MaxEvalDepth > 0 {
		lim.MaxEvalDepth = ck.opts.MaxEvalDepth
	}
	lim.MaxTime = max(time.Millisecond, ck.deadline.Sub(ck.now()))
	return lim
}

// module runs every check of one module, each alone (a run stops at its
// first violation: checked together, one would hide another).
func (ck *checker) module(m checkedModule) GenCheckModule {
	info := m.info
	gm := GenCheckModule{Module: info.Module, File: m.file.Path, Unknowns: info.Unknowns, Inexact: info.Inexact,
		Bounded: info.Bounded, Notes: slices.Clone(info.Notes), Checks: []GenCheckRun{}}
	if gm.Notes == nil {
		gm.Notes = []string{}
	}
	if info.Source != nil {
		gm.Source, gm.URI = info.Source.Label, info.Source.URI
	}
	for _, c := range info.Checks {
		run := GenCheckRun{Name: c.Name, Kind: c.Kind, Config: c.Config, Expect: "holds", Trace: []GenCheckStep{}, Loop: -1}
		if c.Witness {
			run.Expect = "violated"
		}
		if c.Source != nil {
			run.Source, run.URI = c.Source.Label, c.Source.URI
		}
		gm.Checks = append(gm.Checks, run)
	}
	sp, loadErr := tlacheck.Load(info.Module, ck.read, tlacheck.Limits{})
	if loadErr != nil {
		for i := range gm.Checks {
			ck.fail(&gm.Checks[i], loadErr)
		}
	} else {
		cfgs := map[string]*tlacheck.Config{}
		for _, idxs := range checkGroups(info.Checks, ck.alone) {
			ck.group(gm.Checks, idxs, sp, cfgs, info.Checks)
		}
	}
	inBounds := !info.Bounded
	for i := range gm.Checks {
		r := &gm.Checks[i]
		r.Passed = (r.Verdict == "holds" || r.Verdict == "violated") && (r.Expect == "violated" || r.Verdict == "holds")
		ck.tally(*r)
		if r.Name == "InBounds" && r.Expect == "holds" {
			inBounds = r.Verdict == "holds"
		}
	}
	adviseSplits(gm.Checks, info.Splits)
	ck.addDerived(&gm, info.Derived)
	gm.Trust = "trustworthy"
	if info.Unknowns > 0 || info.Inexact > 0 || !inBounds {
		gm.Trust = "optimistic"
	}
	for i := range gm.Checks {
		c := &gm.Checks[i]
		c.Trust = gm.Trust
		switch {
		case c.Verdict != "holds" && c.Verdict != "violated":
			c.Trust = "unknown" // no verdict to trust
		case c.Name == "InBounds" && c.Expect == "holds" && info.Unknowns == 0 && info.Inexact == 0:
			c.Trust = "trustworthy" // InBounds itself does not rest on InBounds
		}
	}
	return gm
}

// The advice's caps: the rules named, the bytes of their names and counts
// (with "and N more"), so it and the checker's message stay under the
// playground's 600-character cut of a check's message.
const (
	maxSplitNamed = 5
	maxSplitBytes = 200
	splitPrefix   = "; split a rule whose && conjuncts read separate fields into a rule per conjunct: "
)

// splitAdvice is what a too_large or timed out message of a rules module
// adds: the rules whose top-level && conjuncts, as separate rules, would
// cut their part of the state space (internal/gen's splitAdvice), named
// through textsafe.Echo within the caps ("" for none). A check's row does
// not say which part hit the cap (the states are the module's, summed),
// so every such rule is named.
func splitAdvice(splits []gen.TLASplit) string {
	if len(splits) == 0 {
		return ""
	}
	var list string
	named := 0
	for _, s := range splits {
		entry := fmt.Sprintf("%s (%d conjuncts)", textsafe.Echo(s.Rule, 24), s.Conjuncts)
		if named >= maxSplitNamed || len(list)+len(entry)+2 > maxSplitBytes-len(", and 99999 more") {
			break
		}
		if named > 0 {
			list += ", "
		}
		list += entry
		named++
	}
	if more := len(splits) - named; more > 0 {
		if named > 0 {
			list += ", "
		}
		list += fmt.Sprintf("and %d more", more)
	}
	return splitPrefix + list
}

// adviseSplits adds the advice to each check of a rules module that
// stopped on the size of its state space or its time (spaceCap): not to a
// cap on nesting, depth, tokens, definitions or actions, which no split
// changes.
func adviseSplits(runs []GenCheckRun, splits []gen.TLASplit) {
	advice := splitAdvice(splits)
	for i := range runs {
		if r := &runs[i]; advice != "" && r.spaceCap && (r.Verdict == "error" || r.Verdict == "unchecked") {
			r.Message += advice
		}
	}
}

// addDerived appends the derived rows, counted in the totals when they
// have a verdict (one without is its checks' error, counted there).
func (ck *checker) addDerived(gm *GenCheckModule, ds []gen.TLADerived) {
	for _, dv := range ds {
		run := derive(dv, gm.Checks)
		switch {
		case run.Passed:
			ck.tally(run)
		case run.Verdict == "unchecked" && run.Problem == CodeTLAGroupUnchecked:
			ck.totals.Checks++
			ck.totals.Unchecked++
		}
		gm.Checks = append(gm.Checks, run)
	}
}

// derive is a derived check's run: violated (reached) when every check it
// is of is, its trace theirs joined (each part's initial state); holds
// when one of them holds (that part's rules cannot all hold); otherwise
// it has the first verdict that is neither.
func derive(dv gen.TLADerived, runs []GenCheckRun) GenCheckRun {
	run := GenCheckRun{Name: dv.Name, Kind: "invariant", Expect: "violated", Derived: true, Of: slices.Clone(dv.Of), Trace: []GenCheckStep{}, Loop: -1}
	if dv.Source != nil {
		run.Source, run.URI = dv.Source.Label, dv.Source.URI
	}
	by := map[string]GenCheckRun{}
	for _, r := range runs {
		by[r.Name] = r
	}
	if dv.Unchecked != "" {
		run.Verdict, run.Problem, run.Message = "unchecked", CodeTLAGroupUnchecked, dv.Unchecked
		return run
	}
	run.Verdict = "violated"
	for _, name := range dv.Of {
		r := by[name]
		run.Config = r.Config
		switch {
		case r.Verdict == "holds":
			run.Verdict, run.States, run.Trace = "holds", r.States, []GenCheckStep{}
			run.Problem, run.Message = "", name+" holds"
		case r.Verdict != "violated" && run.Verdict == "violated":
			run.Verdict, run.Problem, run.Message = r.Verdict, r.Problem, name+": "+r.Message
		}
		if run.Verdict == "holds" {
			break
		}
		if run.Verdict == "violated" {
			run.States += r.States
			for _, st := range r.Trace {
				st.Index = len(run.Trace) + 1
				run.Trace = append(run.Trace, st)
			}
			run.Truncated = run.Truncated || r.Truncated
		}
	}
	if run.Verdict == "violated" {
		run.Depth = len(run.Trace)
	} else {
		run.Trace, run.Truncated = []GenCheckStep{}, false
		if run.Verdict != "holds" {
			run.States = 0
		}
	}
	run.Passed = run.Verdict == "holds" || run.Verdict == "violated"
	return run
}

// stopped says why no more checks run ("" while they do): the command was
// canceled, or the run's time budget is spent.
func (ck *checker) stopped() string {
	if ck.ctx.Err() != nil {
		return ck.stopReason(tlacheck.CodeCanceled)
	}
	if !ck.now().Before(ck.deadline) {
		return ck.stopReason(tlacheck.CodeTimeout)
	}
	return ""
}

// stopCanceled is the reason of a check the command's cancel left
// unchecked; uncheckedSummary picks its hint by it.
const stopCanceled = "the command was canceled"

func (ck *checker) stopReason(code string) string {
	if code == tlacheck.CodeCanceled {
		return stopCanceled
	}
	return fmt.Sprintf("the run's time budget (--timeout %d seconds) ran out", ck.opts.TimeoutSecs)
}

// checkGroups are the runs a module's checks take: a .cfg's invariants
// together (each violated one is taken out and the rest run again, so a
// violation hides none), each property alone; alone puts every check in a
// run of its own (tests: the same results).
func checkGroups(checks []gen.TLACheck, alone bool) [][]int {
	var out [][]int
	byCfg := map[string]int{}
	for i, c := range checks {
		if c.Kind == "property" || alone {
			out = append(out, []int{i})
			continue
		}
		g, ok := byCfg[c.Config]
		if !ok {
			g = len(out)
			byCfg[c.Config] = g
			out = append(out, nil)
		}
		out[g] = append(out[g], i)
	}
	return out
}

// group runs the checks idxs (one property, or invariants of one .cfg)
// until each has its verdict. Checked together, a run stops at the first
// state violating any of them, which is also the first state violating
// the one it names (any earlier one would have stopped the run), so that
// one's verdict, depth, trace and count are what a run of it alone
// gives; it is taken out and the rest run again. A run that fails
// (an evaluation error, a cap) runs each of the rest alone.
func (ck *checker) group(runs []GenCheckRun, idxs []int, sp *tlacheck.Spec, cfgs map[string]*tlacheck.Config, checks []gen.TLACheck) {
	pending := slices.Clone(idxs)
	failAll := func(err error) {
		for _, i := range pending {
			ck.fail(&runs[i], err)
		}
	}
	unchecked := func(why string) {
		for _, i := range pending {
			runs[i].Verdict, runs[i].Problem, runs[i].Message = "unchecked", CodeTLAUnchecked, why
		}
	}
	for len(pending) > 0 {
		if why := ck.stopped(); why != "" {
			unchecked(why)
			return
		}
		base, err := ck.config(cfgs, checks[pending[0]].Config)
		if err != nil {
			failAll(err)
			return
		}
		res, err := ck.check(sp, base, pending, checks)
		switch {
		case err != nil && (tlacheck.CodeOf(err) == tlacheck.CodeCanceled || tlacheck.CodeOf(err) == tlacheck.CodeTimeout):
			// The command's cancel or the run's time budget: not this
			// check's failure, and nothing after it runs.
			unchecked(ck.stopReason(tlacheck.CodeOf(err)))
			if tlacheck.CodeOf(err) == tlacheck.CodeTimeout {
				for _, i := range pending {
					runs[i].spaceCap = true // it ran out of time on this module
				}
			}
			return
		case err != nil && len(pending) == 1:
			failAll(err)
			return
		case err != nil:
			for _, i := range pending {
				ck.group(runs, []int{i}, sp, cfgs, checks)
			}
			return
		case res.Verdict == tlacheck.Holds:
			for _, i := range pending {
				runs[i].Verdict, runs[i].States, runs[i].Generated = string(tlacheck.Holds), res.Distinct, res.Generated
			}
			return
		}
		k := slices.IndexFunc(pending, func(i int) bool { return checks[i].Name == res.Check })
		if k < 0 { // never: the checker names one of the checks it was given
			failAll(fmt.Errorf("the checker reported %s, which it was not asked to check", res.Check))
			return
		}
		recordViolation(&runs[pending[k]], res)
		pending = slices.Delete(pending, k, k+1)
	}
}

// config is a .cfg, parsed once.
func (ck *checker) config(cfgs map[string]*tlacheck.Config, name string) (*tlacheck.Config, error) {
	if c, ok := cfgs[name]; ok {
		return c, nil
	}
	c, err := tlacheck.ParseConfig(path.Base(name), ck.data[path.Base(name)], tlacheck.Limits{})
	if err != nil {
		return nil, err
	}
	cfgs[name] = c
	return c, nil
}

// check runs the checks pending of one .cfg together.
func (ck *checker) check(sp *tlacheck.Spec, base *tlacheck.Config, pending []int, checks []gen.TLACheck) (*tlacheck.Result, error) {
	one := *base
	one.Invariants, one.Properties = nil, nil
	for _, i := range pending {
		if checks[i].Kind == "property" {
			one.Properties = append(one.Properties, checks[i].Name)
		} else {
			one.Invariants = append(one.Invariants, checks[i].Name)
		}
	}
	var clock func() time.Time
	if ck.testClock {
		clock = ck.now
	}
	return tlacheck.Check(sp, &one, tlacheck.Options{Limits: ck.limits(), Workers: ck.opts.Workers, Context: ck.ctx, Clock: clock, Yield: ck.opts.Yield})
}

// recordViolation records a violated check's result.
func recordViolation(r *GenCheckRun, res *tlacheck.Result) {
	r.Verdict, r.States, r.Generated = string(tlacheck.Violated), res.Distinct, res.Generated
	r.Depth = len(res.Trace)
	if res.Kind == "property" {
		r.Depth, r.Loop, r.Stutter = 0, res.Loop, res.Stutter
	}
	r.Trace, r.Truncated = traceSteps(res.Trace)
}

// tally counts a run's outcome, and says whether it passed.
func (ck *checker) tally(r GenCheckRun) {
	ck.totals.Checks++
	switch {
	case r.Verdict != "holds" && r.Verdict != "violated":
		ck.totals.Errors++
	case r.Expect == "violated" && r.Verdict == "violated":
		ck.totals.Reached++
	case r.Expect == "violated":
		ck.totals.Unreached++
	case r.Verdict == "holds":
		ck.totals.Holds++
	default:
		ck.totals.Violated++
	}
}

func (ck *checker) fail(run *GenCheckRun, err error) {
	run.Verdict, run.Problem, run.Message = "error", tlacheck.CodeOf(err), err.Error()
	run.spaceCap = tlacheck.IsSpaceCap(err)
	if run.Problem == "" {
		run.Problem = "internal"
	}
}

// traceSteps is a trace as steps naming the action and what it changed.
// Past MaxTraceSteps states only the first and last halves are kept, and
// a value is cut to MaxTraceValue bytes; truncated says either happened.
func traceSteps(trace []tlacheck.Step) (out []GenCheckStep, truncated bool) {
	out = []GenCheckStep{}
	for i, s := range trace {
		if len(trace) > MaxTraceSteps && i >= MaxTraceSteps/2 && i < len(trace)-MaxTraceSteps/2 {
			truncated = true
			continue
		}
		st := GenCheckStep{Index: i + 1, Action: s.Action, Line: s.Line, Changed: []GenCheckVar{}}
		for j, v := range s.State {
			if i > 0 && j < len(trace[i-1].State) && trace[i-1].State[j].Value == v.Value {
				continue
			}
			val := v.Value
			if len(val) > MaxTraceValue {
				cut := MaxTraceValue - 3
				for cut > 0 && !utf8.RuneStart(val[cut]) {
					cut--
				}
				val, truncated = val[:cut]+"...", true
			}
			st.Changed = append(st.Changed, GenCheckVar{Name: v.Name, Value: val})
		}
		out = append(out, st)
	}
	return out, truncated
}

// findings are a module's problems: each check that should hold and is
// violated, or could not be finished (errors: the gate fails), and each
// witness that holds (a warning).
func (ck *checker) findings(m GenCheckModule) []contract.Problem {
	var out []contract.Problem
	for _, r := range m.Checks {
		at := r.Config
		switch {
		case r.Derived && r.Problem == CodeTLAGroupUnchecked:
			out = append(out, contract.Problem{Code: CodeTLAGroupUnchecked, Severity: contract.SeverityWarning, Location: at, URI: r.URI,
				Message: fmt.Sprintf("%s of %s: %s", r.Name, m.Module, r.Message)})
		case r.Derived:
			// what it says, the checks it is derived from said
		case r.Verdict == "violated" && r.Expect == "holds":
			msg := fmt.Sprintf("%s of %s is violated%s: %s%s", r.Name, m.Module, depthText(r), actions(r.Trace), optimisticText(r))
			hint := "domainforge gen check --module " + m.Module + " --report"
			if r.Kind == "property" && r.Name == "AlwaysTerminates" {
				// A lifecycle may cycle on purpose (frozen and unfrozen):
				// the target's liveness setting turns the check off.
				msg += "; a cycle may be intended (the lifecycle need not end): then turn the liveness check off"
				hint = "domainforge gen set tla liveness false"
			}
			out = append(out, contract.Problem{Code: CodeTLAViolated, Severity: contract.SeverityError, Location: at, URI: r.URI,
				Message: msg, Hint: hint})
		case r.Verdict == "error":
			out = append(out, contract.Problem{Code: CodeTLACheckFail, Severity: contract.SeverityError, Location: at, URI: r.URI,
				Message: fmt.Sprintf("%s of %s was not checked to the end: %s", r.Name, m.Module, r.Message),
				Hint:    "domainforge gen check --module " + m.Module + " --max-states N --max-memory-mb N --timeout S"})
		case r.Verdict == "holds" && r.Expect == "violated":
			out = append(out, contract.Problem{Code: CodeTLAUnreached, Severity: contract.SeverityWarning, Location: at, URI: r.URI,
				Message: fmt.Sprintf("the witness %s of %s holds: what it shows (%s) is never reached within the bounds", r.Name, m.Module, r.Source)})
		}
	}
	return out
}

// uncheckedSummary is one tla.unchecked for every check the run did not
// reach (canceled, or past its time budget), naming why.
func uncheckedSummary(mods []GenCheckModule, timeout int) (contract.Problem, bool) {
	n, why := 0, ""
	for _, m := range mods {
		for _, c := range m.Checks {
			if c.Verdict == "unchecked" && !c.Derived {
				n++
				if why == "" {
					why = c.Message
				}
			}
		}
	}
	if n == 0 {
		return contract.Problem{}, false
	}
	hint := fmt.Sprintf("domainforge gen check --timeout %d", 2*timeout)
	if why == stopCanceled {
		hint = "domainforge gen check"
	}
	return contract.Problem{Code: CodeTLAUnchecked, Severity: contract.SeverityError,
		Message: fmt.Sprintf("%d %s not checked: %s", n, textsafe.Plural(n, "check was", "checks were"), why), Hint: hint}, true
}

func depthText(r GenCheckRun) string {
	if r.Depth > 0 {
		return fmt.Sprintf(" at depth %d", r.Depth)
	}
	if r.Stutter {
		return " (the behaviour stutters forever)"
	}
	return " (the behaviour loops)"
}

func optimisticText(r GenCheckRun) string {
	if r.Trust == "optimistic" {
		return " (optimistic: the module over-approximates the model, so the behaviour may not be the model's)"
	}
	return ""
}

// actions is a trace's action chain, cut to a line.
func actions(steps []GenCheckStep) string {
	var names []string
	for _, s := range steps {
		if s.Action == "" {
			names = append(names, "Init")
		} else {
			names = append(names, s.Action)
		}
	}
	text := strings.Join(names, " -> ")
	if len(text) > 300 {
		text = text[:297] + "..."
	}
	return text
}

// GenCheckSummary is the text of a gen check's totals, properties apart
// from witnesses (docs/tla-checking.md, The text says properties and
// witnesses apart): "18 checks in 3 modules: properties 7 hold, 0
// violated; witnesses 11 reached, 0 unreached; 0 not finished". The
// CLI, the TUI and the playground say the same.
func GenCheckSummary(t GenCheckTotals, modules int) string {
	return fmt.Sprintf("%d %s in %d %s: properties %d %s, %d violated; witnesses %d reached, %d unreached; %d not finished",
		t.Checks, textsafe.Plural(t.Checks, "check", "checks"), modules, textsafe.Plural(modules, "module", "modules"),
		t.Holds, textsafe.Plural(t.Holds, "holds", "hold"), t.Violated, t.Reached, t.Unreached, t.Errors)
}

// CheckWords are a check's expect and verdict as the text shows them: a
// witness's (expect violated) are reached, and reached (violated) or
// unreached (holds); a property's are TLC's words.
func CheckWords(expect, verdict string) (string, string) {
	if expect != "violated" {
		return expect, verdict
	}
	switch verdict {
	case "violated":
		verdict = "reached"
	case "holds":
		verdict = "unreached"
	}
	return "reached", verdict
}
