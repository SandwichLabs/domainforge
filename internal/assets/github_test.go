//go:build !js

package assets

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/config"
	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/schemadb"
)

// The token every GitHub test uses; TestGitHubTokenNeverLeaks looks for it.
const testToken = "ghp_TESTTOKEN0123456789abcdef"

// ghAsset of the fake release.
type fakeAsset struct {
	ID    int64
	Name  string
	State string
	Body  []byte
}

// fakeGitHub is an httptest TLS API and a second TLS "storage" host: an
// asset is answered with a redirect to storage carrying a presigned query,
// as GitHub does. Every request is recorded with its Authorization.
type fakeGitHub struct {
	api, storage *httptest.Server
	mu           sync.Mutex
	assets       []fakeAsset
	release      func(w http.ResponseWriter) bool // a non-nil func that returns true answered the release call
	asset        func(w http.ResponseWriter, id int64) bool
	list         func(w http.ResponseWriter, page int) bool // a page of the release's assets
	// apiHook and storageHook answer a request first when they return true.
	apiHook, storageHook func(w http.ResponseWriter, r *http.Request) bool
	down                 bool // the API is closed once started
	started              bool
	calls                []string // "host-kind path auth=… accept=…"
}

// start starts both servers once: every hook and asset is set before, so
// the handlers' goroutines see them without a lock.
func (f *fakeGitHub) start() {
	if f.started {
		return
	}
	f.started = true
	f.storage.StartTLS()
	f.api.StartTLS()
	if f.down {
		f.api.Close()
	}
}

func (f *fakeGitHub) record(kind string, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	q := ""
	if r.URL.RawQuery != "" {
		q = "?" + r.URL.RawQuery
	}
	f.calls = append(f.calls, kind+" "+r.URL.Path+q+" auth="+r.Header.Get("Authorization")+" accept="+r.Header.Get("Accept"))
}

