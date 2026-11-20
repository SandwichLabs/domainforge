//go:build browser

package playground

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/cliform"
)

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

// A write in flight disables the write buttons, and the keys typed
// meanwhile are ignored, counted in the status: none acts, then or after
// the write lands; once idle, keys work. A dialog's submit while busy is
// refused inline.
func TestBrowser_DomainBusy(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("busy")
	one.click(`#l-objects [data-name="Order"]`)
	one.keys(kb.Enter, "j") // the Fields table, on customer
	require.Equal(t, "customer", one.state().Field)
	writes := eval[int](one, `document.querySelectorAll("#output .entry.action").length`)

	one.hold()
	one.press(" ") // toggles customer's Req: the write is held
	poll[bool](one, `dfPage.domain.state.writing`, wait)
	assert.True(t, eval[bool](one, `document.querySelector("#d-toolbar [data-action=delete]").disabled && document.querySelector("#d-toolbar [data-action=new]").disabled`), "write buttons are disabled")
	assert.False(t, eval[bool](one, `document.getElementById("d-busy").hidden`))
	one.press("j", kb.ArrowLeft, "j", "d")
	st := one.state()
	assert.Equal(t, 4, st.Ignored)
	assert.Equal(t, "Busy — input ignored (4)", st.Toast)
	assert.Equal(t, "customer", st.Field)
	assert.Equal(t, "main", st.Focus)

	one.release()
	one.idle()
	st = one.state()
	assert.Equal(t, "main", st.Focus, "nothing typed during the write ran after it")
	assert.Equal(t, "customer", st.Field)
	assert.False(t, eval[bool](one, `!!document.querySelector("dialog[open]")`))
	assert.Equal(t, 1, st.Undo, "one write")
	assert.Equal(t, writes+1, eval[int](one, `document.querySelectorAll("#output .entry.action").length`))
	assert.Equal(t, "domainforge object field edit Ordering.Order.customer --required=false", one.lastLine())
	assert.False(t, eval[bool](one, `document.querySelector("#d-toolbar [data-action=delete]").disabled`))
	one.keys("j")
	assert.Equal(t, "lines", one.state().Field, "idle: keys work")

	// A form open when the workspace turns busy (a ping): its submit is
	// refused inline, nothing written.
	one.keys("e")
	one.dialog("Edit Ordering.Order.lines")
	one.hold()
	eval[bool](one, `(() => { dfPage.bridge.worker.onmessage({data: {type: "status", files: "changed"}}); return true })()`)
	poll[bool](one, `dfPage.domain.state.hold > 0`, wait)
	eval[bool](one, `(() => { const d = document.querySelector("dialog[open]"); d.querySelector("[name=desc]").value = "Busy?"; d.querySelector("button[type=submit]").click(); return true })()`)
	poll[bool](one, `document.querySelector("dialog[open] [role=alert]").textContent.includes("Busy")`, wait)
	one.release()
	one.idle()
	assert.True(t, eval[bool](one, `!!document.querySelector("dialog[open]")`), "the form stays open")
	assert.Equal(t, writes+1, eval[int](one, `document.querySelectorAll("#output .entry.action").length`), "nothing written")
	one.do(chromedp.KeyEvent(kb.Escape))
	one.closed()
}

