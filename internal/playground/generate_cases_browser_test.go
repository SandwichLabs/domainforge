//go:build browser

package playground

// Generate's cases (W4): the stale-run refusal, the hand-edit confirm,
// settings and targets with undo, the keys that wait for the run, the busy
// matrix, the read-only tab, Domain's Trace into Preview, Lint's jump, a
// phone, accessibility basics.

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The model or an output changed behind the page's back (here by another
// tab writing the project's storage directly) between the dry run and w:
// the write is refused, nothing is written, and the dry run runs again.
func TestBrowser_GenerateStaleRunRefused(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.generated("stale")
	one.behind("object", "field", "add", "Ordering.Order", "note", "string")
	one.ping()
	one.generateWS()
	before := one.gen()
	require.Greater(t, before.Totals["changed"], 0)

	two := s.tab(t, one.ctx)
	files := one.files()
	two.plant("stale", "glossary.yaml", []byte(files["glossary.yaml"]+"\n"))
	runs := one.gen().Runs
	one.gkeys("w")
	poll[bool](one, `dfPage.generate.state.toast.includes("changed since that dry run")`, wait)
	one.genSettled()
	st := one.gen()
	assert.Greater(t, st.Runs, runs, "the dry run ran again")
	assert.NotEqual(t, before.Stamp, st.Stamp)
	assert.Contains(t, eval[string](one, `[...document.querySelectorAll("#output .entry.action")].at(-1).textContent`), "changed since the dry run shown; nothing was written")
	after := one.files()
	assert.Equal(t, files["gen/openapi.yaml"], after["gen/openapi.yaml"], "nothing was written")

	// Reviewed: w now writes.
	one.gkeys("w")
	poll[bool](one, `dfPage.generate.state.toast.startsWith("✓ Wrote")`, wait)
	one.genSettled()
	assert.NotEqual(t, files["gen/openapi.yaml"], one.files()["gen/openapi.yaml"])
}

// A generated file edited by hand: the run marks it, and w asks first,
// listing it; Cancel writes nothing, Overwrite writes with --yes.
func TestBrowser_GenerateHandEdited(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.generated("edited")
	orig := one.files()["gen/openapi.yaml"]
	one.plant("edited", "gen/openapi.yaml", []byte(orig+"# mine\n"))
	one.ping()
	one.generateWS()
	st := one.gen()
	var edited []string
	for _, f := range st.Files {
		if f.Edited {
			edited = append(edited, f.Path)
		}
	}
	require.Equal(t, []string{"gen/openapi.yaml"}, edited)
	assert.Contains(t, eval[string](one, `document.querySelector("#l-outputs [data-path='gen/openapi.yaml']").textContent`), "✎")

	one.do(chromedp.KeyEvent("w"))
	one.dialog("Overwrite hand edits?")
	assert.Contains(t, eval[string](one, `document.querySelector("dialog[open]").textContent`), "gen/openapi.yaml")
	assert.Equal(t, "cancel", eval[string](one, `document.activeElement.dataset.action`), "Cancel has the focus")
	one.do(chromedp.KeyEvent(kb.Escape))
	one.closed()
	one.genSettled()
	assert.Equal(t, orig+"# mine\n", one.files()["gen/openapi.yaml"], "Cancel writes nothing")

	one.do(chromedp.KeyEvent("w"))
	one.dialog("Overwrite hand edits?")
	one.click(`dialog[open] [data-action=confirm]`)
	poll[bool](one, `dfPage.generate.state.toast.startsWith("✓ Wrote")`, wait)
	one.genSettled()
	assert.Equal(t, "domainforge gen all --yes", one.lastLine())
	assert.Equal(t, orig, one.files()["gen/openapi.yaml"])
}

