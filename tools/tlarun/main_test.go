package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestMain makes the test binary a stand-in checker when TLARUN_FAKE is
// set: TLC when its arguments name tlc2.TLC (the tool runs it as java),
// else the Go checker. It answers each run with the line FAKE_EXPECT
// lists for TLA_RUN_LABEL and the .cfg's check, after a random pause of
// 0 to 49 ms so runs end out of order. FAKE_LIE names one run
// ("project/file.cfg CHECK") it answers with one state more; FAKE_GO_LIE
// the same for the Go checker alone; FAKE_SLEEP a pause before answering;
// FAKE_VAC_LIE=1 makes the self-test's Vac.other read as holding.
func TestMain(m *testing.M) {
	if os.Getenv("TLARUN_FAKE") != "" {
		os.Exit(fake(os.Args[1:]))
	}
	os.Exit(m.Run())
}

func fake(args []string) int {
	tlc := slices.Contains(args, "tlc2.TLC")
	cfg := args[slices.Index(args, "-config")+1]
	if d, err := time.ParseDuration(os.Getenv("FAKE_SLEEP")); err == nil {
		time.Sleep(d)
	}
	time.Sleep(time.Duration(rand.IntN(50)) * time.Millisecond)
	data, err := os.ReadFile(cfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 3
	}
	check := ""
	for _, l := range lines(data) {
		if m := checkLineRead.FindStringSubmatch(l); m != nil {
			check = m[2]
			break
		}
	}
	var a answer
	if wd, _ := os.Getwd(); filepath.Base(wd) == "vac" {
		// The self-test's module: Vac.other stops on Breaks, Vac.holds holds.
		a = answer{verdict: "holds", states: "1", check: "Holds"}
		if cfg == "Vac.other.cfg" && os.Getenv("FAKE_VAC_LIE") == "" {
			a = answer{verdict: "violated", states: "-", depth: "1", check: "Breaks"}
		}
	} else if a, err = lookup(check, tlc); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 3
	}
	a.property = strings.Contains(string(data), "PROPERTY "+a.check+"\n")
	if tlc {
		a.printTLC()
		return 0
	}
	return a.printGo()
}

// answer is what the stand-in reports for a run.
type answer struct {
	verdict, states, depth, check string
	property                      bool
}

// lookup finds the run's line in FAKE_EXPECT, with FAKE_LIE's (or, for
// the Go checker, FAKE_GO_LIE's) state more.
func lookup(check string, tlc bool) (answer, error) {
	label := os.Getenv("TLA_RUN_LABEL")
	expect, err := os.ReadFile(os.Getenv("FAKE_EXPECT"))
	if err != nil {
		return answer{}, err
	}
	a := answer{check: check}
	for _, l := range normalizeExpect(expect) {
		f := strings.Fields(l)
		if f[0] != label || f[2] != or(check, "-") {
			continue
		}
		a.verdict = f[1]
		for _, kv := range f[3:] {
			k, v, _ := strings.Cut(kv, "=")
			switch k {
			case "states":
				a.states = v
			case "depth":
				a.depth = v
			}
		}
	}
	if a.verdict == "" {
		return a, fmt.Errorf("fake: no line for %s %s", label, or(check, "-"))
	}
	lie := label + " " + or(check, "-")
	if a.states != "-" && (os.Getenv("FAKE_LIE") == lie || !tlc && os.Getenv("FAKE_GO_LIE") == lie) {
		n, _ := strconv.Atoi(a.states)
		a.states = strconv.Itoa(n + 1)
	}
	return a, nil
}

// printTLC prints the answer as TLC's output.
func (a answer) printTLC() {
	stats := func(left int) {
		fmt.Printf("%s states generated, %s distinct states found, %d states left on queue.\n", or(a.states, "1"), a.states, left)
	}
	switch {
	case a.verdict == "violated" && a.states == "-":
		fmt.Printf("Error: Invariant %s is violated by the initial state:\n/\\ x = 0\n", a.check)
	case a.verdict == "violated" && a.property:
		fmt.Printf("Error: Temporal property %s was violated.\n", a.check)
		stats(0)
	case a.verdict == "violated":
		fmt.Printf("Error: Invariant %s is violated.\nError: The behavior up to this point is:\n", a.check)
		n, _ := strconv.Atoi(a.depth)
		for i := 1; i <= n; i++ {
			fmt.Printf("State %d: <Next line %d>\n/\\ x = %d\n", i, i, i)
		}
		stats(4)
	default:
		stats(0)
	}
}

// printGo prints the answer as tlacheck's line of JSON and returns its
// exit code.
func (a answer) printGo() int {
	js := func(s string) string {
		if s == "" || s == "-" {
			return "null"
		}
		return s
	}
	if a.verdict != "violated" {
		fmt.Printf(`{"result":"holds","check":%q,"distinct_states":%s,"depth":null}`+"\n", a.check, js(a.states))
		return 0
	}
	if a.property {
		a.depth = ""
	}
	fmt.Printf(`{"result":"violated","check":%q,"distinct_states":%s,"depth":%s}`+"\n", a.check, js(a.states), js(a.depth))
	return 1
}

