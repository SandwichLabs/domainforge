//go:build !js

package cli

import (
	"context"
	"encoding/json"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/mcp"
)

// maxToolListBytes caps what a small model reads before the user speaks:
// the tools/list result and the server instructions, as compact JSON
// (docs/contract.md, Output schemas and the size of the tool list). It was
// 149,457 bytes before the cap (85cd6a6), and the cap is what it measured
// when it landed, rounded up to the next KiB: raising it needs a reason, as
// a new tool does.
const maxToolListBytes = 85 << 10

// listTools connects a client to a fresh server and lists its tools, with
// the instructions initialize sent.
func listTools(t *testing.T) (*sdk.ListToolsResult, string) {
	t.Helper()
	ctx := context.Background()
	clientT, serverT := sdk.NewInMemoryTransports()
	ss, err := mcp.NewServer(core.Deps{Log: discard()}).Connect(ctx, serverT, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ss.Close() })
	cs, err := sdk.NewClient(&sdk.Implementation{Name: "size-test", Version: "0"}, nil).Connect(ctx, clientT, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = cs.Close() })
	tools, err := cs.ListTools(ctx, nil)
	require.NoError(t, err)
	return tools, cs.InitializeResult().Instructions
}

func TestMCP_ToolListBytes(t *testing.T) {
	t.Parallel()
	tools, instructions := listTools(t)
	b, err := json.Marshal(tools)
	require.NoError(t, err)
	total := len(b) + len(instructions)
	assert.LessOrEqual(t, total, maxToolListBytes, "the tool list is %d bytes (%d of instructions), over its cap", total, len(instructions))
	// Every output schema is cut below two levels under data, and the tools
	// an agent does not branch on list none.
	for _, tool := range tools.Tools {
		if core.NoOutputSchema(tool.Name) {
			assert.Nil(t, tool.OutputSchema, tool.Name)
		} else {
			assert.NotNil(t, tool.OutputSchema, tool.Name)
		}
	}
}

// The instructions carry the loop, the apply document's example, the
// references, the CLI-to-tool mapping and the grounding loop, within their
// cap (docs/contract.md, Server instructions).
func TestMCP_Instructions(t *testing.T) {
	t.Parallel()
	_, instructions := listTools(t)
	assert.Equal(t, core.MCPInstructions(), instructions)
	assert.LessOrEqual(t, len(instructions), core.MaxInstructions)
	for _, want := range []string{"model_get", "model_apply with dry_run: true", "model_rm (with yes: true)", "model_rename",
		"Context.Object#lifecycle", "ref X", "export → model_get", "gen diff → generate", "flow simulate → machine_simulate",
		"schema_suggest", "schema_map", "one object per request"} {
		assert.Contains(t, instructions, want)
	}
}

// The instructions' example and model_apply's inline one apply cleanly:
// the first to a new project, the second to the checkout example.
func TestMCP_ApplyExamples(t *testing.T) {
	p := newProject(t, t.TempDir())
	require.Equal(t, contract.ExitOK, p.run("init", "Shop").code)
	p.stdin = core.MCPApplyExample
	r := p.run("apply", "-f", "-", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	v := p.run("validate", "--json")
	require.Equal(t, contract.ExitOK, v.code, v.stdout)

	q := newProject(t, copyExample(t))
	q.stdin = "{contexts: [{name: Ordering, objects: [{name: Order, fields: [{name: notes, type: text}]}]}]}"
	r = q.run("apply", "-f", "-", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	assert.Contains(t, r.stdout, "Ordering.Order.notes")
}

// No deprecated input is on MCP: the old names are not in the input
// schemas, and the SDK refuses them as unknown properties.
func TestMCP_NoDeprecatedInputs(t *testing.T) {
	t.Parallel()
	tools, _ := listTools(t)
	for _, tool := range tools.Tools {
		b, err := json.Marshal(tool.InputSchema)
		require.NoError(t, err)
		var s struct {
			Properties map[string]struct {
				Description string `json:"description"`
			} `json:"properties"`
		}
		require.NoError(t, json.Unmarshal(b, &s))
		for name, p := range s.Properties {
			assert.NotContains(t, p.Description, "deprecated", "%s.%s", tool.Name, name)
			assert.NotContains(t, p.Description, "repeat the flag", "%s.%s", tool.Name, name)
			assert.NotContains(t, p.Description, "{{", "%s.%s", tool.Name, name)
		}
		assert.NotContains(t, s.Properties, "strict", tool.Name)
		assert.NotContains(t, s.Properties, "check_unchanged", tool.Name)
		assert.NotContains(t, tool.Description, "{{", tool.Name)
	}
	res := callTool(t, core.Deps{Log: discard()}, "validate", map[string]any{"strict": true})
	assert.True(t, res.IsError)
	assert.Nil(t, res.StructuredContent, "refused before DomainForge sees it")
}
