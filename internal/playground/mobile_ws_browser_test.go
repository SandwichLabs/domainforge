//go:build browser

package playground

// Schema, Generate, Flows, Rules, the problems sheet and the Log in the
// Simplified layout (docs/playground.md, Simplified layout; slice 3 of
// REQ-051): each is reachable and usable at 390×844, 834×1194, 1194×834
// and 1360 Simplified; Map N to Object is one write that undo restores and
// a change since the sheet showed it refuses; Write N files is the CLI's
// gen all; a quick fix runs from the problems sheet; Run this path is the
// CLI's flow simulate --failure; held replies leave taps ignored and
// counted, never queued; long names never scroll the page sideways.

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

// blur drops the focus (a flip to Simplified with the bar focused opens
// the command sheet around it).
func (b tab) blur() {
	b.t.Helper()
	eval[bool](b, `(() => { document.activeElement && document.activeElement.blur(); return true })()`)
}

// swrite runs one write through the session (as a workspace does: logged,
// on the undo stack, the snapshot reloaded) and waits; the bar is in the
// closed command sheet in Simplified.
func (b tab) swrite(argv ...string) {
	b.t.Helper()
	raw, _ := json.Marshal(argv)
	require.True(b.t, eval[bool](b, `dfPage.session.write(`+string(raw)+`).then((r) => r.ok)`), argv)
	b.idle()
}

// undo is the shared undo, as u is, and waits.
func (b tab) undo() {
	b.t.Helper()
	eval[bool](b, `(() => { dfPage.session.undoRedo(false); return true })()`)
	b.idle()
}

// sheetState is dfPage.schema.state.simple.
type sheetState struct {
	Open   string `json:"open"`
	Detail bool   `json:"detail"`
	Shown  string `json:"shown"`
	Maps   int    `json:"maps"`
	N      int    `json:"n"`
}

func (b tab) sheet() sheetState {
	b.t.Helper()
	var s sheetState
	require.NoError(b.t, json.Unmarshal([]byte(eval[string](b, `JSON.stringify(dfPage.schema.state.simple)`)), &s))
	return s
}

// sheetReady waits for the type sheet's rows (fresh suggestions).
func (b tab) sheetReady(id string) {
	b.t.Helper()
	poll[bool](b, fmt.Sprintf(`dfPage.schema.state.simple.open === %q && dfPage.schema.state.suggFresh && dfPage.schema.state.settled && !!document.querySelector("#sc-sheet .ts-rows")`, id), wait)
}

// check sets a sheet box by its field (a real click when it differs).
func (b tab) checkField(field string, on bool) {
	b.t.Helper()
	sel := fmt.Sprintf(`#sc-sheet input[data-field=%q]`, field)
	if eval[bool](b, `document.querySelector(`+fmt.Sprintf("%q", sel)+`).checked`) != on {
		b.click(sel)
	}
	require.Equal(b.t, on, eval[bool](b, `document.querySelector(`+fmt.Sprintf("%q", sel)+`).checked`), field)
}

