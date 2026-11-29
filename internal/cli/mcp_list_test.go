//go:build !js

package cli

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/mcp"
	"github.com/SandwichLabs/domainforge/internal/store"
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
	t.Logf("tools/list %d bytes, instructions %d", len(b), len(instructions))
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
		"Context.Object#lifecycle", "ref X", "export → model_get", "gen run → generate", "flow simulate → machine_simulate",
		"schema_suggest", "schema_map", "one object per request"} {
		assert.Contains(t, instructions, want)
	}
}

// Every argument the instructions name exists on the tool its clause is
// about: in a clause (to a ";", "." or line end) the nearest tool named
// before each "with x", "with x and y" and "x:" owns it, and a call ("tool
// with ...") has each of its required inputs named in its paragraph. The apply example
// and the command-to-tool list are left out (the list's own argument is
// checked by name).
func TestMCP_InstructionsNameRealArguments(t *testing.T) {
	t.Parallel()
	tools, instructions := listTools(t)
	props := map[string]map[string]bool{}
	required := map[string][]string{}
	for _, tool := range tools.Tools {
		b, err := json.Marshal(tool.InputSchema)
		require.NoError(t, err)
		var s struct {
			Properties map[string]json.RawMessage `json:"properties"`
			Required   []string                   `json:"required"`
		}
		require.NoError(t, json.Unmarshal(b, &s))
		required[tool.Name] = s.Required
		props[tool.Name] = map[string]bool{}
		for name := range s.Properties {
			props[tool.Name][name] = true
		}
	}
	require.Contains(t, instructions, "gen all → generate (write: true)")
	assert.True(t, props["generate"]["write"])
	text := strings.Replace(instructions, core.MCPApplyExample, "", 1)
	text = strings.Replace(text, core.CLITools(), "", 1)
	toolWord := regexp.MustCompile(`\b[a-z]+(?:_[a-z]+)+\b|\bgenerate\b|\bvalidate\b`)
	argRe := regexp.MustCompile(`\bwith ([a-z_]+)(?: and ([a-z_]+))?|\b([a-z_]+): `)
	checked := 0
	for _, para := range strings.Split(text, "\n\n") {
		for _, clause := range regexp.MustCompile(`[;\n]|\. `).Split(para, -1) {
			// Each argument belongs to the nearest tool named before it.
			var at [][2]int
			for _, w := range toolWord.FindAllStringIndex(clause, -1) {
				if _, ok := props[clause[w[0]:w[1]]]; ok {
					at = append(at, [2]int{w[0], w[1]})
				}
			}
			for _, m := range argRe.FindAllStringSubmatchIndex(clause, -1) {
				tool := ""
				for _, w := range at {
					if w[1] <= m[0] {
						tool = clause[w[0]:w[1]]
					}
				}
				if tool == "" {
					continue
				}
				if strings.HasPrefix(clause[m[0]:], "with ") && strings.HasSuffix(clause[:m[0]], tool+" ") {
					// "tool with ..." is a call: its paragraph names every
					// required input.
					for _, r := range required[tool] {
						assert.Regexp(t, `\b`+r+`\b`, para, "the instructions call %s without its required %q", tool, r)
					}
				}
				for g := 1; g <= 3; g++ {
					if m[2*g] < 0 {
						continue
					}
					arg := clause[m[2*g]:m[2*g+1]]
					if arg == "the" || arg == "it" {
						continue
					}
					checked++
					assert.True(t, props[tool][arg], "the instructions name %s's argument %q, which it does not take", tool, arg)
				}
			}
		}
	}
	assert.Greater(t, checked, 8)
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

// The inputs S6 replaced (generate's dry_run, validate's check) are in the
// input schemas only to be refused with an envelope naming the
// replacement, whatever their value: never aliases, the run never starts
// (docs/contract.md, Gone inputs).
func TestMCP_GoneInputsRefused(t *testing.T) {
	t.Parallel()
	tools, _ := listTools(t)
	schemas := map[string]string{}
	for _, tool := range tools.Tools {
		b, err := json.Marshal(tool.InputSchema)
		require.NoError(t, err)
		schemas[tool.Name] = string(b)
	}
	for _, tc := range []struct {
		tool, name, use string
		args            map[string]any
	}{
		{"generate", "dry_run", "write", map[string]any{"dry_run": true}},
		{"generate", "dry_run", "write", map[string]any{"dry_run": false}},
		{"generate", "dry_run", "write", map[string]any{"dry_run": "true", "write": true}},
		{"validate", "check", "report", map[string]any{"check": true}},
		{"validate", "check", "report", map[string]any{"check": false, "report": true}},
	} {
		assert.Contains(t, schemas[tc.tool], `"`+tc.name+`":{"description":"gone: use `+tc.use, tc.tool)
		dir := copyExample(t)
		before := treeOf(t, dir)
		res := callTool(t, core.Deps{Build: testBuild, Log: discard(), Files: func() (core.Files, error) { return store.Open(dir) }}, tc.tool, tc.args)
		require.True(t, res.IsError, "%s %v", tc.tool, tc.args)
		require.NotNil(t, res.StructuredContent, "an envelope, not the SDK's refusal")
		b, err := json.Marshal(res.StructuredContent)
		require.NoError(t, err)
		var env contract.Envelope[json.RawMessage]
		require.NoError(t, json.Unmarshal(b, &env))
		assert.False(t, env.OK)
		assert.Nil(t, env.Data)
		require.Len(t, env.Problems, 1)
		assert.Equal(t, "model.bad_value", env.Problems[0].Code)
		assert.Contains(t, env.Problems[0].Message, tc.tool+" takes no "+tc.name+": use "+tc.use)
		assert.Equal(t, before, treeOf(t, dir), "nothing ran: %s %v", tc.tool, tc.args)
	}
	assert.Contains(t, core.MCPInstructions(), "generate takes no dry_run and validate no check")
}
