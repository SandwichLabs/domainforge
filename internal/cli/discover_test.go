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

	"github.com/SandwichLabs/domainforge/internal/cliform"
	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/contract/contracttest"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/store"
)

// The project search (docs/project-format.md, Finding the project) as the
// native binary wires it, over a scratch tree whose top holds a .git (the
// stop) and a home beside it: no search here reaches /tmp.

func canon(dir string) string {
	abs, _ := filepath.Abs(dir)
	if r, err := filepath.EvalSymlinks(abs); err == nil {
		return r
	}
	return abs
}

func openStore(dir string) (core.Files, error) { return store.Open(dir) }

func searchIn(home string) func(string) core.ProjectSearch {
	return func(start string) core.ProjectSearch {
		return core.FindProject(core.FindIn{Start: start, Home: home, Open: openStore, RealPath: canon,
			Read: store.ReadTrusted(start), SameDir: store.SameDir})
	}
}

// discoverTree is a scratch repository (top, with .git) and a home.
func discoverTree(t *testing.T) (top, home string) {
	t.Helper()
	root := canon(t.TempDir())
	top, home = filepath.Join(root, "repo"), filepath.Join(root, "home")
	require.NoError(t, os.MkdirAll(filepath.Join(top, ".git"), 0o755))
	require.NoError(t, os.MkdirAll(home, 0o755))
	return top, home
}

func mkdir(t *testing.T, dir string) string {
	t.Helper()
	require.NoError(t, os.MkdirAll(dir, 0o755))
	return dir
}

// runFrom runs args from dir (WorkDir, no --project) with the search on.
func runFrom(t *testing.T, dir, home string, args ...string) result {
	t.Helper()
	return runWith(t, discoverOptions(dir, home), args...)
}

// discoverOptions is the native wiring of the search, from dir.
func discoverOptions(dir, home string) Options {
	return Options{
		Seams:       SchemaOnly(func(Env) core.SchemaDB { return nil }),
		OpenFiles:   openStore,
		RealPath:    canon,
		IDs:         seededIDs(11),
		WorkDir:     dir,
		FindProject: searchIn(home),
		Home:        home,
		ReadTrusted: store.ReadTrusted,
		SameDir:     store.SameDir,
	}
}

func TestDiscover_FoundAboveActsLikeProject(t *testing.T) {
	top, home := discoverTree(t)
	domain := mkdir(t, filepath.Join(top, "domain"))
	require.Equal(t, contract.ExitOK, newProject(t, domain).run("init", "Helpdesk", "-q").code)
	deep := filepath.Join(domain, "contexts", "x")
	require.NoError(t, os.MkdirAll(deep, 0o755))

	r := runFrom(t, deep, home, "validate")
	require.Equal(t, contract.ExitOK, r.code, r.stderr)
	assert.Contains(t, r.stderr, "using the project in ../.. (found above the current directory)")
	assert.Contains(t, r.stdout, "OK: 3 files checked")

	r = runFrom(t, deep, home, "validate", "-q")
	assert.NotContains(t, r.stderr, "using the project", "--quiet hides the note")

	// The envelope is the one --project gives: the search is that flag.
	found := runFrom(t, deep, home, "export", "--json")
	given := runWith(t, Options{OpenFiles: openStore, IDs: seededIDs(7)}, "export", "--json", "--project", domain)
	assert.JSONEq(t, given.stdout, found.stdout)
	assert.NotContains(t, found.stdout, "using the project")

	// A write acts on the found project.
	r = runFrom(t, deep, home, "context", "add", "Support", "-q")
	require.Equal(t, contract.ExitOK, r.code, r.stderr)
	assert.FileExists(t, filepath.Join(domain, "contexts", "support", "context.yaml"))
}

func TestDiscover_ProjectPinsAndVersionNeverSearches(t *testing.T) {
	top, home := discoverTree(t)
	require.Equal(t, contract.ExitOK, newProject(t, top).run("init", "Outer", "-q").code)
	sub := filepath.Join(top, "sub")
	require.NoError(t, os.MkdirAll(sub, 0o755))
	r := runFrom(t, sub, home, "validate", "--project", ".")
	assert.Equal(t, contract.ExitNotFound, r.code, "--project . pins the current directory")
	r = runFrom(t, sub, home, "version")
	assert.Equal(t, contract.ExitOK, r.code)
	assert.NotContains(t, r.stderr, "using the project")
}

