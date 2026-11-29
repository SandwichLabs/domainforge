package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/core"
)

type shortTagIn struct {
	Limit int `json:"limit,omitempty" flag:"limit" short:"l" jsonschema:"x"`
}

type shortsIn struct {
	Limit int    `json:"limit,omitempty" flag:"limit" jsonschema:"how many"`
	Other string `json:"other,omitempty" flag:"other" jsonschema:"o"`
}

type markupIn struct {
	Ref    string `json:"ref" arg:"ref" jsonschema:"what to act on"`
	DryRun bool   `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show it; {{ref}} is not written{{mcp: (over MCP)}}{{cli: (on the CLI)}}"`
}

type badMarkupIn struct {
	DryRun bool `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"see {{nope}}"`
}

type openMarkupIn struct {
	DryRun bool `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"see {{dry_run"`
}

type literalBracesIn struct {
	Payload string `json:"payload,omitempty" flag:"payload" jsonschema:"e.g. {\"a\": {\"b\": 1}}"`
}

type mcpOnlyIn struct {
	Machine string   `json:"machine,omitempty" arg:"machine" mcp:"optional" jsonschema:"m"`
	Steps   []string `json:"steps,omitempty" mcp:"only" jsonschema:"s"`
}

type mcpViaIn struct {
	Flow  string   `json:"flow" arg:"flow" jsonschema:"f"`
	Steps []string `json:"steps,omitempty" flag:"step" jsonschema:"s"`
}

type mcpViaWrongIn struct {
	Flow string `json:"flow" arg:"flow" jsonschema:"f"`
}

type mcpOnlyNamedIn struct {
	Steps []string `json:"steps,omitempty" mcp:"only" jsonschema:"s"`
	Check bool     `json:"check,omitempty" flag:"check" jsonschema:"with {{steps}}"`
}

// Short flags come from opgen's table by flag name, never from a tag
// (docs/project-format.md, One spelling per action).
func TestDescribe_ShortFlagsByName(t *testing.T) {
	_, err := describeIn([]core.Describer{core.Op[shortTagIn, struct{}]{Meta: meta("a.q")}}, testPkg)
	assert.ErrorContains(t, err, "short flags are not tagged")
	ops, err := describeIn([]core.Describer{core.Op[shortsIn, struct{}]{Meta: meta("a.r")}}, testPkg)
	require.NoError(t, err)
	assert.Equal(t, "n", ops[0].Flags[0].Short)
	assert.Empty(t, ops[0].Flags[1].Short)
	for name, short := range shorts {
		assert.NotContains(t, []string{"o", "q", "v", "h"}, short, "--%s's short is a global flag's", name)
	}
}

// {{name}} renders per front end, {{cli: …}} and {{mcp: …}} are one front
// end's, and a }} outside markup is literal (docs/contract.md, Tool
// descriptions).
func TestDescribe_Markup(t *testing.T) {
	ops, err := describeIn([]core.Describer{core.Op[markupIn, struct{}]{Meta: core.Meta{Name: "a.s", Path: []string{"a.s"}, Summary: "act unless {{dry_run}}"}}}, testPkg)
	require.NoError(t, err)
	assert.Equal(t, "act unless --dry-run", ops[0].Short)
	assert.Equal(t, "show it; <ref> is not written (on the CLI)", ops[0].Flags[0].Usage)
	mcp, err := core.RenderText("show it; {{ref}} is not written{{mcp: (over MCP)}}{{cli: (on the CLI)}}", ops[0].In, core.FrontMCP)
	require.NoError(t, err)
	assert.Equal(t, "show it; ref is not written (over MCP)", mcp)
	assert.Equal(t, "act unless --dry-run\n\nArguments:\n  <ref>  what to act on", ops[0].Long)

	_, err = describeIn([]core.Describer{core.Op[badMarkupIn, struct{}]{Meta: meta("a.t")}}, testPkg)
	assert.ErrorContains(t, err, "{{nope}} names no input")
	_, err = describeIn([]core.Describer{core.Op[openMarkupIn, struct{}]{Meta: meta("a.u")}}, testPkg)
	assert.ErrorContains(t, err, "{{ with no }}")
	ops, err = describeIn([]core.Describer{core.Op[literalBracesIn, struct{}]{Meta: meta("a.v")}}, testPkg)
	require.NoError(t, err)
	assert.Contains(t, ops[0].Flags[0].Usage, `{"a": {"b": 1}}`)
}

// An operation's MCP-only inputs need a CLI-only operation that takes the
// same ones, named by Meta.MCPOnlyVia; the CLI shows neither, and cliform
// refuses an input that sets one (docs/contract.md, MCP-only inputs).
func TestDescribe_MCPOnlyInputs(t *testing.T) {
	tool := core.Meta{Name: "a.w", Path: []string{"a.w"}, Summary: "s", Tool: "a_w", MCPOnlyVia: "a.x"}
	via := core.Op[mcpViaIn, struct{}]{Meta: meta("a.x")}
	ops, err := describeIn([]core.Describer{core.Op[mcpOnlyIn, struct{}]{Meta: tool}, via}, testPkg)
	require.NoError(t, err)
	assert.Empty(t, ops[0].Flags)
	require.Len(t, ops[0].MCPOnly, 1)
	require.Len(t, ops[0].Args, 1)
	assert.False(t, ops[0].Args[0].Optional, "required on the CLI")
	ops[0].InType, ops[1].InType = "core.X", "core.Y"
	src, err := renderCLI(ops)
	require.NoError(t, err)
	assert.Contains(t, string(src), "cobra.ExactArgs(1)")
	form, err := renderCLIForm(ops)
	require.NoError(t, err)
	assert.Contains(t, string(form), `if isSet(v.Steps) || v.Machine == "" || false {`)

	noVia := tool
	noVia.MCPOnlyVia = ""
	_, err = describeIn([]core.Describer{core.Op[mcpOnlyIn, struct{}]{Meta: noVia}, via}, testPkg)
	assert.ErrorContains(t, err, "need Meta.MCPOnlyVia")
	_, err = describeIn([]core.Describer{core.Op[mcpOnlyIn, struct{}]{Meta: tool}, core.Op[mcpViaWrongIn, struct{}]{Meta: meta("a.x")}}, testPkg)
	assert.ErrorContains(t, err, "has no strings input of that name")
	_, err = describeIn([]core.Describer{core.Op[mcpOnlyNamedIn, struct{}]{Meta: core.Meta{Name: "a.y", Path: []string{"a.y"}, Summary: "s", Tool: "a_y", MCPOnlyVia: "a.x"}}, via}, testPkg)
	assert.ErrorContains(t, err, "MCP-only input")
}

// Examples run the operation's own command and have a one-line comment.
func TestDescribe_Examples(t *testing.T) {
	m := core.Meta{Name: "a.z", Path: []string{"a.z"}, Summary: "s", Examples: []core.Example{{Args: "a.z x", Comment: "what it shows"}}}
	ops, err := describeIn([]core.Describer{core.Op[markupIn, struct{}]{Meta: m}}, testPkg)
	require.NoError(t, err)
	ops[0].InType = "core.X"
	src, err := renderCLI(ops)
	require.NoError(t, err)
	assert.Contains(t, string(src), `Example:     "  # what it shows\n  domainforge a.z x",`)
	m.Examples = []core.Example{{Args: "other x", Comment: "c"}}
	_, err = describeIn([]core.Describer{core.Op[markupIn, struct{}]{Meta: m}}, testPkg)
	assert.ErrorContains(t, err, "does not run a.z")
}
