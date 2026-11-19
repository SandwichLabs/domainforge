//go:build !js

package schemaapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/embed"
	"github.com/SandwichLabs/domainforge/internal/schemadb"
	"github.com/SandwichLabs/domainforge/internal/schemaorg"
)

var fixtureDir string

func TestMain(m *testing.M) {
	code := m.Run()
	if fixtureDir != "" {
		_ = os.RemoveAll(fixtureDir)
	}
	os.Exit(code)
}

// buildFixture builds the checkout subset of schema.org 30.1 once per test
// binary, with the fake embedder at 1024 dimensions (CLAUDE.md).
var buildFixture = sync.OnceValues(func() (string, error) {
	f, err := os.Open(filepath.Join("..", "schemaorg", "testdata", "checkout-30.1.jsonld"))
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	v, err := schemaorg.Parse(f)
	if err != nil {
		return "", err
	}
	if fixtureDir, err = os.MkdirTemp("", "domainforge-schemaapi-*"); err != nil {
		return "", err
	}
	path := filepath.Join(fixtureDir, "checkout.db")
	return path, schemadb.Build(context.Background(), path, v, embed.Fake{Dims: 1024}, schemadb.BuildInfo{
		SchemaOrgVersion: "30.1", BuiltAt: time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC),
	})
})