// The not-found hint names the project one level down, and the CLI and
// MCP give one envelope (core writes it from Deps.Search).
func TestDiscover_NotFoundHintIsTheSameOverMCP(t *testing.T) {
	top, home := discoverTree(t)
	require.Equal(t, contract.ExitOK, newProject(t, mkdir(t, filepath.Join(top, "domain"))).run("init", "Helpdesk", "-q").code)

	cli := runFrom(t, top, home, "validate", "--json")
	require.Equal(t, contract.ExitNotFound, cli.code)
	env := envelope(t, cli)
	require.Len(t, env.Problems, 1)
	assert.Equal(t, "domainforge validate --project domain", env.Problems[0].Hint)
	assert.Contains(t, env.Problems[0].Message, "domain/ holds one")

	s := searchIn(home)(top)
	d := core.Deps{Build: testBuild, Log: discard(), ProjectDir: top, Search: &s, RealPath: canon, CommandLine: cliform.Args,
		Files:     func() (core.Files, error) { return store.Open(top) },
		OpenFiles: func(dir string, _ bool) (core.Files, error) { return store.Open(dir) }}
	res := callTool(t, d, "validate", map[string]any{})
	got, err := json.Marshal(res.StructuredContent)
	require.NoError(t, err)
	assert.JSONEq(t, cli.stdout, string(got))

	r := runFrom(t, top, home, "validate")
	assert.Contains(t, r.stderr, "fix: domainforge validate --project domain")

	// The hint is the whole command that ran, its arguments included, so
	// it runs as given; over MCP it is the same, rendered from the input.
	cli = runFrom(t, top, home, "rename", "Ordering.Order", "Purchase", "--kind", "object", "--json")
	require.Equal(t, contract.ExitNotFound, cli.code, cli.stdout)
	assert.Equal(t, "domainforge rename Ordering.Order Purchase --kind object --project domain", envelope(t, cli).Problems[0].Hint)
	res = callTool(t, d, "model_rename", map[string]any{"ref": "Ordering.Order", "new_name": "Purchase", "kind": "object"})
	got, err = json.Marshal(res.StructuredContent)
	require.NoError(t, err)
	assert.JSONEq(t, cli.stdout, string(got))
	r = runFrom(t, top, home, "object", "show", "Ordering.Order")
	assert.Contains(t, r.stderr, "fix: domainforge object show Ordering.Order --project domain")
}

func TestDiscover_InitRefusesInsideAModel(t *testing.T) {
	top, home := discoverTree(t)
	require.Equal(t, contract.ExitOK, newProject(t, top).run("init", "Outer", "-q").code)
	pf := filepath.Join(top, model.ProjectFile)
	data, err := os.ReadFile(pf)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(pf, append(data, "gen:\n  openapi:\n    output: api/openapi.yaml\n"...), 0o600))
	for _, dir := range []string{"contexts/inner", "gen/x", "api"} {
		mkdir(t, filepath.Join(top, filepath.FromSlash(dir)))
		for _, dry := range []bool{true, false} {
			args := []string{"init", "Inner", "--project", filepath.Join(top, filepath.FromSlash(dir))}
			if dry {
				args = append(args, "--dry-run")
			}
			r := runFrom(t, top, home, append(args, "--json")...)
			assert.Equal(t, contract.ExitUsage, r.code, "%s dry=%v: %s", dir, dry, r.stdout)
			assert.Equal(t, []string{"project.nested"}, contracttest.CodesOf(envelope(t, r).Problems), dir)
			assert.NoDirExists(t, filepath.Join(top, filepath.FromSlash(dir), "contexts"))
			assert.NoFileExists(t, filepath.Join(top, filepath.FromSlash(dir), model.ProjectFile))
		}
	}
	// Elsewhere inside it: a warning, and init goes ahead.
	r := runFrom(t, top, home, "init", "Inner", "--project", mkdir(t, filepath.Join(top, "services", "inner")), "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	assert.Contains(t, contracttest.CodesOf(envelope(t, r).Problems), "init.inside_project")
}