func (f *fakeGitHub) Calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func newFakeGitHub(t *testing.T) *fakeGitHub {
	t.Helper()
	f := &fakeGitHub{}
	f.storage = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if f.storageHook != nil && f.storageHook(w, r) {
			return
		}
		f.record("storage", r)
		if r.URL.Query().Get("sig") != "PRESIGNED" {
			http.Error(w, "unsigned", http.StatusForbidden)
			return
		}
		id, _ := strconv.ParseInt(strings.TrimPrefix(r.URL.Path, "/obj/"), 10, 64)
		for _, a := range f.assets {
			if a.ID == id {
				_, _ = w.Write(a.Body)
				return
			}
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(f.storage.Close)
	f.api = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if f.apiHook != nil && f.apiHook(w, r) {
			return
		}
		f.record("api", r)
		switch {
		case r.URL.Path == "/repos/Owner/repo/releases/tags/db-v1":
			if f.release != nil && f.release(w) {
				return
			}
			// The embedded assets list is ignored: a page of assets is read instead.
			_, _ = w.Write([]byte(`{"id":7,"tag_name":"db-v1","assets":[{"id":666,"name":"manifest.json","state":"uploaded"}]}`))
		case r.URL.Path == "/repos/Owner/repo/releases/7/assets":
			f.serveList(w, r)
		case strings.HasPrefix(r.URL.Path, "/repos/Owner/repo/releases/assets/"):
			id, err := strconv.ParseInt(strings.TrimPrefix(r.URL.Path, "/repos/Owner/repo/releases/assets/"), 10, 64)
			if err != nil {
				http.NotFound(w, r)
				return
			}
			if f.asset != nil && f.asset(w, id) {
				return
			}
			http.Redirect(w, r, f.storage.URL+"/obj/"+strconv.FormatInt(id, 10)+"?sig=PRESIGNED", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.api.Close)
	return f
}

// serveList answers a page of the release's assets, 100 a page.
func (f *fakeGitHub) serveList(w http.ResponseWriter, r *http.Request) {
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if r.URL.Query().Get("per_page") != "100" || page < 1 {
		http.Error(w, "bad paging", http.StatusBadRequest)
		return
	}
	if f.list != nil && f.list(w, page) {
		return
	}
	list := []ghAsset{}
	for i, a := range f.assets {
		if i/100 == page-1 {
			list = append(list, ghAsset{ID: a.ID, Name: a.Name, State: a.State})
		}
	}
	_ = json.NewEncoder(w).Encode(list)
}

// zstdDB builds a database for version and returns its zstd bytes and
// their SHA-256.
func zstdDB(t *testing.T, version string) ([]byte, string) {
	t.Helper()
	raw, err := os.ReadFile(buildDB(t, t.TempDir(), version))
	require.NoError(t, err)
	var buf bytes.Buffer
	zw, err := zstd.NewWriter(&buf)
	require.NoError(t, err)
	_, err = zw.Write(raw)
	require.NoError(t, err)
	require.NoError(t, zw.Close())
	sum := sha256.Sum256(buf.Bytes())
	return buf.Bytes(), hex.EncodeToString(sum[:])
}

func manifestJSON(t *testing.T, latest string, rels ...schemadb.Release) []byte {
	t.Helper()
	b, err := json.Marshal(schemadb.Manifest{Format: 1, Latest: latest, Databases: rels})
	require.NoError(t, err)
	return b
}

// publish fills the fake release with one database and its manifest.
func (f *fakeGitHub) publish(t *testing.T, version string) schemadb.Release {
	t.Helper()
	body, sum := zstdDB(t, version)
	rel := schemadb.Release{SchemaOrgVersion: version, Path: schemadb.ReleaseName(version, sum), SHA256: sum}
	f.assets = []fakeAsset{
		{ID: 11, Name: rel.Path, State: "uploaded", Body: body},
		{ID: 12, Name: schemadb.ManifestName, State: "uploaded", Body: manifestJSON(t, version, rel)},
	}
	return rel
}

type ghOpts struct {
	token    string
	log      io.Writer
	progress io.Writer
	lookups  *int
}

func ghManager(t *testing.T, f *fakeGitHub, o ghOpts, mutate func(*config.Config)) *Manager {
	t.Helper()
	base := t.TempDir()
	cfg := config.Config{}
	cfg.DB.Dir = filepath.Join(base, "db")
	cfg.DB.AutoPull = true
	cfg.DB.URL = "github://Owner/repo"
	cfg.Embed.Dir = filepath.Join(base, "models")
	cfg.Embed.Provider = "none"
	if mutate != nil {
		mutate(&cfg)
	}
	f.start()
	logw := o.log
	if logw == nil {
		logw = io.Discard
	}
	opts := Options{
		Version:         "test",
		GitHubAPI:       f.api.URL,
		GitHubTransport: f.api.Client().Transport, // trusts httptest's certificate, which both servers share
		GitHubToken: func(context.Context) string {
			if o.lookups != nil {
				*o.lookups++
			}
			return o.token
		},
	}
	if o.progress != nil {
		opts.Progress = func(format string, args ...any) { _, _ = fmt.Fprintf(o.progress, format+"\n", args...) }
	}
	return New(cfg, slog.New(slog.NewJSONHandler(logw, &slog.HandlerOptions{Level: slog.LevelDebug})), opts)
}

func hint(err error) string {
	if ps := contract.ProblemsOf(err); len(ps) > 0 {
		return ps[0].Hint
	}
	return ""
}

func TestGitHubPull(t *testing.T) {
	f := newFakeGitHub(t)
	f.publish(t, "30.1")
	m := ghManager(t, f, ghOpts{token: testToken}, nil)
	st, err := m.DBPull(context.Background(), core.DBPullQuery{})
	require.NoError(t, err)
	assert.Equal(t, "30.1", st.Active)
	assert.FileExists(t, filepath.Join(m.dbDir(), "schemaorg-30.1.db"))

	// One call for the release, then each asset by its numeric id with the
	// token, each answered from storage without it.
	assert.Equal(t, []string{
		"api /repos/Owner/repo/releases/tags/db-v1 auth=Bearer " + testToken + " accept=application/vnd.github+json",
		"api /repos/Owner/repo/releases/7/assets?per_page=100&page=1 auth=Bearer " + testToken + " accept=application/vnd.github+json",
		"api /repos/Owner/repo/releases/assets/12 auth=Bearer " + testToken + " accept=application/octet-stream",
		"storage /obj/12?sig=PRESIGNED auth= accept=application/octet-stream",
		"api /repos/Owner/repo/releases/assets/11 auth=Bearer " + testToken + " accept=application/octet-stream",
		"storage /obj/11?sig=PRESIGNED auth= accept=application/octet-stream",
	}, f.Calls())
}

// The asset URL has no suffix: whether to decompress is the manifest
// path's, so an uncompressed database under a plain name installs too.
func TestGitHubDecompressionByManifestPath(t *testing.T) {
	f := newFakeGitHub(t)
	raw, err := os.ReadFile(buildDB(t, t.TempDir(), "29.0"))
	require.NoError(t, err)
	sum := sha256.Sum256(raw)
	rel := schemadb.Release{SchemaOrgVersion: "29.0", Path: "schemaorg-29.0.db", SHA256: hex.EncodeToString(sum[:])}
	f.assets = []fakeAsset{
		{ID: 21, Name: rel.Path, State: "uploaded", Body: raw},
		{ID: 22, Name: "manifest.json", State: "uploaded", Body: manifestJSON(t, "29.0", rel)},
	}
	st, err := ghManager(t, f, ghOpts{}, nil).DBPull(context.Background(), core.DBPullQuery{})
	require.NoError(t, err)
	assert.Equal(t, "29.0", st.Active)

	// A .zst name decompresses: the zstd bytes under a plain name would not
	// open as a database.
	f2 := newFakeGitHub(t)
	z, zsum := zstdDB(t, "29.0")
	rel2 := schemadb.Release{SchemaOrgVersion: "29.0", Path: "schemaorg-29.0.db", SHA256: zsum}
	f2.assets = []fakeAsset{
		{ID: 21, Name: rel2.Path, State: "uploaded", Body: z},
		{ID: 22, Name: "manifest.json", State: "uploaded", Body: manifestJSON(t, "29.0", rel2)},
	}
	_, err = ghManager(t, f2, ghOpts{}, nil).DBPull(context.Background(), core.DBPullQuery{})
	assert.Equal(t, "db.invalid", code(err), "a plain name is not decompressed")
}

func TestGitHubVersionAndLazyPull(t *testing.T) {
	f := newFakeGitHub(t)
	f.publish(t, "30.1")
	m := ghManager(t, f, ghOpts{token: testToken}, nil)
	_, err := m.DBPull(context.Background(), core.DBPullQuery{Version: "1.0"})
	assert.Equal(t, "db.version_not_found", code(err))

	db := m.SchemaDB()
	t.Cleanup(func() { closeDB(t, db) })
	_, err = db.Show(context.Background(), "schema:Order")
	require.NoError(t, err, "db.auto_pull pulls through the github source")
	assert.FileExists(t, filepath.Join(m.dbDir(), "schemaorg-30.1.db"))
}

// The form is checked, then --offline, both before any API call or token
// lookup.
func TestGitHubFormAndOfflineBeforeAnyCall(t *testing.T) {
	for name, tc := range map[string]struct {
		mutate func(*config.Config)
		code   string
		exit   int
	}{
		"bad form": {func(c *config.Config) { c.DB.URL = "github://Owner/repo?x=1" }, "config.invalid", contract.ExitUsage},
		"bad case": {func(c *config.Config) { c.DB.URL = "GitHub://Owner/repo" }, "config.invalid", contract.ExitUsage},
		"offline":  {func(c *config.Config) { c.Offline = true }, "offline", contract.ExitUnavailable},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeGitHub(t)
			f.publish(t, "30.1")
			lookups := 0
			_, err := ghManager(t, f, ghOpts{token: testToken, lookups: &lookups}, tc.mutate).DBPull(context.Background(), core.DBPullQuery{})
			assert.Equal(t, tc.code, code(err))
			assert.Equal(t, tc.exit, contract.ExitCode(err))
			assert.Empty(t, f.Calls(), "no API call")
			assert.Zero(t, lookups, "no token lookup")
		})
	}
}