// An action captures its element when it is invoked and re-resolves it by
// identity when it fires: removed meanwhile, it is refused with nothing
// written; renamed meanwhile, it acts on the new name. A change to a file
// on the undo stack that is not this workspace's write clears the stack.
//
// Only the lock holder writes, so the change "in another tab" is made
// through the worker behind the page's back, with the ping another tab's
// write sends (W1's journey covers the real lock handover).
func TestBrowser_DomainStaleTarget(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("stale")
	behind := func(argv string) {
		gen := one.state().Gen
		require.True(t, eval[bool](one, `dfPage.send("run", {argv: `+argv+`}).then(r => r.exit === 0)`), argv)
		eval[bool](one, `(() => { dfPage.bridge.worker.onmessage({data: {type: "status", files: "changed"}}); return true })()`)
		poll[bool](one, fmt.Sprintf(`dfPage.domain.state.gen > %d && dfPage.busy === 0`, gen), wait)
	}

	// A write of ours that touches order.yaml: on the undo stack.
	one.click(`#l-objects [data-name="Order"]`)
	one.keys(kb.Enter, "j", "j", "j", "j", "j", " ") // placedAt: required
	require.Equal(t, 1, one.state().Undo)

	// Removed while its form is open.
	one.keys(kb.Escape)
	one.click(`#l-objects [data-name="Customer"]`)
	one.keys("e")
	one.dialog("Edit Ordering.Customer")
	behind(`["object", "rm", "Ordering.Customer", "--yes"]`)
	assert.Equal(t, 0, one.state().Undo, "rm rewrote order.yaml: the undo history went")
	files := one.files()
	one.fill(map[string]string{"desc": "Too late."})
	assert.Contains(t, eval[string](one, `document.querySelector("dialog[open] [role=alert]").textContent`), "is gone")
	assert.Contains(t, one.state().Toast, "object Ordering.Customer is gone")
	one.do(chromedp.KeyEvent(kb.Escape))
	one.closed()
	assert.Equal(t, files, one.files(), "nothing written")
	assert.NotContains(t, one.rows("objects"), "Customer")

	// Renamed while its form is open: the edit follows the identity.
	one.click(`#l-objects [data-name="Money"]`)
	one.keys("e")
	one.dialog("Edit Ordering.Money")
	behind(`["object", "rename", "Ordering.Money", "Cash"]`)
	one.fill(map[string]string{"desc": "An amount in a currency."})
	one.closed()
	assert.Equal(t, "domainforge object edit Ordering.Cash --description 'An amount in a currency.'", one.lastLine())
	assert.Equal(t, "Ordering.Cash", one.state().Ref, "the selection followed the rename")

	// Removed while its delete confirm is open.
	one.click(`#l-objects [data-name="OrderLine"]`)
	one.keys("d")
	one.dialog("Delete object Ordering.OrderLine?")
	behind(`["object", "rm", "Ordering.OrderLine", "--yes"]`)
	files = one.files()
	n := eval[int](one, `document.querySelectorAll("#output .entry.action").length`)
	one.click(`dialog[open] [data-action=confirm]`)
	one.closed()
	one.idle()
	assert.Contains(t, one.state().Toast, "is gone")
	assert.Equal(t, files, one.files())
	assert.Equal(t, n, eval[int](one, `document.querySelectorAll("#output .entry.action").length`), "no write was sent")
}

// A second tab on the project is read-only: write buttons disabled, write
// keys refused, no undo; it reads, and its snapshot and counts follow the
// other tab's writes. When the lock comes to it, it turns writable once
// its snapshot is current.
func TestBrowser_DomainReadOnlyTab(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("shared")
	two := s.tab(t, one.ctx)
	poll[bool](two, `dfPage.project === "shared" && !dfPage.writable`, wait)
	two.domain()
	assert.True(t, eval[bool](two, `[...document.querySelectorAll("#d-toolbar button")].every(b => b.disabled)`), "every write button is disabled")
	two.do(chromedp.Focus(chromedp.ID("l-terms")))
	two.keys("n")
	assert.Contains(t, two.state().Toast, "Read-only")
	assert.False(t, eval[bool](two, `!!document.querySelector("dialog[open]")`))
	two.keys("u")
	assert.Contains(t, two.state().Toast, "Read-only")
	two.keys("j")
	assert.Equal(t, "Customer", two.state().Ref, "navigation works")
	// A double click on a Fields row opens no form either.
	two.click(`#l-objects [data-name="Order"]`)
	require.Equal(t, "Fields", two.state().Tab)
	eval[bool](two, `document.querySelector("#d-body tr[data-field=customer]").dispatchEvent(new MouseEvent("dblclick", {bubbles: true}))`)
	two.idle()
	assert.False(t, eval[bool](two, `!!document.querySelector("dialog[open]")`), "no form opened")
	assert.Contains(t, two.state().Toast, "Read-only")
	two.do(chromedp.Focus(chromedp.ID("l-terms")))

	// The writer adds a term and removes Money: the reader's snapshot and
	// counts follow.
	gen := two.state().Gen
	one.do(chromedp.Focus(chromedp.ID("l-terms")))
	one.keys("n")
	one.dialog("New term")
	one.fill(map[string]string{"name": "Shipment"})
	one.closed()
	poll[bool](two, fmt.Sprintf(`dfPage.domain.state.gen > %d && dfPage.busy === 0`, gen), wait)
	assert.Contains(t, two.rows("terms"), "Shipment")
	assert.Equal(t, "Customer", two.state().Ref, "the reader's selection stays put")
	assert.Equal(t, "✖ 0", eval[string](two, `document.getElementById("errors").textContent`))
	one.click(`#l-objects [data-name="Money"]`)
	one.keys("d")
	one.dialog("Delete object Ordering.Money?")
	one.click(`dialog[open] [data-action=confirm]`)
	one.closed()
	one.idle()
	poll[bool](two, `document.getElementById("errors").textContent !== "✖ 0" && dfPage.busy === 0`, wait)

	// The problems list jumps to an element.
	two.do(chromedp.Click(chromedp.ID("errors")))
	two.dialog("Problems")
	two.click(`dialog[open] .problems li.error button`)
	two.closed()
	assert.Equal(t, "object", two.state().Kind)

	// The lock comes to the second tab: writable once its snapshot is in.
	require.True(t, eval[bool](one, `dfPage.send("close").then(r => r.ok)`))
	poll[bool](two, `dfPage.writable && dfPage.busy === 0 && dfPage.domain.state.hold === 0`, wait)
	assert.False(t, eval[bool](two, `document.querySelector("#d-toolbar [data-action=new]").disabled`))
}

