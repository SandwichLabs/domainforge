//go:build smoke && !js

package tui

// The TUI's exit test (task tui:smoke): the real binary, in a
// pseudo-terminal, driven keyboard-only through the brief's core journey,
// with the screen read through a terminal emulator (charmbracelet/x/vt).
// Every wait is a bounded poll on what the screen shows; nothing sleeps a
// fixed time.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/charmbracelet/x/vt"
	"github.com/creack/pty"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/embedding/embeddingtest"
	"github.com/SandwichLabs/domainforge/internal/goldentest"
	"github.com/SandwichLabs/domainforge/internal/schemadb/schemadbtest"
)

// smokeWait bounds every wait on the screen.
const smokeWait = 10 * time.Second

// smokeEnv is an isolated environment for the binary: its own home,
// config and data directories (the fixture database installed there), no
// DOMAINFORGE_* variables (so no embeddings server: keyword mode), a UTF-8
// locale and a 256-color terminal.
type smokeEnv struct {
	bin  string
	home string
	env  []string
	// root is the shared scratch parent of home and every run directory:
	// it holds an empty .git, which the project search stops at (git
	// ignores it), so a leftover /tmp/domainforge.yaml never reaches a run
	// (docs/project-format.md, Finding the project).
	root string
	runs int
}

// runDir is a new run directory below the scratch parent, in a directory
// of its own (the journey puts a store beside it).
func (e *smokeEnv) runDir(t *testing.T) string {
	t.Helper()
	e.runs++
	dir := filepath.Join(e.root, fmt.Sprintf("run%d", e.runs), "work")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	return dir
}

var buildBinary = sync.OnceValues(func() (string, error) {
	dir, err := os.MkdirTemp("", "domainforge-smoke-bin-*")
	if err != nil {
		return "", err
	}
	tempDirs = append(tempDirs, dir)
	bin := filepath.Join(dir, "domainforge")
	cmd := exec.Command("go", "build", "-o", bin, "./cmd/domainforge") //nolint:gosec // the test's own build
	cmd.Dir = filepath.Join("..", "..")
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", errors.New("go build: " + err.Error() + "\n" + string(out))
	}
	return bin, nil
})

func newSmokeEnv(t *testing.T) *smokeEnv {
	t.Helper()
	bin, err := buildBinary()
	require.NoError(t, err)
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, ".git"), 0o755))
	home := filepath.Join(root, "home")
	require.NoError(t, os.MkdirAll(home, 0o755))
	data := filepath.Join(home, "data")
	dbDir := filepath.Join(data, "domainforge", "db", "v1")
	require.NoError(t, os.MkdirAll(dbDir, 0o755))
	buildSmokeDB(t, filepath.Join(dbDir, "schemaorg-30.1.db"))
	env := []string{
		"HOME=" + home,
		"XDG_CONFIG_HOME=" + filepath.Join(home, "config"),
		"XDG_DATA_HOME=" + data,
		"XDG_CACHE_HOME=" + filepath.Join(home, "cache"),
		"PATH=" + os.Getenv("PATH"),
		"TERM=xterm-256color",
		"COLORTERM=truecolor",
		"LANG=" + smokeLocale(),
		"LC_ALL=" + smokeLocale(),
		"EDITOR=true",
		"VISUAL=true",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=" + filepath.Join(home, "gitconfig"),
	}
	return &smokeEnv{bin: bin, home: home, env: env, root: root}
}

// smokeLocale is a UTF-8 locale the platform has: macOS has no C.UTF-8.
func smokeLocale() string {
	if runtime.GOOS == "darwin" {
		return "en_US.UTF-8"
	}
	return "C.UTF-8"
}

// buildSmokeDB builds the checkout subset of schema.org 30.1 with the fake
// embedder at 1024 dimensions.
func buildSmokeDB(t *testing.T, path string) {
	t.Helper()
	require.NoError(t, schemadbtest.BuildCheckout(path, embeddingtest.Fake{Dims: 1024}))
}

