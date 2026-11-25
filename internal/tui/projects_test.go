//go:build !js

package tui

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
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
	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/projects"
	"github.com/SandwichLabs/domainforge/internal/store"
)

// pjWorld is a home directory with three listed projects: shop (the
// checkout example, a git repository in the fake), rooms (from the
// booking template) and old (blank, archived), and start/, an empty
// directory to start outside a project.
type pjWorld struct {
	t    *testing.T
	root string
	reg  *projects.Registry
	// mkdir, when set, makes a new project's directory instead of
	// OpenFiles (a test that makes it unwritable).
	mkdir func(dir string) error
}

func (w *pjWorld) dir(name string) string { return filepath.Join(w.root, name) }

func newPJWorld(t *testing.T) *pjWorld {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	w := &pjWorld{t: t, root: root}
	clock := time.UnixMilli(1_790_000_000_000).Add(-72 * time.Hour)
	w.reg = projects.Open(filepath.Join(root, ".data"), func() time.Time { clock = clock.Add(time.Hour); return clock })
	copyDir(t, filepath.Join("..", "..", "examples", "checkout"), w.dir("shop"))
	for name, tpl := range map[string]string{"rooms": "booking", "old": ""} {
		require.NoError(t, os.MkdirAll(w.dir(name), 0o755))
		files, err := store.Open(w.dir(name))
		require.NoError(t, err)
		d := core.Deps{Files: func() (core.Files, error) { return files, nil }}
		_, err = core.Init().Run(context.Background(), d, core.InitIn{Name: strings.ToUpper(name[:1]) + name[1:], Template: tpl})
		require.NoError(t, err)
		require.NoError(t, files.Close())
	}
	require.NoError(t, os.MkdirAll(w.dir("start"), 0o755))
	for _, p := range []struct{ dir, name string }{{"old", "Old"}, {"rooms", "Rooms"}, {"shop", "Checkout"}} {
		_, err := w.reg.Touch(context.Background(), w.dir(p.dir), p.name)
		require.NoError(t, err)
	}
	_, _, err = w.reg.Update(context.Background(), w.dir("old"), func(e *core.ProjectEntry) { e.Archived = true })
	require.NoError(t, err)
	return w
}

// sessions is the world's Options.Session: base's seams on d, made first
// with create (Discard removes what was made, deepest first).
func (w *pjWorld) sessions(base core.Deps, git func(context.Context) (GitInfo, bool)) func(d string, create bool) (Session, error) {
	return func(d string, create bool) (Session, error) {
		var made []string // what create makes, deepest first, for Discard
		if create {
			for cur := d; ; cur = filepath.Dir(cur) {
				if _, err := os.Lstat(cur); err == nil || cur == filepath.Dir(cur) {
					break
				}
				made = append(made, cur)
			}
			if w.mkdir != nil {
				if err := w.mkdir(d); err != nil {
					return Session{}, err
				}
			}
		}
		files, err := base.OpenFiles(d, create)
		if err != nil {
			return Session{}, err
		}
		dd := base
		dd.Files = func() (core.Files, error) { return files, nil }
		dd.ProjectDir = d
		return Session{Deps: dd, Dir: d, Git: git, ProjectFlag: d, Close: func() {
			if c, ok := files.(*store.OSFiles); ok {
				_ = c.Close()
			}
		}, Discard: func() {
			for _, m := range made {
				if os.Remove(m) != nil {
					return
				}
			}
		}}, nil
	}
}

// git is the fake git of the world: shop is a repository with history,
// the others are not.
func (w *pjWorld) git(dir string) func(context.Context, ...string) (string, error) {
	return func(_ context.Context, args ...string) (string, error) {
		if dir != w.dir("shop") {
			return "", errors.New("not a git repository")
		}
		switch strings.Join(args, " ") {
		case "rev-parse --is-inside-work-tree":
			return "true\n", nil
		case "rev-parse --abbrev-ref HEAD":
			return "main\n", nil
		case "status --porcelain -- .":
			return " M glossary.yaml\n", nil
		}
		if len(args) > 0 && args[0] == "log" {
			return "abc1234\x1f2 days ago\x1fAdd the order lifecycle\n" + "def5678\x1f5 days ago\x1fStart the checkout model\n", nil
		}
		return "", nil
	}
}

// at starts the TUI on dir with the world's list, sessions and git.
func (w *pjWorld) at(dir string) opt {
	return func(o *Options) {
		o.Dir = dir
		base := o.Deps
		base.Projects = w.reg
		base.OpenFiles = func(d string, create bool) (core.Files, error) {
			if create {
				if err := os.MkdirAll(d, 0o755); err != nil {
					return nil, err
				}
			}
			return store.Open(d)
		}
		base.RealPath = func(d string) string {
			c, err := projects.Canon(d)
			require.NoError(w.t, err)
			return c
		}
		session := w.sessions(base, o.Git)
		first, err := session(dir, false)
		require.NoError(w.t, err)
		o.Deps = first.Deps
		o.Session = session
		o.GitIn = w.git
		o.Cwd = w.dir("start")
		o.Getenv = func(k string) string {
			if k == "HOME" {
				return w.root
			}
			return ""
		}
	}
}

func (w *pjWorld) harness(start string, width, height int, opts ...opt) *harness {
	h := newHarness(w.t, "", width, height, append([]opt{w.at(w.dir(start))}, opts...)...)
	h.dir = w.dir(start)
	return h
}

// listed is the list of projects' paths and names, newest first.
func (w *pjWorld) listed() []string {
	l, err := w.reg.List(context.Background())
	require.NoError(w.t, err)
	var out []string
	for _, e := range l.Entries {
		rel, _ := filepath.Rel(w.root, e.Path)
		s := rel + " " + e.Name
		if e.Archived {
			s += " (archived)"
		}
		out = append(out, s)
	}
	return out
}

