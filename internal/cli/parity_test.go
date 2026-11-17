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
		schema  func(*testing.T) core.SchemaDB
		cliArgs []string
		tool    string
		toolIn  map[string]any
	}{
		{"version", none, []string{"version"}, "version", map[string]any{}},
		{"search hits", fake, []string{"schema", "search", "order", "--limit", "1"},
			"schema_search", map[string]any{"query": "order", "limit": 1}},
		{"search defaults", fake, []string{"schema", "search", "order"},
			"schema_search", map[string]any{"query": "order"}},
		{"search no database", notInstalled, []string{"schema", "search", "order"},
			"schema_search", map[string]any{"query": "order"}},
		{"search bad limit", fake, []string{"schema", "search", "order", "--limit", "500"},
			"schema_search", map[string]any{"query": "order", "limit": 500}},
		{"search hybrid database", fixtureDB, []string{"schema", "search", "order status", "-n", "3"},
			"schema_search", map[string]any{"query": "order status", "limit": 3}},
		{"show", fixtureDB, []string{"schema", "show", "Order"}, "schema_show", map[string]any{"id": "Order"}},
		{"show not found", fixtureDB, []string{"schema", "show", "Nope"}, "schema_show", map[string]any{"id": "Nope"}},
		{"show bad id", fixtureDB, []string{"schema", "show", "foaf:Person"}, "schema_show", map[string]any{"id": "foaf:Person"}},
		{"tree", fixtureDB, []string{"schema", "tree", "Intangible", "--depth", "2"},
			"schema_tree", map[string]any{"id": "Intangible", "depth": 2}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Each side gets its own instance: Run closes the one it used.
			cli := run(t, tc.schema(t), append(tc.cliArgs, "--json")...)

			res := callTool(t, core.Deps{Build: testBuild, Schema: tc.schema(t), Log: discard()}, tc.tool, tc.toolIn)
			got, err := json.Marshal(res.StructuredContent)
			require.NoError(t, err)

			assert.JSONEq(t, cli.stdout, string(got))
			var env struct{ OK bool }
			require.NoError(t, json.Unmarshal(got, &env))
			assert.Equal(t, !env.OK, res.IsError, "IsError must be set exactly when ok is false")
		})
	}
}

func none(*testing.T) core.SchemaDB         { return nil }
func fake(*testing.T) core.SchemaDB         { return fixtureSearcher{} }
func notInstalled(*testing.T) core.SchemaDB { return schemadb.NotInstalled() }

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
