//go:build browser

package playground

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A read of a project another tab is writing is never torn: one tab loops
// context renames (each moves a directory: new files written, old ones
// removed), the other exports it (as another project, then as its own
// read-only open project) and duplicates it. Every success holds one
// state: never both directories. Refusals ("being written") are fine.
func TestBrowser_ProjectsNoTornReads(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.create("other")
	one.create("torn")
	ok(t, one.run("context add Ordering"))
	for _, o := range []string{"Order", "Line", "Cart", "Payment"} {
		ok(t, one.run("object add Ordering."+o+" --kind entity"))
	}
	two := s.tab(t, one.ctx)
	poll[bool](two, `dfPage.project === "torn" && !dfPage.writable && dfPage.busy === 0`, wait)
	require.Equal(t, "", eval[string](two, `dfPage.send("open", {project: "other"}).then(r => r.ok ? "" : r.error)`))
	// one: rename Ordering <-> Sales in a loop until told to stop.
	start := func() {
		eval[bool](one, `(() => {
			window.__stop = false;
			window.__loop = (async () => {
				let a = "Ordering", b = "Sales", n = 0;
				while (!window.__stop) {
					const r = await dfPage.send("run", {argv: ["--json", "rename", a, b]});
					if (r.exit === 0) { [a, b] = [b, a]; n++; }
					await new Promise((r) => setTimeout(r, 15));
				}
				return n;
			})();
			return true;
		})()`)
	}
	stop := func() int {
		return eval[int](one, `(async () => { window.__stop = true; return await window.__loop; })()`)
	}
	const tornJS = `(files) => files.some(f => f.startsWith("contexts/ordering/")) && files.some(f => f.startsWith("contexts/sales/"))`
	start()
	exp := eval[map[string]int](two, `(async () => {
		const torn = `+tornJS+`;
		const out = {ok: 0, torn: 0, refused: 0};
		for (let i = 0; i < 30; i++) {
			const r = await dfPage.send("export", {project: "torn", expect: "other"});
			if (!r.ok) { out.refused++; continue; }
			out.ok++;
			if (torn(r.files)) out.torn++;
		}
		return out;
	})()`)
	dup := eval[map[string]int](two, `(async () => {
		const torn = `+tornJS+`;
		const out = {ok: 0, torn: 0, refused: 0};
		for (let i = 0; i < 8; i++) {
			const r = await dfPage.send("duplicate", {source: "torn", dest: "copy" + i});
			if (!r.ok) { out.refused++; window.__why = r.error || (r.run && r.run.stdout); continue; }
			out.ok++;
			const f = await dfPage.send("files", {project: "copy" + i, sizes: true});
			if (torn(f.files.map(x => x.path))) out.torn++;
			await dfPage.send("remove", {project: "copy" + i});
		}
		return out;
	})()`)
	n := stop()
	t.Logf("a refusal: %s", eval[string](two, `String(window.__why || "")`))
	t.Logf("renames %d, export %v, duplicate %v", n, exp, dup)
	assert.Zero(t, exp["torn"], "no torn export")
	assert.Zero(t, dup["torn"], "no torn duplicate")
	assert.Greater(t, n, 5, "the writer ran")
	assert.Positive(t, exp["ok"]+dup["ok"], "some reads succeed between the writes")

	// The read-only tab's export of its own open project.
	require.Equal(t, "", eval[string](two, `dfPage.send("open", {project: "torn"}).then(r => r.ok && !r.writable ? "" : (r.error || "writable"))`))
	start()
	ro := eval[map[string]int](two, `(async () => {
		const torn = `+tornJS+`;
		const out = {ok: 0, torn: 0, refused: 0};
		for (let i = 0; i < 30; i++) {
			const r = await dfPage.send("export", {expect: "torn"});
			if (!r.ok) { out.refused++; continue; }
			out.ok++;
			if (torn(r.files)) out.torn++;
		}
		return out;
	})()`)
	stop()
	t.Logf("read-only export %v", ro)
	assert.Zero(t, ro["torn"], "no torn export from the read-only tab")
}