// toRecent focuses [1] and puts the cursor on the project in dir.
func (h *harness) toRecent(dir string) {
	h.t.Helper()
	h.press("1", "<")
	for range 10 {
		if e := h.m.pjProject(); e != nil && e.Path == dir {
			return
		}
		h.press("j")
	}
	h.t.Fatalf("project %s is not listed", dir)
}

type pjCase struct {
	name  string
	start string
	w, h  int
	opts  []opt
	drive func(w *pjWorld, h *harness)
}

// pjDeleteChoice opens d on rooms; pjDeleteConfirm goes on to the typed
// confirmation.
func pjDeleteChoice(w *pjWorld, h *harness) {
	h.press("g", "p")
	h.toRecent(w.dir("rooms"))
	h.press("d")
}

func pjDeleteConfirm(w *pjWorld, h *harness) {
	pjDeleteChoice(w, h)
	h.press("tab", "tab", "enter")
}

func pjCases() []pjCase {
	return []pjCase{
		{"projects_landing_120x36", "start", 120, 36, nil, func(*pjWorld, *harness) {}},
		{"projects_landing_80x24", "start", 80, 24, nil, func(*pjWorld, *harness) {}},
		{"projects_landing_70x20", "start", 70, 20, nil, func(*pjWorld, *harness) {}},
		{"projects_landing_mono_ascii_120x36", "start", 120, 36, []opt{withTheme(ThemeMono, GlyphsASCII)}, func(*pjWorld, *harness) {}},
		{"projects_templates_120x36", "start", 120, 36, nil, func(_ *pjWorld, h *harness) { h.press("2", "j", "j") }},
		{"projects_templates_70x20", "start", 70, 20, nil, func(_ *pjWorld, h *harness) { h.press("2", "j", "j", "j", "enter") }},
		{"projects_overview_120x36", "shop", 120, 36, nil, func(_ *pjWorld, h *harness) { h.press("g", "p") }},
		{"projects_overview_80x24", "shop", 80, 24, nil, func(_ *pjWorld, h *harness) { h.press("g", "p") }},
		{"projects_activity_120x36", "shop", 120, 36, nil, func(_ *pjWorld, h *harness) { h.press("g", "p", "]") }},
		{"projects_settings_120x36", "shop", 120, 36, nil, func(_ *pjWorld, h *harness) { h.press("g", "p", "]", "]") }},
		{"projects_settings_70x20", "shop", 70, 20, nil, func(_ *pjWorld, h *harness) { h.press("g", "p", "]", "]", "l") }},
		{"projects_new_form_120x36", "shop", 120, 36, nil, func(_ *pjWorld, h *harness) { h.press("g", "p", "n"); h.typ("Rooms") }},
		{"projects_new_form_80x24", "start", 80, 24, nil, func(_ *pjWorld, h *harness) { h.press("n"); h.typ("Shop") }},
		{"projects_delete_choice_120x36", "shop", 120, 36, nil, func(w *pjWorld, h *harness) {
			h.press("g", "p")
			h.toRecent(w.dir("rooms"))
			h.press("d")
		}},
		{"projects_delete_confirm_120x36", "shop", 120, 36, nil, func(w *pjWorld, h *harness) {
			h.press("g", "p")
			h.toRecent(w.dir("rooms"))
			h.press("d", "tab", "tab", "enter")
			h.typ("Ro")
		}},
		{"projects_delete_confirm_70x20", "shop", 70, 20, nil, pjDeleteConfirm},
		{"projects_delete_confirm_80x24", "shop", 80, 24, nil, pjDeleteConfirm},
		{"projects_delete_choice_80x24", "shop", 80, 24, nil, pjDeleteChoice},
		{"projects_delete_choice_70x20", "shop", 70, 20, nil, pjDeleteChoice},
		{"projects_templates_80x24", "start", 80, 24, nil, func(_ *pjWorld, h *harness) { h.press("2", "j", "j") }},
		{"projects_overview_70x20", "shop", 70, 20, nil, func(_ *pjWorld, h *harness) { h.press("g", "p", "l") }},
		{"projects_activity_80x24", "shop", 80, 24, nil, func(_ *pjWorld, h *harness) { h.press("g", "p", "]") }},
		{"projects_activity_70x20", "shop", 70, 20, nil, func(_ *pjWorld, h *harness) { h.press("g", "p", "]", "l") }},
		{"projects_settings_80x24", "shop", 80, 24, nil, func(_ *pjWorld, h *harness) { h.press("g", "p", "]", "]") }},
		{"projects_new_form_70x20", "shop", 70, 20, nil, func(_ *pjWorld, h *harness) { h.press("g", "p", "n"); h.typ("Rooms") }},
	}
}

func (tc pjCase) frame() frameCase {
	return frameCase{tc.name, func(t *testing.T, extra ...opt) *harness {
		w := newPJWorld(t)
		h := w.harness(tc.start, tc.w, tc.h, append(tc.opts, extra...)...)
		tc.drive(w, h)
		return h
	}}
}

func TestProjects_Golden(t *testing.T) { goldenFrames(t, frames(pjCases())) }

// Every Projects state is pure ASCII with ASCII glyphs.
func TestProjects_ASCII(t *testing.T) { asciiFrames(t, frames(pjCases())) }

