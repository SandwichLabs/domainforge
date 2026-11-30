package core

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"slices"
	"strconv"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/diff"
	"github.com/SandwichLabs/domainforge/internal/gen"
	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/textsafe"
)

// The generators (docs/generation.md): gen openapi,
// jsonschema and all write (CLI); gen run, which is the MCP tool generate,
// dry-runs unless told otherwise; gen trace maps a generated line back to
// the model; gen targets reports each target's configuration and state.

// Codes the gen commands add (docs/contract.md).
const (
	CodeGenBlocked    = "gen.blocked"      // the model has errors: nothing is generated (exit 1); a warning on a dry run
	CodeGenDisabled   = "gen.disabled"     // info: gen all skipped a target its gen: entry disables (not one off by default with no entry)
	CodeGenNotFound   = "gen.not_found"    // trace: no target generates that file (exit 3)
	CodeGenBadPlace   = "gen.bad_location" // trace: not file[:line] or file#pointer, or past the end (exit 2)
	CodeGenTraceStale = "gen.trace_stale"  // trace: the file on disk is not what the model generates now
	CodeGenOutOfDate  = "gen.out_of_date"  // gen run's check: a file a real run would create, replace or remove (exit 1)
	// CodeGenChangedSince is a front end's refusal of a guarded write whose
	// files are no longer those of the dry run it showed (the TUI's and the
	// playground's Generate w; core never returns it) (exit 5).
	CodeGenChangedSince = "gen.changed_since_dry_run"
)

// GenFile is one file a run writes, keeps or removes.
type GenFile struct {
	Path    string `json:"path" jsonschema:"the file, relative to the project root"`
	Target  string `json:"target" jsonschema:"the target that generates it; empty for the manifest (gen/.manifest)"`
	Status  string `json:"status" jsonschema:"new (+), changed (~), unchanged (=), removed (-: the model no longer generates it) or stale (!: a file gen/.manifest lists for the target outside where it writes now, as after its output moved; never written or removed: remove it by hand)"`
	Edited  bool   `json:"edited" jsonschema:"true when replacing or removing it loses bytes the generators did not write (a hand edit, or a file that is not theirs); a write then needs yes"`
	Added   int    `json:"added" jsonschema:"lines added"`
	Removed int    `json:"removed" jsonschema:"lines removed"`
	Diff    string `json:"diff,omitempty" jsonschema:"dry runs: the unified diff (a/ old, b/ new), at most 8 KiB (see truncated); empty when unchanged and for a new file (added counts its lines)"`
	// Truncated is set when Diff was cut at MaxGenDiff bytes.
	Truncated bool `json:"truncated,omitempty" jsonschema:"true when diff was cut at 8 KiB; gen trace or the file itself has the rest"`
	// FullDiff is the whole diff, new files included, for the CLI's text
	// output; it is not part of the JSON.
	FullDiff string `json:"-" inproc:"full_diff"`
	// Hunks are FullDiff's hunks, and Data the file as generated (nil when
	// removed), for front ends in process (the TUI's diff viewer and
	// preview); dry runs only. Neither is part of the JSON.
	Hunks []diff.Hunk `json:"-" inproc:"hunks"`
	Data  []byte      `json:"-" inproc:"data"`
}

// GenDir is a directory a run removes because its removals left it empty.
type GenDir struct {
	Path   string `json:"path" jsonschema:"the directory, relative to the project root"`
	Target string `json:"target" jsonschema:"the target whose removed files it held"`
}

// MaxGenDiff caps each file's diff in a generation's result (JSON, MCP),
// so a first run over a large model stays small enough for an agent.
const MaxGenDiff = 8 << 10

// GenTargetRun is one target as it ran.
type GenTargetRun struct {
	Name     string      `json:"name" jsonschema:"the target: openapi, jsonschema, tla, docs or eval"`
	Output   string      `json:"output" jsonschema:"where it writes: a file (openapi) or a directory (jsonschema)"`
	Settings []gen.Value `json:"settings" jsonschema:"its settings for this run, each with where it came from"`
}

// GenTotals counts a run's files by status.
type GenTotals struct {
	New       int `json:"new" jsonschema:"files created"`
	Changed   int `json:"changed" jsonschema:"files replaced"`
	Unchanged int `json:"unchanged" jsonschema:"files already up to date"`
	Removed   int `json:"removed" jsonschema:"files removed"`
	Stale     int `json:"stale" jsonschema:"generated files left alone outside where their target writes now"`
}

