//go:build browser

package playground

// The W3 review's cases: a chain of field maps where two fields shared a
// fragment, space on a focused box, the palette while busy, escaped
// toasts, a failed object map stopping accept all, a chain as a busy
// cause, a chain refused part way, db status failing, and held write keys.

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// purchaseFields is each Purchase field's schema mapping, from export.
func (b tab) purchaseFields() map[string]string {
	b.t.Helper()
	var env struct {
		Data struct {
			Contexts []struct {
				Name    string `json:"name"`
				Objects []struct {
					Name   string `json:"name"`
					Fields []struct {
						Name   string `json:"name"`
						Schema string `json:"schema"`
					} `json:"fields"`
				} `json:"objects"`
			} `json:"contexts"`
		} `json:"data"`
	}
	raw := eval[string](b, `dfPage.send("run", {argv: ["export", "--json"]}).then(r => r.stdout)`)
	require.NoError(b.t, json.Unmarshal([]byte(raw), &env), raw)
	out := map[string]string{}
	for _, c := range env.Data.Contexts {
		for _, o := range c.Objects {
			if c.Name == "Ordering" && o.Name == "Purchase" {
				for _, f := range o.Fields {
					out[f.Name] = f.Schema
				}
			}
		}
	}
	return out
}

// rewrite replaces the worker's run replies whose argv (joined by spaces)
// equals line with a failed envelope (exit 1, nothing written).
func (b tab) rewrite(line, code, message string) {
	b.t.Helper()
	env, _ := json.Marshal(map[string]any{"ok": false, "data": nil, "next": []string{},
		"problems": []map[string]string{{"code": code, "severity": "error", "message": message}}})
	eval[bool](b, fmt.Sprintf(`(() => {
		const br = dfPage.bridge;
		const orig = br.worker.onmessage;
		window.__unrewrite = () => { br.worker.onmessage = orig; };
		br.worker.onmessage = (e) => {
			const d = e.data;
			if (d && d.id !== undefined && Array.isArray(d.argv) && d.argv.join(" ") === %q) {
				return orig({data: Object.assign({}, d, {exit: 1, stdout: %q, stderr: "", wrote: false, inproc: undefined})});
			}
			orig(e);
		};
		return true;
	})()`, line, string(env)+"\n"))
}

// releaseWhere delivers the held replies a JS predicate on the reply's
// data accepts (the rest stay held, and holding goes on); it returns how
// many it delivered.
func (b tab) releaseWhere(pred string) int {
	b.t.Helper()
	return eval[int](b, `(() => {
		const keep = [];
		let n = 0;
		for (const e of window.__held) { if ((`+pred+`)(e.data)) { window.__orig(e); n++; } else keep.push(e); }
		window.__held = keep;
		return n;
	})()`)
}

// Two fields shared a fragment (a hand-copied meta URI): the first map of
// the chain gives the copy its own, and the second must still map the
// field the row showed (the capture is taken when the job is built).
func TestBrowser_SchemaSharedFragmentChain(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.mappingView("sharedfrag")
	const path = "contexts/ordering/objects/purchase.yaml"
	src := one.files()[path]
	m := regexp.MustCompile(`/Purchase/orderNumber#([0-9A-Z]+)`).FindStringSubmatch(src)
	require.NotNil(t, m, src)
	edited := regexp.MustCompile(`(/Purchase/orderDate#)[0-9A-Z]+`).ReplaceAllString(src, "${1}"+m[1])
	require.NotEqual(t, src, edited)
	one.plant("sharedfrag", path, []byte(edited))
	one.ping()
	one.settled()
	poll[bool](one, `dfPage.schema.state.suggFresh`, wait)
	st := one.sch()
	require.Equal(t, "orderNumber", st.Rows[1].Field)
	require.Equal(t, "orderDate", st.Rows[3].Field)
	one.skeys("<", "j", " ", "j", "j", " ", "m")
	assert.NotContains(t, one.sch().Toast, "failed")
	f := one.purchaseFields()
	assert.Equal(t, "schema:orderNumber", f["orderNumber"])
	assert.Equal(t, "schema:orderDate", f["orderDate"])
}

