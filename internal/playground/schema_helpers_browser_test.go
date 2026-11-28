//go:build browser

package playground

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/SandwichLabs/domainforge/internal/embedding/embeddingtest"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
	"github.com/stretchr/testify/require"
)

// schRow is one row of the Properties table.
type schRow struct {
	Field  string   `json:"field"`
	Prop   string   `json:"prop"`
	Mapped bool     `json:"mapped"`
	Want   bool     `json:"want"`
	Score  *float64 `json:"score"`
}

// schState is dfPage.schema.state.
type schState struct {
	Status     string   `json:"status"`
	Version    string   `json:"version"`
	Query      string   `json:"query"`
	Mode       string   `json:"mode"`
	Key        string   `json:"key"`
	RanKey     *string  `json:"ranKey"`
	RanQuery   string   `json:"ranQuery"`
	Stale      bool     `json:"stale"`
	Settled    bool     `json:"settled"`
	Runs       int      `json:"runs"`
	Installs   []string `json:"installs"`
	Results    []string `json:"results"`
	Cur        int      `json:"cur"`
	Sel        string   `json:"sel"`
	Focus      string   `json:"focus"`
	Tab        string   `json:"tab"`
	Why        bool     `json:"why"`
	ForRef     string   `json:"forRef"`
	Toast      string   `json:"toast"`
	Err        string   `json:"err"`
	LastArgv   []string `json:"lastArgv"`
	LastStdout string   `json:"lastStdout"`
	Rows       []schRow `json:"rows"`
	Prow       int      `json:"prow"`
	SuggFresh  bool     `json:"suggFresh"`
	Undo       int      `json:"undo"`
	Redo       int      `json:"redo"`
	Ignored    int      `json:"ignored"`
	Gen        int      `json:"gen"`
}

func (b tab) sch() schState {
	b.t.Helper()
	var s schState
	require.NoError(b.t, json.Unmarshal([]byte(eval[string](b, `JSON.stringify(dfPage.schema.state)`)), &s))
	return s
}

// settled waits until Schema is idle: no debounce, search, read, write or
// reload in flight, and the results answer the current query and mode.
func (b tab) settled() {
	b.t.Helper()
	poll[bool](b, `dfPage.busy === 0 && dfPage.schema.state.settled && !dfPage.schema.state.writing && dfPage.schema.state.hold === 0 && !(dfPage.schema.state.ignored > 0)`, wait)
}

// skeys presses keys one by one, waiting for Schema to settle after each.
func (b tab) skeys(keys ...string) {
	b.t.Helper()
	for _, k := range keys {
		b.do(chromedp.KeyEvent(k))
		b.settled()
	}
}

// schemaWS switches to the Schema workspace with g s and waits for db
// status and any search.
func (b tab) schemaWS() {
	b.t.Helper()
	eval[bool](b, `(() => { document.activeElement && document.activeElement.blur(); return true })()`)
	b.press("g", "s")
	poll[bool](b, `dfPage.workspace === "schema" && ["ready", "missing", "failed"].includes(dfPage.schema.state.status)`, wait)
	b.settled()
}

// query replaces the query by typing it (real keys, fast), then waits for
// its results.
func (b tab) query(q string) {
	b.t.Helper()
	eval[bool](b, `(() => { const q = document.getElementById("q"); q.focus(); q.select(); return true })()`)
	if q == "" {
		b.do(chromedp.KeyEvent(kb.Delete))
	} else {
		b.do(chromedp.KeyEvent(q))
	}
	b.settled()
	require.Equal(b.t, q, b.sch().Query)
}

// mode clicks a search mode.
func (b tab) mode(m string) {
	b.t.Helper()
	b.rawClick(fmt.Sprintf(`#modes [data-mode=%q]`, m))
	b.settled()
}

// to puts the results' cursor on the term id by clicking its row.
func (b tab) to(id string) {
	b.t.Helper()
	b.rawClick(fmt.Sprintf(`#l-results [data-id=%q]`, id))
	b.settled()
	require.Equal(b.t, id, b.sch().Sel)
}