// fixture writes three projects into work (checkout and spec of G, specs
// of H) and returns an expect file listing every check: violated
// witnesses, holding invariants, a violated property, an initial state, a
// .cfg with no check, and in specs a holding check (an all-core run) and
// a violated one.
func fixture(t *testing.T, work string) string {
	t.Helper()
	var exp strings.Builder
	exp.WriteString("# a header\n\n")
	write := func(project, file, text string) {
		dir := filepath.Join(work, project, "gen", "tla")
		require.NoError(t, os.MkdirAll(dir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, file), []byte(text), 0o644))
	}
	for _, p := range []string{"checkout", "spec"} {
		write(p, "A.tla", "---- MODULE A ----\nEXTENDS Helper\n====\n")
		write(p, "Helper.tla", "---- MODULE Helper ----\n====\n")
		write(p, "B.tla", "---- MODULE B ----\n====\n")
		cfg := "SPECIFICATION Spec\nCHECK_DEADLOCK FALSE\nINVARIANT TypeOK\n"
		fmt.Fprintf(&exp, "%s/A.cfg holds TypeOK states=100\n", p)
		for i := 1; i <= 6; i++ {
			cfg += fmt.Sprintf("INVARIANT Inv%d\n", i)
			fmt.Fprintf(&exp, "%s/A.cfg   holds Inv%d states=100   # why\n", p, i)
		}
		cfg += "PROPERTY Live\n"
		fmt.Fprintf(&exp, "%s/A.cfg violated Live states=100\n", p)
		write(p, "A.cfg", cfg)
		w := "SPECIFICATION Spec\n"
		for i := 1; i <= 8; i++ {
			w += fmt.Sprintf("INVARIANT Reachable_%d\n", i)
			if i == 1 {
				fmt.Fprintf(&exp, "%s/A.witness.cfg violated Reachable_1 states=- depth=1\n", p)
			} else {
				fmt.Fprintf(&exp, "%s/A.witness.cfg violated Reachable_%d states=%d depth=%d\n", p, i, i*10, i)
			}
		}
		write(p, "A.witness.cfg", w)
		write(p, "B.cfg", "SPECIFICATION Spec\n")
		fmt.Fprintf(&exp, "%s/B.cfg finishes - states=7\n", p)
	}
	write("specs", "S.tla", "---- MODULE S ----\n====\n")
	write("specs", "S.cfg", "SPECIFICATION Spec\nINVARIANT Safe\nINVARIANT Bad\n")
	exp.WriteString("specs/S.cfg holds Safe states=5000\nspecs/S.cfg violated Bad states=40 depth=3\n")
	path := filepath.Join(work, "expect.txt")
	require.NoError(t, os.WriteFile(path, []byte(exp.String()), 0o644))
	return path
}

var allProjects = []string{"checkout", "spec", "specs"}

// raceExit: a stand-in built with -race would otherwise sleep a second
// as it exits (the race runtime's atexit_sleep_ms).
const raceExit = "GORACE=atexit_sleep_ms=0"

// testRunner is a runner over fixture's projects whose checkers are the
// test binary.
func testRunner(t *testing.T, checker string, pool int, env ...string) (*runner, *bytes.Buffer) {
	t.Helper()
	work := t.TempDir()
	expect := fixture(t, work)
	root, err := filepath.Abs(filepath.Join("..", ".."))
	require.NoError(t, err)
	var stderr bytes.Buffer
	r := &runner{
		root: root, expect: expect, jar: "tla2tools.jar", checker: checker, scope: "all", pool: pool, xmx: "1g",
		goWorkers: "auto", goCheck: []string{os.Args[0]}, java: []string{os.Args[0]}, work: work,
		env:    append(childEnv(os.Environ(), work), append([]string{"TLARUN_FAKE=1", "FAKE_EXPECT=" + expect, raceExit}, env...)...),
		actual: filepath.Join(work, "actual.txt"), timeout: time.Minute, stderr: &stderr,
	}
	return r, &stderr
}

// The pool (tla-check.sh's scripts-test cases): one job and sixteen give
// the same results, the summary and TLA_ACTUAL alike, through each checker.
func TestCheckAll_ResultsDoNotDependOnJobs(t *testing.T) {
	for _, checker := range []string{"go", "tlc", "both"} {
		t.Run(checker, func(t *testing.T) {
			var outs, actuals []string
			for _, jobs := range []int{1, 16} {
				r, stderr := testRunner(t, checker, jobs)
				var stdout bytes.Buffer
				require.True(t, r.selfTest(t.Context()), stderr.String())
				code := r.checkAll(t.Context(), allProjects, &stdout)
				require.Equal(t, 0, code, stderr.String())
				assert.Empty(t, stderr.String())
				actual, err := os.ReadFile(r.actual)
				require.NoError(t, err)
				exp, err := os.ReadFile(r.expect)
				require.NoError(t, err)
				assert.Equal(t, joinLines(normalizeExpect(exp)), string(actual), "TLA_ACTUAL is the file's format")
				outs, actuals = append(outs, stdout.String()), append(actuals, string(actual))
				left, err := os.ReadDir(filepath.Join(r.work, "run"))
				require.NoError(t, err)
				assert.Empty(t, left, "every run's copy is removed")
			}
			assert.Equal(t, outs[0], outs[1])
			assert.Equal(t, actuals[0], actuals[1])
			assert.Contains(t, outs[0], "tla:check: 19 checks violated and 15 holding as listed, with their distinct-state counts, over 36 runs by ")
		})
	}
}