// GenOut is what a generation returns.
type GenOut struct {
	DryRun  bool           `json:"dry_run" jsonschema:"true when nothing was written"`
	Targets []GenTargetRun `json:"targets" jsonschema:"the targets that ran"`
	Files   []GenFile      `json:"files" jsonschema:"every file of those targets, and the manifest, in path order"`
	Totals  GenTotals      `json:"totals" jsonschema:"files by status"`
	Dirs    []GenDir       `json:"dirs" jsonschema:"the directories the run removes (or a dry run would): left empty by its removals, below a target's output, deepest first"`
	// UpToDate is the check's verdict, also without the check.
	UpToDate bool `json:"up_to_date" jsonschema:"true when the run wrote, or a real run would write, or remove nothing (every file unchanged or stale)"`
}

// GenTargetIn is the input to gen openapi and gen jsonschema.
type GenTargetIn struct {
	Output string   `json:"output,omitempty" flag:"output" jsonschema:"write here instead (a path in the project; a directory for jsonschema, tla and docs)"`
	Set    []string `json:"set,omitempty" flag:"set" jsonschema:"a setting for this run, KEY=VALUE (see gen targets)"`
	DryRun bool     `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show each file's diff without writing"`
	Yes    bool     `json:"yes,omitempty" flag:"yes" jsonschema:"replace or remove generated files edited by hand since"`
}

// GenAllIn is the input to gen all.
type GenAllIn struct {
	DryRun bool `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show each file's diff without writing"`
	Yes    bool `json:"yes,omitempty" flag:"yes" jsonschema:"replace or remove generated files edited by hand since"`
}

// GenerateIn is the input to gen run, the MCP tool generate.
type GenerateIn struct {
	Targets []string `json:"targets,omitempty" flag:"target" split:"," jsonschema:"the targets to run (default: every enabled one): openapi, jsonschema, tla, docs, eval"`
	Write   bool     `json:"write,omitempty" flag:"write" jsonschema:"write the files (without it, a dry run)"`
	Yes     bool     `json:"yes,omitempty" flag:"yes" jsonschema:"with write, replace or remove generated files edited by hand since"`
	Check   bool     `json:"check,omitempty" flag:"check" jsonschema:"a gate: fail (exit 1, gen.out_of_date per file) unless a real run would write or remove nothing and the model has no errors; a dry run"`
	Stat    bool     `json:"stat,omitempty" flag:"stat" jsonschema:"leave the diffs out: each file's status and its lines added and removed only"`
}

const genDestructive = true // a run removes the generated files the model no longer makes, and with yes replaces hand edits

// GenOpenapi generates the OpenAPI document.
func GenOpenapi() Op[GenTargetIn, GenOut] { return genTargetOp(gen.TargetOpenAPI) }

// GenJsonschema generates one JSON Schema per object.
func GenJsonschema() Op[GenTargetIn, GenOut] { return genTargetOp(gen.TargetJSONSchema) }

// GenTla generates TLA+ modules for the machines, flows and rules.
func GenTla() Op[GenTargetIn, GenOut] { return genTargetOp(gen.TargetTLA) }

// GenDocs generates Markdown and Mermaid documentation of the model.
func GenDocs() Op[GenTargetIn, GenOut] { return genTargetOp(gen.TargetDocs) }

// GenEval generates an evaluator of the rules and field constraints: an
// expression document and a Go runtime.
func GenEval() Op[GenTargetIn, GenOut] { return genTargetOp(gen.TargetEval) }

// GenTargetOp is gen <target> for a target name (the TUI runs one by
// name); nil for no such target.
func GenTargetOp(name string) *Op[GenTargetIn, GenOut] {
	if gen.TargetNamed(name) == nil {
		return nil
	}
	op := genTargetOp(name)
	return &op
}

func genTargetOp(name string) Op[GenTargetIn, GenOut] {
	t := gen.TargetNamed(name)
	return Op[GenTargetIn, GenOut]{
		Meta: Meta{Name: "gen." + name, Path: []string{"gen", name}, Destructive: genDestructive,
			Summary: "Generate " + t.Summary + " (default " + t.DefaultOutput + ")"},
		Run: func(ctx context.Context, d Deps, in GenTargetIn) (Result[GenOut], error) {
			ov := gen.Override{Output: strings.TrimSpace(in.Output), Set: map[string]string{}}
			for _, s := range in.Set {
				k, v, ok := strings.Cut(s, "=")
				if !ok || strings.TrimSpace(k) == "" {
					return Result[GenOut]{}, usage(gen.CodeBadConfig,
						fmt.Sprintf("%q is not KEY=VALUE", s), "domainforge gen targets")
				}
				ov.Set[strings.TrimSpace(k)] = strings.TrimSpace(v)
			}
			return runGen(ctx, d, genRequest{targets: []string{name}, overrides: map[string]gen.Override{name: ov},
				dryRun: in.DryRun, yes: in.Yes, again: "domainforge gen " + name})
		},
	}
}