// resultIDs is a search envelope's results.
func resultIDs(t *testing.T, stdout string) []string {
	t.Helper()
	var env struct {
		Data struct {
			Results []struct {
				ID string `json:"id"`
			} `json:"results"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &env), stdout)
	ids := []string{}
	for _, r := range env.Data.Results {
		ids = append(ids, r.ID)
	}
	return ids
}

// fakeEmbeddings serves embeddingtest.Fake{Dims: 1024} as an OpenAI-compatible
// /embeddings endpoint: the vectors the fixture database was built with,
// so the server's parity check passes and hybrid and semantic search run.
func fakeEmbeddings(t *testing.T) string {
	t.Helper()
	f := embeddingtest.Fake{Dims: 1024}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/embeddings") {
			http.NotFound(w, r)
			return
		}
		var req struct {
			Input []string `json:"input"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		vecs, _ := f.Embed(r.Context(), req.Input)
		type item struct {
			Index     int       `json:"index"`
			Embedding []float32 `json:"embedding"`
		}
		out := struct {
			Data []item `json:"data"`
		}{}
		for i, v := range vecs {
			out.Data = append(out.Data, item{i, v})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/v1"
}

// newPurchase makes the checkout example plus an unmapped Purchase object
// whose fields name schema.org Order properties, and opens Schema for it
// with Domain's s.
func (b tab) newPurchase(name string) {
	b.t.Helper()
	b.checkout(name)
	for _, line := range []string{
		"object add Ordering.Purchase --kind aggregate --description 'A customer purchase with line items.'",
		"object field add Ordering.Purchase id uuid --identity",
		"object field add Ordering.Purchase orderNumber string",
		"object field add Ordering.Purchase customer 'ref Customer'",
		"object field add Ordering.Purchase orderDate datetime",
		"object field add Ordering.Purchase orderStatus string",
		"object field add Ordering.Purchase notes text",
	} {
		ok(b.t, b.run(line))
	}
	b.domain()
	b.click(`#l-contexts [data-name="Ordering"]`)
	b.click(`#l-objects [data-name="Purchase"]`)
	b.keys("s")
	poll[bool](b, `dfPage.workspace === "schema"`, wait)
	b.settled()
	require.Equal(b.t, "Ordering.Purchase", b.sch().ForRef)
}

// actionLines are the workspaces' writes since the first n, as the CLI
// prints them.
func (b tab) actionLines(n int) []string {
	return eval[[]string](b, fmt.Sprintf(`[...document.querySelectorAll("#output .entry.action:not(.failed) .cmdline")].slice(%d).map(e => e.textContent.slice(2))`, n))
}

// inputBurst sets the query through input events in one task (no time
// passes between them): the debounce runs one search.
func (b tab) inputBurst(q string) {
	b.t.Helper()
	raw, _ := json.Marshal(q)
	eval[bool](b, `(() => {
		const el = document.getElementById("q");
		el.focus();
		const q = `+string(raw)+`;
		for (let i = 1; i <= q.length; i++) { el.value = q.slice(0, i); el.dispatchEvent(new Event("input", {bubbles: true})); }
		return true;
	})()`)
}

// mappingView opens Schema for Ordering.Purchase on schema:Order, mapped,
// with the Properties tab focused.
func (b tab) mappingView(name string) {
	b.t.Helper()
	b.newPurchase(name)
	b.query("type: order")
	b.to("schema:Order")
	b.skeys(kb.Enter, "m")
	poll[bool](b, `dfPage.schema.state.suggFresh && dfPage.schema.state.tab === "Properties"`, wait)
}

// holdMatching holds the worker's run replies whose argv includes word
// (the rest go through) until release.
func (b tab) holdMatching(word string) {
	b.t.Helper()
	eval[bool](b, `(() => {
		const br = dfPage.bridge;
		window.__orig = br.worker.onmessage;
		window.__held = [];
		br.worker.onmessage = (e) => {
			const d = e.data;
			if (d && d.id !== undefined && Array.isArray(d.argv) && d.argv.includes(`+fmt.Sprintf("%q", word)+`)) window.__held.push(e);
			else window.__orig(e);
		};
		return true;
	})()`)
}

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
