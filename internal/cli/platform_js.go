//go:build js

package cli

import "github.com/spf13/cobra"

// addPlatformCommands adds nothing in the browser: no MCP server or TUI
// there.
func addPlatformCommands(*app, *cobra.Command) {}

// openTUI is never reached in the browser (no terminal); it prints help.
func openTUI(_ *app, cmd *cobra.Command, _ string) error { return cmd.Help() }

// captured is the test capture hook, which only native tests use.
func captured[In any](*app, string, In) bool { return false }
