//go:build browser

package playground

// Domain and Projects in the Simplified layout (docs/playground.md,
// Simplified layout): the drill-down (a phone) and the list beside the
// detail (from 744 px) reach every object; a field's edit sheet is one
// write that undo restores, refused when the field changed since it
// opened or since the page last showed it; taps while busy are ignored
// and counted; the project cards run the same verbs; long names never
// scroll the page sideways; Advanced draws none of it.

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// toContexts goes back up to the contexts list.
func (b tab) toContexts() {
	b.t.Helper()
	for i := 0; i < 4 && eval[bool](b, `(() => { const e = document.getElementById("d-back"); return !!e && !!e.offsetParent })()`); i++ {
		b.click("#d-back")
	}
	poll[bool](b, `document.getElementById("ws-domain").dataset.show === "contexts"`, wait)
}

func (b tab) shows(list string, detail bool) {
	b.t.Helper()
	d := "0"
	if detail {
		d = "1"
	}
	poll[bool](b, fmt.Sprintf(`document.getElementById("ws-domain").dataset.show === %q && document.getElementById("ws-domain").dataset.detail === %q`, list, d), wait)
}

func (b tab) visible(id string) bool {
	b.t.Helper()
	return eval[bool](b, fmt.Sprintf(`(() => { const e = document.getElementById(%q); return !!e && e.getClientRects().length > 0 })()`, id))
}

// fieldFile is the open project's file holding Shop's objects.
func (b tab) shopFile() (string, string) {
	b.t.Helper()
	for p, c := range b.files() {
		if strings.HasSuffix(p, "objects/order.yaml") {
			return p, c
		}
	}
	b.t.Fatal("no order.yaml")
	return "", ""
}

