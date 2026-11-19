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
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// Run runs the TUI on the terminal until the user quits. Cancelling ctx
// (main cancels it on SIGINT and SIGTERM) and SIGHUP ask it to quit the
// way q does: writes in flight finish first (operations run on a context
// that is not cancelled), and the terminal is restored. Bubble Tea's own
// signal handler, which quits at once, is off.
func Run(ctx context.Context, o Options, in io.Reader, out io.Writer) error {
	o.Context = context.WithoutCancel(ctx)
	opts := []tea.ProgramOption{tea.WithoutSignalHandler()}
	if in != nil {
		opts = append(opts, tea.WithInput(in))
	}
	if out != nil {
		opts = append(opts, tea.WithOutput(out))
	}
	p := tea.NewProgram(New(o), opts...)
	sig := make(chan os.Signal, 2)
	signal.Notify(sig, syscall.SIGHUP)
	defer signal.Stop(sig)
	done := make(chan struct{})
	defer close(done)
	go func() {
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				p.Send(quitMsg{})
				ctx = context.Background() // once
			case <-sig:
				p.Send(quitMsg{}) // a second request quits without waiting
			}
		}
	}()
	final, err := p.Run()
	// The session opened last (Projects) holds its files and, when its
	// configuration differed, a schema database of its own: release them
	// once writes are done (under the executor's write lock).
	if m, ok := final.(*Model); ok && m.close != nil {
		m.exec.do(m.close)
	}
	if err != nil && !errors.Is(err, tea.ErrProgramKilled) {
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

// editorCmd opens path in the editor, at line for editors known to take
// one: +N (vi, vim, nvim, nano, emacs, micro, kak, helix, …) or VS Code's
// -g path:N. Others just open the file.
func editorCmd(getenv func(string) string, path string, line int) *exec.Cmd {
	argv := editorArgv(getenv)
	switch base := filepath.Base(argv[0]); {
	case line <= 0:
		argv = append(argv, path)
	case plusLine[base]:
		argv = append(argv, "+"+strconv.Itoa(line), path)
	case base == "code" || base == "code-insiders" || base == "codium":
		argv = append(argv, "-g", path+":"+strconv.Itoa(line))
	default:
		argv = append(argv, path)
	}
	return exec.Command(argv[0], argv[1:]...) //nolint:gosec // the user's own editor
}

// plusLine are the editors that take +N to open at line N.
var plusLine = map[string]bool{
	"vi": true, "vim": true, "nvim": true, "nvi": true, "view": true, "nano": true, "emacs": true, "emacsclient": true,
	"micro": true, "kak": true, "hx": true, "helix": true, "vis": true, "mg": true, "joe": true, "ne": true,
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