func TestBrowser_SimplifiedSchema(t *testing.T) {
	t.Parallel()
	s := newSession(t, "DOMAINFORGE_EMBED_URL="+fakeEmbeddings(t))
	one := s.tab(t, nil)
	one.newPurchase("mschema")
	one.blur()
	one.size(390, 844, "simple")
	one.query("type: order")
	require.Contains(t, one.sch().Results, "schema:Order")
	// The cards: a score bar and K/S marks per result; no sideways scroll.
	assert.True(t, eval[bool](one, `!!document.querySelector('#l-results [data-id="schema:Order"] .fillbar') && document.querySelectorAll('#l-results [data-id="schema:Order"] .sig').length === 2`))
	one.noHScroll("schema results at 390")
	// Hybrid, Keyword, Semantic.
	assert.Equal(t, []string{"true", "false", "false"}, eval[[]string](one, `[...document.querySelectorAll("#modes button")].map(b => b.getAttribute("aria-pressed"))`))
	assert.Empty(t, one.small("#modes button"))

	// A tap opens the type's sheet (non-modal: the results stay). While
	// its suggestions are held, Map is off and says why; released, the
	// rows land.
	one.holdMatching("suggest")
	one.rawClick(`#l-results [data-id="schema:Order"]`)
	poll[bool](one, `dfPage.schema.state.simple.open === "schema:Order" && !!document.getElementById("ts-map")`, wait)
	assert.True(t, eval[bool](one, `document.getElementById("ts-map").disabled`), "no rows yet: Map is off")
	assert.Contains(t, eval[string](one, `document.getElementById("sc-sheet").textContent`), "Reading the mapping suggestions")
	one.release()
	one.sheetReady("schema:Order")
	assert.False(t, one.dialogOpen(), "the type sheet is not modal")
	assert.True(t, one.visible("l-results"))
	one.noHScroll("type sheet at 390")
	one.checkField("orderNumber", true)
	one.checkField("orderDate", true)
	for _, f := range []string{"customer", "orderStatus", "notes"} {
		if eval[bool](one, fmt.Sprintf(`(() => { const b = document.querySelector('#sc-sheet input[data-field=%q]'); return !!b && !b.disabled })()`, f)) {
			one.checkField(f, false)
		}
	}
	sh := one.sheet()
	require.Equal(t, 2, sh.N)
	assert.Equal(t, "Map 2 to Purchase", eval[string](one, `document.getElementById("ts-map").textContent`))
	assert.Contains(t, sh.Shown, "schema map Ordering.Purchase schema:Order --field orderNumber=")
	assert.Contains(t, sh.Shown, "--field orderDate=")
	undo := one.state().Undo
	acts := one.actions()
	before := one.files()

	// Map 2: one write (one Log action, one undo step); the line sent is
	// the one shown.
	one.click("#ts-map")
	one.idle()
	assert.Equal(t, acts+1, one.actions(), "one write")
	assert.Equal(t, undo+1, one.state().Undo, "one undo step")
	assert.Equal(t, sh.Shown, one.lastLine())
	fs := one.purchaseFields()
	assert.NotEmpty(t, fs["orderNumber"])
	assert.NotEmpty(t, fs["orderDate"])
	assert.Empty(t, fs["notes"])
	// Undo restores every file.
	one.undo()
	assert.Equal(t, before, one.files(), "undo restores")

	// The files change behind the page (another tab, not reloaded yet):
	// the object and its fields have identities, so Map sends no shown
	// stamp (docs/playground.md, Writes aimed at what was shown); core
	// resolves them by name, the map lands on the files as they are and the
	// change behind the page is kept; undo restores those files.
	one.click(`#l-results [data-id="schema:Order"]`)
	one.sheetReady("schema:Order")
	one.checkField("orderNumber", true)
	one.behind("object", "field", "add", "Ordering.Purchase", "extra", "string")
	changed := one.files()
	acts = one.actions()
	one.click("#ts-map")
	one.idle()
	assert.Equal(t, acts+1, one.actions())
	landed := one.files()
	assert.NotEqual(t, changed, landed, "the map landed")
	kept := 0
	for p, c := range changed {
		if strings.Contains(c, "name: extra") {
			kept++
			assert.Contains(t, landed[p], "name: extra", "the change behind the page is kept")
		}
	}
	assert.Equal(t, 1, kept)
	one.undo()
	assert.Equal(t, changed, one.files(), "undo restores the files the map found")

	// Held: Map is in flight; another tap is ignored and counted, never
	// queued; released, exactly one write lands.
	one.sheetReady("schema:Order")
	one.checkField("orderNumber", true)
	acts = one.actions()
	ignored := eval[int](one, `dfPage.session.ignored`)
	one.hold()
	one.rawClick("#ts-map")
	poll[bool](one, `dfPage.session.S.writing`, wait)
	// A write button is disabled while blocked (the frame's rule): the tap
	// reaches nothing, so nothing is counted or sent.
	assert.True(t, eval[bool](one, `document.getElementById("ts-map").disabled`))
	one.rawClick("#ts-map")
	assert.Equal(t, ignored, eval[int](one, `dfPage.session.ignored`))
	one.release()
	one.idle()
	assert.Equal(t, acts+1, one.actions(), "one write, not two")

	// An object mapped to another type: Map asks first; Map in the
	// confirm is the one write.
	one.swrite("schema", "map", "Ordering.Purchase", "schema:Invoice")
	one.click(`#l-results [data-id="schema:Order"]`)
	one.sheetReady("schema:Order")
	one.checkField("orderNumber", true)
	acts = one.actions()
	one.click("#ts-map")
	one.dialog("Map Ordering.Purchase to schema:Order")
	// A read landing while it asks (show, tree) is no change.
	eval[bool](one, `(() => { dfPage.schema.render(); return true })()`)
	one.click(`dialog[open] [data-action="confirm"]`)
	one.closed()
	one.idle()
	assert.Equal(t, acts+1, one.actions())
	assert.True(t, one.visible("s-toast"), "the sheet's message is on screen")
	assert.Contains(t, eval[string](one, `document.getElementById("s-toast").textContent`), "Mapped Ordering.Purchase to schema:Order")
	assert.Equal(t, "schema:Order", eval[string](one, `dfPage.session.S.snap.doc.contexts.find((c) => c.name === "Ordering").objects.find((o) => o.name === "Purchase").schema`))

	// All props and Batch suggest: the main pane behind ‹ Back.
	one.sheetReady("schema:Order")
	one.click("#ts-all")
	poll[bool](one, `document.getElementById("ws-schema").dataset.detail === "1" && dfPage.schema.state.tab === "Properties"`, wait)
	assert.False(t, one.visible("s-search"))
	one.noHScroll("All props at 390")
	one.click("#sc-back")
	poll[bool](one, `document.getElementById("ws-schema").dataset.detail === "0"`, wait)
	one.click("#sc-batch-open")
	poll[bool](one, `dfPage.schema.state.batch.on && document.getElementById("ws-schema").dataset.detail === "1"`, wait)
	poll[bool](one, `dfPage.schema.state.batchSettled`, wait)
	one.noHScroll("batch at 390")
	one.click("#sc-back")
	poll[bool](one, `!dfPage.schema.state.batch.on`, wait)

	// Advanced draws none of it.
	one.size(1360, 900, "advanced")
	for _, id := range []string{"sc-sheet", "sc-back", "sc-batch-open"} {
		assert.False(t, one.visible(id), "Advanced draws no %s", id)
	}
}

