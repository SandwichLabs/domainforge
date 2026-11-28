//go:build browser

package playground

// The playground's exit test (task web:smoke): a real headless Chrome drives
// domainforge serve, built from this tree, with the checkout-30.1 fixture
// database in an isolated XDG directory. Node has no OPFS or Web Locks, so
// this cannot run there (task wasm:smoke covers the bridge under Node).
//
// The journey: create a project through the picker, build the checkout
// example through the command bar (apply -f - with the model as the bridge's
// stdin, then edits), reload and find it in OPFS, open a second tab whose
// writes the lock refuses, compare schema search with the CLI's on the same
// database, then read the project files back through the bridge and
// validate them with the native binary. Every wait is a bounded poll.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/cliform"
	"github.com/SandwichLabs/domainforge/internal/embedding/embeddingtest"
	"github.com/SandwichLabs/domainforge/internal/schemadb/schemadbtest"
)

const (
	wait = 10 * time.Second // every poll on the page
	// loadWait bounds the wasm load only (about 0.5 s locally; a CI
	// runner compiling a 46 MB module cold can take far longer).
	loadWait = 60 * time.Second
	// secret is in the embeddings URL the server is configured with; no
	// response may carry it.
	secret = "s3cr3tMARKER"
)

func repoRoot() string { return filepath.Join("..", "..") }

// chrome finds the browser DOMAINFORGE_CHROME names: task web:smoke sets
// it to the pinned chrome-headless-shell task web:chrome installs
// (Taskfile.yml's CHROME_VERSION), CI to the same. Never an unpinned one
// from PATH: the test must run the browser it was written against.
func chrome(t *testing.T) string {
	t.Helper()
	p := os.Getenv("DOMAINFORGE_CHROME")
	if p == "" {
		t.Fatal("DOMAINFORGE_CHROME is not set: run task web:smoke, which sets it to the pinned Chrome")
	}
	if st, err := os.Stat(p); err != nil || st.IsDir() || st.Mode()&0o111 == 0 {
		t.Fatalf("no Chrome at %s: run task web:chrome, or set DOMAINFORGE_CHROME", p)
	}
	return p
}

// built is the native binary and the wasm bundle, built once per test
// binary: every case serves the same build.
var built struct {
	once        sync.Once
	dir         string
	bin, assets string
	err         error
}

func TestMain(m *testing.M) {
	code := m.Run()
	if built.dir != "" {
		_ = os.RemoveAll(built.dir)
	}
	os.Exit(code)
}

func build(t *testing.T) (bin, assets string) {
	t.Helper()
	built.once.Do(func() {
		dir, err := os.MkdirTemp("", "domainforge-browser-*")
		if err != nil {
			built.err = err
			return
		}
		built.dir = dir
		built.bin, built.assets = filepath.Join(dir, "domainforge"), filepath.Join(dir, "web")
		if built.err = os.MkdirAll(built.assets, 0o755); built.err != nil {
			return
		}
		for _, c := range []struct {
			env  []string
			args []string
		}{
			{[]string{"CGO_ENABLED=0"}, []string{"build", "-o", built.bin, "./cmd/domainforge"}},
			{[]string{"GOOS=js", "GOARCH=wasm"}, []string{"build", "-o", filepath.Join(built.assets, WasmFile), "./cmd/domainforge"}},
		} {
			cmd := exec.Command("go", c.args...)
			cmd.Dir = repoRoot()
			cmd.Env = append(os.Environ(), c.env...)
			if out, err := cmd.CombinedOutput(); err != nil {
				built.err = fmt.Errorf("go %v: %w: %s", c.args, err, out)
				return
			}
		}
		goroot, err := exec.Command("go", "env", "GOROOT").Output()
		if err != nil {
			built.err = err
			return
		}
		js, err := os.ReadFile(filepath.Join(strings.TrimSpace(string(goroot)), "lib", "wasm", WasmExecFile))
		if err != nil {
			built.err = err
			return
		}
		built.err = os.WriteFile(filepath.Join(built.assets, WasmExecFile), js, 0o644)
	})
	require.NoError(t, built.err)
	return built.bin, built.assets
}

// isolated is the environment of both the server and the native commands:
// its own home and XDG directories with the fixture database installed, no
// DOMAINFORGE_* but an embeddings URL at a dead port (keyword mode) that
// carries the secret marker.
func isolated(t *testing.T, home string) []string {
	t.Helper()
	data := filepath.Join(home, "data")
	dbDir := filepath.Join(data, "domainforge", "db", "v1")
	require.NoError(t, os.MkdirAll(dbDir, 0o755))
	require.NoError(t, schemadbtest.BuildCheckout(filepath.Join(dbDir, "schemaorg-30.1.db"), embeddingtest.Fake{Dims: 1024}))
	return []string{
		"HOME=" + home,
		"XDG_CONFIG_HOME=" + filepath.Join(home, "config"),
		"XDG_DATA_HOME=" + data,
		"XDG_CACHE_HOME=" + filepath.Join(home, "cache"),
		"PATH=" + os.Getenv("PATH"),
		"DOMAINFORGE_EMBED_URL=http://user:" + secret + "@127.0.0.1:9/" + secret + "/v1",
	}
}