// A rename's record is dropped once the name is a project again: p is
// renamed to q, p is made again, and when p is then removed, the tab that
// waited on it says removed, not "renamed to q".
func TestBrowser_ProjectsStaleRenameRecord(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.create("other")
	two := s.tab(t, one.ctx) // other, read-only
	poll[bool](two, `dfPage.project === "other" && dfPage.busy === 0`, wait)
	one.create("p")
	require.Equal(t, "", eval[string](one, `dfPage.send("rename", {project: "p", to: "q"}).then(r => r.ok ? "" : r.error)`))
	poll[bool](two, `dfPage.projects.includes("q")`, wait)
	one.create("p")
	poll[bool](two, `dfPage.projects.includes("p")`, wait)
	require.Equal(t, "", eval[string](two, `dfPage.send("open", {project: "p"}).then(r => r.ok && !r.writable ? "" : (r.error || "writable"))`))
	eval[bool](two, `(() => { dfPage.bridge.onstatus({type: "status", project: "p", writable: false}); return true })()`)
	require.Equal(t, "", eval[string](one, `dfPage.send("remove", {project: "p"}).then(r => r.ok ? "" : r.error)`))
	poll[bool](two, `dfPage.project === "" && dfPage.busy === 0`, wait)
	text := eval[string](two, `document.getElementById("notice-text").textContent`)
	assert.Contains(t, text, "p was removed in another tab")
	assert.NotContains(t, text, "renamed")
}

// A rename record that arrives late, after the waiting tab opened a later
// project of the same name (a channel gives no time bound: here the page
// posts it then), is not this project's: when p is removed, the tab says
// removed, not "renamed to q" (the record names the hash of the renamed
// project's domainforge.yaml; docs/specs/OpfsProjects.tla, NoWrongNotice).
func TestBrowser_ProjectsLateRenameRecord(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.create("other")
	two := s.tab(t, one.ctx) // other, read-only
	poll[bool](two, `dfPage.project === "other" && dfPage.busy === 0`, wait)
	one.create("p")
	require.Equal(t, "", eval[string](one, `dfPage.send("rename", {project: "p", to: "q"}).then(r => r.ok ? "" : r.error)`))
	one.create("p")
	poll[bool](two, `dfPage.projects.includes("p")`, wait)
	require.Equal(t, "", eval[string](two, `dfPage.send("open", {project: "p"}).then(r => r.ok && !r.writable ? "" : (r.error || "writable"))`))
	eval[bool](two, `(() => { dfPage.bridge.onstatus({type: "status", project: "p", writable: false}); return true })()`)
	// The first rename's message, late: the old p's hash is q's (a copy).
	require.True(t, opfs[bool](one, `const y = await (await (await (await root.getDirectoryHandle("projects")).getDirectoryHandle("q")).getFileHandle("domainforge.yaml")).getFile();
		const hash = [...new Uint8Array(await crypto.subtle.digest("SHA-256", await y.arrayBuffer()))].map((x) => x.toString(16).padStart(2, "0")).join("");
		const c = new BroadcastChannel("domainforge:projects"); c.postMessage({changed: false, renamed: ["p", "q"], names: ["q"], hash}); c.close();
		await new Promise((r) => setTimeout(r, 200)); return true;`))
	require.Equal(t, "", eval[string](one, `dfPage.send("remove", {project: "p"}).then(r => r.ok ? "" : r.error)`))
	poll[bool](two, `dfPage.project === "" && dfPage.busy === 0`, wait)
	text := eval[string](two, `document.getElementById("notice-text").textContent`)
	assert.Contains(t, text, "p was removed in another tab")
	assert.NotContains(t, text, "renamed")
}

// plantDir makes an OPFS project directory with these files behind the
// worker's back (a crash left it so).
func (b tab) plantDir(name string, files map[string]string) {
	b.t.Helper()
	require.True(b.t, opfs[bool](b, fmt.Sprintf(`await (await root.getDirectoryHandle("projects")).getDirectoryHandle(%q, {create: true}); return true;`, name)))
	for p, c := range files {
		b.plant(name, p, []byte(c))
	}
}

