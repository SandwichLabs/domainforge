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
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/cliform"
	"github.com/SandwichLabs/domainforge/internal/embed"
	"github.com/SandwichLabs/domainforge/internal/schemadb"
	"github.com/SandwichLabs/domainforge/internal/schemaorg"
)

const (
	wait     = 10 * time.Second // every poll on the page
	loadWait = 10 * time.Second // the first wasm load (about 0.5 s locally)
	// secret is in the embeddings URL the server is configured with; no
	// response may carry it.
	secret = "s3cr3tMARKER"
)

func repoRoot() string { return filepath.Join("..", "..") }

// chrome finds the browser: DOMAINFORGE_CHROME, the pinned
// chrome-headless-shell task web:chrome installs, or one on PATH.
func chrome(t *testing.T) string {
	t.Helper()
	if p := os.Getenv("DOMAINFORGE_CHROME"); p != "" {
		return p
	}
	if home, err := os.UserHomeDir(); err == nil {
		p := filepath.Join(home, ".cache", "domainforge-chrome", "157.0.8103.78", "chrome-headless-shell-linux64", "chrome-headless-shell")
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	for _, name := range []string{"google-chrome", "chromium", "chromium-browser", "chrome"} {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}
	t.Fatal("no Chrome: run task web:chrome, or set DOMAINFORGE_CHROME")
	return ""
}

func build(t *testing.T, dir string) (bin, assets string) {
	t.Helper()
	bin = filepath.Join(dir, "domainforge")
	assets = filepath.Join(dir, "web")
	require.NoError(t, os.MkdirAll(assets, 0o755))
	for _, c := range []struct {
		env  []string
		args []string
	}{
		{[]string{"CGO_ENABLED=0"}, []string{"build", "-o", bin, "./cmd/domainforge"}},
		{[]string{"GOOS=js", "GOARCH=wasm"}, []string{"build", "-o", filepath.Join(assets, WasmFile), "./cmd/domainforge"}},
	} {
		cmd := exec.Command("go", c.args...)
		cmd.Dir = repoRoot()
		cmd.Env = append(os.Environ(), c.env...)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "go %v: %s", c.args, out)
	}
	goroot, err := exec.Command("go", "env", "GOROOT").Output()
	require.NoError(t, err)
	js, err := os.ReadFile(filepath.Join(strings.TrimSpace(string(goroot)), "lib", "wasm", WasmExecFile))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(assets, WasmExecFile), js, 0o644))
	return bin, assets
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
	f, err := os.Open(filepath.Join(repoRoot(), "internal", "schemaorg", "testdata", "checkout-30.1.jsonld"))
	require.NoError(t, err)
	defer func() { _ = f.Close() }()
	v, err := schemaorg.Parse(f)
	require.NoError(t, err)
	require.NoError(t, schemadb.Build(context.Background(), filepath.Join(dbDir, "schemaorg-30.1.db"), v, embed.Fake{Dims: 1024},
		schemadb.BuildInfo{SchemaOrgVersion: "30.1", BuiltAt: time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC)}))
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
func serve(t *testing.T, bin, assets string, env []string) string {
	t.Helper()
	cmd := exec.Command(bin, "serve", "--addr", "127.0.0.1:0", "--assets", assets)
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
	require.Equal(b.t, strings.TrimPrefix(line, "domainforge "), e.Line)
	return e
}

func ok(t *testing.T, e entry) {
	t.Helper()
	require.Equal(t, 0, e.Exit, "%s:\n%s%s", e.Line, e.Stdout, e.Stderr)
}

