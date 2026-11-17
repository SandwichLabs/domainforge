//go:build !js

package cli

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/mcp"
	"github.com/SandwichLabs/domainforge/internal/schemadb"
)

// TestParity_CLIAndMCPReturnTheSameEnvelope runs each operation through the
// generated CLI command (--json) and the generated MCP tool, and asserts the
// two payloads are the same JSON.
//
// Not covered: inputs the MCP SDK rejects before our handler runs (a missing
// required argument, an unknown property). Those come back as plain-text
// tool errors with no envelope.
func TestParity_CLIAndMCPReturnTheSameEnvelope(t *testing.T) {
	cases := []struct {
		name    string
		search  core.SchemaSearcher
		cliArgs []string
		tool    string
		toolIn  map[string]any
	}{
		{"version", nil, []string{"version"}, "version", map[string]any{}},
		{"search hits", fixtureSearcher{}, []string{"schema", "search", "order", "--limit", "1"},
			"schema_search", map[string]any{"query": "order", "limit": 1}},
		{"search defaults", fixtureSearcher{}, []string{"schema", "search", "order"},
			"schema_search", map[string]any{"query": "order"}},
		{"search no database", schemadb.NotInstalled(), []string{"schema", "search", "order"},
			"schema_search", map[string]any{"query": "order"}},
		{"search bad limit", fixtureSearcher{}, []string{"schema", "search", "order", "--limit", "500"},
			"schema_search", map[string]any{"query": "order", "limit": 500}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cli := run(t, tc.search, append(tc.cliArgs, "--json")...)

			res := callTool(t, core.Deps{Build: testBuild, Search: tc.search, Log: discard()}, tc.tool, tc.toolIn)
			got, err := json.Marshal(res.StructuredContent)
			require.NoError(t, err)

			assert.JSONEq(t, cli.stdout, string(got))
			var env struct{ OK bool }
			require.NoError(t, json.Unmarshal(got, &env))
			assert.Equal(t, !env.OK, res.IsError, "IsError must be set exactly when ok is false")
		})
	}
}

func callTool(t *testing.T, d core.Deps, name string, args map[string]any) *sdk.CallToolResult {
	t.Helper()
	ctx := context.Background()
	clientT, serverT := sdk.NewInMemoryTransports()
	ss, err := mcp.NewServer(d).Connect(ctx, serverT, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ss.Close() })

	client := sdk.NewClient(&sdk.Implementation{Name: "parity-test", Version: "0"}, nil)
	cs, err := client.Connect(ctx, clientT, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = cs.Close() })

	res, err := cs.CallTool(ctx, &sdk.CallToolParams{Name: name, Arguments: args})
	require.NoError(t, err)
	return res
}

func discard() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }
