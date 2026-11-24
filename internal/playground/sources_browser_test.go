//go:build browser

package playground

// Sources and shards in the playground (REQ-048): the sources of an
// element shown (a url as a link only for http and https) and edited
// through `source add|set|clear`, one write per save, replayed natively;
// the editors refuse a stale list (another tab, the command bar) and a
// stale stamp; busy ignores w; a read-only tab shows them and refuses the
// edit; term and requirement forms carry the shard (only in the dir
// layout) and the external ID, through a sharded zip imported and
// exported unchanged, undone to the original bytes.

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/bundle"
	"github.com/SandwichLabs/domainforge/internal/cliform"
)

// sourcesOf is an element's sources from the page's export: the object
// Ordering.Order, or (ctx true) the context Ordering.
func (b tab) sourcesOf(ctx bool) []map[string]any {
	b.t.Helper()
	var env struct {
		Data struct {
			Contexts []struct {
				Name    string           `json:"name"`
				Sources []map[string]any `json:"sources"`
				Objects []struct {
					Name    string           `json:"name"`
					Sources []map[string]any `json:"sources"`
				} `json:"objects"`
			} `json:"contexts"`
		} `json:"data"`
	}
	raw := eval[string](b, `dfPage.send("run", {argv: ["export", "--json"]}).then(r => r.stdout)`)
	require.NoError(b.t, json.Unmarshal([]byte(raw), &env), raw)
	for _, c := range env.Data.Contexts {
		if c.Name != "Ordering" {
			continue
		}
		if ctx {
			return c.Sources
		}
		for _, o := range c.Objects {
			if o.Name == "Order" {
				return o.Sources
			}
		}
	}
	return nil
}

func refs(xs []map[string]any) []string {
	out := []string{}
	for _, x := range xs {
		r, _ := x["ref"].(string)
		out = append(out, r)
	}
	return out
}

// openOrder selects Ordering.Order in Domain.
func (b tab) openOrder() {
	b.t.Helper()
	b.click(`#l-contexts [data-name="Ordering"]`)
	b.click(`#l-objects [data-name="Order"]`)
	require.Equal(b.t, "Ordering.Order", b.state().Ref)
}

func (b tab) toastText() string { return b.state().Toast }