func TestBrowser_Journey(t *testing.T) {
	if runtime.GOOS != "linux" && os.Getenv("DOMAINFORGE_CHROME") == "" {
		t.Skip("set DOMAINFORGE_CHROME to run the browser test here")
	}
	tmp := t.TempDir()
	bin, assets := build(t, tmp)
	home := filepath.Join(tmp, "home")
	env := isolated(t, home)
	url := serve(t, bin, assets, env)

	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.ExecPath(chrome(t)),
		chromedp.UserDataDir(filepath.Join(tmp, "chrome")), // OPFS persists across the reload
	)
	actx, cancel := chromedp.NewExecAllocator(context.Background(), opts...)
	defer cancel()
	ctx1, cancel1 := chromedp.NewContext(actx)
	defer cancel1()
	ctx1, cancelT := context.WithTimeout(ctx1, 4*time.Minute)
	defer cancelT()
	one := tab{t, ctx1}

	start := time.Now()
	one.load(url)
	t.Logf("first load in %s", time.Since(start).Round(time.Millisecond))
	assert.Contains(t, eval[string](one, `document.getElementById("banner").textContent`), "stored only in this browser")

	// Create a project through the picker: the page runs init for it.
	one.do(chromedp.Click(chromedp.ID("project-button")), chromedp.SetValue(chromedp.ID("project-name"), "checkout"),
		chromedp.Click(chromedp.ID("project-create")))
	poll[bool](one, `dfPage.entries.length === 1 && dfPage.busy === 0`, wait)
	first := eval[string](one, `JSON.stringify(dfPage.entries[0])`)
	assert.Contains(t, first, `"line":"init checkout"`)
	assert.Contains(t, first, `"exit":0`)
	assert.True(t, eval[bool](one, `dfPage.project === "checkout" && dfPage.writable`))

	// The checkout example through the bridge's stdin, then edits.
	model, err := os.ReadFile(filepath.Join(repoRoot(), "examples", "checkout", "model.yaml"))
	require.NoError(t, err)
	one.do(chromedp.Click(chromedp.ID("stdin-toggle")), chromedp.SetValue(chromedp.ID("stdin"), string(model)))
	e := one.run("apply -f - --json")
	ok(t, e)
	assert.Contains(t, e.Stdout, `"ok": true`)
	one.do(chromedp.Click(chromedp.ID("stdin-toggle")))
	ok(t, one.run(`domainforge object edit Ordering.Order --description 'Changed in the browser.'`))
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
	assert.Less(t, ids[0][0].(float64), ids[1][0].(float64))
	assert.Equal(t, []any{float64(0), float64(2), true}, []any{ids[0][1], ids[1][1], ids[2][1]})

	// The in-process fields ride beside stdout when asked for.
	inproc := eval[string](one, `dfPage.send("run", {argv: ["object", "edit", "Ordering.Order", "--description", "Again.", "--json"], inproc: true}).then(r => r.inproc || "")`)
	assert.Contains(t, inproc, `"old":`)
	assert.Contains(t, inproc, `"new":`)

	// Reload: the project is still in OPFS, and this tab gets its lock back.
	one.do(chromedp.Reload())
	one.ready()
	poll[bool](one, `dfPage.project === "checkout" && dfPage.writable`, wait)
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
	poll[bool](two, `dfPage.project === "checkout" && !dfPage.writable`, wait)
	assert.Equal(t, "read-only", eval[string](two, `document.getElementById("lock-state").textContent`))
	assert.Contains(t, eval[string](two, `document.getElementById("notice").textContent`), "another tab")
	before := eval[string](two, `dfPage.send("files").then(r => JSON.stringify(r.files))`)
	list := two.run("object list --json")
	ok(t, list)
	assert.Contains(t, list.Stdout, `"name": "Order"`)
	refused := two.run("object edit Ordering.Order --description 'From the second tab.'")
	assert.Equal(t, 5, refused.Exit, refused.Stdout+refused.Stderr)
	assert.Contains(t, refused.Stderr, "open in another tab")
	dry := two.run("object edit Ordering.Order --description x --dry-run --json")
	assert.Equal(t, 5, dry.Exit)
	assert.Contains(t, dry.Stdout, `"project.locked"`)
	rm := eval[string](two, `dfPage.send("remove", {project: "checkout"}).then(r => r.error || "removed")`)
	assert.Contains(t, rm, "another tab", "remove needs the lock too")
	assert.Equal(t, before, eval[string](two, `dfPage.send("files").then(r => JSON.stringify(r.files))`))
	assert.Equal(t, before, eval[string](one, `dfPage.send("files").then(r => JSON.stringify(r.files))`))
	ok(t, one.run("object edit Ordering.Order --description 'Still writable here.'"))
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