func TestGitHubReleaseResolution(t *testing.T) {
	cases := map[string]struct {
		edit func(t *testing.T, f *fakeGitHub, rel schemadb.Release)
		code string
	}{
		"a starter manifest does not count": {func(_ *testing.T, f *fakeGitHub, _ schemadb.Release) {
			f.assets[1].State = "starter"
		}, "db.bad_manifest"},
		"no manifest": {func(_ *testing.T, f *fakeGitHub, _ schemadb.Release) {
			f.assets = f.assets[:1]
		}, "db.bad_manifest"},
		"a starter database does not count": {func(_ *testing.T, f *fakeGitHub, _ schemadb.Release) {
			f.assets[0].State = "starter"
		}, "db.bad_manifest"},
		"every listed database must be uploaded, not only the one pulled": {func(t *testing.T, f *fakeGitHub, rel schemadb.Release) {
			other := schemadb.Release{SchemaOrgVersion: "29.0", Path: "schemaorg-29.0-aaaaaaaaaaaa.db.zst", SHA256: "aa"}
			f.assets[1].Body = manifestJSON(t, rel.SchemaOrgVersion, rel, other)
		}, "db.bad_manifest"},
		"a path with a slash": {func(t *testing.T, f *fakeGitHub, rel schemadb.Release) {
			rel.Path = "v1/" + rel.Path
			f.assets[1].Body = manifestJSON(t, rel.SchemaOrgVersion, rel)
		}, "db.bad_manifest"},
		"a path with ..": {func(t *testing.T, f *fakeGitHub, rel schemadb.Release) {
			rel.Path = ".." + rel.Path
			f.assets = append(f.assets, fakeAsset{ID: 13, Name: rel.Path, State: "uploaded"})
			f.assets[1].Body = manifestJSON(t, rel.SchemaOrgVersion, rel)
		}, "db.bad_manifest"},
		"an empty path": {func(t *testing.T, f *fakeGitHub, rel schemadb.Release) {
			rel.Path = ""
			f.assets[1].Body = manifestJSON(t, rel.SchemaOrgVersion, rel)
		}, "db.bad_manifest"},
		"a manifest that does not read": {func(_ *testing.T, f *fakeGitHub, _ schemadb.Release) {
			f.assets[1].Body = []byte("{not json")
		}, "db.bad_manifest"},
		"a release that does not read": {func(_ *testing.T, f *fakeGitHub, _ schemadb.Release) {
			f.release = func(w http.ResponseWriter) bool { _, _ = w.Write([]byte("[1,")); return true }
		}, "db.bad_manifest"},
		"a release over 4 MiB": {func(_ *testing.T, f *fakeGitHub, _ schemadb.Release) {
			f.release = func(w http.ResponseWriter) bool {
				_, _ = w.Write([]byte(`{"assets":[],"body":"`))
				_, _ = w.Write(bytes.Repeat([]byte("a"), maxReleaseJSON))
				_, _ = w.Write([]byte(`"}`))
				return true
			}
		}, "db.bad_manifest"},
		"a release without an id": {func(_ *testing.T, f *fakeGitHub, _ schemadb.Release) {
			f.release = func(w http.ResponseWriter) bool { _, _ = w.Write([]byte(`{"assets":[]}`)); return true }
		}, "db.bad_manifest"},
		"a page of assets over 4 MiB": {func(_ *testing.T, f *fakeGitHub, _ schemadb.Release) {
			f.list = func(w http.ResponseWriter, _ int) bool {
				_, _ = w.Write([]byte(`[{"name":"`))
				_, _ = w.Write(bytes.Repeat([]byte("a"), maxReleaseJSON))
				_, _ = w.Write([]byte(`"}]`))
				return true
			}
		}, "db.bad_manifest"},
		"a page over 100 assets": {func(_ *testing.T, f *fakeGitHub, _ schemadb.Release) {
			f.list = func(w http.ResponseWriter, _ int) bool {
				_, _ = w.Write([]byte("[" + strings.Repeat(`{"id":1,"name":"x","state":"uploaded"},`, 100) + `{"id":1,"name":"x","state":"uploaded"}]`))
				return true
			}
		}, "db.bad_manifest"},
		"over 1000 assets": {func(_ *testing.T, f *fakeGitHub, _ schemadb.Release) {
			for i := range maxReleaseAssets {
				f.assets = append(f.assets, fakeAsset{ID: int64(100 + i), Name: "x" + strconv.Itoa(i), State: "uploaded"})
			}
		}, "db.bad_manifest"},
		"a name over 255 bytes is never matched": {func(t *testing.T, f *fakeGitHub, rel schemadb.Release) {
			rel.Path = strings.Repeat("a", 256) + ".db.zst"
			f.assets[0].Name = rel.Path
			f.assets[1].Body = manifestJSON(t, rel.SchemaOrgVersion, rel)
		}, "db.bad_manifest"},
		"a checksum that does not match": {func(t *testing.T, f *fakeGitHub, rel schemadb.Release) {
			rel.SHA256 = "00" + rel.SHA256[2:]
			f.assets[1].Body = manifestJSON(t, rel.SchemaOrgVersion, rel)
		}, "download.checksum"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFakeGitHub(t)
			rel := f.publish(t, "30.1")
			tc.edit(t, f, rel)
			m := ghManager(t, f, ghOpts{token: testToken}, nil)
			_, err := m.DBPull(context.Background(), core.DBPullQuery{})
			require.Error(t, err)
			assert.Equal(t, tc.code, code(err))
			assert.Equal(t, contract.ExitUnavailable, contract.ExitCode(err))
			entries, _ := os.ReadDir(m.dbDir())
			for _, e := range entries {
				assert.NotContains(t, e.Name(), ".db", "nothing installed")
			}
		})
	}
	// Assets are downloaded by id: a URL in the release is never followed.
	f := newFakeGitHub(t)
	f.publish(t, "30.1")
	f.list = func(w http.ResponseWriter, _ int) bool {
		_, _ = fmt.Fprintf(w, `[{"id":11,"name":%q,"state":"uploaded","url":"https://evil.invalid/a","browser_download_url":"https://evil.invalid/b"},{"id":12,"name":"manifest.json","state":"uploaded","url":"https://evil.invalid/c"}]`, f.assets[0].Name)
		return true
	}
	_, err := ghManager(t, f, ghOpts{}, nil).DBPull(context.Background(), core.DBPullQuery{})
	require.NoError(t, err)
}