func fixtureDB(t *testing.T, semantic bool) *schemadb.DB {
	t.Helper()
	path, err := buildFixture()
	require.NoError(t, err)
	opts := schemadb.Options{}
	if semantic {
		emb := embed.Fake{Dims: 1024}
		opts.Embedder = func(context.Context, embed.Model) (embed.Embedder, error) { return emb, nil }
	}
	db, err := schemadb.Open(path, opts)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

type fakeAssets struct{ core.Assets }

func (fakeAssets) DBStatus(context.Context) (core.DBInfo, error) {
	return core.DBInfo{Dir: "/home/secret/db", Active: "30.1", Installed: []core.DBInstall{{
		SchemaOrgVersion: "30.1", Path: "/home/secret/db/schemaorg-30.1.db", Bytes: 42, Dims: 1024, BuiltAt: "2026-11-16T00:00:00Z",
	}}}, nil
}

// serve starts the API over db and returns a client for it.
func serve(t *testing.T, db core.SchemaDB) (*Client, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(http.StripPrefix("/api/schema", Handler(core.Deps{Schema: db, Assets: fakeAssets{}})))
	t.Cleanup(srv.Close)
	return &Client{Base: srv.URL + "/api/schema"}, srv
}

func envJSON[In, Out any](t *testing.T, op core.Op[In, Out], d core.Deps, in In) (string, int) {
	t.Helper()
	env, err := op.Envelope(context.Background(), d, in)
	b, merr := json.MarshalIndent(env, "", "  ")
	require.NoError(t, merr)
	return string(b), contract.ExitCode(err)
}

// The browser's seam gives every schema op the same envelope and exit as
// the local database: the API carries the seam, core builds the envelope on
// both sides.
func TestParity_SchemaOpsOverTheAPI(t *testing.T) {
	for _, semantic := range []bool{false, true} {
		db := fixtureDB(t, semantic)
		client, _ := serve(t, db)
		native, browser := core.Deps{Schema: db}, core.Deps{Schema: client}
		searches := []core.SchemaSearchIn{
			{Query: "order"},
			{Query: "customer order", Limit: 3},
			{Query: "price", Mode: core.ModeKeyword, Scope: core.ScopeProperty},
			{Query: "k: type: offer"},
			{Query: "type:k:order"}, // the text is k:order: never parsed twice
			{Query: "sub:Intangible order"},
			{Query: "p: delivery", Pending: true},
			{Query: "order", Why: true},
			{Query: "order", Mode: core.ModeSemantic},
			{Query: "zzzz nothing matches"},
			{Query: ""},                         // usage
			{Query: "order", Limit: 101},        // usage
			{Query: "order", Mode: "fuzzy"},     // usage
			{Query: "sub:NoSuchType order"},     // not found, from the database
			{Query: "order", Sub: "schema:x y"}, // a bad CURIE
		}
		oks := 0
		for _, in := range searches {
			want, wexit := envJSON(t, core.SchemaSearch(), native, in)
			if wexit == 0 && strings.Contains(want, `"id": "schema:`) {
				oks++
			}
			got, gexit := envJSON(t, core.SchemaSearch(), browser, in)
			assert.Equal(t, want, got, "search %+v semantic=%v", in, semantic)
			assert.Equal(t, wexit, gexit, "search %+v", in)
		}
		assert.GreaterOrEqual(t, oks, 8, "most searches find something: the table is not vacuous")
		for _, id := range []string{"schema:Order", "Order", "https://schema.org/Offer", "schema:price", "schema:NoSuch", "not a term!"} {
			want, wexit := envJSON(t, core.SchemaShow(), native, core.SchemaShowIn{ID: id})
			got, gexit := envJSON(t, core.SchemaShow(), browser, core.SchemaShowIn{ID: id})
			assert.Equal(t, want, got, "show %s", id)
			assert.Equal(t, wexit, gexit, "show %s", id)
			for _, depth := range []int{0, 2, 5, 6} {
				in := core.SchemaTreeIn{ID: id, Depth: depth}
				want, wexit := envJSON(t, core.SchemaTree(), native, in)
				got, gexit := envJSON(t, core.SchemaTree(), browser, in)
				assert.Equal(t, want, got, "tree %+v", in)
				assert.Equal(t, wexit, gexit, "tree %+v", in)
			}
		}
		ctx := context.Background()
		ids := []string{"schema:Order", "schema:price", "schema:NoSuch", "schema:orderedItem", "schema:OrderStatus"}
		wantSet, err := db.Lookup(ctx, ids)
		require.NoError(t, err)
		gotSet, err := client.Lookup(ctx, ids)
		require.NoError(t, err)
		assert.Equal(t, wantSet, gotSet)
		for _, q := range []core.PropertyQuery{
			{Type: "schema:Order", Texts: []string{"placed at: when the order was placed", "total"}},
			{Type: "schema:Offer", Texts: nil},
			{Type: "schema:NoSuch", Texts: []string{"x"}},
		} {
			want, werr := db.MatchProperties(ctx, q)
			got, gerr := client.MatchProperties(ctx, q)
			assert.Equal(t, contract.ExitCode(werr), contract.ExitCode(gerr), "match %+v", q)
			assert.Equal(t, contract.ProblemsOf(werr), contract.ProblemsOf(gerr))
			if want.Problems == nil {
				want.Problems = []contract.Problem{}
			}
			if werr == nil {
				assert.Equal(t, want, got, "match %+v", q)
			}
		}
	}
}

// db status in the browser is the API's, without the server's paths.
func TestStatus_RedactsServerPaths(t *testing.T) {
	client, srv := serve(t, fixtureDB(t, false))
	st, err := client.DBStatus(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "30.1", st.Active)
	assert.Empty(t, st.Dir)
	require.Len(t, st.Installed, 1)
	assert.Empty(t, st.Installed[0].Path)
	env, _ := envJSON(t, core.DBStatus(), core.Deps{Schema: client}, core.EmptyIn{})
	assert.Contains(t, env, `"active": "30.1"`)
	resp, err := http.Get(srv.URL + "/api/schema/status")
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(resp.Body)
	assert.NotContains(t, buf.String(), "secret")
}

func get(t *testing.T, u string) (*http.Response, map[string]any) {
	t.Helper()
	resp, err := http.Get(u)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	var env map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&env)
	return resp, env
}

func code(env map[string]any) string {
	ps, _ := env["problems"].([]any)
	if len(ps) == 0 {
		return ""
	}
	p, _ := ps[0].(map[string]any)
	c, _ := p["code"].(string)
	return c
}

func post(t *testing.T, u, ctype, body string) (*http.Response, map[string]any) {
	t.Helper()
	resp, err := http.Post(u, ctype, strings.NewReader(body))
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	var env map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&env)
	return resp, env
}