func native(t *testing.T, bin string, env []string, dir string, args ...string) (string, int) {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Dir, cmd.Env = dir, env
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return out.String(), ee.ExitCode()
	}
	require.NoError(t, err, errb.String())
	return out.String(), 0
}

// serve starts domainforge serve on a free loopback port and returns its URL.
// extra goes after serve's own flags (--project DIR: disk_browser_test.go).
func serve(t *testing.T, bin, assets string, env []string, extra ...string) string {
	t.Helper()
	cmd := exec.Command(bin, append([]string{"serve", "--addr", "127.0.0.1:0", "--assets", assets}, extra...)...)
	cmd.Env = env
	out, err := cmd.StdoutPipe()
	require.NoError(t, err)
	cmd.Stderr = os.Stderr
	require.NoError(t, cmd.Start())
	t.Cleanup(func() {
		_ = cmd.Process.Signal(os.Interrupt)
		_ = cmd.Wait()
	})
	lines := make(chan string, 1)
	go func() {
		s := bufio.NewScanner(out)
		if s.Scan() {
			lines <- s.Text()
		}
	}()
	select {
	case u := <-lines:
		require.True(t, strings.HasPrefix(u, "http://127.0.0.1:"), u)
		return u
	case <-time.After(wait):
		t.Fatal("serve printed no URL")
	}
	return ""
}

// entry is one command the page ran.
type entry struct {
	Line   string `json:"line"`
	Exit   int    `json:"exit"`
	Stdout string `json:"stdout"`
	Stderr string `json:"stderr"`
}

type tab struct {
	t   *testing.T
	ctx context.Context
}

func (b tab) do(actions ...chromedp.Action[chromedp.Void]) {
	b.t.Helper()
	require.NoError(b.t, chromedp.Do(b.ctx, actions...))
}

func poll[T any](b tab, expr string, timeout time.Duration) T {
	b.t.Helper()
	v, err := chromedp.Run(b.ctx, chromedp.Poll[T](expr, chromedp.WithPollingTimeout(timeout), chromedp.WithPollingInterval(50*time.Millisecond)))
	require.NoError(b.t, err, "waiting for %s", expr)
	return v
}

func eval[T any](b tab, expr string) T {
	b.t.Helper()
	v, err := chromedp.Run(b.ctx, chromedp.Evaluate[T](expr, chromedp.EvalAwaitPromise))
	require.NoError(b.t, err, expr)
	return v
}

// load opens the page and waits for the engine.
func (b tab) load(url string) {
	b.t.Helper()
	b.do(chromedp.Navigate(url))
	b.ready()
}

func (b tab) ready() {
	b.t.Helper()
	poll[bool](b, `window.dfPage && (dfPage.ready || dfPage.error) && dfPage.busy === 0`, loadWait)
	require.Empty(b.t, eval[string](b, `dfPage.error`))
	b.t.Logf("engine: %s", eval[string](b, `document.getElementById("engine").textContent`))
}

// run types line into the command bar, presses Run and returns what the
// page recorded for it.
func (b tab) run(line string) entry {
	b.t.Helper()
	n := eval[int](b, `dfPage.entries.length`)
	b.do(chromedp.SetValue(chromedp.ID("cmd"), line), chromedp.Click(chromedp.ID("run")))
	poll[bool](b, fmt.Sprintf(`dfPage.entries.length > %d && dfPage.busy === 0`, n), wait)
	raw := eval[string](b, fmt.Sprintf(`JSON.stringify(dfPage.entries[%d])`, n))
	var e entry
	require.NoError(b.t, json.Unmarshal([]byte(raw), &e))
	require.Equal(b.t, line, e.Line, "the line as typed")
	return e
}

// session is one served build and one browser: its own home, XDG
// directories, server and Chrome profile.
type session struct {
	tmp, home, url, bin string
	env                 []string
	actx                context.Context
}

func newSession(t *testing.T, env ...string) session {
	t.Helper()
	if runtime.GOOS != "linux" && os.Getenv("DOMAINFORGE_CHROME") == "" {
		t.Skip("set DOMAINFORGE_CHROME to run the browser test here")
	}
	bin, assets := build(t)
	tmp := t.TempDir()
	// The native runs below start in tmp: an empty .git pins the project
	// search there, so a leftover /tmp/domainforge.yaml never decides the
	// config they report (docs/project-format.md, Finding the project).
	require.NoError(t, os.Mkdir(filepath.Join(tmp, ".git"), 0o755))
	home := filepath.Join(tmp, "home")
	env = append(isolated(t, home), env...) // later entries win
	url := serve(t, bin, assets, env)
	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.ExecPath(chrome(t)),
		chromedp.UserDataDir(filepath.Join(tmp, "chrome")), // OPFS persists across a reload
		chromedp.WindowSize(1360, 1000),                    // the boards' size: the docked command bar covers less
	)
	actx, cancel := chromedp.NewExecAllocator(context.Background(), opts...)
	t.Cleanup(cancel)
	return session{tmp: tmp, home: home, url: url, bin: bin, env: env, actx: actx}
}