// Targets and settings are ordinary writes: one op each, through the
// gate, on the shared undo stack.
func TestBrowser_GenerateSettingsAndUndo(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.generated("settings")
	yaml := one.files()["domainforge.yaml"]

	// space in Targets disables the target under the cursor.
	one.gkeys("1", "<")
	require.Equal(t, "openapi", one.gen().Target, "targets in gen all's order")
	one.gkeys("j")
	require.Equal(t, "jsonschema", one.gen().Target)
	one.gkeys(" ")
	assert.Equal(t, "domainforge gen disable jsonschema", one.lastLine())
	st := one.gen()
	for _, f := range st.Files {
		assert.NotContains(t, f.Path, "gen/schemas/", "a disabled target is not run")
	}
	assert.Contains(t, st.Lint, "gen.disabled")
	assert.Equal(t, 1, st.Undo)
	one.gkeys("u")
	assert.Equal(t, yaml, one.files()["domainforge.yaml"], "undo puts the file back")
	one.gkeys("U")
	assert.Contains(t, one.files()["domainforge.yaml"], "enabled: false")
	one.gkeys("u")

	// The Settings tab shows [1]'s target; enter edits a choice, x unsets.
	one.gkeys("<") // openapi
	one.click("#g-tab-4")
	one.genSettled()
	st = one.gen()
	require.Equal(t, "Settings", st.Tab)
	require.Equal(t, "openapi", st.SetTarget)
	keys := map[string]string{}
	for _, r := range st.Settings {
		keys[r.Key] = r.Value
	}
	require.Contains(t, keys, "transitions")
	one.click(`#g-settings tr[data-key="transitions"]`)
	one.genSettled()
	require.Equal(t, "transitions", one.gen().SetKey)
	other := "patch"
	if keys["transitions"] == "patch" {
		other = "actions"
	}
	one.do(chromedp.KeyEvent(kb.Enter))
	one.dialog("Set openapi transitions")
	one.fill(map[string]string{"value": other})
	one.closed()
	one.genSettled()
	assert.Equal(t, "domainforge gen set openapi transitions "+other, one.lastLine())
	assert.Contains(t, one.files()["domainforge.yaml"], "transitions: "+other)
	st = one.gen()
	assert.Greater(t, st.Totals["changed"], 0, "the run follows the setting")
	one.gkeys("x")
	assert.Equal(t, "domainforge gen unset openapi transitions", one.lastLine())
	assert.NotContains(t, one.files()["domainforge.yaml"], "transitions:")
	one.gkeys("u", "u")
	assert.Equal(t, yaml, one.files()["domainforge.yaml"], "two undos: back where it was")
	assert.Equal(t, 0, one.gen().Totals["changed"])
}

// The keys that act on the run wait for the current snapshot's: while
// the dry run after a change is held, w, J, K, t and enter on a file are
// ignored with a notice, and nothing is written.
func TestBrowser_GenerateRunUpdating(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.generated("updating")
	one.behind("object", "field", "add", "Ordering.Order", "note", "string")
	one.ping()
	one.generateWS()
	writes := one.actions()
	// Hold the next dry run: a change behind the page's back, then a ping.
	one.behind("object", "field", "add", "Ordering.Order", "memo", "string")
	one.hold()
	eval[bool](one, `(() => { dfPage.bridge.worker.onmessage({data: {type: "status", files: "changed"}}); return true })()`)
	// Let the snapshot through, keep the dry run.
	poll[int](one, `window.__held.length >= 3 ? 1 : 0`, wait)
	one.releaseWhere(`(m) => !(m.argv || []).includes("--dry-run")`)
	poll[bool](one, `!dfPage.session.loading && dfPage.generate.state.running`, wait)
	for _, k := range []string{"w", "J", "K", "t"} {
		one.do(chromedp.KeyEvent(k))
		assert.Contains(t, one.gen().Toast, "The run is updating", k)
	}
	one.do(chromedp.Focus(chromedp.ID("l-outputs")), chromedp.KeyEvent(kb.Enter))
	assert.Contains(t, one.gen().Toast, "The run is updating")
	assert.Equal(t, "outputs", one.gen().Focus, "enter did not open the file")
	one.rawClick(`#l-outputs [data-path="gen/schemas/Order.json"]`)
	assert.NotEqual(t, "gen/schemas/Order.json", one.gen().Sel, "a click on a stale row does nothing")
	one.release()
	one.genSettled()
	assert.Equal(t, writes, one.actions(), "nothing was written")
	assert.True(t, one.gen().Current)
}

