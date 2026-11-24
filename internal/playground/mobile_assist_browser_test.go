//go:build browser

package playground

// The command sheet's completion and dry-run preview (docs/playground.md,
// Simplified layout): completions come from Go (the worker's complete), a
// tap replaces the word; the preview is a dry run that never writes, Run
// after it is one write carrying its stamp, and a model changed since
// refuses; a newer edit drops a preview held in flight.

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

type assistState struct {
	Items   []string `json:"items"`
	Preview *struct {
		OK    bool     `json:"ok"`
		Files []string `json:"files"`
		Stamp bool     `json:"stamp"`
		Error string   `json:"error"`
	} `json:"preview"`
}

func (b tab) assist() assistState {
	b.t.Helper()
	poll[bool](b, `dfPage.assist.settled`, wait)
	var a assistState
	require.NoError(b.t, jsonOf(eval[string](b, `JSON.stringify(dfPage.assist.state)`), &a))
	return a
}

// spyRuns records the guard of every run the page posts to the worker.
func (b tab) spyRuns() {
	b.t.Helper()
	eval[bool](b, `(() => {
		const w = dfPage.bridge.worker;
		if (window.__runs) return true;
		window.__runs = [];
		const post = w.postMessage.bind(w);
		w.postMessage = (m) => { if (m && m.type === "run") window.__runs.push({id: m.id, line: m.line || "", argv: m.argv || [], guard: m.guard || "", stamp: !!m.stamp}); return post(m); };
		return true;
	})()`)
}

// holdRuns is hold for run replies only (completions still answer).
func (b tab) holdRuns() {
	b.t.Helper()
	eval[bool](b, `(() => {
		const br = dfPage.bridge;
		window.__orig = br.worker.onmessage;
		window.__held = [];
		br.worker.onmessage = (e) => { if (e.data && e.data.id !== undefined && window.__runs.some((r) => r.id === e.data.id)) window.__held.push(e); else window.__orig(e); };
		return true;
	})()`)
}

func jsonOf(s string, v any) error { return json.Unmarshal([]byte(s), v) }

// runOf is the last run the page posted with that line.
func (b tab) runOf(line string) map[string]any {
	b.t.Helper()
	var r map[string]any
	require.NoError(b.t, jsonOf(eval[string](b, fmt.Sprintf(`JSON.stringify(window.__runs.findLast((r) => r.line === %q) || null)`, line)), &r))
	require.NotNil(b.t, r, "a run of %q", line)
	return r
}

