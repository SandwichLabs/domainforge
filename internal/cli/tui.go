//go:build !js

package cli

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/tui"
)

// tuiWorkspaces are the --workspace values.
var tuiWorkspaces = []string{"projects", "domain", "schema", "flows", "rules", "generate"}

func newTUICmd(a *app) *cobra.Command {
	var workspace string
	cmd := &cobra.Command{
		Use:   "tui",
		Short: "Open the terminal UI",
		Long: "Open the terminal UI on the project directory. Every change it makes is written at once " +
			"and shows the equivalent command in its command log. domainforge with no command opens it too, " +
			"when stdin and stdout are terminals.",
		Args: usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := checkWorkspace(workspace); err != nil {
				return err
			}
			if !a.opts.Interactive || !a.opts.StdoutTerminal {
				return contract.Fail(contract.ExitUsage, "tui.no_terminal",
					"the TUI needs a terminal: stdin and stdout must both be TTYs", "domainforge --help")
			}
			return openTUI(a, cmd, workspace)
		},
	}
	cmd.Flags().StringVar(&workspace, "workspace", "", "the workspace to open: "+strings.Join(tuiWorkspaces, ", ")+" (default domain)")
	return cmd
}

// openTUI runs the TUI with the Deps setup built, but silent: stderr is the
// terminal it draws on, so its logger and the seams' logs and progress
// lines are dropped while it runs.
func openTUI(a *app, cmd *cobra.Command, workspace string) error {
	a.rendered = true
	deps := a.deps
	deps.Log = slog.New(slog.DiscardHandler)
	quiet := Env{Config: a.cfg, Log: deps.Log, Progress: func(string, ...any) {}}
	if a.opts.Schema != nil {
		deps.Schema = a.opts.Schema(quiet)
		if c, ok := deps.Schema.(io.Closer); ok {
			defer func() { _ = c.Close() }()
		}
	}
	if a.opts.Assets != nil {
		deps.Assets = a.opts.Assets(quiet)
	}
	err := tui.Run(cmd.Context(), tui.Options{
		Deps: deps, Theme: a.cfg.TUI.Theme, Glyphs: a.cfg.TUI.Glyphs, Mouse: a.cfg.TUI.Mouse,
		Workspace: workspace, Dir: a.dir, Git: tui.GitCommand(a.dir), GitRun: tui.GitRunner(a.dir), GitCmd: tui.GitExec(a.dir), ProjectFlag: a.projectFlag(),
		Session: a.tuiSession(deps), GitIn: tui.GitRunner,
	}, nil, cmd.OutOrStdout())
	if err != nil {
		return &contract.Error{Exit: contract.ExitInternal, Err: err, Problems: []contract.Problem{{
			Code: "tui.failed", Severity: contract.SeverityError, Message: err.Error(),
		}}}
	}
	return nil
}

// projectFlag is --project for the command log when it names a directory
// other than the current one.
func (a *app) projectFlag() string { return flagFor(a.projectDir) }

// flagFor is --project for dir: empty when it is the current directory.
func flagFor(dir string) string {
	if dir == "" {
		return ""
	}
	wd, err := os.Getwd()
	if err != nil {
		return dir
	}
	abs, err := filepath.Abs(dir)
	if err == nil && abs == wd {
		return ""
	}
	return dir
}

// tuiSession is the TUI's factory for a session on another project
// directory (Projects: open, new, and writes to a listed project): deps
// with the files of dir, opened now (a missing directory fails here),
// and the git seams bound to it.
func (a *app) tuiSession(deps core.Deps) func(dir string, create bool) (tui.Session, error) {
	return func(dir string, create bool) (tui.Session, error) {
		if a.opts.OpenFiles == nil {
			return tui.Session{}, errors.New("there is no project storage here")
		}
		if create {
			if a.opts.MakeDir == nil {
				return tui.Session{}, errors.New("directories cannot be made here")
			}
			if err := a.opts.MakeDir(dir); err != nil {
				return tui.Session{}, fmt.Errorf("make the directory: %w", err)
			}
		}
		files, err := a.opts.OpenFiles(dir)
		if err != nil {
			return tui.Session{}, err
		}
		d := deps
		d.Files = func() (core.Files, error) { return files, nil }
		d.ProjectDir = dir
		return tui.Session{Deps: d, Dir: dir, Git: tui.GitCommand(dir), GitRun: tui.GitRunner(dir), GitCmd: tui.GitExec(dir),
			ProjectFlag: flagFor(dir), Close: func() {
				if c, ok := files.(io.Closer); ok {
					_ = c.Close()
				}
			}}, nil
	}
}

func checkWorkspace(workspace string) error {
	if workspace != "" && !contains(tuiWorkspaces, strings.ToLower(workspace)) {
		return contract.Fail(contract.ExitUsage, "tui.bad_workspace",
			"--workspace must be one of "+strings.Join(tuiWorkspaces, ", ")+", got "+workspace, "domainforge tui --workspace domain")
	}
	return nil
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}