// GenAll runs every enabled target.
func GenAll() Op[GenAllIn, GenOut] {
	return Op[GenAllIn, GenOut]{
		Meta: Meta{Name: "gen.all", Path: []string{"gen", "all"}, Destructive: genDestructive,
			Summary: "Generate every enabled target (openapi, jsonschema; tla, docs and eval when enabled) into gen/"},
		Run: func(ctx context.Context, d Deps, in GenAllIn) (Result[GenOut], error) {
			return runGen(ctx, d, genRequest{dryRun: in.DryRun, yes: in.Yes, again: "domainforge gen all"})
		},
	}
}

// GenRun generates the targets: a dry run that reports what would change,
// unless write (gen run --write, generate with write).
func GenRun() Op[GenerateIn, GenOut] {
	return Op[GenerateIn, GenOut]{
		Meta: Meta{Name: "gen.run", Examples: []Example{{Args: `gen run`, Comment: "what generating would change"}, {Args: `gen run --check`, Comment: "the CI gate: fail when gen/ is stale"}}, Path: []string{"gen", "run"}, Tool: "generate", Destructive: genDestructive,
			Summary: "Generate OpenAPI, JSON Schema, TLA+, docs and an evaluator from the model: a dry run with each file's diff unless {{write}}"},
		Run: func(ctx context.Context, d Deps, in GenerateIn) (Result[GenOut], error) {
			dry := !in.Write
			if in.Check && !dry {
				return Result[GenOut]{}, usage(model.CodeBadValue, "a check is a dry run: it cannot also write", "domainforge gen run --check")
			}
			var names []string
			for _, t := range in.Targets {
				if t = strings.TrimSpace(t); t != "" && !slices.Contains(names, t) {
					names = append(names, t)
				}
			}
			for _, t := range names {
				if gen.TargetNamed(t) == nil {
					return Result[GenOut]{}, usage(gen.CodeUnknownTarget,
						fmt.Sprintf("there is no target %q; targets: %s", t, strings.Join(gen.TargetNames(), ", ")), "domainforge gen targets")
				}
			}
			again := "domainforge gen all"
			if len(names) > 0 {
				again = "domainforge gen run --target " + strings.Join(names, ",") + " --write"
			}
			return runGen(ctx, d, genRequest{targets: names, dryRun: dry, yes: in.Yes, check: in.Check, stat: in.Stat, again: again})
		},
	}
}

type genRequest struct {
	targets   []string // nil: every enabled target
	overrides map[string]gen.Override
	dryRun    bool
	yes       bool
	check     bool   // a dry run that fails unless nothing would change
	stat      bool   // leave the diffs out
	again     string // the command that runs it for real
}

// diffs is whether the run reports diffs: a dry run, unless --stat (the
// counts only).
func (req genRequest) diffs() bool { return req.dryRun && !req.stat }

// named is the run's overrides, with an empty one for each target it
// names: a target the run names counts as writing (one off unless enabled
// is checked for overlaps only then), and gen run --target names it
// without settings.
func (req genRequest) named() map[string]gen.Override {
	overrides := map[string]gen.Override{}
	for k, v := range req.overrides {
		overrides[k] = v
	}
	for _, t := range req.targets {
		if _, ok := overrides[t]; !ok {
			overrides[t] = gen.Override{}
		}
	}
	return overrides
}

// selectTargets picks the targets the run runs, and says which gen all
// skipped because domainforge.yaml disables them.
func (req genRequest) selectTargets(p *model.Project, cfgs []*gen.Config) ([]*gen.Config, []contract.Problem) {
	var run []*gen.Config
	var probs []contract.Problem
	for _, c := range cfgs {
		switch {
		case req.targets != nil && slices.Contains(req.targets, c.Target.Name):
			run = append(run, c)
		case req.targets == nil && c.Enabled:
			run = append(run, c)
		case req.targets == nil && slices.ContainsFunc(p.Gen, func(t *model.GenTarget) bool {
			return t.Name == c.Target.Name && t.Enabled != nil && !*t.Enabled
		}):
			// Only a target domainforge.yaml disables: one that is off
			// unless enabled (tla) and never was is not news.
			probs = append(probs, contract.Problem{Code: CodeGenDisabled, Severity: contract.SeverityInfo,
				Message:  c.Target.Name + " is disabled in " + model.ProjectFile + " (gen." + c.Target.Name + ".enabled), so it was not run",
				Location: model.ProjectFile, Hint: "domainforge gen " + c.Target.Name})
		}
	}
	return run, probs
}

