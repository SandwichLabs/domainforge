package core

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
		{"over 1 KiB", "openapi", "api_version", strings.Repeat("x", MaxGenValue+1), model.CodeTooLarge, "at most 1024 bytes"},
		{"server over 1 KiB", "openapi", "server", "https://x.example/" + strings.Repeat("x", MaxGenValue), model.CodeTooLarge, "at most 1024 bytes"},
		{"byte order mark", "openapi", "api_version", "\ufeff1.0", gen.CodeBadConfig, "byte order mark"},
		{"bidi override", "openapi", "api_version", "1.0\u202e", gen.CodeBadConfig, "bidirectional"},
		{"bidi isolate", "openapi", "output", "gen/\u2066a.yaml", gen.CodeBadConfig, "bidirectional"},
		{"url with a space", "openapi", "server", "https://x.example/a b", gen.CodeBadConfig, "no spaces"},
		{"url with a space in the host", "openapi", "server", "https://x .example", gen.CodeBadConfig, "http(s) URL"},
		{"output segment over 255", "openapi", "output", "gen/" + strings.Repeat("a", 256) + ".yaml", gen.CodeBadConfig, "longer than 255 bytes"},
		{"output segment with a space", "openapi", "output", "gen /api.yaml", gen.CodeBadConfig, "starts or ends with a space"},
		{"output leading space", "openapi", "output", " gen/api.yaml", gen.CodeBadConfig, "starts or ends with a space"},
		{"output inside a model file", "openapi", "output", "glossary.yaml/x.yaml", gen.CodeBadConfig, "inside a model file"},
		{"output inside a model file, any case", "openapi", "output", "Requirements.YAML/x.yaml", gen.CodeBadConfig, "inside a model file"},
		{"output inside a file", "openapi", "output", "gen/openapi.yaml/x.yaml", gen.CodeBadConfig, "which is a file"},
		{"output escapes", "openapi", "output", "../elsewhere.yaml", gen.CodeBadConfig, "clean path inside the project"},
		{"output absolute", "openapi", "output", "/etc/openapi.yaml", gen.CodeBadConfig, "relative"},
		{"output over the model", "openapi", "output", "contexts/x.yaml", gen.CodeBadConfig, "would overwrite the model"},
		{"output is the project file", "openapi", "output", "DomainForge.yaml", gen.CodeBadConfig, "would overwrite the model"},
		{"output hidden", "jsonschema", "output", "gen/.schemas", gen.CodeBadConfig, "hidden"},
		{"output extension", "openapi", "output", "gen/api.txt", gen.CodeBadConfig, "must end in"},
		{"outputs overlap", "openapi", "output", "gen/schemas/api.yaml", gen.CodeBadConfig, "overlap"},
		{"same output", "jsonschema", "output", "gen/openapi.yaml", gen.CodeBadConfig, "is a file; this target writes a directory"},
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
	t.Parallel()
	ctx := context.Background()
	dir := copyTree(t)
	d := storeDeps(t, dir)
	_, err := GenSet().Run(ctx, d, GenSetIn{Target: "openapi", Key: "output", Value: "api/openapi.yaml"})
	require.NoError(t, err)
	_, err = GenSet().Run(ctx, d, GenSetIn{Target: "jsonschema", Key: "output", Value: "gen"})
	require.NoError(t, err)
	_, err = GenUnset().Run(ctx, d, GenUnsetIn{Target: "openapi", Key: "output"})
	require.Error(t, err)
	assert.Contains(t, contract.ProblemsOf(err)[0].Message, "overlap")
}