func genCauses() []cause {
	w := busyOn{state: "generate", wsTab: "ws-tab-generate", focus: "l-targets"}
	key := w.key
	none := func(tab) {}
	n := 0
	pending := func(one tab) { // a model change, so w has something to write
		n++
		one.behind("object", "field", "add", "Ordering.Order", fmt.Sprintf("note%d", n), "string")
		one.ping()
		one.genSettled()
	}
	return append([]cause{
		{name: "write", writes: 1, prep: pending, start: key("w")},
		{name: "toggle", writes: 1, prep: none, start: key(" ")},
		{name: "undo", writes: 1, prep: func(one tab) { one.gkeys(" ") }, start: key("u")},
	}, w.common(none)...)
}

func genTriggers() []trigger {
	return []trigger{
		{name: "write", counted: true, input: func(one tab) { one.press("w") }},
		{name: "toggle", counted: true, input: func(one tab) { one.press(" ") }},
		{name: "nav", counted: true, input: func(one tab) { one.press("k", "2") }},
		{name: "dryrun", counted: true, input: func(one tab) { one.press("X") }},
		{name: "click", counted: true, input: func(one tab) { one.rawClick(`#l-outputs [data-path="gen/.manifest"]`) }},
		{name: "toolbar", input: func(one tab) {
			require.True(one.t, eval[bool](one, `document.getElementById("gb-toggle").disabled`), "write buttons are disabled")
			one.rawClick(`#gb-toggle`)
		}},
		{name: "palette", counted: true, input: func(one tab) {
			one.do(chromedp.KeyEvent(":Disable"))
			one.press(kb.Enter)
		}},
		{name: "gprefix", counted: true, input: func(one tab) { one.press("g", "d") }},
	}
}

// Every way input reaches Generate, while it is busy for each reason, is
// ignored and counted: no write, no move, no switch; once idle it works.
func TestBrowser_GenerateBusyMatrix(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	busyMatrix(t, genCauses(), genTriggers(), 56, func(c cause) tab {
		one := s.tab(t, nil)
		one.generated("busy-" + c.name)
		return one
	}, func(one tab, c cause, tr trigger) {
		t := one.t
		one.gkeys("1", "<", "j") // jsonschema: toggling it keeps gen/openapi.yaml
		one.click(`#l-outputs [data-path="gen/openapi.yaml"]`)
		one.gkeys("1")
		c.prep(one)
		require.Equal(t, "jsonschema", one.gen().Target)
		require.Equal(t, "gen/openapi.yaml", one.gen().Sel)
		before := one.actions()
		one.hold()
		c.start(one)
		tr.input(one)
		st := one.gen()
		if tr.counted {
			assert.Greater(t, st.Ignored, 0)
			assert.Contains(t, st.Toast, fmt.Sprintf("Busy — input ignored (%d)", st.Ignored))
		}
		assert.False(t, one.dialogOpen(), "nothing opened")
		one.release()
		one.genSettled()
		st = one.gen()
		assert.Equal(t, before+c.writes, one.actions(), "no write from the busy input")
		assert.Equal(t, "jsonschema", st.Target, "the cursor did not move")
		assert.Equal(t, "gen/openapi.yaml", st.Sel)
		assert.Equal(t, "targets", st.Focus)
		assert.Equal(t, "generate", eval[string](one, `dfPage.workspace`))
		assert.NotContains(t, st.Toast, "input ignored", "the status clears when idle")
		// Idle again: input works.
		one.gkeys("k")
		assert.Equal(t, "openapi", one.gen().Target)
		// Leave jsonschema enabled for the next case.
		if !st.Targets[1].Enabled {
			one.gkeys("<", "j", " ")
		}
	})
}