// tab opens a new tab in the session's browser (the first one starts it)
// and loads the page.
func (s session) tab(t *testing.T, parent context.Context) tab {
	t.Helper()
	if parent == nil {
		parent = s.actx
	}
	ctx, cancel := chromedp.NewContext(parent)
	t.Cleanup(cancel)
	ctx, cancelT := context.WithTimeout(ctx, 4*time.Minute)
	t.Cleanup(cancelT)
	b := tab{t, ctx}
	b.load(s.url)
	return b
}

// create makes a project through the picker; the page runs init for it.
func (b tab) create(name string) {
	b.t.Helper()
	n := eval[int](b, `dfPage.entries.length`)
	b.do(chromedp.Click(chromedp.ID("project-button")), chromedp.SetValue(chromedp.ID("project-name"), name),
		chromedp.Click(chromedp.ID("project-create")))
	poll[bool](b, fmt.Sprintf(`dfPage.entries.length === %d && dfPage.busy === 0`, n+1), wait)
	e := eval[string](b, fmt.Sprintf(`JSON.stringify(dfPage.entries[%d])`, n))
	require.Contains(b.t, e, `"line":"init `+name+`"`)
	require.Contains(b.t, e, `"exit":0`)
	require.True(b.t, eval[bool](b, fmt.Sprintf(`dfPage.project === %q && dfPage.writable`, name)))
}

// opfs runs an async function body in the page with root, the OPFS root
// directory, in scope: it reaches the storage behind the worker's back.
func opfs[T any](b tab, body string) T {
	b.t.Helper()
	return eval[T](b, `(async () => { const root = await navigator.storage.getDirectory(); `+body+` })()`)
}

func ok(t *testing.T, e entry) {
	t.Helper()
	require.Equal(t, 0, e.Exit, "%s:\n%s%s", e.Line, e.Stdout, e.Stderr)
}