// The assets are read page by page (the release's embedded list is not
// trusted): 150 take two pages; exactly 1000 take ten full pages and an
// empty eleventh; 1001 are over the cap.
func TestGitHubAssetPages(t *testing.T) {
	for _, tc := range []struct {
		total, pages int
		code         string
	}{{2, 1, ""}, {150, 2, ""}, {1000, 11, ""}, {1001, 11, "db.bad_manifest"}} {
		t.Run(strconv.Itoa(tc.total), func(t *testing.T) {
			f := newFakeGitHub(t)
			f.publish(t, "30.1")
			// The manifest and the database last, so a page past the first
			// must be read to find them.
			pad := []fakeAsset{}
			for i := range tc.total - 2 {
				pad = append(pad, fakeAsset{ID: int64(1000 + i), Name: "pad" + strconv.Itoa(i), State: "uploaded"})
			}
			f.assets = append(pad, f.assets...)
			_, err := ghManager(t, f, ghOpts{}, nil).DBPull(context.Background(), core.DBPullQuery{})
			if tc.code == "" {
				require.NoError(t, err)
			} else {
				assert.Equal(t, tc.code, code(err))
			}
			n := 0
			for _, c := range f.Calls() {
				if strings.Contains(c, "/releases/7/assets?") {
					n++
					assert.Contains(t, c, "per_page=100&page="+strconv.Itoa(n))
				}
			}
			assert.Equal(t, tc.pages, n, "pages read")
		})
	}
}