// A wrong count fails with the same report at one job and sixteen, and
// the report names the wrong run.
func TestCheckAll_ALieFailsTheSameAtAnyJobs(t *testing.T) {
	for _, checker := range []string{"go", "tlc"} {
		t.Run(checker, func(t *testing.T) {
			var reports []string
			for _, jobs := range []int{16, 1} {
				r, stderr := testRunner(t, checker, jobs, "FAKE_LIE=checkout/A.cfg Inv3")
				var stdout bytes.Buffer
				assert.Equal(t, 1, r.checkAll(t.Context(), allProjects, &stdout))
				assert.Empty(t, stdout.String())
				reports = append(reports, stderr.String())
			}
			assert.Equal(t, reports[0], reports[1])
			assert.Contains(t, reports[0], "\n-checkout/A.cfg holds Inv3 states=100\n+checkout/A.cfg holds Inv3 states=101\n")
			assert.True(t, strings.HasPrefix(reports[0], "tla:check: what the runs report is not scripts/tla-expect.txt"), reports[0])
		})
	}
}

// What the Go checker must match: a violated invariant's partial count is
// not compared for it (recorded under both), every other number is.
func TestCheckAll_OrderFreeNumbers(t *testing.T) {
	for _, tc := range []struct {
		name, checker, lie string
		code               int
		out, err           string
	}{
		{"go: a partial count", "go", "FAKE_LIE=checkout/A.witness.cfg Reachable_4", 0, "over 36 runs by the Go checker (a violated invariant's states= not compared); every", ""},
		{"go: a whole state space", "go", "FAKE_LIE=checkout/A.cfg Live", 1, "", "+checkout/A.cfg violated Live states=101\n"},
		{"both: a partial count", "both", "FAKE_GO_LIE=spec/A.witness.cfg Reachable_4", 0, "(1 violated invariants' partial counts differ: recorded, not compared)", ""},
		{"both: a holding count", "both", "FAKE_GO_LIE=spec/A.cfg TypeOK", 1, "", `tla:check: spec/A.cfg TypeOK: TLC and the Go checker disagree: TLC "holds TypeOK states=100", Go "holds TypeOK states=101"`},
		{"both: the initial state", "both", "FAKE_GO_LIE=spec/A.witness.cfg Reachable_1", 0, "(0 violated invariants'", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, stderr := testRunner(t, tc.checker, 8, tc.lie)
			var stdout bytes.Buffer
			assert.Equal(t, tc.code, r.checkAll(t.Context(), allProjects, &stdout), stderr.String())
			assert.Contains(t, stdout.String(), tc.out)
			assert.Contains(t, stderr.String(), tc.err)
		})
	}
}

// The scopes compare only their own lines.
func TestCheckAll_Scope(t *testing.T) {
	for _, tc := range []struct {
		scope    string
		projects []string
		out      string
	}{
		{"G", []string{"checkout", "spec"}, "18 checks violated and 14 holding as listed, with their distinct-state counts, over 34 runs by the Go checker (a violated invariant's states= not compared), scope G (the generated modules; docs/specs left out);"},
		{"H", []string{"specs"}, "1 checks violated and 1 holding as listed, with their distinct-state counts, over 2 runs by the Go checker (a violated invariant's states= not compared), scope H (docs/specs only);"},
		{"H-rest", []string{"specs"}, "1 checks violated and 1 holding as listed, with their distinct-state counts, over 2 runs by the Go checker (a violated invariant's states= not compared), scope H-rest (docs/specs but OpfsProjects.cfg);"},
		{"H-opfs", []string{"specs"}, "0 checks violated and 0 holding as listed, with their distinct-state counts, over 0 runs by the Go checker (a violated invariant's states= not compared), scope H-opfs (docs/specs: OpfsProjects.cfg only);"},
	} {
		t.Run(tc.scope, func(t *testing.T) {
			r, stderr := testRunner(t, "go", 4)
			r.scope = tc.scope
			var stdout bytes.Buffer
			require.Equal(t, 0, r.checkAll(t.Context(), tc.projects, &stdout), stderr.String())
			assert.Contains(t, stdout.String(), tc.out)
		})
	}
}

// TLA_TIMES=1 prints one time line a run, each checker's share named;
// without it nothing (the other tests compare stderr whole).
func TestCheckAll_Times(t *testing.T) {
	r, stderr := testRunner(t, "both", 4)
	r.times, r.scope = true, "H"
	var stdout bytes.Buffer
	require.Equal(t, 0, r.checkAll(t.Context(), []string{"specs"}, &stdout), stderr.String())
	assert.Contains(t, stderr.String(), "run times, slowest first (2 runs, ")
	assert.Equal(t, 2, strings.Count(stderr.String(), "  tlc "), stderr.String())
	assert.Contains(t, stderr.String(), "  specs/S.cfg Safe\n")
	assert.Contains(t, stderr.String(), "  specs/S.cfg Bad\n")
	assert.NotContains(t, stderr.String(), "tla:check: run times", "gate.sh's note takes the first tla:check: line")
}

// A run past its deadline fails as one that did not finish (TLC) or a Go
// checker that failed (exit 124), and an interrupted check is 130.
func TestCheckAll_TimeoutAndInterrupt(t *testing.T) {
	for _, tc := range []struct{ checker, want string }{
		{"tlc", "tla:check: specs/S.cfg Safe did not finish over a state"},
		{"go", "tla:check: specs/S.cfg Safe: the Go checker failed (exit 124, result none):"},
	} {
		t.Run(tc.checker, func(t *testing.T) {
			r, stderr := testRunner(t, tc.checker, 4, "FAKE_SLEEP=5s")
			r.timeout = 200 * time.Millisecond
			var stdout bytes.Buffer
			assert.Equal(t, 1, r.checkAll(t.Context(), []string{"specs"}, &stdout))
			assert.Contains(t, stderr.String(), tc.want)
		})
	}
	r, _ := testRunner(t, "go", 2, "FAKE_SLEEP=5s")
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(300*time.Millisecond, cancel)
	var stdout bytes.Buffer
	assert.Equal(t, 130, r.checkAll(ctx, allProjects, &stdout))
	assert.Empty(t, stdout.String())
}