func TestDiscover_AgentInitWritesAtTheRoot(t *testing.T) {
	top, home := discoverTree(t)
	domain := mkdir(t, filepath.Join(top, "domain"))
	require.Equal(t, contract.ExitOK, newProject(t, domain).run("init", "Helpdesk", "-q").code)
	// An earlier run's section inside the project is left alone.
	old := "# Mine\n\n" + core.AgentBeginMarker + "\nold\n" + core.AgentEndMarker + "\n"
	require.NoError(t, os.WriteFile(filepath.Join(domain, core.AgentsFile), []byte(old), 0o600))

	r := runFrom(t, domain, home, "agent", "init", "--skill", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	env := envelope(t, r)
	var out core.AgentInitOut
	require.NoError(t, json.Unmarshal(env.Data, &out))
	assert.Equal(t, "..", out.Root)
	assert.Equal(t, []string{"agent.old_section"}, contracttest.CodesOf(env.Problems))
	agents, err := os.ReadFile(filepath.Join(top, core.AgentsFile))
	require.NoError(t, err)
	assert.Contains(t, string(agents), "The DomainForge project is in `domain/`: run `domainforge` from there, or pass `--project domain` from here")
	assert.FileExists(t, filepath.Join(top, filepath.FromSlash(core.SkillFile)))
	still, err := os.ReadFile(filepath.Join(domain, core.AgentsFile))
	require.NoError(t, err)
	assert.Equal(t, old, string(still))
	assert.Equal(t, "claude mcp add domainforge -- domainforge mcp --project domain", out.MCP[0].Command)
	for _, c := range out.MCP[1:3] {
		assert.Contains(t, c.Config, `"mcp", "--project", "domain"`, c.Client)
	}
	// Codex's config is global: its --project is the project's real path.
	codex := out.MCP[3]
	require.Equal(t, "Codex", codex.Client)
	q, err := json.Marshal(domain)
	require.NoError(t, err)
	assert.Contains(t, codex.Config, `"mcp", "--project", `+string(q))
	assert.Contains(t, codex.File, "absolute path")
	// A second run changes nothing.
	r = runFrom(t, domain, home, "agent", "init", "--skill", "--json")
	require.NoError(t, json.Unmarshal(envelope(t, r).Data, &out))
	assert.Equal(t, core.ActionUnchanged, out.Action)

	// The project at the root: today's output, byte for byte.
	top2, home2 := discoverTree(t)
	require.Equal(t, contract.ExitOK, newProject(t, top2).run("init", "Root", "-q").code)
	r = runFrom(t, top2, home2, "agent", "init", "--json")
	require.Equal(t, contract.ExitOK, r.code)
	require.NoError(t, json.Unmarshal(envelope(t, r).Data, &out))
	assert.Equal(t, ".", out.Root)
	plainDir := t.TempDir()
	plain := runWith(t, Options{OpenFiles: openStore}, "agent", "init", "--project", plainDir, "-q")
	require.Equal(t, contract.ExitOK, plain.code, plain.stderr)
	root, err := os.ReadFile(filepath.Join(top2, core.AgentsFile))
	require.NoError(t, err)
	want, err := os.ReadFile(filepath.Join(plainDir, core.AgentsFile))
	require.NoError(t, err)
	assert.NotContains(t, string(root), "The DomainForge project is in")
	assert.Equal(t, string(want), string(root), "the same file, byte for byte, as with no root to find")
}

// --quiet hides warnings and info, never an error, and never the result.
func TestQuiet_KeepsErrors(t *testing.T) {
	p := newProject(t, copyExample(t))
	r := p.run("object", "field", "add", "Ordering.Order", "gifts", "strin", "-q")
	require.Equal(t, contract.ExitOK, r.code)
	assert.Contains(t, r.stderr, "error: Order.gifts: type strin is neither a primitive nor an object in Ordering (did you mean string?)")
	assert.Contains(t, r.stderr, "fix: domainforge object field edit Ordering.Order.gifts --type string")
	assert.NotContains(t, r.stderr, "warning:")
	assert.NotContains(t, r.stderr, "info:")
	assert.True(t, strings.HasPrefix(r.stdout, "Created field Ordering.Order.gifts; 1 error to resolve.\n"), r.stdout)
	assert.Contains(t, r.stdout, "Wrote 1 file:", "the result is never hidden")
}

// A transition that creates its event says so, and a guard reading a field
// the new event lacks hints at adding it.
func TestTransitionAdd_NewEventFieldHint(t *testing.T) {
	p := newProject(t, copyExample(t))
	r := p.run("machine", "transition", "add", "Ordering.Order", "Paid", "Refunded", "--event", "RefundAsked", "--guard", "event.reason != ''")
	require.Equal(t, contract.ExitOK, r.code, r.stderr)
	assert.Contains(t, r.stdout, "also object Ordering.RefundAsked (created, no fields)")
	assert.Contains(t, r.stderr, "fix: domainforge object field add Ordering.RefundAsked reason <type>")
}

// A state the status field's enum lacks: the hint adds it to the enum as
// written, never a subset.
func TestStateMismatch_MissingStateExtendsTheEnum(t *testing.T) {
	p := newProject(t, copyExample(t))
	r := p.run("machine", "state", "add", "Ordering.Order", "Disputed", "--terminal", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	var hint string
	for _, pr := range envelope(t, r).Problems {
		if pr.Code == "machine.state_mismatch" {
			hint = pr.Hint
		}
	}
	require.NotEmpty(t, hint)
	assert.True(t, strings.HasPrefix(hint, "domainforge object field edit Ordering.Order.status --enum '"), hint)
	assert.True(t, strings.HasSuffix(hint, ",disputed'"), hint)
}
