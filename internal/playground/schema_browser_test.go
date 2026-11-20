//go:build browser

package playground

// The Schema workspace's exit test (W3, task web:smoke): searches in each
// mode against the checkout-30.1 fixture database, compared with the native
// CLI's; debounce and latest-wins; the for: flow from Domain's s through
// the mapping suggestions, replayed natively; one undo history with
// Domain; and the no-database, read-only and hostile cases. Real CDP keys
// and clicks; every wait is a bounded poll.

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/cliform"
)

// Searches in each mode show what the native CLI prints for the same
// arguments on the same database, row for row; a prefix that contradicts
// the mode is core's conflict, inline.
func TestBrowser_SchemaSearchModes(t *testing.T) {
	t.Parallel()
	s := newSession(t, "DOMAINFORGE_EMBED_URL="+fakeEmbeddings(t))
	out, code := native(t, s.bin, s.env, s.tmp, "embed", "status", "--json")
	require.Equal(t, 0, code, out)
	require.Contains(t, out, `"check": "ok"`, "the fake embeddings server passes the parity check")
	one := s.tab(t, nil)
	one.schemaWS()
	st := one.sch()
	require.Equal(t, "ready", st.Status)
	require.Equal(t, "30.1", st.Version)
	assert.Contains(t, eval[string](one, `document.getElementById("schema-info").textContent`), "schema.org 30.1")

	for _, mode := range []string{"hybrid", "keyword", "semantic"} {
		one.mode(mode)
		for _, q := range []string{"customer order", "type: order", "prop: delivery address", "sub:Intangible order"} {
			one.query(q)
			st := one.sch()
			require.NotNil(t, st.RanKey)
			require.Equal(t, q+"\x00"+mode, *st.RanKey, "the results answer the query and mode")
			require.Empty(t, st.Err, "%s %s", mode, q)
			require.Equal(t, "--json", st.LastArgv[0])
			if mode == "hybrid" {
				assert.NotContains(t, st.LastArgv, "--mode", "hybrid sends no mode: a prefix decides")
			} else {
				assert.Contains(t, strings.Join(st.LastArgv, " "), "--mode "+mode)
			}
			want, code := native(t, s.bin, s.env, s.tmp, st.LastArgv...)
			require.Equal(t, 0, code, want)
			assert.Equal(t, want, st.LastStdout, "%s %q", mode, q)
			ids := resultIDs(t, want)
			assert.NotEmpty(t, ids, "%s %q finds something", mode, q)
			assert.Equal(t, ids, st.Results)
			assert.Equal(t, ids, eval[[]string](one, `[...document.querySelectorAll("#l-results [role=option]")].map(e => e.dataset.id)`))
			if mode != "keyword" {
				assert.Contains(t, want, `"mode": "`+mode+`"`, "%s runs as asked", mode)
			}
		}
	}

	// A prefix that contradicts the mode: core's error, as the CLI says it.
	one.mode("semantic")
	one.query("k: order")
	st = one.sch()
	assert.Contains(t, st.Err, "the query asks for mode keyword")
	assert.Empty(t, st.Results)
	assert.Contains(t, eval[string](one, `document.getElementById("sch-msg").textContent`), "the query asks for mode keyword")
	want, code := native(t, s.bin, s.env, s.tmp, "--json", "schema", "search", "k: order", "--limit", "20", "--why", "--mode", "semantic")
	assert.Equal(t, 2, code)
	assert.Equal(t, want, st.LastStdout)
	// Hybrid with the prefix: the prefix decides.
	one.mode("hybrid")
	st = one.sch()
	assert.Empty(t, st.Err)
	assert.Contains(t, st.LastStdout, `"mode": "keyword"`)
}

