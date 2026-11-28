//go:build !js

package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/store"
)

func genOut(t *testing.T, r result) core.GenOut {
	t.Helper()
	var out core.GenOut
	require.NoError(t, json.Unmarshal(envelope(t, r).Data, &out), r.stdout)
	return out
}

func codes(t *testing.T, r result) []string {
	t.Helper()
	var out []string
	for _, p := range envelope(t, r).Problems {
		out = append(out, p.Code)
	}
	return out
}

func TestGen_Golden(t *testing.T) {
	edited := func(t *testing.T) *project {
		p := example(t)
		f := filepath.Join(p.dir, "gen", "schemas", "Money.json")
		data, err := os.ReadFile(f)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(f, append(data, '\n'), 0o644))
		return p
	}
	broken := with([]string{"object", "field", "add", "Ordering.Order", "coupon", "ref Coupon"})
	cases := []struct {
		name     string
		setup    func(*testing.T) *project
		args     []string
		wantCode int
	}{
		{"diff.txt", example, []string{"gen", "diff"}, contract.ExitOK},
		{"targets.txt", example, []string{"gen", "targets"}, contract.ExitOK},
		{"targets.json", example, []string{"gen", "targets", "--json"}, contract.ExitOK},
		{"trace_line.json", example, []string{"gen", "trace", "gen/openapi.yaml:301", "--json"}, contract.ExitOK},
		{"trace_line.txt", example, []string{"gen", "trace", "gen/schemas/OrderLine.json:20"}, contract.ExitOK},
		{"trace_pointer.json", example, []string{"gen", "trace", "gen/schemas/Order.json#/properties/total", "--json"}, contract.ExitOK},
		{"trace_file.txt", example, []string{"gen", "trace", "gen/schemas/Money.json"}, contract.ExitOK},
		{"trace_not_generated.json", example, []string{"gen", "trace", "gen/nope.yaml:1", "--json"}, contract.ExitNotFound},
		{"trace_past_the_end.json", example, []string{"gen", "trace", "gen/schemas/Money.json:999", "--json"}, contract.ExitUsage},
		{"blocked.json", broken, []string{"gen", "all", "--json"}, contract.ExitInvalid},
		// A rule the evaluator refuses (map over a mapping): the checkout's own all lower.
		{"eval_strict.json", with([]string{"rule", "add", "Ordering.Order", "--expression", "{'a': 1}.map(k, k).size() == 1"}),
			[]string{"gen", "eval", "--set", "strict=true", "--json"}, contract.ExitInvalid},
		{"edited_needs_yes.json", edited, []string{"gen", "jsonschema", "--json"}, contract.ExitUsage},
		{"edited_dry_run.txt", edited, []string{"gen", "jsonschema", "--dry-run"}, contract.ExitOK},
		{"bad_setting.json", example, []string{"gen", "openapi", "--set", "pagination=pages", "--json"}, contract.ExitUsage},
		{"unknown_target.json", example, []string{"gen", "diff", "--target", "asyncapi", "--json"}, contract.ExitUsage},
		{"set.json", example, []string{"gen", "set", "openapi", "pagination", "offset", "--json"}, contract.ExitOK},
		{"set_dry_run.txt", example, []string{"gen", "set", "openapi", "strict_responses", "true", "--dry-run"}, contract.ExitOK},
		{"set_bad_value.json", example, []string{"gen", "set", "openapi", "pagination", "pages", "--json"}, contract.ExitUsage},
		{"set_enabled.json", example, []string{"gen", "set", "openapi", "enabled", "false", "--json"}, contract.ExitUsage},
		{"set_output_escapes.json", example, []string{"gen", "set", "openapi", "output", "../api.yaml", "--json"}, contract.ExitUsage},
		{"unset.txt", with([]string{"gen", "set", "jsonschema", "ids", "ulid"}), []string{"gen", "unset", "jsonschema", "ids"}, contract.ExitOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := tc.setup(t).run(tc.args...)
			assert.Equal(t, tc.wantCode, r.code, "stdout: %s\nstderr: %s", r.stdout, r.stderr)
			golden(t, "gen_"+tc.name, r.stdout)
		})
	}
}

