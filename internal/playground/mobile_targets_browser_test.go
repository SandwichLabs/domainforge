//go:build browser

package playground

// The review round on slice 2 (docs/playground.md, Simplified layout):
// the field sheet never writes under a name it does not show, its
// Rename… and All properties… act on its own field or nothing, an
// identity field's Required is fixed; the command sheet's preview is of
// the line, the Input and the attached files as they are (a slow read
// runs none until it lands), whatever output flags the line has.

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func (b tab) sheetOn(field string) {
	b.t.Helper()
	b.click(fmt.Sprintf(`#d-body .fcard[data-field=%q]`, field))
	b.dialog("Edit field")
}

func (b tab) alertText() string {
	b.t.Helper()
	poll[bool](b, `(document.querySelector("dialog[open] [role=alert]") || {textContent: ""}).textContent.length > 0`, wait)
	return eval[string](b, `document.querySelector("dialog[open] [role=alert]").textContent`)
}

func TestBrowser_SimplifiedFieldSheetTargets(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.applied("fsheet", fixDoc)
	eval[bool](one, `(() => { document.activeElement && document.activeElement.blur(); return true })()`)
	one.size(390, 844, "simple")
	one.tapWS("#ws-tab-domain", "domain")
	one.toContexts()
	one.click(`#l-contexts [data-name="Shop"]`)
	one.click(`#l-objects [data-name="Order"]`)

	// The reviewer's repro: the field renamed under the open sheet. Save
	// would have written Shop.Order.cart while the sheet and its Runs:
	// line say Shop.Order.basket: refused, nothing written.
	one.sheetOn("basket")
	one.behind("object", "field", "rename", "Shop.Order.basket", "cart")
	one.ping()
	one.click(`dialog[open] .card-seg [data-v="1"]`)
	assert.Contains(t, eval[string](one, `document.getElementById("fs-runs").textContent`), "Shop.Order.basket")
	files := one.files()
	one.rawClick("dialog[open] button[type=submit]")
	assert.Contains(t, one.alertText(), "renamed since this sheet opened")
	one.idle()
	assert.Equal(t, files, one.files(), "nothing written")
	assert.Contains(t, one.state().Toast, "renamed since")
	one.do(chromedp.KeyEvent(kb.Escape))
	one.closed()
	// The object renamed under the sheet: the same.
	one.sheetOn("total")
	one.behind("object", "rename", "Shop.Order", "Purchase")
	one.ping()
	one.click(`dialog[open] .card-seg [data-v="1"]`)
	files = one.files()
	one.rawClick("dialog[open] button[type=submit]")
	assert.Contains(t, one.alertText(), "Shop.Purchase.total now")
	one.idle()
	assert.Equal(t, files, one.files(), "nothing written")
	one.do(chromedp.KeyEvent(kb.Escape))
	one.closed()

	// Rename… on a field removed (and reloaded) since: refused, never the
	// neighbour the cursor fell to.
	one.sheetOn("cart")
	one.behind("object", "field", "rm", "Shop.Purchase.cart", "--yes")
	one.ping()
	one.click("#fs-rename")
	one.idle()
	assert.False(t, one.dialogOpen(), "no rename form for a neighbour")
	assert.Contains(t, one.state().Toast, "gone")
	// All properties…: the sheet's own field.
	one.sheetOn("total")
	one.click("#fs-all")
	one.dialog("Edit Shop.Purchase.total")
	one.do(chromedp.KeyEvent(kb.Escape))
	one.closed()

	// An identity field: Required is fixed, never sent.
	one.sheetOn("id")
	assert.True(t, eval[bool](one, `document.querySelector("dialog[open] [name=req]").disabled && document.querySelector("dialog[open] [name=req]").checked`))
	assert.True(t, eval[bool](one, `document.querySelector('dialog[open] .card-seg [data-v="0..1"]').disabled && document.querySelector('dialog[open] .card-seg [data-v="0..*"]').disabled`))
	one.click(`dialog[open] .card-seg [data-v="1..*"]`)
	runs := eval[string](one, `document.getElementById("fs-runs").textContent`)
	assert.Contains(t, runs, "--type 'list uuid'")
	assert.NotContains(t, runs, "--required")
	one.do(chromedp.KeyEvent(kb.Escape))
	one.closed()
}