// generate is gen.Generate, told to the test hook.
func (d Deps) generate(p *model.Project, cfgs []*gen.Config) (*gen.Output, error) {
	if d.generated != nil {
		var names []string
		for _, c := range cfgs {
			names = append(names, c.Target.Name)
		}
		d.generated(names)
	}
	return gen.Generate(p, cfgs)
}

// runGen is every generation: load and validate the model (errors refuse a
// write), resolve the targets' settings, generate in memory, compare with
// the files (gen/.manifest says which are the generators'), refuse to
// replace or remove a file edited by hand without yes, then write or
// return the diffs.
func runGen(ctx context.Context, d Deps, req genRequest) (Result[GenOut], error) {
	p, files, err := loadProject(d)
	if err != nil {
		return Result[GenOut]{}, err
	}
	cfgs, err := gen.Resolve(p, req.named())
	if err != nil {
		return Result[GenOut]{}, err
	}
	run, probs := req.selectTargets(p, cfgs)
	blocked, byImport := genBlocked(genGate(validateProject(ctx, d, p)))
	if blocked != nil {
		if !req.dryRun {
			return Result[GenOut]{}, contract.Problems(contract.ExitInvalid, []contract.Problem{*blocked})
		}
		blocked.Severity = contract.SeverityWarning
		blocked.Message = strings.Replace(blocked.Message, "so nothing was generated", "so a real run would generate nothing", 1)
	}
	names := []string{}
	for _, c := range run {
		names = append(names, c.Target.Name)
	}
	out, err := d.generate(p, run)
	if err != nil {
		return Result[GenOut]{}, err
	}
	pl, err := gen.PlanRun(files, p, out, names)
	if err != nil {
		return Result[GenOut]{}, err
	}
	if pl.NeedsConfirmation() && !req.yes && !req.dryRun {
		n := 0
		for _, f := range pl.Files {
			if f.Edited && f.Status != gen.StatusUnchanged {
				n++
			}
		}
		msg := fmt.Sprintf("replacing or removing %d %s edited by hand needs confirmation: confirm the overwrite to go ahead; the files are listed after this one",
			n, textsafe.Plural(n, "file", "files"))
		return Result[GenOut]{}, &contract.Error{Exit: contract.ExitUsage, Problems: append([]contract.Problem{{
			Code: CodeConfirmRequired, Severity: contract.SeverityError, Message: msg, Hint: req.again + " --yes",
		}}, pl.Problems...)}
	}
	if !req.dryRun {
		if err := gen.Apply(files, pl); err != nil {
			return Result[GenOut]{}, err
		}
	}
	res := GenOut{DryRun: req.dryRun, Targets: []GenTargetRun{}, Files: []GenFile{}, Dirs: []GenDir{}}
	for _, c := range run {
		res.Targets = append(res.Targets, GenTargetRun{Name: c.Target.Name, Output: c.Output, Settings: c.Settings})
	}
	res.addFiles(pl, req.diffs())
	// A target whose run failed (eval under strict) is never up to date,
	// whatever is on disk: its error findings say why.
	res.UpToDate = res.Totals.New+res.Totals.Changed+res.Totals.Removed == 0 && len(out.Failed) == 0
	if req.check && byImport {
		// What a run here would write is not what the imports say: no
		// file is called out of date for it.
		b := *blocked
		b.Message = strings.Replace(b.Message, "so a real run would generate nothing", "so nothing can be generated", 1)
		b.Severity = contract.SeverityError
		return Result[GenOut]{}, checkFailed(res, []contract.Problem{b}, nil)
	}
	findings := withSourcesLeftOut(out.Findings, p, run)
	if req.check && (blocked != nil || !res.UpToDate) {
		return Result[GenOut]{}, genCheckFailed(res, blocked, req.again, append(probs, append(pl.Problems, findings...)...))
	}
	if blocked != nil {
		probs = append(probs, *blocked)
	}
	probs = append(probs, pl.Problems...)
	probs = append(probs, findings...)
	if len(out.Failed) > 0 && !req.dryRun {
		// Written (the failed target's files removed), then exit 1 with
		// the findings, the error ones among them saying why.
		return Result[GenOut]{}, checkFailed(res, nil, probs)
	}
	next := []string{"domainforge gen targets"}
	if req.dryRun {
		next = []string{req.again}
	}
	return Result[GenOut]{Data: res, Problems: probs, Next: next}, nil
}

// withSourcesLeftOut is findings, then the run's gen.sources_left_out
// when it has one: the run's last problem.
func withSourcesLeftOut(findings []contract.Problem, p *model.Project, run []*gen.Config) []contract.Problem {
	if left := sourcesLeftOut(p, run); left != nil {
		return append(slices.Clone(findings), *left)
	}
	return findings
}