// run runs the binary with args in dir and returns its stdout.
func (e *smokeEnv) run(t *testing.T, dir string, args ...string) (string, int) {
	t.Helper()
	cmd := exec.Command(e.bin, args...) //nolint:gosec // the test's own binary
	cmd.Dir, cmd.Env = dir, e.env
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	code := 0
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		code = ee.ExitCode()
	} else {
		require.NoError(t, err, errb.String())
	}
	return out.String(), code
}

// screen is the binary in a pseudo-terminal, its output parsed by a
// terminal emulator.
type screen struct {
	t    *testing.T
	ptmx *os.File
	cmd  *exec.Cmd
	mu   sync.Mutex
	emu  *vt.Emulator
	done chan error
	w, h int
}

func (e *smokeEnv) start(t *testing.T, dir string, w, h int, args ...string) *screen {
	t.Helper()
	cmd := exec.Command(e.bin, args...) //nolint:gosec // the test's own binary
	cmd.Dir, cmd.Env = dir, e.env
	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: uint16(w), Rows: uint16(h)}) //nolint:gosec // small sizes
	require.NoError(t, err)
	s := &screen{t: t, ptmx: ptmx, cmd: cmd, emu: vt.NewEmulator(w, h), done: make(chan error, 1), w: w, h: h}
	// The program's output feeds the emulator.
	go func() {
		buf := make([]byte, 32*1024)
		for {
			n, err := ptmx.Read(buf)
			if n > 0 {
				s.mu.Lock()
				_, _ = s.emu.Write(buf[:n])
				s.mu.Unlock()
			}
			if err != nil {
				return
			}
		}
	}()
	// The emulator's replies to the program's queries (background color,
	// modes) go back to it; the pipe must be drained or a reply blocks.
	go func() { _, _ = io.Copy(ptmx, s.emu) }()
	go func() { s.done <- cmd.Wait() }()
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			<-s.done
		}
		_ = ptmx.Close()
		_ = s.emu.Close()
	})
	return s
}

// text is the visible screen, one line per row, trailing spaces cut.
func (s *screen) text() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	lines := make([]string, 0, s.h)
	for y := range s.h {
		var b strings.Builder
		for x := 0; x < s.w; x++ {
			c := s.emu.CellAt(x, y)
			if c == nil {
				b.WriteByte(' ')
				continue
			}
			if c.Width == 0 {
				continue // the tail of a wide character
			}
			if c.Content == "" {
				b.WriteByte(' ')
			} else {
				b.WriteString(c.Content)
			}
		}
		lines = append(lines, strings.TrimRight(b.String(), " "))
	}
	return strings.Join(lines, "\n")
}

// waitFor polls the screen until cond holds, for at most smokeWait.
func (s *screen) waitFor(what string, cond func(scr string) bool) string {
	s.t.Helper()
	deadline := time.Now().Add(smokeWait)
	for {
		scr := s.text()
		if cond(scr) {
			return scr
		}
		select {
		case err := <-s.done:
			s.done <- err
			s.t.Fatalf("the TUI exited (%v) while waiting for %s; last screen:\n%s", err, what, scr)
		default:
		}
		if time.Now().After(deadline) {
			s.t.Fatalf("timed out waiting for %s; screen:\n%s", what, scr)
		}
		time.Sleep(20 * time.Millisecond) // poll interval, not a wait for an outcome
	}
}

// waitText waits until every one of subs is on the screen.
func (s *screen) waitText(subs ...string) string {
	s.t.Helper()
	return s.waitFor(strings.Join(subs, " + "), func(scr string) bool {
		for _, sub := range subs {
			if !strings.Contains(scr, sub) {
				return false
			}
		}
		return true
	})
}

// waitGone waits until sub is no longer on the screen.
func (s *screen) waitGone(sub string) string {
	s.t.Helper()
	return s.waitFor("no "+sub, func(scr string) bool { return !strings.Contains(scr, sub) })
}