func TestBrowser_Journey(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	tmp, home, url, bin, env := s.tmp, s.home, s.url, s.bin, s.env
	start := time.Now()
	one := s.tab(t, nil)
	ctx1 := one.ctx
	t.Logf("first load in %s", time.Since(start).Round(time.Millisecond))
	assert.Contains(t, eval[string](one, `document.getElementById("banner").textContent`), "stored only in this browser")

	// Create a project through the picker: the page runs init for it.
	one.create("checkout")

	// The checkout example through the bridge's stdin, then edits.
	model, err := os.ReadFile(filepath.Join(repoRoot(), "examples", "checkout", "model.yaml"))
	require.NoError(t, err)
	one.do(chromedp.Click(chromedp.ID("stdin-toggle")), chromedp.SetValue(chromedp.ID("stdin"), string(model)))
	e := one.run("apply -f - --json")
	ok(t, e)
	assert.Contains(t, e.Stdout, `"ok": true`)
	one.do(chromedp.Click(chromedp.ID("stdin-toggle")))
	ok(t, one.run(`domainforge object edit Ordering.Order --description 'Changed in the browser.'`))
	// One leading domainforge is dropped, once (cliform.Split), and the
	// entry shows the command as the CLI prints it.
	twice := one.run("domainforge domainforge version")
	assert.Equal(t, 2, twice.Exit, twice.Stderr)
	lines := eval[[]string](one, `[...document.querySelectorAll("#output .cmdline")].slice(-2).map(e => e.textContent)`)
	assert.Equal(t, "$ domainforge object edit Ordering.Order --description 'Changed in the browser.'", lines[0])
	assert.Equal(t, "$ domainforge domainforge version", lines[1], "the second domainforge is the command")

	// validate runs for the counts only after a command that wrote.
	counts := eval[int](one, `dfPage.counts`)
	ok(t, one.run("object show Ordering.Order --json"))
	ok(t, one.run("version"))
	assert.Equal(t, counts, eval[int](one, `dfPage.counts`), "reads do not validate")
	ok(t, one.run("object edit Ordering.Order --description 'Changed in the browser.' --dry-run"))
	assert.Equal(t, counts, eval[int](one, `dfPage.counts`), "a dry run does not write")
	ok(t, one.run("object edit Ordering.Order --description 'Changed in the browser, again.'"))
	assert.Equal(t, counts+1, eval[int](one, `dfPage.counts`), "a write does")
	ok(t, one.run(`object edit Ordering.Order --description 'Changed in the browser.'`))
	ok(t, one.run("object field add Ordering.Order note string --description 'A note from the buyer.'"))
	ok(t, one.run("gen all"))
	text := one.run("object show Ordering.Order")
	ok(t, text)
	assert.Contains(t, text.Stdout, "Changed in the browser.", "text mode, as a terminal shows it")
	bad := one.run("object show Ordering.Nope --json")
	assert.Equal(t, 3, bad.Exit)
	usage := one.run("schema search 'unterminated")
	assert.Equal(t, 2, usage.Exit)
	assert.Contains(t, usage.Stderr, "unterminated quote")

	// Two requests sent at once are answered in order, one at a time.
	order := eval[string](one, `Promise.all([dfPage.send("run", {argv: ["version", "--json"]}), dfPage.send("run", {argv: ["bogus"]}), dfPage.send("status")]).then(r => JSON.stringify(r.map(x => [x.id, x.exit ?? x.ok])))`)
	var ids [][2]any
	require.NoError(t, json.Unmarshal([]byte(order), &ids))
	require.Len(t, ids, 3)
	first, ok1 := ids[0][0].(float64)
	second, ok2 := ids[1][0].(float64)
	require.True(t, ok1 && ok2, "ids are numbers: %v", ids)
	assert.Less(t, first, second)
	assert.Equal(t, []any{float64(0), float64(2), true}, []any{ids[0][1], ids[1][1], ids[2][1]})

	// The in-process fields ride beside stdout when asked for.
	inproc := eval[string](one, `dfPage.send("run", {argv: ["object", "edit", "Ordering.Order", "--description", "Again.", "--json"], inproc: true}).then(r => r.inproc || "")`)
	assert.Contains(t, inproc, `"old":`)
	assert.Contains(t, inproc, `"new":`)

	// Reload: the project is still in OPFS, and this tab gets its lock back.
	one.do(chromedp.Reload())
	one.ready()
	// Writable, and the open's own loads done: a Run clicked while the
	// project still opens is refused (busy), which a loaded machine shows.
	poll[bool](one, `dfPage.project === "checkout" && dfPage.writable && dfPage.busy === 0 && !dfPage.switching`, wait)
	shown := one.run("object show Ordering.Order --json")
	ok(t, shown)
	assert.Contains(t, shown.Stdout, `"description": "Again."`)
	assert.Contains(t, eval[string](one, `JSON.stringify(dfPage.projects)`), `"checkout"`)

	// A second tab on the same project is read-only: it reads, the lock
	// refuses its writes, and the files do not change.
	ctx2, cancel2 := chromedp.NewContext(ctx1)
	defer cancel2()
	two := tab{t, ctx2}
	two.load(url)
	// !writable holds before the lock is decided too, so wait until the
	// page shows the read-only state (chip visible, notice up).
	poll[bool](two, `dfPage.project === "checkout" && !dfPage.writable && !document.getElementById("lock-state").hidden && document.getElementById("notice").textContent.includes("another tab")`, wait)
	assert.Equal(t, "read-only", eval[string](two, `document.getElementById("lock-state").textContent`))
	before := eval[string](two, `dfPage.send("files").then(r => JSON.stringify(r.files))`)
	list := two.run("object list --json")
	ok(t, list)
	assert.Contains(t, list.Stdout, `"name": "Order"`)
	refused := two.run("object edit Ordering.Order --description 'From the second tab.'")
	assert.Equal(t, 5, refused.Exit, refused.Stdout+refused.Stderr)
	assert.Contains(t, refused.Stderr, "open in another tab")
	dry := two.run("object edit Ordering.Order --description x --dry-run --json")
	assert.Equal(t, 5, dry.Exit)
	assert.Contains(t, dry.Stdout, `"project.read_only"`)
	rm := eval[string](two, `dfPage.send("remove", {project: "checkout"}).then(r => r.error || "removed")`)
	assert.Contains(t, rm, "another tab", "remove needs the lock too")
	assert.Equal(t, before, eval[string](two, `dfPage.send("files").then(r => JSON.stringify(r.files))`))
	assert.Equal(t, before, eval[string](one, `dfPage.send("files").then(r => JSON.stringify(r.files))`))
	twoCounts := eval[int](two, `dfPage.counts`)
	ok(t, one.run("object edit Ordering.Order --description 'Still writable here.'"))
	// The read-only tab hears of the write and validates again.
	poll[bool](two, fmt.Sprintf(`dfPage.counts > %d && dfPage.busy === 0`, twoCounts), wait)
	// When the first tab lets go, the second's queued lock request makes it
	// writable; the first is then the one refused.
	assert.Equal(t, true, eval[bool](one, `dfPage.send("close").then(r => r.ok)`))
	poll[bool](two, `dfPage.writable`, wait)
	ok(t, two.run("object edit Ordering.Order --description 'From the second tab, now writable.'"))
	assert.Equal(t, true, eval[bool](one, `dfPage.send("open", {project: "checkout"}).then(r => r.ok && !r.writable)`))
	assert.Equal(t, 5, one.run("object edit Ordering.Order --description x").Exit)
	assert.Equal(t, true, eval[bool](two, `dfPage.send("close").then(r => r.ok)`))
	poll[bool](one, `dfPage.writable`, wait)

	// Schema search runs on the server's database: the envelope is the
	// CLI's on the same database, byte for byte.
	for _, line := range []string{
		"schema search order --json",
		"schema search 'type:k:order' --json",
		"schema search 'customer order' --limit 3 --json",
		"schema show schema:Order --json",
		"schema tree schema:Order --depth 2 --json",
		"schema search order",
		"db status --json",
	} {
		got := one.run(line)
		if line == "db status --json" {
			assert.Equal(t, 0, got.Exit, got.Stdout+got.Stderr)
			assert.Contains(t, got.Stdout, `"active": "30.1"`)
			assert.NotContains(t, got.Stdout, home, "the server's paths are not shown")
			continue
		}
		args, err := cliform.Split(line)
		require.NoError(t, err)
		want, exit := native(t, bin, env, tmp, args...)
		assert.Equal(t, exit, got.Exit, line)
		assert.Equal(t, want, got.Stdout, line)
		assert.Contains(t, got.Stdout, "schema:", "%s finds something", line)
		if line == "schema search order --json" {
			// The embeddings URL is a dead port: keyword search, and a
			// warning that says so without the URL's secret parts.
			assert.Contains(t, got.Stdout, `"mode": "keyword"`)
			assert.Contains(t, got.Stdout, `"severity": "warning"`)
		}
		assert.NotContains(t, got.Stdout+got.Stderr, secret, "the embeddings URL is never shown")
	}

	// The files, read back through the bridge, are a project the CLI takes
	// unchanged: validate agrees with the browser's.
	raw := eval[string](one, `dfPage.send("files").then(r => JSON.stringify(r.files))`)
	var files map[string]string
	require.NoError(t, json.Unmarshal([]byte(raw), &files))
	require.Contains(t, files, "domainforge.yaml")
	require.Contains(t, files, "gen/openapi.yaml")
	proj := filepath.Join(tmp, "exported")
	for name, content := range files {
		require.True(t, filepath.IsLocal(name), name)
		p := filepath.Join(proj, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(content), 0o644))
	}
	want, exit := native(t, bin, env, tmp, "validate", "--json", "--project", proj)
	assert.Equal(t, 0, exit, want)
	got := one.run("validate --json")
	assert.Equal(t, exit, got.Exit)
	assert.Equal(t, want, got.Stdout)
	// Suggest's property matches (MatchProperties) go through the API too.
	want, exit = native(t, bin, env, tmp, "schema", "suggest", "Ordering.Order", "--json", "--project", proj)
	got = one.run("schema suggest Ordering.Order --json")
	assert.Equal(t, exit, got.Exit)
	assert.Equal(t, want, got.Stdout)
	assert.Contains(t, got.Stdout, `"candidates"`)
	gen, exit := native(t, bin, env, tmp, "gen", "all", "--dry-run", "--json", "--project", proj)
	assert.Equal(t, 0, exit, gen)
	assert.NotContains(t, gen, `"status": "new"`, "the generated files are current")
}