// addFiles lists the plan's files, with their diffs on a dry run, and
// counts them by status.
func (res *GenOut) addFiles(pl *gen.Plan, dryRun bool) {
	for _, d := range pl.Dirs {
		res.Dirs = append(res.Dirs, GenDir{Path: d.Path, Target: d.Target})
	}
	for _, f := range pl.Files {
		res.Files = append(res.Files, genFile(f, dryRun))
		switch f.Status {
		case gen.StatusNew:
			res.Totals.New++
		case gen.StatusChanged:
			res.Totals.Changed++
		case gen.StatusUnchanged:
			res.Totals.Unchanged++
		case gen.StatusRemoved:
			res.Totals.Removed++
		case gen.StatusStale:
			res.Totals.Stale++
		}
	}
}

// genCheckFailed is gen run's failed check: the model's errors
// (blocked), then each file a real run would write or remove.
func genCheckFailed(res GenOut, blocked *contract.Problem, again string, others []contract.Problem) error {
	var findings []contract.Problem
	if blocked != nil {
		b := *blocked
		b.Severity = contract.SeverityError
		b.Message = strings.Replace(b.Message, "so a real run would generate nothing", "so nothing can be generated", 1)
		findings = append(findings, b)
	}
	for _, f := range res.Files {
		if f.Status == gen.StatusNew || f.Status == gen.StatusChanged || f.Status == gen.StatusRemoved {
			findings = append(findings, outOfDate(f, again))
		}
	}
	return checkFailed(res, findings, others)
}

// outOfDate is the check's finding for a file a real run would write or
// remove.
func outOfDate(f GenFile, again string) contract.Problem {
	what := map[string]string{
		gen.StatusNew:     "is missing: generating would create it",
		gen.StatusChanged: "is out of date: generating would replace it",
		gen.StatusRemoved: "is no longer generated: generating would remove it",
	}[f.Status]
	if f.Edited {
		what += " (it was edited by hand, or is not the generators')"
		again += " --yes"
	}
	return contract.Problem{Code: CodeGenOutOfDate, Severity: contract.SeverityError,
		Message:  fmt.Sprintf("%s %s (+%d -%d)", f.Path, what, f.Added, f.Removed),
		Location: f.Path, Hint: again}
}

// ManifestContext is the lines of context around a change in gen/.manifest.
const ManifestContext = 2

func genFile(f gen.Planned, withDiff bool) GenFile {
	oldName, newName := "a/"+f.Path, "b/"+f.Path
	if f.Old == nil {
		oldName = "/dev/null"
	}
	if f.New == nil {
		newName = "/dev/null"
	}
	out := GenFile{Path: f.Path, Target: f.Target, Status: f.Status, Edited: f.Edited && f.Status != gen.StatusUnchanged}
	if withDiff {
		out.Data = f.New
	}
	if f.Status == gen.StatusUnchanged || f.Status == gen.StatusStale {
		return out
	}
	// The manifest has five lines per entry ({, path, target, sha256, },):
	// two lines of context show the changed entry's own path and target and
	// never a neighbour's, so no other file reads as changed.
	context := diff.Context
	if f.Path == gen.ManifestFile {
		context = ManifestContext
	}
	df := diff.ComputeContext(oldName, newName, f.Old, f.New, context)
	out.Added, out.Removed = df.Added, df.Removed
	if !withDiff {
		return out
	}
	out.FullDiff = df.Unified()
	out.Hunks = df.Hunks
	if f.Status == gen.StatusNew {
		return out
	}
	out.Diff = out.FullDiff
	if len(out.Diff) > MaxGenDiff {
		cut := strings.LastIndexByte(out.Diff[:MaxGenDiff], '\n') + 1
		out.Diff, out.Truncated = out.Diff[:cut], true
	}
	return out
}

// Target states, as gen targets reports them.
const (
	StateUpToDate = "up_to_date" // every file is what the model generates now
	StateStale    = "stale"      // generating would change, add or remove files
	StateEdited   = "edited"     // a generated file was edited by hand since
	StateNever    = "never"      // nothing generated yet
	StateFailing  = "failing"    // generating fails (eval under strict): its error findings say why
)

