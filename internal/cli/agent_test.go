//go:build !js

package cli

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/contract/contracttest"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/mcp"
	"github.com/SandwichLabs/domainforge/internal/model"
)

func TestAgent_Golden(t *testing.T) {
	cases := []struct {
		name     string
		args     []string
		wantCode int
	}{
		{"agent_describe.txt", []string{"agent", "describe"}, contract.ExitOK},
		{"agent_describe_op.json", []string{"agent", "describe", "--op", "object add", "--json"}, contract.ExitOK},
		{"agent_describe_op.txt", []string{"agent", "describe", "--op", "rm"}, contract.ExitOK},
		{"agent_describe_unknown.json", []string{"agent", "describe", "--op", "frobnicate", "--json"}, contract.ExitNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := run(t, nil, tc.args...)
			assert.Equal(t, tc.wantCode, r.code, r.stderr)
			golden(t, tc.name, r.stdout)
		})
	}
}

// agent init writes AGENTS.md (and the skill) once; a second run changes
// nothing, and text outside the markers is kept byte for byte.
func TestAgentInit(t *testing.T) {
	dir := t.TempDir()
	p := newProject(t, dir)

	r := p.run("agent", "init", "--dry-run")
	require.Equal(t, contract.ExitOK, r.code, r.stderr)
	golden(t, "agent_init_dry_run.txt", r.stdout)
	assert.NoFileExists(t, filepath.Join(dir, "AGENTS.md"))

	r = p.run("agent", "init", "--skill", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stderr)
	golden(t, "agent_init.json", r.stdout)
	agents, err := os.ReadFile(filepath.Join(dir, "AGENTS.md"))
	require.NoError(t, err)
	golden(t, "agent_init_AGENTS.md", string(agents))
	skill, err := os.ReadFile(filepath.Join(dir, ".claude", "skills", "domainforge", "SKILL.md"))
	require.NoError(t, err)
	golden(t, "agent_init_SKILL.md", string(skill))

	r = p.run("agent", "init", "--skill", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stderr)
	env := envelope(t, r)
	var out core.AgentInitOut
	require.NoError(t, json.Unmarshal(env.Data, &out))
	assert.Equal(t, core.ActionUnchanged, out.Action)
	assert.Empty(t, out.Files)

	// Hand-written text around the section survives an update.
	mine := "# Ours\r\n\r\nKeep this.\r\n\r\n" + core.AgentBeginMarker + "\r\nstale\r\n" + core.AgentEndMarker + "\r\ntrailing  \r\n"
	writeFile(t, filepath.Join(dir, "AGENTS.md"), mine)
	r = p.run("agent", "init", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stderr)
	got, err := os.ReadFile(filepath.Join(dir, "AGENTS.md"))
	require.NoError(t, err)
	assert.Regexp(t, `^# Ours\r\n\r\nKeep this\.\r\n\r\n<!-- domainforge:begin -->\r\n## DomainForge\r\n`, string(got))
	assert.Regexp(t, "\r\n<!-- domainforge:end -->\r\ntrailing  \r\n$", string(got))
	assert.NotContains(t, string(got), "stale")

	writeFile(t, filepath.Join(dir, "AGENTS.md"), core.AgentBeginMarker+"\n")
	r = p.run("agent", "init", "--json")
	assert.Equal(t, contract.ExitConflict, r.code)
	assert.Equal(t, []string{"agent.bad_markers"}, contracttest.CodesOf(envelope(t, r).Problems))
}