// Space on a focused box toggles that box's row (the cursor goes there),
// and the row says it is checked.
func TestBrowser_SchemaFocusedBox(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.mappingView("box")
	one.skeys("<")
	assert.False(t, eval[bool](one, `document.getElementById("sc-props").hasAttribute("aria-readonly")`), "the grid toggles")
	one.do(chromedp.Focus(chromedp.ID("pc-3")))
	one.skeys(" ")
	st := one.sch()
	assert.Equal(t, 3, st.Prow)
	assert.True(t, st.Rows[3].Want)
	assert.False(t, st.Rows[0].Want, "not the cursor's old row")
	assert.Equal(t, "true", eval[string](one, `document.getElementById("pr-3").getAttribute("aria-checked")`))
	assert.Equal(t, "pr-3", eval[string](one, `document.getElementById("sc-props").getAttribute("aria-activedescendant")`))
}

// A palette opened before the workspace got busy ignores the choice (and
// counts it) while busy, in Schema and in Domain.
func TestBrowser_PaletteWhileBusy(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.mappingView("palbusy")
	n := one.actions()
	one.skeys(":")
	one.dialog("Command palette")
	one.do(chromedp.SendKeys(chromedp.ID("palette-q"), "Accept all"))
	one.hold()
	eval[bool](one, `(() => { dfPage.bridge.worker.onmessage({data: {type: "status", files: "changed"}}); return true })()`)
	poll[bool](one, `dfPage.schema.state.hold > 0`, wait)
	one.press(kb.Enter)
	assert.Greater(t, one.sch().Ignored, 0)
	assert.True(t, one.dialogOpen(), "the palette stays open")
	one.release()
	one.settled()
	assert.Equal(t, n, one.actions(), "nothing was written")
	one.press(kb.Escape)
	one.closed()

	// Domain: the same through its palette.
	one.press("g", "d")
	one.idle()
	one.click(`#l-objects [data-name="Order"]`)
	one.keys(kb.Enter)
	one.keys(":")
	one.dialog("Command palette")
	one.do(chromedp.SendKeys(chromedp.ID("palette-q"), "Move field down"))
	one.hold()
	eval[bool](one, `(() => { dfPage.bridge.worker.onmessage({data: {type: "status", files: "changed"}}); return true })()`)
	poll[bool](one, `dfPage.domain.state.hold > 0`, wait)
	one.press(kb.Enter)
	assert.Greater(t, one.state().Ignored, 0)
	assert.True(t, one.dialogOpen())
	one.release()
	one.idle()
	assert.Equal(t, n, one.actions(), "nothing was written")
	one.press(kb.Escape)
	one.closed()
}

// Toasts escape what they interpolate as rows do.
func TestBrowser_ToastsEscaped(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.schemaWS()
	eval[bool](one, "(() => { dfPage.schema.toast(\"a\\u200bb\\nc\"); dfPage.domain.toast(\"x\\u2028y\"); return true })()")
	assert.Equal(t, "a\\u200bb\\nc", one.sch().Toast)
	assert.Equal(t, "x\\u2028y", one.state().Toast)
}

// a on an unmapped object maps it first; when that fails, nothing else is
// written.
func TestBrowser_SchemaAcceptStopsOnObjectFailure(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.newPurchase("objfail")
	one.query("type: order")
	one.to("schema:Order")
	one.skeys(kb.Enter, "]")
	require.Equal(t, "Properties", one.sch().Tab)
	poll[bool](one, `dfPage.schema.state.suggFresh`, wait)
	n := one.actions()
	one.rewrite("--json schema map Ordering.Purchase schema:Order", "model.conflict", "refused for the test")
	one.skeys("a")
	eval[bool](one, `(() => { window.__unrewrite(); return true })()`)
	assert.Contains(t, one.sch().Toast, "stopped, nothing else written")
	assert.Equal(t, n+1, one.actions(), "only the object's map was sent")
	for name, sch := range one.purchaseFields() {
		assert.Empty(t, sch, name)
	}
}

