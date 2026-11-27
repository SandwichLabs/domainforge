package main

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/SandwichLabs/domainforge/internal/diff"
)

// job is one line of the job list: a run of one check of one .cfg (or of
// a .cfg with no check). all marks a hand-written spec's whole state
// space, run on every core after the pool, one at a time.
type job struct {
	all                bool
	dir, one, module   string
	kind, check, label string
}

// outcome is a job's result, kept apart so they are reported in the job
// list's order whatever order the runs end in.
type outcome struct {
	res, partial string
	ok           bool
	err          bytes.Buffer
	tag          string           // the run, as its messages name it
	took         [2]time.Duration // TLC's and the Go checker's time
}

// jobs lists every run of the projects: one per check of each .cfg (TLC
// reports one violated invariant per state, so checked together, one can
// hide another), writing the one-check copies beside the .cfg. A .cfg with
// a check line checksOf does not read fails the whole check (false), after
// the rest are listed.
func (r *runner) jobs(projects []string) ([]job, bool) {
	expect, _ := os.ReadFile(r.expect)
	expectLines := lines(expect)
	ok := true
	var js []job
	for _, p := range projects {
		cfgs, _ := filepath.Glob(filepath.Join(r.work, p, "gen", "tla", "*.cfg"))
		slices.Sort(cfgs)
		for _, cfg := range cfgs {
			dir, name := filepath.Dir(cfg), filepath.Base(cfg)
			module, _, _ := strings.Cut(name, ".")
			label := p + "/" + name
			if !inScope(label, r.scope) {
				continue
			}
			checks, good := checksOf(cfg, r.stderr)
			if !good {
				ok = false
				continue
			}
			if len(checks) == 0 {
				js = append(js, job{dir: dir, one: name, module: module, label: label})
				continue
			}
			text, err := os.ReadFile(cfg)
			if err != nil {
				say(r.stderr, "%v", err)
				ok = false
				continue
			}
			for _, c := range checks {
				one := name + "." + c.name + ".cfg"
				if err := os.WriteFile(filepath.Join(dir, one), oneCheck(text, c), 0o644); err != nil {
					say(r.stderr, "%v", err)
					ok = false
					continue
				}
				// The hand-written specs' state spaces are millions of
				// states: a check the file lists as holding explores all of
				// it on every core (the distinct-state count of a whole state
				// space does not depend on the workers), one listed violated
				// on one worker.
				all := p == "specs" && !slices.ContainsFunc(expectLines, func(l string) bool {
					rest, found := strings.CutPrefix(l, label+" violated "+c.name)
					return found && (rest == "" || rest[0] == ' ')
				})
				js = append(js, job{all: all, dir: dir, one: one, module: module, kind: c.kind, check: c.name, label: label})
			}
		}
	}
	return js, ok
}

// runJob runs one job in a copy of its module's directory (the modules,
// since a module EXTENDS others beside it, and its one-check .cfg), under
// a random name in the work directory, removed after.
func (r *runner) runJob(ctx context.Context, n int, j job, o *outcome) {
	base := filepath.Join(r.work, "run")
	dir, err := os.MkdirTemp(base, fmt.Sprintf("%d-", n))
	if err != nil {
		say(&o.err, "%v", err)
		return
	}
	defer os.RemoveAll(dir)
	if err := copyGlob(filepath.Join(j.dir, "*.tla"), dir); err != nil {
		say(&o.err, "%v", err)
		return
	}
	if err := copyFile(filepath.Join(j.dir, j.one), filepath.Join(dir, j.one)); err != nil {
		say(&o.err, "%v", err)
		return
	}
	x := runArgs{dir: dir, cfg: j.one, tag: j.label, module: j.module, check: j.check, kind: j.kind, label: j.label, took: &o.took}
	if j.check != "" {
		x.tag = j.label + " " + j.check
	}
	o.tag = x.tag
	if j.all {
		x.tlcWorkers, x.goWorkers = "auto", r.goWorkers
	} else {
		// One worker: TLC's counts at a violation, and its traces, depend on
		// how many workers explore, so the file's counts are one worker's.
		// A pooled Go checker run keeps every core (TLA_GO_WORKERS): its
		// results do not depend on it.
		x.tlcWorkers, x.goWorkers, x.jvm = "1", r.goWorkers, []string{"-Xmx" + r.xmx}
	}
	res, partial, ok := r.checkRun(ctx, x, &o.err)
	if ok {
		o.res, o.partial, o.ok = j.label+" "+res, partial, true
	}
}

