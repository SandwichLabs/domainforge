//go:build !js

package tui

import (
	"context"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/gen"
)

// addNotes adds a field to Ordering.Order through the Fields table, so the
// generated files are stale, and clears the toast.
func addNotes(h *harness) {
	h.t.Helper()
	orderFields(h)
	h.press("n")
	h.typ("notes")
	h.press("tab")
	h.typ("text")
	h.press("enter")
	require.Contains(h.t, h.read("contexts/ordering/objects/order.yaml"), "name: notes")
	h.send(toastMsg{seq: h.m.toastSeq})
}

// genDiff adds a field and opens Generate, whose dry run has a diff.
func genDiff(h *harness) {
	addNotes(h)
	h.press("g", "o")
	h.send(toastMsg{seq: h.m.toastSeq})
}

func (h *harness) write(rel, data string) {
	h.t.Helper()
	require.NoError(h.t, os.WriteFile(filepath.Join(h.dir, filepath.FromSlash(rel)), []byte(data), 0o644))
}

// withGit uses the real git in the project directory, and runs the commit
// it hands the terminal to.
func withGit(o *Options) {
	o.GitRun = GitRunner(o.Dir)
	exe := GitExec(o.Dir)
	o.GitCmd = func(args ...string) *exec.Cmd {
		c := exe(args...)
		c.Stdout, c.Stderr = io.Discard, io.Discard
		return c
	}
	o.Exec = func(c *exec.Cmd, done func(error) tea.Msg) tea.Cmd {
		return func() tea.Msg { return done(c.Run()) }
	}
}

func statuses(files []core.GenFile) map[string]string {
	out := map[string]string{}
	for _, f := range files {
		out[f.Path] = f.Status
	}
	return out
}

// The generate journey: entering runs the dry run, J moves between hunks,
// t traces the line, enter goes to its source in Domain, esc comes back, w
// writes (a toast, the manifest), and the next dry run is all unchanged.
func TestGenerate_Journey(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	addNotes(h)
	h.press("g", "o")
	require.NotNil(t, h.m.gw.run, "entering ran the dry run")
	assert.True(t, h.m.gw.run.DryRun)
	assert.Equal(t, "domainforge gen all --dry-run", h.lastLog())
	assert.Equal(t, gen.StatusChanged, statuses(h.m.gw.run.Files)["gen/openapi.yaml"])
	assert.Equal(t, "gen/openapi.yaml", h.m.gw.outCur.key, "the first changed file is focused")
	f := h.frame()
	assert.Contains(t, f, "~ gen/openapi.yaml")
	assert.Contains(t, f, "+         notes:")
	assert.Contains(t, f, "trace  field Ordering.Order.notes", "the strip names the focused hunk's source")

	h.press("enter") // the diff
	require.Equal(t, focusMain, h.m.gw.focus)
	rows := h.m.diffRows()
	h.press("J")
	assert.True(t, rows[h.m.gw.row].head)
	assert.Positive(t, h.m.gw.row)
	h.press("K")
	assert.Equal(t, 0, h.m.gw.row)
	h.press("J", "K", "j", "j", "j", "j")
	line := h.m.genCursorLine()
	h.press("t")
	assert.Equal(t, tabTrace, h.m.gw.tab)
	require.NotNil(t, h.m.gw.chain)
	assert.Equal(t, "gen/openapi.yaml:"+strconv.Itoa(line), h.m.gw.chainFor)
	assert.Equal(t, "field Ordering.Order.notes", h.m.gw.chain.Sources[0].Label)
	assert.Contains(t, h.lastLog(), "domainforge gen trace gen/openapi.yaml:")

	h.press("enter")
	assert.Equal(t, wsDomain, h.m.ws, "enter goes to the source")
	_, o := h.m.selObject()
	assert.Equal(t, "Order", o.Name)
	assert.Equal(t, "Fields", h.m.curTabName())
	assert.Equal(t, "notes", h.m.selField().Name)
	assert.Contains(t, h.frame(), "esc back to Generate")
	h.press("esc")
	assert.Equal(t, wsGenerate, h.m.ws, "esc goes back")

	h.press("w")
	assert.Contains(t, h.read("gen/openapi.yaml"), "notes:")
	assert.Contains(t, h.read(gen.ManifestFile), "gen/openapi.yaml")
	assert.Contains(t, h.m.toast, "Wrote 2 files")
	assert.Equal(t, "domainforge gen all", h.lastLog())
	require.NotNil(t, h.m.gw.run)
	for p, s := range statuses(h.m.gw.run.Files) {
		assert.Equal(t, gen.StatusUnchanged, s, "%s after the write", p)
	}
	assert.Contains(t, h.m.gw.touched, "gen/openapi.yaml")
	assert.Contains(t, h.m.gw.touched, gen.ManifestFile)
}