// GenTargetInfo is one target's configuration and state.
type GenTargetInfo struct {
	Name         string      `json:"name" jsonschema:"the target"`
	Summary      string      `json:"summary" jsonschema:"what it generates"`
	Enabled      bool        `json:"enabled" jsonschema:"whether gen all runs it (gen.<name>.enabled in domainforge.yaml)"`
	Output       string      `json:"output" jsonschema:"where it writes"`
	OutputSource string      `json:"output_source" jsonschema:"default or project (domainforge.yaml)"`
	Dir          bool        `json:"dir" jsonschema:"true when the output is a directory of files"`
	Settings     []gen.Value `json:"settings" jsonschema:"its settings, each with its value and where it came from"`
	State        string      `json:"state" jsonschema:"up_to_date, stale (generating would change files), edited (a generated file was edited by hand), never (nothing generated yet) or failing (generating it fails: eval under strict with an expression it refuses)"`
	Files        int         `json:"files" jsonschema:"how many files it generates now"`
	OnDisk       int         `json:"on_disk" jsonschema:"how many files of its plan are on disk now: those it generates that are there, and those gen/.manifest lists for it that it no longer generates"`
	Changes      int         `json:"changes" jsonschema:"how many of them generating would create, replace or remove"`
	Hash         string      `json:"hash" jsonschema:"a fingerprint of the files it last wrote, from gen/.manifest; empty when never"`
}

// GenTargetsOut lists the targets.
type GenTargetsOut struct {
	Targets []GenTargetInfo `json:"targets" jsonschema:"every target, in the order gen all runs them"`
	// Generated is what a commit of the generated files covers.
	Generated []string `json:"generated" jsonschema:"every file gen/.manifest lists, and the manifest itself when it exists, in path order"`
}

// GenTargets reports every target's settings and whether its files are up
// to date. It writes nothing and works on a model with errors.
func GenTargets() Op[EmptyIn, GenTargetsOut] {
	return Op[EmptyIn, GenTargetsOut]{
		Meta: Meta{Name: "gen.targets", Path: []string{"gen", "targets"}, ReadOnly: true,
			Summary: "List the generators' targets: enabled, output, settings, and whether their files are up to date"},
		Run: func(_ context.Context, d Deps, _ EmptyIn) (Result[GenTargetsOut], error) {
			p, files, err := loadProject(d)
			if err != nil {
				return Result[GenTargetsOut]{}, err
			}
			// gen set and gen unset refuse a change after which this fails
			// (targetPlans), so a value they take never breaks it.
			cfgs, plans, failed, err := targetPlans(d, p, files)
			if err != nil {
				return Result[GenTargetsOut]{}, err
			}
			man := gen.ReadManifest(files)
			res := GenTargetsOut{Targets: []GenTargetInfo{}, Generated: generatedFiles(files, man)}
			var probs []contract.Problem
			for i, c := range cfgs {
				pl := plans[i]
				info := GenTargetInfo{Name: c.Target.Name, Summary: c.Target.Summary, Enabled: c.Enabled, Output: c.Output,
					OutputSource: c.OutputSource, Dir: c.Target.Dir, Settings: c.Settings, Hash: man.Hash(c.Target.Name)}
				targetState(&info, pl)
				if slices.Contains(failed, c.Target.Name) {
					info.State = StateFailing
				}
				for _, pr := range pl.Problems {
					if !slices.ContainsFunc(probs, func(q contract.Problem) bool { return q.Message == pr.Message }) {
						probs = append(probs, pr)
					}
				}
				res.Targets = append(res.Targets, info)
			}
			return Result[GenTargetsOut]{Data: res, Problems: probs, Next: []string{"domainforge gen run", "domainforge gen all"}}, nil
		},
	}
}

// targetState counts a target's files and changes in its plan, and says
// whether it is up to date, stale, edited or never generated.
func targetState(info *GenTargetInfo, pl *gen.Plan) {
	exists, edited := false, false
	for _, f := range pl.Files {
		if f.Path == gen.ManifestFile || f.Status == gen.StatusStale {
			continue // a stale file is not the target's now, and a run leaves it
		}
		if f.Status != gen.StatusRemoved {
			info.Files++
		}
		if f.Old != nil {
			info.OnDisk++
		}
		if f.Status != gen.StatusUnchanged {
			info.Changes++
		}
		exists = exists || f.Old != nil
		edited = edited || (f.Edited && f.Status != gen.StatusUnchanged)
	}
	switch {
	case edited:
		info.State = StateEdited
	case info.Hash == "" && !exists:
		info.State = StateNever
	case info.Changes > 0:
		info.State = StateStale
	default:
		info.State = StateUpToDate
	}
}

// TraceIn is the input to gen trace.
type TraceIn struct {
	Location string `json:"location" arg:"location" jsonschema:"a generated file, with :LINE (gen/openapi.yaml:42) or #POINTER (gen/schemas/Order.json#/properties/total); the file alone lists every line's source"`
}

