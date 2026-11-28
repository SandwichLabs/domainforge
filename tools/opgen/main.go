// Command opgen generates the CLI commands, the MCP tool registrations,
// the agent describe catalog and cliform from the core operation table
// (core.Operations). Run it with `task gen`; a test in this package fails
// if its output is not committed.
//
// It writes (outputs, below, is the list):
//
//	internal/cli/zz_ops_gen.go          one typed cobra.Command per operation
//	internal/mcp/zz_tools_gen.go        one typed mcp.AddTool call per exposed operation
//	internal/core/zz_catalog_gen.json   the agent describe catalog
//	internal/cliform/zz_cliform_gen.go  per operation, its input rendered as a command line
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/SandwichLabs/domainforge/internal/core"
)

func main() {
	root := flag.String("root", ".", "repository root")
	flag.Parse()
	if err := run(*root); err != nil {
		fmt.Fprintln(os.Stderr, "opgen:", err)
		os.Exit(1)
	}
}

// output is one generated file, relative to the repository root, and its
// renderer.
type output struct {
	path   string
	render func([]op) ([]byte, error)
}

// outputs are the files opgen writes; TestGeneratedFilesAreCurrent checks
// the same list.
func outputs() []output {
	return []output{
		{"internal/cli/zz_ops_gen.go", renderCLI},
		{"internal/mcp/zz_tools_gen.go", renderMCP},
		{"internal/core/zz_catalog_gen.json", renderCatalog},
		{"internal/cliform/zz_cliform_gen.go", renderCLIForm},
	}
}

func run(root string) error {
	ops, err := describe(core.Operations())
	if err != nil {
		return err
	}
	for _, o := range outputs() {
		rel := o.path
		src, err := o.render(ops)
		if err != nil {
			return fmt.Errorf("render %s: %w", rel, err)
		}
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return fmt.Errorf("create %s: %w", filepath.Dir(rel), err)
		}
		if err := os.WriteFile(path, src, 0o644); err != nil {
			return fmt.Errorf("write %s: %w", rel, err)
		}
	}
	return nil
}