// A .cfg with a check line the parser does not read fails the check.
func TestCheckAll_UnreadCheckLine(t *testing.T) {
	r, stderr := testRunner(t, "go", 4)
	require.NoError(t, os.WriteFile(filepath.Join(r.work, "specs", "gen", "tla", "T.cfg"), []byte("SPECIFICATION Spec\nINVARIANTS A B\n"), 0o644))
	var stdout bytes.Buffer
	assert.Equal(t, 1, r.checkAll(t.Context(), []string{"specs"}, &stdout))
	assert.Contains(t, stderr.String(), "T.cfg: a check line this script does not read (one INVARIANT or PROPERTY and one name a line): INVARIANTS A B")
}

// The self-test (scripts/testdata/tla/Vac*): a checker that reads a run
// stopping on another invariant as a pass fails it.
func TestSelfTest(t *testing.T) {
	for _, tc := range []struct {
		checker, env, want string
	}{
		{"go", "", ""},
		{"tlc", "", ""},
		{"both", "", ""},
		{"go", "FAKE_VAC_LIE=1", "tla:check: self-test: a Go checker run of Holds that stopped on Breaks passed"},
		{"tlc", "FAKE_VAC_LIE=1", "tla:check: self-test: a run of Holds that stopped on Breaks passed"},
	} {
		t.Run(tc.checker+tc.env, func(t *testing.T) {
			r, stderr := testRunner(t, tc.checker, 1, tc.env)
			assert.Equal(t, tc.want == "", r.selfTest(t.Context()))
			assert.Equal(t, tc.want, strings.TrimSuffix(stderr.String(), "\n"))
		})
	}
}

func TestParseTLC(t *testing.T) {
	stats := func(s, left int) string {
		return fmt.Sprintf("%d states generated, %d distinct states found, %d states left on queue.\n", s*2, s, left)
	}
	for _, tc := range []struct {
		name, out, check, kind string
		want, err              string
	}{
		{"holds", "Model checking completed. No error has been found.\n" + stats(864, 0), "TypeOK", "INVARIANT", "holds TypeOK states=864", ""},
		{"finishes", stats(7, 0), "", "", "finishes - states=7", ""},
		{"violated invariant", "Error: Invariant R is violated.\nError: The behavior up to this point is:\nState 1: <Initial predicate>\n/\\ x = 0\nState 2: <A line 3>\n/\\ x = 1\n" + stats(433, 9), "R", "INVARIANT", "violated R states=433 depth=2", ""},
		{"initial state", "Error: Invariant R is violated by the initial state:\n/\\ x = 0\n", "R", "INVARIANT", "violated R states=- depth=1", ""},
		{"violated property", "Error: Temporal property Live was violated.\nError: The following behavior constitutes a counter-example:\nState 1: <x>\n" + stats(50, 0), "Live", "PROPERTY", "violated Live states=50", ""},
		{"another check", "Error: Invariant Breaks is violated by the initial state:\n", "Holds", "INVARIANT", "", "tla:check: T stopped on another check than Holds: Breaks \n"},
		{"another check, none named", "Error: Invariant Breaks is violated.\n" + stats(3, 1), "", "", "", "tla:check: T stopped on another check than none: Breaks \n"},
		{"left on the queue", stats(10, 4), "Holds", "INVARIANT", "", "tla:check: T did not finish over a state"},
		{"no state", stats(0, 0), "Holds", "INVARIANT", "", "did not finish over a state"},
		{"no count", "Parsing file X.tla\nSemantic errors:\n", "Holds", "INVARIANT", "", "did not finish over a state (a parse error, a false ASSUME, an empty domain, a TLC error or a timeout):\nParsing file X.tla\nSemantic errors:\n"},
		{"another error", "Error: Assumption line 4 is false.\n" + stats(1, 0), "Holds", "INVARIANT", "", "tla:check: T: TLC reported an error:\nError: Assumption line 4 is false.\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var errw bytes.Buffer
			got, ok := parseTLC([]byte(tc.out), "T", tc.check, tc.kind, &errw)
			assert.Equal(t, tc.want, got)
			assert.Equal(t, tc.want != "", ok)
			assert.Contains(t, errw.String(), tc.err)
		})
	}
	// The trace lines are left out of a report; only the last 40 lines.
	var b strings.Builder
	for i := range 60 {
		fmt.Fprintf(&b, "line %d\n/\\ x = %d\n State\n", i, i)
	}
	var errw bytes.Buffer
	_, ok := parseTLC([]byte(b.String()), "T", "X", "INVARIANT", &errw)
	assert.False(t, ok)
	assert.Equal(t, 41, strings.Count(errw.String(), "\n"))
	assert.NotContains(t, errw.String(), "x =")
	assert.Contains(t, errw.String(), "line 20\n")
	assert.NotContains(t, errw.String(), "line 19\n")
}

