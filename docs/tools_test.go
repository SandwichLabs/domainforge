package docs_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/core"
)

// TestContract_ToolTable: contract.md's MCP tool table (Tool, Operation,
// CLI) is the catalog's, every tool once, with its operation and command.
func TestContract_ToolTable(t *testing.T) {
	b, err := os.ReadFile(filepath.Join(root, "docs", "contract.md"))
	require.NoError(t, err)
	text := string(b)
	start := strings.Index(text, "| Tool | Operation | CLI |")
	require.GreaterOrEqual(t, start, 0, "the table's header")
	type row struct{ op, cli string }
	doc := map[string]row{}
	for _, line := range strings.Split(text[start:], "\n")[2:] {
		if !strings.HasPrefix(line, "|") {
			break
		}
		cells := strings.Split(strings.Trim(line, "|"), "|")
		require.Len(t, cells, 3, line)
		split := func(s string) []string {
			var out []string
			for _, x := range strings.Split(s, ",") {
				x = strings.TrimSpace(x)
				if i := strings.Index(x, " ("); i >= 0 {
					x = x[:i] // a note: (a flow run: flow simulate)
				}
				out = append(out, strings.Trim(x, "`"))
			}
			return out
		}
		tools, ops, clis := split(cells[0]), split(cells[1]), split(cells[2])
		require.Len(t, ops, len(tools), line)
		require.Len(t, clis, len(tools), line)
		for i, tool := range tools {
			_, dup := doc[tool]
			require.False(t, dup, "%s is listed twice", tool)
			doc[tool] = row{ops[i], clis[i]}
		}
	}
	ops, err := core.CatalogOperations()
	require.NoError(t, err)
	want := map[string]row{}
	for _, op := range ops {
		if op.Tool != nil && *op.Tool != "" {
			want[*op.Tool] = row{op.Name, op.Command}
		}
	}
	assert.Equal(t, want, doc)
}