func TestBrowser_SimplifiedDomain(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.applied("mdom", fixDoc)
	long := "Very" + strings.Repeat("Long", 18) + "Name"
	ok(t, one.run("context add "+long))
	ok(t, one.run("object add "+long+"."+long+" --kind value_object"))
	ok(t, one.run("object field add "+long+"."+long+" "+strings.ToLower(long)+" string"))
	one.domain()
	contexts := eval[[]string](one, `dfPage.session.S.snap.doc.contexts.map((c) => c.name)`)
	require.Len(t, contexts, 3)

	// Advanced (1360): none of Simplified's drawing.
	one.size(1360, 900, "advanced")
	for _, id := range []string{"d-crumbs", "d-new", "d-entries", "pc", "cmd-assist"} {
		assert.False(t, one.visible(id), "Advanced draws no %s", id)
	}
	assert.Equal(t, 0, eval[int](one, `[...document.querySelectorAll("#ws-domain .row-meta")].filter((e) => e.offsetParent).length`))
	assert.True(t, one.visible("d-grid") || eval[bool](one, `!document.querySelector("#d-body .fcards")`), "Advanced's Fields is the grid")

	eval[bool](one, `(() => { document.activeElement && document.activeElement.blur(); return true })()`)
	for _, c := range []struct {
		w, h   int
		toggle bool
		drill  bool
	}{{390, 844, false, true}, {834, 1194, false, false}, {1194, 834, false, false}, {1360, 900, true, false}} {
		name := fmt.Sprintf("%dx%d", c.w, c.h)
		if c.toggle {
			one.size(c.w, c.h, "advanced")
			one.click("#layout-simple")
			poll[bool](one, `dfPage.layout.mode === "simple"`, wait)
			name += " simplified"
		} else {
			one.size(c.w, c.h, "simple")
		}
		want := "split"
		if c.drill {
			want = "drill"
		}
		poll[bool](one, fmt.Sprintf(`document.documentElement.dataset.pane === %q`, want), wait)
		one.tapWS("#ws-tab-domain", "domain")
		one.toContexts()
		assert.True(t, one.visible("d-to-terms") && one.visible("d-to-reqs"), "%s: Language and Requirements", name)
		assert.Equal(t, c.drill, !one.visible("d-main"), "%s: the detail beside the list from 744 px", name)
		one.noHScroll(name + " contexts")
		// Every object of every context, by the drill-down.
		for _, cn := range contexts {
			one.click(fmt.Sprintf(`#l-contexts [data-name=%q]`, cn))
			one.shows("objects", false)
			assert.True(t, one.visible("d-new"), "%s: + New", name)
			assert.Equal(t, "+ New object", eval[string](one, `document.getElementById("d-new").textContent`))
			objects := eval[[]string](one, fmt.Sprintf(`dfPage.session.S.snap.doc.contexts.find((c) => c.name === %q).objects.map((o) => o.name)`, cn))
			for _, on := range objects {
				one.click(fmt.Sprintf(`#l-objects [data-name=%q]`, on))
				one.shows("objects", true)
				assert.Equal(t, "object", one.state().Kind, "%s: %s.%s", name, cn, on)
				assert.Equal(t, on, eval[string](one, `document.getElementById("d-title").textContent`), "%s: %s.%s", name, cn, on)
				assert.True(t, one.visible("d-main"), "%s: the detail of %s", name, on)
				assert.Equal(t, "Fields", one.state().Tab)
				one.noHScroll(name + " " + cn + "." + on)
				if c.drill {
					assert.False(t, one.visible("l-objects"), "a phone shows one screen at a time")
					one.click("#d-back")
					one.shows("objects", false)
				}
			}
			one.click("#d-back")
			one.shows("contexts", false)
		}
		// About: the context's own detail (its edit, rename, delete).
		one.click(`#l-contexts [data-name="Shop"]`)
		one.click("#d-about")
		assert.Equal(t, "context", one.state().Kind, name)
		assert.True(t, one.visible("d-main"), name)
		one.toContexts()
		// Language and Requirements.
		one.click("#d-to-terms")
		one.shows("terms", false)
		one.click(`#l-terms [data-name="Order"]`)
		assert.Equal(t, "term", one.state().Kind)
		one.toContexts()
		one.click("#d-to-reqs")
		one.shows("reqs", false)
		one.toContexts()
		assert.Empty(t, one.small("#ws-domain button"), name)
	}

	// A phone: the field's edit sheet.
	one.size(1360, 900, "simple")
	one.click("#layout-advanced")
	poll[bool](one, `dfPage.layout.mode === "advanced"`, wait)
	one.size(390, 844, "simple")
	one.tapWS("#ws-tab-domain", "domain")
	one.toContexts()
	one.click(`#l-contexts [data-name="Shop"]`)
	one.click(`#l-objects [data-name="Order"]`)
	assert.Equal(t, "Shop.Order.id", one.state().Ref)
	// The views: Fields, Lifecycle, Rules, Sources first.
	assert.Equal(t, []string{"Fields", "Lifecycle", "Rules", "Sources"}, eval[[]string](one, `[...document.querySelectorAll("#d-tabs [role=tab]")].slice(0, 4).map((b) => b.textContent)`))
	one.click(`#d-tabs [role=tab]:nth-child(3)`)
	assert.Equal(t, "Rules", one.state().Tab)
	assert.Contains(t, eval[string](one, `document.getElementById("d-body").textContent`), "R-001")
	// A rule's card opens it in Rules.
	one.click(`#d-body .rule-card[data-rule="R-001"]`)
	poll[bool](one, `dfPage.workspace === "rules" && dfPage.rules.state.rule.includes("R-001")`, wait)
	one.tapWS("#ws-tab-domain", "domain")
	assert.Equal(t, "Rules", one.state().Tab, "the view is kept")
	// Another workspace choosing Advanced's view (Flows' o: Lifecycle)
	// wins over Simplified's own.
	assert.Equal(t, "Lifecycle", eval[string](one, `(() => { const c = dfPage.session.S.snap.doc.contexts.find((x) => x.name === "Shop"); const o = c.objects.find((x) => x.name === "Order"); dfPage.domain.openLifecycle(c, o, "m:lifecycle"); return dfPage.domain.state.tab })()`))
	one.click(`#d-tabs [role=tab]:nth-child(3)`)
	one.click(`#d-tabs [role=tab]:nth-child(4)`)
	assert.Equal(t, "Sources", one.state().Tab)
	assert.True(t, one.visible("d-edit-sources"))
	// A flip to Advanced shows Advanced's own tab (it has no Sources);
	// back in Simplified the view is kept.
	one.size(1360, 900, "advanced")
	assert.Equal(t, "Lifecycle", one.state().Tab, "Advanced's own: the last it was given")
	one.size(390, 844, "simple")
	assert.Equal(t, "Sources", one.state().Tab)
	one.click(`#d-tabs [role=tab]:nth-child(1)`)
	assert.Equal(t, "Fields", one.state().Tab)

	path, before := one.shopFile()
	undo := one.state().Undo
	counts := eval[int](one, `dfPage.counts`)
	one.click(`#d-body .fcard[data-field="basket"]`)
	one.dialog("Edit field Shop.Order.basket")
	assert.True(t, one.saveVisible())
	assert.Equal(t, "Nothing changed yet", eval[string](one, `document.getElementById("fs-runs").textContent`))
	assert.True(t, one.visible("fs-find"), "no mapping: the warning and Find type")
	// Required and the cardinality follow each other.
	one.click(`dialog[open] .card-seg [data-v="1..*"]`)
	assert.True(t, eval[bool](one, `document.querySelector("dialog[open] [name=req]").checked`))
	one.click(`dialog[open] [name=req]`)
	assert.Equal(t, "0..*", eval[string](one, `document.querySelector("dialog[open] .card-seg [aria-pressed=true]").dataset.v`))
	one.click(`dialog[open] .card-seg [data-v="1"]`)
	assert.True(t, eval[bool](one, `document.querySelector("dialog[open] [name=req]").checked`))
	assert.Equal(t, "Runs: domainforge object field edit Shop.Order.basket --required", eval[string](one, `document.getElementById("fs-runs").textContent`))
	one.noHScroll("field sheet")
	one.rawClick("dialog[open] button[type=submit]")
	one.closed()
	one.idle()
	_, after := one.shopFile()
	assert.NotEqual(t, before, after)
	assert.Regexp(t, `name: basket\s+type: string\s+required: true`, after)
	assert.Equal(t, undo+1, one.state().Undo, "one write, one undo step")
	assert.Equal(t, counts+1, eval[int](one, `dfPage.counts`), "one write")
	assert.Regexp(t, `object field edit '?df://[^ ]*/Order/basket#[0-9A-Z]{26}'? --required`, one.lastLine(), "named by its identity")
	one.click("#tb-undo")
	one.idle()
	_, restored := one.shopFile()
	assert.Equal(t, before, restored, "undo restores")
	_ = path

	// Rename…: the field's own rename form (Save stays one write).
	one.click(`#d-body .fcard[data-field="basket"]`)
	one.dialog("Edit field")
	one.click("#fs-rename")
	one.dialog("Rename")
	one.click("dialog[open] .actions .btn:not(.primary)")
	one.closed()

	// Find type: Schema for the object.
	one.click(`#d-body .fcard[data-field="basket"]`)
	one.dialog("Edit field")
	one.click("#fs-find")
	one.closed()
	poll[bool](one, `dfPage.workspace === "schema"`, wait)
	one.tapWS("#ws-tab-domain", "domain")

	// Stale: the field changed (another tab; the page reloaded) since the
	// sheet opened: refused, nothing written.
	one.click(`#d-body .fcard[data-field="basket"]`)
	one.dialog("Edit field")
	one.click(`dialog[open] .card-seg [data-v="1"]`)
	_, src := one.shopFile()
	changed := regexp.MustCompile(`(name: basket\s+type:) string`).ReplaceAllString(src, "$1 integer")
	require.NotEqual(t, src, changed)
	one.plant("mdom", path, []byte(changed))
	one.ping()
	one.rawClick("dialog[open] button[type=submit]")
	poll[bool](one, `document.querySelector("dialog[open] [role=alert]").textContent.includes("changed since this sheet opened")`, wait)
	_, now := one.shopFile()
	assert.Equal(t, changed, now, "nothing written")
	one.click("dialog[open] .actions .btn:not(.primary)")
	one.closed()
	// A change no reload has shown yet: the field has an identity, so the
	// sheet sends no shown stamp (docs/playground.md, Writes aimed at what
	// was shown); core resolves it by name and the edit lands on the file
	// as it is, the unseen change kept; undo restores that file.
	one.click(`#d-body .fcard[data-field="basket"]`)
	one.dialog("Edit field")
	one.click(`dialog[open] .card-seg [data-v="1"]`)
	unseen := regexp.MustCompile(`(name: basket\s+type:) integer`).ReplaceAllString(changed, "$1 boolean")
	require.NotEqual(t, changed, unseen)
	one.plant("mdom", path, []byte(unseen))
	one.rawClick("dialog[open] button[type=submit]")
	one.closed()
	one.idle()
	_, now = one.shopFile()
	assert.Regexp(t, `name: basket\s+type: boolean\s+required: true`, now, "the edit lands on what is there")
	one.undo()
	_, now = one.shopFile()
	assert.Equal(t, unseen, now, "undo restores the file the edit found")

	// The field removed and made again under its name behind the page
	// (another tab, not reloaded yet): the sheet names the field by its
	// meta URI, so core finds no such field (exit 3) and the new one is
	// never edited.
	one.click(`#d-body .fcard[data-field="basket"]`)
	one.dialog("Edit field")
	one.click(`dialog[open] .card-seg [data-v="1"]`)
	one.behind("rm", "Shop.Order.basket", "--kind", "field", "--yes")
	one.behind("object", "field", "add", "Shop.Order", "basket", "string")
	_, remade := one.shopFile()
	one.rawClick("dialog[open] button[type=submit]")
	poll[bool](one, `(document.querySelector("dialog[open] [role=alert]") || {textContent: ""}).textContent.length > 0`, wait)
	assert.Contains(t, eval[string](one, `document.querySelector("dialog[open] [role=alert]").textContent`), "not in this project")
	_, now = one.shopFile()
	assert.Equal(t, remade, now, "the field made again is not edited")
	one.click("dialog[open] .actions .btn:not(.primary)")
	one.closed()
	one.ping()
	one.idle()

	// Hold/release: a held write; a tap on Back is ignored and counted;
	// the write lands and the detail is still Order's.
	one.click(`#d-body .fcard[data-field="basket"]`)
	one.dialog("Edit field")
	one.click(`dialog[open] .card-seg [data-v="1"]`)
	one.hold()
	one.rawClick("dialog[open] button[type=submit]")
	poll[bool](one, `dfPage.domain.state.writing && document.querySelector("dialog[open]").getAttribute("aria-busy") === "true"`, wait)
	one.release()
	one.closed()
	one.idle()
	one.shows("objects", true)
	_, now = one.shopFile()
	assert.Regexp(t, `name: basket\s+type: string\s+required: true`, now)
	// A command held in flight: a tap on a card opens nothing, a tap on
	// Back goes nowhere; both are counted; release lands the command.
	one.hold()
	n := eval[int](one, `dfPage.entries.length`)
	one.rawClick("#cmd-open")
	one.do(chromedp.SetValue(chromedp.ID("cmd"), "object show Shop.Order --json"))
	one.rawClick("#run")
	poll[bool](one, `!!dfPage.running`, wait)
	one.rawClick("#ws-tab-domain")
	poll[bool](one, `dfPage.workspace === "domain"`, wait)
	ignored := eval[int](one, `dfPage.session.ignored`)
	one.rawClick(`#d-body .fcard[data-field="id"]`)
	assert.False(t, one.dialogOpen(), "busy: no sheet")
	one.rawClick("#d-back")
	assert.Equal(t, ignored+2, eval[int](one, `dfPage.session.ignored`), "ignored and counted")
	one.shows("objects", true)
	one.release()
	poll[bool](one, fmt.Sprintf(`dfPage.entries.length > %d && dfPage.busy === 0`, n), wait)
	one.idle()

	// The floating + New object: the new-object form, one write.
	one.click("#d-back")
	one.shows("objects", false)
	one.click("#d-new")
	one.dialog("New object in Shop")
	one.fill(map[string]string{"name": "Coupon"})
	assert.Contains(t, one.rows("objects"), "Coupon")
}

