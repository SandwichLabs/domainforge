package core

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/gen"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// targetValue is a target's resolved key (output or a setting) and its
// source, from gen targets.
func targetValue(t *testing.T, d Deps, target, key string) (string, string) {
	t.Helper()
	res, err := GenTargets().Run(context.Background(), d, EmptyIn{})
	require.NoError(t, err)
	for _, tg := range res.Data.Targets {
		if tg.Name != target {
			continue
		}
		if key == gen.OutputKey {
			return tg.Output, tg.OutputSource
		}
		for _, s := range tg.Settings {
			if s.Key == key {
				return s.Value, s.Source
			}
		}
	}
	t.Fatalf("no %s.%s", target, key)
	return "", ""
}

// gen set takes each kind of key, typed and checked as gen.Resolve does;
// gen unset returns it to its default.
func TestGenSetUnset_Kinds(t *testing.T) {
	cases := []struct {
		name, target, key, value string
		file                     string // gen: as written
	}{
		{"enum", "openapi", "version", "3.1.1", "gen:\n  openapi:\n    settings:\n      version: 3.1.1\n"},
		{"bool", "openapi", "strict_responses", "true", "gen:\n  openapi:\n    settings:\n      strict_responses: true\n"},
		{"string", "openapi", "api_version", "2.0.0", "gen:\n  openapi:\n    settings:\n      api_version: 2.0.0\n"},
		{"url", "openapi", "server", "https://api.example.com", "gen:\n  openapi:\n    settings:\n      server: https://api.example.com\n"},
		{"base uri", "jsonschema", "base_uri", "https://example.com/s/", "gen:\n  jsonschema:\n    settings:\n      base_uri: https://example.com/s/\n"},
		{"path", "openapi", "output", "gen/api.json", "gen:\n  openapi:\n    output: gen/api.json\n"},
		{"dir path", "jsonschema", "output", "gen/json", "gen:\n  jsonschema:\n    output: gen/json\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ctx := context.Background()
			dir := copyTree(t)
			d := storeDeps(t, dir)
			path := filepath.Join(dir, model.ProjectFile)
			orig, _ := os.ReadFile(path)

			dry, err := GenSet().Run(ctx, d, GenSetIn{Target: c.target, Key: c.key, Value: c.value, DryRun: true})
			require.NoError(t, err)
			now, _ := os.ReadFile(path)
			assert.Equal(t, orig, now, "a dry run writes nothing")

			res, err := GenSet().Run(ctx, d, GenSetIn{Target: c.target, Key: c.key, Value: c.value})
			require.NoError(t, err)
			assert.Equal(t, ActionUpdated, res.Data.Action)
			assert.Equal(t, "setting "+c.target+"."+c.key, res.Data.Element)
			got, _ := os.ReadFile(path)
			assert.Equal(t, string(orig)+c.file, string(got))
			require.Len(t, res.Data.Files, 1)
			require.Len(t, dry.Data.Files, 1)
			assert.Equal(t, got, dry.Data.Files[0].New, "the dry run shows what the run writes")
			assert.Equal(t, orig, res.Data.Files[0].Old)
			assert.Equal(t, got, res.Data.Files[0].New)
			v, src := targetValue(t, d, c.target, c.key)
			assert.Equal(t, c.value, v)
			assert.Equal(t, gen.FromProject, src)

			again, err := GenSet().Run(ctx, d, GenSetIn{Target: c.target, Key: c.key, Value: c.value})
			require.NoError(t, err)
			assert.Equal(t, ActionUnchanged, again.Data.Action, "a second run changes nothing")
			assert.Empty(t, again.Data.Files)

			un, err := GenUnset().Run(ctx, d, GenUnsetIn{Target: c.target, Key: c.key})
			require.NoError(t, err)
			assert.Equal(t, ActionUpdated, un.Data.Action)
			got, _ = os.ReadFile(path)
			assert.Equal(t, string(orig), string(got), "unset gives the file back")
			_, src = targetValue(t, d, c.target, c.key)
			assert.Equal(t, gen.FromDefault, src)

			un, err = GenUnset().Run(ctx, d, GenUnsetIn{Target: c.target, Key: c.key})
			require.NoError(t, err)
			assert.Equal(t, ActionUnchanged, un.Data.Action)
		})
	}
}