// Generating the example from nothing gives the committed gen/, byte for
// byte; a second run changes nothing.
func TestGen_FromScratchMatchesTheExample(t *testing.T) {
	p := example(t)
	want := readDir(t, filepath.Join(p.dir, "gen"))
	require.NoError(t, os.RemoveAll(filepath.Join(p.dir, "gen")))
	r := p.run("gen", "all", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	out := genOut(t, r)
	assert.Equal(t, core.GenTotals{New: 14}, out.Totals)
	assert.Equal(t, want, readDir(t, filepath.Join(p.dir, "gen")))
	r = p.run("gen", "all", "--json")
	assert.Equal(t, core.GenTotals{Unchanged: 14}, genOut(t, r).Totals)
}

// A rename removes the old object's schema (it is the generators' own) and
// writes the new one; an edited file is replaced only with yes; a file the
// generators did not write is never removed.
func TestGen_RemovesWhatTheModelNoLongerMakes(t *testing.T) {
	p := example(t)
	mine := filepath.Join(p.dir, "gen", "schemas", "Notes.json")
	require.NoError(t, os.WriteFile(mine, []byte("{}\n"), 0o644))
	require.Equal(t, contract.ExitOK, p.run("object", "rename", "Ordering.OrderShipped", "OrderDispatched").code)

	r := p.run("gen", "diff", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	status := map[string]string{}
	for _, f := range genOut(t, r).Files {
		status[f.Path] = f.Status
		if f.Status == "changed" || f.Status == "removed" {
			assert.NotEmpty(t, f.Diff, f.Path) // new files have none: added counts their lines
		}
	}
	assert.Equal(t, "removed", status["gen/schemas/OrderShipped.json"])
	assert.Equal(t, "new", status["gen/schemas/OrderDispatched.json"])
	assert.Equal(t, "changed", status["gen/openapi.yaml"])
	assert.NotContains(t, status, "gen/schemas/Notes.json")
	_, err := os.Stat(filepath.Join(p.dir, "gen", "schemas", "OrderShipped.json"))
	require.NoError(t, err, "a dry run writes nothing")

	r = p.run("gen", "all", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	_, err = os.Stat(filepath.Join(p.dir, "gen", "schemas", "OrderShipped.json"))
	assert.ErrorIs(t, err, os.ErrNotExist)
	_, err = os.Stat(mine)
	assert.NoError(t, err)

	api := filepath.Join(p.dir, "gen", "openapi.yaml")
	data, err := os.ReadFile(api)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(api, []byte(strings.Replace(string(data), "List orders", "List all orders", 1)), 0o644))
	r = p.run("gen", "all", "--json")
	assert.Equal(t, contract.ExitUsage, r.code)
	assert.Equal(t, []string{"confirm.required", "gen.overwrites_edit"}, codes(t, r))
	r = p.run("gen", "targets", "--json")
	var targets core.GenTargetsOut
	require.NoError(t, json.Unmarshal(envelope(t, r).Data, &targets))
	assert.Equal(t, "edited", targets.Targets[0].State)
	assert.Equal(t, "up_to_date", targets.Targets[1].State)
	r = p.run("gen", "all", "--yes", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	assert.Contains(t, codes(t, r), "gen.overwrites_edit")
	again, err := os.ReadFile(api)
	require.NoError(t, err)
	assert.Equal(t, string(data), string(again))
}

// domainforge.yaml's gen: section configures the targets; edits keep it.
func TestGen_ConfiguredInTheProjectFile(t *testing.T) {
	p := example(t)
	pf := filepath.Join(p.dir, "domainforge.yaml")
	orig, err := os.ReadFile(pf)
	require.NoError(t, err)
	cfg := string(orig) + "gen:\n  openapi:\n    output: gen/api.json\n    settings:\n      pagination: offset\n      transitions: patch\n  jsonschema:\n    enabled: false\n"
	require.NoError(t, os.WriteFile(pf, []byte(cfg), 0o644))

	r := p.run("gen", "all", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	out := genOut(t, r)
	require.Len(t, out.Targets, 1)
	assert.Equal(t, "gen/api.json", out.Targets[0].Output)
	assert.Contains(t, codes(t, r), "gen.disabled")
	data, err := os.ReadFile(filepath.Join(p.dir, "gen", "api.json"))
	require.NoError(t, err)
	var doc struct {
		Paths map[string]any `json:"paths"`
	}
	require.NoError(t, json.Unmarshal(data, &doc))
	paths := doc.Paths
	assert.NotContains(t, paths, "/orders/{id}/cancelled", "transitions: patch has no action paths")
	assert.Contains(t, string(data), `"offset"`)

	// An edit leaves the gen: section alone, and validate is happy with it.
	require.Equal(t, contract.ExitOK, p.run("object", "field", "add", "Ordering.Order", "note", "text").code)
	now, err := os.ReadFile(pf)
	require.NoError(t, err)
	assert.Equal(t, cfg, string(now))
	assert.Equal(t, contract.ExitOK, p.run("validate").code)

	// A bad entry is located in the file.
	require.NoError(t, os.WriteFile(pf, []byte(string(orig)+"gen:\n  openapi:\n    settings:\n      pagination: pages\n"), 0o644))
	r = p.run("gen", "diff", "--json")
	assert.Equal(t, contract.ExitUsage, r.code)
	ps := envelope(t, r).Problems
	require.Len(t, ps, 1)
	assert.Equal(t, "gen.bad_config", ps[0].Code)
	assert.Equal(t, "domainforge.yaml:8", ps[0].Location) // gen.openapi
	// And one the model cannot read is a parse error, as for project:.
	require.NoError(t, os.WriteFile(pf, []byte(string(orig)+"gen:\n  openapi:\n    outptu: x\n"), 0o644))
	r = p.run("validate", "--json")
	assert.Equal(t, contract.ExitInvalid, r.code)
	assert.Equal(t, []string{"model.parse_error"}, codes(t, r))
}

// The MCP tools agree with the CLI, and generate is a dry run by default.
func TestParity_GenTools(t *testing.T) {
	cases := []struct {
		name    string
		cliArgs []string
		tool    string
		toolIn  map[string]any
	}{
		{"generate dry run", []string{"gen", "diff"}, "generate", map[string]any{}},
		{"generate one target", []string{"gen", "diff", "--target", "jsonschema"}, "generate", map[string]any{"targets": []string{"jsonschema"}}},
		{"generate unknown", []string{"gen", "diff", "--target", "nope"}, "generate", map[string]any{"targets": []string{"nope"}}},
		{"trace", []string{"gen", "trace", "gen/openapi.yaml:120"}, "trace", map[string]any{"location": "gen/openapi.yaml:120"}},
		{"trace file", []string{"gen", "trace", "gen/schemas/Money.json"}, "trace", map[string]any{"location": "gen/schemas/Money.json"}},
		{"trace not found", []string{"gen", "trace", "nope.yaml"}, "trace", map[string]any{"location": "nope.yaml"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := example(t)
			cli := p.run(append(tc.cliArgs, "--json")...)
			res := callTool(t, core.Deps{Build: testBuild, Log: discard(),
				Files: func() (core.Files, error) { return store.Open(p.dir) }}, tc.tool, tc.toolIn)
			got, err := json.Marshal(res.StructuredContent)
			require.NoError(t, err)
			assert.JSONEq(t, cli.stdout, string(got))
		})
	}
	// generate with dry_run false writes.
	p := example(t)
	require.Equal(t, contract.ExitOK, p.run("object", "field", "add", "Ordering.Order", "note", "text").code)
	deps := core.Deps{Build: testBuild, Log: discard(), Files: func() (core.Files, error) { return store.Open(p.dir) }}
	res := callTool(t, deps, "generate", map[string]any{})
	assert.False(t, res.IsError)
	assert.Equal(t, contract.ExitOK, p.run("gen", "diff", "--json").code)
	assert.NotZero(t, genOut(t, p.run("gen", "diff", "--json")).Totals.Changed, "the tool's default is a dry run")
	res = callTool(t, deps, "generate", map[string]any{"dry_run": false})
	assert.False(t, res.IsError)
	assert.Zero(t, genOut(t, p.run("gen", "diff", "--json")).Totals.Changed)
}

// A dry run of a model with errors still generates and reports: ok, the
// diffs, and gen.blocked as a warning beside the findings.
func TestGen_DryRunOfABrokenModel(t *testing.T) {
	p := with([]string{"object", "field", "add", "Ordering.Order", "coupon", "ref Coupon"})(t)
	r := p.run("gen", "diff", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	env := envelope(t, r)
	assert.True(t, env.OK)
	var blocked *contract.Problem
	for i, pr := range env.Problems {
		if pr.Code == "gen.blocked" {
			blocked = &env.Problems[i]
		}
	}
	require.NotNil(t, blocked)
	assert.Equal(t, contract.SeverityWarning, blocked.Severity)
	assert.Contains(t, blocked.Message, "a real run would generate nothing")
	assert.Contains(t, codes(t, r), "gen.unresolved_type")
	out := genOut(t, r)
	assert.Equal(t, 3, out.Totals.Changed) // Order.json, openapi.yaml and the manifest
	r = p.run("gen", "all", "--json")
	assert.Equal(t, contract.ExitInvalid, r.code)
}

// Symbolic links planted at the old temporary names, or a generated
// directory that is a link, cannot carry a generated write onto a model
// file or anything outside gen/.
func TestGen_PlantedLinksCannotRedirectWrites(t *testing.T) {
	p := example(t)
	outside := filepath.Join(t.TempDir(), "outside.txt")
	require.NoError(t, os.WriteFile(outside, []byte("outside\n"), 0o644))
	require.NoError(t, os.Symlink("../contexts/ordering/objects/customer.yaml", filepath.Join(p.dir, "gen", ".openapi.yaml.tmp")))
	require.NoError(t, os.Symlink(outside, filepath.Join(p.dir, "gen", "schemas", ".Order.json.tmp")))
	require.Equal(t, contract.ExitOK, p.run("object", "field", "add", "Ordering.Order", "note", "text").code)
	before := readDir(t, filepath.Join(p.dir, "contexts"))
	r := p.run("gen", "all", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	assert.Equal(t, before, readDir(t, filepath.Join(p.dir, "contexts")))
	got, err := os.ReadFile(outside)
	require.NoError(t, err)
	assert.Equal(t, "outside\n", string(got))
	assert.Contains(t, readDir(t, filepath.Join(p.dir, "gen"))["/openapi.yaml"], "note")

	// A generated directory that is a link is refused.
	q := example(t)
	require.NoError(t, os.RemoveAll(filepath.Join(q.dir, "gen", "schemas")))
	require.NoError(t, os.Symlink("../contexts/ordering/objects", filepath.Join(q.dir, "gen", "schemas")))
	require.Equal(t, contract.ExitOK, q.run("object", "field", "add", "Ordering.Order", "note", "text").code)
	before = readDir(t, filepath.Join(q.dir, "contexts"))
	api, err := os.ReadFile(filepath.Join(q.dir, "gen", "openapi.yaml"))
	require.NoError(t, err)
	r = q.run("gen", "all", "--yes", "--json")
	assert.Equal(t, contract.ExitUnavailable, r.code, r.stdout)
	assert.Equal(t, before, readDir(t, filepath.Join(q.dir, "contexts")))
	after, err := os.ReadFile(filepath.Join(q.dir, "gen", "openapi.yaml"))
	require.NoError(t, err)
	assert.Equal(t, string(api), string(after), "a refused run writes nothing, not even the files before the link")
}

// generate's result stays small: no diff for a new file (added counts its
// lines), and each diff at most 8 KiB, marked truncated. The CLI's text
// output still shows whole diffs.
func TestGen_DiffsAreBounded(t *testing.T) {
	p := example(t)
	require.NoError(t, os.Remove(filepath.Join(p.dir, "gen", "schemas", "Money.json")))
	require.Equal(t, contract.ExitOK, p.run("object", "rename", "Ordering.Order", "Purchase").code)
	deps := core.Deps{Build: testBuild, Log: discard(), Files: func() (core.Files, error) { return store.Open(p.dir) }}
	res := callTool(t, deps, "generate", map[string]any{})
	require.False(t, res.IsError)
	raw, err := json.Marshal(res.StructuredContent)
	require.NoError(t, err)
	var env struct {
		Data core.GenOut `json:"data"`
	}
	require.NoError(t, json.Unmarshal(raw, &env))
	truncated := false
	for _, f := range env.Data.Files {
		assert.LessOrEqual(t, len(f.Diff), core.MaxGenDiff, f.Path)
		truncated = truncated || f.Truncated
		if f.Status == "new" {
			assert.Empty(t, f.Diff, f.Path)
			assert.Positive(t, f.Added, f.Path)
		}
	}
	assert.True(t, truncated, "renaming Order rewrites most of openapi.yaml")
	text := p.run("gen", "diff")
	require.Equal(t, contract.ExitOK, text.code)
	assert.Contains(t, text.stdout, "+++ b/gen/schemas/Money.json", "text shows new files' diffs")
	assert.Greater(t, strings.Count(text.stdout, "\n"), 400)
}

// A gen command that leaves gen: as it was but writes the project's
// pending normalisation (a hand rename moves a file) says it updated
// something and lists the move.
func TestGen_NoOpThatNormalisesListsTheMove(t *testing.T) {
	for _, args := range [][]string{{"gen", "enable", "openapi"}, {"gen", "unset", "openapi", "version"}} {
		p := handEdited(t, [][3]string{{"contexts/ordering/objects/money.yaml", "name: Money\n", "name: Cash\n"}})
		r := p.run(args...)
		require.Equal(t, contract.ExitOK, r.code, r.stdout+r.stderr)
		assert.NotContains(t, r.stdout, "Unchanged", args)
		assert.Contains(t, r.stdout, "Normalised ", args)
		assert.Contains(t, r.stdout, "unchanged.", args)
		assert.Contains(t, r.stdout, "move", args)
		assert.Contains(t, r.stdout, "contexts/ordering/objects/cash.yaml", args)
		again := p.run(args...)
		assert.Contains(t, again.stdout, "Unchanged", "a second time: nothing (%v)", args)
	}
}

// Text output shows format characters escaped.
func TestPrintable_EscapesFormatCharacters(t *testing.T) {
	t.Parallel()
	assert.Equal(t, `a\u202eb\u200bc`, printable("a\u202eb\u200bc"))
	assert.Equal(t, "ünïcode", printable("ünïcode"))
}

// printable writes a format character as textsafe and the playground's
// dom.js do, past the BMP too (\ue0001, never \U000e0001): the shared
// vectors' printable cases.
func TestPrintable_Vectors(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile(filepath.Join("..", "textsafe", "testdata", "vectors.json"))
	require.NoError(t, err)
	var v struct {
		Cases []struct {
			Name      string  `json:"name"`
			In        string  `json:"in"`
			Printable *string `json:"printable"`
		} `json:"cases"`
	}
	require.NoError(t, json.Unmarshal(raw, &v))
	n := 0
	for _, c := range v.Cases {
		if c.Printable != nil {
			n++
			assert.Equal(t, *c.Printable, printable(c.In), c.Name)
		}
	}
	assert.Positive(t, n, "the vectors give printable cases")
}
