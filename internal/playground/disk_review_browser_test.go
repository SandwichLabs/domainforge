//go:build browser

package playground

// Disk projects in the page, the review's cases (PR #86): a serve that
// stalls mid-body, a first load that fails and is retried, the stamp's
// quiet reload under a running rule test and an open form, the key never
// in the Log, p→q→p with a late stamp reply, and sessionStorage that
// throws.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// later starts expr (a promise) and keeps its settled value, JSON, in
// window.__later[key]; got polls for it.
func (b tab) later(key, expr string) {
	b.t.Helper()
	require.True(b.t, eval[bool](b, fmt.Sprintf(`(() => { window.__later = window.__later || {}; delete window.__later[%q]; Promise.resolve(%s).then((r) => { window.__later[%q] = JSON.stringify(r); }, (e) => { window.__later[%q] = JSON.stringify({thrown: String(e)}); }); return true })()`, key, expr, key, key)))
}

func (b tab) got(key string, within time.Duration) string {
	b.t.Helper()
	poll[bool](b, fmt.Sprintf(`!!(window.__later && window.__later[%q] !== undefined)`, key), within)
	return eval[string](b, fmt.Sprintf(`window.__later[%q]`, key))
}

// diskCalls is the worker's count of files API fetches (disk.js's and
// the engine's).
func (b tab) diskFetches() int {
	b.t.Helper()
	return eval[int](b, `dfPage.send("testDiskCalls").then((r) => r.ok ? r.fetches : -1)`)
}

// A serve that sends a reply's headers and the start of its body, then
// nothing: the worker's own call fails at its deadline (which runs to the
// body's last byte) with the timeout's message, and the worker's queue
// goes on: the next command runs, in this browser too. The Projects
// workspace's sizes never download the tree.
func TestBrowser_DiskStalledServe(t *testing.T) {
	t.Parallel()
	s := newDiskSession(t, 1)
	b := s.open(t, nil, "?dftest", true)
	key := b.diskKey("Checkout")
	b.openDisk(key)

	// sizes: GET /{id}/sizes, never a tree.
	trees, sizes := s.proxy.count("tree"), s.proxy.count("sizes")
	raw := eval[string](b, fmt.Sprintf(`dfPage.send("files", {sizes: true, project: %q}).then((r) => JSON.stringify(r))`, key))
	var sz struct {
		OK    bool `json:"ok"`
		Files []struct {
			Path string `json:"path"`
			Size int    `json:"size"`
		} `json:"files"`
	}
	require.NoError(t, json.Unmarshal([]byte(raw), &sz))
	require.True(t, sz.OK, raw)
	assert.NotEmpty(t, sz.Files)
	assert.Equal(t, trees, s.proxy.count("tree"), "sizes download no tree")
	assert.Equal(t, sizes+1, s.proxy.count("sizes"))

	// The counter sees the engine's fetches too (its Load's tree), not only
	// disk.js's.
	fc := eval[string](b, `dfPage.send("testDiskCalls").then((r) => JSON.stringify([r.calls, r.fetches]))`)
	var cf [2]int
	require.NoError(t, json.Unmarshal([]byte(fc), &cf))
	assert.Greater(t, cf[1], cf[0], "the engine's fetches are counted: %s", fc)

	// A redirect is refused (redirect: "error"), never followed.
	s.proxy.answer("/stamp", 1, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/api/files/", http.StatusFound)
	})
	st := eval[string](b, fmt.Sprintf(`dfPage.send("stamp", {project: %q}).then((r) => JSON.stringify(r))`, key))
	assert.Contains(t, st, `"ok":false`)
	assert.Contains(t, st, `"code":"files.unavailable"`, st)
	// A reply listing more files than a tree may hold is refused.
	s.proxy.answer("/sizes", 1, func(w http.ResponseWriter, _ *http.Request) {
		var sb strings.Builder
		sb.WriteString(`{"ok":true,"data":{"files":[`)
		for i := range 10001 {
			if i > 0 {
				sb.WriteByte(',')
			}
			fmt.Fprintf(&sb, `{"path":"f%d","size":1}`, i)
		}
		sb.WriteString(`]},"problems":[],"next":[]}`)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(sb.String()))
	})
	many := eval[string](b, fmt.Sprintf(`dfPage.send("files", {sizes: true, project: %q}).then((r) => JSON.stringify(r))`, key))
	assert.Contains(t, many, "over 10000 files", many)

	require.True(t, eval[bool](b, `dfPage.send("testDiskTimeout", {ms: 2000}).then((r) => r.ok)`))
	s.proxy.stallOn("/tree")
	b.later("files", `dfPage.send("files")`)
	res := b.got("files", wait)
	assert.Contains(t, res, "did not answer within 2 s", res)
	assert.Contains(t, res, `"ok":false`)
	s.proxy.stallOn("")

	// The queue goes on: a command, then a project in this browser.
	ok(t, b.run("version"))
	b.create("after")
	ok(t, b.run("context add Billing"))
}