// keySeqs are the byte sequences of named keys (xterm, normal cursor mode).
var keySeqs = map[string]string{
	"enter": "\r", "tab": "\t", "shift+tab": "\x1b[Z", "esc": "\x1b", "space": " ",
	"up": "\x1b[A", "down": "\x1b[B", "right": "\x1b[C", "left": "\x1b[D",
	"backspace": "\x7f", "ctrl+u": "\x15", "ctrl+r": "\x12",
}

// press sends keys without waiting between them: a burst, as fast typing
// or a paste of keys would arrive.
func (s *screen) press(keys ...string) {
	s.t.Helper()
	var b strings.Builder
	for _, k := range keys {
		if seq, ok := keySeqs[k]; ok {
			b.WriteString(seq)
		} else {
			b.WriteString(k)
		}
	}
	_, err := s.ptmx.WriteString(b.String())
	require.NoError(s.t, err)
}

// typ types text (no named keys).
func (s *screen) typ(text string) {
	s.t.Helper()
	_, err := s.ptmx.WriteString(text)
	require.NoError(s.t, err)
}

// altScreen reports whether the terminal shows the alternate screen.
func (s *screen) altScreen() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.emu.IsAltScreen()
}

// exit waits for the program to end and returns its exit code.
func (s *screen) exit() int {
	s.t.Helper()
	select {
	case err := <-s.done:
		s.done <- err
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return ee.ExitCode()
		}
		require.NoError(s.t, err)
		return 0
	case <-time.After(smokeWait):
		s.t.Fatalf("the TUI did not exit; screen:\n%s", s.text())
		return -1
	}
}

// TestSmoke_Journey is the brief's core journey, keyboard only, at the
// full and the narrow layout: create a project, a context and an
// aggregate with fields; find and map its schema.org type and accept a
// field suggestion; give it a lifecycle and a rule with a passing test;
// open the lifecycle in Flows, add a transition and simulate it, open the
// state in Domain and come back, give the transition an effect; add a
// rule in Rules, scaffold its cases, run every rule's tests, explain a failing case and undo it;
// dry run and write the generated files, change a generator setting in
// Generate's Settings tab and write again; trace a generated line back to
// its element; quit. Two steps send their keys in one burst, as fast
// typing does, while writes are in flight.
func TestSmoke_Journey(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no pseudo-terminals")
	}
	e := newSmokeEnv(t)
	preflight(t, e)
	for _, sz := range [][2]int{{120, 36}, {80, 24}} {
		t.Run(fmt.Sprintf("%dx%d", sz[0], sz[1]), func(t *testing.T) {
			dir := e.runDir(t)
			s := e.start(t, dir, sz[0], sz[1])
			journey(t, s, dir)
			require.Equal(t, 0, s.exit(), "q quits cleanly")
			require.False(t, s.altScreen(), "the terminal is restored: the alternate screen is left")
			checkJourneyFiles(t, e, dir)
			checkJourneyModel(t, e, dir)
			checkStore(t, e, filepath.Join(filepath.Dir(dir), "store"))
		})
	}
}

// journeyGolden is the model the journey builds, as export returns it less
// every meta (URIs and their ULIDs, which differ per run). Both sizes
// must build exactly this model, so a write that stores a wrong value
// (a flag inverted, a type or a state swapped) fails here even when the
// screen looks right. Rewrite it with -update, deliberately.
const journeyGolden = "testdata/smoke/journey.json"

var journeyWritten bool