// 500 objects in one context: the list renders a window of rows, not 500,
// and moves with the cursor; the filter finds the rest.
func TestBrowser_DomainBig(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.create("big")
	var doc strings.Builder
	doc.WriteString("contexts:\n  - name: Bulk\n    objects:\n")
	for i := 1; i <= 500; i++ {
		fmt.Fprintf(&doc, "      - name: Item%03d\n        kind: value_object\n        fields:\n          - name: label\n            type: string\n", i)
	}
	doc.WriteString("  - name: Wide\n    objects:\n      - name: Record\n        kind: value_object\n        fields:\n")
	for i := 1; i <= 3000; i++ {
		fmt.Fprintf(&doc, "          - {name: f%04d, type: string}\n", i)
	}
	one.do(chromedp.Click(chromedp.ID("stdin-toggle")), chromedp.SetValue(chromedp.ID("stdin"), doc.String()))
	ok(t, one.run("apply -f - --json"))
	one.do(chromedp.Click(chromedp.ID("stdin-toggle")))
	one.domain()
	one.do(chromedp.Focus(chromedp.ID("l-contexts")))
	one.keys("2")
	assert.Equal(t, "Bulk.Item001", one.state().Ref)
	assert.Equal(t, "500", eval[string](one, `document.getElementById("n-objects").textContent`))
	rows := eval[int](one, `document.querySelectorAll("#l-objects [role=option]").length`)
	assert.LessOrEqual(t, rows, 100, "a window of rows")
	assert.Less(t, eval[int](one, `document.querySelectorAll("#ws-domain *").length`), 2500, "the workspace's DOM is bounded")
	one.keys(">")
	assert.Equal(t, "Bulk.Item500", one.state().Ref)
	assert.LessOrEqual(t, eval[int](one, `document.querySelectorAll("#l-objects [role=option]").length`), 100)
	assert.True(t, eval[bool](one, `!!document.querySelector("#l-objects [data-name=Item500][aria-selected=true]")`))
	one.do(chromedp.Click(chromedp.ID("u-objects")))
	one.idle()
	assert.Equal(t, "Bulk.Item301", one.state().Ref, "a page back")
	one.keys("/")
	one.do(chromedp.SendKeys(chromedp.ID("f-objects"), "Item49"))
	poll[bool](one, `document.querySelectorAll("#l-objects [role=option]").length === 10`, wait)
	assert.Equal(t, "10 of 500", eval[string](one, `document.getElementById("n-objects").textContent`))
	one.do(chromedp.KeyEvent(kb.Escape))

	// 3,000 fields: the Fields grid renders a window too.
	one.do(chromedp.Focus(chromedp.ID("l-contexts")))
	one.keys("j", "2", kb.Enter)
	st := one.state()
	require.Equal(t, "Wide.Record.f0001", st.Ref)
	require.Equal(t, "Fields", st.Tab)
	require.Equal(t, "f0001", st.Field)
	fieldRows := `document.querySelectorAll("#d-body tr[data-field]").length`
	assert.LessOrEqual(t, eval[int](one, fieldRows), 100, "a window of field rows")
	assert.Less(t, eval[int](one, `document.querySelectorAll("#ws-domain *").length`), 2500, "the workspace's DOM is bounded")
	one.keys(">")
	assert.Equal(t, "f3000", one.state().Field)
	assert.LessOrEqual(t, eval[int](one, fieldRows), 100)
	assert.True(t, eval[bool](one, `!!document.querySelector("#d-body tr[data-field=f3000][aria-selected=true]")`))
	assert.Equal(t, "fr-2999", eval[string](one, `document.getElementById("d-grid").getAttribute("aria-activedescendant")`))
	assert.Less(t, eval[int](one, `document.querySelectorAll("#ws-domain *").length`), 2500)
	assert.GreaterOrEqual(t, eval[int](one, `document.getElementById("fu-fields").getBoundingClientRect().height`), 44)
	one.click(`#fu-fields`)
	assert.Equal(t, "f2801", one.state().Field, "a page back")
	assert.True(t, eval[bool](one, `!!document.querySelector("#d-body tr[data-field=f2801][aria-selected=true]")`))

	// J four times, 50 ms apart, while the first move (a 3,000-field file
	// and a 500-object snapshot) is still in flight: the first lands, the
	// rest are ignored and counted (the busy rule's trade-off). The
	// replies are held so the write is surely in flight.
	one.keys("<")
	require.Equal(t, "f0001", one.state().Field)
	one.hold()
	eval[bool](one, `(() => { for (let i = 0; i < 4; i++) setTimeout(() => document.activeElement.dispatchEvent(new KeyboardEvent("keydown", {key: "J", bubbles: true, cancelable: true})), i * 50); return true })()`)
	poll[bool](one, `dfPage.domain.state.ignored === 3`, wait)
	assert.Equal(t, "Busy — input ignored (3)", one.state().Toast)
	one.release()
	one.idle()
	assert.Equal(t, 1, one.state().Undo, "one move")
	assert.Equal(t, "f0001", one.state().Field, "the cursor stays on the field it moved")
	assert.Equal(t, "domainforge object field mv Wide.Record.f0001 --after f0002", one.lastLine())
	assert.Equal(t, []string{"f0002", "f0001", "f0003"}, eval[[]string](one, `[...document.querySelectorAll("#d-body tr[data-field]")].slice(0, 3).map(e => e.dataset.field)`))
}