func TestBrowser_SourcesJourney(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("src-journey")
	before := one.files()
	nLog := len(eval[[]string](one, `[...document.querySelectorAll("#output .entry.action:not(.failed) .cmdline")].map(e => e.textContent)`))

	// The file layout: no shard field.
	one.keys("3", "n")
	one.dialog("New term")
	assert.False(t, eval[bool](one, `!!document.querySelector("dialog[open] [name=shard]")`), "no shard in the file layout")
	one.do(chromedp.KeyEvent(kb.Escape))
	one.closed()

	// Add: w on the object, Add, the form; one source add.
	one.openOrder()
	one.keys("w")
	one.dialog("Sources of object Ordering.Order")
	assert.Contains(t, eval[string](one, `document.querySelector("dialog[open]").textContent`), "No sources yet")
	one.click(`dialog[open] [data-action=add-source]`)
	one.dialog("Add a source to object Ordering.Order")
	one.fill(map[string]string{"ref": "MCC § 13-72-065(A)", "url": "https://example.org/mcc?x=1", "path": "app/order.go", "line": "42", "symbol": "Order.Place", "note": "two\nlines"})
	one.closed()
	src := `{"ref":"MCC § 13-72-065(A)","path":"app/order.go","line":42,"symbol":"Order.Place","url":"https://example.org/mcc?x=1","note":"two\nlines"}`
	assert.Equal(t, expectLine([]string{"source", "add", "Ordering.Order", "--kind", "object", "--source", src}), one.lastLine())
	got := one.sourcesOf(false)
	require.Len(t, got, 1)
	assert.Equal(t, map[string]any{"ref": "MCC § 13-72-065(A)", "path": "app/order.go", "line": 42.0, "symbol": "Order.Place", "url": "https://example.org/mcc?x=1", "note": "two\nlines"}, got[0])

	// Shown: the url as a link that opens elsewhere, never fetched; the
	// rest as text.
	one.click(`#l-objects [data-name="Order"]`)
	one.keys("[") // Fields -> Overview
	require.Equal(t, "Overview", one.state().Tab)
	link := eval[map[string]string](one, `(() => { const a = document.querySelector("#d-body .source-item a.source-url"); return a ? {href: a.getAttribute("href"), rel: a.rel, target: a.target, text: a.textContent} : {} })()`)
	assert.Equal(t, map[string]string{"href": "https://example.org/mcc?x=1", "rel": "noopener noreferrer", "target": "_blank", "text": "https://example.org/mcc?x=1"}, link)
	assert.Contains(t, eval[string](one, `document.querySelector("#d-body .source-item").textContent`), "app/order.go:42")
	assert.Equal(t, 0, eval[int](one, `performance.getEntriesByType("resource").filter(e => e.name.startsWith("https://example.org")).length`), "the page never fetches a url")

	// Edit one (source set with the whole list), add another, remove the
	// first, clear: each one write.
	one.keys("w")
	one.dialog("Sources of object Ordering.Order")
	one.click(`dialog[open] [data-action=edit-source][data-index="0"]`)
	one.dialog("Edit source 1 of object Ordering.Order")
	one.fill(map[string]string{"ref": "MCC § 13-72-070"})
	one.closed()
	assert.Contains(t, one.lastLine(), "domainforge source set Ordering.Order --kind object --source")
	assert.Equal(t, []string{"MCC § 13-72-070"}, refs(one.sourcesOf(false)))
	one.keys("w")
	one.click(`dialog[open] [data-action=add-source]`)
	one.fill(map[string]string{"ref": "RFC 9457"})
	one.closed()
	assert.Equal(t, []string{"MCC § 13-72-070", "RFC 9457"}, refs(one.sourcesOf(false)))
	// Nothing changed sends nothing.
	one.keys("w")
	one.click(`dialog[open] [data-action=edit-source][data-index="1"]`)
	n := one.actions()
	one.submit()
	one.closed()
	assert.Equal(t, n, one.actions(), "an unchanged edit sends nothing")
	// An empty source is refused inline.
	one.keys("w")
	one.click(`dialog[open] [data-action=add-source]`)
	one.fill(map[string]string{"note": "only a note"})
	assert.Contains(t, one.formError(), "give a ref, a path or a url")
	one.do(chromedp.KeyEvent(kb.Escape))
	one.closed()
	one.keys("w")
	one.click(`dialog[open] [data-action=remove-source][data-index="0"]`)
	one.dialog("Remove source 1")
	one.click(`dialog[open] [data-action=confirm]`)
	one.closed()
	assert.Equal(t, []string{"RFC 9457"}, refs(one.sourcesOf(false)))
	one.keys("w")
	one.click(`dialog[open] [data-action=clear-sources]`)
	one.dialog("Remove every source")
	one.click(`dialog[open] [data-action=confirm]`)
	one.closed()
	assert.Equal(t, expectLine([]string{"source", "clear", "Ordering.Order", "--kind", "object"}), one.lastLine())
	assert.Empty(t, one.sourcesOf(false))

	// A field (Fields tab) and a rule (Rules) take theirs the same way.
	one.click(`#l-objects [data-name="Order"]`)
	one.keys("]", kb.Enter) // Overview -> Fields, into the grid
	require.Equal(t, "Fields", one.state().Tab)
	require.Equal(t, "main", one.state().Focus)
	field := one.state().Field
	one.keys("w")
	one.dialog("Sources of field Ordering.Order." + field)
	one.click(`dialog[open] [data-action=add-source]`)
	one.fill(map[string]string{"path": "db/schema.sql", "line": "7"})
	one.closed()
	assert.Equal(t, expectLine([]string{"source", "add", "Ordering.Order." + field, "--kind", "field", "--source", `{"path":"db/schema.sql","line":7}`}), one.lastLine())
	assert.Contains(t, eval[string](one, `document.querySelector("#d-body .field-sources").textContent`), "db/schema.sql:7")
	// The other kinds Domain shows: a machine and a transition (the
	// Lifecycle tab's rows), a context, a term and a requirement.
	add := func(title, ref, kind string) {
		t.Helper()
		one.keys("w")
		one.dialog("Sources of " + title)
		one.click(`dialog[open] [data-action=add-source]`)
		one.fill(map[string]string{"ref": "cite " + kind})
		one.closed()
		assert.Equal(t, expectLine([]string{"source", "add", ref, "--kind", kind, "--source", `{"ref":"cite ` + kind + `"}`}), one.lastLine())
	}
	one.click(`#l-objects [data-name="Order"]`)
	for range 6 {
		if one.state().Tab == "Lifecycle" {
			break
		}
		one.keys("]")
	}
	require.Equal(t, "Lifecycle", one.state().Tab)
	one.keys(kb.Enter)
	require.True(t, strings.HasPrefix(one.lc().Lc, "m:"), one.lc().Lc)
	add("machine Ordering.Order#lifecycle", "Ordering.Order#lifecycle", "machine")
	for range 40 {
		if strings.HasPrefix(one.lc().Lc, "t:") {
			break
		}
		one.keys("j")
	}
	lc := one.lc().Lc
	require.True(t, strings.HasPrefix(lc, "t:"), lc)
	add("transition", "Ordering.Order#"+strings.TrimPrefix(lc, "t:"), "transition")
	assert.Contains(t, eval[string](one, `document.querySelector("#d-body .lc-sources").textContent`), "cite transition")
	one.click(`#l-contexts [data-name="Ordering"]`)
	add("context Ordering", "Ordering", "context")
	one.click(`#l-terms [data-name="Order"]`)
	add("term Order", "Order", "term")
	one.click(`#l-reqs [data-name="REQ-001"]`)
	add("requirement REQ-001", "REQ-001", "requirement")
	assert.Contains(t, eval[string](one, `document.getElementById("d-body").textContent`), "cite requirement")

	one.rules()
	one.toSet("Ordering.Order")
	one.toRule("R-001")
	one.keys("w")
	one.dialog("Sources of rule R-001")
	one.click(`dialog[open] [data-action=add-source]`)
	one.fill(map[string]string{"ref": "Pricing policy §2", "url": "http://example.gov/policy"})
	one.closed()
	assert.Equal(t, expectLine([]string{"source", "add", "R-001", "--kind", "rule", "--source", `{"ref":"Pricing policy §2","url":"http://example.gov/policy"}`}), one.lastLine())
	one.keys(kb.Enter)
	assert.Equal(t, "http://example.gov/policy", eval[string](one, `(document.querySelector("#r-body a.source-url") || {}).href || ""`))
	// A flow ([3]) and a step (the Swimlane); a failure path's are its
	// step's.
	one.flows()
	one.fkeys("3")
	one.fTo2Flow("Ordering.PlaceOrder")
	one.keys("w")
	one.dialog("Sources of flow Ordering.PlaceOrder")
	one.click(`dialog[open] [data-action=add-source]`)
	one.fill(map[string]string{"ref": "Checkout runbook"})
	one.closed()
	one.fsettled()
	assert.Equal(t, expectLine([]string{"source", "add", "Ordering.PlaceOrder", "--kind", "flow", "--source", `{"ref":"Checkout runbook"}`}), one.lastLine())
	one.fkeys(kb.Enter)
	one.fTo("s:CapturePayment", true)
	one.keys("w")
	one.dialog("Sources of step Ordering.PlaceOrder/CapturePayment")
	one.click(`dialog[open] [data-action=add-source]`)
	one.fill(map[string]string{"path": "payments/capture.go", "symbol": "Capture"})
	one.closed()
	one.fsettled()
	assert.Equal(t, expectLine([]string{"source", "add", "Ordering.PlaceOrder/CapturePayment", "--kind", "step", "--source", `{"path":"payments/capture.go","symbol":"Capture"}`}), one.lastLine())
	assert.Contains(t, eval[string](one, `[...document.querySelectorAll(".lane-sources")].map(e => e.textContent).join("|")`), "payments/capture.go")
	one.domain()

	// Every line, replayed natively, makes the same model.
	lines := eval[[]string](one, `[...document.querySelectorAll("#output .entry.action:not(.failed) .cmdline")].map(e => e.textContent.slice(2))`)[nLog:]
	nativeDir := filepath.Join(s.tmp, "native", "src")
	require.NoError(t, os.MkdirAll(nativeDir, 0o755))
	_, code := native(t, s.bin, s.env, nativeDir, "init", "src-journey")
	require.Equal(t, 0, code)
	modelPath, err := filepath.Abs(filepath.Join(repoRoot(), "examples", "checkout", "model.yaml"))
	require.NoError(t, err)
	_, code = native(t, s.bin, s.env, nativeDir, "apply", "-f", modelPath)
	require.Equal(t, 0, code)
	for _, l := range lines {
		args, err := cliform.Split(l)
		require.NoError(t, err)
		out, code := native(t, s.bin, s.env, nativeDir, args...)
		require.Equal(t, 0, code, "%s: %s", l, out)
	}
	want, _ := native(t, s.bin, s.env, nativeDir, "export", "--json")
	gotExp := eval[string](one, `dfPage.send("run", {argv: ["export", "--json"]}).then(r => r.stdout)`)
	assert.Equal(t, exportJSON(t, want), exportJSON(t, gotExp))

	// Undone to the original bytes.
	one.do(chromedp.Focus(chromedp.ID("l-contexts")))
	for range one.state().Undo {
		one.keys("u")
	}
	assert.Equal(t, before, one.files(), "back to the original bytes")

	// A hand-written source with a javascript: url is shown as text,
	// never a link (validate reports it).
	ctxFile := one.files()["contexts/ordering/context.yaml"]
	one.plant("src-journey", "contexts/ordering/context.yaml", []byte(ctxFile+"sources:\n  - ref: <img src=x onerror=alert(1)>\n    url: \"javascript:alert(1)\"\n  - url: \"https://user:pw@example.org/x\"\n"))
	one.ping()
	one.click(`#l-contexts [data-name="Ordering"]`)
	require.Equal(t, "context", one.state().Kind)
	assert.Equal(t, 0, eval[int](one, `document.querySelectorAll("#d-body a").length`), "no link for javascript: or a url with user information")
	assert.Contains(t, eval[string](one, `document.querySelector("#d-body .sources").textContent`), "javascript:alert(1)")
	assert.Equal(t, 0, eval[int](one, `document.querySelectorAll("#d-body img").length`), "model text is text")
	assert.Len(t, one.sourcesOf(true), 2)
}