// Accept all is one busy span: keys pressed while its writes and reloads
// are in flight, and between them, are ignored.
func TestBrowser_SchemaChainIsBusy(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.mappingView("chainbusy")
	one.skeys("<")
	n := one.actions()
	one.hold()
	one.press("a")
	for i := 0; i < 4; i++ {
		// Each write's reply, then its reload's three, one step at a time,
		// with a key in between.
		poll[bool](one, `window.__held.length > 0`, wait)
		one.press("j")
		one.releaseWhere(`() => true`)
		poll[bool](one, `window.__held.length >= 3 || !dfPage.session.busy()`, wait)
		one.press("j")
		one.releaseWhere(`() => true`)
	}
	one.release()
	one.settled()
	st := one.sch()
	assert.Equal(t, n+4, one.actions())
	assert.Equal(t, 0, st.Prow, "every j was ignored")
	assert.Contains(t, st.Toast, "4 writes")
}

// A command-bar run that lands between two writes of a chain stops it:
// "1 of 4 done, then refused".
func TestBrowser_SchemaChainRefused(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.mappingView("chainref")
	n := one.actions()
	one.hold()
	one.press("a")
	poll[bool](one, `dfPage.schema.state.writing && window.__held.length > 0`, wait)
	one.do(chromedp.SetValue(chromedp.ID("cmd"), "validate"), chromedp.Click(chromedp.ID("run")))
	poll[bool](one, `!!dfPage.running`, wait)
	// Everything but the command bar's reply: the first write and its
	// reload land, the second write is refused.
	notBar := `(d) => !(d.argv && d.argv.length === 1 && d.argv[0] === "validate")`
	poll[bool](one, `(() => { const keep = []; for (const e of window.__held) { if ((`+notBar+`)(e.data)) window.__orig(e); else keep.push(e); } window.__held = keep; return dfPage.schema.state.toast.includes("then refused"); })()`, wait)
	assert.Contains(t, one.sch().Toast, "1 of 4 done, then refused")
	one.release()
	one.settled()
	assert.Equal(t, n+1, one.actions())
	mapped := 0
	for _, v := range one.purchaseFields() {
		if strings.HasPrefix(v, "schema:") {
			mapped++
		}
	}
	assert.Equal(t, 1, mapped)
}

// db status failing (the server unreachable): Schema says so and never
// searches; Check again asks again.
func TestBrowser_SchemaDBStatusFailed(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.rewrite("--json db status", "db.unavailable", "the schema server did not answer")
	one.schemaWS()
	st := one.sch()
	require.Equal(t, "failed", st.Status)
	assert.Contains(t, eval[string](one, `document.getElementById("sch-msg").textContent`), "db status failed: the schema server did not answer")
	one.query("order")
	assert.Equal(t, 0, one.sch().Runs)
	eval[bool](one, `(() => { window.__unrewrite(); return true })()`)
	one.click(`#db-again`)
	one.settled()
	st = one.sch()
	assert.Equal(t, "ready", st.Status)
	assert.NotEmpty(t, st.Results, "the query runs once the database is there")
}

// A held m, a or u writes once per press, never per auto-repeat.
func TestBrowser_SchemaHeldWriteKeys(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.mappingView("held")
	n := one.actions()
	for _, k := range []string{"m", "a", "u", "U"} {
		one.synth(k, `{repeat: true}`, 0)
		one.settled()
	}
	assert.Equal(t, n, one.actions(), "no write from an auto-repeat")
}

// Domain's s runs one search (none for the previous query), and boxes
// checked on the preview of an unmapped object survive m mapping it.
func TestBrowser_SchemaOneSearchAndKeptBoxes(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.newPurchase("kept")
	st := one.sch()
	assert.Equal(t, 1, st.Runs, "s ran one search")
	assert.Equal(t, []string{"type: purchase\x00hybrid"}, st.Installs)
	one.query("type: order")
	one.to("schema:Order")
	one.skeys(kb.Enter, "]")
	poll[bool](one, `dfPage.schema.state.suggFresh`, wait)
	one.skeys("<", "j", " ")
	require.True(t, one.sch().Rows[1].Want)
	one.skeys("m")
	st = one.sch()
	assert.Contains(t, st.Toast, "1 checked row kept: m maps them")
	poll[bool](one, `dfPage.schema.state.suggFresh`, wait)
	assert.True(t, one.sch().Rows[1].Want)
	one.skeys("m")
	assert.Equal(t, "domainforge schema map Ordering.Purchase.orderNumber schema:orderNumber", one.lastLine())
}