func TestHandler_CapsAndContentTypes(t *testing.T) {
	_, srv := serve(t, fixtureDB(t, false))
	base := srv.URL + "/api/schema"
	resp, env := get(t, base+"/search?q=order&limit=2&mode=keyword")
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "application/json", resp.Header.Get("Content-Type"))
	assert.Equal(t, "nosniff", resp.Header.Get("X-Content-Type-Options"))
	assert.Equal(t, "0", resp.Header.Get(ExitHeader))
	assert.Empty(t, resp.Header.Get("Access-Control-Allow-Origin"), "same origin only")
	data, _ := env["data"].(map[string]any)
	assert.Len(t, data["results"], 2)

	cases := []struct {
		name   string
		resp   func() (*http.Response, map[string]any)
		status int
		code   string
	}{
		{"long query", func() (*http.Response, map[string]any) {
			return get(t, base+"/search?q="+strings.Repeat("a", MaxQuery+1))
		}, http.StatusRequestEntityTooLarge, "api.too_large"},
		{"limit over core's cap", func() (*http.Response, map[string]any) { return get(t, base+"/search?q=order&limit=1000") }, http.StatusBadRequest, "schema.search.bad_limit"},
		{"limit not a number", func() (*http.Response, map[string]any) { return get(t, base+"/search?q=order&limit=x") }, http.StatusBadRequest, "api.bad_request"},
		{"limit zero: the seam always sends one", func() (*http.Response, map[string]any) { return get(t, base+"/search?q=order") }, http.StatusBadRequest, "schema.search.bad_limit"},
		{"empty query", func() (*http.Response, map[string]any) { return get(t, base+"/search?q=&limit=3&mode=keyword") }, http.StatusBadRequest, "schema.search.empty_query"},
		{"sub not a CURIE", func() (*http.Response, map[string]any) {
			return get(t, base+"/search?q=order&limit=3&mode=keyword&sub=Intangible")
		}, http.StatusBadRequest, "schema.search.bad_sub"},
		{"depth over core's cap", func() (*http.Response, map[string]any) { return get(t, base+"/tree?id=schema:Thing&depth=9") }, http.StatusBadRequest, "schema.tree.bad_depth"},
		{"unknown term", func() (*http.Response, map[string]any) { return get(t, base+"/show?id=schema:Nope") }, http.StatusNotFound, ""},
		{"long id", func() (*http.Response, map[string]any) {
			return get(t, base+"/show?id="+strings.Repeat("a", MaxQuery+1))
		}, http.StatusRequestEntityTooLarge, "api.too_large"},
		{"lookup not JSON", func() (*http.Response, map[string]any) { return post(t, base+"/lookup", "text/plain", `{"ids":[]}`) }, http.StatusBadRequest, "api.bad_request"},
		{"lookup bad JSON", func() (*http.Response, map[string]any) { return post(t, base+"/lookup", "application/json", `{"ids":`) }, http.StatusBadRequest, "api.bad_request"},
		{"lookup body too large", func() (*http.Response, map[string]any) {
			return post(t, base+"/lookup", "application/json", `{"ids":["`+strings.Repeat("a", MaxBody)+`"]}`)
		}, http.StatusRequestEntityTooLarge, "api.too_large"},
		{"lookup too many ids", func() (*http.Response, map[string]any) {
			ids, _ := json.Marshal(map[string]any{"ids": make([]string, MaxIDs+1)})
			return post(t, base+"/lookup", "application/json", string(ids))
		}, http.StatusRequestEntityTooLarge, "api.too_large"},
		{"lookup long id", func() (*http.Response, map[string]any) {
			return post(t, base+"/lookup", "application/json", `{"ids":["`+strings.Repeat("a", MaxQuery+1)+`"]}`)
		}, http.StatusRequestEntityTooLarge, "api.too_large"},
		{"match too many texts", func() (*http.Response, map[string]any) {
			b, _ := json.Marshal(MatchRequest{Type: "schema:Order", Texts: make([]string, MaxTexts+1)})
			return post(t, base+"/match", "application/json", string(b))
		}, http.StatusRequestEntityTooLarge, "api.too_large"},
		{"match long text", func() (*http.Response, map[string]any) {
			b, _ := json.Marshal(MatchRequest{Type: "schema:Order", Texts: []string{strings.Repeat("a", MaxText+1)}})
			return post(t, base+"/match", "application/json", string(b))
		}, http.StatusRequestEntityTooLarge, "api.too_large"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			resp, env := c.resp()
			assert.Equal(t, c.status, resp.StatusCode)
			assert.Equal(t, false, env["ok"])
			assert.Nil(t, env["data"])
			if c.code != "" {
				assert.Equal(t, c.code, code(env))
			}
		})
	}
	resp, _ = get(t, base+"/lookup")
	assert.Equal(t, http.StatusMethodNotAllowed, resp.StatusCode, "lookup is POST only")
}