// x runs one target alone; X runs them all again.
func TestGenerate_DryRunOneTarget(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	genDiff(h)
	h.press("1", "x")
	assert.Equal(t, "domainforge gen openapi --dry-run", h.lastLog())
	assert.Len(t, h.m.gw.run.Files, 2, "openapi.yaml and the manifest")
	h.press("X")
	assert.Equal(t, "domainforge gen all --dry-run", h.lastLog())
}

// Errors in the model turn w off, and the footer says why.
func TestGenerate_BlockedByErrors(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	_, err := core.ObjectFieldAdd().Run(context.Background(), h.m.o.Deps, core.FieldAddIn{Object: "Ordering.Order", Name: "broken", Type: "Nope"})
	require.NoError(t, err)
	before := h.read("gen/openapi.yaml")
	h.press("R", "g", "o")
	require.Positive(t, h.m.snap.errors)
	f := h.frame()
	assert.Contains(t, f, "w off: 1 error")
	assert.Contains(t, f, "press ! to view")
	h.press("w")
	assert.Contains(t, h.m.toast, "Write is off")
	assert.Equal(t, before, h.read("gen/openapi.yaml"))
	h.press("!")
	assert.Equal(t, overlayProblems, h.m.overlay)
}

// A hand-edited generated file asks before w replaces it; Cancel is the
// default.
func TestGenerate_HandEditConfirm(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	edited := h.read("gen/openapi.yaml") + "# my note\n"
	h.write("gen/openapi.yaml", edited)
	h.press("g", "o")
	require.NotNil(t, h.m.gw.run)
	require.True(t, h.m.genFile().Edited)
	h.press("w")
	require.NotNil(t, h.m.confirm)
	assert.Equal(t, "Overwrite hand edits?", h.m.confirm.title)
	assert.Contains(t, strings.Join(h.m.confirm.lines, "\n"), "gen/openapi.yaml")
	h.press("enter") // Cancel
	assert.Equal(t, edited, h.read("gen/openapi.yaml"))
	h.press("w", "tab", "enter")
	assert.NotContains(t, h.read("gen/openapi.yaml"), "# my note")
	assert.Equal(t, "domainforge gen all --yes", h.lastLog())
}

// gitIn makes dir a repository with everything committed, with its own
// identity and no user or system config.
func gitIn(t *testing.T, dir string) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"}, {"config", "user.name", "Test"}, {"config", "user.email", "test@example.com"},
		{"config", "commit.gpgsign", "false"}, {"add", "-A"}, {"commit", "-q", "-m", "start"},
	} {
		out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
		require.NoError(t, err, "git %v: %s", args, out)
	}
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	require.NoError(t, err, "git %v: %s", args, out)
	return string(out)
}