// The first load fails (another browser holds the write lease: files.busy
// after the tree's wait); once it lets go, the window's focus loads the
// project, without the "changed on disk" notice.
func TestBrowser_DiskFailedLoadRetried(t *testing.T) {
	t.Parallel()
	s := newDiskSession(t, 1)
	b := s.open(t, nil, "", true)
	key := b.diskKey("Checkout")
	// The first load's tree is answered files.busy, as serve answers one
	// that waited out another browser's lease.
	s.proxy.answer("/tree", 1, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Domainforge-Exit", "5")
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"ok":false,"data":null,"problems":[{"code":"files.busy","severity":"error","message":"another command (another tab or browser) is writing this project","hint":"run the command again"}],"next":[]}`))
	})
	b.openDisk(key)
	failed := eval[string](b, `JSON.stringify(dfPage.session.S.snap.failed)`)
	require.Contains(t, failed, "another command (another tab or browser) is writing this project", "the load met the lease")
	assert.Empty(t, eval[string](b, `dfPage.session.S.snap.diskStamp`))

	b.focusWindow()
	poll[bool](b, `!dfPage.session.S.snap.failed && dfPage.session.S.snap.doc.contexts.length > 0 && dfPage.busy === 0`, wait)
	assert.NotEmpty(t, eval[string](b, `dfPage.session.S.snap.diskStamp`))
	assert.Equal(t, 0, b.stamps().Notices, "a retry is no change on disk")
	assert.Equal(t, 1, b.stamps().Reloads)
}

// The stamp's quiet reload, landed for real (an outside edit, then focus),
// interrupts nothing: a rule test running in the worker completes with its
// result shown, and a form open over it keeps what was typed and submits.
func TestBrowser_DiskQuietReloadKeepsWork(t *testing.T) {
	t.Parallel()
	s := newDiskSession(t, 1)
	dir := s.dirs[0]
	b := s.open(t, nil, "?dftest", true)
	key := b.diskKey("Checkout")
	b.openDisk(key)
	b.rules()
	b.toSet("Ordering.Order")
	b.toRule("R-001")
	b.rsettled()

	// A rule test held in the worker; an outside edit; focus.
	b.arm("run.held:rule report")
	b.press("t")
	b.await("run.held:rule report")
	require.True(t, eval[bool](b, `dfPage.rules.state.run && dfPage.rules.state.run.running`), "the test is running")
	editOutside(t, dir, ctxFile, "Taking and tracking customer orders.", "Edited during a rule test.")
	before := b.stamps()
	eval[bool](b, `(() => { window.dispatchEvent(new Event("focus")); return true })()`)
	poll[bool](b, fmt.Sprintf(`dfPage.stamps.reloads > %d`, before.Reloads), wait)
	b.resume("run.held:rule report")
	poll[bool](b, fmt.Sprintf(`dfPage.stamps.notices > %d && dfPage.busy === 0`, before.Notices), wait)
	b.rsettled()
	st := b.rw()
	require.NotNil(t, st.Run, "the rule test completed, for the snapshot shown (toast %q)", st.Toast)
	assert.False(t, st.Run.Running)
	assert.Equal(t, 2, st.Run.Passed, "%+v", st.Run)
	assert.Contains(t, eval[string](b, `JSON.stringify(dfPage.session.S.snap.doc.contexts.find((c) => c.name === "Ordering"))`), "Edited during a rule test.")

	// A form open, typed into; an outside edit; focus: the reload lands
	// under it, the form keeps its text and its submit writes over the new
	// state.
	b.rkeys("2", "e")
	b.dialog("Edit rule R-001 of Ordering.Order")
	b.typeIn("message", "Typed before the reload", true)
	editOutside(t, dir, ctxFile, "Edited during a rule test.", "Edited under a form.")
	before = b.stamps()
	gen := b.snapGen()
	eval[bool](b, `(() => { window.dispatchEvent(new Event("focus")); return true })()`)
	poll[bool](b, fmt.Sprintf(`dfPage.stamps.notices > %d && dfPage.busy === 0`, before.Notices), wait)
	assert.Greater(t, b.snapGen(), gen, "the reload landed")
	b.dialog("Edit rule R-001 of Ordering.Order")
	assert.Equal(t, "Typed before the reload", eval[string](b, `document.querySelector("dialog[open] [name=message]").value`))
	b.submitted()
	b.rsettled()
	assert.Contains(t, readDisk(t, dir, "contexts/ordering/objects/order.yaml"), "Typed before the reload")
	assert.Contains(t, readDisk(t, dir, ctxFile), "Edited under a form.", "the outside edit stays")
}

// A request the worker refuses as made for another project (the page sent
// it before a switch it had not seen land) names the disk project by its
// name in the Log, never its key; nor does anything the page shows carry
// the id or the token.
func TestBrowser_DiskKeyNeverShown(t *testing.T) {
	t.Parallel()
	s := newDiskSession(t, 1)
	b := s.open(t, nil, "?dftest", true)
	key := b.diskKey("Checkout")
	id := strings.TrimPrefix(key, "disk:")
	b.create("other")
	b.openDisk(key)

	// A run held in the worker; behind it an open of "other" (a switch the
	// page has not seen) and the command bar's run, sent for the disk
	// project: refused project.switched.
	b.arm("run.held:version")
	b.pending("held", `dfPage.send("run", {argv: ["version"]})`)
	b.await("run.held:version")
	b.pending("open", `dfPage.send("open", {project: "other"})`)
	n := eval[int](b, `dfPage.entries.length`)
	b.do(chromedp.SetValue(chromedp.ID("cmd"), "context list"), chromedp.Click(chromedp.ID("run")))
	poll[bool](b, `!!dfPage.running`, wait) // the bar's run is sent, behind the open
	b.resume("run.held:version")
	poll[bool](b, fmt.Sprintf(`dfPage.entries.length > %d && dfPage.busy === 0`, n), wait)
	var e entry
	require.NoError(t, json.Unmarshal([]byte(eval[string](b, fmt.Sprintf(`JSON.stringify(dfPage.entries[%d])`, n))), &e))
	assert.Equal(t, 5, e.Exit, "%+v", e)
	assert.Contains(t, e.Stdout+e.Stderr, "this request was for project Checkout")
	b.idle()

	log := eval[string](b, `JSON.stringify(dfPage.entries)`)
	assert.NotContains(t, log, id, "the Log never shows a disk project's id")
	assert.NotContains(t, log, s.token)
	for _, text := range []string{eval[string](b, `document.body.innerText`), eval[string](b, `document.body.textContent`), eval[string](b, `document.title`), eval[string](b, `location.href`)} {
		assert.NotContains(t, text, id)
		assert.NotContains(t, text, s.token)
	}
}

// p, q, then p again with the stamp's reply for the first p held in the
// worker until p is open again: the snapshot moved on (S.gen), so the late
// reply, whose stamp is neither snapshot's, is dropped: no reload, no
// notice, and the snapshot shown is the newest.
func TestBrowser_DiskLateStampAfterPQP(t *testing.T) {
	t.Parallel()
	s := newDiskSession(t, 1)
	dir := s.dirs[0]
	b := s.open(t, nil, "?dftest", true)
	key := b.diskKey("Checkout")
	b.create("other")
	b.openDisk(key)

	editOutside(t, dir, ctxFile, "Taking and tracking customer orders.", "Edited before the held reply.")
	b.arm("stamp.reply")
	eval[bool](b, `(() => { window.dispatchEvent(new Event("focus")); return true })()`)
	b.await("stamp.reply")
	before := b.stamps()
	b.do(chromedp.Click(chromedp.ID("project-button")))
	openOther := `#project-list li[data-project="other"] button[data-action=open]`
	poll[bool](b, `document.getElementById("projects").open && !!document.querySelector('`+openOther+`')`, wait)
	b.do(chromedp.Click(chromedp.CSS(openOther)))
	poll[bool](b, `dfPage.project === "other" && !dfPage.switching && !!dfPage.session.S.snap && !dfPage.session.loading`, wait)
	editOutside(t, dir, ctxFile, "Edited before the held reply.", "Edited while q was open.")
	// p again, through the picker (the held check keeps dfPage.busy up).
	b.do(chromedp.Click(chromedp.ID("project-button")))
	openP := fmt.Sprintf(`#disk-list li[data-disk=%q] button[data-action=open]`, key)
	poll[bool](b, fmt.Sprintf(`document.getElementById("projects").open && !!document.querySelector(%q)`, openP), wait)
	b.do(chromedp.Click(chromedp.CSS(openP)))
	poll[bool](b, fmt.Sprintf(`dfPage.project === %q && !dfPage.switching && !!dfPage.session.S.snap && !dfPage.session.loading`, key), wait)
	gen := b.snapGen()
	b.resume("stamp.reply")
	poll[bool](b, `dfPage.busy === 0`, wait)
	b.idle()
	after := b.stamps()
	assert.Equal(t, before.Reloads, after.Reloads, "the late reply reloads nothing")
	assert.Equal(t, before.Notices, after.Notices)
	assert.Equal(t, gen, b.snapGen())
	assert.Contains(t, eval[string](b, `JSON.stringify(dfPage.session.S.snap.doc.contexts.find((c) => c.name === "Ordering"))`), "Edited while q was open.")
}