func TestParseGo(t *testing.T) {
	for _, tc := range []struct {
		name, out    string
		rc           int
		check, kind  string
		want, errMsg string
	}{
		{"holds", `{"result":"holds","check":"TypeOK","distinct_states":864,"depth":null,"generated":2268}`, 0, "TypeOK", "INVARIANT", "holds TypeOK states=864", ""},
		{"violated", `{"result":"violated","check":"R","distinct_states":433,"depth":3}`, 1, "R", "INVARIANT", "violated R states=433 depth=3", ""},
		{"initial", `{"result":"violated","check":"R","distinct_states":null,"depth":1}`, 1, "R", "INVARIANT", "violated R states=- depth=1", ""},
		{"property", `{"result":"violated","check":"L","distinct_states":9,"depth":null}`, 1, "L", "PROPERTY", "violated L states=9", ""},
		{"finishes", "noise\n" + `{"result":"holds","check":"","distinct_states":7,"depth":null}`, 0, "", "", "finishes - states=7", ""},
		{"error", `{"result":"error","problem":"tla.parse","message":"m"}`, 2, "R", "INVARIANT", "", "tla:check: T: the Go checker failed (exit 2, result error):\n==> stdout <==\n"},
		{"wrong exit", `{"result":"holds","check":"R","distinct_states":1,"depth":null}`, 1, "R", "INVARIANT", "", "the Go checker failed (exit 1, result holds)"},
		{"nothing", "", 0, "R", "INVARIANT", "", "the Go checker failed (exit 0, result none)"},
		{"another check", `{"result":"violated","check":"Breaks","distinct_states":null,"depth":1}`, 1, "Holds", "INVARIANT", "", "tla:check: T: the Go checker stopped on another check than Holds: Breaks"},
		{"not a number", `{"result":"holds","check":"R","distinct_states":"x1","depth":null}`, 0, "R", "INVARIANT", "", "the Go checker's distinct_states is not a number"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var errw bytes.Buffer
			got, ok := parseGo([]byte(tc.out), nil, tc.rc, "T", tc.check, tc.kind, &errw)
			assert.Equal(t, tc.want, got)
			assert.Equal(t, tc.want != "", ok)
			assert.Contains(t, errw.String(), tc.errMsg)
		})
	}
}

func TestChecksOfAndOneCheck(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct {
		name, cfg string
		want      []cfgCheck
		ok        bool
	}{
		{"one a line", "SPECIFICATION Spec\nINVARIANT A\nPROPERTY B\n", []cfgCheck{{"INVARIANT", "A"}, {"PROPERTY", "B"}}, true},
		{"none", "SPECIFICATION Spec\nCONSTANT N = 2\n", nil, true},
		{"INVARIANTS", "INVARIANT A\nINVARIANTS B\n", nil, false},
		{"two names", "INVARIANT A B\n", nil, false},
		{"alone", "PROPERTY\n  B\n", nil, false},
		{"indented", "  INVARIANT A\n", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(dir, tc.name+".cfg")
			require.NoError(t, os.WriteFile(p, []byte(tc.cfg), 0o644))
			got, ok := checksOf(p, &bytes.Buffer{})
			assert.Equal(t, tc.ok, ok)
			assert.Equal(t, tc.want, got)
		})
	}
	assert.Equal(t, "SPECIFICATION Spec\nPROPERTY B\nCHECK_DEADLOCK FALSE\n",
		string(oneCheck([]byte("SPECIFICATION Spec\nCHECK_DEADLOCK FALSE\nINVARIANT A\nPROPERTY B\n"), cfgCheck{"PROPERTY", "B"})))
}

func TestExpectAndOrderFree(t *testing.T) {
	assert.Equal(t, []string{"a/X.cfg holds A states=1", "b/Y.cfg violated B states=2 depth=1"},
		normalizeExpect([]byte("# c\n\n   \nb/Y.cfg   violated\tB states=2 depth=1  # why\na/X.cfg holds A states=1\na/X.cfg holds A states=1\n")))
	for in, want := range map[string]string{
		"a/X.cfg violated R states=433 depth=3": "a/X.cfg violated R states=* depth=3",
		"a/X.cfg violated R states=- depth=1":   "a/X.cfg violated R states=- depth=1",
		"a/X.cfg violated L states=9":           "a/X.cfg violated L states=9",
		"a/X.cfg holds A states=9":              "a/X.cfg holds A states=9",
		"violated R states=4 depth=2":           "violated R states=* depth=2",
	} {
		assert.Equal(t, want, orderFree(in), in)
	}
	assert.Equal(t, []string{"specs/S.cfg x"}, scoped([]string{"a/X.cfg x", "specs/S.cfg x"}, "H"))
	assert.Equal(t, []string{"a/X.cfg x"}, scoped([]string{"a/X.cfg x", "specs/S.cfg x"}, "G"))
	lines := []string{"a/X.cfg x", "specs/OpfsProjects.cfg x", "specs/OpfsProjects.three.cfg y", "specs/PageSwitch.cfg x", "specs/New.cfg x"}
	assert.Equal(t, []string{"specs/OpfsProjects.cfg x"}, scoped(lines, "H-opfs"))
	assert.Equal(t, []string{"specs/OpfsProjects.three.cfg y", "specs/PageSwitch.cfg x", "specs/New.cfg x"}, scoped(lines, "H-rest"), "a variant and a new spec are in H-rest")
	assert.Equal(t, scoped(lines, "H"), append(scoped(lines, "H-opfs"), scoped(lines, "H-rest")...))
}

