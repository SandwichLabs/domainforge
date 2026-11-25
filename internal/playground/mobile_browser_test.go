//go:build browser

package playground

// The Simplified layout (docs/playground.md, Simplified layout): the
// layout follows the width and the viewer's stored choice without
// reloading the worker or losing state; the bottom bar, the rail and More
// reach every workspace; the command sheet is the command bar (a dry run,
// then one write); the problems button opens the list as a bottom sheet
// and its rows jump; the busy and read-only rules hold in the new controls.

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type layoutState struct {
	Mode   string  `json:"mode"`
	Nav    string  `json:"nav"`
	Choice *string `json:"choice"`
	Wide   bool    `json:"wide"`
}

func (b tab) layout() layoutState {
	b.t.Helper()
	var l layoutState
	require.NoError(b.t, json.Unmarshal([]byte(eval[string](b, `JSON.stringify(dfPage.layout)`)), &l))
	return l
}

// size emulates a viewport and waits for the layout it implies.
func (b tab) size(w, h int, mode string) {
	b.t.Helper()
	b.do(chromedp.EmulateViewport(int64(w), int64(h)))
	poll[bool](b, fmt.Sprintf(`innerWidth === %d && dfPage.layout.mode === %q && document.documentElement.dataset.layout === %q && dfPage.layout.nav === (%d >= 1024 ? "rail" : "bar")`, w, mode, mode, w), wait)
}

// noHScroll: the page never scrolls sideways.
func (b tab) noHScroll(what string) {
	b.t.Helper()
	assert.LessOrEqual(b.t, eval[int](b, `document.documentElement.scrollWidth`), eval[int](b, `innerWidth`), "no horizontal scroll: %s", what)
}

// small lists the visible buttons under sel smaller than 44 px.
func (b tab) small(sel string) []string {
	b.t.Helper()
	return eval[[]string](b, `[...document.querySelectorAll(`+fmt.Sprintf("%q", sel)+`)].filter(e => e.offsetParent && (e.getBoundingClientRect().height < 44 || e.getBoundingClientRect().width < 44)).map(e => e.id || e.textContent)`)
}

// saveVisible: the open form's submit button is inside the viewport and
// is what a tap at its centre hits (never scrolled into view first).
func (b tab) saveVisible() bool {
	b.t.Helper()
	return eval[bool](b, `(() => { const s = document.querySelector("dialog[open] button[type=submit]"); const r = s.getBoundingClientRect(); return r.top >= 0 && r.bottom <= innerHeight && document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2) === s })()`)
}

// tap clicks a visible control and waits for the workspace.
func (b tab) tapWS(css, ws string) {
	b.t.Helper()
	b.click(css)
	poll[bool](b, fmt.Sprintf(`dfPage.workspace === %q`, ws), wait)
}