// sessionStorage that throws (blocked storage): the token still works for
// this load and leaves the address bar; a reload, with nothing stored,
// has none, and sends nothing.
func TestBrowser_DiskSessionStorageThrows(t *testing.T) {
	t.Parallel()
	s := newDiskSession(t, 1)
	ctx, cancel := chromedp.NewContext(s.actx)
	t.Cleanup(cancel)
	ctx, cancelT := context.WithTimeout(ctx, 4*time.Minute)
	t.Cleanup(cancelT)
	b := tab{t, ctx}
	_, err := chromedp.Call(ctx, page.AddScriptToEvaluateOnNewDocument, page.AddScriptToEvaluateOnNewDocumentParams{Source: `(() => {
		const boom = () => { throw new DOMException("blocked", "SecurityError"); };
		Object.defineProperty(window, "sessionStorage", { configurable: true, get: boom });
	})()`})
	require.NoError(t, err)
	b.load(s.base + "?dftest#t=" + s.token)
	assert.NotContains(t, eval[string](b, `location.href`), "#t=", "the token leaves the address bar")
	assert.True(t, eval[bool](b, `dfPage.diskToken`))
	key := b.diskKey("Checkout")
	b.openDisk(key)
	ok(t, b.run("context show Ordering --json"))
	assert.NotContains(t, eval[string](b, `document.body.innerText`), s.token)

	b.load(s.base + "?dftest")
	assert.False(t, eval[bool](b, `dfPage.diskToken`), "nothing was stored: a reload has no token")
	assert.Equal(t, 0, b.diskFetches(), "and sends no files API request")
}