// The failures, in their documented order, from the release call and from
// an asset call alike.
func TestGitHubFailures(t *testing.T) {
	reset := strconv.FormatInt(time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC).Unix(), 10)
	cases := []struct {
		name    string
		status  int
		headers map[string]string
		token   string
		code    string
		msg     string // in the message
		hint    string // the hint, exactly ("" means any)
	}{
		{"rate limit 403", 403, map[string]string{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset": reset}, testToken, "download.failed", "rate limit is reached; it resets at 2030-01-02T03:04:05Z", ""},
		{"rate limit 429 without a token", 429, map[string]string{"X-RateLimit-Remaining": "0"}, "", "download.failed", "rate limit is reached", ""},
		{"429 with Retry-After", 429, map[string]string{"Retry-After": "60"}, testToken, "download.failed", "retry after 60 s", ""},
		{"rate limit before 404 or 401 rules", 403, map[string]string{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset": "garbage<script>"}, "", "download.failed", "try again later", ""},
		{"401 with a token", 401, nil, testToken, "db.unauthorized", "HTTP 401", "the token is invalid or expired"},
		{"401 without a token", 401, nil, "", "db.unauthorized", "HTTP 401", "set GH_TOKEN, or sign in with gh auth login (a private repository needs a token that can read it)"},
		{"403 without a token", 403, nil, "", "db.unauthorized", "HTTP 403", "set GH_TOKEN, or sign in with gh auth login (a private repository needs a token that can read it)"},
		{"404 without a token", 404, nil, "", "db.unauthorized", "HTTP 404", "set GH_TOKEN, or sign in with gh auth login (a private repository needs a token that can read it)"},
		{"403 with a token", 403, map[string]string{"X-RateLimit-Remaining": "12"}, testToken, "db.unauthorized", "HTTP 403",
			"the token cannot read Owner/repo (fine-grained tokens need Contents: read; SAML SSO needs the token authorised), or the repository has no release db-v1"},
		{"404 with a token", 404, nil, testToken, "db.unauthorized", "HTTP 404",
			"the token cannot read Owner/repo (fine-grained tokens need Contents: read; SAML SSO needs the token authorised), or the repository has no release db-v1"},
		{"500", 500, nil, testToken, "download.failed", "HTTP 500", ""},
		{"429 without rate headers", 429, nil, testToken, "download.failed", "HTTP 429", ""},
	}
	answer := func(w http.ResponseWriter, status int, headers map[string]string) {
		for k, v := range headers {
			w.Header().Set(k, v)
		}
		w.WriteHeader(status)
	}
	for _, at := range []string{"release", "list", "asset"} {
		for _, tc := range cases {
			t.Run(at+"/"+tc.name, func(t *testing.T) {
				f := newFakeGitHub(t)
				f.publish(t, "30.1")
				switch at {
				case "release":
					f.release = func(w http.ResponseWriter) bool { answer(w, tc.status, tc.headers); return true }
				case "list":
					f.list = func(w http.ResponseWriter, _ int) bool { answer(w, tc.status, tc.headers); return true }
				default:
					f.asset = func(w http.ResponseWriter, id int64) bool {
						if id != 11 {
							return false
						}
						answer(w, tc.status, tc.headers)
						return true
					}
				}
				_, err := ghManager(t, f, ghOpts{token: tc.token}, nil).DBPull(context.Background(), core.DBPullQuery{})
				require.Error(t, err)
				assert.Equal(t, tc.code, code(err))
				assert.Equal(t, contract.ExitUnavailable, contract.ExitCode(err))
				msg := contract.ProblemsOf(err)[0].Message
				assert.Contains(t, msg, tc.msg)
				assert.Contains(t, msg, "github://Owner/repo (release db-v1)", "names the source and the tag")
				assert.NotContains(t, msg, "garbage", "a header value is not repeated")
				if tc.hint != "" {
					assert.Equal(t, tc.hint, hint(err))
				}
			})
		}
	}
	// A storage host's error is its status, not an unauthorized one.
	f := newFakeGitHub(t)
	f.publish(t, "30.1")
	f.asset = func(w http.ResponseWriter, id int64) bool {
		w.Header().Set("Location", f.storage.URL+"/obj/11?sig=WRONG")
		w.WriteHeader(http.StatusFound)
		return true
	}
	_, err := ghManager(t, f, ghOpts{token: testToken}, nil).DBPull(context.Background(), core.DBPullQuery{})
	assert.Equal(t, "download.failed", code(err))
	assert.Contains(t, contract.ProblemsOf(err)[0].Message, "HTTP 403")
	assert.NotContains(t, contract.ProblemsOf(err)[0].Message, "WRONG", "the presigned query is not repeated")
}

func TestResetsAt(t *testing.T) {
	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	h := http.Header{}
	h.Set("Retry-After", "Wed, 02 Jan 2030 00:00:00 GMT")
	assert.Equal(t, "retry after 2030-01-02T00:00:00Z", resetsAt(h, now))
	h.Set("Retry-After", "99999999999")
	assert.Equal(t, "try again later", resetsAt(h, now), "out of range is not repeated")
	h = http.Header{}
	h.Set("X-RateLimit-Reset", strconv.FormatInt(now.Add(90*time.Second).Unix(), 10))
	assert.Equal(t, "it resets at 2030-01-01T00:01:30Z (in 1m30s)", resetsAt(h, now))
	h.Set("X-RateLimit-Reset", "-5")
	assert.Equal(t, "try again later", resetsAt(h, now))
}

// The redirect policy: Authorization is dropped on the first hop off the
// API's origin (scheme, host and port: both test servers are 127.0.0.1)
// and never added back, http is refused, and 5 hops is the most.
func TestGitHubRedirects(t *testing.T) {
	t.Run("never added back", func(t *testing.T) {
		f := newFakeGitHub(t)
		f.publish(t, "30.1")
		// asset 11: API -> storage /bounce -> API /back/11 -> storage /obj/11.
		f.asset = func(w http.ResponseWriter, id int64) bool {
			if id != 11 {
				return false
			}
			http.Redirect(w, &http.Request{}, f.storage.URL+"/bounce?sig=PRESIGNED", http.StatusFound)
			return true
		}
		f.storageHook = func(w http.ResponseWriter, r *http.Request) bool {
			if r.URL.Path != "/bounce" {
				return false
			}
			f.record("storage", r)
			http.Redirect(w, r, f.api.URL+"/back/11", http.StatusFound)
			return true
		}
		f.apiHook = func(w http.ResponseWriter, r *http.Request) bool {
			if r.URL.Path != "/back/11" {
				return false
			}
			f.record("api", r)
			http.Redirect(w, r, f.storage.URL+"/obj/11?sig=PRESIGNED", http.StatusFound)
			return true
		}
		_, err := ghManager(t, f, ghOpts{token: testToken}, nil).DBPull(context.Background(), core.DBPullQuery{})
		require.NoError(t, err)
		calls := f.Calls()
		require.Len(t, calls, 8)
		assert.Equal(t, "api /repos/Owner/repo/releases/assets/11 auth=Bearer "+testToken+" accept=application/octet-stream", calls[4])
		for _, c := range calls[5:] {
			assert.Contains(t, c, "auth= ", "no token after the first hop off the API: %s", c)
		}
		assert.Contains(t, calls[6], "api /back/11", "the chain came back to the API's origin")
	})
	t.Run("http refused", func(t *testing.T) {
		f := newFakeGitHub(t)
		f.publish(t, "30.1")
		plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			t.Error("the http redirect was followed")
		}))
		t.Cleanup(plain.Close)
		f.asset = func(w http.ResponseWriter, id int64) bool {
			w.Header().Set("Location", plain.URL+"/obj?sig=PRESIGNED")
			w.WriteHeader(http.StatusFound)
			return true
		}
		_, err := ghManager(t, f, ghOpts{token: testToken}, nil).DBPull(context.Background(), core.DBPullQuery{})
		assert.Equal(t, "download.failed", code(err))
		msg := contract.ProblemsOf(err)[0].Message
		assert.Contains(t, msg, "not https")
		assert.NotContains(t, msg, "PRESIGNED", "a presigned query is dropped from errors")
	})
	for _, hops := range []int{5, 6} {
		t.Run("hops "+strconv.Itoa(hops), func(t *testing.T) {
			f := newFakeGitHub(t)
			f.publish(t, "30.1")
			f.storageHook = func(w http.ResponseWriter, r *http.Request) bool {
				n, err := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/hop/"))
				if err != nil {
					return false
				}
				next := "/hop/" + strconv.Itoa(n+1)
				if n+1 == hops {
					next = "/obj/" + r.URL.Query().Get("id")
				}
				http.Redirect(w, r, f.storage.URL+next+"?sig=PRESIGNED&id="+r.URL.Query().Get("id"), http.StatusFound)
				return true
			}
			f.asset = func(w http.ResponseWriter, id int64) bool {
				// hop 1 is this redirect; storage adds the rest.
				target := f.storage.URL + "/hop/1?id=" + strconv.FormatInt(id, 10)
				if hops == 1 {
					target = f.storage.URL + "/obj/" + strconv.FormatInt(id, 10) + "?sig=PRESIGNED"
				}
				http.Redirect(w, &http.Request{}, target, http.StatusFound)
				return true
			}
			_, err := ghManager(t, f, ghOpts{token: testToken}, nil).DBPull(context.Background(), core.DBPullQuery{})
			if hops <= maxRedirects {
				require.NoError(t, err)
				return
			}
			assert.Equal(t, "download.failed", code(err))
			assert.Contains(t, contract.ProblemsOf(err)[0].Message, "past 5 hops")
		})
	}
}