// checkAll lists the projects' runs, runs them (the one-worker runs
// r.pool at a time, then the all-core ones alone), and compares what they
// found with the expect file. It prints the summary on stdout and returns
// the exit code.
func (r *runner) checkAll(ctx context.Context, projects []string, stdout io.Writer) int {
	js, ok := r.jobs(projects)
	if err := os.MkdirAll(filepath.Join(r.work, "run"), 0o755); err != nil {
		say(r.stderr, "%v", err)
		return 1
	}
	outs := make([]outcome, len(js))
	sem := make(chan struct{}, r.pool)
	var wg sync.WaitGroup
	for i, j := range js {
		if j.all {
			continue
		}
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
		}
		if ctx.Err() != nil {
			break
		}
		wg.Go(func() {
			defer func() { <-sem }()
			r.runJob(ctx, i+1, j, &outs[i])
		})
	}
	wg.Wait()
	for i, j := range js {
		if j.all && ctx.Err() == nil {
			r.runJob(ctx, i+1, j, &outs[i])
		}
	}
	if ctx.Err() != nil {
		return 130
	}

	// Collect in the job list's order, so what is printed does not depend
	// on which run finished first.
	var actual, partials []string
	for i := range outs {
		o := &outs[i]
		_, _ = r.stderr.Write(o.err.Bytes())
		if o.ok {
			actual = append(actual, o.res)
		} else {
			ok = false
		}
		if o.partial != "" {
			partials = append(partials, o.partial)
		}
	}
	if r.times {
		r.printTimes(outs)
	}
	slices.Sort(actual)
	actual = slices.Compact(actual)
	ok = r.writeActual(actual) && ok
	if r.updating {
		return r.update(actual, ok, stdout)
	}
	data, err := os.ReadFile(r.expect)
	if err != nil {
		say(r.stderr, "%v", err)
		return 1
	}
	expected := scoped(normalizeExpect(data), r.scope)
	// The Go checker alone answers for the order-free numbers only; TLC
	// (tlc, and both, whose result is TLC's) for every number.
	ecmp, acmp := expected, actual
	if r.checker == "go" {
		ecmp, acmp = mapLines(expected, orderFree), mapLines(actual, orderFree)
	}
	if d := diff.Compute("scripts/tla-expect.txt", "found", []byte(joinLines(ecmp)), []byte(joinLines(acmp))); !d.Empty() {
		say(r.stderr, "what the runs report is not scripts/tla-expect.txt (- listed, + found; the verdict and the counts must both match):")
		_, _ = io.WriteString(r.stderr, d.Unified())
		ok = false
	}
	if !ok {
		return 1
	}
	var by string
	switch r.checker {
	case "tlc":
		by = "TLC"
	case "go":
		by = "the Go checker (a violated invariant's states= not compared)"
	default:
		by = fmt.Sprintf("TLC and the Go checker, which agree on every verdict, whole-state-space count and depth (%d violated invariants' partial counts differ: recorded, not compared)", len(partials))
	}
	switch r.scope {
	case "G":
		by += ", scope G (the generated modules; docs/specs left out)"
	case "H":
		by += ", scope H (docs/specs only)"
	case "H-opfs":
		by += ", scope H-opfs (docs/specs: " + hOpfs + " only)"
	case "H-rest":
		by += ", scope H-rest (docs/specs but " + hOpfs + ")"
	}
	violated, holds := 0, 0
	for _, a := range actual {
		violated += btoi(strings.Contains(a, " violated "))
		holds += btoi(strings.Contains(a, " holds "))
	}
	fmt.Fprintf(stdout, "tla:check: %d checks violated and %d holding as listed, with their distinct-state counts, over %d runs by %s; every module parses and every run explores a state\n",
		violated, holds, len(js), by)
	return 0
}

// writeActual writes TLA_ACTUAL, if set.
func (r *runner) writeActual(actual []string) bool {
	if r.actual == "" {
		return true
	}
	if err := os.WriteFile(r.actual, []byte(joinLines(actual)), 0o644); err != nil {
		say(r.stderr, "TLA_ACTUAL: %v", err)
		return false
	}
	return true
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

func joinLines(ls []string) string {
	if len(ls) == 0 {
		return ""
	}
	return strings.Join(ls, "\n") + "\n"
}

func mapLines(ls []string, f func(string) string) []string {
	out := make([]string, len(ls))
	for i, l := range ls {
		out[i] = f(l)
	}
	return out
}

var (
	expectSkip    = regexp.MustCompile(`^\s*(#|$)`)
	expectComment = regexp.MustCompile(`[[:space:]]*#.*$`)
	expectBlanks  = regexp.MustCompile(`[[:space:]]+`)
)

// normalizeExpect is the expect file's lines, comments and blank lines
// left out, runs of blanks made one, sorted and unique (byte order).
func normalizeExpect(data []byte) []string {
	var out []string
	for _, l := range lines(data) {
		if expectSkip.MatchString(l) {
			continue
		}
		l = expectComment.ReplaceAllString(l, "")
		out = append(out, expectBlanks.ReplaceAllString(l, " "))
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// scoped keeps the lines of the scope (inScope): G leaves docs/specs
// (specs/) out, H keeps only them, H-opfs and H-rest a part of them.
func scoped(ls []string, scope string) []string {
	if scope == "all" {
		return ls
	}
	var out []string
	for _, l := range ls {
		if inScope(l, scope) {
			out = append(out, l)
		}
	}
	return out
}

// printTimes prints every run's time on stderr, slowest first, with each
// checker's share: what a gate near its limit spent it on (the gate's log
// keeps stderr).
func (r *runner) printTimes(outs []outcome) {
	type row struct {
		tag  string
		took [2]time.Duration
	}
	var rows []row
	var total time.Duration
	for _, o := range outs {
		if o.tag == "" {
			continue // never started (interrupted)
		}
		rows = append(rows, row{o.tag, o.took})
		total += o.took[0] + o.took[1]
	}
	slices.SortStableFunc(rows, func(a, b row) int {
		return cmp.Compare(b.took[0]+b.took[1], a.took[0]+a.took[1])
	})
	// Not say's prefix: gate.sh's note is the first "tla:check: " line,
	// which must stay the failure.
	fmt.Fprintf(r.stderr, "run times, slowest first (%d runs, %.1fs in all; TLC, the Go checker):\n", len(rows), total.Seconds())
	for _, x := range rows {
		fmt.Fprintf(r.stderr, "  %7.1fs  tlc %6.1fs  go %6.1fs  %s\n", (x.took[0] + x.took[1]).Seconds(), x.took[0].Seconds(), x.took[1].Seconds(), x.tag)
	}
}