// A tab waiting for a project's lock does not become writable on a
// project the lock holder removed: it closes it, says so, and the picker
// no longer lists it.
func TestBrowser_RemovedInAnotherTab(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.create("gone")
	two := s.tab(t, one.ctx)
	poll[bool](two, `dfPage.project === "gone" && !dfPage.writable`, wait)
	removed := eval[string](one, `dfPage.send("remove", {project: "gone"}).then(r => r.ok ? "removed" : r.error)`)
	require.Equal(t, "removed", removed)
	poll[bool](two, `dfPage.project === "" && !dfPage.writable && dfPage.busy === 0`, wait)
	assert.Contains(t, eval[string](two, `document.getElementById("notice").textContent`), "removed in another tab")
	assert.NotContains(t, eval[string](two, `JSON.stringify(dfPage.projects)`), `"gone"`, "the picker updated")
	assert.False(t, opfs[bool](two, `try { await (await root.getDirectoryHandle("projects")).getDirectoryHandle("gone"); return true } catch { return false }`),
		"the waiting tab made nothing")
	assert.Equal(t, 3, two.run("object list --json").Exit, "no project is open")
	// A reload does not reopen it.
	two.do(chromedp.Reload())
	two.ready()
	assert.Equal(t, "", eval[string](two, `dfPage.project`))
}

// What is wrong with a project in OPFS keeps its own problem: too deep or
// too many entries is project.too_large, a directory gone is
// project.not_found, never everything as not found.
func TestBrowser_ProjectLoadErrors(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.create("deep")
	ok(t, one.run("validate --json"))
	const dir = `const p = await (await root.getDirectoryHandle("projects")).getDirectoryHandle("deep");`
	// 33 directories along one path.
	opfs[bool](one, dir+` let d = await p.getDirectoryHandle("contexts", {create: true}); for (let i = 0; i < 33; i++) d = await d.getDirectoryHandle("d", {create: true}); return true`)
	e := one.run("validate --json")
	assert.Equal(t, 2, e.Exit, e.Stdout)
	assert.Contains(t, e.Stdout, `"project.too_large"`)
	assert.Contains(t, e.Stdout, "deep")
	opfs[bool](one, dir+` await (await p.getDirectoryHandle("contexts")).removeEntry("d", {recursive: true}); return true`)
	ok(t, one.run("validate --json"))

	// Over 10 000 entries, all empty directories.
	opfs[bool](one, dir+` const b = await p.getDirectoryHandle("bulk", {create: true}); await Promise.all(Array.from({length: 10001}, (_, i) => b.getDirectoryHandle("x" + i, {create: true}))); return true`)
	e = one.run("validate --json")
	assert.Equal(t, 2, e.Exit, e.Stdout)
	assert.Contains(t, e.Stdout, `"project.too_large"`)
	opfs[bool](one, dir+` await p.removeEntry("bulk", {recursive: true}); return true`)
	ok(t, one.run("validate --json"))

	// The directory removed behind the worker's back.
	opfs[bool](one, `await (await root.getDirectoryHandle("projects")).removeEntry("deep", {recursive: true}); return true`)
	e = one.run("validate --json")
	assert.Equal(t, 3, e.Exit, e.Stdout)
	assert.Contains(t, e.Stdout, `"project.not_found"`)
}

