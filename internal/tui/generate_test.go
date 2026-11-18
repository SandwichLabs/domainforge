//go:build !js

package tui

import (
	"context"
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

func withGit(o *Options) { o.GitRun = GitRunner(o.Dir) }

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
	assert.Equal(t, "gen/openapi.yaml", h.m.gw.outSel, "the first changed file is focused")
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
	assert.Contains(t, h.m.gw.written, "gen/openapi.yaml")
	assert.Contains(t, h.m.gw.written, gen.ManifestFile)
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

// c commits exactly the files w wrote, with a message prefilled from the
// change; nothing else staged goes in, and nothing is pushed.
func TestGenerate_Commit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	h := newHarness(t, "checkout", 120, 36, withGit)
	gitIn(t, h.dir)
	h.write("README.md", "staged, not generated\n")
	git(t, h.dir, "add", "README.md")
	genDiff(h)
	h.press("w")
	h.press("c")
	require.NotNil(t, h.m.form)
	msg := h.m.form.fields[0].in.String()
	assert.Contains(t, msg, "Regenerate openapi and jsonschema: update gen/openapi.yaml (+8 -0)")
	h.press("enter")
	require.Nil(t, h.m.form, h.m.opProbs)
	assert.Contains(t, h.m.toast, "Committed")
	assert.True(t, slices.ContainsFunc(h.m.log, func(e logEntry) bool {
		return strings.HasPrefix(e.line, "git add -- gen/openapi.yaml gen/schemas/Order.json gen/.manifest && git commit -m ")
	}), "the log has the git commands: %v", h.m.log)
	files := git(t, h.dir, "show", "--name-only", "--format=", "HEAD")
	assert.Equal(t, "gen/.manifest\ngen/openapi.yaml\ngen/schemas/Order.json\n", files)
	assert.Contains(t, git(t, h.dir, "status", "--porcelain"), "A  README.md", "the staged file stays staged")
	require.NotEmpty(t, h.m.gw.history)
	assert.Equal(t, strings.SplitN(msg, ":", 2)[0], strings.SplitN(h.m.gw.history[0].subject, ":", 2)[0])
	h.press("c")
	assert.Contains(t, h.m.toast, "Nothing to commit")
}

func TestGenerate_CommitRefusedOutsideARepository(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(t.TempDir()))
	h := newHarness(t, "checkout", 120, 36, withGit)
	genDiff(h)
	assert.Contains(t, h.frame(), "not a git repository")
	h.press("w", "c", "enter")
	require.NotNil(t, h.m.form, "the form stays open with the reason")
	assert.Contains(t, h.m.form.err, "not in a git repository")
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
	assert.Contains(t, h.read("domainforge.yaml"), "enabled: true")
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
	h.press("]", "]", "]")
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
	assert.Equal(t, l.File, h.m.gw.outSel)
	assert.Equal(t, l.From, h.m.genCursorLine())
	assert.Contains(t, h.frame(), strings.TrimSpace(l.Text))
}

// The palette: fuzzy over commands (key and CLI form) and elements; enter
// runs a command as its key or jumps to an element; q is text in it.
func TestPalette_RunAndJump(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.press(":")
	assert.Equal(t, modePalette, h.m.mode())
	h.typ("dry run every")
	items := h.m.paletteItems()
	require.NotEmpty(t, items)
	assert.Equal(t, "Dry run every target", items[0].label)
	assert.Equal(t, "domainforge gen all --dry-run", items[0].cli)
	assert.Contains(t, h.frame(), "PALETTE")
	h.press("enter")
	assert.Nil(t, h.m.pal)
	assert.Equal(t, wsGenerate, h.m.ws)
	assert.Equal(t, "domainforge gen all --dry-run", h.lastLog())

	h.press("ctrl+p")
	h.typ("orderline q")
	assert.False(t, h.quit, "q is text in the palette")
	for range 2 {
		h.press("backspace")
	}
	items = h.m.paletteItems()
	require.NotEmpty(t, items)
	assert.Equal(t, "Ordering.OrderLine", items[0].label, "fuzzy")
	h.press("enter")
	assert.Equal(t, wsDomain, h.m.ws)
	_, o := h.m.selObject()
	assert.Equal(t, "OrderLine", o.Name)

	h.press(":")
	items = h.m.paletteItems()
	assert.Equal(t, grpRecent, items[0].group, "recent picks first")
	assert.Equal(t, "Ordering.OrderLine", items[0].label)
	h.press("esc")
	assert.Nil(t, h.m.pal)
}

// tab previews an element behind the palette without closing it.
func TestPalette_TabPreviews(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.press(":")
	h.typ("REQ-002")
	h.press("tab")
	require.NotNil(t, h.m.pal)
	assert.Equal(t, "REQ-002", h.m.selRef())
}

