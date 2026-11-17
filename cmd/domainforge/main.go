//go:build !js

// Command domainforge is the native CLI, TUI and MCP server.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"golang.org/x/term"

	"github.com/SandwichLabs/domainforge/internal/buildinfo"
	"github.com/SandwichLabs/domainforge/internal/cli"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/schemadb"
	"github.com/SandwichLabs/domainforge/internal/store"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := cli.Run(ctx, os.Args[1:], os.Stdout, os.Stderr, cli.Options{
		Build:       buildinfo.Get(),
		Search:      schemadb.NotInstalled(),
		OpenFiles:   func(dir string) (core.Files, error) { return store.Open(dir) },
		Interactive: term.IsTerminal(int(os.Stdin.Fd())),
		Stdin:       os.Stdin,
	})
	stop()
	os.Exit(code)
}