// Temp files an interrupted write left are swept by the tab that takes the
// project's lock (never by a read-only one), and the files request never
// lists them; a failed write leaves no file it created.
func TestBrowser_TempFiles(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.create("sweep")
	const dir = `const p = await (await root.getDirectoryHandle("projects")).getDirectoryHandle("sweep");`
	const plant = dir + ` for (const [d, n] of [[p, ".domainforge.yaml.0123456789abcdef.tmp"], [await p.getDirectoryHandle("contexts", {create: true}), ".x.yaml.fedcba9876543210.tmp"], [p, "notes.tmp"]]) { const w = await (await d.getFileHandle(n, {create: true})).createWritable(); await w.write("x"); await w.close(); } return true`
	const list = dir + ` const out = []; async function walk(h, pre) { for await (const [n, c] of h.entries()) { if (c.kind === "directory") await walk(c, pre + n + "/"); else out.push(pre + n); } } await walk(p, ""); return out.sort()`
	require.True(t, eval[bool](one, `dfPage.send("close").then(r => r.ok)`))
	opfs[bool](one, plant)

	// A read-only tab leaves them: they could be a write in flight.
	two := s.tab(t, one.ctx)
	require.True(t, eval[bool](two, `dfPage.send("open", {project: "sweep"}).then(r => r.ok && r.writable)`))
	three := s.tab(t, one.ctx)
	require.True(t, eval[bool](three, `dfPage.send("open", {project: "sweep"}).then(r => r.ok && !r.writable)`))
	files := opfs[[]string](three, list)
	assert.NotContains(t, files, ".domainforge.yaml.0123456789abcdef.tmp", "the lock holder swept")
	assert.NotContains(t, files, "contexts/.x.yaml.fedcba9876543210.tmp")
	assert.Contains(t, files, "notes.tmp", "only model.WriteTemp's names")
	assert.Contains(t, files, "domainforge.yaml")

	// Planted while the writer holds the lock: the read-only tab's take
	// does nothing, and the files request leaves it out.
	opfs[bool](three, plant)
	require.True(t, eval[bool](three, `dfPage.send("close").then(r => r.ok)`))
	require.True(t, eval[bool](three, `dfPage.send("open", {project: "sweep"}).then(r => r.ok && !r.writable)`))
	assert.Contains(t, opfs[[]string](three, list), ".domainforge.yaml.0123456789abcdef.tmp", "a read-only tab never sweeps")
	raw := eval[string](two, `dfPage.send("files").then(r => JSON.stringify(Object.keys(r.files).sort()))`)
	assert.NotContains(t, raw, "0123456789abcdef")
	assert.Contains(t, raw, `"notes.tmp"`)

	// A failed write removes the file it created and keeps one it
	// replaced (opfs.js in the page: a write whose data the stream
	// refuses). What it cannot remove at once is recorded and gone after
	// the next sweep: the guaranteed property, whatever the timing.
	eval[bool](three, `new Promise((ok, fail) => { const s = document.createElement("script"); s.src = "opfs.js"; s.onload = () => ok(true); s.onerror = fail; document.head.append(s); })`)
	got := eval[string](three, `(async () => {
		const bad = {type: "write", data: undefined, position: -1};
		const out = [];
		try { await dfOPFS.write("/projects/sweep", "contexts/new.yaml", bad); out.push("wrote"); } catch (e) { out.push("failed"); }
		try { await dfOPFS.write("/projects/sweep", "notes.tmp", bad); out.push("wrote"); } catch (e) { out.push("failed"); }
		await dfOPFS.sweep("/projects/sweep");
		const p = await (await (await navigator.storage.getDirectory()).getDirectoryHandle("projects")).getDirectoryHandle("sweep");
		try { await (await p.getDirectoryHandle("contexts")).getFileHandle("new.yaml"); out.push("left"); } catch { out.push("gone"); }
		out.push(await (await (await p.getFileHandle("notes.tmp")).getFile()).text());
		return out.join(",");
	})()`)
	assert.Equal(t, "failed,failed,gone,x", got)
	// The record of leftovers a failed write could not remove: the sweep
	// removes a recorded empty file and keeps one written since.
	got = eval[string](three, `(async () => {
		const root = await navigator.storage.getDirectory();
		const p = await (await root.getDirectoryHandle("projects")).getDirectoryHandle("sweep");
		const ctx = await p.getDirectoryHandle("contexts", {create: true});
		await ctx.getFileHandle("stale.yaml", {create: true});
		const w = await (await ctx.getFileHandle("kept.yaml", {create: true})).createWritable(); await w.write("a: 1"); await w.close();
		const rec = await (await (await root.getDirectoryHandle(".domainforge-leftovers", {create: true})).getFileHandle(encodeURIComponent("/projects/sweep") + ".json", {create: true})).createWritable();
		await rec.write(JSON.stringify(["contexts/stale.yaml", "contexts/kept.yaml"])); await rec.close();
		const n = await dfOPFS.sweep("/projects/sweep"); // a lock take reads the record afresh
		const has = async (name) => { try { await ctx.getFileHandle(name); return true; } catch { return false; } };
		let recorded = true;
		try { await (await root.getDirectoryHandle(".domainforge-leftovers")).getFileHandle(encodeURIComponent("/projects/sweep") + ".json"); } catch { recorded = false; }
		return [n, await has("stale.yaml"), await has("kept.yaml"), recorded].join(",");
	})()`)
	assert.Equal(t, "2,false,true,false", got, "both off the record, only the empty one removed")
}

