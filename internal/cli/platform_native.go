//go:build !js

package cli

import (
	"io"
	"os"

	"github.com/spf13/cobra"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/mcp"
)

// addPlatformCommands adds the native-only commands.
func addPlatformCommands(a *app, root *cobra.Command) {
	root.AddCommand(&cobra.Command{
		Use:   "mcp",
		Short: "Run the MCP server over stdio",
		Long: "Run the MCP server over stdio. stdout carries only the MCP protocol; " +
			"logs go to stderr.",
		Args: usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			a.rendered = true // stdout is the protocol channel: never write an envelope
			in := a.opts.Stdin
			if in == nil {
				in = os.Stdin
			}
			err := mcp.Serve(cmd.Context(), a.deps, io.NopCloser(in), nopWriteCloser{cmd.OutOrStdout()})
			if err != nil {
				a.deps.Log.Error("mcp server stopped", "error", err)
				return &contract.Error{Exit: contract.ExitInternal, Err: err}
			}
			return nil
		},
	})
}

type nopWriteCloser struct{ io.Writer }

func (nopWriteCloser) Close() error { return nil }