// Every Projects state, dialog and form fits every size.
func TestProjects_FitsEverySize(t *testing.T) {
	states := map[string]func(w *pjWorld, h *harness){
		"landing":   func(*pjWorld, *harness) {},
		"templates": func(_ *pjWorld, h *harness) { h.press("2", "j", "j") },
		"overview":  func(_ *pjWorld, h *harness) { h.press("g", "p") },
		"activity":  func(_ *pjWorld, h *harness) { h.press("g", "p", "]") },
		"settings":  func(_ *pjWorld, h *harness) { h.press("g", "p", "]", "]", "e") },
		"new":       func(_ *pjWorld, h *harness) { h.press("g", "p", "n") },
		"duplicate": func(w *pjWorld, h *harness) { h.press("g", "p"); h.toRecent(w.dir("rooms")); h.press("D") },
		"rename":    func(w *pjWorld, h *harness) { h.press("g", "p"); h.toRecent(w.dir("rooms")); h.press("r") },
		"choice":    pjDeleteChoice,
		"confirm":   pjDeleteConfirm,
		"help":      func(_ *pjWorld, h *harness) { h.press("g", "p", "?") },
		"palette":   func(_ *pjWorld, h *harness) { h.press("g", "p", ":") },
	}
	sizes := [][2]int{{40, 10}, {44, 12}, {52, 16}, {60, 18}, {70, 20}, {79, 23}, {80, 24}, {100, 30}, {120, 36}, {160, 48}, {200, 60}}
	for name, drive := range states {
		t.Run(name, func(t *testing.T) {
			w := newPJWorld(t)
			start := "shop"
			if name == "landing" || name == "templates" {
				start = "start"
			}
			h := w.harness(start, 120, 36)
			drive(w, h)
			for _, sz := range sizes {
				h.send(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
				f := h.frame() // checks w×h
				assert.NotContains(t, f, "Enlarge the terminal", "%d×%d", sz[0], sz[1])
			}
		})
	}
}

// Badges are read for the rows in view (and the selected one), never for
// the whole list: thirty listed projects in a short panel cost a
// screenful of project show reads.
func TestProjects_BadgesOnlyForRowsInView(t *testing.T) {
	w := newPJWorld(t)
	for i := range 30 {
		dir := w.dir("p" + strconv.Itoa(i))
		copyDir(t, w.dir("rooms"), dir)
		_, err := w.reg.Touch(context.Background(), dir, "P"+strconv.Itoa(i))
		require.NoError(t, err)
	}
	h := w.harness("start", 80, 24)
	shown := len(h.m.pj.shows)
	rows := h.m.pj.viewTo - h.m.pj.viewFrom
	require.Positive(t, rows)
	assert.LessOrEqual(t, shown, rows+1, "a badge per row in view, not one per listed project")
	assert.Less(t, rows, 33)
	// Moving down reads the rows that come into view, and no others.
	h.press(">")
	assert.LessOrEqual(t, len(h.m.pj.shows), 2*(rows+1))
}

// Outside a project the TUI lands on Projects; creating from a template
// writes the project in its directory and opens it.
func TestProjects_CreateFromTemplateAndOpen(t *testing.T) {
	w := newPJWorld(t)
	h := w.harness("start", 120, 36)
	require.Equal(t, wsProjects, h.m.ws)
	h.press("2", "j", "j", "enter") // Commerce
	require.NotNil(t, h.m.form)
	h.typ("Shop Two")
	h.press("tab", "ctrl+u")
	h.typ(w.dir("shop2"))
	h.hold()
	h.press("enter", "enter", "enter") // through Template and Schema.org: create
	// While init runs, typed keys wait; they replay in the new project.
	h.press("2")
	assert.Equal(t, wsProjects, h.m.ws, "nothing switched before the write")
	h.release()

	assert.Equal(t, wsDomain, h.m.ws)
	assert.Equal(t, stateReady, h.m.snap.state)
	assert.Equal(t, "Shop Two", deref(h.m.snap.doc.Project.Name))
	assert.Equal(t, w.dir("shop2"), h.m.o.Dir)
	assert.Len(t, h.m.snap.doc.Contexts, 2, "the commerce template's contexts")
	assert.Equal(t, pObjects, h.m.focus, "the held 2 replayed in the new project's Domain")
	assert.Equal(t, 1, h.m.epoch)
	var lines []string
	for _, l := range h.m.log {
		lines = append(lines, l.line)
	}
	assert.Equal(t, []string{
		"domainforge init 'Shop Two' --template commerce --project " + w.dir("shop2"),
		"domainforge project open " + w.dir("shop2"),
	}, lines)
	assert.Equal(t, "shop2 Shop Two", w.listed()[0])
	_, err := os.Stat(filepath.Join(w.dir("shop2"), "contexts", "ordering", "objects", "order.yaml"))
	assert.NoError(t, err)
}

// Opening another listed project switches the session: its snapshot,
// undo cleared, selections reset, the writes in flight waited for, and
// keys typed during the switch land in the new project.
func TestProjects_OpenAnotherProjectSwitchesTheSession(t *testing.T) {
	w := newPJWorld(t)
	h := w.harness("shop", 120, 36)
	// An edit in shop puts an entry on the undo stack.
	h.press("1", "n")
	h.typ("Shipping")
	h.press("enter", "enter")
	require.Len(t, h.m.undo, 1)
	require.True(t, h.exists("contexts/shipping/context.yaml"))

	// A write in flight: the switch waits for it.
	h.press("1", "n")
	h.typ("Billing")
	h.press("enter")
	h.hold()
	h.press("enter")
	// rooms is the second row once the list has loaded (shop, touched at
	// start, is first): the keys wait for it (pjWaits).
	h.press("g", "p", "1", "<", "j", "o", "2", "j", "j")
	assert.Equal(t, w.dir("shop"), h.m.o.Dir, "no switch while the write runs")
	h.release()

	assert.True(t, h.exists("contexts/billing/context.yaml"), "the write landed in shop")
	assert.Equal(t, w.dir("rooms"), h.m.o.Dir, "then the session switched")
	assert.Equal(t, "Rooms", deref(h.m.snap.doc.Project.Name))
	assert.Empty(t, h.m.undo, "undo is per project")
	assert.Equal(t, wsDomain, h.m.ws)
	assert.Equal(t, pObjects, h.m.focus)
	assert.Equal(t, 2, h.m.lists[pObjects].cursor, "the held 2 j j moved in the new project")
	assert.Equal(t, "domainforge project open "+w.dir("rooms"), h.lastLog())
	assert.Equal(t, "rooms Rooms", w.listed()[0], "opening touches the list")

	// A stale result of the old session is dropped.
	h.send(readMsg{epoch: 0, apply: func(m *Model) tea.Cmd { m.ws = wsSchema; return nil }})
	assert.Equal(t, wsDomain, h.m.ws)
	h.send(gitMsg{epoch: 0, info: GitInfo{Branch: "stale"}, ok: true})
	assert.NotEqual(t, "stale", h.m.git.Branch)
}

func TestProjects_Duplicate(t *testing.T) {
	w := newPJWorld(t)
	h := w.harness("shop", 120, 36)
	h.press("g", "p")
	h.toRecent(w.dir("shop"))
	h.press("D")
	require.NotNil(t, h.m.form)
	h.press("tab", "ctrl+u")
	h.typ("Shop Copy")
	h.press("enter")
	assert.Nil(t, h.m.form)
	assert.Contains(t, h.m.toast, "Duplicated as Shop Copy")
	assert.Equal(t, "domainforge project duplicate "+w.dir("shop")+" "+w.dir("shop-copy")+" --name 'Shop Copy'", h.lastLog())
	assert.Equal(t, "shop-copy Shop Copy", w.listed()[0])
	e := h.m.pjProject()
	require.NotNil(t, e)
	assert.Equal(t, w.dir("shop-copy"), e.Path, "the copy is selected")
	assert.Equal(t, w.dir("shop"), h.m.o.Dir, "duplicating does not open the copy")
}

// r renames the session's project with an undoable write, and another
// listed project on a session of its own (never on the undo stack).
func TestProjects_Rename(t *testing.T) {
	w := newPJWorld(t)
	h := w.harness("shop", 120, 36)
	h.press("g", "p")
	h.toRecent(w.dir("shop"))
	h.press("r", "ctrl+u")
	h.typ("Shop")
	h.press("enter")
	assert.Equal(t, "Shop", deref(h.m.snap.doc.Project.Name))
	assert.Equal(t, "domainforge project edit --name Shop", h.lastLog())
	assert.Len(t, h.m.undo, 1)

	h.toRecent(w.dir("rooms"))
	h.press("r", "ctrl+u")
	h.typ("Suites")
	h.press("enter")
	assert.Equal(t, "domainforge project edit --name Suites --project "+w.dir("rooms"), h.lastLog())
	assert.Len(t, h.m.undo, 1, "another project's write is not undone here")
	data, err := os.ReadFile(filepath.Join(w.dir("rooms"), model.ProjectFile))
	require.NoError(t, err)
	assert.Contains(t, string(data), "name: Suites")
	assert.Equal(t, "Shop", deref(h.m.snap.doc.Project.Name), "the session's project is untouched")
	assert.Contains(t, w.listed(), "rooms Suites")
}

// An archived project opens read-only: every write is refused (keys, the
// palette, undo), the editor too, and unarchiving lifts it.
func TestProjects_ArchivedIsReadOnly(t *testing.T) {
	w := newPJWorld(t)
	h := w.harness("shop", 120, 36)
	h.press("g", "p")
	h.toRecent(w.dir("shop"))
	h.press("a")
	assert.True(t, h.m.readOnly())
	assert.Contains(t, w.listed(), "shop Checkout (archived)")
	assert.Contains(t, h.frame(), "archived · read-only")

	before := h.read("domainforge.yaml")
	h.press("g", "d", "1", "n")
	h.typ("Shipping")
	h.press("enter", "enter")
	assert.False(t, h.exists("contexts/shipping/context.yaml"), "a write in an archived project is refused")
	assert.Contains(t, h.m.form.err, "archived")
	h.press("esc", "2", "<", "E")
	assert.Empty(t, h.edited, "no $EDITOR on an archived project's files")
	assert.Contains(t, h.m.toast, "archived")
	h.press(":")
	h.typ("rename")
	h.press("esc")
	assert.Equal(t, before, h.read("domainforge.yaml"))

	h.press("g", "p")
	h.toRecent(w.dir("shop"))
	h.press("a")
	assert.False(t, h.m.readOnly())
	h.press("g", "d", "1", "n")
	h.typ("Shipping")
	h.press("enter", "enter")
	assert.True(t, h.exists("contexts/shipping/context.yaml"))

	// Opening an archived project opens it read-only.
	h.press("g", "p")
	h.toRecent(w.dir("old"))
	h.press("o")
	assert.Equal(t, w.dir("old"), h.m.o.Dir)
	assert.True(t, h.m.readOnly())
}

// d offers removing from the list (files stay) or deleting the files: a
// dry run counts them, and the name must be typed.
func TestProjects_DeleteBothPaths(t *testing.T) {
	w := newPJWorld(t)
	h := w.harness("shop", 120, 36)
	h.press("g", "p")

	h.toRecent(w.dir("rooms"))
	h.press("d")
	require.NotNil(t, h.m.confirm)
	h.press("enter") // Cancel is the default
	assert.Nil(t, h.m.confirm)
	assert.Contains(t, w.listed(), "rooms Rooms")

	h.press("d", "tab", "enter") // Remove from list
	assert.NotContains(t, w.listed(), "rooms Rooms")
	_, err := os.Stat(filepath.Join(w.dir("rooms"), model.ProjectFile))
	assert.NoError(t, err, "its files stay")
	assert.Equal(t, "domainforge project forget "+w.dir("rooms"), h.lastLog())

	h.toRecent(w.dir("old"))
	h.press("d", "tab", "tab", "enter")
	require.NotNil(t, h.m.form, "the typed confirmation")
	assert.Contains(t, h.m.form.title, "Delete 3 files of Old")
	h.typ("old")
	h.press("enter")
	assert.Contains(t, h.m.form.err, "type Old exactly")
	_, err = os.Stat(filepath.Join(w.dir("old"), model.ProjectFile))
	require.NoError(t, err, "nothing deleted on a wrong name")
	h.press("ctrl+u")
	h.typ("Old")
	h.press("enter")
	assert.Nil(t, h.m.form)
	entries, err := os.ReadDir(w.dir("old"))
	require.NoError(t, err)
	assert.Empty(t, entries, "the project's files are gone")
	assert.NotContains(t, strings.Join(w.listed(), "\n"), "Old")
	assert.Regexp(t, "^domainforge project delete "+regexp.QuoteMeta(w.dir("old"))+" --confirm-name Old --expect [0-9a-f]{16} --yes$", h.lastLog(),
		"the delete names the dry run it confirms")

	// x removes from the list at once.
	h.toRecent(w.dir("shop"))
	h.press("x")
	assert.Empty(t, w.listed())
}

// A burst typed while a project opens waits for its snapshot and runs
// there, in order; nothing reaches the old project.
func TestProjects_BurstDuringTheSwitch(t *testing.T) {
	w := newPJWorld(t)
	h := w.harness("start", 120, 36)
	h.toRecent(w.dir("shop"))
	h.hold()
	h.press("o")
	// The switch is synchronous; its snapshot and project open are held.
	assert.Equal(t, w.dir("shop"), h.m.o.Dir)
	assert.True(t, h.m.gated(), "input waits for the new project's snapshot")
	h.press("2", "j", "j")
	assert.Equal(t, 0, h.m.lists[pObjects].cursor, "held")
	h.release()
	assert.Equal(t, pObjects, h.m.focus)
	assert.Equal(t, 2, h.m.lists[pObjects].cursor, "the burst replayed in order")
}

// Each Projects write holds input while it runs; its result touches only
// the form it came from, and keys typed meanwhile replay after it, on the
// rows they were aimed at.
func TestProjects_WritesHoldInput(t *testing.T) {
	t.Run("duplicate", func(t *testing.T) {
		w := newPJWorld(t)
		h := w.harness("shop", 120, 36)
		h.press("g", "p")
		h.toRecent(w.dir("shop"))
		h.press("D")
		h.hold()
		h.press("enter", "enter")
		require.NotNil(t, h.m.form)
		assert.True(t, h.m.form.busy, "the form waits for its write")
		h.press("j")
		assert.Equal(t, w.dir("shop"), h.m.pj.sel, "held")
		h.release()
		assert.Nil(t, h.m.form)
		require.Equal(t, "shop-copy Checkout Copy", w.listed()[0])
		assert.Equal(t, w.dir("shop"), h.m.pjProject().Path, "j replayed after the list reloaded: from the copy to the next row")
	})
	t.Run("rename another project", func(t *testing.T) {
		w := newPJWorld(t)
		h := w.harness("shop", 120, 36)
		h.press("g", "p")
		h.toRecent(w.dir("rooms"))
		h.press("r", "ctrl+u")
		h.typ("Suites")
		h.hold()
		h.press("enter", "]")
		assert.Equal(t, pjOverview, h.m.pj.tab, "held")
		h.release()
		assert.Nil(t, h.m.form)
		assert.Contains(t, w.listed(), "rooms Suites")
		assert.Equal(t, pjActivity, h.m.pj.tab, "] replayed after the write")
		assert.Empty(t, h.m.undo)
	})
	t.Run("archive twice", func(t *testing.T) {
		w := newPJWorld(t)
		h := w.harness("shop", 120, 36)
		h.press("g", "p")
		h.toRecent(w.dir("rooms"))
		h.hold()
		h.press("a", "a")
		h.release()
		assert.Contains(t, w.listed(), "rooms Rooms", "archived, then unarchived: in order, on the same row")
		n := len(h.m.log)
		require.GreaterOrEqual(t, n, 2)
		assert.Equal(t, "domainforge project archive "+w.dir("rooms"), h.m.log[n-2].line)
		assert.Equal(t, "domainforge project unarchive "+w.dir("rooms"), h.m.log[n-1].line)
		h.press("a", "r")
		assert.Nil(t, h.m.form, "an archived project is not renamed")
		assert.Contains(t, h.m.toast, "archived")
		h.press("]", "]", "e")
		assert.Nil(t, h.m.form, "nor are its settings edited")
	})
	t.Run("delete: the dry run, then the form", func(t *testing.T) {
		w := newPJWorld(t)
		h := w.harness("shop", 120, 36)
		pjDeleteChoice(w, h)
		h.hold()
		h.press("tab", "tab", "enter")
		assert.Nil(t, h.m.form, "the count is on its way")
		h.typ("Rooms")
		h.release()
		require.NotNil(t, h.m.form, "the typed confirmation opened")
		assert.Equal(t, "Rooms", h.m.form.fields[0].in.String(), "the name typed ahead went to it")
		_, err := os.Stat(filepath.Join(w.dir("rooms"), model.ProjectFile))
		require.NoError(t, err, "nothing is deleted before enter")
		h.press("enter")
		_, err = os.Stat(filepath.Join(w.dir("rooms"), model.ProjectFile))
		assert.ErrorIs(t, err, os.ErrNotExist)
	})
}

// logLines is the command log.
func (h *harness) logLines() []string {
	var out []string
	for _, l := range h.m.log {
		out = append(out, l.line)
	}
	return out
}

// Forgetting the archived project the session is on lifts read-only; a
// on the session's project when the list lacks it adds it first, then
// archives it, with no core error.
func TestProjects_ForgetArchivedSessionProject(t *testing.T) {
	w := newPJWorld(t)
	h := w.harness("old", 120, 36)
	require.True(t, h.m.readOnly(), "old is archived")
	h.press("g", "p")
	h.toRecent(w.dir("old"))
	h.press("x")
	assert.NotContains(t, strings.Join(w.listed(), "\n"), "old Old")
	assert.False(t, h.m.readOnly(), "a project no list archives is not read-only")

	h.toRecent(w.dir("old")) // still shown: the session's project
	h.press("a")
	assert.False(t, h.m.opFailed, "no error: %v", h.m.opProbs)
	assert.Contains(t, w.listed(), "old Old (archived)")
	assert.True(t, h.m.readOnly())
	assert.Equal(t, []string{"domainforge project open " + w.dir("old"), "domainforge project archive " + w.dir("old")},
		h.logLines()[len(h.logLines())-2:])
}

// A relative directory for a new project resolves against where
// DomainForge started, like every other; . is that directory, not the
// session's; the form shows the path and the log names it.
func TestProjects_NewProjectDirectoryResolves(t *testing.T) {
	w := newPJWorld(t)
	h := w.harness("shop", 120, 36)
	h.press("g", "p", "n")
	require.NotNil(t, h.m.form)
	assert.Equal(t, "~/start/spec", h.m.form.fields[1].value(), "absolute, ~ for home")
	h.typ("Two")
	h.press("tab", "ctrl+u")
	h.typ("../two")
	assert.Contains(t, h.frame(), "in ~/two", "where it will be written")
	h.press("enter", "enter", "enter")
	require.Nil(t, h.m.form, "%v %v", h.m.opProbs, h.m.form)
	assert.Equal(t, w.dir("two"), h.m.o.Dir)
	assert.Contains(t, h.logLines(), "domainforge init Two --project "+w.dir("two"))

	h.press("g", "p", "n")
	h.typ("Three")
	h.press("tab", "ctrl+u")
	h.typ(".")
	h.press("enter", "enter", "enter")
	assert.Equal(t, w.dir("start"), h.m.o.Dir, ". is where DomainForge started, not the session's directory")
}

// A new project that fails leaves no directory: a bad name is caught by
// the dry run before any is made, and a write that fails after (an
// unwritable directory) removes the ones made for it.
func TestProjects_FailedCreateLeavesNoDirectories(t *testing.T) {
	w := newPJWorld(t)
	h := w.harness("shop", 120, 36)
	h.press("g", "p", "n")
	h.typ("Bad")
	h.press("tab", "ctrl+u")
	h.typ(w.dir("a/b/c"))
	h.press("enter", "enter")
	h.typ("not-a-release")
	h.press("enter")
	require.NotNil(t, h.m.form)
	assert.Contains(t, h.m.form.err, "not a schema.org release")
	_, err := os.Stat(w.dir("a"))
	assert.ErrorIs(t, err, os.ErrNotExist, "the dry run made nothing")
	h.press("esc")

	if os.Geteuid() == 0 {
		t.Skip("root writes into a read-only directory")
	}
	w.mkdir = func(d string) error {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
		return os.Chmod(d, 0o555)
	}
	t.Cleanup(func() { _ = os.Chmod(w.dir("a/b/c"), 0o755) })
	h.press("n")
	h.typ("Good")
	h.press("tab", "ctrl+u")
	h.typ(w.dir("a/b/c"))
	h.press("enter", "enter", "enter")
	require.NotNil(t, h.m.form, "the write failed")
	assert.NotEmpty(t, h.m.form.err)
	_, err = os.Stat(w.dir("a"))
	assert.ErrorIs(t, err, os.ErrNotExist, "the directories made for it are gone")
	assert.Equal(t, w.dir("shop"), h.m.o.Dir, "still on shop")
}

// Settings and rename check the archived state when submitted, not when
// the form opened.
func TestProjects_EditChecksArchivedAtSubmit(t *testing.T) {
	w := newPJWorld(t)
	h := w.harness("shop", 120, 36)
	h.press("g", "p")
	h.toRecent(w.dir("rooms"))
	h.press("r")
	require.NotNil(t, h.m.form)
	// rooms is archived meanwhile (another process; the list reloads).
	_, _, err := w.reg.Update(context.Background(), w.dir("rooms"), func(e *core.ProjectEntry) { e.Archived = true })
	require.NoError(t, err)
	for i := range h.m.pj.list {
		if h.m.pj.list[i].Path == w.dir("rooms") {
			h.m.pj.list[i].Archived = true
		}
	}
	before, err := os.ReadFile(filepath.Join(w.dir("rooms"), model.ProjectFile))
	require.NoError(t, err)
	h.press("ctrl+u")
	h.typ("Halls")
	h.press("enter")
	require.NotNil(t, h.m.form)
	assert.Contains(t, h.m.form.err, "archived")
	after, err := os.ReadFile(filepath.Join(w.dir("rooms"), model.ProjectFile))
	require.NoError(t, err)
	assert.Equal(t, string(before), string(after))
}

// After a switch, the list's commands name their directory and nothing
// else: no --project for the session's project.
func TestProjects_ListCommandsLogNoProjectFlag(t *testing.T) {
	w := newPJWorld(t)
	h := w.harness("start", 120, 36)
	h.toRecent(w.dir("rooms"))
	h.press("o")
	require.Equal(t, w.dir("rooms"), h.m.o.Dir)
	require.NotEmpty(t, h.m.o.ProjectFlag)
	h.press("g", "p")
	h.toRecent(w.dir("rooms"))
	h.press("a")
	assert.Equal(t, "domainforge project archive "+w.dir("rooms"), h.lastLog())
	h.press("a")
	assert.Equal(t, "domainforge project unarchive "+w.dir("rooms"), h.lastLog())
}

// A link to an archived project is that project: it opens read-only.
func TestProjects_AliasOfAnArchivedProjectIsReadOnly(t *testing.T) {
	w := newPJWorld(t)
	alias := filepath.Join(w.root, "alias")
	require.NoError(t, os.Symlink(w.dir("old"), alias))
	h := newHarness(t, "", 120, 36, w.at(alias))
	assert.Equal(t, w.dir("old"), h.m.pj.here)
	assert.True(t, h.m.readOnly())
	h.press("g", "d", "1", "n")
	h.typ("Shipping")
	h.press("enter", "enter")
	_, err := os.Stat(filepath.Join(w.dir("old"), "contexts", "shipping"))
	assert.ErrorIs(t, err, os.ErrNotExist)
}

// The delete removes what its dry run counted: files that change in
// between refuse it, the count is read again, and the form says so; a
// second confirmation deletes.
func TestProjects_DeleteRefusesAStaleCount(t *testing.T) {
	w := newPJWorld(t)
	h := w.harness("shop", 120, 36)
	h.press("g", "p")
	h.toRecent(w.dir("rooms"))
	h.press("d", "tab", "tab", "enter")
	require.NotNil(t, h.m.form)
	title := h.m.form.title
	formID := h.m.form.id
	// The project gains a file after the dry run (another process adds an
	// object), so the count it showed is stale.
	ctxs, err := os.ReadDir(filepath.Join(w.dir("rooms"), "contexts"))
	require.NoError(t, err)
	require.NotEmpty(t, ctxs)
	extra := filepath.Join(w.dir("rooms"), "contexts", ctxs[0].Name(), "objects", "extra.yaml")
	require.NoError(t, os.WriteFile(extra, []byte("name: Extra\nkind: value_object\n"), 0o644))
	h.typ("Rooms")
	h.hold()
	h.press("enter")
	h.press("x") // typed while the delete runs: lands in the form after
	h.release()
	require.NotNil(t, h.m.form, "refused: the form stays")
	assert.Equal(t, formID, h.m.form.id)
	assert.Contains(t, h.m.form.err, "changed since")
	n := func(title string) int {
		f := strings.Fields(title)
		require.GreaterOrEqual(t, len(f), 2)
		v, err := strconv.Atoi(f[1])
		require.NoError(t, err, title)
		return v
	}
	assert.Equal(t, n(title)+1, n(h.m.form.title), "the form counts the files as they are now")
	_, err = os.Stat(filepath.Join(w.dir("rooms"), model.ProjectFile))
	require.NoError(t, err, "nothing deleted")
	assert.False(t, h.m.form.busy)
	h.press("ctrl+u")
	h.typ("Rooms")
	h.press("enter")
	assert.Nil(t, h.m.form)
	_, err = os.Stat(filepath.Join(w.dir("rooms"), model.ProjectFile))
	assert.ErrorIs(t, err, os.ErrNotExist)
	_, err = os.Stat(extra)
	assert.ErrorIs(t, err, os.ErrNotExist, "the file counted the second time went too")
}

// a on the session's project when the list lacks it is two writes, open
// then archive: keys typed meanwhile wait for both and land after.
func TestProjects_ArchiveUnlistedHoldsKeys(t *testing.T) {
	w := newPJWorld(t)
	h := w.harness("rooms", 120, 36)
	h.press("g", "p")
	h.toRecent(w.dir("rooms"))
	h.press("x") // forget it: the row stays, the session's project
	require.NotContains(t, w.listed(), "rooms Rooms")
	h.toRecent(w.dir("rooms"))
	h.hold()
	h.press("a")
	h.press("j")
	assert.False(t, h.m.readOnly(), "nothing archived yet")
	h.release()
	assert.Contains(t, w.listed(), "rooms Rooms (archived)")
	assert.True(t, h.m.readOnly())
	e := h.m.pjProject()
	require.NotNil(t, e)
	assert.NotEqual(t, w.dir("rooms"), e.Path, "the held j moved off the archived row after both writes")
}

// An archived project opens read-only even when the list cannot be
// written (a newer version's): the archived state is read, not written.
func TestProjects_ArchivedWithANewerList(t *testing.T) {
	w := newPJWorld(t)
	data, err := os.ReadFile(w.reg.Path())
	require.NoError(t, err)
	require.Contains(t, string(data), `"version": 1`)
	require.NoError(t, os.WriteFile(w.reg.Path(), []byte(strings.Replace(string(data), `"version": 1`, `"version": 2`, 1)), 0o600))
	h := w.harness("old", 120, 36)
	assert.True(t, h.m.readOnly())
	h.press("g", "d", "1", "n")
	h.typ("Shipping")
	h.press("enter", "enter")
	_, err = os.Stat(filepath.Join(w.dir("old"), "contexts", "shipping"))
	assert.ErrorIs(t, err, os.ErrNotExist)
}

// A project whose session does not open says why in its own words (an
// invalid project config), not "not found".
func TestProjects_SessionErrorShowsItsProblems(t *testing.T) {
	w := newPJWorld(t)
	h := w.harness("shop", 120, 36, func(o *Options) {
		inner := o.Session
		o.Session = func(d string, create bool) (Session, error) {
			if d == w.dir("rooms") {
				return Session{}, contract.Fail(contract.ExitUsage, "config.invalid", "embed.url cannot be set in a project file", "")
			}
			return inner(d, create)
		}
	})
	h.press("g", "p")
	h.toRecent(w.dir("rooms"))
	h.press("o")
	assert.Equal(t, w.dir("shop"), h.m.o.Dir, "still on shop")
	require.NotEmpty(t, h.m.opProbs)
	assert.Equal(t, "config.invalid", h.m.opProbs[0].Code)
	assert.Contains(t, h.m.toast, "embed.url cannot be set in a project file", "the toast says why")
	require.NotEmpty(t, h.m.log)
	last := h.m.log[len(h.m.log)-1]
	assert.Equal(t, "domainforge project open "+w.dir("rooms"), last.line)
	assert.True(t, last.failed)

	// A directory that is gone says so the same way.
	require.NoError(t, os.RemoveAll(w.dir("old")))
	h.toRecent(w.dir("old"))
	h.m.pj.list[slices.IndexFunc(h.m.pj.list, func(e core.ProjectInfo) bool { return e.Path == w.dir("old") })].Exists = true
	h.press("o")
	assert.Contains(t, h.m.toast, "Cannot open")
	assert.True(t, h.m.log[len(h.m.log)-1].failed)
}

// A project moved and linked back from its old name is its entry: opened
// through the link, an archived one is read-only, and its row is not
// shown twice.
func TestProjects_MovedAndLinkedBackStaysArchived(t *testing.T) {
	w := newPJWorld(t)
	require.NoError(t, os.Rename(w.dir("old"), w.dir("oldreal")))
	require.NoError(t, os.Symlink(w.dir("oldreal"), w.dir("old")))
	h := newHarness(t, "", 120, 36, w.at(w.dir("old")))
	assert.Equal(t, w.dir("oldreal"), h.m.pj.here)
	assert.True(t, h.m.readOnly())
	h.press("g", "p")
	n := 0
	for _, e := range h.m.pjList() {
		if strings.Contains(e.Path, "old") {
			n++
		}
	}
	assert.Equal(t, 1, n, "one row for the project")
	assert.True(t, h.m.readOnly())
}

// The editor is an operation like a write: the keys held behind it wait
// for what it returns. Before V1 a held burst replayed the editor's key
// and went on, so a switch typed after it ran before the editor did, and
// the text the editor returned (editorMsg, which carries no epoch) was
// written to the new project (docs/specs/SessionSwitch.tla,
// NoOldResultApplied).
func TestProjects_EditorHeldBeforeASwitch(t *testing.T) {
	w := newPJWorld(t)
	h := w.harness("shop", 120, 36)
	h.press("g", "p") // the list loads, so the switch below need not wait for it
	h.press("g", "d")
	h.press("1", "n")
	h.typ("Shipping")
	h.press("enter")
	h.hold()
	h.press("enter") // a write in flight: the burst below is held behind it
	h.text = "Edited in the old project"
	h.press("E", "g", "p", "1", "<", "j", "o")
	h.release()
	assert.Equal(t, w.dir("rooms"), h.m.o.Dir, "then the session switched")
	grep := func(dir string) bool {
		found := false
		_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				if b, _ := os.ReadFile(p); strings.Contains(string(b), h.text) {
					found = true
				}
			}
			return nil
		})
		return found
	}
	assert.False(t, grep(w.dir("rooms")), "the old project's edit never reaches the new one")
	assert.True(t, grep(w.dir("shop")), "it lands in the project it was made in: %v", h.logLines())
}