func TestBrowser_SimplifiedPreviewInputs(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.applied("pinputs", fixDoc)
	eval[bool](one, `(() => { document.activeElement && document.activeElement.blur(); return true })()`)
	one.size(390, 844, "simple")
	one.spyRuns()
	files := one.files()

	// The line's output flags: the preview is still JSON and a dry run.
	one.click("#cmd-open")
	one.typed("object edit Shop.Order --description Yaml. --output yaml")
	a := one.assist()
	require.NotNil(t, a.Preview)
	assert.True(t, a.Preview.OK, a.Preview.Error)
	assert.Contains(t, eval[string](one, `document.getElementById("cmd-preview-body").textContent`), "Yaml.")
	assert.Equal(t, files, one.files(), "never writes")
	eval[bool](one, `(() => { document.getElementById("cmd").value = ""; return true })()`)
	one.do(chromedp.KeyEvent(kb.Escape))
	one.closed()

	// Editing the Input asks again: the preview follows the document.
	one.click("#cmd-open")
	one.click("#stdin-toggle")
	eval[bool](one, `(() => { const c = document.getElementById("cmd"); c.value = "apply -f -"; c.dispatchEvent(new Event("input")); return true })()`)
	one.assist()
	doc := "contexts:\n  - name: Shop\n    objects:\n      - name: FromInput\n        kind: value_object\n"
	eval[bool](one, fmt.Sprintf(`(() => { const e = document.getElementById("stdin"); e.value = %q; e.dispatchEvent(new Event("input")); return true })()`, doc))
	a = one.assist()
	require.NotNil(t, a.Preview)
	assert.Contains(t, eval[string](one, `document.getElementById("cmd-preview-body").textContent`), "FromInput")
	eval[bool](one, fmt.Sprintf(`(() => { const e = document.getElementById("stdin"); e.value = %q; e.dispatchEvent(new Event("input")); return true })()`, strings.Replace(doc, "FromInput", "Edited", 1)))
	one.assist()
	body := eval[string](one, `document.getElementById("cmd-preview-body").textContent`)
	assert.Contains(t, body, "Edited")
	assert.NotContains(t, body, "FromInput")

	// An attached file read slowly: no preview runs until it lands, then
	// the preview is of it; Run after it carries its stamp.
	dir := t.TempDir()
	path := filepath.Join(dir, "doc.yaml")
	require.NoError(t, os.WriteFile(path, []byte(strings.Replace(doc, "FromInput", "Attached", 1)), 0o600))
	eval[bool](one, `(() => { const e = document.getElementById("stdin"); e.value = ""; e.dispatchEvent(new Event("input")); return true })()`)
	eval[bool](one, `(() => { const c = document.getElementById("cmd"); c.value = "apply -f doc.yaml"; c.dispatchEvent(new Event("input")); return true })()`)
	a = one.assist()
	require.NotNil(t, a.Preview)
	assert.False(t, a.Preview.OK, "no such file yet")
	eval[bool](one, `(() => {
		window.__textGo = null;
		const orig = File.prototype.text;
		File.prototype.text = function () { const f = this; return new Promise((r) => { window.__textGo = () => orig.call(f).then(r); }); };
		return true;
	})()`)
	runs := eval[int](one, `window.__runs.length`)
	one.do(chromedp.SetUploadFiles(chromedp.ID("attach"), []string{path}))
	poll[bool](one, `!!window.__textGo && dfPage.attaching > 0`, wait)
	assert.Nil(t, one.assist().Preview, "the files before are not these")
	assert.Equal(t, runs, eval[int](one, `window.__runs.length`), "no preview while the file is read")
	eval[bool](one, `(() => { window.__textGo(); return true })()`)
	poll[bool](one, `dfPage.attaching === 0`, wait)
	a = one.assist()
	require.NotNil(t, a.Preview)
	assert.True(t, a.Preview.OK, a.Preview.Error)
	assert.Contains(t, eval[string](one, `document.getElementById("cmd-preview-body").textContent`), "Attached")
	entries := eval[int](one, `dfPage.entries.length`)
	one.rawClick("#run")
	poll[bool](one, fmt.Sprintf(`dfPage.entries.length > %d && dfPage.busy === 0`, entries), wait)
	one.idle()
	assert.NotEmpty(t, one.runOf("apply -f doc.yaml")["guard"], "Run on the previewed line and files carries the stamp")
	assert.True(t, eval[bool](one, `dfPage.session.S.snap.doc.contexts.find((c) => c.name === "Shop").objects.some((o) => o.name === "Attached")`), "the write landed")
}
