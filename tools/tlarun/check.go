package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// runner is one tla:check: its settings and its work directory, which
// holds a directory per project (PROJECT/gen/tla) and one per run.
type runner struct {
	root, expect, jar string
	checker, scope    string
	pool              int // TLA_JOBS
	xmx               string
	goWorkers         string   // TLA_GO_WORKERS, or auto
	goCheck           []string // the Go checker's argv (TLA_GO_CHECKER split on blanks, as the shell did)
	java              []string // java's argv before its options
	work              string
	env               []string // the children's environment
	actual            string   // TLA_ACTUAL
	updating          bool     // TLA_UPDATE=1: rewrite the expect file (update.go)
	reasons           string   // TLA_REASONS
	times             bool     // TLA_TIMES=1: print every run's time
	timeout           time.Duration
	stderr            io.Writer
}

// runArgs is one checker run: a one-check copy of a .cfg in dir.
type runArgs struct {
	dir, cfg, tag, module string
	check, kind           string // "" for a .cfg with no check
	tlcWorkers, goWorkers string
	jvm                   []string          // -Xmx, or none
	label                 string            // project/file.cfg, as TLA_RUN_LABEL
	took                  *[2]time.Duration // when set, TLC's and the Go checker's time
}

// result prints a run's result as scripts/tla-expect.txt has it after the
// .cfg: "holds NAME states=N", "violated NAME states=N depth=D" for an
// invariant (states=- when an initial state violates it), "violated NAME
// states=N" for a property, and "finishes - states=N" for a .cfg with no
// check.
func result(verdict, name, kind, states, depth string) string {
	switch verdict {
	case "holds":
		return "holds " + name + " states=" + states
	case "finishes":
		return "finishes - states=" + states
	}
	if kind == "INVARIANT" {
		return "violated " + name + " states=" + states + " depth=" + depth
	}
	return "violated " + name + " states=" + states
}

var (
	tlcStats     = regexp.MustCompile(`^[0-9]+ states generated, ([0-9]+) distinct states found, ([0-9]+) states left on queue\.$`)
	tlcInitial   = regexp.MustCompile(`^Error: Invariant [A-Za-z0-9_]+ is violated by the initial state:$`)
	tlcViolInv   = regexp.MustCompile(`^Error: Invariant ([A-Za-z0-9_]*) is violated.*$`)
	tlcViolProp  = regexp.MustCompile(`^Error: Temporal property ([A-Za-z0-9_]*) was violated\.$`)
	tlcExpected  = regexp.MustCompile(`^Error: (Invariant [A-Za-z0-9_]+ is violated( by the initial state:|\.)|Temporal property [A-Za-z0-9_]+ was violated\.|The behavior up to this point is:|The following behavior constitutes a counter-example:)$`)
	tlcState     = regexp.MustCompile(`^State ([0-9]+): .*$`)
	tlcTraceLine = regexp.MustCompile(`^(/\\| |State [0-9])`)
)

