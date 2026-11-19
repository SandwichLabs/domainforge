//go:build !js

// Command domainforge is the native CLI, TUI and MCP server.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"golang.org/x/term"

	"github.com/SandwichLabs/domainforge/internal/assets"
	"github.com/SandwichLabs/domainforge/internal/buildinfo"
	"github.com/SandwichLabs/domainforge/internal/cli"
	"github.com/SandwichLabs/domainforge/internal/config"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/projects"
	"github.com/SandwichLabs/domainforge/internal/store"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	build := buildinfo.Get()
	manager := func(env cli.Env) *assets.Manager {
		return assets.New(env.Config, env.Log, assets.Options{Version: build.Version, Progress: env.Progress})
	}
	code := cli.Run(ctx, os.Args[1:], os.Stdout, os.Stderr, cli.Options{
		Build:     build,
		Schema:    func(env cli.Env) core.SchemaDB { return manager(env).SchemaDB() },
		Assets:    func(env cli.Env) core.Assets { return manager(env) },
		OpenFiles: func(dir string) (core.Files, error) { return store.Open(dir) },
		MakeDir:   func(dir string) error { return os.MkdirAll(dir, 0o755) },
		Projects:  func(cli.Env) core.Projects { return projects.Open(config.DataDir(), nil) },
		RealPath: func(dir string) string {
			if c, err := projects.Canon(dir); err == nil {
				return c
			}
			return dir
		},
		Interactive:    term.IsTerminal(int(os.Stdin.Fd())),
		StderrTerminal: term.IsTerminal(int(os.Stderr.Fd())),
		StdoutTerminal: term.IsTerminal(int(os.Stdout.Fd())),
		Stdin:          os.Stdin,
	})
	stop()
	os.Exit(code)
}