func TestBrowser_SimplifiedGenerate(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.example("commerce", "mgen")
	one.generateWS()
	one.blur()
	one.size(390, 844, "simple")
	one.genSettled()
	one.noHScroll("generate at 390")
	assert.Empty(t, one.small("#g-foot button, #g-tgts button"))
	st := one.gen()
	n := 0
	for _, f := range st.Files {
		if f.Status != "unchanged" && f.Status != "stale" && f.Path != "gen/.manifest" {
			n++
		}
	}
	require.Positive(t, n)
	assert.Equal(t, fmt.Sprintf("Write %d files", n), eval[string](one, `document.getElementById("g-write").textContent`))
	// A tap on an output shows its diff (a new file's preview).
	one.click(fmt.Sprintf(`#l-outputs [data-path=%q]`, "gen/openapi.yaml"))
	one.genSettled()
	assert.Equal(t, "Preview", one.gen().Tab, "a new file shows its preview")

	// While a dry run is held, Write is off and a tap says the run is
	// updating; released, it is current again.
	one.holdMatching("--dry-run")
	eval[bool](one, `(() => { dfPage.session.reload("foreign"); return true })()`)
	poll[bool](one, `dfPage.generate.state.running`, wait)
	assert.Equal(t, "true", eval[string](one, `document.getElementById("g-write").getAttribute("aria-disabled")`))
	before := one.files()
	one.rawClick("#g-write")
	assert.Contains(t, one.gen().Toast, "updating")
	assert.Equal(t, before, one.files())
	one.release()
	one.genSettled()

	// Write N files is the CLI's gen all on the same files.
	src := t.TempDir()
	writeFiles(t, src, one.files())
	out, code := native(t, s.bin, s.env, src, "gen", "all")
	require.Equal(t, 0, code, out)
	want := localFiles(t, src)
	// Held: the write is in flight; a second tap is ignored and counted.
	ignored := eval[int](one, `dfPage.session.ignored`)
	one.hold()
	one.rawClick("#g-write")
	poll[bool](one, `dfPage.session.S.writing`, wait)
	one.rawClick("#g-write")
	assert.Equal(t, ignored+1, eval[int](one, `dfPage.session.ignored`))
	one.release()
	one.idle()
	got := one.files()
	for p, c := range want {
		if strings.HasPrefix(p, "gen/") && p != "gen/.manifest" {
			assert.Equal(t, c, got[p], p)
		}
	}
	for p := range got {
		if strings.HasPrefix(p, "gen/") {
			_, ok := want[p]
			assert.True(t, ok, "the page wrote %s, gen all did not", p)
		}
	}
	one.genSettled()
	assert.Equal(t, "Up to date", eval[string](one, `document.getElementById("g-write").textContent`))

	// A target toggle is gen disable, one undo step; undo enables it again.
	name := eval[string](one, `document.querySelector("#g-tgts button[aria-pressed=true]").dataset.name`)
	undo := one.state().Undo
	one.click(fmt.Sprintf(`#g-tgts button[data-name=%q]`, name))
	one.genSettled()
	assert.Contains(t, one.lastLine(), "gen disable "+name)
	assert.Equal(t, undo+1, one.state().Undo)
	assert.Equal(t, "false", eval[string](one, fmt.Sprintf(`document.querySelector('#g-tgts button[data-name=%q]').getAttribute("aria-pressed")`, name)))
	// Held: a toggle's write in flight; another tap is ignored and counted.
	ignored = eval[int](one, `dfPage.session.ignored`)
	acts := one.actions()
	one.hold()
	one.rawClick(fmt.Sprintf(`#g-tgts button[data-name=%q]`, name))
	poll[bool](one, `dfPage.session.S.writing`, wait)
	one.rawClick(fmt.Sprintf(`#g-tgts button[data-name=%q]`, name))
	assert.Equal(t, ignored+1, eval[int](one, `dfPage.session.ignored`))
	one.release()
	one.genSettled()
	assert.Equal(t, acts+1, one.actions(), "one write")
	assert.Equal(t, "true", eval[string](one, fmt.Sprintf(`document.querySelector('#g-tgts button[data-name=%q]').getAttribute("aria-pressed")`, name)))
	// The footer stays on screen above the bar.
	assert.True(t, eval[bool](one, `(() => { const r = document.getElementById("g-foot").getBoundingClientRect(); const bar = document.querySelector(".tabs").getBoundingClientRect(); return r.bottom <= bar.top + 1 && r.top >= 0 })()`), "the footer is above the bar")
	// The Check tab is reachable.
	assert.True(t, eval[bool](one, `[...document.querySelectorAll("#g-tabs [role=tab]")].some((b) => b.textContent === "Check" && !!b.offsetParent)`))
	// Read-only: the second tab's Write says why.
	two := s.tab(t, one.ctx)
	poll[bool](two, `dfPage.project === "mgen" && !dfPage.writable`, wait)
	two.size(390, 844, "simple")
	two.generateWS()
	assert.Equal(t, "true", eval[string](two, `document.getElementById("g-write").getAttribute("aria-disabled")`))
}