// TraceSource is a model element a generated line comes from.
type TraceSource struct {
	Kind  string `json:"kind" jsonschema:"project, context, object, field, machine, state, transition, rule, flow or step"`
	Label string `json:"label" jsonschema:"how the commands name it: object Ordering.Order"`
	URI   string `json:"uri" jsonschema:"its meta URI; its fragment finds it whatever its name"`
	File  string `json:"file" jsonschema:"the project file that holds it"`
	Line  int    `json:"line" jsonschema:"its line in that file; 0 when not known"`
}

// TraceRange is a run of lines from one element.
type TraceRange struct {
	From  int    `json:"from" jsonschema:"first line"`
	To    int    `json:"to" jsonschema:"last line"`
	Kind  string `json:"kind" jsonschema:"the element's kind"`
	Label string `json:"label" jsonschema:"the element"`
	URI   string `json:"uri" jsonschema:"its meta URI"`
	File  string `json:"file" jsonschema:"the project file that holds it"`
	Line  int    `json:"line" jsonschema:"its line there"`
}

// TraceOut is where generated output comes from.
type TraceOut struct {
	File    string        `json:"file" jsonschema:"the generated file"`
	Target  string        `json:"target" jsonschema:"the target that generates it"`
	Line    int           `json:"line" jsonschema:"the line asked about (for a pointer, the line it starts on); 0 for the whole file"`
	Pointer string        `json:"pointer" jsonschema:"the JSON pointer of the value on that line"`
	Text    string        `json:"text" jsonschema:"the line as the model generates it now"`
	Sources []TraceSource `json:"sources" jsonschema:"the element it comes from, then each enclosing one out to the project"`
	Ranges  []TraceRange  `json:"ranges" jsonschema:"for the whole file: each run of lines and the element it comes from"`
	Stale   bool          `json:"stale" jsonschema:"true when the file on disk is not what the model generates now, so its lines may not match"`
}

// GenTrace maps a line (or JSON pointer) of a generated file back to the
// model. It regenerates in memory, so it needs nothing stored beyond the
// files' header.
func GenTrace() Op[TraceIn, TraceOut] {
	return Op[TraceIn, TraceOut]{
		Meta: Meta{Name: "gen.trace", Path: []string{"gen", "trace"}, Tool: "trace", ReadOnly: true,
			Summary: "Trace a line of a generated file back to the model element it comes from"},
		Run: runTrace,
	}
}

func runTrace(_ context.Context, d Deps, in TraceIn) (Result[TraceOut], error) {
	loc := strings.TrimSpace(in.Location)
	file, pointer, line := loc, "", 0
	if f, ptr, ok := strings.Cut(loc, "#"); ok {
		file, pointer = f, ptr
	} else if i := strings.LastIndexByte(loc, ':'); i >= 0 {
		n, err := strconv.Atoi(loc[i+1:])
		if err != nil || n < 1 {
			return Result[TraceOut]{}, usage(CodeGenBadPlace, fmt.Sprintf("%q is not FILE, FILE:LINE or FILE#POINTER", loc), "domainforge gen trace gen/openapi.yaml:1")
		}
		file, line = loc[:i], n
	}
	file = strings.TrimPrefix(file, "./")
	if file == "" {
		return Result[TraceOut]{}, usage(CodeGenBadPlace, "give a generated file: gen/openapi.yaml:42", "domainforge gen trace gen/openapi.yaml:1")
	}
	p, files, err := loadProject(d)
	if err != nil {
		return Result[TraceOut]{}, err
	}
	cfgs, err := gen.Resolve(p, nil)
	if err != nil {
		return Result[TraceOut]{}, err
	}
	// Only the target that writes the file generates (every target when
	// none does, and the file is then not found).
	if owner := slices.IndexFunc(cfgs, func(c *gen.Config) bool { return c.Writes(file) }); owner >= 0 {
		cfgs = cfgs[owner : owner+1]
	}
	out, err := d.generate(p, cfgs)
	if err != nil {
		return Result[TraceOut]{}, err
	}
	i := slices.IndexFunc(out.Files, func(f *gen.File) bool { return f.Path == file })
	if i < 0 {
		return Result[TraceOut]{}, contract.Fail(contract.ExitNotFound, CodeGenNotFound,
			file+" is not a file the generators make from this model", "domainforge gen targets")
	}
	f := out.Files[i]
	res := TraceOut{File: f.Path, Target: f.Target, Sources: []TraceSource{}, Ranges: []TraceRange{}}
	var probs []contract.Problem
	if cur, err := files.ReadFile(f.Path); err != nil || !bytes.Equal(cur, f.Data) {
		res.Stale = true
		probs = append(probs, contract.Problem{Code: CodeGenTraceStale, Severity: contract.SeverityWarning, Location: f.Path,
			Message: f.Path + " is not what the model generates now (missing, stale or edited), so its lines may not be the ones traced",
			Hint:    "domainforge gen " + f.Target})
	}
	lines := strings.Split(string(f.Data), "\n")
	var src *gen.Source
	switch {
	case pointer != "":
		s, l, ok := f.Pointer(pointer)
		if !ok {
			return Result[TraceOut]{}, usage(CodeGenBadPlace, fmt.Sprintf("%s has no value at #%s", f.Path, pointer), "domainforge gen trace "+f.Path)
		}
		src, res.Line, res.Pointer = s, l, pointer
	case line > 0:
		ptr, s, ok := f.Line(line)
		if !ok {
			return Result[TraceOut]{}, usage(CodeGenBadPlace, fmt.Sprintf("%s has %d lines, not %d", f.Path, f.Lines(), line), "domainforge gen trace "+f.Path)
		}
		src, res.Line, res.Pointer = s, line, ptr
	default:
		for n := 1; n <= f.Lines(); n++ {
			_, s, _ := f.Line(n)
			if k := len(res.Ranges); k > 0 && res.Ranges[k-1].URI == s.URI && res.Ranges[k-1].Label == s.Label {
				res.Ranges[k-1].To = n
				continue
			}
			res.Ranges = append(res.Ranges, TraceRange{From: n, To: n, Kind: s.Kind, Label: s.Label, URI: s.URI, File: s.File, Line: s.Line})
		}
	}
	if res.Line > 0 && res.Line <= len(lines) {
		res.Text = lines[res.Line-1]
	}
	for _, s := range src.Chain() {
		res.Sources = append(res.Sources, TraceSource{Kind: s.Kind, Label: s.Label, URI: s.URI, File: s.File, Line: s.Line})
	}
	next := []string{}
	if len(res.Sources) > 0 && res.Sources[0].Kind != "project" {
		next = append(next, "domainforge "+showCommand(res.Sources[0]))
	}
	return Result[TraceOut]{Data: res, Problems: probs, Next: next}, nil
}