// Hostile names render as text: markup is shown, never parsed; control
// characters are dropped from single-line cells; a very long name does not
// widen the page; a name that looks like a flag goes after "--".
func TestBrowser_DomainHostileNames(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.create("hostile")
	one.domain()
	one.do(chromedp.Focus(chromedp.ID("l-terms")))
	evil := `<img src=x onerror="window.pwned=1"><script>window.pwned=2</script>`
	for _, name := range []string{evil, "--yes", strings.Repeat("Long", 30)} {
		one.keys("n")
		one.dialog("New term")
		one.fill(map[string]string{"name": name, "def": "bell\x07 and\nnewline <b>bold</b>"})
		one.closed()
		require.Equal(t, name, one.state().Ref, one.state().Toast)
	}
	assert.Contains(t, eval[string](one, `[...document.querySelectorAll("#output .entry.action .cmdline")].map(e => e.textContent).join("\n")`), " -- --yes")
	assert.True(t, eval[bool](one, `window.pwned === undefined`), "nothing ran")
	assert.Equal(t, 0, eval[int](one, `document.querySelectorAll("#ws-domain img, #ws-domain script, #ws-domain b, #output img").length`))
	assert.Contains(t, eval[string](one, `document.getElementById("l-terms").textContent`), "<img src=x")
	one.click(`#l-terms [role=option]`)
	assert.Contains(t, eval[string](one, `document.getElementById("d-title").textContent`), "<img")
	def := eval[string](one, `document.getElementById("d-body").textContent`)
	assert.Contains(t, def, "<b>bold</b>")
	assert.NotContains(t, def, "\x07")
	assert.LessOrEqual(t, eval[int](one, `document.documentElement.scrollWidth`), eval[int](one, `window.innerWidth`), "no horizontal page scroll")
	// Phone width: the panels stack, and still no horizontal scroll.
	one.do(chromedp.EmulateViewport(375, 800))
	assert.LessOrEqual(t, eval[int](one, `document.documentElement.scrollWidth`), 375)
	assert.Greater(t, eval[int](one, `document.getElementById("d-main").getBoundingClientRect().top`), eval[int](one, `document.getElementById("s-reqs").getBoundingClientRect().top`), "the main pane is below the stack")
}