// A gen: section a hand edit broke can be repaired with gen set and gen
// unset: a change is refused only for problems it adds.
func TestGenSet_RepairsAHandEdit(t *testing.T) {
	t.Parallel()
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
	got, _ := os.ReadFile(path)
	assert.Equal(t, string(orig)+"gen:\n  openapi:\n    settings:\n      version: 3.1.1 # by hand\n      colour: red\n      pagination: offset\n", string(got))

	// gen settings shows every key, the undeclared one with its problem,
	// where gen targets fails.
	res, err := GenSettings().Run(ctx, d, EmptyIn{})
	require.NoError(t, err)
	require.NotEmpty(t, res.Problems)
	keys := res.Data.Targets[0].Keys
	colour := keys[len(keys)-1]
	assert.Equal(t, GenSettingInfo{Key: "colour", Value: "red", Source: gen.FromProject, Values: []string{},
		Problem: colour.Problem}, colour)
	assert.Contains(t, colour.Problem, "is not a setting of openapi")
	assert.Equal(t, "output", keys[0].Key)
	assert.Equal(t, gen.KindPath, keys[0].Kind)

	// gen unset removes a key the target does not declare (only one the
	// file sets): then gen targets works again.
	_, err = GenUnset().Run(ctx, d, GenUnsetIn{Target: "openapi", Key: "nope"})
	require.Error(t, err, "nope is not in the file")
	assert.Contains(t, contract.ProblemsOf(err)[0].Message, `openapi has no setting "nope"`)
	_, err = GenUnset().Run(ctx, d, GenUnsetIn{Target: "openapi", Key: "colour"})
	require.NoError(t, err)
	got, _ = os.ReadFile(path)
	assert.Equal(t, string(orig)+"gen:\n  openapi:\n    settings:\n      version: 3.1.1 # by hand\n      pagination: offset\n", string(got))
	_, err = GenTargets().Run(ctx, d, EmptyIn{})
	require.NoError(t, err)
	res, err = GenSettings().Run(ctx, d, EmptyIn{})
	require.NoError(t, err)
	assert.Empty(t, res.Problems)
	for _, k := range res.Data.Targets[0].Keys {
		assert.Empty(t, k.Problem, k.Key)
		assert.True(t, k.Declared, k.Key)
	}
}

// Unsetting one of two broken keys is not refused for the other one.
func TestGenUnset_OneOfTwoBrokenKeys(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := copyTree(t)
	d := storeDeps(t, dir)
	path := filepath.Join(dir, model.ProjectFile)
	orig, _ := os.ReadFile(path)
	require.NoError(t, os.WriteFile(path, append(orig, "gen:\n  openapi:\n    settings:\n      version: \"2.0\"\n      colour: red\n"...), 0o644))
	_, err := GenUnset().Run(ctx, d, GenUnsetIn{Target: "openapi", Key: "version"})
	require.NoError(t, err)
	_, err = GenUnset().Run(ctx, d, GenUnsetIn{Target: "openapi", Key: "colour"})
	require.NoError(t, err)
	got, _ := os.ReadFile(path)
	assert.Equal(t, string(orig), string(got))
}

// Every output gen set accepts leaves gen targets and a dry run working.
func TestGenSet_AcceptedOutputKeepsGenTargetsWorking(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, c := range []struct {
		target, out string
		ok          bool
	}{
		{"openapi", "api/openapi.yaml", true}, {"openapi", "gen/v2/api.json", true}, {"openapi", "openapi.yml", true},
		{"openapi", "gen/schemas2/api.yaml", true}, {"openapi", "a b/api.yaml", true}, {"jsonschema", "schemas", true},
		{"jsonschema", "gen/json/v1", true}, {"jsonschema", "gen/api", true},
		{"openapi", "gen/" + strings.Repeat("a", 250) + ".yaml", true},
		{"jsonschema", strings.Repeat("d/", 384), true}, // 768 bytes: its files still fit 1 KiB
		{"jsonschema", strings.Repeat("d/", 384) + "x", false},
		{"jsonschema", "gen/openapi.yaml/s", false}, // under openapi's file
		{"openapi", "gen/schemas/x/api.yaml", false},
	} {
		c.out = strings.TrimSuffix(c.out, "/")
		dir := copyTree(t)
		d := storeDeps(t, dir)
		_, err := GenSet().Run(ctx, d, GenSetIn{Target: c.target, Key: "output", Value: c.out})
		if !c.ok {
			assert.Error(t, err, "%s output %s is refused", c.target, c.out)
			continue
		}
		require.NoError(t, err, "%s output %s is accepted", c.target, c.out)
		_, err = GenTargets().Run(ctx, d, EmptyIn{})
		assert.NoError(t, err, "%s output %s", c.target, c.out)
		_, err = GenAll().Run(ctx, d, GenAllIn{DryRun: true})
		assert.NoError(t, err, "%s output %s", c.target, c.out)
	}
}

