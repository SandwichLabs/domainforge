//go:build browser

package playground

// W4's review cases: a write sent while a project switch is in flight
// never lands on either project; a dry run held across a switch (picker,
// example, import) never shows on the new project; an import that never
// finished is hidden and swept; hostile strings through Generate; guards
// the bridge refuses.

import (
	"fmt"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An import in flight: Esc keeps its dialog, Cancel is off, a command-bar
// write is refused (and a request sent for the old project is refused by
// the worker once the import switched): nothing lands in either project.
func TestBrowser_WriteDuringImport(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.example("crud", "old")
	zipPath := writeTemp(t, "new.zip", checkoutZip(t, nil))
	one.click("#import-button")
	one.dialog("Import")
	one.do(chromedp.SetUploadFiles(chromedp.ID("import-file"), []string{zipPath}), chromedp.SetValue(chromedp.ID("import-name"), "new"))
	eval[bool](one, `(() => { const w = dfPage.bridge.worker; const post = w.postMessage.bind(w); window.__posted = []; w.postMessage = (m, ...r) => { window.__posted.push(m.type); return post(m, ...r); }; return true })()`)
	one.hold()
	one.rawClick("#import-go")
	poll[bool](one, `dfPage.switching > 0 && window.__posted.includes("import")`, wait)
	one.do(chromedp.KeyEvent(kb.Escape))
	assert.True(t, one.dialogOpen(), "Esc does not close the dialog mid-import")
	assert.True(t, eval[bool](one, `document.getElementById("import-cancel").disabled`))
	// A request the page sends for the open project now (queued behind
	// the import in the worker).
	eval[bool](one, `(() => { window.__late = dfPage.send("run", {argv: ["--json", "term", "add", "Zed"]}); return true })()`)
	// The command bar refuses while the switch is in flight.
	n := eval[int](one, `dfPage.entries.length`)
	// (The modal dialog makes the bar inert to the pointer; submit it as
	// a script would.)
	one.do(chromedp.SetValue(chromedp.ID("cmd"), "term add Zed"))
	eval[bool](one, `(() => { document.getElementById("cmd-form").requestSubmit(); return true })()`)
	assert.Contains(t, eval[string](one, `document.getElementById("notice-text").textContent`), "another project is opening")
	assert.Equal(t, n, eval[int](one, `dfPage.entries.length`), "the bar sent nothing")
	one.release()
	poll[bool](one, `dfPage.project === "new" && dfPage.busy === 0 && !document.querySelector("dialog[open]")`, wait)
	late := eval[string](one, `window.__late.then(r => r.stdout)`)
	assert.Contains(t, late, `"project.switched"`, "the worker refused the request for the old project")
	for name, f := range map[string]map[string]string{"new": one.files()} {
		assert.NotContains(t, f["glossary.yaml"], "Zed", name)
	}
	require.True(t, eval[bool](one, `dfPage.send("open", {project: "old"}).then(r => r.ok)`))
	poll[bool](one, `dfPage.busy === 0`, wait)
	assert.NotContains(t, eval[string](one, `dfPage.send("files", {}).then(r => r.files["glossary.yaml"] || "")`), "Zed")
	// The worker refuses any request naming another project.
	out := eval[string](one, `dfPage.send("run", {argv: ["--json", "validate"], expect: "elsewhere"}).then(r => r.stdout)`)
	assert.Contains(t, out, `"project.switched"`)
	assert.Equal(t, "project.switched", eval[string](one, `dfPage.send("export", {expect: "elsewhere"}).then(r => r.code)`))
}

// heldSwitch runs switch with every worker reply held, then delivers all
// but the dry run's until the switch lands, then the dry run's: whatever
// order they come in, Generate shows the new project's run only.
func (b tab) heldSwitch(to string, start func()) {
	b.t.Helper()
	b.hold()
	b.press("X") // a dry run, held
	poll[bool](b, `dfPage.generate.state.running`, wait)
	start()
	poll[bool](b, fmt.Sprintf(`(() => { window.__orig && (() => { const keep = []; for (const e of window.__held) { if (!(e.data.argv || []).includes("--dry-run")) window.__orig(e); else keep.push(e); } window.__held = keep; })(); return dfPage.project === %q && dfPage.switching === 0 })()`, to), wait)
	b.release()
	poll[bool](b, `dfPage.busy === 0 && dfPage.switching === 0`, wait)
	eval[bool](b, `(() => { for (const d of document.querySelectorAll("dialog[open]")) d.close(); return true })()`)
	b.generateWS()
}

func TestBrowser_SwitchWithDryRunHeld(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.example("crud", "catalog")
	one.example("commerce", "shop")
	one.generateWS()
	hasOrder := func() bool {
		for _, f := range one.gen().Files {
			if strings.Contains(f.Path, "Order") {
				return true
			}
		}
		return false
	}
	require.True(t, hasOrder())

	// The picker.
	one.heldSwitch("catalog", func() {
		one.rawClick("#project-button")
		poll[bool](one, `(() => { for (const e of window.__held) if (Array.isArray(e.data.projects)) { window.__orig(e); } window.__held = window.__held.filter((e) => !Array.isArray(e.data.projects)); return document.getElementById("projects").open && !!document.querySelector("#project-list li[data-project='catalog'] [data-action=open]") })()`, wait)
		one.rawClick(`#project-list li[data-project='catalog'] [data-action=open]`)
	})
	assert.False(t, hasOrder(), "the old project's dry run never shows")
	assert.Equal(t, "catalog", eval[string](one, `dfPage.project`))

	// An example.
	one.heldSwitch("booking", func() {
		eval[bool](one, `(() => { document.getElementById("projects").showModal(); document.querySelector("#example-list li[data-template='booking'] input").value = "booking"; return true })()`)
		one.rawClick(`#example-list li[data-template='booking'] button`)
	})
	assert.Contains(t, fmt.Sprint(one.gen().Files), "Booking")
	assert.NotContains(t, fmt.Sprint(one.gen().Files), "Item.json")

	// An import.
	zipPath := writeTemp(t, "shop.zip", checkoutZip(t, nil))
	one.heldSwitch("imported", func() {
		eval[bool](one, `(() => { document.getElementById("import-dlg").showModal(); return true })()`)
		one.do(chromedp.SetUploadFiles(chromedp.ID("import-file"), []string{zipPath}), chromedp.SetValue(chromedp.ID("import-name"), "imported"))
		one.rawClick("#import-go")
	})
	assert.True(t, hasOrder())
	assert.NotContains(t, fmt.Sprint(one.gen().Files), "Booking")
}

// A tab closed mid-import leaves the import marker: the picker hides that
// directory and the next tab that lists projects removes it; a directory
// without domainforge.yaml is hidden and does not open.
func TestBrowser_UnfinishedImport(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.example("crud", "keep")
	for _, f := range [][2]string{{"half", ".domainforge-import"}, {"half", "contexts/a/context.yaml"}, {"bare", "contexts/a/context.yaml"}} {
		opfs[bool](one, `const parts = ["projects", `+fmt.Sprintf("%q", f[0])+`, ...`+fmt.Sprintf("%q", f[1])+`.split("/")];
			let d = root;
			for (const p of parts.slice(0, -1)) d = await d.getDirectoryHandle(p, {create: true});
			const w = await (await d.getFileHandle(parts.at(-1), {create: true})).createWritable();
			await w.write("x\n");
			await w.close();
			return true;`)
	}
	assert.Equal(t, []string{"keep"}, one.projectNames())
	gone := opfs[bool](one, `try { await (await root.getDirectoryHandle("projects")).getDirectoryHandle("half"); return false } catch { return true }`)
	assert.True(t, gone, "the unfinished import was removed")
	assert.Contains(t, eval[string](one, `dfPage.send("open", {project: "bare"}).then(r => r.error || "")`), "no domainforge.yaml")
	assert.Equal(t, "keep", eval[string](one, `dfPage.project`))
}

// Hostile text from the model reaches Generate's Preview, Diff, Trace and
// the overwrite confirm as text, format characters escaped.
func TestBrowser_GenerateHostileText(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.generated("hostile")
	const evil = "Evil\u202e <img src=x onerror=alert(1)> \u200b end"
	one.behind("object", "edit", "Ordering.Order", "--description", evil)
	ok(t, one.run("gen set openapi output gen/<b>x</b>.yaml"))
	one.generateWS()
	one.selectOutput("gen/<b>x</b>.yaml")
	one.gkeys("l")
	noMarkup := func(where string) {
		assert.Equal(t, 0, eval[int](one, `document.querySelectorAll("#ws-generate img, #ws-generate b, dialog img, dialog b").length`), where)
	}
	noMarkup("preview")
	body := eval[string](one, `document.getElementById("g-body").textContent`)
	i := strings.Index(one.gen().Preview, "<img")
	require.GreaterOrEqual(t, i, 0)
	line := strings.Count(one.gen().Preview[:i], "\n")
	for range line {
		one.do(chromedp.KeyEvent("j"))
	}
	one.genSettled()
	body = eval[string](one, `document.getElementById("g-body").textContent`)
	assert.Contains(t, body, `Evil\u202e <img`, "the generator escapes it; the page shows that text")
	assert.NotContains(t, body, "\u202e", "never the raw control")
	one.gkeys("t")
	poll[bool](one, `dfPage.generate.state.trace.length > 0`, wait)
	assert.Contains(t, eval[string](one, `document.getElementById("g-body").textContent`), `Evil\u202e`)
	noMarkup("trace")
	one.click("#g-tab-1")
	noMarkup("diff")
	assert.NotContains(t, eval[string](one, `document.getElementById("g-body").textContent`), "\u202e", "never raw")

	// The overwrite confirm names the hand-edited file as text.
	one.gkeys("1", "w")
	poll[bool](one, `dfPage.generate.state.toast.startsWith("✓ Wrote")`, wait)
	one.genSettled()
	one.plant("hostile", "gen/<b>x</b>.yaml", []byte(one.files()["gen/<b>x</b>.yaml"]+"# mine\u202e <img src=x> \u200b\n"))
	one.ping()
	one.generateWS()
	one.do(chromedp.KeyEvent("w"))
	one.dialog("Overwrite hand edits?")
	assert.Contains(t, eval[string](one, `document.querySelector("dialog[open]").textContent`), "gen/<b>x</b>.yaml")
	noMarkup("confirm")
	one.do(chromedp.KeyEvent(kb.Escape))
	one.closed()
	// The hand edit (raw on disk) is the old side of the diff: escaped here.
	one.genSettled()
	one.selectOutput("gen/<b>x</b>.yaml")
	one.click("#g-tab-1")
	one.genSettled()
	for k := 0; k < 3 && !strings.Contains(eval[string](one, `document.getElementById("g-body").textContent`), "# mine"); k++ {
		one.gkeys("3", ">")
	}
	text := eval[string](one, `document.getElementById("g-body").textContent`)
	assert.Contains(t, text, `# mine\u202e <img src=x> \u200b`, "format characters shown escaped")
	assert.NotContains(t, text, "\u202e")
	assert.NotContains(t, text, "\u200b")
	noMarkup("diff of the hand edit")
}

// The bridge refuses a guard it cannot check (never drops it), and a
// wrong one refuses gen <target> with nothing written.
func TestBrowser_Guards(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.example("commerce", "guards")
	before := one.files()
	for _, g := range []string{`"00"`, `"` + strings.Repeat("a", 64) + `"`} {
		out := eval[string](one, `dfPage.send("run", {argv: ["--json", "gen", "openapi"], guard: `+g+`}).then(r => r.exit + " " + r.stdout)`)
		assert.True(t, strings.HasPrefix(out, "5 "), out)
		assert.Contains(t, out, "gen.changed_since_dry_run")
	}
	for _, g := range []string{`""`, `"` + strings.Repeat("a", 200) + `"`, `5`, `{}`} {
		out := eval[string](one, `dfPage.send("run", {argv: ["--json", "gen", "openapi"], guard: `+g+`}).then(r => r.exit + " " + r.stderr)`)
		assert.True(t, strings.HasPrefix(out, "2 "), "%s: %s", g, out)
		assert.Contains(t, out, "guard is not a stamp", g)
	}
	assert.Equal(t, before, one.files(), "nothing was written")
	// The right stamp lets it through.
	stamp := eval[string](one, `dfPage.send("run", {argv: ["--json", "gen", "openapi", "--dry-run"], stamp: true}).then(r => r.stamp)`)
	require.Len(t, stamp, 64)
	assert.Equal(t, 0, eval[int](one, `dfPage.send("run", {argv: ["--json", "gen", "openapi"], guard: `+fmt.Sprintf("%q", stamp)+`}).then(r => r.exit)`))
	assert.Contains(t, one.files(), "gen/openapi.yaml")
}
