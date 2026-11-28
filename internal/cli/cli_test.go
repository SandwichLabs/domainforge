package cli

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/buildinfo"
	"github.com/SandwichLabs/domainforge/internal/config"
	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/goldentest"
	"github.com/SandwichLabs/domainforge/internal/schemadb"
)

// goldenDir is resolved at package init, before any test changes directory.
var goldenDir = func() string {
	d, err := filepath.Abs(filepath.Join("testdata", "golden"))
	if err != nil {
		panic(err)
	}
	return d
}()

var testBuild = buildinfo.Info{
	Version: "v0.0.0-test", Commit: "abcdef123456", Date: "2026-11-16T00:00:00Z",
	GoVersion: "go1.27.3", Platform: "linux/amd64",
}

// fixtureSearcher is an in-memory SchemaDB for tests that must also build for
// js; the native tests in db_test.go use a real fixture database.
type fixtureSearcher struct{}

func (fixtureSearcher) Show(_ context.Context, id string) (core.SchemaTerm, error) {
	return core.SchemaTerm{}, core.TermNotFound(id)
}

// Lookup knows no terms.
func (fixtureSearcher) Lookup(context.Context, []string) (core.TermSet, error) {
	return core.TermSet{Version: "30.1", Found: map[string]bool{}}, nil
}

func (fixtureSearcher) Tree(_ context.Context, q core.TreeQuery) (core.SchemaTreeOut, error) {
	return core.SchemaTreeOut{}, core.TermNotFound(q.ID)
}

func (fixtureSearcher) Search(_ context.Context, q core.SearchQuery) (core.SearchResult, error) {
	hits := []core.SchemaHit{
		{ID: "schema:Order", Kind: "type", Label: "Order", Score: 0.91, Signals: []string{"keyword", "semantic"}},
		{ID: "schema:OrderItem", Kind: "type", Label: "OrderItem", Score: 0.84, Signals: []string{"keyword"}},
	}
	if q.Limit < len(hits) {
		hits = hits[:q.Limit]
	}
	return core.SearchResult{Mode: q.Mode, Hits: hits}, nil
}

type result struct {
	code           int
	stdout, stderr string
}

// isolate keeps the user's real config and environment out of a test.
func isolate(t *testing.T) {
	t.Helper()
	base := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(base, "config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(base, "data"))
	for _, kv := range os.Environ() {
		if k, _, _ := strings.Cut(kv, "="); strings.HasPrefix(k, "DOMAINFORGE_") {
			t.Setenv(k, "")
			require.NoError(t, os.Unsetenv(k))
		}
	}
	t.Chdir(base)
}

func run(t *testing.T, schema core.SchemaDB, args ...string) result {
	t.Helper()
	return runWith(t, Options{Seams: SchemaOnly(func(Env) core.SchemaDB { return schema })}, args...)
}

func runWith(t *testing.T, opts Options, args ...string) result {
	t.Helper()
	isolate(t)
	opts.Build = testBuild
	var out, errb bytes.Buffer
	code := Run(context.Background(), args, &out, &errb, opts)
	return result{code, out.String(), errb.String()}
}

// golden compares got with testdata/golden/name, its line numbers masked
// (goldentest.MaskLines: a model file gaining a line moves no golden).
func golden(t *testing.T, name, got string) {
	t.Helper()
	goldentest.File(t, filepath.Join(goldenDir, name), got, "go test ./internal/cli -update", goldentest.MaskLines)
}

func TestRun_Golden(t *testing.T) {
	cases := []struct {
		name     string
		search   core.SchemaDB
		args     []string
		wantCode int
	}{
		{"version.json", nil, []string{"version", "--json"}, contract.ExitOK},
		{"version.txt", nil, []string{"version"}, contract.ExitOK},
		{"version.yaml", nil, []string{"version", "-o", "yaml"}, contract.ExitOK},
		{"schema_search.json", fixtureSearcher{}, []string{"schema", "search", "order", "-n", "2", "--json"}, contract.ExitOK},
		{"schema_search.txt", fixtureSearcher{}, []string{"schema", "search", "order"}, contract.ExitOK},
		{"schema_search_no_db.json", schemadb.NotInstalled(""), []string{"schema", "search", "order", "--json"}, contract.ExitUnavailable},
		{"unknown_command.json", nil, []string{"bogus", "--json"}, contract.ExitUsage},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := run(t, tc.search, tc.args...)
			assert.Equal(t, tc.wantCode, r.code, "stderr: %s", r.stderr)
			golden(t, tc.name, r.stdout)
		})
	}
}

func TestRun_UsageErrorsExitTwo(t *testing.T) {
	cases := [][]string{
		{"bogus"},
		{"schema", "bogus"},
		{"schema", "search"},                       // missing positional
		{"schema", "search", "a", "b"},             // too many positionals
		{"schema", "search", "x", "--nope"},        // unknown flag
		{"schema", "search", "x", "--limit", "1x"}, // bad flag value
		{"schema", "search", "x", "--limit", "500"},
		{"version", "-o", "xml"},
	}
	for _, args := range cases {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			r := run(t, fixtureSearcher{}, args...)
			assert.Equal(t, contract.ExitUsage, r.code, "stdout: %s stderr: %s", r.stdout, r.stderr)
		})
	}
}