// A read-only tab has no dry run (the bridge refuses it without the
// lock): the targets and settings show, the writes are refused, and the
// workspace says why.
func TestBrowser_GenerateReadOnlyTab(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.generated("ro")
	two := s.tab(t, one.ctx)
	poll[bool](two, `dfPage.project === "ro" && !dfPage.writable && dfPage.busy === 0`, wait)
	two.generateWS()
	st := two.gen()
	assert.Equal(t, 0, st.Runs, "no dry run in a read-only tab")
	require.Len(t, st.Targets, 5) // openapi, jsonschema, tla, docs and eval (off)
	assert.Equal(t, "eval", st.Targets[4].Name, "a new target is listed with no change to the page")
	assert.Contains(t, eval[string](two, `document.getElementById("g-runmsg").textContent`), "Read-only")
	files := two.files()
	two.do(chromedp.KeyEvent("1"))
	for _, k := range []string{" ", "w", "u"} {
		two.do(chromedp.KeyEvent(k))
		assert.Contains(t, two.gen().Toast, "Read-only", k)
	}
	assert.True(t, eval[bool](two, `document.getElementById("gb-toggle").disabled`))
	assert.Equal(t, files, two.files(), "nothing written")
	// Export works read-only.
	dl := two.downloads()
	assert.NotEmpty(t, two.export(dl, false))
}

// Domain's Trace tab opens a generated line in Generate's Preview (esc
// comes back); Lint's finding jumps to its element in Domain.
func TestBrowser_GenerateJumps(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.generated("jumps")
	one.domain()
	one.click(`#l-contexts [data-name="Ordering"]`)
	one.click(`#l-objects [data-name="Order"]`)
	one.keys(kb.Enter)
	for one.state().Tab != "Trace" {
		one.keys("]")
	}
	poll[bool](one, `!!document.querySelector("#d-body [data-action=open-gen]")`, wait)
	title := eval[string](one, `document.querySelector("#d-body [data-action=open-gen]").title`)
	one.click(`#d-body [data-action=open-gen]`)
	poll[bool](one, `dfPage.workspace === "generate"`, wait)
	one.genSettled()
	st := one.gen()
	assert.Equal(t, "Preview", st.Tab)
	assert.Equal(t, "main", st.Focus)
	assert.True(t, strings.HasSuffix(title, st.Sel+":"+fmt.Sprint(st.Line)), "%s vs %s:%d", title, st.Sel, st.Line)
	one.do(chromedp.KeyEvent(kb.Escape), chromedp.KeyEvent(kb.Escape))
	poll[bool](one, `dfPage.workspace === "domain"`, wait)

	// An error blocks w and is Lint's first finding; enter there jumps.
	one.behind("object", "field", "add", "Ordering.Customer", "bad", "NoSuchType")
	one.ping()
	one.generateWS()
	one.gkeys("1", "w")
	assert.Contains(t, one.gen().Toast, "Write is off: 1 error")
	// ! is the shared problems list (every workspace's), with the run's
	// gen.* findings in it; enter on one opens the Lint tab at it.
	one.gkeys("!")
	one.dialog("Problems")
	require.True(t, eval[bool](one, `(() => {
		const b = document.querySelector("dialog[open] li[data-code='gen.blocked'] button");
		if (!b) return false;
		b.focus();
		return true;
	})()`), "the gen.blocked finding is in the list")
	one.keys(kb.Enter)
	one.closed()
	st = one.gen()
	require.Equal(t, "Lint", st.Tab)
	require.NotEmpty(t, st.Lint)
	require.Equal(t, "gen.blocked", st.Lint[0])
	one.click(`#g-lint li:first-child button`)
	poll[bool](one, `dfPage.workspace === "domain"`, wait)
	one.idle()
	assert.Equal(t, "Ordering.Customer.bad", one.state().Ref)
	for i := 0; i < 3 && eval[string](one, `dfPage.workspace`) != "generate"; i++ {
		one.keys(kb.Escape)
	}
	assert.Equal(t, "generate", eval[string](one, `dfPage.workspace`), "esc goes back to Generate")
}

