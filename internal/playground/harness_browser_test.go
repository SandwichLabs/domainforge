//go:build browser

package playground

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// domState is dfPage.domain.state.
type domState struct {
	Gen     int               `json:"gen"`
	Focus   string            `json:"focus"`
	Last    string            `json:"last"`
	Kind    string            `json:"kind"`
	Tab     string            `json:"tab"`
	Ref     string            `json:"ref"`
	Field   string            `json:"field"`
	Writing bool              `json:"writing"`
	Hold    int               `json:"hold"`
	Toast   string            `json:"toast"`
	Undo    int               `json:"undo"`
	Redo    int               `json:"redo"`
	Filter  map[string]string `json:"filter"`
	Ignored int               `json:"ignored"`
}

func (b tab) state() domState {
	b.t.Helper()
	var s domState
	require.NoError(b.t, json.Unmarshal([]byte(eval[string](b, `JSON.stringify(dfPage.domain.state)`)), &s))
	return s
}

// idle waits until nothing is in flight: no command, load, read or write,
// and the busy status has cleared.
func (b tab) idle() {
	b.t.Helper()
	poll[bool](b, `dfPage.busy === 0 && !dfPage.domain.state.writing && dfPage.domain.state.hold === 0 && !(dfPage.domain.state.ignored > 0)`, wait)
}

// keys presses keys one by one on the focused element, waiting for the
// page to be idle after each (a key may start a write).
func (b tab) keys(keys ...string) {
	b.t.Helper()
	for _, k := range keys {
		b.do(chromedp.KeyEvent(k))
		b.idle()
	}
}

// dialog waits for a dialog whose title contains title.
func (b tab) dialog(title string) {
	b.t.Helper()
	poll[bool](b, fmt.Sprintf(`!!document.querySelector("dialog[open]") && document.querySelector("dialog[open] .panel-head").textContent.includes(%q)`, title), wait)
}

// closed waits until no dialog is open.
func (b tab) closed() {
	b.t.Helper()
	poll[bool](b, `!document.querySelector("dialog[open]")`, wait)
}

// click clicks the element a CSS selector names, within the poll bound,
// and waits for the page to be idle.
func (b tab) click(css string) {
	b.t.Helper()
	if err := clickCSS(b.ctx, css); err != nil {
		b.t.Fatalf("click %s: %v (state %+v, objects %q)", css, err, b.state(), b.rows("objects"))
	}
	b.idle()
}

// clickCSS clicks the element a selector names, within the poll bound. A
// render can replace the node between chromedp resolving it and dispatching
// the click ("Could not find node with given id"); a real pointer clicks
// coordinates and cannot hit that, so the lookup is retried.
func clickCSS(parent context.Context, css string) error {
	ctx, cancel := context.WithTimeout(parent, wait)
	defer cancel()
	for {
		err := chromedp.Do(ctx, chromedp.Click(chromedp.CSS(css)))
		if err == nil || !strings.Contains(err.Error(), "Could not find node") || ctx.Err() != nil {
			return err
		}
	}
}

func (b tab) lastLine() string { return eval[string](b, `document.getElementById("last").textContent`) }

// files is the open project's files, through the bridge.
func (b tab) files() map[string]string {
	b.t.Helper()
	var files map[string]string
	require.NoError(b.t, json.Unmarshal([]byte(eval[string](b, `dfPage.send("files").then(r => JSON.stringify(r.files))`)), &files))
	return files
}

// hold queues every reply from the worker until release: a write stays in
// flight while the test presses keys.
func (b tab) hold() {
	b.t.Helper()
	eval[bool](b, `(() => {
		const br = dfPage.bridge;
		window.__orig = br.worker.onmessage;
		window.__held = [];
		br.worker.onmessage = (e) => { if (e.data && e.data.id !== undefined) window.__held.push(e); else window.__orig(e); };
		return true;
	})()`)
}

func (b tab) release() {
	b.t.Helper()
	eval[bool](b, `(() => {
		dfPage.bridge.worker.onmessage = window.__orig;
		for (const e of window.__held) window.__orig(e);
		window.__held = [];
		return true;
	})()`)
}