func lines(out []byte) []string {
	s := strings.TrimSuffix(string(out), "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

// parseTLC reads TLC's output of one run: it passes when TLC reports that
// check violated, or no violation and its whole state space explored, over
// at least one state (a run with no initial state checks nothing); one
// that stops on any other name is never a "holds". Why a run fails goes
// to errw.
func parseTLC(out []byte, tag, check, kind string, errw io.Writer) (string, bool) {
	ls := lines(out)
	var stats []string
	initial := false
	var names []string
	for _, l := range ls {
		if m := tlcStats.FindStringSubmatch(l); m != nil {
			stats = m[1:]
		}
		if m := tlcViolInv.FindStringSubmatch(l); m != nil && m[1] != "" {
			names = append(names, m[1])
		} else if m := tlcViolProp.FindStringSubmatch(l); m != nil && m[1] != "" {
			names = append(names, m[1])
		}
	}
	// An invariant violated by an initial state stops before any count:
	// that state is the one explored, and TLC reports no count (states=-).
	if stats == nil && slices.ContainsFunc(ls, tlcInitial.MatchString) {
		stats, initial = []string{"1", "1"}, true
	}
	slices.Sort(names)
	names = slices.Compact(names)
	var other []string
	for _, n := range names {
		if n != check {
			other = append(other, n)
		}
	}
	if len(other) > 0 {
		say(errw, "%s stopped on another check than %s: %s ", tag, or(check, "none"), strings.Join(other, " "))
		return "", false
	}
	states := 0
	if stats != nil {
		states, _ = strconv.Atoi(stats[0])
	}
	if stats == nil || states < 1 || (stats[1] != "0" && len(names) == 0) {
		say(errw, "%s did not finish over a state (a parse error, a false ASSUME, an empty domain, a TLC error or a timeout):", tag)
		unfinished(ls, errw)
		return "", false
	}
	if !noOtherError(ls, tag, errw) {
		return "", false
	}
	st := strconv.Itoa(states)
	if initial {
		st = "-"
	}
	switch {
	case check == "":
		return result("finishes", "", "", st, ""), true
	case len(names) > 0:
		// The trace's length: its last "State N:".
		depth := "?"
		for _, l := range ls {
			if m := tlcState.FindStringSubmatch(l); m != nil {
				depth = m[1]
			}
		}
		if initial {
			depth = "1"
		}
		return result("violated", check, kind, st, depth), true
	}
	return result("holds", check, kind, st, ""), true
}

// unfinished prints the last 40 lines of a run's output that are not a
// trace's.
func unfinished(ls []string, errw io.Writer) {
	var keep []string
	for _, l := range ls {
		if !tlcTraceLine.MatchString(l) {
			keep = append(keep, l)
		}
	}
	for _, l := range keep[max(0, len(keep)-40):] {
		fmt.Fprintln(errw, l)
	}
}

// noOtherError reports whether TLC's only errors are a violation's.
func noOtherError(ls []string, tag string, errw io.Writer) bool {
	var odd []string
	for _, l := range ls {
		if strings.HasPrefix(l, "Error:") && !tlcExpected.MatchString(l) {
			odd = append(odd, l)
		}
	}
	if len(odd) == 0 {
		return true
	}
	say(errw, "%s: TLC reported an error:", tag)
	slices.Sort(odd)
	for _, l := range slices.Compact(odd) {
		fmt.Fprintln(errw, l)
	}
	return false
}

// parseGo reads the Go checker's run (docs/tla-checking.md, The Go
// checker): its last line of JSON on stdout and its exit code, 0 for
// holds and 1 for violated.
func parseGo(stdout, stderr []byte, rc int, tag, check, kind string, errw io.Writer) (string, bool) {
	var line string
	for _, l := range lines(stdout) {
		if strings.HasPrefix(l, "{") {
			line = l
		}
	}
	var obj map[string]json.RawMessage
	_ = json.Unmarshal([]byte(line), &obj)
	field := func(k string) string {
		raw, ok := obj[k]
		if !ok {
			return ""
		}
		var s string
		if string(raw) != "null" && json.Unmarshal(raw, &s) == nil {
			return s
		}
		return string(raw)
	}
	gresult, gcheck, gstates, gdepth := field("result"), field("check"), field("distinct_states"), field("depth")
	if gstates == "null" {
		gstates = "-"
	}
	if !(gresult == "holds" && rc == 0 || gresult == "violated" && rc == 1) {
		say(errw, "%s: the Go checker failed (exit %d, result %s):", tag, rc, or(gresult, "none"))
		for _, o := range []struct {
			name string
			data []byte
		}{{"stdout", stdout}, {"stderr", stderr}} {
			fmt.Fprintf(errw, "==> %s <==\n", o.name)
			ls := lines(o.data)
			for _, l := range ls[max(0, len(ls)-20):] {
				fmt.Fprintln(errw, l)
			}
		}
		return "", false
	}
	if gresult == "violated" && gcheck != check {
		say(errw, "%s: the Go checker stopped on another check than %s: %s", tag, or(check, "none"), gcheck)
		return "", false
	}
	if gstates == "" || strings.Trim(gstates, "0123456789-") != "" {
		say(errw, "%s: the Go checker's distinct_states is not a number: %s", tag, line)
		return "", false
	}
	switch {
	case check == "":
		return result("finishes", "", "", gstates, ""), true
	case gresult == "violated":
		return result("violated", check, kind, gstates, or(gdepth, "?")), true
	}
	return result("holds", check, kind, gstates, ""), true
}

// exitCode is a finished command's exit code: 124 for a run its deadline
// stopped (as timeout(1)), -1 when it did not start.
func exitCode(ctx context.Context, err error) int {
	if err == nil {
		return 0
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return 124
	}
	if ee, ok := errors.AsType[*exec.ExitError](err); ok {
		return ee.ExitCode()
	}
	return -1
}

// tlc runs one configuration through TLC, on a -metadir of its own (the
// self-test's two runs share a directory). TLC writes
// its trace module (*_TTrace_<seconds>.tla) into the run's directory,
// which is why every run has a copy of its own: -noGenerateSpecTE changes
// the count TLC reports at a violation, and with -teSpecOutDir TLC 1.8.0
// fails writing the trace.
func (r *runner) tlc(ctx context.Context, x runArgs, errw io.Writer) (string, bool) {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	args := append(slices.Clip(r.java[1:]), "-XX:+UseParallelGC")
	args = append(args, x.jvm...)
	args = append(args, "-cp", r.jar, "tlc2.TLC", "-config", x.cfg, "-workers", x.tlcWorkers,
		"-metadir", filepath.Join(x.dir, ".tlc-meta-"+x.cfg), "-cleanup", x.module+".tla")
	cmd := r.command(ctx, x.dir, r.java[0], args...)
	cmd.Env = append(cmd.Env, "TLA_RUN_LABEL="+x.label)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	_ = cmd.Run()
	return parseTLC(out.Bytes(), x.tag, x.check, x.kind, errw)
}

// gocheck runs one configuration through the Go checker in the module's
// directory: `tlacheck -config FILE.cfg -workers N FILE.tla`.
func (r *runner) gocheck(ctx context.Context, x runArgs, errw io.Writer) (string, bool) {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	args := append(slices.Clip(r.goCheck[1:]), "-config", x.cfg, "-workers", x.goWorkers, x.module+".tla")
	cmd := r.command(ctx, x.dir, r.goCheck[0], args...)
	cmd.Env = append(cmd.Env, "TLA_RUN_LABEL="+x.label)
	var out, serr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &serr
	rc := exitCode(ctx, cmd.Run())
	return parseGo(out.Bytes(), serr.Bytes(), rc, x.tag, x.check, x.kind, errw)
}

// orderFree masks what depends on the checker's successor order: a
// violated invariant's states= (how many distinct states its BFS had found
// when it stopped), never states=- (an initial state) nor any other count.
var orderFreeRe = regexp.MustCompile(`^((?:.* )?)(violated [A-Za-z0-9_]* )states=[0-9]+ depth=`)

func orderFree(line string) string {
	return orderFreeRe.ReplaceAllString(line, "${1}${2}states=* depth=")
}

// checkRun runs x through the checker TLA_CHECKER names; with both, TLC's
// and the Go checker's results must be equal but for a violated
// invariant's partial count, which is returned in partial when it differs.
func (r *runner) checkRun(ctx context.Context, x runArgs, errw io.Writer) (res, partial string, ok bool) {
	tlc := func() (string, bool) {
		start := time.Now()
		defer func() {
			if x.took != nil {
				x.took[0] = time.Since(start)
			}
		}()
		return r.tlc(ctx, x, errw)
	}
	gocheck := func() (string, bool) {
		start := time.Now()
		defer func() {
			if x.took != nil {
				x.took[1] = time.Since(start)
			}
		}()
		return r.gocheck(ctx, x, errw)
	}
	switch r.checker {
	case "tlc":
		res, ok = tlc()
		return res, "", ok
	case "go":
		res, ok = gocheck()
		return res, "", ok
	}
	tres, ok := tlc()
	if !ok {
		return "", "", false
	}
	gres, ok := gocheck()
	if !ok {
		return "", "", false
	}
	if orderFree(tres) != orderFree(gres) {
		say(errw, "%s: TLC and the Go checker disagree: TLC %q, Go %q", x.tag, tres, gres)
		return "", "", false
	}
	if tres != gres {
		partial = fmt.Sprintf("%s: TLC %s, Go %s", x.tag, tres, gres)
	}
	return tres, partial, true
}

var (
	checkLineAny  = regexp.MustCompile(`^[[:space:]]*(INVARIANTS?|PROPERTY|PROPERTIES)([[:space:]]|$)`)
	checkLineOne  = regexp.MustCompile(`^(INVARIANT|PROPERTY) [A-Za-z0-9_]+$`)
	checkLineRead = regexp.MustCompile(`^(INVARIANT|PROPERTY) ([A-Za-z0-9_]*)$`)
)

type cfgCheck struct{ kind, name string }

// checksOf reads a .cfg's checks and fails on a check line it does not
// read (INVARIANTS, several names on a line, a keyword alone with its
// names below): left in a one-check copy, TLC would check it too, and a
// run could stop on it.
func checksOf(path string, errw io.Writer) ([]cfgCheck, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		say(errw, "%v", err)
		return nil, false
	}
	var bad []string
	var checks []cfgCheck
	for _, l := range lines(data) {
		if checkLineAny.MatchString(l) && !checkLineOne.MatchString(l) {
			bad = append(bad, l)
		}
		if m := checkLineRead.FindStringSubmatch(l); m != nil {
			checks = append(checks, cfgCheck{m[1], m[2]})
		}
	}
	if len(bad) > 0 {
		say(errw, "%s: a check line this script does not read (one INVARIANT or PROPERTY and one name a line): %s", path, strings.Join(bad, "\n"))
		return nil, false
	}
	return checks, true
}

// oneCheck is a .cfg with its check lines left out and the one check after
// its SPECIFICATION Spec line.
func oneCheck(cfg []byte, c cfgCheck) []byte {
	var b strings.Builder
	for _, l := range lines(cfg) {
		if strings.HasPrefix(l, "INVARIANT ") || strings.HasPrefix(l, "PROPERTY ") {
			continue
		}
		b.WriteString(l)
		b.WriteByte('\n')
		if l == "SPECIFICATION Spec" {
			b.WriteString(c.kind + " " + c.name + "\n")
		}
	}
	return []byte(b.String())
}

// selfTest checks the parsers on scripts/testdata/tla/Vac*: a check line
// they do not read is refused, and a run that stops on another invariant
// than its own fails rather than reading as "holds".
func (r *runner) selfTest(ctx context.Context) bool {
	vac := filepath.Join(r.work, "vac")
	if err := copyGlob(filepath.Join(r.root, "scripts", "testdata", "tla", "Vac*"), vac); err != nil {
		say(r.stderr, "%v", err)
		return false
	}
	if _, ok := checksOf(filepath.Join(vac, "Vac.cfg"), io.Discard); ok {
		say(r.stderr, "self-test: Vac.cfg's INVARIANTS line was read as checks")
		return false
	}
	other := runArgs{dir: vac, cfg: "Vac.other.cfg", tag: "vac/Vac.other", module: "Vac", check: "Holds", kind: "INVARIANT", tlcWorkers: "1", goWorkers: r.goWorkers}
	holds := other
	holds.cfg, holds.tag = "Vac.holds.cfg", "vac/Vac.holds"
	if r.checker != "tlc" {
		if _, ok := r.gocheck(ctx, other, io.Discard); ok {
			say(r.stderr, "self-test: a Go checker run of Holds that stopped on Breaks passed")
			return false
		}
		if _, ok := r.gocheck(ctx, holds, r.stderr); !ok {
			say(r.stderr, "self-test: the Go checker's run of Vac's Holds alone did not pass")
			return false
		}
	}
	if r.checker != "go" {
		if _, ok := r.tlc(ctx, other, io.Discard); ok {
			say(r.stderr, "self-test: a run of Holds that stopped on Breaks passed")
			return false
		}
		if _, ok := r.tlc(ctx, holds, r.stderr); !ok {
			say(r.stderr, "self-test: Vac's Holds alone did not pass")
			return false
		}
	}
	return true
}
