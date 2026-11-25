//go:build browser

package playground

// Disk projects in the page (REQ-053 slice B; docs/playground.md, Disk
// projects): domainforge serve --project DIR on temp copies of the checkout
// example, the token in the URL's fragment, and the page opening, editing,
// exporting and copying them; the stamp reload; two tabs and the Web Lock;
// a page without the token; the Simplified layout at phone width.

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	neturl "net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// diskSession is a session whose serve serves dirs with --project: base is
// the page's URL without the fragment, token the one serve printed. The
// page reaches serve through proxy (filesProxy), which counts every files
// API request and can stall one.
type diskSession struct {
	session
	base, token string
	dirs        []string
	proxy       *filesProxy
}

// filesProxy stands between the page and serve (a reverse proxy on
// loopback that keeps the request's Host, so serve's Host and same-origin
// checks see the page's own): it counts each /api/files request by its
// last path segment ("" for the list), and answers a request whose path
// ends in stall with its headers and the start of a body, then nothing
// until the request is cancelled (a serve that stalls mid-body).
type filesProxy struct {
	mu     sync.Mutex
	counts map[string]int
	stall  string
	fakes  []*fake
}

// fake answers the next n requests whose path ends in suffix in serve's
// place (n < 0: every one).
type fake struct {
	suffix string
	n      int
	answer http.HandlerFunc
}

// answer makes the proxy answer the next n requests whose path ends in
// suffix with h instead of serve.
func (p *filesProxy) answer(suffix string, n int, h http.HandlerFunc) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.fakes = append(p.fakes, &fake{suffix: suffix, n: n, answer: h})
}

// take is the fake for path, if one is armed (under mu).
func (p *filesProxy) take(path string) http.HandlerFunc {
	for i, f := range p.fakes {
		if !strings.HasSuffix(path, f.suffix) || f.n == 0 {
			continue
		}
		if f.n > 0 {
			f.n--
		}
		if f.n == 0 {
			p.fakes = append(p.fakes[:i:i], p.fakes[i+1:]...)
		}
		return f.answer
	}
	return nil
}

// clear drops every fake: serve answers again.
func (p *filesProxy) clear() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.fakes = nil
}

func (p *filesProxy) count(route string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.counts[route]
}

func (p *filesProxy) stallOn(suffix string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.stall = suffix
}