// press sends keys without waiting for idle (a write may be held).
func (b tab) press(keys ...string) {
	b.t.Helper()
	for _, k := range keys {
		b.do(chromedp.KeyEvent(k))
	}
}

// opfsPath is the JS for the directory handle of a project path's parent
// and the file's name: d and name in scope.
func opfsPath(project, path string) string {
	parts, _ := json.Marshal(strings.Split(path, "/"))
	return fmt.Sprintf(`let d = await (await root.getDirectoryHandle("projects")).getDirectoryHandle(%q);
		const parts = %s;
		for (const p of parts.slice(0, -1)) d = await d.getDirectoryHandle(p, {create: true});
		const name = parts[parts.length - 1];`, project, parts)
}

// plant writes a file into the project's OPFS directory behind the
// worker's back (a hand edit, a copied file).
func (b tab) plant(project, path string, content []byte) {
	b.t.Helper()
	nums := make([]int, len(content))
	for i, c := range content {
		nums[i] = int(c)
	}
	raw, _ := json.Marshal(nums)
	require.True(b.t, opfs[bool](b, opfsPath(project, path)+`
		const w = await (await d.getFileHandle(name, {create: true})).createWritable();
		await w.write(new Uint8Array(`+string(raw)+`));
		await w.close();
		return true;`))
}

// raw reads a project file's bytes from OPFS (as hex): the files request
// is text.
func (b tab) raw(project, path string) string {
	b.t.Helper()
	return opfs[string](b, opfsPath(project, path)+`
		const buf = new Uint8Array(await (await (await d.getFileHandle(name)).getFile()).arrayBuffer());
		return [...buf].map((x) => x.toString(16).padStart(2, "0")).join("");`)
}

// ping makes the page reload as after another tab's write, and waits for
// the new snapshot.
func (b tab) ping() {
	b.t.Helper()
	gen := b.state().Gen
	eval[bool](b, `(() => { dfPage.bridge.worker.onmessage({data: {type: "status", files: "changed"}}); return true })()`)
	poll[bool](b, fmt.Sprintf(`dfPage.domain.state.gen > %d && dfPage.busy === 0`, gen), wait)
	b.idle()
}

// behind runs a command through the worker, not the workspace (no reload).
func (b tab) behind(argv ...string) {
	b.t.Helper()
	raw, _ := json.Marshal(argv)
	require.True(b.t, eval[bool](b, `dfPage.send("run", {argv: `+string(raw)+`}).then(r => r.exit === 0)`), argv)
}

// synth dispatches a synthetic keydown on the focused element with extra
// init (repeat, isComposing) and, when keyCode is set, that keyCode.
func (b tab) synth(key, init string, keyCode int) {
	b.t.Helper()
	eval[bool](b, fmt.Sprintf(`(() => {
		const ev = new KeyboardEvent("keydown", Object.assign({key: %q, bubbles: true, cancelable: true}, %s));
		if (%d) Object.defineProperty(ev, "keyCode", {get: () => %d});
		(document.activeElement || document.body).dispatchEvent(ev);
		return true;
	})()`, key, init, keyCode, keyCode))
	b.idle()
}

func (b tab) dialogOpen() bool { return eval[bool](b, `!!document.querySelector("dialog[open]")`) }

// rawClick clicks with real mouse events without waiting for idle (the
// worker's replies may be held).
func (b tab) rawClick(css string) {
	b.t.Helper()
	require.NoError(b.t, clickCSS(b.ctx, css), "click %s", css)
}

func (b tab) actions() int {
	return eval[int](b, `document.querySelectorAll("#output .entry.action").length`)
}

// cause is a busy matrix's cause: prep sets the workspace up, start puts
// it in the busy state (writes counts the workspace writes start itself
// sends).
type cause struct {
	name   string
	writes int // the workspace writes the cause itself sends
	prep   func(one tab)
	start  func(one tab)
}

// trigger is input a busy matrix sends while a cause holds the workspace.
type trigger struct {
	name    string
	input   func(one tab)
	counted bool // its events reach the workspace (a disabled button gets none)
}

// busyOn is what a workspace's busy matrix holds it with (one helper for
// the seven matrices: docs/playground.md, The exit test): state is the
// dfPage state whose hold and writing say a cause holds (domain, schema
// or generate), wsTab the workspace's tab button a command-bar cause goes
// back to, focus the list it then focuses.
type busyOn struct{ state, wsTab, focus string }

