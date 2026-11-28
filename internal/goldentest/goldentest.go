// Package goldentest is the tests' golden files: one -update flag and one
// compare-or-rewrite helper for every package that keeps goldens (cli,
// tui, gen, gen/evalrt: task test:update runs each), the line mask the
// CLI's goldens go through so they do not churn when a model file gains a
// line, and Main, which fails a full run on a golden no test read.
//
// Only tests import it: it registers -update on the test binary's flag
// set, so a package that imports it must not register its own.
package goldentest

import (
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var update = flag.Bool("update", false, "rewrite golden files")

// Update reports whether the run rewrites its golden files (go test
// -update).
func Update() bool { return *update }

// A Mask rewrites text before it is compared or written.
type Mask func(string) string

// File compares got, through each mask, with the golden file at path; with
// -update it writes it there first (making its directory). hint is what
// the failure tells the reader to run, such as "go test ./internal/cli
// -update".
func File(t testing.TB, path, got, hint string, masks ...Mask) {
	t.Helper()
	if inProperty(t.Name()) {
		require.FailNow(t, "a property test keeps no golden: the orphan check runs with them skipped (goldentest.Main)", t.Name())
	}
	compared.add(path)
	for _, m := range masks {
		got = m(got)
	}
	if *update {
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(got), 0o644)) //nolint:gosec // a golden file
	}
	want, err := os.ReadFile(path) //nolint:gosec // the test's own golden path
	require.NoError(t, err, "missing golden file %s: run %s", path, hint)
	assert.Equal(t, string(want), got, "%s differs: run %s", path, hint)
}

var (
	// A file's line (gen/openapi.yaml:301, order.yaml:30:5 keeps its
	// column): only names with an extension, so a CEL position such as
	// "(line 1, column 7)" or a URI's port is left alone.
	fileLine = regexp.MustCompile(`(\b[\w.-]+\.(?:yaml|yml|json|md|tla|cfg|txt)):[0-9]+\b`)
	// A JSON "line" member (a problem's or a trace's position).
	jsonLine = regexp.MustCompile(`("line": )[0-9]+`)
	// A unified diff's hunk header, at a line's start or after a JSON
	// string's \n: where the hunk starts moves with every line above it;
	// how many lines it spans does not.
	hunk = regexp.MustCompile(`(?m)(^|\\n)@@ -[0-9]+(,[0-9]+)? \+[0-9]+(,[0-9]+)? @@`)
)

// Line is the placeholder MaskLines puts where a line number was.
const Line = "<n>"

// MaskLines replaces the line numbers in text that move when a model file
// gains or loses a line: file.yaml:NN, a JSON "line": NN, and a diff
// hunk's start lines (its lengths stay). Column numbers, counts and CEL
// positions are kept.
func MaskLines(s string) string {
	s = fileLine.ReplaceAllString(s, "${1}:"+Line)
	s = jsonLine.ReplaceAllString(s, "${1}"+Line)
	return hunk.ReplaceAllString(s, "${1}@@ -"+Line+"${2} +"+Line+"${3} @@")
}

// compared is the golden paths File was given in this test binary: what
// Main's orphan check counts as read.
var compared = &pathSet{set: map[string]bool{}, listed: map[string]bool{}}

type pathSet struct {
	mu     sync.Mutex
	set    map[string]bool
	listed map[string]bool // directories add has listed
}

func (s *pathSet) add(path string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.set) == 0 {
		// Read here, inside m.Run, so Go's test cache records it: a run
		// cached without the variable must not stand in for one with it.
		_ = os.Getenv(ReadsEnv)
	}
	s.set[filepath.ToSlash(filepath.Clean(path))] = true
	// List the golden's directory and its parents up to testdata, once
	// each, inside m.Run: Go's test cache keys on what a test reads while
	// it runs, and Main's walk comes after, so without this a file added
	// to a golden directory would leave the cached pass standing.
	for d := filepath.Dir(path); !s.listed[d]; d = filepath.Dir(d) {
		s.listed[d] = true
		_, _ = os.ReadDir(d)
		if filepath.Base(d) == "testdata" || filepath.Dir(d) == d || d == "." {
			break
		}
	}
}

