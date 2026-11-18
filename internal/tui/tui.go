//go:build !js

// Package tui is DomainForge's terminal UI: a lazygit-style frame of list
// panels and a detail pane over the project model.
//
// It is a front end like internal/cli: it calls the core operations in
// process (the same core.Op table and core.Deps the CLI builds) and never
// reads or writes project files itself. Reads are export, validate and the
// show operations; every edit is a core write operation, so it goes
// through core's edit pipeline, is written at once, and appears in the
// command log as the command line that does the same
// (internal/cliform, generated from the operation table).
//
// Native only: the browser has its own playground.
package tui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// Run runs the TUI on the terminal until the user quits.
func Run(ctx context.Context, o Options, in io.Reader, out io.Writer) error {
	o.Context = ctx
	opts := []tea.ProgramOption{tea.WithContext(ctx)}
	if in != nil {
		opts = append(opts, tea.WithInput(in))
	}
	if out != nil {
		opts = append(opts, tea.WithOutput(out))
	}
	_, err := tea.NewProgram(New(o), opts...).Run()
	if errors.Is(err, tea.ErrProgramKilled) && ctx.Err() != nil {
		return nil
	}
	if err != nil {
		return fmt.Errorf("run the TUI: %w", err)
	}
	return nil
}

func stripANSI(s string) string { return ansi.Strip(s) }

// editorArgv is $VISUAL, else $EDITOR, else vi, split into words.
func editorArgv(getenv func(string) string) []string {
	for _, k := range []string{"VISUAL", "EDITOR"} {
		if v := strings.Fields(getenv(k)); len(v) > 0 {
			return v
		}
	}
	return []string{"vi"}
}

// editorCmd opens path in the editor, at line when the editor takes +N
// (vi, vim, nvim, nano, emacs, micro, kak, helix all do).
func editorCmd(getenv func(string) string, path string, line int) *exec.Cmd {
	argv := editorArgv(getenv)
	if line > 0 {
		argv = append(argv, "+"+strconv.Itoa(line))
	}
	argv = append(argv, path)
	return exec.Command(argv[0], argv[1:]...) //nolint:gosec // the user's own editor
}

// editTextCmd writes text to a temporary file, returns the command that
// edits it and a function that reads it back and removes the file.
func editTextCmd(getenv func(string) string, text string) (*exec.Cmd, func() (string, error), error) {
	f, err := os.CreateTemp("", "domainforge-*.md")
	if err != nil {
		return nil, nil, fmt.Errorf("create a temporary file: %w", err)
	}
	name := f.Name()
	if _, err := f.WriteString(text); err != nil {
		_ = f.Close()
		_ = os.Remove(name)
		return nil, nil, fmt.Errorf("write %s: %w", name, err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(name)
		return nil, nil, fmt.Errorf("write %s: %w", name, err)
	}
	read := func() (string, error) {
		defer func() { _ = os.Remove(name) }()
		b, err := os.ReadFile(name) //nolint:gosec // our own temporary file
		if err != nil {
			return "", fmt.Errorf("read %s: %w", name, err)
		}
		return string(b), nil
	}
	return editorCmd(getenv, name, 0), read, nil
}

// GitCommand is the native git seam: the branch and whether the project
// directory has uncommitted changes, from the git binary. It reports false
// when dir is not in a work tree or git is missing, and gives up after two
// seconds; the TUI never waits for it.
func GitCommand(dir string) func(context.Context) (GitInfo, bool) {
	return func(ctx context.Context) (GitInfo, bool) {
		ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		branch, err := exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "--abbrev-ref", "HEAD").Output()
		if err != nil {
			return GitInfo{}, false
		}
		status, err := exec.CommandContext(ctx, "git", "-C", dir, "status", "--porcelain", "--", ".").Output()
		if err != nil {
			return GitInfo{Branch: strings.TrimSpace(string(branch))}, true
		}
		return GitInfo{Branch: strings.TrimSpace(string(branch)), Dirty: len(strings.TrimSpace(string(status))) > 0}, true
	}
}