func TestRun_TextModeSendsProblemsToStderr(t *testing.T) {
	r := run(t, schemadb.NotInstalled(""), "schema", "search", "order")
	assert.Equal(t, contract.ExitUnavailable, r.code)
	assert.Empty(t, r.stdout)
	assert.Contains(t, r.stderr, "fix: domainforge config set db.url github://SandwichLabs/domainforge, then domainforge db pull")
}

func TestRun_EnvSelectsJSON(t *testing.T) {
	isolate(t)
	t.Setenv("DOMAINFORGE_OUTPUT", "json")
	var out, errb bytes.Buffer
	code := Run(context.Background(), []string{"version"}, &out, &errb, Options{Build: testBuild})
	assert.Equal(t, contract.ExitOK, code)
	assert.True(t, strings.HasPrefix(out.String(), "{"), out.String())
}

// Every operation in the table must be reachable at its declared path.
func TestRun_EveryOperationHasACommand(t *testing.T) {
	t.Parallel()
	a := newApp(Options{}, io.Discard, io.Discard)
	root := newRootCmd(a)
	for _, d := range core.Operations() {
		m := d.Describe()
		cmd, rest, err := root.Find(m.Path)
		require.NoError(t, err, m.Name)
		assert.Empty(t, rest, m.Name)
		assert.Equal(t, m.Name, cmd.Annotations["operation"])
	}
}

// The text renderer names the flags that confirm a confirm.required
// problem, keyed on the code and the operation's input, never on core's
// wording: --yes, or --yes --confirm-name NAME where the name must be
// typed too (project delete).
func TestWriteProblems_ConfirmRequiredNamesTheFlags(t *testing.T) {
	t.Parallel()
	for _, msg := range []string{
		"removing object Sales.Order needs confirmation: confirm the removal to go ahead; it leaves no problems behind",
		"replacing or removing 1 file edited by hand needs confirmation: confirm the overwrite to go ahead; the files are listed after this one",
		"restoring 2 files needs confirmation: confirm to replace or remove them",
	} {
		var b bytes.Buffer
		writeProblems(&b, []contract.Problem{{Code: core.CodeConfirmRequired, Severity: contract.SeverityError, Message: msg}}, confirmFlags(core.RmIn{}))
		assert.Equal(t, "error: "+msg+" (--yes)\n", b.String())
	}
	var b bytes.Buffer
	msg := "deleting project Shop removes 3 files: confirm, and type the project's name"
	writeProblems(&b, []contract.Problem{{Code: core.CodeConfirmRequired, Severity: contract.SeverityError, Message: msg}}, confirmFlags(core.ProjectDeleteIn{}))
	assert.Equal(t, "error: "+msg+" (--yes --confirm-name NAME)\n", b.String())
	b.Reset()
	writeProblems(&b, []contract.Problem{{Code: "model.not_found", Severity: contract.SeverityError, Message: "confirm the removal"}}, "--yes")
	assert.Equal(t, "error: confirm the removal\n", b.String())
}

// The terminal prompt says what needs confirming in a few words (core's
// message up to its first : or ;), then lists what would break, then asks.
func TestConfirm_ShortFormThenTheListThenAsks(t *testing.T) {
	t.Parallel()
	var b bytes.Buffer
	a := &app{stderr: &b}
	cmd := &cobra.Command{}
	cmd.SetIn(strings.NewReader("y\n"))
	err := &contract.Error{Exit: contract.ExitUsage, Problems: []contract.Problem{
		{Code: core.CodeConfirmRequired, Severity: contract.SeverityError, Message: "removing object Sales.Money needs confirmation: confirm the removal to go ahead; it would leave 1 problem, listed after this one"},
		{Code: "model.unknown_type", Severity: contract.SeverityError, Message: "OrderLine.price: type Money"},
	}}
	assert.True(t, a.confirm(cmd, err))
	assert.Equal(t, "removing object Sales.Money needs confirmation\nerror: OrderLine.price: type Money\nGo ahead? [y/N] ", b.String())
}

// project delete needs the name typed as well: the CLI never offers a y/N
// it would then refuse (project.confirm_name); it says which flags to give.
func TestConfirm_ProjectDeleteNeverPrompts(t *testing.T) {
	t.Parallel()
	a := &app{opts: Options{Interactive: true, StderrTerminal: true}}
	a.cfg.Output = config.OutputText
	err := &contract.Error{Exit: contract.ExitUsage, Problems: []contract.Problem{{Code: core.CodeConfirmRequired, Severity: contract.SeverityError, Message: "x"}}}
	assert.True(t, a.canConfirm(err, core.RmIn{}))
	assert.False(t, a.canConfirm(err, core.ProjectDeleteIn{}))
}