// A rename interrupted at either crash point heals on the next list: before
// the commit (the copy still marked) the copy goes; after it (the old
// directory marked) the old one goes. A directory that is no project is
// listed as incomplete, refuses open, create, rename and duplicate onto
// it with the offer to delete it, and deletes with its typed name.
func TestBrowser_ProjectsIncompleteAndCrashPoints(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	b := s.tab(t, nil)
	b.create("o1")
	b.create("o2")
	yaml := b.files()["domainforge.yaml"]
	b.create("main")
	// Before the commit: n1 is o1's marked copy.
	b.plantDir("n1", map[string]string{"domainforge.yaml": yaml, ".domainforge-import": "rename in progress\n"})
	// After the commit: o2's old directory marked, its copy n2 complete.
	b.plantDir("n2", map[string]string{"domainforge.yaml": yaml})
	b.plant("o2", ".domainforge-import", []byte("renamed to n2\n"))
	// No project: files, no domainforge.yaml.
	b.plantDir("inc", map[string]string{"contexts/x.yaml": "name: X\n"})
	b.projectsWS()
	eval[bool](b, `(() => { dfPage.bridge.onstatus({type: "status", projects: "changed"}); return true })()`) // as another tab's change asks
	poll[bool](b, `JSON.stringify(dfPage.projects) === '["main","n2","o1"]'`, wait)
	b.pjSettled()
	assert.Equal(t, []string{"inc", "main", "n2", "o1"}, b.opfsList(), "both crash points healed")
	assert.Equal(t, []string{"inc"}, eval[[]string](b, `dfPage.incomplete`))
	assert.Contains(t, b.pj().Projects, "inc", "listed")

	b.pick("inc")
	assert.Contains(t, b.pBody(), "no finished project")
	assert.Contains(t, eval[string](b, `document.getElementById("p-chips").textContent`), "incomplete")
	b.press("o")
	assert.Contains(t, b.pj().Toast, "incomplete")
	assert.Equal(t, "main", eval[string](b, `dfPage.project`))
	// Onto it: create (form and worker), rename, duplicate.
	b.press("n")
	b.dialog("New project")
	b.fill(map[string]string{"name": "inc"})
	assert.Contains(t, b.formError(), "incomplete project directory")
	b.escForm()
	assert.Contains(t, eval[string](b, `dfPage.send("create", {project: "inc"}).then(r => r.error || "made")`), "incomplete project directory")
	assert.Contains(t, eval[string](b, `dfPage.send("rename", {project: "o1", to: "inc"}).then(r => r.error || "renamed")`), "incomplete project directory")
	assert.Contains(t, eval[string](b, `dfPage.send("duplicate", {source: "o1", dest: "inc"}).then(r => r.error || "made")`), "incomplete project directory")
	assert.Equal(t, []string{"inc", "main", "n2", "o1"}, b.opfsList())
	// Delete with the typed name; then the name is free.
	b.pick("inc")
	b.press("d")
	b.dialog("Delete inc")
	b.fill(map[string]string{"confirm": "inc"})
	b.closed()
	b.pjSettled()
	assert.Equal(t, []string{"main", "n2", "o1"}, b.opfsList())
	b.press("n")
	b.dialog("New project")
	b.fill(map[string]string{"name": "inc"})
	b.closed()
	b.pjSettled()
	assert.Equal(t, "inc", eval[string](b, `dfPage.project`))
}

// Rename onto a name an unfinished import holds (its marker, no tab on
// it): the stale import goes and the rename lands; nothing of it is left.
func TestBrowser_ProjectsRenameOntoUnfinishedImport(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	b := s.tab(t, nil)
	b.create("src")
	want := b.files()
	b.create("main")
	b.plantDir("half", map[string]string{".domainforge-import": "import in progress\n", "glossary.yaml": "junk\n"})
	require.Equal(t, "", eval[string](b, `dfPage.send("rename", {project: "src", to: "half"}).then(r => r.ok ? "" : r.error)`))
	require.Equal(t, "", eval[string](b, `dfPage.send("open", {project: "half"}).then(r => r.ok ? "" : r.error)`))
	eval[bool](b, `(() => { dfPage.bridge.onstatus({type: "status", project: "half", writable: true}); return true })()`)
	b.idle()
	assert.Equal(t, want, b.files(), "only src's files")
}