// The catalog's input schemas are the ones MCP clients see, and the
// annotations agree with read_only and destructive.
func TestAgentDescribe_MatchesMCP(t *testing.T) {
	r := run(t, nil, "agent", "describe", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stderr)
	var c core.Catalog
	require.NoError(t, json.Unmarshal(envelope(t, r).Data, &c))

	ctx := context.Background()
	clientT, serverT := sdk.NewInMemoryTransports()
	ss, err := mcp.NewServer(core.Deps{Log: discard()}).Connect(ctx, serverT, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ss.Close() })
	cs, err := sdk.NewClient(&sdk.Implementation{Name: "catalog-test", Version: "0"}, nil).Connect(ctx, clientT, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = cs.Close() })
	tools, err := cs.ListTools(ctx, nil)
	require.NoError(t, err)

	byName := map[string]*sdk.Tool{}
	for _, tool := range tools.Tools {
		byName[tool.Name] = tool
	}
	n := 0
	var hinted []string
	for _, op := range c.Operations {
		if op.Tool == nil {
			continue
		}
		n++
		tool := byName[*op.Tool]
		require.NotNil(t, tool, *op.Tool)
		// The gone inputs are MCP's alone: the catalog lists what a tool
		// takes (docs/contract.md, Gone inputs).
		var in map[string]any
		require.NoError(t, json.Unmarshal([]byte(jsonOf(t, tool.InputSchema)), &in))
		for _, g := range core.GoneInputs(*op.Tool) {
			props, _ := in["properties"].(map[string]any) //nolint:errcheck // a tool's input schema has properties
			require.Contains(t, props, g.Name, *op.Tool)
			delete(props, g.Name)
		}
		assert.JSONEq(t, jsonOf(t, in), jsonOf(t, op.InputSchema), *op.Tool)
		assert.Equal(t, op.ReadOnly, tool.Annotations.ReadOnlyHint, *op.Tool)
		if op.Destructive {
			require.NotNil(t, tool.Annotations.DestructiveHint, *op.Tool)
			assert.True(t, *tool.Annotations.DestructiveHint, *op.Tool)
			hinted = append(hinted, *op.Tool)
		} else {
			assert.Nil(t, tool.Annotations.DestructiveHint, *op.Tool)
		}
		// MCP's output schema is the envelope; its data is the catalog's,
		// cut below two levels (docs/contract.md, Output schemas and the size
		// of the tool list), and the tools an agent does not branch on list
		// none.
		if core.NoOutputSchema(*op.Tool) {
			assert.Nil(t, tool.OutputSchema, *op.Tool)
			continue
		}
		var full jsonschema.Schema
		require.NoError(t, json.Unmarshal([]byte(jsonOf(t, c.Schemas[op.OutputType])), &full))
		var out map[string]any
		require.NoError(t, json.Unmarshal([]byte(jsonOf(t, tool.OutputSchema)), &out))
		props, ok := out["properties"].(map[string]any)
		require.True(t, ok, *op.Tool)
		data := props["data"]
		assert.JSONEq(t, jsonOf(t, core.CutSchema(&full, core.OutputCutDepth)), jsonOf(t, stripNull(data)), *op.Tool)
	}
	assert.Equal(t, len(tools.Tools), n, "every tool is in the catalog")
	// Removals, and generate: a write removes the generated files the model
	// no longer makes and, with yes, replaces files edited by hand.
	assert.Equal(t, []string{"generate", "model_rm"}, hinted, "only removals carry destructiveHint")
}

// stripNull undoes what the envelope adds to data: ["null", "object"] and
// its description.
func stripNull(s any) any {
	m, ok := s.(map[string]any)
	if !ok {
		return s
	}
	delete(m, "description")
	if types, ok := m["type"].([]any); ok && len(types) == 2 && types[0] == "null" {
		m["type"] = types[1]
	}
	return m
}

func jsonOf(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return string(b)
}

// The catalog's global flags are the root command's persistent flags.
func TestAgentDescribe_GlobalFlags(t *testing.T) {
	t.Parallel()
	root := newRootCmd(newApp(Options{}, io.Discard, io.Discard))
	var got []core.CatalogFlag
	root.PersistentFlags().VisitAll(func(f *pflag.Flag) {
		got = append(got, core.CatalogFlag{Name: f.Name, Short: f.Shorthand, Type: f.Value.Type(), Usage: f.Usage})
	})
	var want []core.CatalogFlag
	for _, f := range core.GlobalFlags() {
		f.Key = ""
		want = append(want, f)
	}
	assert.ElementsMatch(t, want, got)
}