// space disables a target in domainforge.yaml; the dry run then skips it.
func TestGenerate_ToggleTarget(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.press("g", "o", "1", "space")
	assert.Contains(t, h.read("domainforge.yaml"), "gen:\n  openapi:\n    enabled: false\n")
	assert.Equal(t, "domainforge gen disable openapi", h.lastLog())
	require.NotEmpty(t, h.m.gw.targets)
	assert.False(t, h.m.gw.targets[0].Enabled)
	_, ok := statuses(h.m.gw.run.Files)["gen/openapi.yaml"]
	assert.False(t, ok, "gen all skips it")
	h.press("space")
	assert.NotContains(t, h.read("domainforge.yaml"), "gen:", "enabled is the default again: the entry goes")
}

// Keys that act on the dry run wait while it is not the current
// snapshot's, and replay when it lands.
func TestGenerate_KeysWaitForTheDryRun(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	addNotes(h)
	h.hold()
	h.press("g", "o", "w")
	assert.Len(t, h.m.keybuf, 1, "w waits for the dry run")
	h.release()
	assert.Empty(t, h.m.keybuf)
	assert.Contains(t, h.read("gen/openapi.yaml"), "notes:", "w wrote what the dry run showed")
}

// Domain's Trace tab: requirements, the object, its spec lines; enter opens
// the line in Generate's Preview.
func TestDomainTraceTab(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	orderFields(h)
	h.press("]", "]", "]", "]")
	require.Equal(t, "Trace", h.m.curTabName())
	out := h.m.traceShown()
	require.NotNil(t, out)
	require.NotEmpty(t, out.Locations)
	f := h.frame()
	assert.Contains(t, f, "REQ-001")
	assert.Contains(t, f, "Spec lines")
	assert.Contains(t, f, "gen/openapi.yaml:")
	h.press("j", "enter")
	l := out.Locations[1]
	assert.Equal(t, wsGenerate, h.m.ws)
	assert.Equal(t, tabPreview, h.m.gw.tab)
	assert.Equal(t, l.File, h.m.gw.outCur.key)
	assert.Equal(t, l.From, h.m.genCursorLine())
	assert.Contains(t, h.frame(), strings.TrimSpace(l.Text))
}

// modelFiles reads every model file of the project.
func modelFiles(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	require.NoError(t, filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		rel = filepath.ToSlash(rel)
		if rel == "domainforge.yaml" || rel == "glossary.yaml" || rel == "requirements.yaml" || strings.HasPrefix(rel, "contexts/") {
			b, err := os.ReadFile(p)
			require.NoError(t, err)
			out[rel] = string(b)
		}
		return nil
	}))
	return out
}

// slowSearch blocks a search until its context ends (or 10 s pass).
type slowSearch struct {
	knownTerms
	started chan struct{}
	done    chan error
}

func (s slowSearch) Search(ctx context.Context, _ core.SearchQuery) (core.SearchResult, error) {
	s.started <- struct{}{}
	select {
	case <-ctx.Done():
		s.done <- ctx.Err()
		return core.SearchResult{}, ctx.Err()
	case <-time.After(10 * time.Second):
		s.done <- nil
		return core.SearchResult{}, nil
	}
}

// Quitting cancels the reads in flight at once (a slow embeddings server
// once held the exit for seconds); only writes are waited for.
func TestQuit_CancelsSlowReads(t *testing.T) {
	slow := slowSearch{started: make(chan struct{}, 4), done: make(chan error, 4)}
	h := newHarness(t, "checkout", 120, 36, func(o *Options) { o.Deps.Schema = slow })
	h.press("g", "s", "/")
	h.typ("order")
	h.hold()
	h.send(searchTickMsg{seq: h.m.sch.seq})
	held := h.held
	h.held, h.holding = nil, false
	for _, c := range held {
		go func(c tea.Cmd) {
			if b, ok := c().(tea.BatchMsg); ok {
				for _, cc := range b {
					if cc != nil {
						go cc()
					}
				}
			}
		}(c)
	}
	select {
	case <-slow.started:
	case <-time.After(5 * time.Second):
		t.Fatal("the search never started")
	}
	h.press("esc", "q")
	require.True(t, h.quit)
	select {
	case err := <-slow.done:
		// Canceled, not the stand-in's own 10 s end: quitting ended it.
		assert.ErrorIs(t, err, context.Canceled)
	case <-time.After(3 * time.Second):
		t.Fatal("quitting left the read running")
	}
}

