// Package goldentest is the tests' golden files: one -update flag and one
// compare-or-rewrite helper for every package that keeps goldens (cli,
// tui, gen), and the line mask the CLI's goldens go through so they do not
// churn when a model file gains a line.
//
// Only tests import it: it registers -update on the test binary's flag
// set, so a package that imports it must not register its own.
package goldentest

import (
	"flag"
	"os"
	"path/filepath"
	"regexp"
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