// contrast is the WCAG ratio of every visible text element against its
// effective background, the smallest found (with where).
const contrast = `(() => {
	const rgb = (s) => { const m = s.match(/rgba?\(([^)]+)\)/); if (!m) return null; const p = m[1].split(",").map(Number); return {r: p[0], g: p[1], b: p[2], a: p.length > 3 ? p[3] : 1}; };
	const lin = (c) => { c /= 255; return c <= 0.03928 ? c / 12.92 : Math.pow((c + 0.055) / 1.055, 2.4); };
	const lum = (c) => 0.2126 * lin(c.r) + 0.7152 * lin(c.g) + 0.0722 * lin(c.b);
	const bg = (el) => { for (; el; el = el.parentElement) { const c = rgb(getComputedStyle(el).backgroundColor); if (c && c.a > 0.5) return c; } return rgb(getComputedStyle(document.body).backgroundColor); };
	let worst = {ratio: 99, where: ""};
	for (const el of document.querySelectorAll("body *")) {
		if (!el.offsetParent || el.closest("[disabled], [aria-disabled=true], [hidden]")) continue;
		if (![...el.childNodes].some((n) => n.nodeType === 3 && n.textContent.trim())) continue;
		const fg = rgb(getComputedStyle(el).color);
		const b = bg(el);
		const l1 = lum(fg), l2 = lum(b);
		const ratio = (Math.max(l1, l2) + 0.05) / (Math.min(l1, l2) + 0.05);
		if (ratio < worst.ratio) worst = {ratio, where: el.tagName + "." + el.className + ": " + el.textContent.slice(0, 40)};
	}
	return JSON.stringify(worst);
})()`

// Accessibility: 44 px targets, labelled controls, text contrast of at
// least 4.5:1 in light and dark, a live region only for short status.
func TestBrowser_DomainAccessibility(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("a11y")
	one.click(`#l-objects [data-name="Order"]`)
	assert.True(t, eval[bool](one, `[...document.querySelectorAll("button, [role=option], [role=tab]")].filter(b => b.offsetParent).every(b => b.getBoundingClientRect().height >= 44)`), "44 px targets")
	assert.True(t, eval[bool](one, `[...document.querySelectorAll("#ws-domain input, #ws-domain [role=listbox]")].every(e => e.labels?.length || e.getAttribute("aria-labelledby") || e.getAttribute("aria-label"))`), "labelled")
	assert.Equal(t, 1, eval[int](one, `document.querySelectorAll("[aria-live]").length`))
	for _, theme := range []string{"light", "dark"} {
		eval[bool](one, fmt.Sprintf(`(() => { document.documentElement.dataset.theme = %q; return true })()`, theme))
		for _, sel := range []string{`#l-contexts [data-name="Ordering"]`, `#l-objects [data-name="Order"]`} {
			one.do(chromedp.Click(chromedp.CSS(sel)))
			one.idle()
			got := eval[string](one, contrast)
			assert.NotContains(t, got, `"ratio":1.`, theme)
			var w struct {
				Ratio float64 `json:"ratio"`
				Where string  `json:"where"`
			}
			require.NoError(t, json.Unmarshal([]byte(got), &w))
			assert.GreaterOrEqual(t, w.Ratio, 4.5, "%s: %s", theme, w.Where)
		}
	}
	// A form: labelled fields, Escape cancels, focus stays inside.
	one.keys("e")
	one.dialog("Edit Ordering.Order")
	assert.True(t, eval[bool](one, `[...document.querySelectorAll("dialog[open] input, dialog[open] select, dialog[open] textarea")].every(e => e.labels && e.labels.length)`))
	for range 30 {
		one.do(chromedp.KeyEvent(kb.Tab))
	}
	assert.True(t, eval[bool](one, `!!document.activeElement.closest("dialog[open]")`), "Tab stays in the dialog")
	one.do(chromedp.KeyEvent(kb.Escape))
	one.closed()
}

