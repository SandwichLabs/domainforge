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
	code := cli.Run(ctx, os.Args[1:], os.Stdout, os.Stderr, options(buildinfo.Get()))
	stop()
	os.Exit(code)
}

// options is the native wiring.
func options(build buildinfo.Info) cli.Options {
	manager := func(env cli.Env) *assets.Manager {
		return assets.New(env.Config, env.Log, assets.Options{Version: build.Version, Progress: env.Progress})
	}
	open := func(dir string) (core.Files, error) { return store.Open(dir) }
	realPath := func(dir string) string {
		if c, err := projects.Canon(dir); err == nil {
			return c
		}
		return dir
	}
	home, _ := os.UserHomeDir()
	return cli.Options{
		Build: build,
		// The project search (docs/project-format.md, Finding the project).
		FindProject: func(start string) core.ProjectSearch {
			return core.FindProject(core.FindIn{Start: start, Home: home, Open: open, RealPath: realPath,
				Trusted: store.Trust(start), Read: store.ReadTrusted(start), SameDir: store.SameDir})
		},
		Home:        home,
		Trust:       store.Trust,
		ReadTrusted: store.ReadTrusted,
		SameDir:     store.SameDir,
		// One manager per environment: its lazy database sees the
		// installs made through it.
		Seams: func(env cli.Env) (core.SchemaDB, core.Assets) {
			m := manager(env)
			return m.SchemaDB(), m
		},
		OpenFiles:      open,
		MakeDir:        store.MakeDir,
		Imports:        func(roots []string) core.ImportOpener { return store.NewImports(roots) },
		Projects:       func(cli.Env) core.Projects { return projects.Open(config.DataDir(), nil) },
		RealPath:       realPath,
		Interactive:    term.IsTerminal(int(os.Stdin.Fd())),
		StderrTerminal: term.IsTerminal(int(os.Stderr.Fd())),
		StdoutTerminal: term.IsTerminal(int(os.Stdout.Fd())),
		Stdin:          os.Stdin,
	}
}