// gateDB holds every search until released: a slow embeddings server.
type gateDB struct {
	core.SchemaDB
	in   chan struct{}
	gate chan struct{}
}

func (g gateDB) Search(ctx context.Context, q core.SearchQuery) (core.SearchResult, error) {
	g.in <- struct{}{}
	<-g.gate
	return g.SchemaDB.Search(ctx, q)
}

func TestHandler_BoundsRequestsInFlight(t *testing.T) {
	g := gateDB{SchemaDB: fixtureDB(t, false), in: make(chan struct{}, MaxConcurrent), gate: make(chan struct{})}
	_, srv := serve(t, g)
	var wg sync.WaitGroup
	for range MaxConcurrent {
		wg.Go(func() {
			resp, err := http.Get(srv.URL + "/api/schema/search?q=order&limit=1&mode=keyword")
			if err == nil {
				_ = resp.Body.Close()
			}
		})
	}
	for range MaxConcurrent {
		<-g.in
	}
	resp, env := get(t, srv.URL+"/api/schema/search?q=order&limit=1&mode=keyword")
	assert.Equal(t, http.StatusServiceUnavailable, resp.StatusCode)
	assert.Equal(t, "api.busy", code(env))
	close(g.gate)
	wg.Wait()
}

// A broken transport is the database being unavailable (exit 4), never a
// bug, whatever comes back.
func TestClient_TransportFailuresAreUnavailable(t *testing.T) {
	ctx := context.Background()
	responses := map[string]http.HandlerFunc{
		"not JSON":    func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("<html>")) },
		"no envelope": func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"x":1}`)) },
		"no exit code": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"ok":false,"problems":[{"code":"x"}]}`))
		},
		"bad data": func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"ok":true,"data":[1]}`)) },
		"oversized": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"ok":true,"data":"` + strings.Repeat("a", MaxResponse) + `"}`))
		},
	}
	for name, h := range responses {
		srv := httptest.NewServer(h)
		_, err := (&Client{Base: srv.URL}).Show(ctx, "schema:Order")
		srv.Close()
		assert.Equal(t, contract.ExitUnavailable, contract.ExitCode(err), name)
		assert.Equal(t, "db.unavailable", contract.ProblemsOf(err)[0].Code, name)
	}
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close() // nothing listens
	c := &Client{Base: srv.URL}
	_, err := c.Search(ctx, core.SearchQuery{Text: "order", Limit: 1, Mode: core.ModeKeyword})
	assert.Equal(t, contract.ExitUnavailable, contract.ExitCode(err))
	_, err = c.Lookup(ctx, []string{"schema:Order"})
	assert.Equal(t, contract.ExitUnavailable, contract.ExitCode(err))
	env, exit := envJSON(t, core.SchemaSearch(), core.Deps{Schema: c}, core.SchemaSearchIn{Query: "order"})
	assert.Equal(t, contract.ExitUnavailable, exit)
	assert.Contains(t, env, `"db.unavailable"`)
}

// A server that never answers costs one call its deadline, then the call
// is db.unavailable (exit 4) with a hint: the browser's queue moves on.
func TestClient_StalledServerIsUnavailable(t *testing.T) {
	assert.Equal(t, RequestTimeout+5*time.Second, CallTimeout, "the server's bound plus slack")
	var hits atomic.Int32
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(release) // before Close, which waits for the handlers
	c := &Client{Base: srv.URL, Timeout: 200 * time.Millisecond}
	ctx := context.Background()
	_, err := c.Show(ctx, "schema:Order")
	require.Error(t, err)
	assert.Equal(t, contract.ExitUnavailable, contract.ExitCode(err))
	p := contract.ProblemsOf(err)[0]
	assert.Equal(t, "db.unavailable", p.Code)
	assert.Contains(t, p.Message, "did not answer within 200ms")
	assert.NotEmpty(t, p.Hint)
	assert.Equal(t, int32(1), hits.Load(), "one request, no retry")
	_, err = c.Lookup(ctx, []string{"schema:Order"})
	assert.Equal(t, "db.unavailable", contract.ProblemsOf(err)[0].Code)
	assert.Equal(t, int32(2), hits.Load())

	// The caller's own cancellation is reported as such, not as the API.
	cctx, cancel := context.WithCancel(ctx)
	go func() {
		for hits.Load() < 3 {
			runtime.Gosched()
		}
		cancel()
	}()
	_, err = (&Client{Base: srv.URL, Timeout: time.Hour}).Show(cctx, "schema:Order")
	assert.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, contract.ExitUnavailable, contract.ExitCode(err), "a cancelled run is not a bug")
	assert.Equal(t, contract.CodeCancelled, contract.ProblemsOf(err)[0].Code)
}

