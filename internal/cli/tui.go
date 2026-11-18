//go:build !js

package cli

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/SandwichLabs/domainforge/internal/contract"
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
func (a *app) projectFlag() string {
	if a.projectDir == "" {
		return ""
	}
	wd, err := os.Getwd()
	if err != nil {
		return a.projectDir
	}
	abs, err := filepath.Abs(a.projectDir)
	if err == nil && abs == wd {
		return ""
	}
	return a.projectDir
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