// Attached files over the bridge's limits are refused when attached, with
// an inline error, and no command carries them; a dead engine answers
// every request at once and the page offers a reload.
func TestBrowser_AttachLimitsAndEngineDeath(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.create("limits")
	var many []string
	for i := range 17 {
		p := filepath.Join(s.tmp, fmt.Sprintf("f%02d.yaml", i))
		require.NoError(t, os.WriteFile(p, []byte("x: 1\n"), 0o644))
		many = append(many, p)
	}
	one.do(chromedp.Click(chromedp.ID("stdin-toggle")), chromedp.SetUploadFiles(chromedp.ID("attach"), many))
	// Run stays disabled until the (refused) files are with the worker:
	// the error shows before that, and a click on a disabled Run is lost.
	poll[bool](one, `document.getElementById("attach-error").textContent.includes("At most 16") && !document.getElementById("run").disabled`, wait)
	n := eval[int](one, `dfPage.entries.length`)
	one.do(chromedp.SetValue(chromedp.ID("cmd"), "version"), chromedp.Click(chromedp.ID("run")))
	poll[bool](one, `document.getElementById("attach-error").textContent.includes("to run a command")`, wait)
	assert.Equal(t, n, eval[int](one, `dfPage.entries.length`), "nothing was sent")

	big := filepath.Join(s.tmp, "big.yaml")
	require.NoError(t, os.WriteFile(big, bytes.Repeat([]byte("a"), 16<<20+1), 0o644))
	one.do(chromedp.SetUploadFiles(chromedp.ID("attach"), []string{big}))
	poll[bool](one, `document.getElementById("attach-error").textContent.includes("big.yaml is over 16 MiB")`, wait)
	one.do(chromedp.SetUploadFiles(chromedp.ID("attach"), many[:2]))
	poll[bool](one, `document.getElementById("attach-error").textContent === "" && document.getElementById("attached").textContent.includes("f01.yaml") && !document.getElementById("run").disabled`, wait)
	ok(t, one.run("version"))
	// The attached files went to the worker once; a command reads them.
	assert.False(t, eval[bool](one, `document.getElementById("run").disabled`))
	e := one.run("apply -f f01.yaml --dry-run --json")
	assert.NotContains(t, e.Stdout, "file.not_found", "the worker has the attached file")

	// Pings from the lock holder's writes are coalesced: one validate in
	// flight, and one more after it for however many came meanwhile.
	before := eval[int](one, `dfPage.counts`)
	eval[bool](one, `(() => { for (let i = 0; i < 5; i++) dfPage.bridge.worker.onmessage({data: {type: "status", files: "changed"}}); return true })()`)
	poll[bool](one, `dfPage.busy === 0`, wait)
	assert.Equal(t, before+2, eval[int](one, `dfPage.counts`))

	// Accessibility: the counts open the problems list (W2), whose button
	// runs validate into the output; Clear clears, the output is not a
	// live region, every control is labelled.
	n = eval[int](one, `dfPage.entries.length`)
	one.do(chromedp.Click(chromedp.ID("errors")))
	poll[bool](one, `!!document.querySelector("dialog[open] [data-action=validate]")`, wait)
	one.do(chromedp.Click(chromedp.CSS(`dialog[open] [data-action=validate]`)))
	poll[bool](one, fmt.Sprintf(`dfPage.entries.length === %d && dfPage.busy === 0 && dfPage.workspace === "command"`, n+1), wait)
	assert.Equal(t, "validate", eval[string](one, `dfPage.entries.at(-1).line`))
	one.do(chromedp.Click(chromedp.ID("clear")))
	assert.Equal(t, 0, eval[int](one, `document.getElementById("output").children.length`))
	assert.True(t, eval[bool](one, `!document.getElementById("output").hasAttribute("aria-live") && document.getElementById("run-status").getAttribute("aria-live") === "polite"`))
	assert.True(t, eval[bool](one, `!!document.querySelector("label[for=attach]")`))
	assert.True(t, eval[bool](one, `[...document.querySelectorAll("button:not([hidden])")].filter(b => b.offsetParent).every(b => b.getBoundingClientRect().height >= 44)`), "44 px buttons")
	assert.Equal(t, "rgb(0, 0, 0)", eval[string](one, `(() => { const b = document.getElementById("clear"); b.focus(); return getComputedStyle(b).outlineColor })()`), "an ink focus ring")

	// The engine dies (a fatal error in the instance): what was waiting
	// fails at once, so does what comes after, and the page offers a
	// reload.
	got := eval[string](one, `(async () => {
		const b = dfPage.bridge;
		const waiting = new Promise((r) => b.pending.set(-1, r));
		b.worker.onmessage({data: {type: "status", error: "the engine stopped; reload the page", fatal: true}});
		const a = await waiting;
		const later = await dfPage.send("status");
		return JSON.stringify([a.ok, a.fatal, later.ok, later.fatal]);
	})()`)
	assert.Equal(t, `[false,true,false,true]`, got)
	assert.False(t, eval[bool](one, `document.getElementById("notice-reload").hidden`))
	// A later read-only status does not hide the fatal notice.
	eval[bool](one, `(() => { dfPage.bridge.worker.onmessage({data: {type: "status", project: "limits", writable: false}}); return true })()`)
	assert.Contains(t, eval[string](one, `document.getElementById("notice").textContent`), "the engine stopped")
	assert.False(t, eval[bool](one, `document.getElementById("notice-reload").hidden`))
	// The picker says the engine failed, not "no projects".
	one.do(chromedp.Click(chromedp.ID("project-button")))
	poll[bool](one, `document.getElementById("project-list").textContent.includes("engine failed")`, wait)
	assert.NotContains(t, eval[string](one, `document.getElementById("project-list").textContent`), "No projects yet")
	one.do(chromedp.Click(chromedp.ID("projects-close")))
	e = one.run("version")
	assert.Equal(t, 70, e.Exit)
	assert.Contains(t, e.Stderr, "the engine stopped")
}