func TestBrowser_SimplifiedLayout(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.applied("mobile", fixDoc)
	one.click(`#l-contexts [data-name="Shop"]`)
	one.click(`#l-objects [data-name="Order"]`)
	ref := one.state().Ref
	require.NotEmpty(t, ref)
	eval[bool](one, `(() => { window.__worker = dfPage.bridge.worker; return true })()`)
	counts := eval[int](one, `dfPage.counts`)

	// 1360 wide: Advanced, as before, with the toggle in the header.
	one.size(1360, 900, "advanced")
	assert.Equal(t, layoutState{Mode: "advanced", Nav: "rail", Wide: true}, one.layout())
	assert.True(t, eval[bool](one, `document.querySelector(".bar").parentElement.classList.contains("shell")`), "the bar is docked")
	assert.True(t, eval[bool](one, `!!document.getElementById("keys-domain").offsetParent && !!document.getElementById("warnings").offsetParent`))
	assert.False(t, eval[bool](one, `!!document.getElementById("problems-button").offsetParent || !!document.getElementById("cmd-open").offsetParent || !!document.getElementById("ws-tab-more").offsetParent`), "Simplified's controls are not drawn")
	assert.Equal(t, []string{"false", "true"}, eval[[]string](one, `[...document.querySelectorAll("#layout-toggle button")].map(b => b.getAttribute("aria-pressed"))`))
	assert.Empty(t, one.small("#layout-toggle button"))

	for _, c := range []struct {
		w, h   int
		nav    string
		toggle bool
	}{{390, 844, "bar", false}, {834, 1194, "bar", false}, {1194, 834, "rail", true}} {
		name := fmt.Sprintf("%dx%d", c.w, c.h)
		one.size(c.w, c.h, "simple")
		l := one.layout()
		assert.Equal(t, c.nav, l.Nav, name)
		assert.Equal(t, c.toggle, eval[bool](one, `!!document.getElementById("layout-toggle").offsetParent`), name)
		assert.True(t, eval[bool](one, `document.querySelector(".bar").parentElement.id === "cmd-sheet-slot"`), "%s: the bar is in the command sheet", name)
		assert.False(t, eval[bool](one, `!!document.getElementById("keys-domain").offsetParent || !!document.getElementById("keys-command").offsetParent`), "%s: no key-hint footer", name)
		assert.Empty(t, one.small(".top button, .tabs button"), name)
		one.noHScroll(name)
		// Every workspace by the nav: the bar's four and More's three, or the rail's seven.
		if c.nav == "bar" {
			for _, ws := range []string{"projects", "domain", "schema", "generate"} {
				one.tapWS("#ws-tab-"+ws, ws)
				one.noHScroll(name + " " + ws)
			}
			for _, ws := range []string{"flows", "rules", "command"} {
				one.click("#ws-tab-more")
				one.dialog("More")
				assert.Empty(t, one.small("dialog[open] button"), name)
				one.tapWS("#more-"+ws, ws)
				one.closed()
				assert.Equal(t, "page", eval[string](one, `document.getElementById("ws-tab-more").getAttribute("aria-current")`), "%s: More is current for %s", name, ws)
				one.noHScroll(name + " " + ws)
			}
		} else {
			assert.False(t, eval[bool](one, `!!document.getElementById("ws-tab-more").offsetParent`), "%s: the rail has all seven, no More", name)
			for _, ws := range []string{"projects", "domain", "schema", "flows", "rules", "generate", "command"} {
				one.tapWS("#ws-tab-"+ws, ws)
				one.noHScroll(name + " " + ws)
			}
		}
		one.tapWS("#ws-tab-domain", "domain")
		// Nothing reloaded: the same worker, the selection and the loads.
		assert.True(t, eval[bool](one, `window.__worker === dfPage.bridge.worker`), name)
		assert.Equal(t, ref, one.state().Ref, name)
		assert.Equal(t, counts, eval[int](one, `dfPage.counts`), name)
	}
	// 375: still no horizontal scroll (the narrowest phone the suite uses).
	one.size(375, 800, "simple")
	one.noHScroll("375")
	// The keys still work in Simplified (a keyboard on a tablet).
	// (On a phone Domain shows one list at a time: the objects, here.)
	one.do(chromedp.Focus(chromedp.ID("l-objects")))
	one.keys("g", "o")
	assert.Equal(t, "generate", eval[string](one, `dfPage.workspace`))
	one.keys("g", "d")

	// The toggle: from 1024 px; the choice persists across a reload and
	// a dip below 1024 px.
	one.size(1194, 834, "simple")
	one.click("#layout-advanced")
	poll[bool](one, `dfPage.layout.mode === "advanced"`, wait)
	assert.True(t, eval[bool](one, `document.querySelector(".bar").parentElement.classList.contains("shell")`), "the bar goes back")
	one.size(1360, 900, "advanced")
	one.click("#layout-simple")
	poll[bool](one, `dfPage.layout.mode === "simple" && dfPage.layout.nav === "rail"`, wait)
	assert.Equal(t, "simple", eval[string](one, `JSON.parse(localStorage.getItem("domainforge.layout"))`))
	for _, ws := range []string{"projects", "domain", "schema", "flows", "rules", "generate", "command"} {
		one.tapWS("#ws-tab-"+ws, ws)
		one.noHScroll("1360 simplified " + ws)
	}
	assert.Empty(t, one.small(".top button, .tabs button"), "1360 simplified")
	one.tapWS("#ws-tab-domain", "domain")
	one.load(s.url)
	poll[bool](one, `dfPage.layout.mode === "simple"`, wait)
	assert.NotEqual(t, "cmd", eval[string](one, `document.activeElement.id`), "start-up never focuses the bar in the closed sheet")
	assert.Equal(t, "simple", eval[string](one, `document.documentElement.dataset.layout`))
	// Another tab follows the choice and the theme (storage events).
	octx, ocancel := chromedp.NewContext(one.ctx)
	defer ocancel()
	other := tab{t, octx}
	other.do(chromedp.EmulateViewport(1360, 900))
	other.load(s.url)
	assert.Equal(t, "simple", other.layout().Mode)
	one.click("#layout-advanced")
	poll[bool](other, `dfPage.layout.mode === "advanced"`, wait)
	one.click("#layout-simple")
	poll[bool](other, `dfPage.layout.mode === "simple"`, wait)
	eval[bool](one, `(() => { localStorage.setItem("domainforge.theme", JSON.stringify("dark")); return true })()`)
	poll[bool](other, `document.documentElement.dataset.theme === "dark"`, wait)
	eval[bool](one, `(() => { localStorage.setItem("domainforge.theme", JSON.stringify("system")); return true })()`)
	poll[bool](other, `!document.documentElement.dataset.theme`, wait)
	ocancel()
	one.size(390, 844, "simple")
	one.size(1360, 900, "simple")
	one.click("#layout-advanced")
	poll[bool](one, `dfPage.layout.mode === "advanced"`, wait)
	one.load(s.url)
	assert.Equal(t, "advanced", one.layout().Mode)
	one.size(1194, 834, "advanced")
	// No choice: the width's default.
	eval[bool](one, `(() => { localStorage.removeItem("domainforge.layout"); return true })()`)
	one.load(s.url)
	assert.Equal(t, "simple", one.layout().Mode, "1024–1199 defaults to Simplified")
	one.size(1360, 900, "advanced")

	// Storage that throws: the width's default at load, the choice in
	// memory for the page's life, no error.
	eval[bool](one, `(() => { localStorage.setItem("domainforge.layout", JSON.stringify("simple")); return true })()`)
	ctx, cancel := chromedp.NewContext(one.ctx) // a tab in the same browser
	defer cancel()
	ctx, cancelT := context.WithTimeout(ctx, 2*time.Minute)
	defer cancelT()
	two := tab{t, ctx}
	two.do(chromedp.EmulateViewport(1360, 900))
	_, err := chromedp.Call(two.ctx, page.AddScriptToEvaluateOnNewDocument, page.AddScriptToEvaluateOnNewDocumentParams{Source: `(() => {
		const no = () => { throw new DOMException("blocked", "SecurityError"); };
		Storage.prototype.getItem = no; Storage.prototype.setItem = no; Storage.prototype.removeItem = no;
	})()`})
	require.NoError(t, err)
	two.load(s.url)
	assert.Equal(t, "advanced", two.layout().Mode, "storage throws: the width's default, not the stored choice")
	two.click("#layout-simple")
	poll[bool](two, `dfPage.layout.mode === "simple"`, wait)
	two.size(390, 844, "simple")
	two.size(1360, 900, "simple")
	assert.Equal(t, "simple", *two.layout().Choice, "kept in memory")
	assert.Empty(t, eval[string](two, `dfPage.error`))
	two.load(s.url)
	assert.Equal(t, "advanced", two.layout().Mode, "a reload falls back")
}