func checkJourneyModel(t *testing.T, e *smokeEnv, dir string) {
	t.Helper()
	out, code := e.run(t, dir, "export", "--json")
	require.Equal(t, 0, code, out)
	var env struct {
		OK   bool `json:"ok"`
		Data any  `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &env), out)
	require.True(t, env.OK, out)
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false) // expressions stay readable: > not \u003e
	enc.SetIndent("", "  ")
	require.NoError(t, enc.Encode(dropMeta(env.Data)))
	got := buf.Bytes()
	require.NotContains(t, string(got), "df://", "every URI is stripped")
	if goldentest.Update() && !journeyWritten {
		require.NoError(t, os.MkdirAll(filepath.Dir(journeyGolden), 0o755))
		require.NoError(t, os.WriteFile(journeyGolden, got, 0o644)) //nolint:gosec // a golden file
		journeyWritten = true
		return
	}
	want, err := os.ReadFile(journeyGolden)
	require.NoError(t, err, "no golden model: run task tui:smoke -- -update")
	require.Equal(t, string(want), string(got), "the model the journey wrote differs from %s", journeyGolden)
}

// dropMeta removes every meta key (an element's URI) from a decoded JSON
// value, at any depth.
func dropMeta(v any) any {
	switch x := v.(type) {
	case map[string]any:
		delete(x, "meta")
		for k, c := range x {
			x[k] = dropMeta(c)
		}
	case []any:
		for i, c := range x {
			x[i] = dropMeta(c)
		}
	}
	return v
}

func journey(t *testing.T, s *screen, dir string) {
	// An empty directory opens on Projects. First a project from the
	// commerce template, beside it (../store, relative to where DomainForge
	// started), which opens at once.
	s.waitText("Recent projec", "Templates")
	require.True(t, s.altScreen(), "the TUI draws on the alternate screen")
	s.press("2", "<", "j", "j", "enter")
	s.waitText("New project", "commerce")
	s.typ("Store")
	s.press("tab", "ctrl+u")
	s.typ("../store")
	s.press("enter", "enter", "enter")
	s.waitText("DomainForge · Store", "Ordering", "Payments")

	// Projects lists it with its badge; n with the start directory creates
	// the journey's project there and opens it (the session switches).
	s.press("g", "p")
	s.waitText("Recent projec", "Store", "just now")
	s.press("1", "n")
	s.waitText("New project")
	s.typ("Shop")
	s.press("tab", "ctrl+u")
	s.typ(dir)
	s.press("enter", "enter", "enter")
	s.waitText("DomainForge · Shop", "[1] Contexts")

	// A context, then an aggregate in it.
	s.press("n")
	s.waitText("New context")
	s.typ("Ordering")
	s.press("enter", "enter")
	s.waitText("Ordering  bounded context", "[2] Objects")
	s.press("2", "n")
	s.waitText("New object in Ordering")
	s.typ("Order")
	s.press("enter", "enter", "enter", "enter")
	s.waitText("Order", "Aggregate root")

	// Its fields, in the Fields table: one, then two in a burst.
	s.press("enter")
	s.waitText("+ add field (n)")
	s.press("n")
	s.typ("orderNumber")
	s.press("tab")
	s.typ("string")
	s.press("tab", "space", "enter")
	s.waitFor("orderNumber added", func(scr string) bool {
		return strings.Contains(scr, "orderNumber") && strings.Contains(scr, "+ add field (n)")
	})
	s.press("n", "orderDate", "tab", "datetime", "enter", "n", "status", "tab", "string", "enter") // burst
	s.waitFor("the burst's two fields", func(scr string) bool {
		return strings.Contains(scr, "orderDate") && strings.Contains(scr, "status ") && strings.Contains(scr, "+ add field (n)")
	})

	// s: Schema, searching for the object's type, keyword only.
	s.press("s")
	s.waitText("semantic off", "[1] Search")
	s.press("/", "ctrl+u")
	s.typ("type: order")
	s.press("enter")
	s.waitText("▸ Order ")
	// m maps it, then scores the fields: space accepts the first's.
	s.press("m")
	s.waitText("Fields → properties", "0 of 3 fields mapped", "orderNumber · ")
	s.press("space")
	s.waitText("1 of 3 fields mapped", "[✓] orderNu")
	s.press("esc")
	s.waitText("[1] Contexts", "⇄ schema:Order")

	// Sources: the object's tab (prev tab from Fields: Overview, Source,
	// Sources), a source added with its ref, one write.
	s.press("enter")
	s.waitText("+ add field (n)")
	s.press("[", "[", "[")
	s.waitText("No sources yet")
	s.press("n")
	s.waitText("New source")
	s.press("tab")
	s.typ("RFC 9457")
	s.press("enter", "enter", "enter", "enter", "enter", "enter")
	s.waitText("object Ordering.Order  1 source", "RFC 9457")

	// The lifecycle: f, n on each add row; the second state and the
	// transition in one burst.
	s.press("f")
	s.waitText("+ add a lifecycle (n)")
	s.press("n")
	s.waitText("Lifecycle on field")
	s.press("enter")
	s.waitText("+ add a state (n)")
	s.press("n")
	s.typ("Placed")
	s.press("enter")
	s.waitText("Placed  initial")
	// From defaults to the initial state, To is chosen by typing, and the
	// new event takes the picker's "+ create new event" row (down).
	s.press("n", "Paid", "tab", "tab", "space", "enter", ">", "n", "tab", "Paid", "tab", "OrderPaid", "down", "enter") // burst
	s.waitText("Paid  terminal", "Placed → Paid  on OrderPaid", "+ add a transition (n)")

	// A rule, a test case, and its test run.
	s.press("]")
	s.waitText("+ add a rule (n)")
	s.press("n")
	s.waitText("New rule of Ordering.Order")
	s.typ("size(orderNumber) > 0")
	s.press("enter")
	s.typ("An order has a number")
	s.press("enter", "enter")
	s.waitText("R-001", "0 cases")
	s.press("c")
	s.waitText("New test case of R-001")
	s.press("ctrl+u")
	s.typ(`{"orderNumber": "A-1"}`)
	s.press("enter", "enter", "enter")
	s.waitText("R-001", "1 case")
	s.press("t")
	s.waitText("1/1 pass")
	// u undoes the case, byte for byte; ctrl+r puts it back.
	s.press("u")
	s.waitText("R-001", "0 cases")
	s.press("ctrl+r")
	s.waitText("R-001", "1 case")

	// Flows: f opens the lifecycle there; a adds a transition from the
	// focused state (a new event, through the picker's create row) in one
	// burst; x simulates from it, enter fires the first event allowed.
	s.press("f")
	s.waitText("[1] Machines", "Diagram")
	s.press("2", "a", "Paid", "tab", "OrderSettled", "down", "enter") // burst
	s.waitFor("the second transition, focused", lineWith("[3] Transitions", "2/2"))
	s.press("x")
	s.waitText("Next event in Placed")
	s.press("enter")
	s.waitText("now Paid", "OrderPaid  Placed → Paid")
	// esc leaves the main pane for [2]; o opens the state in Domain's
	// Lifecycle tab, and esc there comes back to Flows.
	s.press("esc") // alone
	s.waitText("esc back to Domain")
	s.press("o")
	s.waitText("[1] Contexts", "+ add a state")
	s.press("esc") // alone
	s.waitText("[1] Machines", "[2] States")
	// e on the new transition ([3], where the add left its cursor) opens
	// its effects: the add row's picker, then the expression, checked as
	// it is typed; enter on the filled row saves (one write).
	s.press("3", "e")
	s.waitText("Effects of", "+ set")
	s.typ("orderDate")
	s.press("tab")
	s.typ("orderDate")
	s.waitText("type-checks")
	s.press("enter")
	s.waitGone("Effects of")
	s.waitText("orderDate = orderDate")

	// Rules: n adds a rule (its object picked, the expression checked as
	// it is typed); S scaffolds a valid and an invalid sample and a
	// accepts them (one burst: a waits for the proposal): the invalid one,
	// which this rule does not catch, is offered unticked, so one case is
	// added; T runs every rule's tests; x in the Tests tab explains the
	// case (rule report --trace): its why under it.
	s.press("g", "r")
	s.waitText("[1] Rule sets", "[3] Problems")
	s.press("n")
	s.waitText("New rule", "Ordering.Order")
	s.press("enter")
	s.typ("size(status) > 0")
	s.waitText("type-checks")
	s.press("enter")
	s.typ("An order has a status")
	s.press("enter", "enter")
	s.waitFor("the new rule, selected", lineWith("R-002", "rule of Ordering.Order"))
	s.waitFor("its editor", lineWith("Cases", "0 cases"))
	s.press("S", "a", "enter", "enter", "enter", "enter") // burst
	s.waitFor("the scaffolded case", lineWith("1 case", "t runs"))
	s.press("T")
	s.waitText("2 cases passed")
	// A failing case (it expects pass), explained, then undone, so the
	// journey's files are as before.
	s.press("enter", "n")
	s.waitText("New test case of R-002")
	s.press("ctrl+u")
	s.typ(`{"status": ""}`)
	s.press("enter", "enter")
	s.typ("empty status")
	s.press("enter")
	s.waitFor("the new case", lineWith("2 cases", "t runs"))
	s.press("x")
	s.waitFor("the case's trace", lineWith("why: size(status) > 0 is false"))
	s.waitText("got fail, expects pass")
	s.press("u")
	s.waitFor("the case undone", lineWith("1 case", "t runs"))

	// Generate: the dry run on entering, then w writes.
	s.press("g", "o")
	s.waitText("[1] Targets", "+ gen/openapi.yaml", "dry run", "never")
	s.press("w")
	// Every enabled target written: only tla and docs, off, are still never.
	s.waitFor("the enabled targets written", func(scr string) bool { return !lineWith("[x]", "never")(scr) })
	s.waitText("up to date", "= gen/openapi.yaml")

	// Settings: openapi's pagination set to offset in place (a picker,
	// one burst), which makes the dry run stale; w writes again.
	s.press("enter", "[", "[") // Diff, back past Check to Settings
	s.waitFor("the Settings tab", lineWith("pagination", "cursor", "default"))
	s.press("j", "j", "j", "j", "j", "j", "j", "e", "down", "enter") // burst
	s.waitFor("the setting, from the file", lineWith("pagination", "offset", "file"))
	// x unsets it (gen unset), u undoes that: offset again, from the file
	// (checkJourneyFiles reads domainforge.yaml).
	s.press("x")
	s.waitFor("unset: the default again", lineWith("pagination", "cursor", "default"))
	s.press("u")
	s.waitFor("the unset undone", lineWith("pagination", "offset", "file"))
	s.waitFor("openapi stale", lineWith("OpenAPI", "stale"))
	s.press("w")
	s.waitFor("openapi written", lineWith("OpenAPI", "up to date"))

	// Check: C runs gen check --report on the Check tab; checkout's tla
	// target is off, so it says so (a read: nothing is written).
	s.press("C")
	s.waitText("TLA+ check", "not enabled")

	// Trace: the object's spec lines (Domain › Trace), one opened in
	// Generate's Preview, t traces it, enter goes back to its element.
	s.press("g", "d")
	s.waitText("[1] Contexts")
	s.press("esc") // alone: esc then a key at once reads as alt+key
	s.waitText("n new")
	s.press("t")
	s.waitText("Spec lines")
	s.press("j", "enter")
	// Preview opens at the line; its trace strip names the object's element.
	s.waitFor("the trace strip on one of Order's lines", lineWith("trace ", "Ordering.Order"))
	s.press("t")
	s.waitText("comes from (enter goes to it in Domain)")
	s.waitFor("Order's element in the trace", lineWith("▸", "objects/order.yaml")) // labels are cut at 80 columns
	s.press("enter")
	s.waitText("[1] Contexts", "Order  ◆ Aggregate root") // Domain, on the traced element

	s.press("q")
}

// lineWith is a screen condition: some line holds every one of subs.
func lineWith(subs ...string) func(string) bool {
	return func(scr string) bool {
		for _, l := range strings.Split(scr, "\n") {
			all := true
			for _, sub := range subs {
				all = all && strings.Contains(l, sub)
			}
			if all {
				return true
			}
		}
		return false
	}
}

// checkJourneyFiles checks what the journey wrote: a valid project with
// the mapping, lifecycle and rule, and the generated files with their
// manifest.
func checkJourneyFiles(t *testing.T, e *smokeEnv, dir string) {
	out, code := e.run(t, dir, "validate", "--json")
	require.Equal(t, 0, code, out)
	var v struct {
		OK bool `json:"ok"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &v), out)
	require.True(t, v.OK, out)
	order, err := os.ReadFile(filepath.Join(dir, "contexts", "ordering", "objects", "order.yaml"))
	require.NoError(t, err)
	for _, want := range []string{
		"schema: schema:Order\n", "schema: schema:orderNumber", "name: orderDate", "name: status",
		"machines:", "name: Placed", "event: OrderPaid", "event: OrderSettled", "id: R-001", "expression: size(orderNumber) > 0",
		"id: R-002", "expression: size(status) > 0", "name: valid sample",
	} {
		require.Contains(t, string(order), want)
	}
	for _, f := range []string{"gen/openapi.yaml", "gen/.manifest", "contexts/ordering/objects/order-paid.yaml", "contexts/ordering/objects/order-settled.yaml"} {
		_, err := os.Stat(filepath.Join(dir, filepath.FromSlash(f)))
		require.NoError(t, err, f)
	}
	pf, err := os.ReadFile(filepath.Join(dir, "domainforge.yaml"))
	require.NoError(t, err)
	require.Contains(t, string(pf), "gen:\n  openapi:\n    settings:\n      pagination: offset\n", "the setting the journey made")
	openapi, err := os.ReadFile(filepath.Join(dir, "gen", "openapi.yaml"))
	require.NoError(t, err)
	require.Contains(t, string(openapi), "name: offset", "generated with it")
	out, code = e.run(t, dir, "gen", "all", "--dry-run", "--json")
	require.Equal(t, 0, code, out)
	require.Contains(t, out, `"unchanged"`)
	require.NotContains(t, out, `"status": "new"`)
	require.NotContains(t, out, `"status": "changed"`)
}

