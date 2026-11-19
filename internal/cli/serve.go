//go:build !js

package cli

import (
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/SandwichLabs/domainforge/internal/playground"
	"github.com/SandwichLabs/domainforge/internal/schemaapi"
)

// newServeCmd is domainforge serve: the browser playground on loopback. It
// is a front end, like tui and mcp, not an operation.
func newServeCmd(a *app) *cobra.Command {
	o := playground.Options{Addr: playground.DefaultAddr, Assets: "dist/web"}
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Serve the browser playground and its schema API on loopback",
		Long: "Serve the browser playground: the page, the wasm bundle (task web:build puts it in dist/web) " +
			"and a read-only schema.org API backed by the local database, on 127.0.0.1. Projects live in the " +
			"browser's own storage. Stop it with ctrl+c.",
		Args: usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := playground.CheckAddr(o.Addr, o.AllowRemote); err != nil {
				return err
			}
			a.rendered = true
			deps := a.deps
			// A request never downloads a database: the server's seam is
			// built with auto-pull off.
			env := Env{Config: a.cfg, Log: deps.Log, Progress: a.progress}
			env.Config.DB.AutoPull = false
			if a.opts.Schema != nil {
				deps.Schema = a.opts.Schema(env)
				if c, ok := deps.Schema.(io.Closer); ok {
					defer func() { _ = c.Close() }()
				}
			}
			if a.opts.Assets != nil {
				deps.Assets = a.opts.Assets(env)
			}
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
	cmd.Flags().StringVar(&o.Assets, "assets", o.Assets, "directory with domainforge.wasm and wasm_exec.js (task web:build)")
	return cmd
}