// The editors refuse a stale target: a list changed behind an open form
// (the shown stamp), and behind an open confirm (after the reload: the
// list compared); busy ignores w (a reload held), and a submit held is
// one write; a read-only tab shows the sources and refuses the edit.
func TestBrowser_SourcesStaleBusyReadOnly(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("src-stale")
	ok(t, one.run(`source add Ordering.Order --source '{ref: first}'`))
	one.domain()
	one.openOrder()

	// The shown stamp: changed behind the open form (no reload yet).
	one.keys("w")
	one.click(`dialog[open] [data-action=edit-source][data-index="0"]`)
	one.dialog("Edit source 1")
	one.behind("source", "add", "Ordering.Order", "--source", "{ref: behind}")
	one.fill(map[string]string{"ref": "edited"})
	require.True(t, one.dialogOpen(), "refused: the form stays")
	assert.Contains(t, one.formError(), "changed since this was shown")
	one.do(chromedp.KeyEvent(kb.Escape))
	one.closed()
	one.idle()
	assert.Equal(t, []string{"first", "behind"}, refs(one.sourcesOf(false)), "nothing written")

	// An unrelated change behind the open form: the first Save is refused
	// by the shown stamp (the page reloads), the retry goes through, since
	// the element's list is still the one shown.
	one.keys("w")
	one.click(`dialog[open] [data-action=edit-source][data-index="0"]`)
	one.dialog("Edit source 1")
	one.behind("context", "add", "Billing")
	one.fill(map[string]string{"note": "retried"})
	require.True(t, one.dialogOpen())
	assert.Contains(t, one.formError(), "changed since this was shown")
	one.idle()
	one.submit()
	one.closed()
	got0 := one.sourcesOf(false)
	assert.Equal(t, []string{"first", "behind"}, refs(got0))
	assert.Equal(t, "retried", got0[0]["note"])

	// The list: changed behind an open confirm, after a reload.
	one.keys("w")
	one.click(`dialog[open] [data-action=remove-source][data-index="0"]`)
	one.dialog("Remove source 1")
	one.behind("source", "add", "Ordering.Order", "--source", "{ref: third}")
	one.ping()
	one.click(`dialog[open] [data-action=confirm]`)
	one.closed()
	one.idle()
	assert.Contains(t, one.toastText(), "changed since this was shown")
	assert.Equal(t, []string{"first", "behind", "third"}, refs(one.sourcesOf(false)), "nothing removed")

	// The element removed behind the open form: gone, nothing sent.
	ok(t, one.run("object add Ordering.Shelf --kind aggregate"))
	one.domain()
	one.click(`#l-objects [data-name="Shelf"]`)
	one.keys("w")
	one.click(`dialog[open] [data-action=add-source]`)
	one.behind("rm", "Ordering.Shelf", "--kind", "object", "--yes")
	one.ping()
	one.fill(map[string]string{"ref": "x"})
	assert.Contains(t, one.formError(), "is gone")
	one.do(chromedp.KeyEvent(kb.Escape))
	one.closed()
	one.openOrder()

	// Busy: a reload held, w is ignored (no dialog), counted; once idle,
	// it opens.
	one.hold()
	eval[bool](one, `(() => { dfPage.bridge.worker.onmessage({data: {type: "status", files: "changed"}}); return true })()`)
	poll[bool](one, `dfPage.domain.state.hold > 0`, wait)
	one.press("w")
	assert.False(t, one.dialogOpen(), "busy: w ignored, not queued")
	assert.Positive(t, eval[int](one, `dfPage.domain.state.ignored`))
	one.release()
	one.idle()
	assert.False(t, one.dialogOpen(), "nothing acts later")
	one.keys("w")
	one.dialog("Sources of object Ordering.Order")

	// A submit held: pressing Save again sends nothing more; the result
	// lands on the form it started from.
	one.click(`dialog[open] [data-action=add-source]`)
	one.dialog("Add a source")
	eval[bool](one, `(() => { document.querySelector("dialog[open] [name=ref]").value = "held"; return true })()`)
	one.hold()
	eval[bool](one, `(() => { const b = document.querySelector("dialog[open] button[type=submit]"); b.click(); b.click(); return true })()`)
	poll[bool](one, `dfPage.domain.state.writing`, wait)
	one.press("w")
	one.release()
	one.closed()
	one.idle()
	assert.Equal(t, []string{"first", "behind", "third", "held"}, refs(one.sourcesOf(false)), "one write")

	// At the caps: 64 sources. Add is off; an edit sends the whole list
	// (64 --source words) when it fits the bridge's 64 KiB of arguments,
	// and is refused inline, nothing sent, when it does not.
	big := []string{"source", "set", "Ordering.Order", "--kind", "object"}
	for i := range 64 {
		big = append(big, "--source", `{"ref":"s`+strings.Repeat("x", i)+`","note":"`+strings.Repeat("n", 800)+`"}`)
	}
	one.behind(big...)
	one.ping()
	one.keys("w")
	one.dialog("Sources of object Ordering.Order")
	assert.True(t, eval[bool](one, `document.querySelector("dialog[open] [data-action=add-source]").disabled`), "64 is the cap")
	one.click(`dialog[open] [data-action=edit-source][data-index="63"]`)
	one.fill(map[string]string{"ref": "last one"})
	one.closed()
	got := one.sourcesOf(false)
	require.Len(t, got, 64)
	assert.Equal(t, "last one", got[63]["ref"])
	assert.Len(t, got[0]["note"], 800, "the others sent back exactly")
	// 4 KiB notes: over the page's command, refused inline.
	one.behind("source", "clear", "Ordering.Order", "--kind", "object")
	k := 0
	for _, n := range []int{15, 15, 15, 15, 4} {
		add := []string{"source", "add", "Ordering.Order", "--kind", "object"}
		for range n {
			k++
			add = append(add, "--source", `{"ref":"r`+strings.Repeat("y", k)+`","note":"`+strings.Repeat("n", 4096)+`"}`)
		}
		one.behind(add...)
	}
	one.ping()
	require.Len(t, one.sourcesOf(false), 64)
	one.keys("w")
	one.click(`dialog[open] [data-action=edit-source][data-index="0"]`)
	n0 := one.actions()
	one.fill(map[string]string{"ref": "too big to send"})
	assert.Contains(t, one.formError(), "over the page's 64 KiB command")
	assert.Equal(t, n0, one.actions(), "nothing sent")
	one.do(chromedp.KeyEvent(kb.Escape))
	one.closed()

	// A read-only tab shows the sources and refuses the edit at the gate.
	two := s.tab(t, one.ctx)
	poll[bool](two, `dfPage.project === "src-stale" && !dfPage.writable && dfPage.busy === 0`, wait)
	two.domain()
	two.openOrder()
	two.keys("[")
	assert.Equal(t, 64, eval[int](two, `document.querySelectorAll("#d-body .source-item").length`))
	two.keys("w")
	assert.False(t, two.dialogOpen(), "read-only: no editor")
	assert.Contains(t, two.toastText(), "Read-only")
}

