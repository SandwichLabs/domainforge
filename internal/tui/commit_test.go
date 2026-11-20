//go:build !js

package tui

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/gen"
	"github.com/SandwichLabs/domainforge/internal/store"
)

// addField adds a text field to an object through its Fields table.
func addField(h *harness, ctx, obj, name string) {
	h.t.Helper()
	h.selectObject(ctx, obj)
	h.press("enter")
	require.Equal(h.t, "Fields", h.m.curTabName())
	h.press("n")
	h.typ(name)
	h.press("tab")
	h.typ("text")
	h.press("enter")
	h.send(toastMsg{seq: h.m.toastSeq})
}

// c commits every generated file git reports changed: two writes, one
// commit of both; nothing else staged goes in, nothing is pushed.
func TestGenerate_Commit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	h := newHarness(t, "checkout", 120, 36, withGit)
	gitIn(t, h.dir)
	h.write("README.md", "staged, not generated\n")
	git(t, h.dir, "add", "README.md")
	genDiff(h)
	h.press("w", "g", "d")
	addField(h, "Ordering", "Customer", "nickname")
	h.press("g", "o", "w")
	require.Contains(t, h.read("gen/schemas/Customer.json"), "nickname")
	h.press("c")
	require.NotNil(t, h.m.form)
	msg := h.m.form.fields[0].in.String()
	assert.Contains(t, msg, "Regenerate openapi and jsonschema: update gen/openapi.yaml, update gen/schemas/Customer.json, update gen/schemas/Order.json")
	h.press("enter")
	require.Nil(t, h.m.form, h.m.opProbs)
	assert.Contains(t, h.m.toast, "Committed")
	assert.True(t, slices.ContainsFunc(h.m.log, func(e logEntry) bool {
		return strings.HasPrefix(e.line, "git add -- gen/.manifest gen/openapi.yaml gen/schemas/Customer.json gen/schemas/Order.json && git commit -m ")
	}), "the log has the git commands: %v", h.m.log)
	files := git(t, h.dir, "show", "--name-only", "--format=", "HEAD")
	assert.Equal(t, "gen/.manifest\ngen/openapi.yaml\ngen/schemas/Customer.json\ngen/schemas/Order.json\n", files, "both writes")
	assert.Contains(t, git(t, h.dir, "status", "--porcelain"), "A  README.md", "the staged file stays staged")
	require.NotEmpty(t, h.m.gw.history)
	assert.Equal(t, "Regenerate openapi and jsonschema", strings.SplitN(h.m.gw.history[0].subject, ":", 2)[0])
	h.press("c")
	assert.Contains(t, h.m.toast, "Nothing to commit")
}

// The project one level below the repository's root: status reports
// paths from the root, the commit takes them from the project.
func TestGenerate_CommitInASubdirectory(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	root := t.TempDir()
	var dir string
	h := newHarness(t, "checkout", 120, 36, func(o *Options) {
		dir = filepath.Join(root, "checkout")
		require.NoError(t, os.Rename(o.Dir, dir))
		o.Dir = dir
		o.Deps.Files = func() (core.Files, error) { return store.Open(dir) }
		withGit(o)
	})
	h.dir = dir
	gitIn(t, root)
	h.write("README.md", "staged, not generated\n")
	git(t, root, "add", "checkout/README.md")
	genDiff(h)
	h.press("w", "g", "d")
	addField(h, "Ordering", "Customer", "nickname")
	h.press("g", "o", "w", "c")
	require.NotNil(t, h.m.form, h.m.toast)
	assert.Contains(t, h.m.form.fields[0].in.String(), "update gen/schemas/Customer.json, update gen/schemas/Order.json")
	h.press("enter")
	require.Nil(t, h.m.form, h.m.opProbs)
	files := git(t, root, "show", "--name-only", "--format=", "HEAD")
	assert.Equal(t, "checkout/gen/.manifest\ncheckout/gen/openapi.yaml\ncheckout/gen/schemas/Customer.json\ncheckout/gen/schemas/Order.json\n", files)
	assert.Contains(t, git(t, root, "status", "--porcelain"), "A  checkout/README.md")
	require.NotEmpty(t, h.m.gw.history, "history reads from the project directory too")
}

// fakeGit records the git commands; status reports two changed files.
type fakeGit struct {
	runs, handed [][]string
}

func (f *fakeGit) opts(o *Options) {
	o.GitRun = func(_ context.Context, args ...string) (string, error) {
		f.runs = append(f.runs, args)
		switch {
		case slices.Contains(args, "--is-inside-work-tree"):
			return "true\n", nil
		case slices.Contains(args, "status"):
			return " M gen/openapi.yaml\x00?? gen/schemas/New.json\x00", nil
		case slices.Contains(args, "--show-prefix"):
			return "\n", nil
		case slices.Contains(args, "--short"):
			return "abc1234\n", nil
		}
		return "", nil
	}
	o.GitCmd = func(args ...string) *exec.Cmd {
		c := exec.Command("true")
		c.Args = append([]string{"git"}, args...)
		return c
	}
	o.Exec = func(c *exec.Cmd, done func(error) tea.Msg) tea.Cmd {
		f.handed = append(f.handed, c.Args[1:])
		return func() tea.Msg { return done(nil) }
	}
}

