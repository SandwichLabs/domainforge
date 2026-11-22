//go:build browser

package playground

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The worker's test pauses (worker.js pause, on only with ?dftest) hold a
// request between two of its awaits, so a test can do there what another
// tab, or a tab closing, can: the interleavings docs/specs/OpfsProjects.tla
// found, made deterministic.

// testTab opens a tab whose worker has the test pauses on; parent nil is
// the session's browser, else a tab of it (a second tab).
func (s session) testTab(t *testing.T, parent context.Context) tab {
	t.Helper()
	if parent == nil {
		parent = s.actx
	}
	b := s.tab(t, parent)
	b.load(s.url + "?dftest")
	return b
}

// arm arms a pause point; await waits until the worker is held there;
// resume lets it go on.
func (b tab) arm(point string) {
	b.t.Helper()
	require.True(b.t, eval[bool](b, fmt.Sprintf(`dfPage.send("testArm", {point: %q}).then((r) => r.ok)`, point)))
}

func (b tab) await(point string) {
	b.t.Helper()
	require.True(b.t, eval[bool](b, fmt.Sprintf(`dfPage.send("testWait", {point: %q}).then((r) => r.ok)`, point)))
}

func (b tab) resume(point string) {
	b.t.Helper()
	require.True(b.t, eval[bool](b, fmt.Sprintf(`dfPage.send("testResume", {point: %q}).then((r) => r.ok)`, point)))
}

// pending starts a worker request without waiting: window.__p[key] holds
// its reply's promise, settled by settle.
func (b tab) pending(key, expr string) {
	b.t.Helper()
	require.True(b.t, eval[bool](b, fmt.Sprintf(`(() => { window.__p = window.__p || {}; window.__p[%q] = %s; return true })()`, key, expr)))
}

func (b tab) settle(key string) string {
	b.t.Helper()
	return eval[string](b, fmt.Sprintf(`window.__p[%q].then((r) => r.ok ? "ok" : String(r.error || ""))`, key))
}

// cutShort makes src look like a remove cut short: the marker in, and
// (files) a file gone.
func (b tab) cutShort(src string, files bool) {
	b.t.Helper()
	b.plant(src, ".domainforge-import", []byte("removing\n"))
	if files {
		require.True(b.t, opfs[bool](b, fmt.Sprintf(`await (await (await root.getDirectoryHandle("projects")).getDirectoryHandle(%q)).removeEntry("glossary.yaml"); return true;`, src)))
	}
}

// A duplicate's source marked by a remove cut short after the handler's
// check: under the source's lock (no tab holds it) the kind is looked at
// again, and the duplicate is refused rather than copying what was left.
func TestBrowser_ProjectsDuplicateOfSourceRemovedUnderCheck(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	b := s.testTab(t, nil)
	b.create("src")
	b.create("main")
	b.arm("consistent.taken")
	b.pending("dup", `dfPage.send("duplicate", {source: "src", dest: "copy"})`)
	b.await("consistent.taken")
	b.cutShort("src", true)
	b.resume("consistent.taken")
	got := b.settle("dup")
	assert.Contains(t, got, "src is not a finished project", "refused, not copied")
	assert.NotContains(t, b.opfsList(), "copy", "no copy is left")
}

// The same through the signature path (another tab holds the source's
// lock: here the page itself): the look between the two signatures
// refuses it, where a retry would have read the marked directory stably.
func TestBrowser_ProjectsDuplicateOfSourceRemovedUnderSignature(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	b := s.testTab(t, nil)
	b.create("src")
	b.create("main")
	require.True(t, eval[bool](b, `new Promise((held) => { navigator.locks.request("domainforge:project:src", () => new Promise((r) => { window.__unlock = r; held(true); })); })`))
	b.arm("consistent.signed")
	b.pending("dup", `dfPage.send("duplicate", {source: "src", dest: "copy"})`)
	b.await("consistent.signed")
	b.cutShort("src", true)
	b.resume("consistent.signed")
	got := b.settle("dup")
	eval[bool](b, `(() => { window.__unlock(); return true })()`)
	assert.Contains(t, got, "src is not a finished project", "refused, not copied")
	assert.NotContains(t, b.opfsList(), "copy", "no copy is left")
}