// The for: flow: Domain's s opens Schema for the object; a search, m maps
// it to the type, a accepts the suggestions over the floor, space and m
// change the checked rows; the native CLI doing the same ops from the same
// files writes the same bytes. Undo from Domain and redo from Schema walk
// the one history.
func TestBrowser_SchemaMapping(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.newPurchase("mapping")
	st := one.sch()
	assert.Equal(t, "type: purchase", st.Query, "pre-filled from the name, types only")
	assert.Equal(t, "Find a schema.org type for Ordering.Purchase", eval[string](one, `document.getElementById("q-label").textContent`))
	before := one.files()
	n0 := eval[int](one, `document.querySelectorAll("#output .entry.action:not(.failed)").length`)

	one.skeys("/")
	assert.Equal(t, "q", eval[string](one, `document.activeElement.id`))
	one.do(chromedp.KeyEvent("type: order"))
	one.settled()
	one.do(chromedp.KeyEvent(kb.Enter)) // back to the results
	one.settled()
	assert.Equal(t, "l-results", eval[string](one, `document.activeElement.id`))
	one.to("schema:Order")
	one.skeys(kb.Enter)
	st = one.sch()
	require.Equal(t, "main", st.Focus)
	assert.Equal(t, "schema:Order", eval[string](one, `document.getElementById("sc-title").textContent`))
	poll[bool](one, `document.getElementById("sc-crumb").textContent === "Thing › Intangible › Order"`, wait)

	// m: the object to the type (the Properties tab opens on its fields).
	one.skeys("m")
	st = one.sch()
	assert.Contains(t, st.Toast, "Mapped Ordering.Purchase to schema:Order")
	assert.Equal(t, "Properties", st.Tab)
	assert.Equal(t, "domainforge schema map Ordering.Purchase schema:Order", one.lastLine())
	poll[bool](one, `dfPage.schema.state.suggFresh`, wait)
	assert.Equal(t, "0 of 6 fields mapped", eval[string](one, `document.getElementById("sc-count").textContent`))

	// a: every unmapped, non-identity field whose best candidate scores
	// 0.60 or more (id is the identity, notes has no candidate).
	one.skeys("a")
	poll[bool](one, `dfPage.schema.state.suggFresh`, wait)
	st = one.sch()
	mapped := map[string]string{}
	for _, r := range st.Rows {
		if r.Field != "" && r.Mapped {
			mapped[r.Field] = r.Prop
		}
	}
	assert.Equal(t, map[string]string{"orderNumber": "schema:orderNumber", "customer": "schema:customer", "orderDate": "schema:orderDate", "orderStatus": "schema:orderStatus"}, mapped)
	assert.Contains(t, st.Toast, "Accept all on Ordering.Purchase: 4 writes")
	assert.Equal(t, "4 of 6 fields mapped", eval[string](one, `document.getElementById("sc-count").textContent`))
	assert.Contains(t, eval[string](one, `document.getElementById("sc-body").textContent`), "Unmapped fields stay custom, which is fine.")

	// space checks id (row 1) and unchecks customer (row 3); m applies both.
	one.skeys("<", " ", "j", "j", " ")
	st = one.sch()
	require.Equal(t, "id", st.Rows[0].Field)
	assert.True(t, st.Rows[0].Want)
	require.Equal(t, "customer", st.Rows[2].Field)
	assert.False(t, st.Rows[2].Want)
	assert.True(t, st.Rows[2].Mapped, "nothing written before m")
	one.skeys("m")
	poll[bool](one, `dfPage.schema.state.suggFresh`, wait)
	st = one.sch()
	assert.True(t, st.Rows[0].Mapped)
	assert.Equal(t, "schema:identifier", st.Rows[0].Prop)
	assert.False(t, st.Rows[2].Mapped)
	assert.Equal(t, "domainforge schema unmap Ordering.Purchase.customer", one.lastLine())
	after := one.files()

	// The native CLI, from the same files, with the same lines.
	lines := one.actionLines(n0)
	require.Equal(t, []string{
		"domainforge schema map Ordering.Purchase schema:Order",
		"domainforge schema map Ordering.Purchase.orderNumber schema:orderNumber",
		"domainforge schema map Ordering.Purchase.customer schema:customer",
		"domainforge schema map Ordering.Purchase.orderDate schema:orderDate",
		"domainforge schema map Ordering.Purchase.orderStatus schema:orderStatus",
		"domainforge schema map Ordering.Purchase.id schema:identifier",
		"domainforge schema unmap Ordering.Purchase.customer",
	}, lines)
	dir := filepath.Join(s.tmp, "native-mapping")
	writeFiles(t, dir, before)
	for _, l := range lines {
		args, err := cliform.Split(l)
		require.NoError(t, err)
		out, code := native(t, s.bin, s.env, dir, args...)
		require.Equal(t, 0, code, "%s: %s", l, out)
	}
	assert.Equal(t, localFiles(t, dir), after, "the same bytes as the native CLI")

	// One history: undo the unmap from Domain, redo it from Schema.
	require.Equal(t, 7, st.Undo)
	one.press("g", "d")
	one.idle()
	require.Equal(t, "domain", eval[string](one, `dfPage.workspace`))
	one.keys("u")
	assert.Contains(t, one.lastLine(), "(undo: restore 1 file:")
	assert.Equal(t, 6, one.state().Undo)
	one.press("g", "s")
	one.settled()
	poll[bool](one, `dfPage.schema.state.suggFresh`, wait)
	st = one.sch()
	assert.True(t, st.Rows[2].Mapped, "Schema shows the undone unmap")
	one.skeys("U")
	assert.Equal(t, after, one.files())
	st = one.sch()
	assert.Equal(t, 7, st.Undo)
	assert.Contains(t, st.Toast, "Redid")
	// And the mirror: undo from Schema, redo from Domain.
	one.skeys("u")
	poll[bool](one, `dfPage.schema.state.suggFresh`, wait)
	assert.True(t, one.sch().Rows[2].Mapped, "the unmap is undone")
	assert.Equal(t, 6, one.sch().Undo)
	one.press("g", "d")
	one.idle()
	one.keys("U")
	assert.Equal(t, after, one.files())
	assert.Equal(t, 7, one.state().Undo)
}