// The apply document AGENTS.md shows applies cleanly to a new project.
func TestAgentExample_Applies(t *testing.T) {
	p := newProject(t, t.TempDir())
	p.schema = knownTerms{}
	r := p.run("init", "Shop", "--namespace", "com.example.shop", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	p.stdin = core.AgentExample
	r = p.run("apply", "-f", "-", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	r = p.run("validate", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	assert.Empty(t, envelope(t, r).Problems)
}

// Every command, flag and tool the AGENTS.md guidance names exists (each
// --flag after a domainforge command is one of that command's or a global
// flag), and its
// claims about dry runs and --if-not-exists hold for the catalog.
func TestAgentGuide_ClaimsMatchTheCatalog(t *testing.T) {
	r := run(t, nil, "agent", "describe", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stderr)
	var c core.Catalog
	require.NoError(t, json.Unmarshal(envelope(t, r).Data, &c))
	byCmd := map[string]core.CatalogOp{}
	tools := map[string]bool{}
	for _, op := range c.Operations {
		byCmd[op.Command] = op
		if op.Tool != nil {
			tools[*op.Tool] = true
		}
	}
	global := map[string]bool{}
	for _, f := range c.GlobalFlags {
		global["--"+f.Name] = true
	}

	guide, err := os.ReadFile(filepath.Join(goldenDir, "agent_init_AGENTS.md"))
	require.NoError(t, err)
	spans := regexp.MustCompile("`([^`\n]+)`").FindAllStringSubmatch(string(guide), -1)
	commands := 0
	for _, m := range spans {
		span := m[1]
		// A command form names its command in full, so the checks below
		// hold its flags to that command's (a bare `schema suggest --all`
		// would escape them); a lone flag (`--dry-run`) is not a form.
		if !strings.HasPrefix(span, "-") && regexp.MustCompile(` --?[a-z]`).MatchString(span) {
			assert.True(t, strings.HasPrefix(span, "domainforge "), "%q: a command form without domainforge, whose flags are unchecked", span)
		}
		if !strings.HasPrefix(span, "domainforge ") {
			if regexp.MustCompile(`^(model|schema|db|project)_[a-z_]+$`).MatchString(span) {
				assert.True(t, tools[span], "the guide names the MCP tool %q, which does not exist", span)
			}
			continue
		}
		words := strings.Fields(strings.TrimPrefix(span, "domainforge "))
		if words[0] == "mcp" {
			continue // a platform command, not an operation
		}
		var op core.CatalogOp
		found := false
		for n := len(words); n > 0 && !found; n-- {
			op, found = byCmd[strings.Join(words[:n], " ")]
		}
		require.True(t, found, "the guide names %q, which is no command", span)
		commands++
		own := map[string]bool{}
		for _, f := range op.Flags {
			own["--"+f.Name] = true
			if f.Short != "" {
				own["-"+f.Short] = true
			}
		}
		for _, w := range words {
			if strings.HasPrefix(w, "-") {
				assert.True(t, own[w] || global[w], "%q: %s has no flag %s", span, op.Command, w)
			}
		}
	}
	assert.Greater(t, commands, 10)

	for _, op := range c.Operations {
		props := map[string]bool{}
		for _, f := range op.Flags {
			props[f.Property] = true
		}
		if op.Name == "gen.run" {
			assert.True(t, props["write"], "the guide says gen run is a dry run unless --write")
		} else if !op.ReadOnly && op.Name != "db.pull" && op.Name != "embed.pull" {
			assert.True(t, props["dry_run"], "the guide says every write but the downloads takes --dry-run; %s does not", op.Command)
		}
		if strings.HasSuffix(op.Command, " add") {
			assert.True(t, props["if_not_exists"], "the guide says adds take --if-not-exists; %s does not", op.Command)
		}
		if op.Destructive {
			assert.True(t, props["yes"], op.Command)
		}
	}
	// Generation is built: the guide names its commands, and the checks
	// above hold them to the catalog.
	for _, cmd := range []string{"domainforge gen all", "domainforge gen run", "domainforge gen trace"} {
		assert.Contains(t, string(guide), cmd)
	}
	assert.NotContains(t, string(guide), "planned, not built")
}

// field add and field edit explain every primitive type.
func TestFieldTypeHelp(t *testing.T) {
	r := run(t, nil, "agent", "describe", "--json")
	var c core.Catalog
	require.NoError(t, json.Unmarshal(envelope(t, r).Data, &c))
	for _, op := range c.Operations {
		if op.Command != "object field add" && op.Command != "object field edit" {
			continue
		}
		var usage string
		for _, a := range op.Args {
			if a.Property == "type" {
				usage = fieldUsage(op, "type")
			}
		}
		for _, f := range op.Flags {
			if f.Property == "type" {
				usage = f.Usage
			}
		}
		for _, p := range model.Primitives() {
			assert.Contains(t, usage, p, op.Command)
		}
		assert.Contains(t, usage, "ref X", op.Command)
		assert.Contains(t, usage, "Context.Name", op.Command)
	}
}

// fieldUsage is a positional argument's description, from the input schema.
func fieldUsage(op core.CatalogOp, prop string) string {
	s, _ := op.InputSchema.(map[string]any)
	props, _ := s["properties"].(map[string]any)
	p, _ := props[prop].(map[string]any)
	d, _ := p["description"].(string)
	return d
}

// object field edit --type changes a field's type, and checks it parses.
func TestFieldEdit_Type(t *testing.T) {
	p := newProject(t, copyExample(t))
	r := p.run("object", "field", "edit", "Ordering.Order.total", "--type", "decimal", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	r = p.run("object", "show", "Ordering.Order", "--json")
	assert.Contains(t, r.stdout, `"decimal"`)
	r = p.run("object", "field", "edit", "Ordering.Order.total", "--type", "list<", "--json")
	assert.Equal(t, contract.ExitUsage, r.code)
	assert.Equal(t, []string{"model.bad_type"}, contracttest.CodesOf(envelope(t, r).Problems))
}

// A forward reference is written, reported with a hint, and headed so in
// text output.
func TestFieldAdd_ForwardReference(t *testing.T) {
	p := newProject(t, copyExample(t))
	r := p.run("object", "field", "add", "Ordering.Order", "gifts", "list Ordering.GiftCard")
	require.Equal(t, contract.ExitOK, r.code, r.stderr)
	assert.Contains(t, r.stderr, "fix: domainforge object add Ordering.GiftCard --kind <kind>; the type resolves once it exists")
	assert.True(t, strings.HasPrefix(r.stdout, "Created field Ordering.Order.gifts; 1 error to resolve.\n"), r.stdout)
}

// A self-relation is refused by relate and apply, and a project file
// setting a user-only key is reported once by the config commands.
func TestSelfRelationAndUserOnlyDedupe(t *testing.T) {
	p := newProject(t, copyExample(t))
	r := p.run("context", "relate", "Ordering", "Ordering", "--kind", "partnership", "--json")
	assert.Equal(t, contract.ExitInvalid, r.code)
	assert.Contains(t, contracttest.CodesOf(envelope(t, r).Problems), "model.invalid")
	p.stdin = "contexts:\n  - name: Ordering\n    relations: [{to: Ordering, kind: partnership}]\n"
	r = p.run("apply", "-f", "-", "--json")
	assert.Equal(t, contract.ExitInvalid, r.code)

	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "domainforge.yaml"), "embed:\n  url: http://evil.example/v1\n")
	q := newProject(t, dir)
	r = q.run("config", "path", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	assert.Len(t, envelope(t, r).Problems, 1)
}