// The token is never logged (at debug level), printed as progress or put in
// an error, on the success path or any failure path.
func TestGitHubTokenNeverLeaks(t *testing.T) {
	var logs, progress bytes.Buffer
	var errs []string
	run := func(edit func(f *fakeGitHub)) {
		f := newFakeGitHub(t)
		f.publish(t, "30.1")
		if edit != nil {
			edit(f)
		}
		_, err := ghManager(t, f, ghOpts{token: testToken, log: &logs, progress: &progress}, nil).DBPull(context.Background(), core.DBPullQuery{})
		if err != nil {
			errs = append(errs, err.Error())
			for _, p := range contract.ProblemsOf(err) {
				errs = append(errs, p.Message, p.Hint)
			}
		}
	}
	run(nil)
	for _, st := range []int{401, 403, 404, 429, 500} {
		run(func(f *fakeGitHub) {
			f.release = func(w http.ResponseWriter) bool { w.WriteHeader(st); return true }
		})
		run(func(f *fakeGitHub) {
			f.asset = func(w http.ResponseWriter, _ int64) bool { w.WriteHeader(st); return true }
		})
	}
	run(func(f *fakeGitHub) { f.assets[1].Body = []byte("nope") })
	run(func(f *fakeGitHub) { f.assets[0].State = "starter" })
	run(func(f *fakeGitHub) { f.down = true })
	require.NotEmpty(t, errs)
	assert.Contains(t, logs.String(), "read the database release", "the debug log was written")
	for _, s := range append(errs, logs.String(), progress.String()) {
		assert.NotContains(t, s, testToken)
		assert.NotContains(t, s, "TESTTOKEN")
	}
}

