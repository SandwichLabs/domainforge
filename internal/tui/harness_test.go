//go:build !js

package tui

import (
	"context"
	"flag"
	"io/fs"
	"log/slog"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/store"
)

var update = flag.Bool("update", false, "rewrite golden files")

// knownTerms is a schema seam that knows every term, so the example's
// mappings check out and validate reports nothing.
type knownTerms struct{}

func (knownTerms) Search(context.Context, core.SearchQuery) (core.SearchResult, error) {
	return core.SearchResult{}, nil
}
func (knownTerms) Show(_ context.Context, id string) (core.SchemaTerm, error) {
	return core.SchemaTerm{}, core.TermNotFound(id)
}
func (knownTerms) Tree(_ context.Context, q core.TreeQuery) (core.SchemaTreeOut, error) {
	return core.SchemaTreeOut{}, core.TermNotFound(q.ID)
}
func (knownTerms) Lookup(_ context.Context, ids []string) (core.TermSet, error) {
	out := core.TermSet{Version: "30.1", Found: map[string]bool{}}
	for _, id := range ids {
		out.Found[id] = true
	}
	return out, nil
}

// harness drives a Model through key presses, running every command it
// returns synchronously (timers excepted: Tick returns nil).
type harness struct {
	// holding queues commands instead of running them, so a test can
	// press keys while an operation is "in flight", then release it.
	holding bool
	held    []tea.Cmd
	t       *testing.T
	m       *Model
	dir     string
	quit    bool
	edited  []string // files EditFile was asked to open, path:line
	text    string   // what the fake EditText "types"
	opened  []string // URLs the opener was asked to open
}

type opt func(*Options)

// withShownDir sets the directory the TUI shows (Options.Dir only names
// it: files go through Deps.Files), so frames do not carry a temporary
// path.
func withShownDir(dir string) opt { return func(o *Options) { o.Dir = dir } }

func withTheme(theme, glyphs string) opt {
	return func(o *Options) { o.Theme, o.Glyphs = theme, glyphs }
}

func newHarness(t *testing.T, project string, w, h int, opts ...opt) *harness {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := t.TempDir()
	if project != "" {
		copyDir(t, filepath.Join("..", "..", "examples", project), dir)
	}
	hs := &harness{t: t, dir: dir}
	files := sync.OnceValues(func() (core.Files, error) { return store.Open(dir) })
	o := Options{
		Deps: core.Deps{
			Files: files, Schema: knownTerms{}, Log: slog.New(slog.DiscardHandler),
			IDs: model.NewULIDs(func() time.Time { return time.UnixMilli(1_790_000_000_000) }, rand.NewChaCha8([32]byte{7})),
		},
		Theme: ThemeDark, Glyphs: GlyphsUnicode, Mouse: true, Dir: dir,
		Git:    func(context.Context) (GitInfo, bool) { return GitInfo{Branch: "main", Dirty: true}, true },
		Tick:   func(time.Duration, tea.Msg) tea.Cmd { return nil },
		Getenv: func(string) string { return "" },
		EditFile: func(path string, line int) *exec.Cmd {
			rel, _ := filepath.Rel(dir, path)
			hs.edited = append(hs.edited, filepath.ToSlash(rel)+":"+strconv.Itoa(line))
			return exec.Command("true")
		},
		EditText: func(string) (*exec.Cmd, func() (string, error), error) {
			return exec.Command("true"), func() (string, error) { return hs.text, nil }, nil
		},
		Exec: func(_ *exec.Cmd, done func(error) tea.Msg) tea.Cmd {
			return func() tea.Msg { return done(nil) }
		},
		Open: func(url string) error { hs.opened = append(hs.opened, url); return nil },
		Now:  func() time.Time { return time.UnixMilli(1_790_000_000_000) },
		Cwd:  "/work", // never made: a test that creates a project sets its own
	}
	for _, f := range opts {
		f(&o)
	}
	hs.m = New(o)
	hs.send(tea.WindowSizeMsg{Width: w, Height: h})
	hs.run(hs.m.Init())
	return hs
}

// send delivers one message and runs what it returns.
func (h *harness) send(msg tea.Msg) {
	_, cmd := h.m.Update(msg)
	h.run(cmd)
}

// hold starts queueing commands; release runs them (and what follows).
func (h *harness) hold() { h.holding = true }

func (h *harness) release() {
	h.holding = false
	held := h.held
	h.held = nil
	for _, c := range held {
		h.run(c)
	}
}