// git commit gets the terminal (hooks and a signing pinentry can ask);
// every path-taking git command takes its paths literally.
func TestGenerate_CommitHandsOverTheTerminal(t *testing.T) {
	f := &fakeGit{}
	h := newHarness(t, "checkout", 120, 36, f.opts)
	h.press("g", "o", "c")
	require.NotNil(t, h.m.form)
	msg := h.m.form.fields[0].in.String()
	assert.Equal(t, "Regenerate openapi and jsonschema: update gen/openapi.yaml, add gen/schemas/New.json", msg)
	h.press("enter")
	require.Len(t, f.handed, 1, "the commit ran with the terminal handed over")
	assert.Equal(t, []string{"--literal-pathspecs", "commit", "-m", msg, "--", "gen/openapi.yaml", "gen/schemas/New.json"}, f.handed[0])
	for _, r := range f.runs {
		if slices.Contains(r, "add") || slices.Contains(r, "status") || slices.Contains(r, "log") {
			assert.Equal(t, "--literal-pathspecs", r[0], "%v", r)
		}
		assert.NotContains(t, r, "commit", "git commit never runs behind the UI")
		assert.NotContains(t, r, "push")
	}
	assert.True(t, slices.ContainsFunc(f.runs, func(r []string) bool { return slices.Contains(r, "add") }))
	assert.Contains(t, h.m.toast, "Committed abc1234")
	assert.Nil(t, h.m.form)
}

func TestGenerate_CommitOffOutsideARepository(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	h := newHarness(t, "checkout", 120, 36, withGit)
	t.Setenv("GIT_CEILING_DIRECTORIES", h.dir+"/..")
	h.m.gw.histDone = false // read it again, with the ceiling set
	genDiff(h)
	assert.Contains(t, h.frame(), "c off: not a git repository")
	h.press("w", "c")
	assert.Nil(t, h.m.form, "no form to fail on submit")
	assert.Contains(t, h.m.toast, "Commit is off: not a git repository")
	h.press(":")
	for _, it := range h.m.paletteItems() {
		assert.NotContains(t, it.label, "Commit", "the palette leaves it out")
	}
}

// A hand edit of a generated file after a write makes the dry run stale at
// the next poll, as a model edit does.
func TestGenerate_HandEditAfterAWriteReruns(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	genDiff(h)
	h.press("w")
	h.send(pollTickMsg{})
	require.False(t, h.m.genFile().Edited)
	h.write("gen/openapi.yaml", h.read("gen/openapi.yaml")+"# later\n")
	h.send(pollTickMsg{})
	require.NotNil(t, h.m.genFile())
	assert.True(t, h.m.genFile().Edited, "the poll saw it and the dry run ran again")
	assert.Equal(t, gen.StatusChanged, h.m.genFile().Status)
}

// w writes exactly what was shown: a change since the dry run (not yet
// noticed by the poll) refuses the write and runs the dry run again.
func TestGenerate_WriteRefusesAStaleDryRun(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	genDiff(h)
	before := h.read("gen/openapi.yaml")
	order := h.read("contexts/ordering/objects/order.yaml")
	h.write("contexts/ordering/objects/order.yaml", strings.Replace(order, "name: notes", "name: memo", 1))
	h.press("w")
	require.NotEmpty(t, h.m.opProbs)
	assert.Equal(t, core.CodeGenChangedSince, h.m.opProbs[0].Code)
	assert.Equal(t, before, h.read("gen/openapi.yaml"), "nothing written")
	require.NotNil(t, h.m.gw.run)
	h.press("w")
	assert.Contains(t, h.read("gen/openapi.yaml"), "memo:", "the reviewed run is written")
}

// Palette verbs are labelled from the element the key acts on: from
// Generate, the Domain selection; in the Fields table, the field.
func TestPalette_VerbsNameWhatTheyActOn(t *testing.T) {
	find := func(h *harness, key string) palItem {
		h.t.Helper()
		for _, it := range h.m.paletteCommands() {
			if it.key == key && strings.HasPrefix(it.id, "cmd:"+strconv.Itoa(wsDomain)+":") {
				return it
			}
		}
		h.t.Fatalf("no %s command", key)
		return palItem{}
	}
	h := newHarness(t, "checkout", 120, 36)
	h.selectObject("Ordering", "Money")
	h.press("g", "o", ":")
	it := find(h, "d")
	assert.Equal(t, "Delete object Ordering.Money", it.label)
	assert.Equal(t, "domainforge rm Ordering.Money --yes", it.cli)
	h.typ("delete object ordering.money")
	h.press("enter")
	require.NotNil(t, h.m.confirm)
	assert.Equal(t, "Delete object Ordering.Money?", h.m.confirm.title)
	h.press("esc")

	h2 := newHarness(t, "checkout", 120, 36)
	onPlacedAt(h2)
	h2.press("g", "o", ":")
	it = find(h2, "d")
	assert.Equal(t, "Delete field Ordering.Order.placedAt", it.label)
	assert.Equal(t, "domainforge rm Ordering.Order.placedAt --yes", it.cli)
	assert.Equal(t, "Rename field Ordering.Order.placedAt", find(h2, "r").label)
	h2.typ("delete field")
	h2.press("enter")
	require.NotNil(t, h2.m.confirm)
	assert.Equal(t, "Delete field Ordering.Order.placedAt?", h2.m.confirm.title)
	h2.press("esc")

	// A term: no object verbs.
	h3 := newHarness(t, "checkout", 120, 36)
	h3.press("3", ":")
	for _, it := range h3.m.paletteCommands() {
		assert.NotEqual(t, "m", it.key, it.label)
	}
}

// Undo in the palette shows what the log will.
func TestPalette_UndoShowsTheLogLine(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	addNotes(h)
	h.press(":")
	h.typ("undo")
	items := h.m.paletteItems()
	require.NotEmpty(t, items)
	assert.Equal(t, "u", items[0].key)
	assert.Equal(t, "(undo: restore 1 file: contexts/ordering/objects/order.yaml)", items[0].cli)
	h.press("enter")
	assert.Equal(t, items[0].cli, h.lastLog())
}