// A read the old session started just before a switch (a poll, a snapshot
// load or a detail: none holds a context the switch cancels) never runs on
// its files once they are closed (docs/specs/SessionSwitch.tla,
// NoReadAfterClose); its result would be dropped by epoch anyway.
func TestProjects_NoReadAfterTheOldSessionCloses(t *testing.T) {
	w := newPJWorld(t)
	h := w.harness("shop", 120, 36)
	h.press("g", "p")
	oldEx := h.m.exec
	poll := h.m.pollCmd() // made in shop, run after the switch
	h.press("1", "<", "j", "o")
	require.Equal(t, w.dir("rooms"), h.m.o.Dir)
	require.NotSame(t, oldEx, h.m.exec, "a session has its own executor")
	ran := false
	oldEx.read(func() { ran = true })
	assert.False(t, ran, "no read of shop runs once its files are closed")
	msg, ok := poll().(stampMsg)
	require.True(t, ok)
	assert.Empty(t, msg.stamp, "the poll did not fingerprint closed files")
	assert.True(t, h.m.stale(msg), "and its result is dropped")
}

// Switching projects cancels the check and the import list in flight (their
// contexts are under rctx), not only their replies (by epoch).
func TestProjects_SwitchCancelsTheCheckAndTheImportList(t *testing.T) {
	w := newPJWorld(t)
	h := w.harness("shop", 120, 36)
	h.press("g", "p") // the list loads first: keys wait for it (pjWaits)
	h.hold()
	h.run(h.m.runCheck())
	h.run(h.m.loadImports())
	check, imports := h.m.gw.chk.ctx, h.m.imp.ctx
	require.NoError(t, check.Err())
	require.NoError(t, imports.Err())
	h.press("1", "<", "j", "o")
	assert.Equal(t, w.dir("rooms"), h.m.o.Dir, "the session switched")
	assert.Error(t, check.Err(), "the switch cancelled the check")
	assert.Error(t, imports.Err(), "the switch cancelled the import list")
	h.release()
	assert.Nil(t, h.m.gw.chk.out)
	assert.Empty(t, h.m.gw.chk.err, "the old session's check never shows in the new one")
}
