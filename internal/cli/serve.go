//go:build !js

package cli

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/SandwichLabs/domainforge/internal/filesapi"
	"github.com/SandwichLabs/domainforge/internal/playground"
	"github.com/SandwichLabs/domainforge/internal/schemaapi"
)

// newServeCmd is domainforge serve: the browser playground on loopback. It
// is a front end, like tui and mcp, not an operation.
func newServeCmd(a *app) *cobra.Command {
	o := playground.Options{Addr: playground.DefaultAddr, Assets: "dist/web"}
	var projects []string
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Serve the browser playground, its schema API and (with --project) its files API on loopback",
		Long: "Serve the browser playground: the page, the wasm bundle (task web:build puts it in dist/web) " +
			"and a read-only schema.org API backed by the local database, on 127.0.0.1. Projects live in the " +
			"browser's own storage; --project DIR (repeatable) also serves that directory to the page " +
			"(read and written in place; its imports read only under your import_roots), through a token printed in the URL. Stop it with ctrl+c.",
		Args: usageArgs(cobra.NoArgs),
		// serve's --project names what it serves; it never searches for one
		// (docs/project-format.md, Finding the project).
		Annotations: map[string]string{"no_discover": "true"},
		RunE: func(cmd *cobra.Command, _ []string) error {
			if len(projects) > 0 && o.AllowRemote {
				return filesapi.RemoteFiles()
			}
			if err := playground.CheckAddr(o.Addr, o.AllowRemote); err != nil {
				return err
			}
			if len(projects) > 0 {
				home, _ := os.UserHomeDir()
				ps, err := filesapi.OpenProjects(projects, filesapi.Roots{Home: home})
				if err != nil {
					return err
				}
				defer func() {
					for _, p := range ps {
						_ = p.Close()
					}
				}()
				token, err := filesapi.NewToken()
				if err != nil {
					return fmt.Errorf("mint the files token: %w", err)
				}
				// A served project's imports resolve on the server, under
				// the serving user's import_roots (config.Load's, at
				// startup): never a project file's (docs/playground.md,
				// Disk projects).
				im, _ := a.deps.Imports.(filesapi.ImportOpener)
				files, err := filesapi.HandlerWithImports(ps, token, a.deps.Log, im)
				if err != nil {
					return err
				}
				o.Files, o.Token = files, token
			}
			a.rendered = true
			deps := a.deps
			// A request never downloads a database: the server's seam is
			// built with auto-pull off.
			env := Env{Config: a.cfg, Log: deps.Log, Progress: a.progress}
			env.Config.DB.AutoPull = false
			var closeSeams func() error
			deps.Schema, deps.Assets, closeSeams = a.seams(env)
			defer func() { _ = closeSeams() }()
			o.API, o.Log, o.Warn = schemaapi.Handler(deps), deps.Log, cmd.ErrOrStderr()
			err := playground.Serve(cmd.Context(), o, func(url string) {
				_, _ = fmt.Fprintln(cmd.OutOrStdout(), url)
			})
			if err != nil {
				a.rendered = false
			}
			return err
		},
	}
	cmd.Flags().StringVar(&o.Addr, "addr", o.Addr, "address to listen on, host:port; port 0 picks a free one")
	cmd.Flags().BoolVar(&o.AllowRemote, "allow-remote", false, "listen on a non-loopback address (over plain http the page has no browser storage)")
	// --project here is serve's own (repeatable), shadowing the global one:
	// it names directories to serve, not the project to run in.
	cmd.Flags().StringArrayVar(&projects, "project", nil, "serve this project directory on disk to the page (repeatable; loopback only, never with --allow-remote)")
	cmd.Flags().StringVar(&o.Assets, "assets", o.Assets, "directory with domainforge.wasm and wasm_exec.js (task web:build)")
	return cmd
}