// shardedDir writes the checkout example in the dir layout: its glossary
// and requirements each in a main shard, plus an empty glossary shard.
func shardedDir(t *testing.T) string {
	t.Helper()
	src := filepath.Join(repoRoot(), "examples", "checkout")
	dir := t.TempDir()
	require.NoError(t, filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		if rel == "model.yaml" || strings.HasPrefix(rel, "gen") {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		switch rel {
		case "domainforge.yaml":
			data = append(data, []byte("layout:\n  glossary: dir\n  requirements: dir\n")...)
		case "glossary.yaml":
			rel = "glossary/main.yaml"
		case "requirements.yaml":
			rel = "requirements/main.yaml"
		}
		out := filepath.Join(dir, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(out), 0o755))
		return os.WriteFile(out, data, 0o644)
	}))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "glossary", "empty.yaml"), []byte("terms: []\n"), 0o644))
	return dir
}

func zipFiles(t *testing.T, data []byte) map[string]string {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	require.NoError(t, err)
	out := map[string]string{}
	for _, f := range zr.File {
		rc, err := f.Open()
		require.NoError(t, err)
		b, err := io.ReadAll(rc)
		require.NoError(t, err)
		out[f.Name] = string(b)
	}
	return out
}

// A sharded project through the zip: imported, its forms carry the shard
// (existing ones suggested, a new one made, a bad name refused inline)
// and the external ID; the writes land in the shards, undo restores the
// bytes (a created shard file too), and the export zips every shard as
// OPFS holds it.
func TestBrowser_ShardsForms(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	e, err := bundle.Export(os.DirFS(shardedDir(t)), false)
	require.NoError(t, err)
	r := one.importFile(writeTemp(t, "sharded.zip", e.Data), "sharded")
	require.Equal(t, true, r["ok"], "%v", r)
	poll[bool](one, `dfPage.project === "sharded" && dfPage.writable && dfPage.busy === 0`, wait)
	one.domain()
	before := one.files()
	assert.Contains(t, before, "glossary/empty.yaml")

	// A term: the shard field suggests the shards; a bad name is refused
	// inline, nothing sent; a new name makes the file.
	one.keys("3", "n")
	one.dialog("New term")
	assert.Equal(t, []string{"empty", "main"}, eval[[]string](one, `[...document.querySelectorAll("dialog[open] datalist option")].map(o => o.value)`))
	n := one.actions()
	one.fill(map[string]string{"name": "Shelf", "shard": "Ch 13", "def": "Where products wait."})
	assert.Contains(t, one.formError(), "a shard's name is lower-case letters")
	assert.Equal(t, n, one.actions(), "nothing sent")
	one.fill(map[string]string{"shard": "con"})
	assert.Contains(t, one.formError(), "Windows device name")
	assert.Equal(t, n, one.actions(), "nothing sent")
	one.fill(map[string]string{"shard": "ch-13-72"})
	one.closed()
	assert.Equal(t, expectLine([]string{"term", "add", "Shelf", "--definition", "Where products wait.", "--shard", "ch-13-72"}), one.lastLine())
	f := one.files()
	assert.Contains(t, f["glossary/ch-13-72.yaml"], "name: Shelf")
	assert.Contains(t, eval[string](one, `document.getElementById("d-body").textContent`), "glossary/ch-13-72.yaml")
	// Moved to another shard through the edit form.
	one.keys("e")
	one.dialog("Edit term Shelf")
	assert.Equal(t, "ch-13-72", eval[string](one, `document.querySelector("dialog[open] [name=shard]").value`))
	one.fill(map[string]string{"shard": "empty"})
	one.closed()
	assert.Equal(t, expectLine([]string{"term", "edit", "Shelf", "--shard", "empty"}), one.lastLine())
	f = one.files()
	assert.Contains(t, f["glossary/empty.yaml"], "name: Shelf")
	assert.Equal(t, "terms: []\n", f["glossary/ch-13-72.yaml"], "a shard left empty stays")

	// A requirement: the external ID and the shard; shown in the list.
	one.keys("4", "n")
	one.dialog("New requirement")
	one.fill(map[string]string{"title": "Shelve products", "external_id": "JIRA-12", "shard": "ops"})
	one.closed()
	assert.Equal(t, expectLine([]string{"req", "add", "--title", "Shelve products", "--status", "draft", "--external-id", "JIRA-12", "--shard", "ops"}), one.lastLine())
	assert.Contains(t, one.files()["requirements/ops.yaml"], "external_id: JIRA-12")
	assert.Contains(t, eval[string](one, `document.querySelector("#l-reqs [aria-selected=true]").getAttribute("aria-label")`), "(JIRA-12)")
	// Another requirement's external ID is refused by core, inline.
	one.keys("e")
	one.dialog("Edit REQ-")
	id := strings.TrimPrefix(eval[string](one, `document.querySelector("dialog[open] .panel-head span").textContent`), "Edit ")
	one.fill(map[string]string{"external_id": ""})
	one.closed()
	assert.Equal(t, expectLine([]string{"req", "edit", id, "--external-id", ""}), one.lastLine())
	assert.NotContains(t, one.files()["requirements/ops.yaml"], "external_id")

	// Undone to the imported bytes (the created shard files go too).
	one.do(chromedp.Focus(chromedp.ID("l-contexts")))
	for range one.state().Undo {
		one.keys("u")
	}
	assert.Equal(t, before, one.files(), "back to the imported bytes")
	for range one.state().Redo {
		one.keys("U")
	}
	after := one.files()
	assert.Contains(t, after, "requirements/ops.yaml")

	// The export zips every shard as OPFS holds it.
	z := zipFiles(t, one.export(one.downloads(), false))
	for p, c := range after {
		if bundle.InLayout(p) {
			assert.Equal(t, c, z[p], p)
		}
	}
	assert.Contains(t, z, "glossary/ch-13-72.yaml")
}