// Every value gen set accepts resolves: for each target and key, the
// default and each listed value.
func TestGenSet_AcceptedValuesResolve(t *testing.T) {
	ctx := context.Background()
	dir := copyTree(t)
	d := storeDeps(t, dir)
	p, err := model.Load(os.DirFS(dir))
	require.NoError(t, err)
	for _, tg := range gen.Targets() {
		for _, k := range tg.Keys() {
			vals := append([]string{k.Default(p)}, k.Values...)
			for _, v := range vals {
				_, err := GenSet().Run(ctx, d, GenSetIn{Target: tg.Name, Key: k.Key, Value: v})
				require.NoError(t, err, "%s.%s = %q", tg.Name, k.Key, v)
				pp, err := model.Load(os.DirFS(dir))
				require.NoError(t, err)
				_, err = gen.Resolve(pp, nil)
				require.NoError(t, err, "%s.%s = %q resolves", tg.Name, k.Key, v)
			}
			_, err := GenUnset().Run(ctx, d, GenUnsetIn{Target: tg.Name, Key: k.Key})
			require.NoError(t, err)
		}
	}
}

// What gen set refuses, and with which code.
func TestGenSet_Refuses(t *testing.T) {
	cases := []struct {
		name               string
		target, key, value string
		code               string
		msg                string
	}{
		{"unknown target", "asyncapi", "version", "1", gen.CodeUnknownTarget, `no target "asyncapi"`},
		{"unknown key", "openapi", "colour", "red", gen.CodeBadConfig, `openapi has no setting "colour"; its settings: output, version`},
		{"key of the other target", "jsonschema", "server", "https://x.example", gen.CodeBadConfig, `jsonschema has no setting "server"`},
		{"enabled", "openapi", "enabled", "false", gen.CodeBadConfig, "gen enable and gen disable"},
		{"enum value", "openapi", "version", "3.0.0", gen.CodeBadConfig, `is "3.0.0", not one of 3.1.0, 3.1.1`},
		{"bool value", "openapi", "strict_responses", "yes", gen.CodeBadConfig, "not one of false, true"},
		{"url", "openapi", "server", "ftp://x", gen.CodeBadConfig, "http(s) URL"},
		{"text too long", "openapi", "api_version", strings.Repeat("1", 65), gen.CodeBadConfig, "longer than 64"},
		{"empty", "openapi", "api_version", "", gen.CodeBadConfig, "cannot be empty"},
		{"control characters", "openapi", "api_version", "1\x1b[2J", gen.CodeBadConfig, "control characters"},
		{"newline", "openapi", "output", "gen/a\n.yaml", gen.CodeBadConfig, "control characters"},
		{"C1 control", "openapi", "api_version", "1\u0085", gen.CodeBadConfig, "control characters"},
		{"line separator", "openapi", "api_version", "1\u20282", gen.CodeBadConfig, "control characters"},
		{"not utf-8", "openapi", "api_version", "\xff", gen.CodeBadConfig, "not UTF-8"},
		{"over 4 KiB", "openapi", "api_version", strings.Repeat("x", MaxGenValue+1), model.CodeTooLarge, "at most 4096 bytes"},
		{"output escapes", "openapi", "output", "../elsewhere.yaml", gen.CodeBadConfig, "clean path inside the project"},
		{"output absolute", "openapi", "output", "/etc/openapi.yaml", gen.CodeBadConfig, "relative"},
		{"output over the model", "openapi", "output", "contexts/x.yaml", gen.CodeBadConfig, "would overwrite the model"},
		{"output is the project file", "openapi", "output", "DomainForge.yaml", gen.CodeBadConfig, "would overwrite the model"},
		{"output hidden", "jsonschema", "output", "gen/.schemas", gen.CodeBadConfig, "hidden"},
		{"output extension", "openapi", "output", "gen/api.txt", gen.CodeBadConfig, "must end in"},
		{"outputs overlap", "openapi", "output", "gen/schemas/api.yaml", gen.CodeBadConfig, "overlap"},
		{"same output", "jsonschema", "output", "gen/openapi.yaml", gen.CodeBadConfig, "overlap"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := copyTree(t)
			path := filepath.Join(dir, model.ProjectFile)
			orig, _ := os.ReadFile(path)
			_, err := GenSet().Run(context.Background(), storeDeps(t, dir), GenSetIn{Target: c.target, Key: c.key, Value: c.value})
			require.Error(t, err)
			assert.Equal(t, contract.ExitUsage, contract.ExitCode(err))
			ps := contract.ProblemsOf(err)
			require.NotEmpty(t, ps)
			assert.Equal(t, c.code, ps[0].Code)
			assert.Contains(t, ps[0].Message, c.msg)
			assert.NotContains(t, ps[0].Message, "\x1b")
			now, _ := os.ReadFile(path)
			assert.Equal(t, orig, now, "nothing written")
		})
	}
	// A hostile target or key is not echoed.
	_, err := GenSet().Run(context.Background(), storeDeps(t, copyTree(t)), GenSetIn{Target: "a\x1b[2J", Key: "k", Value: "v"})
	assert.Contains(t, contract.ProblemsOf(err)[0].Message, "(not shown)")
	_, err = GenUnset().Run(context.Background(), storeDeps(t, copyTree(t)), GenUnsetIn{Target: "openapi", Key: strings.Repeat("k", 100)})
	assert.Contains(t, contract.ProblemsOf(err)[0].Message, "(not shown)")
	_, err = GenUnset().Run(context.Background(), storeDeps(t, copyTree(t)), GenUnsetIn{Target: "openapi", Key: "enabled"})
	assert.Equal(t, "domainforge gen enable|disable openapi", contract.ProblemsOf(err)[0].Hint)
}