// run executes cmd and every command that follows from it.
func (h *harness) run(cmd tea.Cmd) {
	if h.holding {
		if cmd != nil {
			h.held = append(h.held, cmd)
		}
		return
	}
	queue := []tea.Cmd{cmd}
	for i := 0; len(queue) > 0; i++ {
		require.Less(h.t, i, 2000, "commands never settle")
		c := queue[0]
		queue = queue[1:]
		if c == nil {
			continue
		}
		msg := c()
		switch msg := msg.(type) {
		case nil:
		case tea.BatchMsg:
			queue = append(queue, msg...)
		case tea.QuitMsg:
			h.quit = true
		default:
			_, next := h.m.Update(msg)
			queue = append(queue, next)
		}
	}
}

// press sends keys: names (enter, esc, tab, shift+tab, space, up, down,
// left, right, backspace, ctrl+x) or single characters.
func (h *harness) press(keys ...string) {
	for _, k := range keys {
		h.send(keyMsg(k))
	}
}

// typ types text, one key per rune.
func (h *harness) typ(s string) {
	for _, r := range s {
		h.send(keyMsg(string(r)))
	}
}

func keyMsg(k string) tea.KeyPressMsg {
	switch k {
	case "enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter}
	case "esc":
		return tea.KeyPressMsg{Code: tea.KeyEscape}
	case "tab":
		return tea.KeyPressMsg{Code: tea.KeyTab}
	case "shift+tab":
		return tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift}
	case "space":
		return tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}
	case "up":
		return tea.KeyPressMsg{Code: tea.KeyUp}
	case "down":
		return tea.KeyPressMsg{Code: tea.KeyDown}
	case "left":
		return tea.KeyPressMsg{Code: tea.KeyLeft}
	case "right":
		return tea.KeyPressMsg{Code: tea.KeyRight}
	case "backspace":
		return tea.KeyPressMsg{Code: tea.KeyBackspace}
	case "home":
		return tea.KeyPressMsg{Code: tea.KeyHome}
	case "end":
		return tea.KeyPressMsg{Code: tea.KeyEnd}
	case "pgup":
		return tea.KeyPressMsg{Code: tea.KeyPgUp}
	case "pgdown":
		return tea.KeyPressMsg{Code: tea.KeyPgDown}
	}
	if c, ok := strings.CutPrefix(k, "ctrl+"); ok {
		return tea.KeyPressMsg{Code: []rune(c)[0], Mod: tea.ModCtrl}
	}
	r := []rune(k)
	if len(r) != 1 {
		panic("unknown key " + k)
	}
	return tea.KeyPressMsg{Code: r[0], Text: k}
}

// frame is the rendered frame without ANSI, checked to be exactly w×h.
func (h *harness) frame() string {
	h.t.Helper()
	raw := h.m.Render()
	plain := ansi.Strip(raw)
	lines := strings.Split(plain, "\n")
	require.Len(h.t, lines, h.m.h, "the frame has one line per row")
	for i, l := range lines {
		require.Equal(h.t, h.m.w, ansi.StringWidth(l), "line %d is not %d cells wide: %q", i, h.m.w, l)
	}
	return plain
}

// selectObject moves the cursor to an object, focusing [1] then [2].
func (h *harness) selectObject(ctx, obj string) {
	h.t.Helper()
	h.press("1", "<")
	for range 20 {
		if c := h.m.selContext(); c != nil && c.Name == ctx {
			break
		}
		h.press("j")
	}
	h.press("2", "<")
	for range 40 {
		if _, o := h.m.selObject(); o != nil && o.Name == obj {
			return
		}
		h.press("j")
	}
	h.t.Fatalf("object %s.%s not found", ctx, obj)
}

func (h *harness) read(rel string) string {
	h.t.Helper()
	b, err := os.ReadFile(filepath.Join(h.dir, filepath.FromSlash(rel)))
	require.NoError(h.t, err)
	return string(b)
}

func (h *harness) exists(rel string) bool {
	_, err := os.Stat(filepath.Join(h.dir, filepath.FromSlash(rel)))
	return err == nil
}

func (h *harness) lastLog() string {
	if len(h.m.log) == 0 {
		return ""
	}
	return h.m.log[len(h.m.log)-1].line
}

func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", "golden", name)
	if *update {
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(got), 0o644))
		return
	}
	want, err := os.ReadFile(path)
	require.NoError(t, err, "run go test ./internal/tui -update to write %s", path)
	assert.Equal(t, string(want), got, "%s differs: run go test ./internal/tui -update", name)
}

func copyDir(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if err := os.WriteFile(target, b, 0o644); err != nil {
			return err
		}
		if filepath.ToSlash(rel) == "gen/.manifest" {
			// Projects shows when the project was last generated.
			at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
			return os.Chtimes(target, at, at)
		}
		return nil
	})
	require.NoError(t, err)
}