func TestBrowser_SimplifiedCommandAssist(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.applied("assist", fixDoc)
	var order string
	for p := range one.files() {
		if strings.HasSuffix(p, "objects/order.yaml") {
			order = p
		}
	}
	require.NotEmpty(t, order)

	// Advanced: the bar as it was (no completions, no preview).
	one.do(chromedp.Focus(chromedp.ID("cmd")))
	one.typed("obj")
	assert.False(t, eval[bool](one, `!!document.getElementById("cmd-assist").offsetParent`), "Advanced draws none of it")
	eval[bool](one, `(() => { document.getElementById("cmd").value = ""; document.activeElement.blur(); return true })()`)

	one.size(390, 844, "simple")
	one.spyRuns()
	one.click("#cmd-open")
	one.typed("obj")
	assert.Equal(t, []string{"object"}, one.assist().Items)
	one.click(`#cmd-items [data-text="object"]`)
	assert.Equal(t, "object ", eval[string](one, `document.getElementById("cmd").value`))
	assert.Contains(t, one.assist().Items, "edit")
	one.typed("edit Shop.Order --desc")
	assert.Equal(t, []string{"--description"}, one.assist().Items)
	assert.Contains(t, eval[string](one, `document.getElementById("cmd-usage").textContent`), "object edit")
	one.click(`#cmd-items [data-text="--description"]`)
	assert.Equal(t, "object edit Shop.Order --description ", eval[string](one, `document.getElementById("cmd").value`))
	assert.Empty(t, one.small("#cmd-sheet button"))
	one.noHScroll("completions")

	// The preview: a dry run, no write, no log; the diff is shown.
	counts := eval[int](one, `dfPage.counts`)
	entries := eval[int](one, `dfPage.entries.length`)
	files := one.files()
	one.typed("Assisted.")
	a := one.assist()
	require.NotNil(t, a.Preview)
	assert.True(t, a.Preview.OK, a.Preview.Error)
	assert.Equal(t, []string{order}, a.Preview.Files)
	assert.True(t, a.Preview.Stamp)
	assert.Contains(t, eval[string](one, `document.getElementById("cmd-preview-body").textContent`), "Assisted.")
	assert.Contains(t, eval[string](one, `document.getElementById("run").textContent`), "writes 1 file")
	assert.Equal(t, files, one.files(), "a preview never writes")
	assert.Equal(t, counts, eval[int](one, `dfPage.counts`))
	assert.Equal(t, entries, eval[int](one, `dfPage.entries.length`), "nor logs")
	assert.True(t, eval[bool](one, `window.__runs.at(-1).stamp && window.__runs.at(-1).argv.includes("--dry-run")`))
	one.noHScroll("preview")

	// Run after the preview: one write, guarded by its stamp.
	one.rawClick("#run")
	poll[bool](one, fmt.Sprintf(`dfPage.entries.length > %d && dfPage.busy === 0`, entries), wait)
	one.idle()
	assert.Equal(t, 0, eval[int](one, fmt.Sprintf(`dfPage.entries[%d].exit`, entries)))
	assert.NotEmpty(t, one.runOf("object edit Shop.Order --description Assisted.")["guard"], "Run carries the preview's stamp")
	assert.Equal(t, counts+1, eval[int](one, `dfPage.counts`), "one write")
	assert.Contains(t, one.files()[order], "Assisted.")

	// A model changed since the preview (another tab's write) refuses the
	// Run: exit 5, nothing written.
	one.click("#cmd-open")
	one.typed("object edit Shop.Order --description Stale.")
	require.True(t, one.assist().Preview.OK)
	src := strings.Replace(one.files()[order], "Assisted.", "Changed elsewhere.", 1)
	one.plant("assist", order, []byte(src))
	one.ping()
	entries = eval[int](one, `dfPage.entries.length`)
	one.rawClick("#run")
	poll[bool](one, fmt.Sprintf(`dfPage.entries.length > %d && dfPage.busy === 0`, entries), wait)
	one.idle()
	e := eval[string](one, fmt.Sprintf(`JSON.stringify(dfPage.entries[%d])`, entries))
	assert.Contains(t, e, `"exit":5`)
	assert.Contains(t, e, "changed since the dry run shown")
	assert.NotContains(t, one.files()[order], "Stale.", "refused: nothing written")
	assert.Contains(t, one.files()[order], "Changed elsewhere.")

	// An edit after the preview drops it: Run before the next preview is
	// the plain bar's (no guard).
	one.click("#cmd-open")
	one.typed("object edit Shop.Order --description One.")
	require.NotNil(t, one.assist().Preview)
	entries = eval[int](one, `dfPage.entries.length`)
	one.typed("x")
	assert.Equal(t, "Run", eval[string](one, `document.getElementById("run").textContent`), "the shown preview is dropped at once")
	one.rawClick("#run")
	poll[bool](one, fmt.Sprintf(`dfPage.entries.length > %d && dfPage.busy === 0`, entries), wait)
	one.idle()
	assert.Empty(t, one.runOf("object edit Shop.Order --description One.x")["guard"])
	assert.Contains(t, one.files()[order], "One.x")

	// A line set without an input event (a Recent tap, the history) drops
	// the preview shown: Run sends it without a guard.
	one.click("#cmd-open")
	one.typed("object edit Shop.Order --description Recent.")
	require.NotNil(t, one.assist().Preview)
	one.click("#cmd-recent-0")
	recent := eval[string](one, `document.getElementById("cmd").value`)
	require.NotEqual(t, "object edit Shop.Order --description Recent.", recent)
	one.assist()
	assert.NotContains(t, eval[string](one, `document.getElementById("cmd-preview").textContent`), "Recent.", "the preview of the line before is gone")
	assert.NotContains(t, eval[string](one, `document.getElementById("run").textContent`), "writes 1 file", "the recent line writes nothing new")
	// The history: ↑ sets the line; the preview shown goes at once.
	one.typed(" ")
	eval[bool](one, `(() => { const e = document.getElementById("cmd"); e.value = "object edit Shop.Order --description Up."; e.dispatchEvent(new Event("input")); return true })()`)
	require.NotNil(t, one.assist().Preview)
	one.do(chromedp.KeyEvent(kb.ArrowUp))
	assert.NotContains(t, eval[string](one, `document.getElementById("cmd-preview").textContent`), "Up.")
	eval[bool](one, `(() => { document.getElementById("cmd").value = ""; return true })()`)
	one.do(chromedp.KeyEvent(kb.Escape))
	one.closed()

	// Hold/release on the completions: replies held, then the text moves
	// on; only the reply for the text shown applies.
	one.click("#cmd-open")
	one.hold()
	one.typed("obj")
	one.typed("e")
	one.release()
	assert.Equal(t, []string{"object"}, one.assist().Items)
	eval[bool](one, `(() => { document.getElementById("cmd").value = ""; return true })()`)
	one.do(chromedp.KeyEvent(kb.Escape))
	one.closed()

	// Hold/release: a preview held in flight, then an edit; the held reply
	// lands after and is dropped; the preview shown is the new line's.
	one.click("#cmd-open")
	one.holdRuns()
	one.typed("object edit Shop.Order --description Held.")
	poll[bool](one, `window.__runs.length > 0 && window.__runs.at(-1).stamp && window.__runs.at(-1).argv.includes("Held.")`, wait)
	one.typed("x")
	poll[bool](one, `window.__runs.at(-1).argv.includes("Held.x")`, wait)
	one.release()
	a = one.assist()
	require.NotNil(t, a.Preview)
	assert.Contains(t, eval[string](one, `document.getElementById("cmd-preview-body").textContent`), "Held.x")
	assert.Equal(t, "object edit Shop.Order --description Held.x", eval[string](one, `document.getElementById("cmd").value`))
	eval[bool](one, `(() => { document.getElementById("cmd").value = ""; return true })()`)
	one.do(chromedp.KeyEvent("\x1b"))
	one.closed()

	// Read-only: the preview says the tab cannot write; nothing changes.
	two := s.tab(t, one.ctx)
	poll[bool](two, `dfPage.project === "assist" && !dfPage.writable`, wait)
	eval[bool](two, `(() => { document.activeElement && document.activeElement.blur(); return true })()`)
	two.size(390, 844, "simple")
	before := two.files()
	two.click("#cmd-open")
	poll[bool](two, `document.activeElement.id === "cmd"`, wait)
	two.typed("object edit Shop.Order --description RO.")
	a = two.assist()
	require.NotNil(t, a.Preview, eval[string](two, `JSON.stringify({v: document.getElementById("cmd").value, open: document.getElementById("cmd-sheet").open, simple: dfPage.layout.mode})`))
	assert.False(t, a.Preview.OK)
	assert.Equal(t, before, two.files())
}