// A delete or rename form acts on the project as it saw it: changed since
// it opened (a file added behind its back), the worker refuses.
func TestBrowser_ProjectsChangedSinceTheForm(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	b := s.tab(t, nil)
	b.create("victim")
	b.create("main")
	b.projectsWS()
	b.pick("victim")
	b.press("d")
	b.dialog("Delete victim")
	b.plant("victim", "contexts/new.yaml", []byte("name: New\n"))
	b.fill(map[string]string{"confirm": "victim"})
	assert.Contains(t, b.formError(), "changed since the form opened")
	b.escForm()
	b.press("r")
	b.dialog("Rename victim")
	b.plant("victim", "contexts/newer.yaml", []byte("name: Newer\n"))
	b.fill(map[string]string{"to": "renamed"})
	assert.Contains(t, b.formError(), "changed since the form opened")
	b.escForm()
	assert.Equal(t, []string{"main", "victim"}, b.opfsList())
}

// create takes the name's lock before it looks at the name: a name whose
// lock another tab holds (it is making that project) is refused, never
// opened read-only half made.
func TestBrowser_ProjectsCreateUnderLock(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.create("main")
	two := s.tab(t, one.ctx)
	eval[bool](two, `(() => { navigator.locks.request("domainforge:project:held", () => new Promise(() => {})); return true })()`)
	got := eval[string](one, `dfPage.send("create", {project: "held"}).then(r => r.ok ? "made, writable " + r.writable : r.error)`)
	assert.Contains(t, got, "open in another tab")
	assert.Equal(t, []string{"main"}, one.opfsList())
}

// Raw worker requests with hostile names are refused, and make nothing.
func TestBrowser_ProjectsHostileRequests(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	b := s.tab(t, nil)
	b.create("main")
	for _, req := range []string{
		`{type: "rename", project: "../x", to: "a"}`, `{type: "rename", project: "main", to: "../../x"}`, `{type: "rename", project: "main", to: "A"}`,
		`{type: "duplicate", source: "main", dest: "a/b"}`, `{type: "duplicate", source: "..", dest: "z"}`, `{type: "duplicate", source: "constructor", dest: "z"}`,
		`{type: "info", project: "__proto__"}`, `{type: "info", project: "constructor"}`, `{type: "files", project: "..", sizes: true}`,
		`{type: "export", project: "/etc"}`, `{type: "export", project: "constructor"}`, `{type: "remove", project: "a/b"}`,
		`{type: "ident", project: "../main"}`, `{type: "create", project: "main/x"}`, `{type: "open", project: "."}`,
	} {
		ok := eval[bool](b, `(() => { const m = `+req+`; const {type, ...rest} = m; return dfPage.send(type, rest).then(r => !!r.ok); })()`)
		assert.False(t, ok, req)
	}
	assert.Equal(t, []string{"main"}, b.opfsList())
	assert.Equal(t, []string{"projects"}, opfs[[]string](b, `const out = []; for await (const [n] of root.entries()) if (!n.startsWith(".")) out.push(n); return out.sort();`), "nothing outside projects/")
}

// A failed duplicate leaves no directory and lets go of the name's lock:
// the name can be made at once.
func TestBrowser_ProjectsFailedDuplicateCleanup(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	b := s.tab(t, nil)
	b.create("main")
	got := eval[string](b, `dfPage.send("duplicate", {source: "main", dest: "copy", name: "x".repeat(200)}).then(r => r.ok ? "made" : "refused")`)
	require.Equal(t, "refused", got)
	assert.Equal(t, []string{"main"}, b.opfsList())
	assert.Equal(t, "", eval[string](b, `navigator.locks.query().then(q => q.held.filter(l => l.name === "domainforge:project:copy").map(l => l.name).join())`), "no lock left")
	assert.Equal(t, "made", eval[string](b, `dfPage.send("create", {project: "copy"}).then(r => r.ok ? "made" : r.error)`))
}

// The last-opened map is read again before it is saved: another tab's
// entry (written while this one was open) survives this tab's open.
func TestBrowser_ProjectsOpenedMerges(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	b := s.tab(t, nil)
	b.create("a")
	b.create("b")
	eval[bool](b, `(() => { const m = JSON.parse(localStorage.getItem("domainforge.projects.opened") || "[]"); m.push(["elsewhere", "2026-01-01T00:00:00.000Z"]); localStorage.setItem("domainforge.projects.opened", JSON.stringify(m)); return true })()`)
	b.projectsWS()
	b.pick("a")
	b.pkeys("o")
	names := eval[[]string](b, `JSON.parse(localStorage.getItem("domainforge.projects.opened")).map((x) => x[0]).sort()`)
	assert.Equal(t, []string{"a", "b", "elsewhere"}, names)
}