// TLA_SCOPE=auto against a scratch repository (tla-check.sh's
// scripts-test cases).
func TestResolveAuto(t *testing.T) {
	a := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = a
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
	}
	put := func(p, text string) {
		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(a, p)), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(a, p), []byte(text), 0o644))
	}
	put("web/opfs.js", "x\n")
	put("internal/tui/view.go", "x\n")
	put("scripts/tla-expect.txt", "x\n")
	git("init", "-q")
	git("-c", "user.email=t@example.com", "-c", "user.name=t", "add", "-A")
	git("-c", "user.email=t@example.com", "-c", "user.name=t", "commit", "-qm", "init")
	resolve := func(base string) (string, string) {
		var stdout, stderr bytes.Buffer
		require.Equal(t, 0, run(t.Context(), []string{"-root", a, "--resolve-scope", "dist/domainforge"},
			func(k string) string { return map[string]string{"TLA_BASE": base}[k] }, exec.LookPath, &stdout, &stderr))
		return stdout.String(), stderr.String()
	}
	out, msg := resolve("HEAD")
	assert.Equal(t, "G\n", out, "a clean tree")
	assert.Equal(t, "tla:check: TLA_SCOPE=auto: G only, the change against HEAD touches nothing H models\n", msg)
	put("internal/tui/view.go", "y\n")
	out, _ = resolve("HEAD")
	assert.Equal(t, "G\n", out, "internal/tui/view.go changed")
	put("web/opfs.js", "y\n")
	out, msg = resolve("HEAD")
	assert.Equal(t, "all\n", out, "web/opfs.js changed")
	assert.Equal(t, "tla:check: TLA_SCOPE=auto: H runs too, the change against HEAD touches web/opfs.js \n", msg)
	git("checkout", "-q", "web/opfs.js")
	put("docs/specs/X.tla", "x\n")
	out, _ = resolve("HEAD")
	assert.Equal(t, "all\n", out, "an untracked docs/specs file")
	out, msg = resolve("no/such/ref")
	assert.Equal(t, "all\n", out, "a base that does not exist")
	assert.Contains(t, msg, "cannot find the merge base of no/such/ref and HEAD: all")
}

// The settings: what the shell script refused (exit 2), and java missing.
func TestRun_Settings(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	require.NoError(t, err)
	for _, tc := range []struct {
		name       string
		env        map[string]string
		noJava     bool
		code       int
		out, err   string
		args       []string
		wantStdout bool
	}{
		{name: "checker", env: map[string]string{"TLA_CHECKER": "x"}, code: 2, err: "tla:check: TLA_CHECKER is tlc, go or both, not x\n"},
		{name: "scope", env: map[string]string{"TLA_SCOPE": "x"}, code: 2, err: "tla:check: TLA_SCOPE is all, G, H, H-opfs, H-rest or auto, not x\n"},
		{name: "jobs 0", env: map[string]string{"TLA_CHECKER": "go", "TLA_JOBS": "0"}, code: 2, err: "tla:check: TLA_JOBS is a positive number, not 0\n"},
		{name: "jobs 00", env: map[string]string{"TLA_CHECKER": "go", "TLA_JOBS": "00"}, code: 2, err: "TLA_JOBS is a positive number"},
		{name: "jobs x", env: map[string]string{"TLA_CHECKER": "go", "TLA_JOBS": "2x"}, code: 2, err: "TLA_JOBS is a positive number"},
		{name: "xmx", env: map[string]string{"TLA_CHECKER": "go", "TLA_XMX": "5"}, code: 2, err: "tla:check: TLA_XMX is a size in m or g (as java's -Xmx), not 5\n"},
		{name: "xmx unit", env: map[string]string{"TLA_CHECKER": "go", "TLA_XMX": "1t"}, code: 2, err: "TLA_XMX is a size in m or g"},
		{name: "no java, tlc", noJava: true, code: 0, out: "tla:check: skipped: java is not installed (TLC needs Java 11 or later)\n"},
		{name: "no java, both", env: map[string]string{"TLA_CHECKER": "both"}, noJava: true, code: 1, err: "tla:check: TLA_CHECKER=both needs java (TLC needs Java 11 or later)\n"},
		{name: "a flag", args: []string{"-x"}, code: 2, err: "usage"},
		{name: "two binaries", args: []string{"a", "b"}, code: 2, err: "usage"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lookPath := exec.LookPath
			if tc.noJava {
				lookPath = func(string) (string, error) { return "", errors.New("no java") }
			}
			var stdout, stderr bytes.Buffer
			args := append([]string{"-root", root}, tc.args...)
			assert.Equal(t, tc.code, run(t.Context(), args, func(k string) string { return tc.env[k] }, lookPath, &stdout, &stderr))
			assert.Equal(t, tc.out, stdout.String())
			assert.Contains(t, stderr.String(), tc.err)
		})
	}
}

func TestParseXmxAndPoolSize(t *testing.T) {
	for in, want := range map[string]int{"1g": 1024, "2G": 2048, "512m": 512, "64M": 64} {
		got, ok := parseXmx(in)
		assert.True(t, ok, in)
		assert.Equal(t, want, got, in)
	}
	for _, in := range []string{"", "g", "5", "1t", "-1g", "1.5g"} {
		_, ok := parseXmx(in)
		assert.False(t, ok, in)
	}
	n, ok := poolSize("3", "tlc", 1024)
	assert.True(t, ok)
	assert.Equal(t, 3, n)
	n, ok = poolSize("", "go", 1024)
	assert.True(t, ok)
	assert.GreaterOrEqual(t, n, 1)
}

// The children's environment: no DOMAINFORGE_* setting, the config and
// data directories in the work directory.
func TestChildEnv(t *testing.T) {
	env := childEnv([]string{"PATH=/bin", "DOMAINFORGE_EMBED_URL=x", "XDG_CONFIG_HOME=/home/c", "TLA_RUN_LABEL=old", "HOME=/h"}, "/w")
	assert.Equal(t, []string{"PATH=/bin", "HOME=/h", "XDG_CONFIG_HOME=/w/config", "XDG_DATA_HOME=/w/data"}, env)
}