func (s *pathSet) sorted() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.set))
	for p := range s.set {
		out = append(out, p)
	}
	slices.Sort(out)
	return out
}

// ReadsEnv names the variable that makes Main print the goldens this
// process compared, a ReadsPrefix line each (a filtered run too): the
// test-tui gate runs internal/tui in shards (each a -run), so no shard
// sees every golden; scripts/gate.sh joins the shards' lines and fails on
// a golden none of them read. A line on stdout survives Go's test cache
// (a cached run replays its output), which a file would not.
const ReadsEnv = "DOMAINFORGE_GOLDEN_READS"

// ReadsPrefix starts each line Main prints under ReadsEnv; a path follows,
// as File was given it (relative to the package's directory).
const ReadsPrefix = "goldentest reads:"

// Main runs the package's tests and then, on a run that passed and ran
// every test (no -run, -short, -list or -fuzz, and no -skip but the
// property tests'), fails on any file
// under dirs (relative to the package's directory) that no File call
// compared: an orphan golden, left behind by a renamed or removed test.
// A package that keeps goldens calls it from TestMain:
//
//	func TestMain(m *testing.M) { os.Exit(goldentest.Main(m, "testdata/golden")) }
func Main(m *testing.M, dirs ...string) int {
	code := m.Run()
	if os.Getenv(ReadsEnv) != "" {
		for _, p := range compared.sorted() {
			fmt.Println(ReadsPrefix, p)
		}
	}
	if code != 0 || filtered() {
		return code
	}
	orphans, err := Orphans(compared.sorted(), dirs...)
	if err != nil {
		fmt.Fprintln(os.Stderr, "goldentest:", err)
		return 1
	}
	if len(orphans) > 0 {
		fmt.Fprintf(os.Stderr, "goldentest: %d golden file(s) no test read (remove each, or restore the test that compared it):\n", len(orphans))
		for _, o := range orphans {
			fmt.Fprintln(os.Stderr, "  "+o)
		}
		return 1
	}
	return 0
}

// filtered reports whether this run left tests out, so that a golden
// unread is no evidence of an orphan.
func filtered() bool {
	if testing.Short() {
		return true
	}
	for _, name := range []string{"test.run", "test.skip", "test.list", "test.fuzz"} {
		f := flag.Lookup(name)
		if f == nil || f.Value.String() == "" {
			continue
		}
		if name == "test.skip" && propertyOnly(f.Value.String()) {
			continue
		}
		return true
	}
	return false
}

// propertyOnly reports whether a -skip pattern leaves out only the
// property tests: test-noprop and CI's check skip them (the property gate
// and job run them), and File refuses a call from one, so no golden is
// theirs and the check still runs.
func propertyOnly(skip string) bool {
	return skip == "^TestProperty_" || skip == "TestProperty_"
}

// inProperty reports whether a test's name has a TestProperty_ element:
// what -skip TestProperty_ (unanchored, matched per element) leaves out.
func inProperty(name string) bool {
	for _, e := range strings.Split(name, "/") {
		if strings.Contains(e, "TestProperty_") {
			return true
		}
	}
	return false
}

// Orphans lists the files under dirs that are not in read (slash paths,
// as File records them), sorted. A dir that does not exist has none.
func Orphans(read []string, dirs ...string) ([]string, error) {
	seen := map[string]bool{}
	for _, r := range read {
		seen[filepath.ToSlash(filepath.Clean(r))] = true
	}
	var out []string
	for _, dir := range dirs {
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				if path == dir && os.IsNotExist(err) {
					return filepath.SkipDir
				}
				return err
			}
			if d.IsDir() {
				return nil
			}
			if p := filepath.ToSlash(filepath.Clean(path)); !seen[p] {
				out = append(out, p)
			}
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("walk %s: %w", dir, err)
		}
	}
	slices.Sort(out)
	return out, nil
}