// showCommand is the command that shows a traced element.
func showCommand(s TraceSource) string {
	name := strings.TrimPrefix(s.Label, s.Kind+" ")
	switch s.Kind {
	case "context", "object":
		return s.Kind + " show " + quote(name)
	case "field":
		return "object show " + quote(name[:strings.LastIndexByte(name, '.')])
	case "machine", "state", "transition":
		m, _, _ := strings.Cut(name, "/")
		return "machine show " + quote(m)
	case "rule":
		return "rule show " + quote(name)
	case "flow", "step":
		f, _, _ := strings.Cut(name, "/")
		return "flow show " + quote(f)
	}
	return "export"
}

// generatedFiles are the files the manifest lists, and the manifest.
func generatedFiles(files Files, man *gen.Manifest) []string {
	out := []string{}
	if man != nil {
		for _, e := range man.Files {
			out = append(out, e.Path)
		}
	}
	if _, err := fs.Stat(files, gen.ManifestFile); err == nil {
		out = append(out, gen.ManifestFile)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// genGate is validation as generation sees it: an import that does not
// load here (import.unavailable included) and a stale pin (import.changed)
// are errors, so no output is written from a model this machine cannot
// read in full, nor from imports other than the pinned ones.
func genGate(probs []contract.Problem) []contract.Problem {
	for i := range probs {
		if probs[i].Code == model.CodeImportUnavailable || probs[i].Code == model.CodeImportChanged {
			probs[i].Severity = contract.SeverityError
		}
	}
	return probs
}

// genBlocked is gen.blocked when the model has errors (nil otherwise),
// naming its first error, and byImport when any of them is an import's (one
// that does not load or is not its pin): the check then reports it alone,
// since what a run here would write is not what the imports say.
func genBlocked(valid []contract.Problem) (blocked *contract.Problem, byImport bool) {
	n, _, _ := countSeverities(valid)
	if n == 0 {
		return nil, false
	}
	first := valid[slices.IndexFunc(valid, func(p contract.Problem) bool { return p.Severity == contract.SeverityError })]
	if i := slices.IndexFunc(valid, func(p contract.Problem) bool {
		return p.Severity == contract.SeverityError && strings.HasPrefix(p.Code, "import.")
	}); i >= 0 {
		first, byImport = valid[i], true
	}
	msg := fmt.Sprintf("the model has %d %s, so nothing was generated; the first: %s", n, textsafe.Plural(n, "error", "errors"), first.Message)
	return &contract.Problem{Code: CodeGenBlocked, Severity: contract.SeverityError, Message: msg,
		Location: first.Location, URI: first.URI, Hint: "domainforge validate"}, byImport
}
