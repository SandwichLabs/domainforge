//go:build !js

package tui

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/gen"
	"github.com/SandwichLabs/domainforge/internal/textsafe"
)

// gitChange is one generated file git reports as changed.
type gitChange struct {
	path   string
	status string // add, update or remove
}

// commitOff is why c cannot commit, or "".
func (m *Model) commitOff() string {
	switch {
	case m.o.GitRun == nil || m.o.GitCmd == nil:
		return "git is not available here"
	case m.gw.noRepo != "":
		return m.gw.noRepo
	}
	return ""
}

// genCommit asks git which generated files differ from the last commit
// (every file the manifest lists, the manifest, and anything a write here
// removed), then opens the commit form for exactly those.
func (m *Model) genCommit() tea.Cmd {
	gw := &m.gw
	if r := m.commitOff(); r != "" {
		return m.say("Commit is off: " + r)
	}
	if gw.committing {
		return nil
	}
	cands := append(slices.Clone(m.genPaths()), gw.touched...)
	slices.Sort(cands)
	cands = slices.Compact(cands)
	gw.committing = true
	ctx, stop := context.WithTimeout(m.rctx, 10*time.Second)
	run := m.o.GitRun
	m.reading++
	epoch := m.epoch
	return tea.Batch(func() tea.Msg {
		defer stop()
		// git runs in the project directory, which may be below the
		// repository's root: pathspecs are relative to it, but status
		// reports paths from the root, so its prefix comes off them.
		prefix, err := run(ctx, "rev-parse", "--show-prefix")
		var out string
		if err == nil {
			out, err = run(ctx, append([]string{"--literal-pathspecs", "status", "--porcelain", "-z", "--untracked-files=all", "--"}, cands...)...)
		}
		prefix = strings.TrimSpace(prefix)
		return readMsg{epoch: epoch, apply: func(m *Model) tea.Cmd {
			m.gw.committing = false
			if err != nil {
				return m.say("git status failed: " + oneLine(err.Error()))
			}
			changes := parsePorcelain(out, prefix)
			if len(changes) == 0 {
				return m.say("Nothing to commit: the generated files are as last committed")
			}
			return m.openCommitForm(changes)
		}}
	}, m.spin())
}

// parsePorcelain reads git status --porcelain -z.
func parsePorcelain(out, prefix string) []gitChange {
	var changes []gitChange
	parts := strings.Split(out, "\x00")
	for i := 0; i < len(parts); i++ {
		e := parts[i]
		if len(e) < 4 {
			continue
		}
		xy, path := e[:2], e[3:]
		if xy[0] == 'R' || xy[0] == 'C' {
			i++ // the source path follows
		}
		rel, ok := strings.CutPrefix(path, prefix)
		if !ok {
			continue // outside the project (a rename's other side)
		}
		path = rel
		st := "update"
		switch {
		case xy == "??" || strings.Contains(xy, "A"):
			st = "add"
		case strings.Contains(xy, "D"):
			st = "remove"
		}
		changes = append(changes, gitChange{path: path, status: st})
	}
	return changes
}

// openCommitForm opens the commit form for changes, its message built from
// them.
func (m *Model) openCommitForm(changes []gitChange) tea.Cmd {
	var names, parts []string
	for _, t := range m.gw.targets {
		if t.Enabled {
			names = append(names, t.Name)
		}
	}
	for _, c := range changes {
		if c.path != gen.ManifestFile {
			parts = append(parts, c.status+" "+c.path)
		}
	}
	msg := "Regenerate " + strings.Join(names, " and ")
	if len(parts) > 3 {
		parts = append(parts[:3], fmt.Sprintf("and %d more", len(parts)-3))
	}
	if len(parts) > 0 {
		msg += ": " + strings.Join(parts, ", ")
	}
	n := len(changes)
	m.form = &form{title: "Commit the generated files", fields: []*formField{textField("Message", msg)},
		hint: fmt.Sprintf("git add and commit %d file%s, nothing else; git gets the terminal %s enter commit %s esc cancel", n, pluralS(n), m.g.dot, m.g.dot),
		submit: func(m *Model, v []string) tea.Cmd {
			if strings.TrimSpace(v[0]) == "" {
				m.form.busy, m.form.err = false, "a commit needs a message"
				return nil
			}
			return m.gitCommit(v[0], changes)
		}}
	return nil
}