func TestBrowser_SimplifiedSheets(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	// From a fresh load at phone width: the picker is a sheet; the
	// command sheet takes the Input panel.
	one.size(390, 844, "simple")
	one.load(s.url)
	one.create("sheets")
	one.noHScroll("after create")
	one.click("#cmd-open")
	one.do(chromedp.Click(chromedp.ID("stdin-toggle")), chromedp.SetValue(chromedp.ID("stdin"), fixDoc))
	ok(t, one.run("apply -f - --json"))
	one.click("#cmd-open")
	one.do(chromedp.Click(chromedp.ID("stdin-toggle")))
	one.click("#cmd-sheet-close")
	one.tapWS("#ws-tab-domain", "domain")
	one.click(`#l-contexts [data-name="Shop"]`)
	one.click(`#l-objects [data-name="Order"]`)

	// A form is a bottom sheet: its fields scroll, Save is on top where
	// it is drawn, Tab stays inside, the write lands.
	one.keys("e")
	one.dialog("Edit Shop.Order")
	assert.True(t, eval[bool](one, `(() => { const d = document.querySelector("dialog[open]"); const r = d.getBoundingClientRect(); return Math.abs(r.bottom - innerHeight) < 2 })()`), "a bottom sheet")
	assert.True(t, one.saveVisible(), "Save is in view and hit-testable, no scrolling")
	// The on-screen keyboard (resizes-content): a short viewport keeps
	// Save in view above it; the fields scroll instead.
	one.size(390, 360, "simple")
	assert.True(t, one.saveVisible(), "Save above the keyboard")
	one.size(390, 844, "simple")
	for range 20 {
		one.do(chromedp.KeyEvent(kb.Tab))
	}
	assert.True(t, eval[bool](one, `!!document.activeElement.closest("dialog[open]")`), "Tab stays in the sheet")
	one.fill(map[string]string{"desc": "From a form sheet."})
	assert.Contains(t, one.state().Toast, "✓")

	// The command sheet: the bar itself, its history under Recent.
	one.click("#cmd-open")
	poll[bool](one, `document.getElementById("cmd-sheet").open && document.activeElement.id === "cmd"`, wait)
	assert.True(t, eval[bool](one, `!!document.getElementById("run").offsetParent`))
	assert.Contains(t, eval[string](one, `document.getElementById("cmd-recent").textContent`), "apply -f - --json")
	one.click("#cmd-recent-0")
	assert.Equal(t, "apply -f - --json", eval[string](one, `document.getElementById("cmd").value`), "a tap fills the input, never runs")
	assert.Empty(t, one.small("#cmd-sheet button"))
	one.noHScroll("command sheet")
	counts := eval[int](one, `dfPage.counts`)
	before := one.files()
	dry := one.run("object edit Shop.Order --description 'From the sheet.' --dry-run")
	ok(t, dry)
	assert.False(t, eval[bool](one, `document.getElementById("cmd-sheet").open`), "Run closes the sheet onto the Log")
	assert.Equal(t, "command", eval[string](one, `dfPage.workspace`))
	assert.Equal(t, counts, eval[int](one, `dfPage.counts`), "a dry run does not write")
	assert.Equal(t, before, one.files())
	one.click("#cmd-open")
	write := one.run("object edit Shop.Order --description 'From the sheet.'")
	ok(t, write)
	assert.Equal(t, counts+1, eval[int](one, `dfPage.counts`), "one write")
	wrote := false
	for _, c := range one.files() {
		wrote = wrote || strings.Contains(c, "From the sheet.")
	}
	assert.True(t, wrote, "the write landed")
	// ; opens it too (and types nothing); esc closes it.
	eval[bool](one, `(() => { document.activeElement && document.activeElement.blur(); return true })()`)
	one.do(chromedp.KeyEvent(";"))
	poll[bool](one, `document.getElementById("cmd-sheet").open && document.activeElement.id === "cmd"`, wait)
	assert.Empty(t, eval[string](one, `document.getElementById("cmd").value`))
	one.do(chromedp.KeyEvent(kb.Escape))
	poll[bool](one, `!document.getElementById("cmd-sheet").open`, wait)

	// A refusal keeps the sheet open, says why in it, keeps the line and
	// runs nothing (a project switch in flight).
	entries := eval[int](one, `dfPage.entries.length`)
	one.click("#cmd-open")
	eval[bool](one, `(() => { dfPage.switching++; return true })()`)
	one.do(chromedp.SetValue(chromedp.ID("cmd"), "version"))
	one.rawClick("#run")
	assert.True(t, eval[bool](one, `document.getElementById("cmd-sheet").open`))
	assert.Contains(t, eval[string](one, `document.getElementById("cmd-sheet-msg").textContent`), "another project is opening")
	assert.Equal(t, "version", eval[string](one, `document.getElementById("cmd").value`))
	assert.Equal(t, entries, eval[int](one, `dfPage.entries.length`))
	eval[bool](one, `(() => { dfPage.switching--; return true })()`)
	// The layout flips under the open sheet: it closes, the bar docks with
	// the line kept, and the keys work.
	one.size(1360, 900, "advanced")
	assert.False(t, one.dialogOpen())
	assert.True(t, eval[bool](one, `document.querySelector(".bar").parentElement.classList.contains("shell") && !!document.getElementById("cmd").offsetParent`))
	assert.Equal(t, "version", eval[string](one, `document.getElementById("cmd").value`))
	eval[bool](one, `(() => { document.getElementById("cmd").value = ""; document.activeElement && document.activeElement.blur(); return true })()`)
	one.keys("g", "s")
	poll[bool](one, `dfPage.workspace === "schema"`, wait)
	one.size(390, 844, "simple")

	// A long unbroken name wraps in a sheet's title; no sideways scroll.
	long := "Very" + strings.Repeat("Long", 20) + "Name"
	one.click("#cmd-open")
	ok(t, one.run("object add Shop."+long+" --kind value_object"))
	one.tapWS("#ws-tab-domain", "domain")
	// Domain is on Order's detail: back to its objects, then the contexts.
	one.click("#d-back")
	one.click("#d-back")
	one.click(`#l-contexts [data-name="Shop"]`)
	one.click(`#l-objects [data-name="` + long + `"]`)
	one.keys("e")
	one.dialog(long)
	one.noHScroll("long title")
	assert.True(t, eval[bool](one, `(() => { const d = document.querySelector("dialog[open]"); const t = d.querySelector(".panel-head > .grow"); return d.getBoundingClientRect().right <= innerWidth + 1 && t.scrollWidth <= t.clientWidth + 1 })()`), "the title wraps")
	one.do(chromedp.KeyEvent(kb.Escape))
	one.closed()
	// The sheet's close button has a visible focus ring in both themes.
	for _, theme := range []string{"light", "dark"} {
		eval[bool](one, fmt.Sprintf(`(() => { document.documentElement.dataset.theme = %q; return true })()`, theme))
		one.click("#cmd-open")
		for i := 0; i < 20 && eval[string](one, `document.activeElement.id`) != "cmd-sheet-close"; i++ {
			one.do(chromedp.KeyEvent(kb.Tab))
		}
		require.Equal(t, "cmd-sheet-close", eval[string](one, `document.activeElement.id`))
		assert.Equal(t, "solid rgb(255, 215, 0)", eval[string](one, `(() => { const c = getComputedStyle(document.activeElement); return c.outlineStyle + " " + c.outlineColor })()`), theme)
		one.do(chromedp.KeyEvent(kb.Escape))
		poll[bool](one, `!document.getElementById("cmd-sheet").open`, wait)
	}
	unset := `(() => { delete document.documentElement.dataset.theme; return true })()`
	eval[bool](one, unset)

	// The problems button: the list as a bottom sheet; a row jumps.
	one.tapWS("#ws-tab-schema", "schema")
	assert.Contains(t, eval[string](one, `document.getElementById("problems-button").textContent`), "✖")
	one.click("#problems-button")
	one.dialog("Problems")
	assert.True(t, eval[bool](one, `(() => { const r = document.querySelector("dialog[open]").getBoundingClientRect(); return Math.abs(r.bottom - innerHeight) < 2 && Math.abs(r.width - innerWidth) < 2 })()`), "a bottom sheet")
	one.noHScroll("problems sheet")
	// (Slice 3: the sheet's rows are cards with Go to and the fix.)
	one.cardButton("model.schema_unknown", "schema:notATerm", "Go to")
	one.closed()
	poll[bool](one, `dfPage.workspace === "domain"`, wait)
	assert.Equal(t, "Shop.Order.total", one.state().Ref)

	// Busy: a held command. The problems button is ignored and counted;
	// a tab switches (as the tabs do: it sends nothing); release lands it.
	one.hold()
	one.rawClick("#cmd-open")
	one.do(chromedp.SetValue(chromedp.ID("cmd"), "object show Shop.Order --json"))
	n := eval[int](one, `dfPage.entries.length`)
	one.rawClick("#run")
	poll[bool](one, `!!dfPage.running && !document.getElementById("cmd-sheet").open`, wait)
	ignored := eval[int](one, `dfPage.session.ignored`)
	one.rawClick("#problems-button")
	assert.False(t, one.dialogOpen(), "ignored while busy")
	assert.Equal(t, ignored+1, eval[int](one, `dfPage.session.ignored`), "and counted")
	assert.Contains(t, eval[string](one, `document.getElementById("log-toast").textContent`), "Busy — input ignored")
	one.rawClick("#ws-tab-domain")
	poll[bool](one, `dfPage.workspace === "domain"`, wait)
	one.release()
	poll[bool](one, fmt.Sprintf(`dfPage.entries.length > %d && dfPage.busy === 0`, n), wait)
	assert.Equal(t, 0, eval[int](one, fmt.Sprintf(`dfPage.entries[%d].exit`, n)))
	one.idle()
	one.click("#problems-button")
	one.dialog("Problems")
	one.do(chromedp.KeyEvent(kb.Escape))
	one.closed()

	// More's Export: More closes, then the export dialog (no stacking).
	one.click("#ws-tab-more")
	one.dialog("More")
	one.click("#more-export")
	poll[bool](one, `document.querySelectorAll("dialog[open]").length === 1 && document.getElementById("export-dlg").open`, wait)
	one.click("#export-cancel")
	one.closed()
	// The theme: stored, and applied.
	one.click("#ws-tab-more")
	one.dialog("More")
	one.click("#theme-dark")
	assert.Equal(t, "dark", eval[string](one, `document.documentElement.dataset.theme`))
	one.do(chromedp.KeyEvent(kb.Escape))
	one.closed()

	// Read-only: a second tab's sheet says so; the lock refuses its write
	// and its dry run; the files do not change.
	two := s.tab(t, one.ctx)
	poll[bool](two, `dfPage.project === "sheets" && !dfPage.writable && !document.getElementById("lock-state").hidden`, wait)
	two.size(390, 844, "simple")
	two.noHScroll("read-only at 390")
	assert.Equal(t, "dark", eval[string](two, `document.documentElement.dataset.theme`), "the theme is per viewer")
	two.click("#cmd-open")
	assert.True(t, eval[bool](two, `!document.getElementById("cmd-sheet-ro").hidden`))
	files := two.files()
	refused := two.run("object edit Shop.Order --description 'From two.'")
	assert.Equal(t, 5, refused.Exit, refused.Stderr)
	assert.Contains(t, refused.Stderr, "open in another tab")
	two.click("#cmd-open")
	dryRO := two.run("object edit Shop.Order --description x --dry-run --json")
	assert.Equal(t, 5, dryRO.Exit)
	assert.Equal(t, files, two.files())
}