// Unsetting an output whose default lands inside another target's output
// is refused like setting it.
func TestGenUnset_RefusesAnOverlap(t *testing.T) {
	ctx := context.Background()
	dir := copyTree(t)
	d := storeDeps(t, dir)
	_, err := GenSet().Run(ctx, d, GenSetIn{Target: "openapi", Key: "output", Value: "api/openapi.yaml"})
	require.NoError(t, err)
	_, err = GenSet().Run(ctx, d, GenSetIn{Target: "jsonschema", Key: "output", Value: "gen/openapi.yaml"})
	require.NoError(t, err)
	_, err = GenUnset().Run(ctx, d, GenUnsetIn{Target: "openapi", Key: "output"})
	require.Error(t, err)
	assert.Contains(t, contract.ProblemsOf(err)[0].Message, "overlap")
}

// A gen: section a hand edit broke can be repaired with gen set and gen
// unset: a change is refused only for problems it adds.
func TestGenSet_RepairsAHandEdit(t *testing.T) {
	ctx := context.Background()
	dir := copyTree(t)
	d := storeDeps(t, dir)
	path := filepath.Join(dir, model.ProjectFile)
	orig, _ := os.ReadFile(path)
	require.NoError(t, os.WriteFile(path, append(orig, "gen:\n  openapi:\n    settings:\n      version: \"2.0\" # by hand\n      colour: red\n"...), 0o644))
	_, err := GenTargets().Run(ctx, d, EmptyIn{})
	require.Error(t, err, "it does not resolve")

	// Another key can still change: it adds no problem.
	_, err = GenSet().Run(ctx, d, GenSetIn{Target: "openapi", Key: "pagination", Value: "offset"})
	require.NoError(t, err)
	_, err = GenSet().Run(ctx, d, GenSetIn{Target: "openapi", Key: "version", Value: "3.1.1"})
	require.NoError(t, err)
	_, err = GenUnset().Run(ctx, d, GenUnsetIn{Target: "openapi", Key: "colour"})
	require.Error(t, err, "colour is no key gen unset takes")
	got, _ := os.ReadFile(path)
	assert.Equal(t, string(orig)+"gen:\n  openapi:\n    settings:\n      version: 3.1.1 # by hand\n      colour: red\n      pagination: offset\n", string(got))
}

