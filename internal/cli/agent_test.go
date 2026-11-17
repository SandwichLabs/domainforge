//go:build !js

package cli

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/mcp"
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
	assert.Equal(t, []string{"agent.bad_markers"}, problemCodes(envelope(t, r).Problems))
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
	for _, op := range c.Operations {
		if op.Tool == nil {
			continue
		}
		n++
		tool := byName[*op.Tool]
		require.NotNil(t, tool, *op.Tool)
		assert.JSONEq(t, jsonOf(t, tool.InputSchema), jsonOf(t, op.InputSchema), *op.Tool)
		assert.Equal(t, op.ReadOnly, tool.Annotations.ReadOnlyHint, *op.Tool)
		if !op.ReadOnly {
			require.NotNil(t, tool.Annotations.DestructiveHint, *op.Tool)
			assert.Equal(t, op.Destructive, *tool.Annotations.DestructiveHint, *op.Tool)
		}
		// MCP's output schema is the envelope; its data is the catalog's.
		var out map[string]any
		require.NoError(t, json.Unmarshal([]byte(jsonOf(t, tool.OutputSchema)), &out))
		props, ok := out["properties"].(map[string]any)
		require.True(t, ok, *op.Tool)
		data := props["data"]
		assert.JSONEq(t, jsonOf(t, c.Schemas[op.OutputType]), jsonOf(t, stripNull(data)), *op.Tool)
	}
	assert.Equal(t, len(tools.Tools), n, "every tool is in the catalog")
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