// Codes of the commit (they never leave the TUI).
const codeCommitFailed = "git.commit_failed"

// lockedBuffer collects a command's output, written from its goroutines.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// gitCommit stages exactly the given files, then runs git commit with them
// as the pathspec (so nothing else staged is swept in) with the terminal
// handed over, as $EDITOR is: hooks and a signing pinentry can ask. Its
// output goes to the terminal and to the command log. It never pushes. It
// is a write: busy until it finishes, logged, serialised with the others.
func (m *Model) gitCommit(msg string, changes []gitChange) tea.Cmd {
	if m.readOnly() {
		return m.say(readOnlyMsg)
	}
	var paths, quoted []string
	for _, c := range changes {
		paths = append(paths, c.path)
		quoted = append(quoted, textsafe.ShellQuote(c.path))
	}
	line := "git add -- " + strings.Join(quoted, " ") + " && git commit -m " + textsafe.ShellQuote(msg) + " -- " + strings.Join(quoted, " ")
	formID := 0
	if m.form != nil {
		formID = m.form.id
	}
	ctx, run, ex := m.ctx, m.o.GitRun, m.exec
	// Staging takes the write lock, as a write does: it never waits behind
	// a read on the project lane (a check, a suggestion), which it cancels.
	said := m.cancelProjectReads()
	m.busy++
	stage := func() tea.Msg {
		var err error
		ex.do(func() { err = stageFiles(ctx, run, changes) })
		return commitStagedMsg{formID: formID, line: line, paths: paths, msg: msg, err: err}
	}
	if said != nil {
		return tea.Batch(said, stage)
	}
	return stage
}

// stageFiles is git add of the files there and git rm --cached of the
// ones removed.
func stageFiles(ctx context.Context, run func(context.Context, ...string) (string, error), changes []gitChange) error {
	var present, gone []string
	for _, c := range changes {
		if c.status == "remove" {
			gone = append(gone, c.path)
		} else {
			present = append(present, c.path)
		}
	}
	if len(present) > 0 {
		if _, err := run(ctx, append([]string{"--literal-pathspecs", "add", "--"}, present...)...); err != nil {
			return fmt.Errorf("git add failed: %w", err)
		}
	}
	if len(gone) > 0 {
		if _, err := run(ctx, append([]string{"--literal-pathspecs", "rm", "--cached", "-q", "--ignore-unmatch", "--"}, gone...)...); err != nil {
			return fmt.Errorf("git rm failed: %w", err)
		}
	}
	return nil
}

// commitMsg handles the commit's steps after staging.
func (m *Model) commitMsg(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case commitStagedMsg:
		if msg.err != nil {
			return m.commitFinished(msg.formID, msg.line, msg.err, "")
		}
		c := m.o.GitCmd(append([]string{"--literal-pathspecs", "commit", "-m", msg.msg, "--"}, msg.paths...)...)
		out := &lockedBuffer{}
		c.Stdout = io.MultiWriter(orStd(c.Stdout, os.Stdout), out)
		c.Stderr = io.MultiWriter(orStd(c.Stderr, os.Stderr), out)
		formID, line := msg.formID, msg.line
		return m.o.Exec(c, func(err error) tea.Msg { return commitDoneMsg{formID: formID, line: line, err: err, out: out} })
	case commitDoneMsg:
		return m.commitFinished(msg.formID, msg.line, msg.err, msg.out.String())
	}
	return nil
}

func orStd(w, std io.Writer) io.Writer {
	if w != nil {
		return w
	}
	return std
}

// commitFinished reports the commit as a write's outcome (opDoneMsg), its
// output in the log.
func (m *Model) commitFinished(formID int, line string, err error, output string) tea.Cmd {
	ctx, run, epoch := m.ctx, m.o.GitRun, m.epoch
	return func() tea.Msg {
		done := opDoneMsg{epoch: epoch, formID: formID, op: "git.commit", line: line, fail: formFail}
		if err != nil {
			msg := "git commit failed: " + err.Error()
			if o := strings.TrimSpace(output); o != "" {
				msg += ": " + lastLines(o, 3)
			}
			done.failed, done.problems = true, []contract.Problem{{Code: codeCommitFailed, Severity: contract.SeverityError, Message: msg}}
			return done
		}
		sha, _ := run(ctx, "rev-parse", "--short", "HEAD")
		done.then = func(m *Model) tea.Cmd {
			m.closeForm()
			for _, l := range strings.Split(strings.TrimSpace(output), "\n") {
				if l = strings.TrimSpace(l); l != "" {
					m.logLine("  "+l, false, "")
				}
			}
			m.gw.histDone = false
			return m.say(m.g.check + " Committed " + strings.TrimSpace(sha) + " (not pushed)")
		}
		return done
	}
}