// The problems panel lists gen.* findings after validate's; enter on one
// opens Generate's Lint; f filters by severity.
func TestProblems_PanelGenFindingsAndFilter(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.press("g", "o", "!")
	ps := h.m.problemList()
	i := -1
	for j, p := range ps {
		if strings.HasPrefix(p.Code, "gen.") {
			i = j
			break
		}
	}
	require.GreaterOrEqual(t, i, 0, "the dry run's findings are listed")
	assert.Contains(t, h.frame(), "generate")
	for range i {
		h.press("j")
	}
	h.press("enter")
	assert.Equal(t, overlayNone, h.m.overlay)
	assert.Equal(t, wsGenerate, h.m.ws)
	assert.Equal(t, tabLint, h.m.gw.tab)

	h.press("!", "f")
	assert.Equal(t, "errors", probFilters[h.m.probF].name)
	assert.Empty(t, h.m.problemList())
	assert.Contains(t, h.frame(), "No errors")
	h.press("f", "f")
	assert.Equal(t, "info", probFilters[h.m.probF].name)
	for _, p := range h.m.problemList() {
		assert.Equal(t, "info", string(p.Severity))
	}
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

// Undo and redo of several edits (a field added, an object renamed with
// its references, an object deleted) restore the files byte for byte.
func TestUndoRedo_RestoresTheFiles(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	start := modelFiles(t, h.dir)
	addNotes(h)
	h.selectObject("Ordering", "Money")
	h.press("r", "ctrl+u")
	h.typ("Amount")
	h.press("enter")
	require.True(t, h.exists("contexts/ordering/objects/amount.yaml"))
	h.selectObject("Payments", "Payment")
	h.press("d", "tab", "enter")
	require.False(t, h.exists("contexts/payments/objects/payment.yaml"))
	end := modelFiles(t, h.dir)
	require.Len(t, h.m.undo, 3)

	h.press("u")
	assert.Contains(t, h.lastLog(), "(undo: restore 2 files: contexts/ordering/flows/place-order.yaml, contexts/payments/objects/payment.yaml)")
	assert.Contains(t, h.m.toast, "Undid: object rm Payments.Payment --yes")
	h.press("u", "u")
	assert.Equal(t, start, modelFiles(t, h.dir), "three undos: as it was")
	assert.Empty(t, h.m.undo)
	require.Len(t, h.m.redo, 3)
	_, o := h.m.selObject()
	require.NotNil(t, o)

	h.press("ctrl+r", "ctrl+r", "ctrl+r")
	assert.Equal(t, end, modelFiles(t, h.dir), "three redos: as it was after")
	h.press("ctrl+r")
	assert.Equal(t, "Nothing to redo", h.m.toast)
	h.press("u", "u", "u")
	assert.Equal(t, start, modelFiles(t, h.dir))

	// A new edit drops what could be redone.
	addNotes(h)
	assert.Empty(t, h.m.redo)
}

// Undo is refused, and the history cleared, when a file it would restore
// changed on disk: at once if the poll has not noticed, with a toast when
// it has.
func TestUndo_RefusedAfterAnExternalChange(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	addNotes(h)
	changed := h.read("contexts/ordering/objects/order.yaml") + "# by hand\n"
	h.write("contexts/ordering/objects/order.yaml", changed)
	h.press("u")
	assert.Contains(t, h.m.toast, "Can't undo")
	assert.Contains(t, h.m.toast, "changed")
	assert.Equal(t, changed, h.read("contexts/ordering/objects/order.yaml"), "nothing restored")
	assert.Empty(t, h.m.undo)

	h2 := newHarness(t, "checkout", 120, 36)
	addNotes(h2)
	h2.write("contexts/ordering/objects/order.yaml", h2.read("contexts/ordering/objects/order.yaml")+"# by hand\n")
	h2.send(pollTickMsg{})
	assert.Contains(t, h2.m.toast, "Undo history cleared: contexts/ordering/objects/order.yaml changed on disk")
	h2.press("u")
	assert.Equal(t, "Nothing to undo", h2.m.toast)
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
	t0 := time.Now()
	h.press("esc", "q")
	require.True(t, h.quit)
	select {
	case err := <-slow.done:
		assert.ErrorIs(t, err, context.Canceled)
		assert.Less(t, time.Since(t0), time.Second)
	case <-time.After(3 * time.Second):
		t.Fatal("quitting left the read running")
	}
}

// A palette command waits like its key: w from the palette after a model
// change writes the dry run of the change, not the one shown before it.
func TestPalette_CommandWaitsForTheDryRun(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.press("g", "o", "g", "d")
	addNotes(h)
	h.press(":")
	h.typ("write the generated")
	h.press("enter")
	assert.Contains(t, h.read("gen/openapi.yaml"), "notes:")
}