// A phone: no sideways scroll; accessibility basics: every control in
// Generate and the new dialogs is labelled and at least 44 px, the tabs
// and the lines say what is selected.
func TestBrowser_GeneratePhoneAndA11y(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.generated("a11y")
	one.selectOutput("gen/openapi.yaml")
	one.gkeys("l")
	check := func(scope string) {
		bad := eval[[]string](one, `(() => {
			const out = [];
			for (const el of document.querySelectorAll(`+"`"+scope+` button, `+scope+` input, `+scope+` [role=tab], `+scope+` [role=listbox]`+"`"+`)) {
				if (el.offsetParent === null) continue;
				const name = el.getAttribute("aria-label") || (el.labels && el.labels.length ? el.labels[0].textContent : "") || el.textContent || el.getAttribute("aria-labelledby") || el.title;
				if (!String(name).trim()) out.push("unlabelled " + el.outerHTML.slice(0, 80));
				const r = el.getBoundingClientRect();
				if (el.tagName === "BUTTON" && !el.closest(".more") && (r.height < 44 || r.width < 44)) out.push("small " + el.outerHTML.slice(0, 80) + " " + r.width + "x" + r.height);
			}
			return out;
		})()`)
		assert.Empty(t, bad, scope)
	}
	check("#ws-generate")
	assert.Equal(t, "true", eval[string](one, `document.querySelector("#g-tabs [aria-selected=true]") ? "true" : ""`))
	assert.Equal(t, "gl-0", eval[string](one, `document.getElementById("g-lines").getAttribute("aria-activedescendant")`))
	one.click("#import-button")
	one.dialog("Import")
	check("#import-dlg")
	one.do(chromedp.KeyEvent(kb.Escape))
	one.closed()
	one.click("#export-button")
	one.dialog("Export")
	check("#export-dlg")
	one.do(chromedp.KeyEvent(kb.Escape))
	one.closed()
	one.click("#project-button")
	one.dialog("Projects")
	check("#example-list")
	one.do(chromedp.KeyEvent(kb.Escape))
	one.closed()

	require.NoError(t, chromedp.Do(one.ctx, chromedp.EmulateViewport(390, 844)))
	one.generateWS()
	assert.LessOrEqual(t, eval[int](one, `document.documentElement.scrollWidth`), 390, "no sideways scroll on a phone")
	one.click("#g-tab-1")
	assert.LessOrEqual(t, eval[int](one, `document.documentElement.scrollWidth`), 390, "nor with the diff shown")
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
	i := strings.Index(one.gen().Preview, "<img")
	require.GreaterOrEqual(t, i, 0)
	line := strings.Count(one.gen().Preview[:i], "\n")
	for range line {
		one.do(chromedp.KeyEvent("j"))
	}
	one.genSettled()
	body := eval[string](one, `document.getElementById("g-body").textContent`)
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

// C is gen check --report through the worker: without the tla target it
// says how to turn it on; with it, every check and the trace of the one
// under the cursor. A read like the dry run: the latest wins (a second C
// cancels the first, and only its reply installs), a write cancels it and
// says so, a model change marks the result stale; a read-only tab checks
// too.
//
// The checks run under small bounds: at the defaults checkout's full
// check explores about 58 000 states, some 8 s in the wasm engine, and
// under a loaded runner a settle after it outlasted every poll. What this
// test is about (which reply installs, what stops a check) does not
// depend on the bounds; the 28 checks, their verdicts and Reachable_Paid's
// trace are the same at both.
func TestBrowser_GenerateCheck(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.generated("check")
	for _, kv := range [][2]string{{"int_min", "0"}, {"int_max", "1"}, {"list_max", "1"}} {
		one.behind("gen", "set", "tla", kv[0], kv[1])
	}
	one.ping()
	one.genSettled()
	one.gkeys("C")
	st := one.gen()
	assert.Equal(t, "Check", st.Tab)
	assert.Contains(t, st.Check.Error, "gen enable tla")

	// Enable tla in [1]: two before the last (docs, eval), space.
	one.gkeys("1", ">", "k", "k", " ")
	require.True(t, one.gen().Targets[2].Enabled)
	writes := one.actions()
	started := one.gen().Check.Checks

	// Latest wins: two Cs while the first is held; only the second's
	// reply installs.
	one.hold()
	one.press("C")
	poll[bool](one, `dfPage.generate.state.check.running`, wait)
	one.press("C")
	st = one.gen()
	assert.Equal(t, started+2, st.Check.Checks)
	assert.Contains(t, st.Check.Error, "gen enable tla", "the old result stays until the reply")
	one.release()
	one.genSettled()
	st = one.gen()
	require.Empty(t, st.Check.Error)
	assert.True(t, st.Check.Passed)
	assert.Equal(t, 28, st.Check.Totals["checks"])
	assert.Len(t, st.Check.Rows, 28)
	// This test's polls are the fixed wait, so its work is bounded instead:
	// at these bounds checkout's largest check has 6,516 states (Ordering_
	// PlaceOrder) and all 28 have 31,841, a check of about 1 s in wasm
	// (d0d54d2: 41,616 in one module took 8 s idle, past the poll under
	// load). A model that grows past the ceilings (about 2x today) fails
	// here, by count, not by a poll timing out; shrink the bounds above
	// (as d0d54d2 did), never widen the wait.
	states := 0
	for _, r := range st.Check.Rows {
		assert.LessOrEqual(t, r.States, 12000, "%s.%s's states", r.Module, r.Name)
		states += r.States
	}
	assert.LessOrEqual(t, states, 60000, "the check's total states")
	assert.Equal(t, "main", st.Focus)
	assert.Equal(t, 0, st.Check.Row)
	assert.Equal(t, writes, one.actions(), "a check writes nothing")

	// The cursor walks the checks; the trace follows: Reachable_Paid is
	// reached in three steps.
	paid := -1
	for i, r := range st.Check.Rows {
		if r.Name == "Reachable_Paid" {
			paid = i
		}
	}
	require.Positive(t, paid)
	for range paid {
		one.gkeys("j")
	}
	st = one.gen()
	require.Equal(t, paid, st.Check.Row)
	assert.Equal(t, "violated", st.Check.Rows[paid].Verdict)
	assert.Equal(t, "violated", st.Check.Rows[paid].Expect)
	assert.Equal(t, []string{"", "Draft_OrderPlaced_Placed", "Placed_PaymentReceived_Paid"}, st.Check.Trace)
	assert.Contains(t, eval[string](one, `document.getElementById("g-check-trace").textContent`), "Placed_PaymentReceived_Paid")

	// A write while a check runs cancels it (held, so it is in flight when
	// the write queues), and says so; the result shown stays, now stale.
	one.hold()
	one.press("C")
	poll[bool](one, `dfPage.generate.state.check.running`, wait)
	one.press("1", "<", " ") // disable openapi: a write
	poll[bool](one, `dfPage.generate.state.writing || !dfPage.generate.state.check.running`, wait)
	assert.False(t, one.gen().Check.Running, "the write cancelled the check")
	assert.Contains(t, one.gen().Toast, "cancelled by a write")
	one.release()
	one.genSettled()
	st = one.gen()
	assert.True(t, st.Check.Passed, "the last result stays")
	assert.NotEqual(t, st.Gen, st.Check.Gen, "and is the old snapshot's")
	one.gkeys(" ") // openapi back on
	one.gkeys("]")
	for one.gen().Tab != "Check" {
		one.gkeys("]")
	}
	assert.Contains(t, eval[string](one, `document.getElementById("g-body").textContent`), "The model changed since this check")

	// Any later read stops a check in flight (a read: the latest wins),
	// and the tab says by what: here a dry run (X).
	one.hold()
	one.press("C")
	poll[bool](one, `dfPage.generate.state.check.running`, wait)
	one.press("X")
	poll[bool](one, `!dfPage.generate.state.check.running`, wait)
	assert.Contains(t, one.gen().Check.Stopped, "stopped by gen all --dry-run")
	one.release()
	one.genSettled()
	assert.Contains(t, one.gen().Check.Stopped, "gen all --dry-run", "the stopped check's reply installs nothing")
	assert.Contains(t, eval[string](one, `document.getElementById("g-check-stopped").textContent`), "C checks again")

	// A read-only tab checks too.
	two := s.tab(t, one.ctx)
	poll[bool](two, `dfPage.project === "check" && !dfPage.writable && dfPage.busy === 0`, wait)
	two.generateWS()
	two.gkeys("C")
	st = two.gen()
	assert.True(t, st.Check.Passed, st.Check.Error)
	assert.Len(t, st.Check.Rows, 28)
}

// A cancel reaches a long check in the worker: the bridge's Yield lets
// the worker's event loop run during it (about every 50 ms), so a cancel
// sent once the run is known in flight (the worker's testRunning) stops it
// at once, with the contract's run.cancelled (exit 4), as a cancel of a
// queued run is (docs/contract.md, Playground worker protocol). A short check
// passes alongside; checkout's flow at decimal_scale 2 takes seconds, so
// its cancel lands mid-run, but nothing holds it there: a check that
// finishes first is the other outcome, and the test checks each.
func TestBrowser_GenerateCheckCancelLands(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.testTab(t, nil)
	one.example("commerce", "long")
	one.behind("gen", "enable", "tla")
	one.behind("gen", "set", "tla", "decimal_scale", "2")
	got := eval[string](one, `(async () => {
		const b = dfPage.bridge;
		const short = await b.start("run", {argv: ["--json", "gen", "check", "--report", "--module", "Payments_Payment_lifecycle"], files: {}}).done;
		const r = b.start("run", {argv: ["--json", "gen", "check", "--report", "--module", "Ordering_PlaceOrder"], files: {}});
		let finished = false;
		r.done.then(() => { finished = true; });
		let seen = false;
		while (!finished && !seen) {
			seen = (await b.send("testRunning", {})).running === r.id;
			if (!seen) await new Promise((ok) => setTimeout(ok, 5));
		}
		const t0 = performance.now();
		const c = await b.send("cancel", {target: r.id});
		const res = await r.done;
		const env = JSON.parse(res.stdout);
		return JSON.stringify({shortPassed: JSON.parse(short.stdout).data.passed, seen, inFlight: c.cancelled, ms: performance.now() - t0,
			exit: res.exit, codes: env.problems.map((p) => p.code)});
	})()`)
	var r struct {
		ShortPassed bool     `json:"shortPassed"`
		Seen        bool     `json:"seen"`
		InFlight    bool     `json:"inFlight"`
		Ms          float64  `json:"ms"`
		Exit        int      `json:"exit"`
		Codes       []string `json:"codes"`
	}
	require.NoError(t, json.Unmarshal([]byte(got), &r))
	t.Logf("the cancel's reply came %.0f ms after it was sent", r.Ms)
	assert.True(t, r.ShortPassed)
	if !r.InFlight {
		// The check finished before the poll saw it or the cancel reached
		// it (a fast runner, or a model whose check got short): the cancel
		// found nothing to stop, and the run's own result stands, whole.
		t.Logf("the check finished before the cancel (seen in flight: %v); the cancel had nothing to stop", r.Seen)
		assert.NotEqual(t, 4, r.Exit, "a run the cancel missed is not cancelled")
		assert.NotContains(t, r.Codes, "run.cancelled")
		return
	}
	// The cancel stopped the run in flight: exit 4 with run.cancelled
	// alone, as a queued run's cancel gives, never a partial result.
	assert.True(t, r.Seen, "the worker reported the run in flight before the cancel")
	assert.Equal(t, 4, r.Exit)
	assert.Equal(t, []string{"run.cancelled"}, r.Codes)
}