func TestHandler_RefusesCrossSiteRequests(t *testing.T) {
	_, srv := serve(t, fixtureDB(t, false))
	host := strings.TrimPrefix(srv.URL, "http://")
	u := srv.URL + "/api/schema/search?q=order&limit=1&mode=keyword"
	for _, c := range []struct {
		name    string
		headers map[string]string
		ok      bool
	}{
		{"no browser headers", nil, true},
		{"same origin", map[string]string{"Sec-Fetch-Site": "same-origin", "Origin": "http://" + host}, true},
		{"typed in the address bar", map[string]string{"Sec-Fetch-Site": "none"}, true},
		{"cross site", map[string]string{"Sec-Fetch-Site": "cross-site"}, false},
		{"same site, other origin", map[string]string{"Sec-Fetch-Site": "same-site"}, false},
		{"other origin", map[string]string{"Origin": "http://evil.example"}, false},
		{"origin null", map[string]string{"Origin": "null"}, false},
		{"other port", map[string]string{"Origin": "http://127.0.0.1:1"}, false},
		{"https of this host: a TLS-terminating proxy", map[string]string{"Origin": "https://" + host}, true},
		{"this host with a path", map[string]string{"Origin": "http://" + host + "/x"}, false},
		{"this host as a subdomain", map[string]string{"Origin": "http://" + host + ".evil.example"}, false},
		{"no scheme", map[string]string{"Origin": host}, false},
	} {
		req, err := http.NewRequest(http.MethodGet, u, nil)
		require.NoError(t, err)
		for k, v := range c.headers {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		var env map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&env)
		_ = resp.Body.Close()
		if c.ok {
			assert.Equal(t, http.StatusOK, resp.StatusCode, c.name)
			continue
		}
		assert.Equal(t, http.StatusForbidden, resp.StatusCode, c.name)
		assert.Equal(t, "api.forbidden", code(env), c.name)
		assert.Equal(t, "2", resp.Header.Get(ExitHeader), c.name)
	}
	// POSTs too.
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/schema/lookup", strings.NewReader(`{"ids":[]}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://evil.example")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)
}

func TestHandler_JSONWithCharset(t *testing.T) {
	_, srv := serve(t, fixtureDB(t, false))
	for ct, want := range map[string]int{
		"application/json":                 http.StatusOK,
		"application/json; charset=utf-8":  http.StatusOK,
		"Application/JSON; charset=UTF-8":  http.StatusOK,
		"application/jsonx":                http.StatusBadRequest,
		"application/json; charset=\"utf8": http.StatusBadRequest,
		"":                                 http.StatusBadRequest,
	} {
		resp, _ := post(t, srv.URL+"/api/schema/lookup", ct, `{"ids":["schema:Order"]}`)
		assert.Equal(t, want, resp.StatusCode, ct)
	}
}

// failDB fails every lookup with an untyped error: a bug on the server.
type failDB struct{ core.SchemaDB }

func (failDB) Lookup(context.Context, []string) (core.TermSet, error) {
	return core.TermSet{}, errors.New("boom: /home/secret/db")
}