// cardButton taps the problems sheet's card button (Go to, or the fix by
// its label) of the card with code whose text contains sub.
func (b tab) cardButton(code, sub, label string) {
	b.t.Helper()
	id := eval[string](b, fmt.Sprintf(`(() => {
		const li = [...document.querySelectorAll("dialog[open] li.pcard-p[data-code='%s']")].find((x) => x.textContent.includes(%q));
		const btn = li && [...li.querySelectorAll("button")].find((x) => x.textContent === %q);
		return btn ? btn.id : "";
	})()`, code, sub, label))
	require.NotEmpty(b.t, id, "card %s %s %s", code, sub, label)
	// A real, hit-tested click (mouse events at the button's centre).
	b.rawClick("#" + id)
}

// typed types text with real key events into whatever has the focus.
func (b tab) typed(text string) {
	b.t.Helper()
	for _, r := range text {
		b.do(chromedp.KeyEvent(string(r)))
	}
}

func (b tab) focusIs(id, value string, what string) {
	b.t.Helper()
	poll[bool](b, fmt.Sprintf(`document.activeElement && document.activeElement.id === %q`, id), wait)
	assert.Equal(b.t, value, eval[string](b, `document.getElementById("cmd").value`), what)
}

// A layout change keeps the bar's focus, caret and text: Advanced to
// Simplified opens the sheet around it, Simplified to Advanced docks it;
// keys typed after land in it, with a command held, through an IME
// composition (the move waits for it) and through a storm of flips.
func TestBrowser_SimplifiedFocusFlip(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.create("flip")
	eval[bool](one, `(() => { window.__worker = dfPage.bridge.worker; return true })()`)
	one.size(1360, 900, "advanced")

	// Advanced → Simplified below 1200 (no stored choice).
	one.do(chromedp.Focus(chromedp.ID("cmd")))
	one.typed("vrsion")
	eval[bool](one, `(() => { document.getElementById("cmd").setSelectionRange(1, 1); return true })()`)
	one.size(1194, 834, "simple")
	assert.True(t, eval[bool](one, `document.getElementById("cmd-sheet").open`), "the sheet opens around the bar")
	one.focusIs("cmd", "vrsion", "the text stays")
	assert.Equal(t, 1, eval[int](one, `document.getElementById("cmd").selectionStart`), "and the caret")
	one.typed("e")
	assert.Equal(t, "version", eval[string](one, `document.getElementById("cmd").value`), "keys land in the bar")

	// Simplified with the sheet open → 1200 and wider: docked, focused.
	one.size(1360, 900, "advanced")
	assert.False(t, one.dialogOpen())
	one.focusIs("cmd", "version", "docked, the text kept")
	assert.Equal(t, 2, eval[int](one, `document.getElementById("cmd").selectionStart`), "the caret kept")
	one.do(chromedp.KeyEvent(kb.End))
	one.typed(" --json")
	assert.Equal(t, "version --json", eval[string](one, `document.getElementById("cmd").value`))

	// A flip while a command is held: the run lands; the next line is kept.
	one.hold()
	n := eval[int](one, `dfPage.entries.length`)
	one.rawClick("#run")
	poll[bool](one, `!!dfPage.running`, wait)
	one.do(chromedp.Focus(chromedp.ID("cmd")))
	one.typed("obj")
	one.size(390, 844, "simple")
	one.focusIs("cmd", "obj", "held: the sheet opens around the bar")
	one.typed("ect") //nolint:misspell // the rest of "object", typed while held
	one.release()
	poll[bool](one, fmt.Sprintf(`dfPage.entries.length > %d && dfPage.busy === 0`, n), wait)
	assert.Equal(t, 0, eval[int](one, fmt.Sprintf(`dfPage.entries[%d].exit`, n)))
	one.focusIs("cmd", "object", "the line typed while held")

	// An IME composition: the move waits for compositionend.
	one.size(1360, 900, "advanced")
	one.focusIs("cmd", "object", "docked")
	deferred := eval[int](one, `dfPage.layout.deferred`)
	eval[bool](one, `(() => { document.getElementById("cmd").dispatchEvent(new CompositionEvent("compositionstart", {bubbles: true, data: ""})); return true })()`)
	one.do(chromedp.EmulateViewport(390, 844))
	poll[bool](one, fmt.Sprintf(`innerWidth === 390 && dfPage.layout.deferred > %d`, deferred), wait)
	assert.Equal(t, "advanced", one.layout().Mode, "not while composing")
	assert.True(t, eval[bool](one, `document.querySelector(".bar").parentElement.classList.contains("shell")`))
	eval[bool](one, `(() => { document.getElementById("cmd").dispatchEvent(new CompositionEvent("compositionend", {bubbles: true, data: ""})); return true })()`)
	poll[bool](one, `dfPage.layout.mode === "simple" && document.getElementById("cmd-sheet").open`, wait)
	one.focusIs("cmd", "object", "after the composition")

	// A storm of flips: one sheet at most, the focus and the text intact,
	// the same worker; Simplified ends in the sheet, Advanced docked.
	for i := range 24 {
		w := int64(390)
		if i%2 == 0 {
			w = 1360
		}
		one.do(chromedp.EmulateViewport(w, 900))
	}
	one.size(390, 900, "simple")
	assert.LessOrEqual(t, eval[int](one, `document.querySelectorAll("dialog[open]").length`), 1)
	assert.True(t, eval[bool](one, `document.getElementById("cmd-sheet").open`))
	one.focusIs("cmd", "object", "after the storm (Simplified)")
	for i := range 23 {
		w := int64(1360)
		if i%2 == 0 {
			w = 1194
		}
		one.do(chromedp.EmulateViewport(w, 900))
	}
	one.size(1360, 900, "advanced")
	assert.False(t, one.dialogOpen())
	one.focusIs("cmd", "object", "after the storm (Advanced)")
	assert.True(t, eval[bool](one, `window.__worker === dfPage.bridge.worker && dfPage.project === "flip" && dfPage.writable`))
	assert.Empty(t, eval[string](one, `dfPage.error`))
}

