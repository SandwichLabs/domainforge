//go:build browser

package playground

import (
	"fmt"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// No database on the server: Schema says so with the server's answer and
// never searches (the playground never downloads one); its keys say why.
func TestBrowser_SchemaNoDatabase(t *testing.T) {
	t.Parallel()
	s := newSession(t, "XDG_DATA_HOME="+t.TempDir())
	one := s.tab(t, nil)
	one.create("nodb")
	one.schemaWS()
	st := one.sch()
	require.Equal(t, "missing", st.Status)
	msg := eval[string](one, `document.getElementById("sch-msg").textContent`)
	assert.Contains(t, msg, "no schema.org database installed")
	assert.Contains(t, msg, "never downloads")
	assert.Contains(t, eval[string](one, `document.getElementById("schema-info").textContent`), "no schema.org database")
	one.query("customer order")
	st = one.sch()
	assert.Equal(t, 0, st.Runs, "no search without a database")
	assert.Empty(t, st.Results)
	one.press(kb.Escape)
	one.skeys("m")
	assert.Contains(t, one.sch().Toast, "Search for a type first")
	one.click(`#db-again`)
	one.settled()
	assert.Equal(t, "missing", one.sch().Status)
	assert.Equal(t, 0, one.actions())
}

// A read-only tab searches (reads), but every mapping is refused up front.
func TestBrowser_SchemaReadOnlyTab(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.newPurchase("ro")
	two := s.tab(t, one.ctx)
	poll[bool](two, `dfPage.project === "ro" && !dfPage.writable`, wait)
	two.domain()
	two.click(`#l-contexts [data-name="Ordering"]`)
	two.click(`#l-objects [data-name="Purchase"]`)
	two.keys("s")
	poll[bool](two, `dfPage.workspace === "schema"`, wait)
	two.settled()
	two.query("type: order")
	two.to("schema:Order")
	assert.True(t, eval[bool](two, `document.getElementById("sb-map").disabled`), "the write buttons are off")
	two.skeys(kb.Enter, "m")
	assert.Contains(t, two.sch().Toast, "Read-only")
	two.skeys("a")
	assert.Contains(t, two.sch().Toast, "Read-only")
	two.skeys("u")
	assert.Contains(t, two.sch().Toast, "Read-only")
	two.skeys("c")
	assert.Contains(t, two.sch().Toast, "Read-only")
	assert.Equal(t, "schema", eval[string](two, `dfPage.workspace`), "c opened no form in Domain")
	assert.False(t, two.dialogOpen())
	assert.Equal(t, 0, two.actions(), "nothing was sent")
	assert.NotEmpty(t, two.sch().Results, "searching is a read: it works")
}

// The for: object follows its identity: a rename shows the new name and
// the mapping acts on it; once removed, m and a refuse and send nothing.
func TestBrowser_SchemaForTarget(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.newPurchase("fortarget")
	one.query("type: order")
	one.to("schema:Order")
	one.behind("object", "rename", "Ordering.Purchase", "Buy")
	one.ping()
	one.settled()
	assert.Equal(t, "Ordering.Buy", one.sch().ForRef)
	assert.Contains(t, eval[string](one, `document.getElementById("q-label").textContent`), "Ordering.Buy")
	one.skeys(kb.Enter, "m")
	assert.Equal(t, "domainforge schema map Ordering.Buy schema:Order", one.lastLine())
	n := one.actions()
	one.behind("object", "rm", "Ordering.Buy", "--yes")
	one.ping()
	one.settled()
	assert.Equal(t, "", one.sch().ForRef)
	assert.Contains(t, eval[string](one, `document.getElementById("q-label").textContent`), "(gone)")
	for _, k := range []string{"m", "a"} {
		one.skeys(k)
		assert.Contains(t, one.sch().Toast, "is gone", k)
	}
	assert.Equal(t, n, one.actions(), "nothing was sent for a gone object")
}

// Hostile text: an oversized query gets the API's error inline; markup
// and format characters in what the server echoes are text, escaped as
// the CLI shows them; the page fits a phone; the basics of accessibility.
func TestBrowser_SchemaHostileAndA11y(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.schemaWS()
	one.query(strings.Repeat("order ", 40))
	st := one.sch()
	assert.Contains(t, st.Err, "over 200", "the API's cap, inline")
	assert.Contains(t, eval[string](one, `document.getElementById("sch-msg").textContent`), "over 200")

	// Typed as input events: a key event cannot type a format character.
	evil := "sub:<img\u200bsrc=x\u00adonerror=window.pwned=1> order"
	one.inputBurst(evil)
	one.settled()
	st = one.sch()
	require.Equal(t, evil, st.Query)
	require.NotEmpty(t, st.Err)
	msg := eval[string](one, `document.getElementById("sch-msg").textContent`)
	assert.Contains(t, msg, `\u200b`, "format characters escaped")
	assert.NotContains(t, msg, "\u200b")
	assert.True(t, eval[bool](one, `window.pwned === undefined`))
	assert.Equal(t, 0, eval[int](one, `document.querySelectorAll("#ws-schema img, #ws-schema script").length`))

	// Results, the type pane and its tabs.
	one.query("customer order")
	// The keys are the workspace's, not the query box's (query leaves the
	// focus in #q, where "2" and "]" would be typed into the query).
	one.do(chromedp.Focus(chromedp.ID("l-results")))
	one.skeys("2")
	require.Equal(t, "customer order", one.sch().Query)
	require.Equal(t, "main", one.sch().Focus)
	for i := 0; i < 4; i++ {
		one.skeys("]")
	}
	// Every control is labelled and at least 44 px tall; the mode group
	// says which is pressed; the results are a listbox with an active row.
	unlabelled := eval[[]string](one, `[...document.querySelectorAll("#ws-schema button, #ws-schema input, #ws-schema [role=option]")].filter(e => e.offsetParent !== null && !(e.getAttribute("aria-label") || e.textContent.trim() || (e.labels && e.labels.length))).map(e => e.outerHTML.slice(0, 80))`)
	assert.Empty(t, unlabelled)
	small := eval[[]string](one, `[...document.querySelectorAll("#ws-schema button, #ws-schema [role=option], #q")].filter(e => e.offsetParent !== null && e.getBoundingClientRect().height < 44).map(e => e.id || e.textContent.slice(0, 30))`)
	assert.Empty(t, small, "touch targets")
	assert.Equal(t, []string{"true", "false", "false"}, eval[[]string](one, `[...document.querySelectorAll("#modes button")].map(b => b.getAttribute("aria-pressed"))`))
	assert.Equal(t, "r-0", eval[string](one, `document.getElementById("l-results").getAttribute("aria-activedescendant")`))
	// The selected row's text on its ground: 4.5:1 or more.
	ratio := eval[float64](one, `(() => {
		const lum = (c) => { const v = c.match(/[\d.]+/g).slice(0, 3).map(Number).map(x => x / 255).map(x => x <= 0.03928 ? x / 12.92 : ((x + 0.055) / 1.055) ** 2.4); return 0.2126 * v[0] + 0.7152 * v[1] + 0.0722 * v[2]; };
		const row = document.querySelector("#l-results .row.on");
		const cs = getComputedStyle(row);
		const a = lum(cs.color), b = lum(cs.backgroundColor);
		return (Math.max(a, b) + 0.05) / (Math.min(a, b) + 0.05);
	})()`)
	assert.GreaterOrEqual(t, ratio, 4.5)
	assert.LessOrEqual(t, eval[int](one, `document.documentElement.scrollWidth`), eval[int](one, `window.innerWidth`), "no horizontal page scroll")
	// A phone is Simplified (slice 3): wait for the flip (matchMedia's
	// change is async), then its contract: the focused type pane is on
	// screen behind ‹ Back and the search is not; Back shows the search.
	one.do(chromedp.EmulateViewport(375, 800))
	poll[bool](one, `innerWidth === 375 && document.documentElement.dataset.layout === "simple"`, wait)
	one.settled()
	assert.LessOrEqual(t, eval[int](one, `document.documentElement.scrollWidth`), 375, "a phone: no horizontal page scroll")
	assert.Equal(t, "1", eval[string](one, `document.getElementById("ws-schema").dataset.detail`))
	assert.True(t, one.visible("sc-main") && one.visible("sc-back"), "the type pane, behind ‹ Back")
	assert.False(t, one.visible("s-search"), "one screen at a time")
	one.click("#sc-back")
	poll[bool](one, `document.getElementById("ws-schema").dataset.detail === "0"`, wait)
	assert.True(t, one.visible("s-search"))
	assert.False(t, one.visible("sc-main"))
}

// While the mapping suggestions are not the current snapshot's (a reload
// landed, the new suggest has not), space, m and a say so and change
// nothing.
func TestBrowser_SchemaStaleSuggestions(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.mappingView("stalesugg")
	one.skeys("<")
	n := one.actions()
	gen := one.sch().Gen
	one.holdMatching("suggest")
	eval[bool](one, `(() => { dfPage.bridge.worker.onmessage({data: {type: "status", files: "changed"}}); return true })()`)
	poll[bool](one, fmt.Sprintf(`dfPage.schema.state.gen > %d && dfPage.schema.state.hold === 0 && !dfPage.schema.state.suggFresh && window.__held.length > 0`, gen), wait)
	for _, k := range []string{" ", "m", "a"} {
		one.press(k)
		assert.Contains(t, one.sch().Toast, "mapping suggestions are updating", "%q", k)
	}
	one.rawClick("#pc-1")
	assert.Contains(t, one.sch().Toast, "mapping suggestions are updating")
	st := one.sch()
	assert.False(t, st.Rows[0].Want, "space changed nothing")
	one.release()
	one.settled()
	poll[bool](one, `dfPage.schema.state.suggFresh`, wait)
	st = one.sch()
	assert.False(t, st.Rows[0].Want)
	assert.False(t, st.Rows[1].Want, "the click changed nothing")
	assert.Equal(t, n, one.actions(), "nothing was written")
}

// A box counts only for the row it was checked on: once the field is
// renamed and its name reused by a new field, m does not map the new one.
func TestBrowser_SchemaCheckedRowIdentity(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.mappingView("rowid")
	one.skeys("<", "j", " ")
	st := one.sch()
	require.Equal(t, "orderNumber", st.Rows[1].Field)
	require.True(t, st.Rows[1].Want)
	n := one.actions()
	one.behind("object", "field", "rename", "Ordering.Purchase.orderNumber", "num")
	one.behind("object", "field", "add", "Ordering.Purchase", "orderNumber", "string")
	one.ping()
	one.settled()
	poll[bool](one, `dfPage.schema.state.suggFresh`, wait)
	for _, r := range one.sch().Rows {
		assert.False(t, r.Want && !r.Mapped, "%s is not checked", r.Field)
	}
	one.skeys("m")
	assert.Contains(t, one.sch().Toast, "Nothing to change")
	assert.Equal(t, n, one.actions(), "nothing was written")
}

// esc that goes back where a jump came from is the workspace's key: while
// busy it is ignored, both ways.
func TestBrowser_SchemaBusyEscape(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.newPurchase("esc") // Schema, from Domain's s: esc goes back
	require.Equal(t, "l-results", eval[string](one, `document.activeElement.id`))
	one.hold()
	eval[bool](one, `(() => { dfPage.bridge.worker.onmessage({data: {type: "status", files: "changed"}}); return true })()`)
	poll[bool](one, `dfPage.schema.state.hold > 0`, wait)
	one.press(kb.Escape)
	assert.Equal(t, "schema", eval[string](one, `dfPage.workspace`), "esc is ignored while busy")
	assert.Greater(t, one.sch().Ignored, 0)
	one.release()
	one.settled()
	one.skeys(kb.Escape)
	require.Equal(t, "domain", eval[string](one, `dfPage.workspace`))

	// Domain, from Schema's Used by: esc goes back, but not while busy.
	one.press("g", "s")
	one.settled()
	one.query("type: order")
	one.to("schema:Order")
	one.skeys("2", "[")
	one.click(`#sc-body [data-ref="Ordering.Order"]`)
	require.Equal(t, "domain", eval[string](one, `dfPage.workspace`))
	one.hold()
	eval[bool](one, `(() => { dfPage.bridge.worker.onmessage({data: {type: "status", files: "changed"}}); return true })()`)
	poll[bool](one, `dfPage.domain.state.hold > 0`, wait)
	one.press(kb.Escape)
	assert.Equal(t, "domain", eval[string](one, `dfPage.workspace`), "esc is ignored while busy")
	assert.Greater(t, one.state().Ignored, 0)
	one.release()
	one.idle()
	one.keys(kb.Escape)
	assert.Equal(t, "schema", eval[string](one, `dfPage.workspace`))
}