func TestGitHubTokenLookup(t *testing.T) {
	env := map[string]string{}
	getenv := func(k string) string { return env[k] }
	ghRuns := 0
	gh := func(context.Context) string { ghRuns++; return "from-gh" }
	look := envOrGHToken(getenv, gh)
	ctx := context.Background()

	assert.Equal(t, "from-gh", look(ctx), "neither variable: gh")
	assert.Equal(t, 1, ghRuns)
	env["GITHUB_TOKEN"] = " second\n"
	assert.Equal(t, "second", look(ctx))
	env["GH_TOKEN"] = "first"
	assert.Equal(t, "first", look(ctx), "GH_TOKEN wins")
	env["GH_TOKEN"] = "bad\x1btoken"
	assert.Equal(t, "second", look(ctx), "a control character is no token")
	assert.Equal(t, 1, ghRuns, "gh runs only when neither variable gave a token")

	assert.Equal(t, "", cleanToken("a b"))
	assert.Equal(t, "", cleanToken("a\x00"))
	assert.Equal(t, "tok", cleanToken("\t tok \r\n"))
}

// ghAuthToken against stub scripts standing in for gh (never the real one).
func TestGHAuthToken(t *testing.T) {
	dir := t.TempDir()
	stub := func(name, body string) string {
		p := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o755))
		return p
	}
	args := filepath.Join(dir, "args")
	ctx := context.Background()
	cases := map[string]struct {
		bin  string
		want string
	}{
		"prints a token":         {stub("ok", `echo "$@" >`+args+`; echo "  tok123  "; echo noise >&2`), "tok123"},
		"fails":                  {stub("fails", `echo tok; exit 1`), ""},
		"empty":                  {stub("empty", `exit 0`), ""},
		"control characters":     {stub("ctl", `printf 'to\033k\n'`), ""},
		"too slow":               {stub("slow", `sleep 5; echo tok`), ""},
		"huge output":            {stub("huge", `head -c 10000 /dev/zero | tr '\0' a`), ""},
		"not installed":          {filepath.Join(dir, "missing"), ""},
		"two lines is not a tok": {stub("lines", `echo a; echo b`), ""},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			start := time.Now()
			assert.Equal(t, tc.want, ghAuthToken(ctx, tc.bin, 300*time.Millisecond))
			assert.Less(t, time.Since(start), 4*time.Second, "the timeout holds")
		})
	}
	got, err := os.ReadFile(args)
	require.NoError(t, err)
	assert.Equal(t, "auth token --hostname github.com\n", string(got))
}

func TestNoSourceHint(t *testing.T) {
	_, err := manager(t, nil).DBPull(context.Background(), core.DBPullQuery{})
	assert.Equal(t, "db.no_source", code(err))
	assert.Equal(t, "domainforge config set db.url github://SandwichLabs/domainforge, then domainforge db pull (or domainforge db pull --from FILE)", hint(err))
}