// The files are checked too: a link on the output's way, at the output,
// and a change after which gen targets could not plan (a directory the
// default output needs is a file now) are refused.
func TestGenSetUnset_OutputAgainstTheFiles(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := copyTree(t)
	d := storeDeps(t, dir)
	outside := t.TempDir()
	require.NoError(t, os.Symlink(outside, filepath.Join(dir, "linked")))
	require.NoError(t, os.Symlink(filepath.Join(outside, "api.yaml"), filepath.Join(dir, "api.yaml")))
	for _, out := range []string{"linked/api.yaml", "linked", "api.yaml"} {
		target := "openapi"
		if out == "linked" {
			target = "jsonschema"
		}
		_, err := GenSet().Run(ctx, d, GenSetIn{Target: target, Key: "output", Value: out})
		require.Error(t, err, out)
		assert.Contains(t, contract.ProblemsOf(err)[0].Message, "symbolic link", out)
	}

	// A directory where the openapi file would go, a file where the
	// jsonschema directory would.
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "gen", "dir.yaml"), 0o755))
	_, err := GenSet().Run(ctx, d, GenSetIn{Target: "openapi", Key: "output", Value: "gen/dir.yaml"})
	require.Error(t, err)
	assert.Contains(t, contract.ProblemsOf(err)[0].Message, "is a directory; this target writes a file")

	// jsonschema writes elsewhere; then its default directory becomes a
	// file: unsetting the output would make gen targets fail.
	_, err = GenSet().Run(ctx, d, GenSetIn{Target: "jsonschema", Key: "output", Value: "gen/json"})
	require.NoError(t, err)
	require.NoError(t, os.RemoveAll(filepath.Join(dir, "gen", "schemas")))
	require.NoError(t, os.Remove(filepath.Join(dir, "gen", ".manifest"))) // it lists files in there
	require.NoError(t, os.WriteFile(filepath.Join(dir, "gen", "schemas"), []byte("x"), 0o644))
	_, err = GenTargets().Run(ctx, d, EmptyIn{})
	require.NoError(t, err, "it works before")
	before, _ := os.ReadFile(filepath.Join(dir, model.ProjectFile))
	_, err = GenUnset().Run(ctx, d, GenUnsetIn{Target: "jsonschema", Key: "output"})
	require.Error(t, err)
	assert.Equal(t, gen.CodeBadConfig, contract.ProblemsOf(err)[0].Code)
	assert.Contains(t, contract.ProblemsOf(err)[0].Message, "gen targets would fail")
	after, _ := os.ReadFile(filepath.Join(dir, model.ProjectFile))
	assert.Equal(t, string(before), string(after), "nothing written")
}

// A gen set or unset that changes nothing in gen: but still writes the
// project's pending normalisation (a hand rename moves a file) says it
// changed something, and lists the move.
func TestGenUnset_NoOpThatNormalises(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := copyTree(t)
	d := storeDeps(t, dir)
	money := filepath.Join(dir, "contexts", "ordering", "objects", "money.yaml")
	data, _ := os.ReadFile(money)
	require.NoError(t, os.WriteFile(money, []byte(strings.Replace(string(data), "name: Money\n", "name: Cash\n", 1)), 0o644))
	res, err := GenUnset().Run(ctx, d, GenUnsetIn{Target: "openapi", Key: "version"})
	require.NoError(t, err)
	assert.Equal(t, ActionUpdated, res.Data.Action, "it wrote something")
	assert.True(t, slices.ContainsFunc(res.Data.Files, func(f FileChange) bool { return f.Op == "move" }), "%+v", res.Data.Files)
	assert.False(t, slices.ContainsFunc(res.Data.Files, func(f FileChange) bool { return f.Path == model.ProjectFile }))
	assert.True(t, slices.ContainsFunc(res.Problems, func(p contract.Problem) bool { return p.Code == CodeNormalised }))
	res, err = GenUnset().Run(ctx, d, GenUnsetIn{Target: "openapi", Key: "version"})
	require.NoError(t, err)
	assert.Equal(t, ActionUnchanged, res.Data.Action, "a second time: nothing")
	res2, err := GenEnable().Run(ctx, d, GenToggleIn{Target: "openapi"})
	require.NoError(t, err)
	assert.Equal(t, ActionUnchanged, res2.Data.Action)
}