func TestBrowser_SimplifiedProblemsSheet(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.applied("mprobs", fixDoc)
	one.blur()
	one.size(390, 844, "simple")
	one.click("#problems-button")
	one.dialog("Problems")
	one.noHScroll("problems sheet")
	all := eval[int](one, `document.querySelectorAll("dialog[open] li.pcard-p").length`)
	errs := eval[int](one, `document.querySelectorAll("dialog[open] li.pcard-p.error").length`)
	require.Positive(t, errs)
	one.click("#pf-error")
	assert.Equal(t, errs, eval[int](one, `document.querySelectorAll("dialog[open] li.pcard-p").length`))
	assert.Equal(t, "true", eval[string](one, `document.getElementById("pf-error").getAttribute("aria-pressed")`))
	one.click("#pf-warning")
	assert.Equal(t, 0, eval[int](one, `document.querySelectorAll("dialog[open] li.pcard-p.error").length`))
	one.click("#pf-all")
	assert.Equal(t, all, eval[int](one, `document.querySelectorAll("dialog[open] li.pcard-p").length`))
	assert.Empty(t, one.small("dialog[open] .pp-actions button, dialog[open] .prob-filter button"))

	// Busy: a held write; Fix is ignored and counted, the sheet stays.
	before := one.files()
	undo := one.state().Undo
	one.do(chromedp.Click(chromedp.ID("pf-all")))
	ignored := eval[int](one, `dfPage.session.ignored`)
	one.hold()
	eval[bool](one, `(() => { dfPage.session.write(["object", "edit", "Shop.Order", "--description", "held"]); return true })()`)
	poll[bool](one, `dfPage.session.S.writing`, wait)
	one.cardButton("model.schema_unknown", "schema:notATerm", "Fix")
	assert.True(t, one.dialogOpen(), "the sheet stays")
	assert.Equal(t, ignored+1, eval[int](one, `dfPage.session.ignored`))
	one.release()
	one.idle()
	held := one.files()
	assert.NotEqual(t, before, held)

	// The quick fix: one write (the field marked custom), undo restores.
	one.click("#problems-button")
	one.dialog("Problems")
	one.cardButton("model.schema_unknown", "schema:notATerm", "Fix")
	one.closed()
	one.idle()
	assert.Contains(t, one.lastLine(), "object field edit Shop.Order.total --custom")
	assert.Equal(t, undo+2, one.state().Undo)
	one.undo()
	assert.Equal(t, held, one.files())

	// Stale: the element goes behind the open sheet (another tab's write
	// landing); its Fix is refused, nothing written.
	one.click("#problems-button")
	one.dialog("Problems")
	one.behind("object", "field", "rm", "Shop.Order.total", "--yes")
	eval[bool](one, `(() => { dfPage.session.reload("foreign"); return true })()`)
	poll[bool](one, `dfPage.busy === 0 && document.getElementById("problems-note").textContent.includes("changed")`, wait)
	gone := one.files()
	one.cardButton("model.schema_unknown", "schema:notATerm", "Fix")
	poll[bool](one, `document.getElementById("problems-note").textContent.includes("gone")`, wait)
	assert.Equal(t, gone, one.files(), "refused: nothing written")
	one.do(chromedp.KeyEvent(kb.Escape))
	one.closed()
}