// An untyped error on the server is the API failing (exit 4, a generic
// message) on the wire, never exit 70 or the error's text.
func TestHandler_UntypedErrorsAreUnavailable(t *testing.T) {
	client, srv := serve(t, failDB{fixtureDB(t, false)})
	resp, env := post(t, srv.URL+"/api/schema/lookup", "application/json", `{"ids":["schema:Order"]}`)
	assert.Equal(t, http.StatusServiceUnavailable, resp.StatusCode)
	assert.Equal(t, "4", resp.Header.Get(ExitHeader))
	assert.Equal(t, "db.unavailable", code(env))
	b, _ := json.Marshal(env)
	assert.NotContains(t, string(b), "secret")
	_, err := client.Lookup(context.Background(), []string{"schema:Order"})
	assert.Equal(t, contract.ExitUnavailable, contract.ExitCode(err))

	// The client never relays a 70, whatever a server says.
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set(ExitHeader, "70")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"ok":false,"data":null,"problems":[{"code":"internal","severity":"error","message":"x"}]}`))
	}))
	defer bad.Close()
	_, err = (&Client{Base: bad.URL}).Show(context.Background(), "schema:Order")
	assert.Equal(t, contract.ExitUnavailable, contract.ExitCode(err))
	assert.Equal(t, "db.unavailable", contract.ProblemsOf(err)[0].Code)
}

// Lookup through the API gives what the local database gives for any
// list: over-long ids are not found (never a 413), and a list over the
// server's caps is split and merged.
func TestClient_LookupParityOverTheCaps(t *testing.T) {
	db := fixtureDB(t, false)
	var lookups atomic.Int32
	h := http.StripPrefix("/api/schema", Handler(core.Deps{Schema: db}))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, PathLookup) {
			lookups.Add(1)
		}
		h.ServeHTTP(w, r)
	}))
	defer srv.Close()
	client := &Client{Base: srv.URL + "/api/schema"}
	ctx := context.Background()
	long := "schema:" + strings.Repeat("x", MaxQuery)
	ids := []string{"schema:Order", long, "schema:price"}
	for i := range MaxIDs + 5 {
		ids = append(ids, "schema:Missing"+strconv.Itoa(i))
	}
	ids = append(ids, "schema:OrderStatus")
	for _, c := range []struct {
		name     string
		ids      []string
		requests int32
	}{
		{"over MaxIDs and an over-long id", ids, 2},
		{"only over-long ids", []string{long}, 1},
		{"none", nil, 1},
		{"over the body size", func() []string {
			var big []string
			for i := range 3000 {
				big = append(big, "schema:"+strings.Repeat("y", 180)+strconv.Itoa(i))
			}
			return append(big, "schema:Order")
		}(), 2},
		{"escaped ids over the body size", func() []string {
			var big []string
			for i := range 1000 {
				big = append(big, "schema:"+strings.Repeat("<", 180)+strconv.Itoa(i))
			}
			return append(big, "schema:Order")
		}(), 3},
	} {
		lookups.Store(0)
		want, err := db.Lookup(ctx, c.ids)
		require.NoError(t, err, c.name)
		got, err := client.Lookup(ctx, c.ids)
		require.NoError(t, err, c.name)
		assert.Equal(t, c.requests, lookups.Load(), c.name)
		assert.Equal(t, want.Version, got.Version, c.name)
		assert.Equal(t, len(want.Found), len(got.Found), c.name)
		for id, f := range want.Found {
			assert.Equal(t, f, got.Found[id], "%s: %s", c.name, id)
		}
		assert.Equal(t, want.Kinds, got.Kinds, c.name)
	}
}

// A chunked lookup has one deadline for all its requests: chunks that each
// fit the deadline still fail when together they do not.
func TestClient_ChunkedLookupHasOneDeadline(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		select {
		case <-time.After(150 * time.Millisecond):
		case <-r.Context().Done():
			return
		}
		w.Header().Set(ExitHeader, "0")
		_, _ = w.Write([]byte(`{"ok":true,"data":{"schemaorg_version":"30.1","found":{}},"problems":[],"next":[]}`))
	}))
	defer srv.Close()
	ids := make([]string, 5*MaxIDs)
	for i := range ids {
		ids[i] = "schema:x" + strconv.Itoa(i)
	}
	_, err := (&Client{Base: srv.URL, Timeout: 400 * time.Millisecond}).Lookup(context.Background(), ids)
	require.Error(t, err)
	assert.Equal(t, "db.unavailable", contract.ProblemsOf(err)[0].Code)
	assert.Less(t, hits.Load(), int32(5), "it stopped before the last chunk")
	// The same chunks one at a time each fit.
	_, err = (&Client{Base: srv.URL, Timeout: 400 * time.Millisecond}).Lookup(context.Background(), ids[:MaxIDs])
	assert.NoError(t, err)
}