// The rest of domainforge.yaml (tool config, comments, other targets'
// entries) is kept byte for byte when the file is already in the form
// the model writes.
func TestGenSet_KeepsTheRestOfTheFile(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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

// After the output moves, the file the target wrote before is stale: a
// dry run lists it (never removed, gen.stale_output says to remove it by
// hand), a run leaves it, and gen targets does not count it.
func TestGenSet_MovedOutputLeavesAStaleFile(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := copyTree(t)
	d := storeDeps(t, dir)
	_, err := GenSet().Run(ctx, d, GenSetIn{Target: "openapi", Key: "output", Value: "api/openapi.yaml"})
	require.NoError(t, err)
	dry, err := GenAll().Run(ctx, d, GenAllIn{DryRun: true})
	require.NoError(t, err)
	i := slices.IndexFunc(dry.Data.Files, func(f GenFile) bool { return f.Path == "gen/openapi.yaml" })
	require.GreaterOrEqual(t, i, 0)
	assert.Equal(t, gen.StatusStale, dry.Data.Files[i].Status)
	assert.Empty(t, dry.Data.Files[i].Diff)
	assert.Equal(t, 1, dry.Data.Totals.Stale)
	j := slices.IndexFunc(dry.Problems, func(p contract.Problem) bool { return p.Code == gen.CodeStaleOutput })
	require.GreaterOrEqual(t, j, 0)
	assert.Equal(t, "gen/openapi.yaml", dry.Problems[j].Location)
	assert.Contains(t, dry.Problems[j].Hint, "by hand")

	run, err := GenAll().Run(ctx, d, GenAllIn{})
	require.NoError(t, err)
	assert.Equal(t, 1, run.Data.Totals.Stale)
	_, err = os.Stat(filepath.Join(dir, "gen", "openapi.yaml"))
	require.NoError(t, err, "never removed")
	tg, err := GenTargets().Run(ctx, d, EmptyIn{})
	require.NoError(t, err)
	assert.Equal(t, StateUpToDate, tg.Data.Targets[0].State, "the stale file is not the target's now")
	again, err := GenAll().Run(ctx, d, GenAllIn{DryRun: true})
	require.NoError(t, err)
	assert.Zero(t, again.Data.Totals.New+again.Data.Totals.Changed+again.Data.Totals.Removed, "a second run changes nothing")
}

// Without gen/ on disk, an output under another target's file path is
// still refused: no file is there to trip on, but no run could write it.
func TestGenSet_OutputUnderAFileOutput(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := copyTree(t)
	require.NoError(t, os.RemoveAll(filepath.Join(dir, "gen")))
	d := storeDeps(t, dir)
	_, err := GenSet().Run(ctx, d, GenSetIn{Target: "jsonschema", Key: "output", Value: "gen/openapi.yaml/s"})
	require.Error(t, err)
	assert.Contains(t, contract.ProblemsOf(err)[0].Message, "overlap")
	_, err = GenAll().Run(ctx, d, GenAllIn{})
	require.NoError(t, err)
	_, err = GenTargets().Run(ctx, d, EmptyIn{})
	require.NoError(t, err)
}

// Keys a hand edit put under settings: that clash with a target's own
// (enabled, output: indented a level too deep), or that have edge spaces
// or control characters, are removed with gen unset TARGET settings.KEY;
// output alone still means the output.
func TestGenUnset_SettingsPrefix(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := copyTree(t)
	d := storeDeps(t, dir)
	path := filepath.Join(dir, model.ProjectFile)
	orig, _ := os.ReadFile(path)
	require.NoError(t, os.WriteFile(path, append(orig, "gen:\n  openapi:\n    output: gen/api.yaml\n    settings:\n      enabled: false\n      output: x.yaml\n      \" sp \": a\n      \"c\\x1bd\": b\n"...), 0o644))
	_, err := GenTargets().Run(ctx, d, EmptyIn{})
	require.Error(t, err)

	_, err = GenUnset().Run(ctx, d, GenUnsetIn{Target: "openapi", Key: "enabled"})
	require.Error(t, err)
	assert.Contains(t, contract.ProblemsOf(err)[0].Message, "settings.enabled")
	for _, k := range []string{"settings.enabled", "settings.output", "settings. sp ", "settings.c\x1bd"} {
		_, err = GenUnset().Run(ctx, d, GenUnsetIn{Target: "openapi", Key: k})
		require.NoError(t, err, k)
	}
	_, err = GenUnset().Run(ctx, d, GenUnsetIn{Target: "openapi", Key: "settings.enabled"})
	require.Error(t, err, "gone now")
	got, _ := os.ReadFile(path)
	assert.Equal(t, string(orig)+"gen:\n  openapi:\n    output: gen/api.yaml\n", string(got), "the output stays")
	_, err = GenTargets().Run(ctx, d, EmptyIn{})
	require.NoError(t, err)
}

// A one-off output (gen <target> --output) neither makes the configured
// output stale nor is stale itself on the next run: its files are not the
// target's. Only a configured output that moved leaves stale files, one
// gen.stale_output per target listing them.
func TestGen_OneOffOutputIsNotStale(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := copyTree(t)
	d := storeDeps(t, dir)
	run, err := GenJsonschema().Run(ctx, d, GenTargetIn{Output: "tmp/schemas"})
	require.NoError(t, err)
	assert.Zero(t, run.Data.Totals.Stale, "the configured files are not stale")
	assert.False(t, slices.ContainsFunc(run.Problems, func(p contract.Problem) bool { return p.Code == gen.CodeStaleOutput }))
	man, _ := os.ReadFile(filepath.Join(dir, "gen", ".manifest"))
	assert.Contains(t, string(man), `"one_off": true`)

	dry, err := GenAll().Run(ctx, d, GenAllIn{DryRun: true})
	require.NoError(t, err)
	assert.Zero(t, dry.Data.Totals.Stale, "nor the one-off files on a normal run")
	assert.Zero(t, dry.Data.Totals.Removed, "and never removed")
	for _, f := range dry.Data.Files {
		assert.NotContains(t, f.Path, "tmp/", "a one-off output's files are not the target's")
	}

	// The configured output moves: its old files are stale, one problem.
	_, err = GenSet().Run(ctx, d, GenSetIn{Target: "jsonschema", Key: "output", Value: "gen/json"})
	require.NoError(t, err)
	dry, err = GenAll().Run(ctx, d, GenAllIn{DryRun: true})
	require.NoError(t, err)
	assert.Greater(t, dry.Data.Totals.Stale, 1)
	var stale []contract.Problem
	for _, p := range dry.Problems {
		if p.Code == gen.CodeStaleOutput {
			stale = append(stale, p)
		}
	}
	require.Len(t, stale, 1, "one per target")
	assert.Contains(t, stale[0].Message, "gen/schemas/Order.json")
	assert.Contains(t, stale[0].Message, "jsonschema generated")
}

// countDeps is storeDeps with a generation counter.
func countDeps(t *testing.T, dir string) (Deps, *atomic.Int64) {
	d := storeDeps(t, dir)
	d.generations = &atomic.Int64{}
	return d, d.generations
}

// gen set and unset generate only for a real change that resolves, once
// when it plans; no-ops and refusals generate nothing.
func TestGenSet_GeneratesOnlyWhenItMatters(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	d, n := countDeps(t, copyTree(t))
	_, err := GenSet().Run(ctx, d, GenSetIn{Target: "openapi", Key: "version", Value: "3.1.1"})
	require.NoError(t, err)
	assert.EqualValues(t, 1, n.Swap(0), "a real change: one generation")
	_, err = GenSet().Run(ctx, d, GenSetIn{Target: "openapi", Key: "version", Value: "3.1.1"})
	require.NoError(t, err)
	assert.EqualValues(t, 0, n.Swap(0), "a no-op")
	_, err = GenUnset().Run(ctx, d, GenUnsetIn{Target: "openapi", Key: "pagination"})
	require.NoError(t, err)
	assert.EqualValues(t, 0, n.Swap(0), "unset of a default")
	_, err = GenSet().Run(ctx, d, GenSetIn{Target: "openapi", Key: "output", Value: "gen/schemas/api.yaml"})
	require.Error(t, err)
	assert.EqualValues(t, 0, n.Swap(0), "refused at Resolve")
	_, err = GenEnable().Run(ctx, d, GenToggleIn{Target: "openapi"})
	require.NoError(t, err)
	assert.EqualValues(t, 0, n.Swap(0))
}

// A settings: section with thousands of keys is one problem, gen settings
// lists at most 64 of them and names the target's settings once, and an
// unset of one key generates nothing (gen: still does not resolve).
func TestGenSettings_ManyKeysBomb(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := copyTree(t)
	d, n := countDeps(t, dir)
	path := filepath.Join(dir, model.ProjectFile)
	orig, _ := os.ReadFile(path)
	var b strings.Builder
	b.WriteString("gen:\n  openapi:\n    settings:\n")
	for i := range 50000 {
		fmt.Fprintf(&b, "      k%05d: v\n", i)
	}
	require.NoError(t, os.WriteFile(path, append(orig, b.String()...), 0o644))
	_, err := GenTargets().Run(ctx, d, EmptyIn{})
	require.Error(t, err)
	ps := contract.ProblemsOf(err)
	require.Len(t, ps, 1)
	assert.Contains(t, ps[0].Message, "openapi has more than 64 settings keys")

	res, err := GenSettings().Run(ctx, d, EmptyIn{})
	require.NoError(t, err)
	assert.Len(t, res.Problems, 1)
	keys := res.Data.Targets[0].Keys
	assert.Len(t, keys, len(gen.TargetNamed("openapi").Keys())+64)
	assert.Contains(t, res.Data.Targets[0].Problem, "sets 50000 keys openapi does not have")
	assert.Contains(t, res.Data.Targets[0].Problem, "the first 64 are listed")
	out, _ := json.Marshal(res)
	assert.Less(t, len(out), 32<<10, "bounded")
	assert.NotContains(t, keys[len(keys)-1].Problem, "its settings")

	_, err = GenUnset().Run(ctx, d, GenUnsetIn{Target: "openapi", Key: "k00000"})
	require.NoError(t, err)
	assert.EqualValues(t, 0, n.Load(), "no generation while gen: does not resolve")
}

// Messages cut a long value they repeat, and name files as the project
// does, never by absolute path.
func TestGenSet_MessagesStayShort(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := copyTree(t)
	d := storeDeps(t, dir)
	_, err := GenSet().Run(ctx, d, GenSetIn{Target: "openapi", Key: "server", Value: "ftp://" + strings.Repeat("x", 500)})
	require.Error(t, err)
	msg := contract.ProblemsOf(err)[0].Message
	assert.Contains(t, msg, "…")
	assert.Less(t, len(msg), 300)
	for _, v := range []string{"1.0\u200b", "1\u00ad0", "\u2060x"} {
		_, err = GenSet().Run(ctx, d, GenSetIn{Target: "openapi", Key: "api_version", Value: v})
		require.Error(t, err, "%q", v)
	}

	_, err = GenSet().Run(ctx, d, GenSetIn{Target: "jsonschema", Key: "output", Value: "gen/json"})
	require.NoError(t, err)
	require.NoError(t, os.RemoveAll(filepath.Join(dir, "gen", "schemas")))
	require.NoError(t, os.Remove(filepath.Join(dir, "gen", ".manifest")))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "gen", "schemas"), []byte("x"), 0o644))
	_, err = GenUnset().Run(ctx, d, GenUnsetIn{Target: "jsonschema", Key: "output"})
	require.Error(t, err)
	msg = contract.ProblemsOf(err)[0].Message
	assert.Contains(t, msg, "cannot read gen/schemas/")
	assert.NotContains(t, msg, dir)
}