func TestBrowser_SimplifiedFlows(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("mflows")
	one.flows()
	one.blur()
	one.size(390, 844, "simple")
	one.noHScroll("flows lists at 390")
	one.click(`#l-fflows [data-ref="Ordering.PlaceOrder"]`)
	poll[bool](one, `document.getElementById("ws-flows").dataset.detail === "1" && !!document.getElementById("fs-run")`, wait)
	assert.False(t, one.visible("l-fflows"), "a phone shows one screen")
	one.noHScroll("lane at 390")
	assert.GreaterOrEqual(t, eval[int](one, `document.querySelectorAll("#fw-lane .step-card").length`), 2)
	paths := eval[int](one, `document.querySelectorAll("#fw-lane [id^=fs-path-]").length`)
	require.Positive(t, paths)

	// Run flow: x's run; Run this path: --failure STEP=WHEN, as the CLI.
	one.click("#fs-run")
	poll[bool](one, `!!dfPage.flows.state.run && !dfPage.flows.state.run.busy && !!dfPage.flows.state.run.end`, wait)
	assert.True(t, one.visible("fs-end"))
	step := eval[string](one, `[...document.querySelectorAll("#fw-lane [id^=fs-path-]")].pop().dataset.step`)
	when := eval[string](one, `[...document.querySelectorAll("#fw-lane [id^=fs-path-]")].pop().dataset.when`)
	eval[bool](one, `(() => { [...document.querySelectorAll("#fw-lane [id^=fs-path-]")].pop().click(); return true })()`)
	poll[bool](one, `!dfPage.flows.state.run.busy`, wait)
	run := one.fw().Run
	require.NotNil(t, run)
	assert.Contains(t, run.Argv, "--failure")
	assert.Contains(t, run.Argv, step+"="+when)
	assert.NotContains(t, eval[string](one, `document.getElementById("fs-runs").textContent`), "--failure", "Runs: is Run flow's own line")
	nat, code := native(t, s.bin, s.env, nativeCheckout(t, s, "mflows-path"), append(append([]string{}, run.Argv...), "--json")...)
	require.Equal(t, 0, code, nat)
	var env struct {
		Data struct {
			End   string `json:"end"`
			Steps []struct {
				Command string `json:"command"`
				Outcome string `json:"outcome"`
			} `json:"steps"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(nat), &env))
	assert.Equal(t, env.Data.End, run.End)
	var outs []string
	for _, x := range env.Data.Steps {
		outs = append(outs, x.Command+" "+x.Outcome)
	}
	assert.Equal(t, outs, run.Outcomes)

	// Held: a run in flight; Run flow again says so and sends nothing.
	one.hold()
	one.rawClick("#fs-run")
	poll[bool](one, `dfPage.flows.state.run.busy`, wait)
	reqs := eval[int](one, `window.__held.length`)
	one.rawClick("#fs-run")
	assert.Equal(t, reqs, eval[int](one, `window.__held.length`), "no second run")
	one.release()
	one.fsettled()

	// Held: Run this path in flight; Run flow says the flow is running.
	one.hold()
	eval[bool](one, `(() => { [...document.querySelectorAll("#fw-lane [id^=fs-path-]")].pop().click(); return true })()`)
	poll[bool](one, `dfPage.flows.state.run.busy`, wait)
	reqs = eval[int](one, `window.__held.length`)
	one.rawClick("#fs-run")
	assert.Equal(t, reqs, eval[int](one, `window.__held.length`), "no second run")
	assert.Contains(t, one.fw().Toast, "running")
	one.release()
	one.fsettled()
	// The lanes: each instance a column; a step card in its instance's.
	assert.True(t, eval[bool](one, `document.getElementById("fw-lane").classList.contains("lanes")`), "the instances are lanes")
	// A tap on a step card edits the step; + Add step adds one.
	one.click("#fs-step-0")
	poll[bool](one, `(document.querySelector("dialog[open]") || {}).textContent?.includes("Edit step") || false`, wait)
	one.do(chromedp.KeyEvent(kb.Escape))
	one.closed()
	one.click("#fs-add-step")
	poll[bool](one, `!!document.querySelector("dialog[open]")`, wait)
	one.do(chromedp.KeyEvent(kb.Escape))
	one.closed()
	assert.True(t, eval[bool](one, `(() => { const r = document.getElementById("fs-foot").getBoundingClientRect(); return r.top >= 0 && r.bottom <= innerHeight })()`), "Run flow is on screen")

	// Back to the lists; a machine opens its diagram.
	one.click("#f-back")
	poll[bool](one, `document.getElementById("ws-flows").dataset.detail === "0"`, wait)
	one.click(`#l-fmachines li[data-index="0"]`)
	poll[bool](one, `document.getElementById("ws-flows").dataset.detail === "1" && dfPage.flows.state.tab !== "Swimlane"`, wait)
	one.noHScroll("machine at 390")
}

func TestBrowser_SimplifiedRules(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("mrules")
	one.rules()
	one.blur()
	one.size(390, 844, "simple")
	one.noHScroll("rule sets at 390")
	one.click(`#l-rsets [data-ref="Ordering.Order"]`)
	poll[bool](one, `document.getElementById("ws-rules").dataset.show === "rules"`, wait)
	one.click(`#l-rrules [data-ref="R-001"]`)
	poll[bool](one, `document.getElementById("ws-rules").dataset.detail === "1" && !!document.getElementById("rs-test")`, wait)
	one.noHScroll("rule at 390")
	assert.Contains(t, eval[string](one, `document.getElementById("rs-runs").textContent`), "rule report --rule R-001")
	assert.Empty(t, one.small("#rs-foot button"))
	// Run tests: a read; the cases show their marks.
	one.click("#rs-test")
	poll[bool](one, `!!dfPage.rules.state.run && !dfPage.rules.state.run.running`, wait)
	st := one.rw()
	require.NotNil(t, st.Run)
	assert.Positive(t, st.Run.Passed+st.Run.Failed)
	assert.Contains(t, one.rBody(), "✓")
	// Held: + Add case while a write is in flight is ignored and counted.
	ignored := eval[int](one, `dfPage.session.ignored`)
	one.hold()
	eval[bool](one, `(() => { dfPage.session.write(["object", "edit", "Ordering.Order", "--description", "held"]); return true })()`)
	poll[bool](one, `dfPage.session.S.writing`, wait)
	one.rawClick("#rs-add")
	assert.False(t, one.dialogOpen())
	assert.Equal(t, ignored+1, eval[int](one, `dfPage.session.ignored`))
	one.release()
	one.idle()
	// From the Tests tab too: + Add case is the case form, Edit rule the
	// rule editor (never the case under the cursor), Run tests the rule's.
	eval[bool](one, `(() => { [...document.querySelectorAll("#r-tabs [role=tab]")].find((b) => b.textContent === "Tests").click(); return true })()`)
	poll[bool](one, `dfPage.rules.state.tab === "Tests"`, wait)
	one.click("#rs-add")
	one.dialog("case")
	one.do(chromedp.KeyEvent(kb.Escape))
	one.closed()
	one.click("#rs-edit")
	one.dialog("R-001")
	assert.NotContains(t, eval[string](one, `document.querySelector("dialog[open] .panel-head").textContent`), "case")
	one.do(chromedp.KeyEvent(kb.Escape))
	one.closed()
	// Held: a test run in flight; released, its results land.
	one.hold()
	one.rawClick("#rs-test")
	poll[bool](one, `!!dfPage.rules.state.run && dfPage.rules.state.run.running`, wait)
	one.release()
	poll[bool](one, `!dfPage.rules.state.run.running`, wait)
	assert.Positive(t, one.rw().Run.Passed+one.rw().Run.Failed)
	assert.True(t, eval[bool](one, `(() => { const r = document.getElementById("rs-foot").getBoundingClientRect(); return r.top >= 0 && r.bottom <= innerHeight })()`), "the rule's buttons are on screen")
	// Split from 744: the lists beside the rule (TabletLandscape).
	one.size(1194, 834, "simple")
	assert.True(t, one.visible("l-rrules") && one.visible("rs-test"))
	one.noHScroll("rules at 1194")
}

func TestBrowser_SimplifiedLog(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.applied("mlog", fixDoc)
	ok(t, one.run("object edit Shop.Order --description 'A'"))
	bad := one.run("object show Nope")
	require.NotEqual(t, 0, bad.Exit)
	one.run("validate --json")
	one.blur()
	one.size(390, 844, "simple")
	one.click("#ws-tab-more")
	one.dialog("More")
	one.tapWS("#more-command", "command")
	one.closed()
	poll[bool](one, `document.querySelectorAll("#log-simple .log-card").length >= 3`, wait)
	one.noHScroll("log at 390")
	assert.Empty(t, one.small("#log-simple button"))
	// Newest first; the failed one is ✖; validate's counts show.
	first := eval[string](one, `document.querySelector("#log-simple .log-card .log-line").textContent`)
	assert.Contains(t, first, "validate")
	assert.Contains(t, eval[string](one, `document.querySelector("#log-simple .log-card .log-count").textContent`), "✖")
	// Filters.
	one.click("#lf-writes")
	for _, l := range eval[[]string](one, `[...document.querySelectorAll("#log-simple .log-line")].map(x => x.textContent)`) {
		assert.NotContains(t, l, "object show Nope")
	}
	one.click("#lf-err")
	assert.True(t, eval[bool](one, `[...document.querySelectorAll("#log-simple .log-line")].some(x => x.textContent.includes("object show Nope"))`))
	// Expand, and Run again: the line in the command sheet, nothing sent.
	n := eval[int](one, `dfPage.entries.length`)
	id := eval[string](one, `document.querySelector("#log-simple .log-card").id`)
	one.click("#" + id)
	assert.Equal(t, "true", eval[string](one, `document.getElementById(`+fmt.Sprintf("%q", id)+`).getAttribute("aria-expanded")`))
	one.click("#lc-again-" + strings.TrimPrefix(id, "lc-"))
	poll[bool](one, `document.getElementById("cmd-sheet").open`, wait)
	assert.Equal(t, "validate --json", eval[string](one, `document.getElementById("cmd").value`), "the newest card's line")
	// Run again only for the bar's real commands: none for a workspace's
	// write, an undo (project restore -f -) or a run with Input.
	eval[bool](one, `(() => { document.getElementById("cmd-sheet").close(); return true })()`)
	one.swrite("object", "edit", "Shop.Order", "--description", "B")
	one.undo()
	items := eval[[]bool](one, `dfPage.logCards.state().items.map((x) => x.again)`)
	kinds := eval[[]string](one, `dfPage.logCards.state().items.map((x) => x.kind + " " + x.shown)`)
	for i, k := range kinds {
		want := strings.HasPrefix(k, "run domainforge ") && !strings.Contains(k, " -f -") // an Input (stdin) run has none
		assert.Equal(t, want, items[i], k)
	}
	assert.True(t, eval[bool](one, `dfPage.logCards.state().items.some((x) => x.shown.includes("project restore"))`), "undo is logged")
	assert.Equal(t, n, eval[int](one, `dfPage.entries.length`), "Run again sends nothing by itself")
}

// Every workspace at the four sizes: reachable, no sideways scroll with
// long names, 44 px targets in the new controls.
func TestBrowser_SimplifiedSizes(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("msizes")
	long := "Very" + strings.Repeat("Long", 18) + "Name"
	ok(t, one.run("object add Ordering."+long+" --kind aggregate"))
	ok(t, one.run("object field add Ordering."+long+" "+strings.ToLower(long)+" string"))
	ok(t, one.run("rule add Ordering."+long+" --expression 'size(self."+strings.ToLower(long)+") > 0'"))
	ok(t, one.run("flow add Ordering."+long))
	ok(t, one.run("flow step add Ordering."+long+" "+long+" --aggregate "+long))
	one.blur()
	for _, c := range []struct{ w, h int }{{390, 844}, {834, 1194}, {1194, 834}, {1360, 900}} {
		name := fmt.Sprintf("%dx%d", c.w, c.h)
		if c.w >= 1200 {
			one.size(c.w, c.h, "advanced")
			one.click("#layout-simple")
		}
		one.size(c.w, c.h, "simple")
		for _, ws := range []string{"schema", "generate", "flows", "rules", "command"} {
			if one.layout().Nav == "bar" && (ws == "flows" || ws == "rules" || ws == "command") {
				one.click("#ws-tab-more")
				one.dialog("More")
				one.tapWS("#more-"+ws, ws)
				one.closed()
			} else {
				one.tapWS("#ws-tab-"+ws, ws)
			}
			one.idle()
			one.noHScroll(name + " " + ws)
		}
		// The long flow's lane and the long rule.
		one.tapWS("#ws-tab-domain", "domain")
		one.flows()
		one.click(fmt.Sprintf(`#l-fflows [data-ref=%q]`, "Ordering."+long))
		poll[bool](one, `!!document.getElementById("fs-run")`, wait)
		one.noHScroll(name + " long lane")
		assert.Empty(t, one.small("#fs-foot button, #fw-lane .fail-foot button"), name)
		one.tapWS("#ws-tab-domain", "domain")
		one.rules()
		one.click(fmt.Sprintf(`#l-rsets [data-ref=%q]`, "Ordering."+long))
		one.idle()
		one.noHScroll(name + " long rules")
		one.tapWS("#ws-tab-domain", "domain")
		one.click("#problems-button")
		one.dialog("Problems")
		one.noHScroll(name + " problems sheet")
		one.do(chromedp.KeyEvent(kb.Escape))
		one.closed()
	}
	// Back to Advanced at 1360: none of it drawn.
	one.click("#layout-advanced")
	one.size(1360, 900, "advanced")
	for _, id := range []string{"g-foot", "g-simple", "log-simple", "f-back", "r-back", "rs-new"} {
		assert.False(t, one.visible(id), "Advanced draws no %s", id)
	}
}

// twiceFlow is a hand-written flow whose two steps share a command: Run
// this path must name the step it shows by its number.
const twiceFlow = `name: Twice
steps:
  - command: PlaceOrder
    aggregate: Order
    event: OrderPlaced
    failures:
      - when: The first one fails
  - command: PlaceOrder
    aggregate: Order
    event: OrderPlaced
    failures:
      - when: The second one fails
`

func TestBrowser_SimplifiedFlowPathByNumber(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("mtwice")
	one.plant("mtwice", "contexts/ordering/flows/twice.yaml", []byte(twiceFlow))
	eval[bool](one, `(() => { dfPage.session.reload("foreign"); return true })()`)
	one.idle()
	one.flows()
	one.blur()
	one.size(390, 844, "simple")
	one.click(`#l-fflows [data-ref="Ordering.Twice"]`)
	poll[bool](one, `!!document.getElementById("fs-run") && document.querySelectorAll("#fw-lane [id^=fs-path-]").length === 2`, wait)
	// The second step's path: --failure 2=WHEN, never the first step's.
	eval[bool](one, `(() => { [...document.querySelectorAll("#fw-lane [id^=fs-path-]")][1].click(); return true })()`)
	poll[bool](one, `!!dfPage.flows.state.run && !dfPage.flows.state.run.busy && !!dfPage.flows.state.run.end`, wait)
	run := one.fw().Run
	require.NotNil(t, run)
	assert.Contains(t, run.Argv, "2=The second one fails")
	native1 := t.TempDir()
	writeFiles(t, native1, one.files())
	nat, code := native(t, s.bin, s.env, native1, append(append([]string{}, run.Argv...), "--json")...)
	require.Contains(t, []int{0, 1}, code, nat)
	var env struct {
		Data struct {
			End   string `json:"end"`
			Steps []struct {
				Command string `json:"command"`
				Outcome string `json:"outcome"`
			} `json:"steps"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(nat), &env))
	assert.Equal(t, env.Data.End, run.End)
	var outs []string
	for _, x := range env.Data.Steps {
		outs = append(outs, x.Command+" "+x.Outcome)
	}
	assert.Equal(t, outs, run.Outcomes)
	// The choice was that run's only: Run flow is the plain one.
	one.click("#fs-run")
	poll[bool](one, `!dfPage.flows.state.run.busy`, wait)
	for _, a := range one.fw().Run.Argv {
		assert.NotEqual(t, "--failure", a, "a later Run flow carries no chosen path")
	}
	assert.NotContains(t, eval[string](one, `document.getElementById("fs-runs").textContent`), "--failure")
}

// Every new tap handler under the busy rule: while a write is held, each
// tap is ignored and counted (a write button is disabled instead), and
// nothing opens or is sent.
func TestBrowser_SimplifiedBusyTaps(t *testing.T) {
	t.Parallel()
	s := newSession(t, "DOMAINFORGE_EMBED_URL="+fakeEmbeddings(t))
	one := s.tab(t, nil)
	one.newPurchase("mbusy")
	one.blur()
	one.size(390, 844, "simple")
	one.query("type: order")
	one.click(`#l-results [data-id="schema:Order"]`)
	one.sheetReady("schema:Order")
	held := func(what string, tap func()) {
		t.Helper()
		ignored := eval[int](one, `dfPage.session.ignored`)
		acts := one.actions()
		one.hold()
		eval[bool](one, `(() => { dfPage.session.write(["object", "edit", "Ordering.Order", "--description", "held"]); return true })()`)
		poll[bool](one, `dfPage.session.S.writing`, wait)
		tap()
		assert.Equal(t, ignored+1, eval[int](one, `dfPage.session.ignored`), "%s: ignored and counted", what)
		assert.False(t, one.dialogOpen(), "%s: nothing opens", what)
		one.release()
		one.idle()
		assert.Equal(t, acts+1, one.actions(), "%s: only the held write", what)
	}
	box := `#sc-sheet input[data-field="` + eval[string](one, `document.querySelector("#sc-sheet .ts-rows input:not(:disabled)").dataset.field`) + `"]`
	was := eval[bool](one, `document.querySelector('`+box+`').checked`)
	held("a sheet box", func() { one.rawClick(box) })
	assert.Equal(t, was, eval[bool](one, `document.querySelector('`+box+`').checked`), "the box is put back")
	held("the sheet's All props", func() { one.rawClick("#ts-all") })
	held("Batch suggest", func() { one.rawClick("#sc-batch-open") })
	one.tapWS("#ws-tab-generate", "generate")
	one.genSettled()
	held("a target toggle", func() { one.rawClick("#g-tgts button") })
	one.click("#ws-tab-more")
	one.dialog("More")
	one.tapWS("#more-flows", "flows")
	one.closed()
	one.click(`#l-fflows [data-ref="Ordering.PlaceOrder"]`)
	poll[bool](one, `!!document.getElementById("fs-run")`, wait)
	held("a step card", func() { one.rawClick("#fs-step-0") })
	held("Run this path", func() { one.rawClick("#fw-lane [id^=fs-path-]") })
	held("Run flow", func() { one.rawClick("#fs-run") })
	held("‹ Flows", func() { one.rawClick("#f-back") })
	one.click("#ws-tab-more")
	one.dialog("More")
	one.tapWS("#more-rules", "rules")
	one.closed()
	one.click(`#l-rsets [data-ref="Ordering.Order"]`)
	one.click(`#l-rrules [data-ref="R-001"]`)
	poll[bool](one, `!!document.getElementById("rs-test")`, wait)
	held("Run tests", func() { one.rawClick("#rs-test") })
	held("Edit rule", func() { one.rawClick("#rs-edit") })
	held("Suggest cases", func() { one.rawClick("#rs-suggest") })
	one.click("#problems-button")
	one.dialog("Problems")
	go1 := eval[string](one, `document.querySelector("dialog[open] [id^=pc-go-]").id`)
	ignored := eval[int](one, `dfPage.session.ignored`)
	one.hold()
	eval[bool](one, `(() => { dfPage.session.write(["object", "edit", "Ordering.Order", "--description", "held2"]); return true })()`)
	poll[bool](one, `dfPage.session.S.writing`, wait)
	one.rawClick("#" + go1)
	assert.True(t, one.dialogOpen(), "Go to while busy: the sheet stays")
	assert.Equal(t, ignored+1, eval[int](one, `dfPage.session.ignored`))
	one.release()
	one.idle()
	one.do(chromedp.KeyEvent(kb.Escape))
	one.closed()

	// #s-toast is the workspace's that showed it: another's empty toast
	// leaves it.
	eval[bool](one, `(() => { dfPage.rules.toast(""); dfPage.flows.toast("from flows"); return true })()`)
	assert.Equal(t, "from flows", eval[string](one, `document.getElementById("s-toast").textContent`))
	eval[bool](one, `(() => { dfPage.schema.toast(""); return true })()`)
	assert.True(t, one.visible("s-toast"), "another workspace's empty toast keeps it")
	eval[bool](one, `(() => { dfPage.flows.toast(""); return true })()`)
	assert.False(t, one.visible("s-toast"), "its own clears it")
}