// The rest of domainforge.yaml (tool config, comments, other targets'
// entries) is kept byte for byte when the file is already in the form
// the model writes.
func TestGenSet_KeepsTheRestOfTheFile(t *testing.T) {
	ctx := context.Background()
	dir := copyTree(t)
	path := filepath.Join(dir, model.ProjectFile)
	orig, _ := os.ReadFile(path)
	rest := "# tool settings\noffline: true # stay local\ngen:\n  # the API\n  openapi:\n    enabled: true # for now\n    settings:\n      pagination: offset # clients want totals\n  jsonschema:\n    enabled: false\n"
	require.NoError(t, os.WriteFile(path, append(orig, rest...), 0o644))
	_, err := GenSet().Run(ctx, storeDeps(t, dir), GenSetIn{Target: "openapi", Key: "pagination", Value: "cursor"})
	require.NoError(t, err)
	got, _ := os.ReadFile(path)
	assert.Equal(t, string(orig)+strings.Replace(rest, "offset #", "cursor #", 1), string(got))
}

// A write the file changed under since load is a conflict; project
// restore undoes a set with the bytes it reports.
func TestGenSet_ConflictAndUndo(t *testing.T) {
	ctx := context.Background()
	dir := copyTree(t)
	d := storeDeps(t, dir)
	path := filepath.Join(dir, model.ProjectFile)
	orig, _ := os.ReadFile(path)

	res, err := GenSet().Run(ctx, d, GenSetIn{Target: "openapi", Key: "path_style", Value: "snake"})
	require.NoError(t, err)
	fc := res.Data.Files[0]
	old := string(fc.Old)
	doc := restoreDoc(t, RestoreDocFile{Path: model.ProjectFile, SHA256: sum(fc.New), Content: &old})
	_, err = ProjectRestore().Run(ctx, d, RestoreIn{Document: doc, Yes: true})
	require.NoError(t, err)
	got, _ := os.ReadFile(path)
	assert.Equal(t, orig, got, "undone byte for byte")
	_, src := targetValue(t, d, "openapi", "path_style")
	assert.Equal(t, gen.FromDefault, src)

	// The file changes by hand after it was loaded: a conflict.
	hooked := d
	files, _ := d.Files()
	hooked.Files = func() (Files, error) { return &changeAfterRead{Files: files, path: path}, nil }
	_, err = GenSet().Run(ctx, hooked, GenSetIn{Target: "openapi", Key: "path_style", Value: "snake"})
	require.Error(t, err)
	assert.Equal(t, contract.ExitConflict, contract.ExitCode(err))
	assert.Equal(t, model.CodeConflict, contract.ProblemsOf(err)[0].Code)
}

// changeAfterRead edits domainforge.yaml by hand right after its first
// read.
type changeAfterRead struct {
	Files
	path string
	done bool
}

func (c *changeAfterRead) ReadFile(name string) ([]byte, error) {
	b, err := c.Files.ReadFile(name)
	if name == model.ProjectFile && !c.done {
		c.done = true
		_ = os.WriteFile(c.path, append(slices.Clone(b), "# by hand\n"...), 0o644)
	}
	return b, err
}

// A change that would drop an anchor another key aliases is refused as a
// conflict (never a crash) and writes nothing.
func TestGenSet_AnchoredValue(t *testing.T) {
	ctx := context.Background()
	dir := copyTree(t)
	path := filepath.Join(dir, model.ProjectFile)
	orig, _ := os.ReadFile(path)
	hand := append(slices.Clone(orig), "gen:\n  openapi:\n    settings:\n      version: &v 3.1.0\n  jsonschema:\n    settings:\n      ids: *v\n"...)
	require.NoError(t, os.WriteFile(path, hand, 0o644))
	_, err := GenSet().Run(ctx, storeDeps(t, dir), GenSetIn{Target: "openapi", Key: "version", Value: "3.1.1"})
	require.Error(t, err)
	assert.Equal(t, contract.ExitConflict, contract.ExitCode(err))
	assert.Contains(t, contract.ProblemsOf(err)[0].Message, "anchor &v")
	now, _ := os.ReadFile(path)
	assert.Equal(t, hand, now, "nothing written")
	// A key no alias depends on still changes.
	_, err = GenSet().Run(ctx, storeDeps(t, dir), GenSetIn{Target: "openapi", Key: "pagination", Value: "offset"})
	require.NoError(t, err)
}