// A rename whose old directory will not go after the commit (a file in it
// held open) is a success with a warning: the copy is the project, the old
// directory is marked, listed as incomplete, and goes once it can.
func TestBrowser_ProjectsRenamePostCommitFailure(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	b := s.tab(t, nil)
	b.create("r1")
	want := b.files()
	b.create("main")
	require.True(t, opfs[bool](b, `const d = await (await root.getDirectoryHandle("projects")).getDirectoryHandle("r1");
		window.__w = await (await d.getFileHandle("held.txt", {create: true})).createWritable(); return true;`))
	got := eval[string](b, `dfPage.send("rename", {project: "r1", to: "r2"}).then(r => r.ok ? "ok " + (r.warning || "") : "failed " + r.error)`)
	require.True(t, strings.HasPrefix(got, "ok renamed, but the old directory r1 could not be removed"), got)
	require.Equal(t, "", eval[string](b, `dfPage.send("open", {project: "r2"}).then(r => r.ok ? "" : r.error)`))
	eval[bool](b, `(() => { dfPage.bridge.onstatus({type: "status", project: "r2", writable: true}); return true })()`)
	b.idle()
	files := b.files()
	delete(files, "held.txt")
	delete(files, "held.txt.crswap") // Chrome's swap file of the open stream
	assert.Equal(t, want, files)
	eval[bool](b, `(() => { dfPage.bridge.onstatus({type: "status", projects: "changed"}); return true })()`)
	poll[bool](b, `JSON.stringify(dfPage.incomplete) === '["r1"]'`, wait)
	eval[bool](b, `window.__w.abort().then(() => true)`)
	eval[bool](b, `(() => { dfPage.bridge.onstatus({type: "status", projects: "changed"}); return true })()`)
	poll[bool](b, `JSON.stringify(dfPage.incomplete) === '[]'`, wait)
	assert.Equal(t, []string{"main", "r2"}, b.opfsList(), "the marked old directory went once it could")
}

// A remove cut short (here a file in it held open by a stream; a tab or the
// browser closing part way is the same cut) leaves a directory that reads
// as unfinished, never a project with files missing: the entries go first
// and the import marker last, since one recursive removeEntry removes them
// in whatever order the browser takes (docs/specs/OpfsProjects.tla,
// NoTornProject). The next list that can lock it removes it once it can.
func TestBrowser_ProjectsRemoveCutShort(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	b := s.tab(t, nil)
	b.create("gone")
	b.create("main")
	// Held files named to sort before and after every other entry.
	require.True(t, opfs[bool](b, `const d = await (await root.getDirectoryHandle("projects")).getDirectoryHandle("gone");
		window.__w = [];
		for (const n of ["!held", "zz-held"]) window.__w.push(await (await d.getFileHandle(n, {create: true})).createWritable());
		return true;`))
	got := eval[string](b, `dfPage.send("remove", {project: "gone"}).then(r => r.ok ? "removed" : r.error)`)
	require.NotEqual(t, "removed", got, "a held file stops the remove")
	left := opfs[[]string](b, `const d = await (await root.getDirectoryHandle("projects")).getDirectoryHandle("gone");
		const out = []; for await (const [n] of d.entries()) out.push(n); return out.sort();`)
	assert.Contains(t, left, ".domainforge-import", "the marker goes last: left %v", left)
	eval[bool](b, `(() => { dfPage.bridge.onstatus({type: "status", projects: "changed"}); return true })()`)
	poll[bool](b, `JSON.stringify(dfPage.incomplete) === '["gone"]' && !dfPage.projects.includes("gone")`, wait)
	assert.Contains(t, eval[string](b, `dfPage.send("open", {project: "gone"}).then(r => r.ok ? "opened" : r.error)`), "being imported")
	eval[bool](b, `Promise.all(window.__w.map((w) => w.abort())).then(() => true)`)
	eval[bool](b, `(() => { dfPage.bridge.onstatus({type: "status", projects: "changed"}); return true })()`)
	poll[bool](b, `JSON.stringify(dfPage.incomplete) === '[]'`, wait)
	assert.Equal(t, []string{"main"}, b.opfsList(), "the marked directory went once it could")
}