// lastLines is the last n lines of s, joined.
func lastLines(s string, n int) string {
	ls := strings.Split(s, "\n")
	return strings.Join(ls[max(len(ls)-n, 0):], " / ")
}

// loadHistory reads git log of the generated files: History. It is a read
// (cancelled on quit), off the executor: git's own files only.
func (m *Model) loadHistory() tea.Cmd {
	gw := &m.gw
	gw.histBusy = true
	if m.o.GitRun == nil {
		gw.histBusy, gw.histDone, gw.histNote = false, true, "git is not available here"
		return nil
	}
	paths := []string{"gen"}
	for _, t := range gw.targets {
		if !strings.HasPrefix(t.Output, "gen/") {
			paths = append(paths, t.Output)
		}
	}
	ctx, stop := context.WithTimeout(m.rctx, 5*time.Second)
	run := m.o.GitRun
	m.reading++
	epoch := m.epoch
	return tea.Batch(func() tea.Msg {
		defer stop()
		inside, err := run(ctx, "rev-parse", "--is-inside-work-tree")
		repo := err == nil && strings.TrimSpace(inside) == "true"
		var out string
		if repo {
			out, err = run(ctx, append([]string{"--literal-pathspecs", "log", "-n", "20", "--format=%h%x1f%cr%x1f%s", "--"}, paths...)...)
		}
		return readMsg{epoch: epoch, apply: func(m *Model) tea.Cmd {
			gw := &m.gw
			gw.histBusy, gw.histDone = false, true
			gw.history, gw.histNote, gw.noRepo = nil, "", ""
			if !repo {
				gw.histNote, gw.noRepo = "not a git repository", "not a git repository"
				return nil
			}
			if err != nil {
				gw.histNote = "no commits yet"
				return nil
			}
			for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
				if parts := strings.SplitN(l, "\x1f", 3); len(parts) == 3 {
					gw.history = append(gw.history, histEntry{sha: parts[0], when: shortAgo(parts[1]), subject: parts[2]})
				}
			}
			if len(gw.history) == 0 {
				gw.histNote = "no commits of the generated files yet"
			}
			gw.hCur = min(gw.hCur, max(len(gw.history)-1, 0))
			return nil
		}}
	}, m.spin())
}

// shortAgo turns git's "2 hours ago" into "2h".
func shortAgo(s string) string {
	f := strings.Fields(s)
	if len(f) < 2 {
		return s
	}
	unit := map[string]string{"second": "s", "minute": "m", "hour": "h", "day": "d", "week": "w", "month": "mo", "year": "y"}
	if u, ok := unit[strings.TrimSuffix(f[1], "s")]; ok {
		return f[0] + u
	}
	return s
}

// GitRunner is the native GitRun seam: git -C dir with args, its standard
// output, and an error carrying its standard error.
func GitRunner(dir string) func(context.Context, ...string) (string, error) {
	return func(ctx context.Context, args ...string) (string, error) {
		c := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...) //nolint:gosec // fixed git subcommands
		var stderr strings.Builder
		c.Stderr = &stderr
		out, err := c.Output()
		if err != nil {
			if msg := strings.TrimSpace(stderr.String()); msg != "" {
				return string(out), fmt.Errorf("%w: %s", err, msg)
			}
			return string(out), err
		}
		return string(out), nil
	}
}

// GitExec is the native GitCmd seam: the git command the commit hands the
// terminal to.
func GitExec(dir string) func(args ...string) *exec.Cmd {
	return func(args ...string) *exec.Cmd {
		return exec.Command("git", append([]string{"-C", dir}, args...)...) //nolint:gosec // fixed git subcommands
	}
}

type (
	// commitStagedMsg: the files are staged; the commit runs next, with
	// the terminal handed over.
	commitStagedMsg struct {
		formID int
		line   string
		paths  []string
		msg    string
		err    error
	}
	// commitDoneMsg: git commit returned.
	commitDoneMsg struct {
		formID int
		line   string
		err    error
		out    *lockedBuffer
	}
)