// While a command runs in Simplified, Cancel is in the header (the sheet
// closed onto the Log): it stops the run (run.cancelled, exit 4).
func TestBrowser_SimplifiedCancel(t *testing.T) {
	t.Parallel()
	s := newSession(t, "DOMAINFORGE_EMBED_URL="+hung(t))
	one := s.tab(t, nil)
	// (Start-up focused the docked bar; with the focus there a flip would
	// open the sheet around it.)
	eval[bool](one, `(() => { document.activeElement && document.activeElement.blur(); return true })()`)
	one.size(390, 844, "simple")
	assert.False(t, eval[bool](one, `!!document.getElementById("run-cancel").offsetParent`), "hidden while idle")
	one.click("#cmd-open")
	n := eval[int](one, `dfPage.entries.length`)
	one.do(chromedp.SetValue(chromedp.ID("cmd"), "schema search order"))
	one.rawClick("#run")
	poll[bool](one, `!document.getElementById("cmd-sheet").open && !!document.getElementById("run-cancel").offsetParent`, wait)
	assert.Empty(t, one.small("#run-cancel"))
	one.rawClick("#run-cancel")
	poll[bool](one, fmt.Sprintf(`dfPage.entries.length > %d && dfPage.busy === 0`, n), wait)
	e := entry{}
	require.NoError(t, json.Unmarshal([]byte(eval[string](one, `JSON.stringify(dfPage.entries.at(-1))`)), &e))
	assert.Equal(t, 4, e.Exit, e.Stdout+e.Stderr)
	assert.Contains(t, e.Stderr, "cancelled")
	assert.False(t, eval[bool](one, `!!document.getElementById("run-cancel").offsetParent`), "hidden again")
}