// A remove is a sequence of OPFS calls that a cut (the browser closing, an
// I/O error) can stop between any two, so the call that takes the import
// marker must take nothing else of the project: one recursive removeEntry
// of the directory with its files and the marker inside could leave
// domainforge.yaml without the marker, a project with files missing that
// the next tab opens writable (docs/specs/OpfsProjects.tla, NoTornProject,
// RemoveOrder "any"). opfs.js runs in the page here, its removeEntry calls
// recorded with what each takes along.
func TestBrowser_ProjectsRemoveMarkerLast(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	b := s.tab(t, nil)
	b.create("main")
	b.plantDir("cut", map[string]string{"domainforge.yaml": "project:\n  name: Cut\n", "contexts/a/context.yaml": "name: A\n", "glossary.yaml": "terms: []\n"})
	calls := opfs[[]string](b, `await new Promise((ok, fail) => { const s = document.createElement("script"); s.src = "opfs.js"; s.onload = ok; s.onerror = fail; document.head.append(s); });
		const proto = FileSystemDirectoryHandle.prototype, orig = proto.removeEntry, calls = [];
		proto.removeEntry = async function (name, opts) {
			const inside = [];
			try { for await (const [n] of (await this.getDirectoryHandle(name)).entries()) inside.push(n); } catch { /* a file */ }
			calls.push(this.name + "/" + name + ":" + inside.sort().join(","));
			return orig.call(this, name, opts);
		};
		try { await self.dfProjects.remove("cut"); } finally { proto.removeEntry = orig; }
		return calls;`)
	require.NotEmpty(t, calls)
	// Every other entry first, then the marker alone, then the directory,
	// empty by then: the call that takes the marker takes nothing else.
	marker := -1
	for i, c := range calls {
		switch {
		case c == "cut/.domainforge-import:":
			marker = i
		case strings.HasPrefix(c, "cut/"):
			assert.Equal(t, -1, marker, "%s after the marker: %v", c, calls)
		}
	}
	require.GreaterOrEqual(t, marker, 0, "the marker is removed on its own: %v", calls)
	assert.Equal(t, "projects/cut:", calls[len(calls)-1], "the directory goes last, empty: %v", calls)
	assert.Equal(t, []string{"main"}, b.opfsList())
}

// A snapshot load in flight when the project closes under it (the worker's
// wait() callback closes a read-only tab's project when another tab removed
// it, between the load's export and its reply) is dropped: the snapshot of
// a project no longer open is never shown (docs/specs/PageSwitch.tla,
// the browser's session switch). The page holds the export's reply back until
// the closing status has landed, the order the worker can post them in.
func TestBrowser_ProjectsLoadAcrossAClose(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	b := s.tab(t, nil)
	b.create("gone")
	b.idle()
	require.True(t, eval[bool](b, `(() => {
		const br = dfPage.bridge, send = br.send.bind(br);
		window.__go = null;
		const gate = new Promise((r) => { window.__go = r; });
		br.send = (type, payload) => {
			const p = send(type, payload);
			if (type === "run" && payload && Array.isArray(payload.argv) && payload.argv[0] === "export") { br.send = send; return p.then((r) => gate.then(() => r)); }
			return p;
		};
		// Every snapshot set is recorded with the project open then.
		const S = dfPage.session.S;
		let snap = S.snap;
		window.__stale = false;
		Object.defineProperty(S, "snap", { configurable: true, get: () => snap, set: (v) => { if (v && dfPage.project !== "gone") window.__stale = true; snap = v; } });
		dfPage.session.reload("foreign");
		return true;
	})()`))
	poll[bool](b, `dfPage.session.loading`, wait)
	// The worker closes the project (as its callback does), then the page
	// hears so, both before the export's reply.
	eval[bool](b, `dfPage.send("close").then(() => { dfPage.bridge.onstatus({type: "status", project: "", writable: false, removed: "gone", notice: "project gone was removed in another tab"}); return true })`)
	eval[bool](b, `(() => { window.__go(); return true })()`)
	poll[bool](b, `!dfPage.session.loading`, wait)
	assert.Equal(t, "", eval[string](b, `dfPage.project`))
	assert.True(t, eval[bool](b, `dfPage.session.S.snap === null`), "no snapshot with no project open")
	assert.False(t, eval[bool](b, `window.__stale`), "the closed project's snapshot is dropped, never shown")
}