func TestBrowser_SimplifiedProjects(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	long := "p" + strings.Repeat("long", 15)
	one.create(long)
	one.create("cards")
	eval[bool](one, `(() => { document.activeElement && document.activeElement.blur(); return true })()`)
	for _, sz := range [][2]int{{390, 844}, {834, 1194}, {1194, 834}} {
		one.size(sz[0], sz[1], "simple")
		one.tapWS("#ws-tab-projects", "projects")
		assert.True(t, one.visible("pc"))
		one.noHScroll(fmt.Sprintf("projects %dx%d", sz[0], sz[1]))
		assert.Empty(t, one.small("#pc button"))
	}
	one.size(390, 844, "simple")
	card := func(name string) string { return fmt.Sprintf(`#pc-list article[data-project=%q]`, name) }
	assert.Contains(t, eval[string](one, `document.querySelector('`+card("cards")+`').textContent`), "Open now")
	assert.Contains(t, eval[string](one, `document.querySelector('`+card("cards")+`').textContent`), "Resume")
	// Resume: the open project's Domain.
	one.click(card("cards") + ` button.dark`)
	poll[bool](one, `dfPage.workspace === "domain"`, wait)
	one.tapWS("#ws-tab-projects", "projects")

	// Open another: held; a tap on another card's Open while it switches
	// opens nothing; release lands the first.
	one.hold()
	one.rawClick(card(long) + ` button.dark`)
	poll[bool](one, `dfPage.switching > 0`, wait)
	ignored := eval[int](one, `dfPage.session.ignored`)
	one.rawClick(card("cards") + ` button.dark`)
	assert.Greater(t, eval[int](one, `dfPage.session.ignored`), ignored, "ignored and counted")
	one.release()
	poll[bool](one, fmt.Sprintf(`dfPage.project === %q && dfPage.switching === 0`, long), wait)
	one.idle()

	// ··· opens a sheet with the verbs; Details shows the Overview.
	one.click(card("cards") + ` button[aria-label^="More actions"]`)
	one.dialog("cards")
	one.click("#pc-details")
	poll[bool](one, `document.getElementById("ws-projects").dataset.detail === "1"`, wait)
	assert.True(t, one.visible("p-main"))
	assert.Equal(t, "cards", eval[string](one, `dfPage.projectsWS.state.sel`))
	one.click("#pc-back")
	poll[bool](one, `document.getElementById("ws-projects").dataset.detail === "0"`, wait)
	// Delete from the sheet: the typed-name form (projects.js's flow).
	one.click(card("cards") + ` button[aria-label^="More actions"]`)
	one.dialog("cards")
	one.click("#pc-delete")
	one.dialog("Delete")
	one.click("dialog[open] .actions .btn:not(.primary)")
	one.closed()

	// Read-only: a second tab's card says so.
	two := s.tab(t, one.ctx)
	poll[bool](two, fmt.Sprintf(`dfPage.project === %q && !dfPage.writable`, long), wait)
	eval[bool](two, `(() => { document.activeElement && document.activeElement.blur(); return true })()`)
	two.size(390, 844, "simple")
	two.tapWS("#ws-tab-projects", "projects")
	assert.Contains(t, eval[string](two, `document.querySelector('`+card(long)+`').textContent`), "Read-only")
	two.noHScroll("read-only projects")

	// Examples: a tap opens the new-from-example form.
	one.click(`#pc-examples [data-template="commerce"]`)
	one.dialog("New from example")
	one.click("dialog[open] .actions .btn:not(.primary)")
	one.closed()
}