// newFilesProxy serves on loopback in front of target and returns its URL
// (target's, with the proxy's port).
func newFilesProxy(t *testing.T, target string) (*filesProxy, string) {
	t.Helper()
	tu, err := neturl.Parse(target)
	require.NoError(t, err)
	p := &filesProxy{counts: map[string]int{}}
	rp := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(tu)
			pr.Out.Host = pr.In.Host
		},
		FlushInterval: -1,
	}
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if rest, ok := strings.CutPrefix(r.URL.Path, "/api/files"); ok {
			route := rest[strings.LastIndex(rest, "/")+1:]
			p.mu.Lock()
			p.counts[route]++
			stall := p.stall != "" && strings.HasSuffix(r.URL.Path, p.stall)
			fk := p.take(r.URL.Path)
			p.mu.Unlock()
			if fk != nil {
				fk(w, r)
				return
			}
			if stall {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"ok":true,"data":{"name":"Checkout","files":[`))
				http.NewResponseController(w).Flush()
				<-r.Context().Done()
				return
			}
		}
		rp.ServeHTTP(w, r)
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return p, "http://" + ln.Addr().String() + "/"
}

// newDiskSession copies the checkout example into n project directories
// (named checkout-1…) and serves them.
func newDiskSession(t *testing.T, n int) diskSession {
	t.Helper()
	if runtime.GOOS != "linux" && os.Getenv("DOMAINFORGE_CHROME") == "" {
		t.Skip("set DOMAINFORGE_CHROME to run the browser test here")
	}
	bin, assets := build(t)
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	env := isolated(t, home)
	var dirs, args []string
	for i := 1; i <= n; i++ {
		dir := filepath.Join(tmp, "disk", fmt.Sprintf("checkout-%d", i))
		require.NoError(t, os.CopyFS(dir, os.DirFS(filepath.Join(repoRoot(), "examples", "checkout"))))
		dirs = append(dirs, dir)
		args = append(args, "--project", dir)
	}
	served := serve(t, bin, assets, env, args...)
	direct, token, ok := strings.Cut(served, "#t=")
	require.True(t, ok, "serve --project prints the URL with its token: %s", served)
	proxy, base := newFilesProxy(t, direct)
	url := base + "#t=" + token
	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.ExecPath(chrome(t)),
		chromedp.UserDataDir(filepath.Join(tmp, "chrome")),
		chromedp.WindowSize(1360, 1000),
	)
	actx, cancel := chromedp.NewExecAllocator(context.Background(), opts...)
	t.Cleanup(cancel)
	return diskSession{session: session{tmp: tmp, home: home, url: url, bin: bin, env: env, actx: actx}, base: base, token: token, dirs: dirs, proxy: proxy}
}

// open is a tab at base?query, with the token's fragment when withToken.
func (s diskSession) open(t *testing.T, parent context.Context, query string, withToken bool) tab {
	t.Helper()
	if parent == nil {
		parent = s.actx
	}
	ctx, cancel := chromedp.NewContext(parent)
	t.Cleanup(cancel)
	ctx, cancelT := context.WithTimeout(ctx, 4*time.Minute)
	t.Cleanup(cancelT)
	b := tab{t, ctx}
	u := s.base + query
	if withToken {
		u += "#t=" + s.token
	}
	b.load(u)
	return b
}

// diskKey is the key of the disk project named name in the page's list.
func (b tab) diskKey(name string) string {
	b.t.Helper()
	return poll[string](b, fmt.Sprintf(`(dfPage.disk.find((p) => p.name === %q && p.status === "ok") || {}).key || ""`, name), wait)
}

// openDisk opens a disk project through [3]: g p, 3, its row, enter.
func (b tab) openDisk(key string) {
	b.t.Helper()
	b.projectsWS()
	b.pkeys("3")
	sel := fmt.Sprintf(`#l-disk li[data-disk=%q]`, key)
	poll[bool](b, fmt.Sprintf(`!!document.querySelector(%q)`, sel), wait)
	b.click(sel)
	b.pjSettled()
	require.Equal(b.t, key, b.pj().Sel)
	require.Equal(b.t, "l-disk", eval[string](b, `document.activeElement.id`), "the row click focuses [3]")
	b.pkeys("o")
	poll[bool](b, fmt.Sprintf(`dfPage.project === %q && dfPage.busy === 0 && !dfPage.switching && !!dfPage.session.S.snap`, key), wait)
}

// gen is the session's snapshot count.
func (b tab) snapGen() int { return eval[int](b, `dfPage.session.S.gen`) }

// stamps is dfPage.stamps.
type stampCounts struct {
	Asked, Dropped, Reloads, Notices int
}

func (b tab) stamps() stampCounts {
	b.t.Helper()
	var s stampCounts
	require.NoError(b.t, json.Unmarshal([]byte(eval[string](b, `JSON.stringify(dfPage.stamps)`)), &s))
	return s
}

// focusWindow dispatches the window's focus event (a headless tab has no
// real focus change) and waits until the stamp check it asked settled.
func (b tab) focusWindow() {
	b.t.Helper()
	asked := b.stamps().Asked
	eval[bool](b, `(() => { window.dispatchEvent(new Event("focus")); return true })()`)
	poll[bool](b, fmt.Sprintf(`dfPage.stamps.asked > %d && dfPage.busy === 0`, asked), wait)
	b.idle()
}

func readDisk(t *testing.T, dir, rel string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
	require.NoError(t, err)
	return string(data)
}

// editOutside rewrites a model file on disk behind the page's back (the
// CLI, an editor).
func editOutside(t *testing.T, dir, rel, old, new string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	data, err := os.ReadFile(p)
	require.NoError(t, err)
	require.Contains(t, string(data), old)
	require.NoError(t, os.WriteFile(p, []byte(strings.Replace(string(data), old, new, 1)), 0o644))
}

const ctxFile = "contexts/ordering/context.yaml"

// Open a project on disk through [3] and edit it: the file on disk
// changes; the header and the banner say where it lives and never name a
// path or its id; rename, delete and duplicate are refused (CLI only);
// Export .zip leaves the dot entries and node_modules out; copy into this
// browser makes an OPFS project; and the Simplified layout at phone width
// lists it with a card.
func TestBrowser_DiskOpenEditExportCopy(t *testing.T) {
	t.Parallel()
	s := newDiskSession(t, 1)
	dir := s.dirs[0]
	for rel, data := range map[string]string{".env": "TOKEN=nope", ".github/ci.yml": "x", "node_modules/x/index.js": "x"} {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(data), 0o644))
	}
	b := s.open(t, nil, "", true)
	assert.NotContains(t, eval[string](b, `location.href`), "#t=", "the token leaves the address bar")
	assert.Equal(t, s.token, eval[string](b, `sessionStorage.getItem("domainforge.files.token") || ""`))
	key := b.diskKey("Checkout")
	b.openDisk(key)
	assert.True(t, eval[bool](b, `dfPage.writable`))
	assert.Equal(t, "Checkout (disk) ▾", eval[string](b, `document.getElementById("project-button").textContent`))
	assert.Contains(t, eval[string](b, `document.getElementById("banner").textContent`), "on disk")
	for _, el := range []string{"project-button", "p-body", "banner"} {
		text := eval[string](b, `document.getElementById("`+el+`").textContent`)
		assert.NotContains(t, text, dir, el)
		assert.NotContains(t, text, strings.TrimPrefix(key, "disk:"), el)
	}

	// An edit through the command bar lands in the file on disk.
	ok(t, b.run(`context edit Ordering --description 'Edited in the page, on disk.'`))
	assert.Contains(t, readDisk(t, dir, ctxFile), "Edited in the page, on disk.")
	// And one through the session's write (what every workspace's edit
	// calls), which asks for the stamp after it: the page's own writes are
	// no change on disk.
	asked := b.stamps().Asked
	w := eval[string](b, `dfPage.session.write(["context", "edit", "Ordering", "--description", "Edited by the session, on disk."]).then((r) => r.ok ? "ok" : JSON.stringify(r.problems))`)
	require.Equal(t, "ok", w)
	poll[bool](b, fmt.Sprintf(`dfPage.stamps.asked > %d && dfPage.busy === 0`, asked), wait)
	b.idle()
	assert.Contains(t, readDisk(t, dir, ctxFile), "Edited by the session, on disk.")
	assert.Greater(t, b.stamps().Asked, asked+0, "the commands asked for the stamp")
	assert.Equal(t, 0, b.stamps().Notices, "the page's own writes are no change on disk")
	assert.Equal(t, 0, b.stamps().Reloads)

	// Rename, delete and duplicate are CLI only.
	b.projectsWS()
	b.pkeys("3")
	for _, k := range []string{"d", "r", "D"} {
		b.press(k)
		poll[bool](b, `dfPage.projectsWS.state.toast.includes("CLI only")`, wait)
		eval[bool](b, `(() => { dfPage.projectsWS.toast(""); return true })()`)
	}
	_, err := os.Stat(filepath.Join(dir, "domainforge.yaml"))
	require.NoError(t, err, "nothing removed")

	// Export .zip: no dot entries, no node_modules; gen/.manifest is in it
	// (gen writes it: a dot file read and exported as any file).
	ok(t, b.run("gen all"))
	_, err = os.Stat(filepath.Join(dir, "gen", ".manifest"))
	require.NoError(t, err, "gen wrote gen/.manifest on disk")
	b.projectsWS()
	b.pkeys("3")
	b.pkeys("x")
	b.dialog("Export Checkout.zip")
	b.click("#export-go")
	b.closed()
	var files []string
	require.NoError(t, json.Unmarshal([]byte(eval[string](b, `JSON.stringify(dfPage.lastExport.files)`)), &files))
	require.NotEmpty(t, files)
	assert.Contains(t, files, "domainforge.yaml")
	assert.Contains(t, files, "gen/.manifest")
	for _, f := range files {
		assert.False(t, dotOrNodeModules(f), "a dot entry or node_modules in the zip: %s", f)
	}
	// The zip's bytes say the same (the worker's export, by its key).
	raw := eval[string](b, fmt.Sprintf(`dfPage.send("export", {project: %q}).then((r) => { let s = ""; for (const x of r.data) s += String.fromCharCode(x); return btoa(s); })`, key))
	zb, err := base64.StdEncoding.DecodeString(raw)
	require.NoError(t, err)
	zr, err := zip.NewReader(bytes.NewReader(zb), int64(len(zb)))
	require.NoError(t, err)
	var names []string
	for _, f := range zr.File {
		names = append(names, f.Name)
		assert.False(t, dotOrNodeModules(f.Name), "a dot entry or node_modules in the zip's bytes: %s", f.Name)
	}
	assert.Contains(t, names, "gen/.manifest", "the zip's bytes carry gen/.manifest")
	assert.Contains(t, names, "domainforge.yaml")

	// Copy into this browser: a new OPFS project, open; the disk unchanged.
	before := readDisk(t, dir, ctxFile)
	b.pkeys("3", "c")
	b.dialog("Copy Checkout into this browser")
	b.do(chromedp.SetValue(chromedp.CSS(`dialog[open] input`), "copied"))
	b.click(`dialog[open] button[type=submit]`)
	b.closed()
	poll[bool](b, `dfPage.project === "copied" && dfPage.writable && dfPage.busy === 0`, wait)
	assert.Contains(t, b.opfsList(), "copied")
	assert.Equal(t, before, readDisk(t, dir, ctxFile))
	shown := b.run("context show Ordering --json")
	ok(t, shown)
	assert.Contains(t, shown.Stdout, "Edited by the session, on disk.")

	// The Simplified layout at phone width: a card under On this machine,
	// which opens the project; nothing scrolls sideways.
	eval[bool](b, `(() => { document.activeElement && document.activeElement.blur(); return true })()`) // the bar keeps no sheet open
	b.size(390, 844, "simple")
	b.tapWS("#ws-tab-projects", "projects")
	card := fmt.Sprintf(`#pc-disk article[data-disk=%q]`, key)
	poll[bool](b, fmt.Sprintf(`!!document.querySelector(%q) && document.querySelector(%q).offsetParent !== null`, card, card), wait)
	b.noHScroll("Projects with a disk card")
	assert.Empty(t, b.small(`#pc-disk button`), "touch targets")
	b.click(`#pk-act-0`)
	poll[bool](b, fmt.Sprintf(`dfPage.project === %q && dfPage.busy === 0 && !dfPage.switching`, key), wait)
	b.tapWS("#ws-tab-projects", "projects")
	poll[bool](b, fmt.Sprintf(`document.querySelector(%q).textContent.includes("Open now")`, card), wait)
	b.noHScroll("the open disk card")
}

// dotOrNodeModules: a path with a segment that is a dot entry (but
// exactly gen/.manifest) or node_modules: what a zip of a disk project
// never holds.
func dotOrNodeModules(p string) bool {
	if p == "gen/.manifest" {
		return false
	}
	for _, seg := range strings.Split(strings.TrimSuffix(p, "/"), "/") {
		if strings.HasPrefix(seg, ".") || seg == "node_modules" {
			return true
		}
	}
	return false
}

// An outside edit then the window's focus: the stamp differs, the snapshot
// reloads (a read, not busy) and the page says "changed on disk;
// reloaded"; with no change, a focus reloads nothing. A stamp reply held
// in the worker until another project opened is dropped: no reload, no
// notice (docs/specs/PageSwitch.tla, StampGuard).
func TestBrowser_DiskStampReload(t *testing.T) {
	t.Parallel()
	s := newDiskSession(t, 1)
	dir := s.dirs[0]
	b := s.open(t, nil, "?dftest", true)
	key := b.diskKey("Checkout")
	b.create("other") // an OPFS project to switch to
	b.openDisk(key)

	// Nothing changed: no reload.
	b.focusWindow()
	assert.Equal(t, 0, b.stamps().Reloads)

	// An outside edit, then focus: reloaded with the notice.
	gen := b.snapGen()
	editOutside(t, dir, ctxFile, "Taking and tracking customer orders.", "Edited outside the page.")
	b.focusWindow()
	poll[bool](b, `dfPage.stamps.notices === 1 && dfPage.busy === 0`, wait)
	assert.Greater(t, b.snapGen(), gen, "a new snapshot")
	assert.Contains(t, eval[string](b, `JSON.stringify(dfPage.session.S.snap.doc.contexts.find((c) => c.name === "Ordering"))`), "Edited outside the page.")
	assert.Contains(t, eval[string](b, `document.getElementById("run-status").textContent`), "changed on disk; reloaded")
	// The stamp's reload is quiet: while it is in flight it holds no
	// write and the session is not busy; any other reload asked meanwhile
	// makes it an ordinary (busy) one; a foreign reload alone is busy.
	var q struct {
		Loading, Busy bool
		Hold          int
		Escalated     bool
		Foreign       bool
	}
	require.NoError(t, json.Unmarshal([]byte(eval[string](b, `(async () => {
		const P = dfPage.session;
		const p = P.reload("disk");
		const out = {loading: P.loading, busy: P.busy(), hold: P.S.hold};
		P.reload("foreign");
		out.escalated = P.busy();
		await p;
		await P.reload("disk");
		const f = P.reload("foreign");
		out.foreign = P.busy();
		await f;
		return JSON.stringify(out);
	})()`)), &q))
	assert.True(t, q.Loading, "the disk reload is in flight")
	assert.False(t, q.Busy, "a disk reload alone is not busy")
	assert.Equal(t, 0, q.Hold, "and holds no write")
	assert.True(t, q.Escalated, "a foreign reload asked meanwhile makes it busy")
	assert.True(t, q.Foreign, "a foreign reload is busy")
	b.idle()

	// visibilitychange to visible asks too.
	editOutside(t, dir, ctxFile, "Edited outside the page.", "Edited outside again.")
	asked := b.stamps().Asked
	eval[bool](b, `(() => { document.dispatchEvent(new Event("visibilitychange")); return true })()`)
	poll[bool](b, fmt.Sprintf(`dfPage.stamps.asked > %d && dfPage.stamps.notices === 2 && dfPage.busy === 0`, asked), wait)

	// After a command: an outside edit, then a read in the command bar.
	editOutside(t, dir, ctxFile, "Edited outside again.", "Edited outside a third time.")
	ok(t, b.run("version"))
	poll[bool](b, `dfPage.stamps.notices === 3 && dfPage.busy === 0`, wait)

	// Hold the stamp's reply in the worker, switch to the OPFS project,
	// then let it go: dropped.
	editOutside(t, dir, ctxFile, "Edited outside a third time.", "Edited outside a fourth time.")
	b.arm("stamp.reply")
	eval[bool](b, `(() => { window.dispatchEvent(new Event("focus")); return true })()`)
	b.await("stamp.reply")
	before := b.stamps()
	// A check in flight holds no input: the session is not busy, and a
	// key a workspace acts on is not ignored.
	assert.False(t, eval[bool](b, `dfPage.session.busy()`))
	eval[bool](b, `(() => { document.activeElement && document.activeElement.blur(); return true })()`)
	b.press(":") // the Log is on screen: its palette
	poll[bool](b, `!!document.querySelector("dialog[open]")`, wait)
	assert.Equal(t, 0, eval[int](b, `dfPage.session.ignored`))
	b.do(chromedp.KeyEvent(kb.Escape))
	poll[bool](b, `!document.querySelector("dialog[open]")`, wait)
	// The held check counts in dfPage.busy, so the switch is driven without
	// the helpers that wait for an idle page: the picker's Open.
	b.do(chromedp.Click(chromedp.ID("project-button")))
	openOther := `#project-list li[data-project="other"] button[data-action=open]`
	poll[bool](b, `document.getElementById("projects").open && !!document.querySelector('`+openOther+`')`, wait)
	b.do(chromedp.Click(chromedp.CSS(openOther)))
	poll[bool](b, `dfPage.project === "other" && !dfPage.switching && !!dfPage.session.S.snap && !dfPage.session.loading`, wait)
	b.resume("stamp.reply")
	poll[bool](b, fmt.Sprintf(`dfPage.stamps.dropped > %d && dfPage.busy === 0`, before.Dropped), wait)
	b.idle()
	after := b.stamps()
	assert.Equal(t, before.Reloads, after.Reloads, "no reload for a project no longer open")
	assert.Equal(t, before.Notices, after.Notices)
	assert.Equal(t, "other", eval[string](b, `dfPage.project`))
}

// An outside edit after a dry run: the write that names the dry run's
// stamp is refused (gen.changed_since_dry_run, exit 5) and overwrites
// nothing; a command whose own load saw the edit writes over the new
// state, never the old one.
func TestBrowser_DiskEditDuringADryRun(t *testing.T) {
	t.Parallel()
	s := newDiskSession(t, 1)
	dir := s.dirs[0]
	b := s.open(t, nil, "", true)
	key := b.diskKey("Checkout")
	b.openDisk(key)
	dry := eval[string](b, `dfPage.send("run", {argv: ["--json", "gen", "all", "--dry-run"], stamp: true}).then((r) => r.exit === 0 ? r.stamp : "exit " + r.exit + " " + r.stdout)`)
	require.NotContains(t, dry, "exit ")
	editOutside(t, dir, ctxFile, "Taking and tracking customer orders.", "Edited during the dry run.")
	genBefore, _ := os.ReadFile(filepath.Join(dir, "gen", "openapi.yaml"))
	res := eval[string](b, fmt.Sprintf(`dfPage.send("run", {argv: ["--json", "gen", "all"], guard: %q}).then((r) => JSON.stringify({exit: r.exit, out: r.stdout}))`, dry))
	assert.Contains(t, res, `"exit":5`)
	assert.Contains(t, res, "gen.changed_since_dry_run")
	genAfter, _ := os.ReadFile(filepath.Join(dir, "gen", "openapi.yaml"))
	assert.Equal(t, string(genBefore), string(genAfter), "nothing generated over the edit")
	assert.Contains(t, readDisk(t, dir, ctxFile), "Edited during the dry run.", "the outside edit stays")
	// A write the page aimed at what it showed is refused the same way.
	shown := eval[string](b, `dfPage.session.S.snap.stamp`)
	res = eval[string](b, fmt.Sprintf(`dfPage.send("run", {argv: ["--json", "context", "edit", "Ordering", "--description", "From the stale page"], guard: %q, guardShown: true}).then((r) => JSON.stringify({exit: r.exit, out: r.stdout}))`, shown))
	assert.Contains(t, res, "page.changed_since_shown")
	assert.Contains(t, readDisk(t, dir, ctxFile), "Edited during the dry run.")

	// Another writer holds the project's write lease (another browser, a
	// second profile: no Web Lock between them): the page's command waits
	// for it (its load: filesapi's bound) and is refused files.busy (exit
	// 5) with the doc's message; nothing is written.
	id := strings.TrimPrefix(key, "disk:")
	lease := s.files(t, "POST", id+"/begin", map[string]any{"stamp": s.files(t, "GET", id+"/stamp", nil)["stamp"]})["lease"]
	require.NotEmpty(t, lease)
	busy := b.runLong(`context edit Ordering --description 'While another browser writes.' --json`, 40*time.Second)
	assert.Equal(t, 5, busy.Exit, busy.Stdout)
	assert.Contains(t, busy.Stdout, `"files.busy"`, "the load waited for the lease, then was refused")
	assert.Contains(t, busy.Stdout, "another command (another tab or browser) is writing this project")
	assert.NotContains(t, readDisk(t, dir, ctxFile), "While another browser writes.")
	s.files(t, "POST", id+"/end", map[string]any{"lease": lease})
	ok(t, b.run(`context edit Ordering --description 'After it let go.'`))
	assert.Contains(t, readDisk(t, dir, ctxFile), "After it let go.")
}

// runLong is run with a longer bound: a load waits for another writer's
// lease (filesapi's bound) before it is refused.
func (b tab) runLong(line string, timeout time.Duration) entry {
	b.t.Helper()
	n := eval[int](b, `dfPage.entries.length`)
	b.do(chromedp.SetValue(chromedp.ID("cmd"), line), chromedp.Click(chromedp.ID("run")))
	poll[bool](b, fmt.Sprintf(`dfPage.entries.length > %d && dfPage.busy === 0`, n), timeout)
	var e entry
	require.NoError(b.t, json.Unmarshal([]byte(eval[string](b, fmt.Sprintf(`JSON.stringify(dfPage.entries[%d])`, n))), &e))
	return e
}

// files calls the files API as another client would (the test process:
// another browser), with the launch's token; it returns the envelope's data.
func (s diskSession) files(t *testing.T, method, route string, body map[string]any) map[string]any {
	t.Helper()
	var rd *bytes.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		require.NoError(t, err)
		rd = bytes.NewReader(raw)
	} else {
		rd = bytes.NewReader(nil)
	}
	req, err := http.NewRequest(method, strings.TrimSuffix(s.base, "/")+"/api/files/"+route, rd)
	require.NoError(t, err)
	req.Header.Set("X-Domainforge-Token", s.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	var env struct {
		OK   bool           `json:"ok"`
		Data map[string]any `json:"data"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&env))
	require.True(t, env.OK, "%s %s: %d", method, route, resp.StatusCode)
	return env.Data
}

// Two tabs of one browser: the second opens the disk project read-only
// (its writes refused, the files unchanged) and turns writable when the
// first lets go of it. A tab without the token says how to get one and
// sends no files API request.
func TestBrowser_DiskTwoTabsAndNoToken(t *testing.T) {
	t.Parallel()
	s := newDiskSession(t, 1)
	dir := s.dirs[0]
	one := s.open(t, nil, "", true)
	key := one.diskKey("Checkout")
	one.openDisk(key)
	require.True(t, eval[bool](one, `dfPage.writable`))

	two := s.open(t, one.ctx, "", true)
	two.openDisk(key)
	poll[bool](two, `!dfPage.writable && !document.getElementById("lock-state").hidden && document.getElementById("notice").textContent.includes("another tab")`, wait)
	assert.Contains(t, eval[string](two, `document.getElementById("notice").textContent`), "Checkout")
	before := readDisk(t, dir, ctxFile)
	refused := two.run("context edit Ordering --description 'From the second tab.'")
	assert.Equal(t, 5, refused.Exit, refused.Stdout+refused.Stderr)
	assert.Contains(t, refused.Stderr, "Checkout")
	assert.NotContains(t, refused.Stderr, "/disk/")
	assert.Equal(t, before, readDisk(t, dir, ctxFile))
	ok(t, two.run("context show Ordering --json"))
	// The first tab's [3] row, seen from the second, says another tab has it.
	two.projectsWS()
	two.pkeys("3")
	poll[bool](two, fmt.Sprintf(`document.querySelector('#l-disk li[data-disk=%q]').textContent.includes("open")`, key), wait)

	// The first tab lets go (it opens a project in this browser): the second
	// turns writable, and its writes land on disk.
	one.create("elsewhere")
	poll[bool](two, `dfPage.writable && document.getElementById("lock-state").hidden && dfPage.busy === 0`, wait)
	two.idle()
	ok(t, two.run("context edit Ordering --description 'From the second tab, now writable.'"))
	assert.Contains(t, readDisk(t, dir, ctxFile), "From the second tab, now writable.")

	// The first tab opens it again (read-only now, waiting); the project
	// stops being one on disk (domainforge.yaml gone); the second lets go:
	// the first is never turned writable on it, it closes with a notice.
	one.openDisk(key)
	poll[bool](one, `!dfPage.writable && document.getElementById("notice").textContent.includes("another tab")`, wait)
	yaml := filepath.Join(dir, "domainforge.yaml")
	data, err := os.ReadFile(yaml)
	require.NoError(t, err)
	require.NoError(t, os.Remove(yaml))
	eval[bool](two, `dfPage.send("close").then((r) => r.ok)`)
	poll[bool](one, `dfPage.project === "" && !dfPage.writable && document.getElementById("notice").textContent.includes("no domainforge.yaml any more")`, wait)
	assert.NotContains(t, eval[string](one, `document.getElementById("notice").textContent`), dir)
	require.NoError(t, os.WriteFile(yaml, data, 0o644))

	// A tab with no token (no #t=, a fresh session storage): the panel
	// says to open the URL serve printed, and no files API call went out.
	three := s.open(t, one.ctx, "?dftest", false)
	assert.False(t, eval[bool](three, `dfPage.diskToken`))
	three.projectsWS()
	three.pkeys("3")
	assert.Contains(t, eval[string](three, `document.getElementById("disk-empty").textContent`), "open the URL it prints")
	assert.Equal(t, 0, eval[int](three, `dfPage.send("testDiskCalls").then((r) => r.ok ? r.calls : -1)`))
	assert.Equal(t, 0, three.diskFetches(), "no files API fetch from the worker: disk.js's or the engine's")
	assert.Empty(t, eval[[]string](three, `dfPage.disk.map((p) => p.key)`))
	// Opening a disk project by its key anyway is refused, still with no call.
	r := eval[string](three, fmt.Sprintf(`dfPage.send("open", {project: %q}).then((r) => r.ok ? "ok" : r.error)`, key))
	assert.Contains(t, r, "no files token")
	// A command run as if it were open: the engine sends nothing either.
	ok(t, three.run("version"))
	assert.Equal(t, 0, eval[int](three, `dfPage.send("testDiskCalls").then((r) => r.ok ? r.calls : -1)`))
	assert.Equal(t, 0, three.diskFetches(), "no files API fetch from the worker: disk.js's or the engine's")
}