// status delivers a worker status message (another tab's write, the lock
// let go) and waits for the reload it holds.
func (w busyOn) status(msg string) func(tab) {
	return func(one tab) {
		eval[bool](one, `(() => { dfPage.bridge.worker.onmessage({data: Object.assign({type: "status"}, `+msg+`)}); return true })()`)
		poll[bool](one, `dfPage.`+w.state+`.state.hold > 0`, wait)
	}
}

// key presses a write key and waits for its write.
func (w busyOn) key(k string) func(tab) {
	return func(one tab) {
		one.press(k)
		poll[bool](one, `dfPage.`+w.state+`.state.writing`, wait)
	}
}

// cmd runs line from the command bar and goes back to the workspace while
// it runs.
func (w busyOn) cmd(line string) func(tab) {
	return func(one tab) {
		one.do(chromedp.SetValue(chromedp.ID("cmd"), line), chromedp.Click(chromedp.ID("run")))
		poll[bool](one, `!!dfPage.running`, wait)
		one.rawClick(`#` + w.wsTab)
		one.do(chromedp.Focus(chromedp.ID(w.focus)))
	}
}

// common are the causes every workspace shares, each after prep (nil for
// none): another tab's write (ping), the lock let go (lock), a command-bar
// write and a command-bar read.
func (w busyOn) common(prep func(tab)) []cause {
	return []cause{
		{name: "ping", prep: prep, start: w.status(`{files: "changed"}`)},
		{name: "lock", prep: prep, start: w.status(`{project: dfPage.project, writable: true, changed: true}`)},
		{name: "cmdwrite", prep: prep, start: w.cmd("term add Zed")},
		{name: "cmdread", prep: prep, start: w.cmd("validate")},
	}
}

// busyCovered are the causes every busy matrix covers: the shared ones and
// an undo of a write of its own.
var busyCovered = []string{"undo", "ping", "lock", "cmdwrite", "cmdread"}

// busyMatrix runs every cause × every trigger: open makes the cause's tab
// and sets it up (its cells then run in order on it), cell is one cell on
// it (one.t the cell's subtest). The causes must cover busyCovered, want
// is the matrix's size as the test states it, and the cells run are
// counted, so dropping a cause or a trigger is a failure, never a smaller
// matrix that passes.
func busyMatrix(t *testing.T, causes []cause, triggers []trigger, want int, open func(c cause) tab, cell func(one tab, c cause, tr trigger)) {
	t.Helper()
	names := map[string]bool{}
	for _, c := range causes {
		require.False(t, names[c.name], "cause %s twice", c.name)
		names[c.name] = true
	}
	for _, n := range busyCovered {
		require.True(t, names[n], "the matrix covers %s", n)
	}
	require.Equal(t, want, len(causes)*len(triggers), "the matrix's size")
	ran := 0
	for _, c := range causes {
		one := open(c)
		for _, tr := range triggers {
			t.Run(c.name+"-"+tr.name, func(t *testing.T) {
				ran++
				cell(tab{t: t, ctx: one.ctx}, c, tr)
			})
		}
	}
	// A -run that picks cells (a subtest pattern) runs fewer, on purpose.
	if f := flag.Lookup("test.run"); f == nil || !strings.Contains(f.Value.String(), "/") {
		assert.Equal(t, want, ran, "every cause × every trigger ran")
	}
}

// releaseWhere delivers the held replies a JS predicate on the reply's
// data accepts (the rest stay held, and holding goes on); it returns how
// many it delivered.
func (b tab) releaseWhere(pred string) int {
	b.t.Helper()
	return eval[int](b, `(() => {
		const keep = [];
		let n = 0;
		for (const e of window.__held) { if ((`+pred+`)(e.data)) { window.__orig(e); n++; } else keep.push(e); }
		window.__held = keep;
		return n;
	})()`)
}

// localFiles reads every file under dir, by slash path.
func localFiles(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	require.NoError(t, filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		b, err := os.ReadFile(p)
		out[filepath.ToSlash(rel)] = string(b)
		return err
	}))
	return out
}

// writeFiles writes a project's files into dir.
func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(content), 0o644))
	}
}
