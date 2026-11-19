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
	root.AddCommand(newTUICmd(a))
	root.AddCommand(newServeCmd(a))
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

// captured hands a parsed input to the test capture hook instead of
// running the operation (the cliform round trip). It is native only: in the
// browser build the conversion to any would add type data for every input.
func captured[In any](a *app, op string, in In) bool {
	if a.opts.capture == nil {
		return false
	}
	a.rendered = true
	a.opts.capture(op, in)
	return true
}

type nopWriteCloser struct{ io.Writer }

func (nopWriteCloser) Close() error { return nil }