// A rename of a project this tab has not open, its directory marked by a
// remove cut short after the handler's check and before the old lock was
// taken: the marker alone changes nothing the form's identity sees (stat
// leaves the marker out), so only the look under the lock refuses it;
// before V1 the rename copied the directory being removed as a project.
func TestBrowser_ProjectsRenameOfDirectoryMarkedUnderCheck(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	b := s.testTab(t, nil)
	b.create("src")
	b.create("main")
	ident := eval[string](b, `dfPage.send("ident", {project: "src"}).then((r) => r.ident)`)
	b.arm("rename.taken")
	b.pending("ren", fmt.Sprintf(`dfPage.send("rename", {project: "src", to: "dst", ident: %q})`, ident))
	b.await("rename.taken")
	b.cutShort("src", false)
	b.resume("rename.taken")
	got := b.settle("ren")
	assert.Contains(t, got, "src is not a finished project", "refused")
	list := b.opfsList()
	assert.NotContains(t, list, "dst", "nothing copied")
	assert.Contains(t, list, "src", "the marked directory is left for list to remove")
}

// A read of a project another tab is writing, while that write is paused
// between two of its OPFS calls (the first file written, the old ones not
// yet removed): the writer's sentinel makes the reader retry, so it never
// returns a mixed copy; once the write is done, the copy is one state.
func TestBrowser_ProjectsDuplicateDuringAPausedWrite(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	a := s.testTab(t, nil)
	a.create("p")
	ok(t, a.run("context add Billing --description 'Bills and invoices.'"))
	b := s.tab(t, a.ctx)
	a.arm("write.first")
	a.pending("ren", `dfPage.send("run", {argv: ["context", "rename", "Billing", "Invoicing", "--json"]}).then((r) => ({ok: r.exit === 0, error: r.stdout + r.stderr}))`)
	a.await("write.first")
	during := eval[string](b, `dfPage.send("duplicate", {source: "p", dest: "during"}).then((r) => r.ok ? "ok" : String(r.error || ""))`)
	assert.Contains(t, during, "being written in another tab", "retried, then refused: never a mixed copy")
	assert.NotContains(t, b.opfsList(), "during")
	a.resume("write.first")
	require.Equal(t, "ok", a.settle("ren"))
	require.Equal(t, "ok", eval[string](b, `dfPage.send("duplicate", {source: "p", dest: "after"}).then((r) => r.ok ? "ok" : String(r.error || ""))`))
	dirs := opfs[[]string](b, `const out = []; for await (const [n] of (await (await (await root.getDirectoryHandle("projects")).getDirectoryHandle("after")).getDirectoryHandle("contexts")).entries()) out.push(n); return out.sort();`)
	assert.Equal(t, []string{"invoicing"}, dirs, "one state of p")
	assert.False(t, opfs[bool](b, `try { await (await (await root.getDirectoryHandle("projects")).getDirectoryHandle("p")).getFileHandle(".domainforge-writing"); return true; } catch { return false; }`), "the sentinel goes with the run")
}

// A remove of the open project that fails part way (a file in it held
// open) leaves it marked: the tab closes it rather than stay writable on a
// directory that is no finished project.
func TestBrowser_ProjectsRemoveOfOpenProjectCutShort(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	b := s.tab(t, nil)
	b.create("gone")
	require.True(t, opfs[bool](b, `const d = await (await root.getDirectoryHandle("projects")).getDirectoryHandle("gone");
		window.__w = await (await d.getFileHandle("zz-held", {create: true})).createWritable(); return true;`))
	got := eval[string](b, `dfPage.send("remove", {project: "gone"}).then((r) => r.ok ? "removed" : String(r.error || ""))`)
	assert.Contains(t, got, "could not be removed")
	assert.Equal(t, ":false", eval[string](b, `dfPage.send("status").then((r) => r.project + ":" + r.writable)`), "the worker closed it")
	left := opfs[[]string](b, `const out = []; for await (const [n] of (await (await root.getDirectoryHandle("projects")).getDirectoryHandle("gone")).entries()) out.push(n); return out.sort();`)
	assert.Contains(t, left, ".domainforge-import", "marked: no finished project")
	eval[bool](b, `window.__w.abort().then(() => true)`)
	eval[bool](b, `(() => { dfPage.bridge.onstatus({type: "status", projects: "changed"}); return true })()`)
	poll[bool](b, `!JSON.stringify(dfPage.incomplete).includes("gone") && !dfPage.projects.includes("gone")`, wait)
	poll[bool](b, `navigator.storage.getDirectory().then((r) => r.getDirectoryHandle("projects")).then(async (p) => { for await (const [n] of p.entries()) if (n === "gone") return false; return true; })`, wait)
}