// hung accepts connections and never answers: an embeddings server that
// stalls, so a semantic search stays in flight until it is cancelled.
func hung(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	var conns []net.Conn
	var mu sync.Mutex
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			conns = append(conns, c)
			mu.Unlock()
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, c := range conns {
			_ = c.Close()
		}
	})
	return "http://" + ln.Addr().String() + "/v1"
}

// Cancel names the run it stops: one in flight ends run.cancelled (exit
// 4), one still queued is answered run.cancelled at once and never runs,
// and an unknown id is a no-op. The Cancel button does the first.
func TestBrowser_Cancel(t *testing.T) {
	t.Parallel()
	s := newSession(t, "DOMAINFORGE_EMBED_URL="+hung(t))
	one := s.tab(t, nil)
	got := eval[string](one, `(async () => {
		const b = dfPage.bridge;
		const a = b.start("run", {argv: ["schema", "search", "order", "--json"]});
		let aDone = false;
		a.done.then(() => { aDone = true; });
		const q = b.start("run", {argv: ["version", "--json"]});
		const c1 = await b.send("cancel", {target: q.id});
		const qr = await q.done;
		const queuedFirst = !aDone;
		const unknown = await b.send("cancel", {target: 999999});
		const c2 = await b.send("cancel", {target: a.id});
		const ar = await a.done;
		const after = await b.send("cancel", {target: a.id});
		return JSON.stringify({
			queued: [c1.cancelled, qr.exit, qr.cancelled === true, JSON.parse(qr.stdout).problems[0].code, queuedFirst],
			unknown: unknown.cancelled,
			flight: [c2.cancelled, ar.exit, JSON.parse(ar.stdout).problems[0].code],
			finished: after.cancelled,
		});
	})()`)
	assert.JSONEq(t, `{"queued":[true,4,true,"run.cancelled",true],"unknown":false,"flight":[true,4,"run.cancelled"],"finished":false}`, got)

	// The button: shown while a command runs, and it stops it.
	n := eval[int](one, `dfPage.entries.length`)
	one.do(chromedp.SetValue(chromedp.ID("cmd"), "schema search order"), chromedp.Click(chromedp.ID("run")))
	poll[bool](one, `!document.getElementById("cancel").hidden`, wait)
	one.do(chromedp.Click(chromedp.ID("cancel")))
	poll[bool](one, fmt.Sprintf(`dfPage.entries.length > %d && dfPage.busy === 0`, n), wait)
	e := entry{}
	require.NoError(t, json.Unmarshal([]byte(eval[string](one, `JSON.stringify(dfPage.entries.at(-1))`)), &e))
	assert.Equal(t, 4, e.Exit, e.Stdout+e.Stderr)
	assert.Contains(t, e.Stderr, "cancelled")
	assert.NotContains(t, e.Stderr, "internal")
	assert.True(t, eval[bool](one, `document.getElementById("cancel").hidden`))
}