// c creates an object from the type through Domain's form (one object add
// with --schema) and esc comes back; Used by lists the objects mapped to
// the type and opens one in Domain.
func TestBrowser_SchemaCreateAndUsedBy(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("create")
	one.schemaWS()
	one.query("type: order")
	one.to("schema:Order")
	one.skeys("2", "[") // the main pane, the last tab
	require.Equal(t, "Used by", one.sch().Tab)
	assert.Equal(t, []string{"Ordering.Order"}, eval[[]string](one, `[...document.querySelectorAll("#sc-body [data-ref]")].map(e => e.dataset.ref)`))
	one.click(`#sc-body [data-ref="Ordering.Order"]`)
	assert.Equal(t, "domain", eval[string](one, `dfPage.workspace`))
	assert.Equal(t, "Ordering.Order", one.state().Ref)
	one.keys(kb.Escape)
	assert.Equal(t, "schema", eval[string](one, `dfPage.workspace`))

	one.skeys("c")
	one.dialog("New object from schema:Order")
	assert.Equal(t, "Order", eval[string](one, `document.querySelector("dialog[open] [name=name]").value`))
	assert.Equal(t, "schema:Order", eval[string](one, `document.querySelector("dialog[open] [name=schema]").value`))
	one.fill(map[string]string{"name": "Archive"})
	one.closed()
	assert.Equal(t, "domainforge object add Ordering.Archive --kind aggregate --schema schema:Order", one.lastLine())
	assert.Equal(t, "Ordering.Archive", one.state().Ref)
	assert.Contains(t, eval[string](one, `document.getElementById("d-chips").textContent`), "schema:Order")
	one.keys(kb.Escape)
	assert.Equal(t, "schema", eval[string](one, `dfPage.workspace`))
	one.settled()
	assert.ElementsMatch(t, []string{"Ordering.Order", "Ordering.Archive"}, eval[[]string](one, `[...document.querySelectorAll("#sc-body [data-ref]")].map(e => e.dataset.ref)`))
}

// The debounce makes one search of a burst of edits; a newer query cancels
// the older run and only its results are ever shown; keys and clicks that
// act on a result are ignored, with a notice, while the results are not
// the current query's.
func TestBrowser_SchemaLatestWins(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.newPurchase("latest")
	st := one.sch()
	runs, installs := st.Runs, len(st.Installs)

	one.inputBurst("customer order")
	one.settled()
	st = one.sch()
	assert.Equal(t, runs+1, st.Runs, "one search for the burst")
	assert.Equal(t, []string{"customer order\x00hybrid"}, st.Installs[installs:])
	want, _ := native(t, s.bin, s.env, s.tmp, st.LastArgv...)
	assert.Equal(t, want, st.LastStdout)

	// Real keys while the worker's replies are held: the first query's
	// search starts, a newer query replaces it.
	runs, installs = st.Runs, len(st.Installs)
	writes := one.actions()
	prev := st.Results
	one.hold()
	eval[bool](one, `(() => { const q = document.getElementById("q"); q.focus(); q.select(); return true })()`)
	one.do(chromedp.KeyEvent("type: order"))
	poll[bool](one, `dfPage.schema.state.searching && !dfPage.schema.state.debouncing`, wait)
	one.do(chromedp.KeyEvent(" status"))
	poll[bool](one, `dfPage.schema.state.searching && !dfPage.schema.state.debouncing && dfPage.schema.state.runs === `+fmt.Sprint(runs+2), wait)
	one.press(kb.Escape)
	require.Equal(t, "l-results", eval[string](one, `document.activeElement.id`))
	for _, k := range []string{"m", "a", "c", "w", kb.Enter, " ", "l", kb.ArrowRight} {
		one.press(k)
		assert.Contains(t, one.sch().Toast, "results are updating", "%q while stale", k)
	}
	one.rawClick(`#l-results [data-index="0"]`)
	assert.Contains(t, one.sch().Toast, "results are updating")
	st = one.sch()
	assert.Equal(t, prev, st.Results, "the shown rows are still the previous query's")
	assert.True(t, st.Stale)
	assert.False(t, one.dialogOpen())
	one.release()
	one.settled()
	st = one.sch()
	assert.Equal(t, []string{"type: order status\x00hybrid"}, st.Installs[installs:], "only the latest query's results were shown")
	assert.Equal(t, "type: order status", st.RanQuery)
	assert.Equal(t, writes, one.actions(), "nothing was written")
	assert.Equal(t, "search", st.Focus, "enter did not open the stale result")
	assert.True(t, st.Why, "w did nothing")
	want, _ = native(t, s.bin, s.env, s.tmp, st.LastArgv...)
	assert.Equal(t, resultIDs(t, want), st.Results)
}