// Every CLI form the palette shows is a command line the bar takes
// (cliform.Split reads it back) naming the element as it is, quoted: a term
// with a space, one that looks like a flag (C1: they were concatenated).
func TestBrowser_DomainPaletteLinesParse(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.create("palette-lines")
	one.domain()
	one.do(chromedp.Focus(chromedp.ID("l-terms")))
	for _, tc := range []struct{ name, edit string }{
		{"Order Line", "domainforge term edit 'Order Line'"},
		{"--yes", "domainforge term edit -- --yes"},
	} {
		one.keys("n")
		one.dialog("New term")
		one.fill(map[string]string{"name": tc.name, "def": "x"})
		one.closed()
		require.Equal(t, tc.name, one.state().Ref, one.state().Toast)
		one.do(chromedp.Focus(chromedp.ID("l-terms")))
		one.keys(":")
		one.dialog("Command palette")
		lines := one.paletteLines()
		assert.Contains(t, lines, tc.edit)
		for _, l := range lines {
			argv := parseLine(t, l)
			if strings.Contains(l, "term edit") || strings.Contains(l, "term rename") || strings.Contains(l, "term rm") {
				assert.Contains(t, argv, tc.name, l)
			}
		}
		one.do(chromedp.KeyEvent(kb.Escape))
		one.closed()
	}
}

// paletteLines are the CLI forms the open palette shows, whole.
func (b tab) paletteLines() []string {
	b.t.Helper()
	lines := eval[[]string](b, `[...document.querySelectorAll("dialog[open] #palette-list .cli")].map(e => e.title || e.textContent)`)
	require.NotEmpty(b.t, lines)
	return lines
}

// parseLine reads a palette's CLI form back as the command bar would; a
// line that is not a command (a note) is nil. No line shows an empty word.
func parseLine(t *testing.T, l string) []string {
	t.Helper()
	if !strings.HasPrefix(l, "domainforge ") {
		return nil
	}
	cmdPart, _, _ := strings.Cut(l, "; ") // "…; schema map … each"
	argv, err := cliform.Split(strings.TrimPrefix(cmdPart, "domainforge "))
	require.NoError(t, err, l)
	assert.NotContains(t, argv, "", "an empty word in %q", l)
	return argv
}

// Schema's and Generate's palettes build their CLI forms the same way: a
// multi-word query is one word, quoted.
func TestBrowser_SchemaAndGeneratePaletteLinesParse(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("palette-sg")
	one.schemaWS()
	one.query("customer order")
	one.do(chromedp.KeyEvent(kb.Enter))
	one.settled()
	one.skeys(":")
	one.dialog("Command palette")
	found := false
	for _, l := range one.paletteLines() {
		if argv := parseLine(t, l); len(argv) > 2 && argv[0] == "schema" && argv[1] == "search" {
			assert.Equal(t, "customer order", argv[2], l)
			found = true
		}
	}
	assert.True(t, found, "the search lines name the query")
	one.do(chromedp.KeyEvent(kb.Escape))
	one.closed()

	one.generateWS()
	eval[bool](one, `(() => { document.activeElement && document.activeElement.blur(); return true })()`)
	one.do(chromedp.KeyEvent(":"))
	one.dialog("Command palette")
	for _, l := range one.paletteLines() {
		parseLine(t, l)
	}
	one.do(chromedp.KeyEvent(kb.Escape))
	one.closed()
}
