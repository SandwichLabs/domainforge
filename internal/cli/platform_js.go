//go:build js

package cli

import "github.com/spf13/cobra"

// addPlatformCommands adds nothing in the browser: no MCP server there.
func addPlatformCommands(*app, *cobra.Command) {}