func TestDiffTreesAndCopy(t *testing.T) {
	a, b := t.TempDir(), filepath.Join(t.TempDir(), "b")
	require.NoError(t, os.MkdirAll(filepath.Join(a, "sub"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(a, "sub", "x.tla"), []byte("one\n"), 0o644))
	require.NoError(t, os.Symlink("sub/x.tla", filepath.Join(a, "link")))
	require.NoError(t, copyTree(a, b))
	target, err := os.Readlink(filepath.Join(b, "link"))
	require.NoError(t, err)
	assert.Equal(t, "sub/x.tla", target, "a link is copied as a link")
	d, err := diffTrees(a, b)
	require.NoError(t, err)
	assert.Empty(t, d)
	require.NoError(t, os.WriteFile(filepath.Join(b, "sub", "x.tla"), []byte("two\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(b, "extra"), nil, 0o644))
	d, err = diffTrees(a, b)
	require.NoError(t, err)
	assert.Contains(t, d, "-one\n+two\n")
	assert.Contains(t, d, "Only in "+b+": extra\n")
	assert.Error(t, copyFile(filepath.Join(a, "sub", "x.tla"), filepath.Join(b, "extra")), "never over a file")
}

// updateRunner is testRunner in the update mode: the stand-in checkers
// report edit(the expect file) while the expect file stays as written,
// with reasons (if any) as TLA_REASONS.
func updateRunner(t *testing.T, checker string, edit func(string) string, reasons string) (*runner, *bytes.Buffer, string) {
	t.Helper()
	dir := t.TempDir()
	found := filepath.Join(dir, "found.txt")
	r, stderr := testRunner(t, checker, 8, "FAKE_EXPECT="+found)
	exp, err := os.ReadFile(r.expect)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(found, []byte(edit(string(exp))), 0o644))
	r.updating = true
	if reasons != "" {
		r.reasons = filepath.Join(dir, "reasons.txt")
		require.NoError(t, os.WriteFile(r.reasons, []byte(reasons), 0o644))
	}
	require.True(t, r.selfTest(t.Context()), stderr.String())
	return r, stderr, string(exp)
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(data)
}

// TLA_UPDATE: an unchanged run leaves the file byte for byte; a count
// that moved is rewritten where it stands with its comment; a verdict
// flip needs a reason (refused, the file untouched, without one); under
// the Go checker a violated invariant's states= stays as listed; a failed
// run writes nothing.
func TestCheckAll_Update(t *testing.T) {
	same := func(s string) string { return s }
	flip := func(s string) string {
		return strings.Replace(s, "checkout/A.cfg   holds Inv3 states=100   # why", "checkout/A.cfg violated Inv3 states=100 depth=2", 1)
	}
	for _, tc := range []struct {
		name, checker string
		edit          func(string) string
		reasons       string
		code          int
		want          func(exp string) string // the file after; nil: untouched
		out, err      string
	}{
		{"unchanged", "tlc", same, "", 0, nil, "already what the runs found", ""},
		{"unchanged, go", "go", same, "", 0, nil, "already what the runs found", ""},
		{"a count moved", "tlc", func(s string) string {
			return strings.Replace(s, "holds Inv1 states=100", "holds Inv1 states=150", 2)
		}, "", 0, func(exp string) string {
			exp = strings.Replace(exp, "checkout/A.cfg   holds Inv1 states=100   # why", "checkout/A.cfg holds Inv1 states=150   # why", 1)
			return strings.Replace(exp, "spec/A.cfg   holds Inv1 states=100   # why", "spec/A.cfg holds Inv1 states=150   # why", 1)
		}, "updated", ""},
		{"go keeps a violated invariant's states=", "go", func(s string) string {
			return strings.Replace(s, "checkout/A.witness.cfg violated Reachable_4 states=40", "checkout/A.witness.cfg violated Reachable_4 states=41", 1)
		}, "", 0, nil, "already", ""},
		{"go takes a depth, keeping states=", "go", func(s string) string {
			return strings.Replace(s, "checkout/A.witness.cfg violated Reachable_4 states=40 depth=4", "checkout/A.witness.cfg violated Reachable_4 states=41 depth=5", 1)
		}, "", 0, func(exp string) string {
			return strings.Replace(exp, "Reachable_4 states=40 depth=4\ncheckout", "Reachable_4 states=40 depth=5\ncheckout", 1)
		}, "updated", ""},
		{"a flip without a reason", "tlc", flip, "", 1, nil, "", "checkout/A.cfg Inv3: listed as checkout/A.cfg holds Inv3 states=100, found checkout/A.cfg violated Inv3 states=100 depth=2"},
		{"a flip with a reason", "tlc", flip, "# reasons\ncheckout/A.cfg Inv3  # Tick passes the bound now\n", 0, func(exp string) string {
			return strings.Replace(exp, "checkout/A.cfg   holds Inv3 states=100   # why", "checkout/A.cfg violated Inv3 states=100 depth=2  # Tick passes the bound now", 1)
		}, "updated", ""},
		{"a flip to a violated invariant under go", "go", flip, "checkout/A.cfg Inv3  # why\n", 1, nil, "", "a violated invariant's states= is TLC's"},
		{"a failed run", "tlc", func(s string) string {
			return strings.Replace(s, "spec/B.cfg finishes - states=7\n", "", 1)
		}, "", 1, nil, "", "not updated: a run failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, stderr, exp := updateRunner(t, tc.checker, tc.edit, tc.reasons)
			var stdout bytes.Buffer
			assert.Equal(t, tc.code, r.checkAll(t.Context(), allProjects, &stdout), stderr.String())
			want := exp
			if tc.want != nil {
				want = tc.want(exp)
				require.NotEqual(t, exp, want, "the case's edit applies")
			}
			assert.Equal(t, want, readFile(t, r.expect))
			assert.Contains(t, stdout.String(), tc.out)
			assert.Contains(t, stderr.String(), tc.err)
		})
	}
}

// planUpdate's other changes: a new check goes after its .cfg's last
// line (else its project's, else the end) with its reason, a gone one is
// dropped with one, a reason no change needs refuses, and lines out of
// scope are never touched.
func TestPlanUpdate(t *testing.T) {
	file := "# head\n\na/X.cfg holds P states=1  # p\na/X.cfg holds Q states=2\n\n# specs\nspecs/S.cfg holds Safe states=5\n"
	for _, tc := range []struct {
		name, scope string
		actual      []string
		reasons     map[string]string
		want        string
		problems    []string
	}{
		{"new after its cfg", "all", []string{"a/X.cfg holds P states=1", "a/X.cfg holds Q states=2", "a/X.cfg holds R states=3", "specs/S.cfg holds Safe states=5"},
			map[string]string{"a/X.cfg R": "new"},
			"# head\n\na/X.cfg holds P states=1  # p\na/X.cfg holds Q states=2\na/X.cfg holds R states=3  # new\n\n# specs\nspecs/S.cfg holds Safe states=5\n", nil},
		{"new after its project, and at the end", "all", []string{"a/X.cfg holds P states=1", "a/X.cfg holds Q states=2", "a/Y.cfg holds T states=1", "b/Z.cfg finishes - states=1", "specs/S.cfg holds Safe states=5"},
			map[string]string{"a/Y.cfg T": "y", "b/Z.cfg -": "z"},
			"# head\n\na/X.cfg holds P states=1  # p\na/X.cfg holds Q states=2\na/Y.cfg holds T states=1  # y\n\n# specs\nspecs/S.cfg holds Safe states=5\nb/Z.cfg finishes - states=1  # z\n", nil},
		{"new without a reason", "all", []string{"a/X.cfg holds P states=1", "a/X.cfg holds Q states=2", "a/X.cfg holds R states=3", "specs/S.cfg holds Safe states=5"},
			nil, "", []string{"a/X.cfg R: found a/X.cfg holds R states=3, not listed (a reason in TLA_REASONS: a/X.cfg R  # why)"}},
		{"gone with a reason", "all", []string{"a/X.cfg holds Q states=2", "specs/S.cfg holds Safe states=5"},
			map[string]string{"a/X.cfg P": "P went"},
			"# head\n\na/X.cfg holds Q states=2\n\n# specs\nspecs/S.cfg holds Safe states=5\n", nil},
		{"gone without one", "all", []string{"a/X.cfg holds Q states=2", "specs/S.cfg holds Safe states=5"},
			nil, "", []string{"a/X.cfg P: listed as a/X.cfg holds P states=1, no run found it (a reason in TLA_REASONS: a/X.cfg P  # why)"}},
		{"an unused reason", "all", []string{"a/X.cfg holds P states=1", "a/X.cfg holds Q states=2", "specs/S.cfg holds Safe states=5"},
			map[string]string{"a/X.cfg Q": "typo"}, "", []string{"a/X.cfg Q: a reason in TLA_REASONS that no change needs"}},
		{"scope G leaves specs alone", "G", []string{"a/X.cfg holds P states=9", "a/X.cfg holds Q states=2"},
			nil, "# head\n\na/X.cfg holds P states=9  # p\na/X.cfg holds Q states=2\n\n# specs\nspecs/S.cfg holds Safe states=5\n", nil},
		{"scope H leaves the rest alone", "H", []string{"specs/S.cfg holds Safe states=6"},
			nil, "# head\n\na/X.cfg holds P states=1  # p\na/X.cfg holds Q states=2\n\n# specs\nspecs/S.cfg holds Safe states=6\n", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, problems := planUpdate([]byte(file), tc.actual, tc.scope, "tlc", tc.reasons)
			assert.Equal(t, tc.problems, problems)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestReadReasons(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "good")
	require.NoError(t, os.WriteFile(good, []byte("# c\n\na/X.cfg   P  #  why so\nb/Y.cfg - # none\n"), 0o644))
	got, err := readReasons(good)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"a/X.cfg P": "why so", "b/Y.cfg -": "none"}, got)
	for _, bad := range []string{"a/X.cfg P\n", "a/X.cfg P #\n", "a/X.cfg holds P # x\n"} {
		p := filepath.Join(dir, "bad")
		require.NoError(t, os.WriteFile(p, []byte(bad), 0o644))
		_, err := readReasons(p)
		assert.Error(t, err, bad)
	}
}

// The repository's own expect file, found exactly as listed, is
// rewritten to itself byte for byte, in every scope and under each checker.
func TestPlanUpdate_RepositoryFileUnchanged(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "scripts", "tla-expect.txt"))
	require.NoError(t, err)
	for _, scope := range []string{"all", "G", "H"} {
		for _, checker := range []string{"tlc", "go"} {
			got, problems := planUpdate(data, scoped(normalizeExpect(data), scope), scope, checker, nil)
			require.Nil(t, problems, scope)
			assert.Equal(t, string(data), got, "%s %s", scope, checker)
		}
	}
}
