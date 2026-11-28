//go:build !js

package cli

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/spf13/cobra"

	"github.com/SandwichLabs/domainforge/internal/config"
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
	var closeSeams func() error
	deps.Schema, deps.Assets, closeSeams = a.seams(quiet)
	defer func() { _ = closeSeams() }()
	err := tui.Run(cmd.Context(), tui.Options{
		Deps: deps, Theme: a.cfg.TUI.Theme, Glyphs: a.cfg.TUI.Glyphs, Mouse: a.cfg.TUI.Mouse,
		Workspace: workspace, Dir: a.dir, Git: tui.GitCommand(a.dir), GitRun: tui.GitRunner(a.dir), GitCmd: tui.GitExec(a.dir), ProjectFlag: a.projectFlag(),
		Session: a.tuiSession(cmd, deps), GitIn: tui.GitRunner,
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
// with the files of dir, opened now (a missing directory fails here), the
// git seams bound to it, and the configuration resolved for that project
// (flag > env > its domainforge.yaml > user config > default), so the
// schema database and the embedding server are the ones it asks for. A
// project file that does not resolve (a user-only key, a bad value) is
// the session's error, with its problems. With create, the directory is
// made first, and the session's Discard removes the directories made
// (deepest first, only while empty) when what was to be written there
// failed.
func (a *app) tuiSession(cmd *cobra.Command, deps core.Deps) func(dir string, create bool) (tui.Session, error) {
	flags := a.changedFlags(cmd)
	return func(dir string, create bool) (tui.Session, error) {
		if a.opts.OpenFiles == nil {
			return tui.Session{}, errors.New("there is no project storage here")
		}
		var made []string
		open := dir
		if create {
			if a.opts.MakeDir == nil {
				return tui.Session{}, errors.New("directories cannot be made here")
			}
			var err error
			if open, made, err = makeDir(a.opts.MakeDir, dir); err != nil {
				return tui.Session{}, fmt.Errorf("make the directory: %w", err)
			}
		}
		discard := func() { removeMade(made) }
		files, err := a.opts.OpenFiles(open) // the path makeDir made, when it made one
		if err != nil {
			discard()
			return tui.Session{}, err
		}
		files = a.pin(files, dir, nil) // the found parent's file: checked reads
		closeFiles := func() {
			if c, ok := files.(io.Closer); ok {
				_ = c.Close()
			}
		}
		d, closeSeams, err := a.sessionDeps(deps, flags, dir)
		if err != nil {
			closeFiles()
			discard()
			return tui.Session{}, err
		}
		d.Files = func() (core.Files, error) { return files, nil }
		d.ProjectDir = dir
		return tui.Session{Deps: d, Dir: dir, Git: tui.GitCommand(dir), GitRun: tui.GitRunner(dir), GitCmd: tui.GitExec(dir),
			ProjectFlag: flagFor(dir), Discard: discard, Close: func() {
				closeFiles()
				closeSeams()
			}}, nil
	}
}

// sessionDeps is deps with the configuration resolved for the project in
// dir: a fresh resolution (the first project's file is merged into a.v),
// with the schema database and installer built again when it differs from
// the one the TUI started with. closeSeams releases what was built here.
func (a *app) sessionDeps(deps core.Deps, flags map[string]string, dir string) (core.Deps, func(), error) {
	src := config.Sources{UserFile: a.configFile, ProjectDir: dir, ReadProject: a.readProject(dir), Interactive: a.opts.Interactive, NoFiles: a.opts.NoConfigFiles}
	cfg, err := config.Load(withFlags(flags), src)
	if err != nil {
		return deps, nil, err
	}
	if dir != a.dir {
		deps.Search = nil // the search was about the first project
	}
	a.searchSeams(&deps, dir) // Trusted follows the session's project
	if !a.opts.NoConfigFiles {
		deps.Config = &configStore{src: src, flags: flags}
	}
	if a.opts.Imports != nil {
		deps.Imports = a.opts.Imports(cfg.ImportRootList())
	}
	if reflect.DeepEqual(cfg, a.cfg) {
		return deps, func() {}, nil
	}
	quiet := Env{Config: cfg, Log: deps.Log, Progress: func(string, ...any) {}}
	var closeSeams func() error
	deps.Schema, deps.Assets, closeSeams = a.seams(quiet)
	return deps, func() { _ = closeSeams() }, nil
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