// checkStore checks the project the journey made from the commerce
// template: it validates, holds the checkout model, and both projects are
// in the list of projects.
func checkStore(t *testing.T, e *smokeEnv, dir string) {
	t.Helper()
	out, code := e.run(t, dir, "validate", "--json")
	require.Equal(t, 0, code, out)
	out, code = e.run(t, dir, "object", "list", "--json")
	require.Equal(t, 0, code, out)
	require.Contains(t, out, `"PaymentReceived"`)
	out, code = e.run(t, dir, "project", "list")
	require.Equal(t, 0, code, out)
	require.Contains(t, out, "Store")
	require.Contains(t, out, "Shop")
}

func preflight(t *testing.T, e *smokeEnv) {
	t.Helper()
	out, code := e.run(t, e.runDir(t), "db", "status", "--json")
	require.Equal(t, 0, code, out)
	var env struct {
		Data struct {
			Active string `json:"active"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &env), out)
	require.Equal(t, "30.1", env.Data.Active, "the fixture database is installed: %s", out)
}

// The too-small screen in a real terminal, and q quitting from it.
func TestSmoke_TooSmall(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no pseudo-terminals")
	}
	e := newSmokeEnv(t)
	s := e.start(t, e.runDir(t), 39, 10)
	s.waitText("Enlarge the terminal")
	s.press("n")
	s.press("q")
	require.Equal(t, 0, s.exit())
}
