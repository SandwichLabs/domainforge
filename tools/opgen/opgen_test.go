package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/core"
)

// TestGeneratedFilesAreCurrent fails when someone edits the operation table
// without running `task gen`.
func TestGeneratedFilesAreCurrent(t *testing.T) {
	ops, err := describe(core.Operations())
	require.NoError(t, err)
	for rel, render := range map[string]func([]op) ([]byte, error){
		"internal/cli/zz_ops_gen.go":   renderCLI,
		"internal/mcp/zz_tools_gen.go": renderMCP,
	} {
		want, err := render(ops)
		require.NoError(t, err)
		got, err := os.ReadFile(filepath.Join("..", "..", rel))
		require.NoError(t, err)
		assert.Equal(t, string(want), string(got), "%s is stale: run `task gen`", rel)
	}
}

func TestGoName(t *testing.T) {
	assert.Equal(t, "SchemaSearch", goName("schema.search"))
	assert.Equal(t, "ObjectFieldAdd", goName("object.field-add"))
	assert.Equal(t, "Version", goName("version"))
}

type unboundIn struct {
	Query string `json:"query" jsonschema:"x"`
}

type badArgIn struct {
	N int `json:"n" arg:"n" jsonschema:"x"`
}

const testPkg = "github.com/SandwichLabs/domainforge/tools/opgen"

func TestDescribe_RejectsInputsTheCLICannotReach(t *testing.T) {
	cases := []struct {
		name string
		d    core.Describer
		want string
	}{
		{"field without arg or flag tag", core.Op[unboundIn, struct{}]{Meta: meta("a.b")}, "needs an arg or flag tag"},
		{"non-string positional", core.Op[badArgIn, struct{}]{Meta: meta("a.c")}, "positional arguments must be strings"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := describeIn([]core.Describer{tc.d}, testPkg)
			assert.ErrorContains(t, err, tc.want)
		})
	}
}

func TestDescribe_RejectsInputsOutsideCore(t *testing.T) {
	_, err := describe([]core.Describer{core.Op[unboundIn, struct{}]{Meta: meta("a.d")}})
	assert.ErrorContains(t, err, "declared in internal/core")
}

func TestDescribe_RejectsDuplicates(t *testing.T) {
	a := core.Op[core.VersionIn, struct{}]{Meta: meta("dup")}
	_, err := describe([]core.Describer{a, a})
	assert.ErrorContains(t, err, "duplicate")
}

func meta(name string) core.Meta {
	return core.Meta{Name: name, Path: []string{name}, Summary: "s"}
}