// The tla target, off in the example, runs alone from [1] (x), and its
// modules preview, diff and trace like any output.
func TestGenerate_TLATarget(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.press("g", "o", "1", "<", "j", "j")
	name, _ := h.m.genTargetName()
	require.Equal(t, gen.TargetTLA, name)
	assert.Contains(t, h.frame(), "TLA+")
	h.press("x")
	assert.Equal(t, "domainforge gen tla --dry-run", h.lastLog())
	st := statuses(h.m.gw.run.Files)
	assert.Equal(t, gen.StatusNew, st["gen/tla/Ordering_Order_lifecycle.tla"])
	assert.Equal(t, gen.StatusNew, st["gen/tla/Ordering_PlaceOrder.witness.cfg"])
	for h.m.gw.outCur.key != "gen/tla/Ordering_Order_lifecycle.tla" {
		before := h.m.gw.outCur.key
		h.press("2", "j")
		require.NotEqual(t, before, h.m.gw.outCur.key, "no lifecycle module in [2]")
	}
	for h.m.gw.tab != tabPreview {
		h.press("]")
	}
	f := h.frame()
	assert.Contains(t, f, "---- MODULE Ordering_Order_lifecycle ----")
	h.press("enter")
	for range 60 {
		h.press("j")
	}
	h.press("t")
	require.NotNil(t, h.m.gw.chain)
	assert.Contains(t, h.m.gw.chainFor, "gen/tla/Ordering_Order_lifecycle.tla:")
	assert.NotEmpty(t, h.m.gw.chain.Sources)
	h.press("w")
	assert.Contains(t, h.read("gen/tla/Ordering_Order_lifecycle.tla"), "Placed_PaymentReceived_Paid ==")
	var lines []string
	for _, l := range h.m.log {
		lines = append(lines, l.line)
	}
	assert.Contains(t, lines, "domainforge gen tla")
}

// Every target runs its own op from the Generate workspace (a new target
// such as docs needs no case here): genOp names gen.<target>.
func TestGenOp_EveryTarget(t *testing.T) {
	for _, name := range gen.TargetNames() {
		assert.Equal(t, "gen."+name, genOp(name).Meta.Name, name)
	}
	assert.Contains(t, gen.TargetNames(), gen.TargetDocs)
}

// eval under strict: w writes the other targets and fails; the failure is
// shown (!), and the targets and the dry run are read again, not left as
// they were before the write.
func TestGenerate_StrictEvalFailsAfterWriting(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.write("domainforge.yaml", h.read("domainforge.yaml")+"gen:\n  eval:\n    enabled: true\n    settings:\n      strict: \"true\"\n")
	// A rule the evaluator refuses: the checkout's own all lower.
	order := "contexts/ordering/objects/order.yaml"
	h.write(order, strings.Replace(h.read(order), "rules:\n", "rules:\n  - id: R-099\n    expression: \"{'a': 1}.map(k, k).size() == 1\"\n", 1))
	genDiff(h)
	require.NotNil(t, h.m.gw.run)
	h.press("w")
	assert.Contains(t, h.read("gen/openapi.yaml"), "notes:", "the other targets are written")
	assert.True(t, h.m.opFailed)
	assert.True(t, slices.ContainsFunc(h.m.opProbs, func(p contract.Problem) bool { return p.Code == gen.CodeEvalUnsupported }),
		"the failure is kept for !")
	assert.Contains(t, h.m.toast, "eval refuses an expression under strict")
	require.NotNil(t, h.m.gw.run, "the dry run ran again")
	assert.Equal(t, gen.StatusUnchanged, statuses(h.m.gw.run.Files)["gen/openapi.yaml"])
}
