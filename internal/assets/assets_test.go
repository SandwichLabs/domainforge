//go:build !js

package assets

import (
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
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/config"
	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/embedding/embeddingtest"
	"github.com/SandwichLabs/domainforge/internal/schemadb"
	"github.com/SandwichLabs/domainforge/internal/schemaorg"
)

func buildDB(t *testing.T, dir, version string) string {
	t.Helper()
	f, err := os.Open("../schemaorg/testdata/mini.jsonld")
	require.NoError(t, err)
	defer func() { _ = f.Close() }()
	v, err := schemaorg.Parse(f)
	require.NoError(t, err)
	path := filepath.Join(dir, "schemaorg-"+version+".db")
	require.NoError(t, schemadb.Build(context.Background(), path, v, embeddingtest.Fake{}, schemadb.BuildInfo{
		SchemaOrgVersion: version, BuiltAt: time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC),
		ModelURL: "file:///nonexistent/model.gguf", ModelBytes: 1,
	}))
	return path
}

// bucket publishes a zstd-compressed database and manifest under dir/v1,
// the layout tools/dbbuild uploads, and returns its file:// base URL.
func bucket(t *testing.T, version string, corrupt bool) string {
	t.Helper()
	dir := t.TempDir()
	db := buildDB(t, t.TempDir(), version)
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "v1"), 0o755))
	name := schemadb.FileName(version) + ".zst"
	out, err := os.Create(filepath.Join(dir, "v1", name))
	require.NoError(t, err)
	h := sha256.New()
	zw, err := zstd.NewWriter(io.MultiWriter(out, h))
	require.NoError(t, err)
	in, err := os.Open(db)
	require.NoError(t, err)
	_, err = io.Copy(zw, in)
	require.NoError(t, err)
	require.NoError(t, zw.Close())
	require.NoError(t, out.Close())
	_ = in.Close()
	sum := hex.EncodeToString(h.Sum(nil))
	if corrupt {
		sum = "00" + sum[2:]
	}
	man, err := json.Marshal(schemadb.Manifest{Format: 1, Latest: version, Databases: []schemadb.Release{
		{SchemaOrgVersion: version, Path: name, SHA256: sum},
	}})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "v1", schemadb.ManifestName), man, 0o644))
	return "file://" + dir
}

func manager(t *testing.T, mutate func(*config.Config)) *Manager {
	t.Helper()
	base := t.TempDir()
	cfg := config.Config{}
	cfg.DB.Dir = filepath.Join(base, "db")
	cfg.DB.AutoPull = true
	cfg.Embed.Dir = filepath.Join(base, "models")
	cfg.Embed.Provider = "openai"
	if mutate != nil {
		mutate(&cfg)
	}
	return New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), Options{Version: "test",
		GitHubToken: func(context.Context) string { t.Error("the GitHub token lookup ran"); return "" }})
}

func code(err error) string {
	if ps := contract.ProblemsOf(err); len(ps) > 0 {
		return ps[0].Code
	}
	return ""
}

func TestPullFromFileAndStatus(t *testing.T) {
	m := manager(t, nil)
	ctx := context.Background()
	st, err := m.DBStatus(ctx)
	require.NoError(t, err)
	assert.Empty(t, st.Active)
	assert.Empty(t, st.Installed)

	_, err = m.DBPull(ctx, core.DBPullQuery{From: buildDB(t, t.TempDir(), "9.0")})
	require.NoError(t, err)
	st, err = m.DBPull(ctx, core.DBPullQuery{From: buildDB(t, t.TempDir(), "30.1")})
	require.NoError(t, err)
	assert.Equal(t, "30.1", st.Active, "newest version is active")
	require.Len(t, st.Installed, 2)
	assert.Equal(t, "9.0", st.Installed[1].SchemaOrgVersion)
	assert.Equal(t, "fake", st.Installed[0].ModelID)
	assert.FileExists(t, filepath.Join(m.dbDir(), "schemaorg-30.1.db"))
}

func TestPullFromManifest(t *testing.T) {
	url := bucket(t, "30.1", false)
	m := manager(t, func(c *config.Config) { c.DB.URL = url })
	st, err := m.DBPull(context.Background(), core.DBPullQuery{})
	require.NoError(t, err)
	assert.Equal(t, "30.1", st.Active)

	_, err = m.DBPull(context.Background(), core.DBPullQuery{Version: "1.0"})
	assert.Equal(t, "db.version_not_found", code(err))
}

func TestPullRejectsBadChecksumAndLeavesNothing(t *testing.T) {
	url := bucket(t, "30.1", true)
	m := manager(t, func(c *config.Config) { c.DB.URL = url })
	_, err := m.DBPull(context.Background(), core.DBPullQuery{})
	require.Error(t, err)
	assert.Equal(t, contract.ExitUnavailable, contract.ExitCode(err))
	assert.Equal(t, "download.checksum", code(err))
	entries, err := os.ReadDir(m.dbDir())
	require.NoError(t, err)
	assert.Empty(t, entries, "partial downloads are removed")
}

func TestPullErrors(t *testing.T) {
	cases := map[string]struct {
		cfg  func(*config.Config)
		q    core.DBPullQuery
		code string
		exit int
	}{
		"no source":   {nil, core.DBPullQuery{}, "db.no_source", contract.ExitUnavailable},
		"bad github":  {func(c *config.Config) { c.DB.URL = "github://owner/repo/extra" }, core.DBPullQuery{}, "config.invalid", contract.ExitUsage},
		"offline":     {func(c *config.Config) { c.Offline = true }, core.DBPullQuery{From: "https://example.invalid/x.db"}, "offline", contract.ExitUnavailable},
		"missing":     {nil, core.DBPullQuery{From: "/nonexistent/x.db"}, "file.not_found", contract.ExitNotFound},
		"not a db":    {nil, core.DBPullQuery{From: "../schemaorg/testdata/mini.jsonld"}, "db.invalid", contract.ExitInvalid},
		"wrong pin":   {nil, core.DBPullQuery{From: "FIXTURE", Version: "1.0"}, "db.invalid", contract.ExitInvalid},
		"offline man": {func(c *config.Config) { c.Offline, c.DB.URL = true, "https://example.invalid" }, core.DBPullQuery{}, "offline", contract.ExitUnavailable},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if tc.q.From == "FIXTURE" {
				tc.q.From = buildDB(t, t.TempDir(), "30.1")
			}
			_, err := manager(t, tc.cfg).DBPull(context.Background(), tc.q)
			require.Error(t, err)
			assert.Equal(t, tc.code, code(err))
			assert.Equal(t, tc.exit, contract.ExitCode(err))
		})
	}
}

func TestLazyDBAutoPullsFromManifest(t *testing.T) {
	url := bucket(t, "30.1", false)
	m := manager(t, func(c *config.Config) { c.DB.URL = url; c.Embed.Provider = "none" })
	db := m.SchemaDB()
	t.Cleanup(func() { closeDB(t, db) })
	res, err := db.Search(context.Background(), core.SearchQuery{Text: "order", Limit: 3, Mode: core.ModeHybrid})
	require.NoError(t, err)
	assert.Equal(t, core.ModeKeyword, res.Mode, "embed.provider none means keyword only")
	assert.NotEmpty(t, res.Hits)
	assert.FileExists(t, filepath.Join(m.dbDir(), "schemaorg-30.1.db"))
}

func TestLazyDBWithoutDatabase(t *testing.T) {
	for name, mutate := range map[string]func(*config.Config){
		"no url":        nil,
		"auto pull off": func(c *config.Config) { c.DB.URL = "file:///nowhere"; c.DB.AutoPull = false },
		"offline":       func(c *config.Config) { c.DB.URL = "https://example.invalid"; c.Offline = true },
	} {
		t.Run(name, func(t *testing.T) {
			_, err := manager(t, mutate).SchemaDB().Show(context.Background(), "schema:Order")
			assert.Equal(t, "db.unavailable", code(err))
			assert.Equal(t, contract.ExitUnavailable, contract.ExitCode(err))
		})
	}
}

func TestSemanticFallsBackWithoutServer(t *testing.T) {
	m := manager(t, func(c *config.Config) { c.Offline = true })
	_, err := m.DBPull(context.Background(), core.DBPullQuery{From: buildDB(t, t.TempDir(), "30.1")})
	require.NoError(t, err)

	st, err := m.ModelStatus(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "fake", st.ID)
	assert.False(t, st.Installed)
	assert.Equal(t, filepath.Join(m.cfg.Embed.Dir, "model.gguf"), st.Path)
	assert.Equal(t, "off: embed.url is not set", st.Check)

	db := m.SchemaDB()
	t.Cleanup(func() { closeDB(t, db) })
	res, err := db.Search(context.Background(), core.SearchQuery{Text: "order", Limit: 3, Mode: core.ModeHybrid})
	require.NoError(t, err)
	assert.Equal(t, core.ModeKeyword, res.Mode)
	require.Len(t, res.Problems, 1)
	assert.Contains(t, res.Problems[0].Message, "embed.url")

	_, err = m.ModelPull(context.Background())
	assert.Equal(t, contract.ExitNotFound, contract.ExitCode(err), "the fixture's model URL points nowhere")
}

// fakeServer serves embeddingtest.Fake's vectors over the OpenAI embeddings API, so
// they match a database built with embeddingtest.Fake. skew reverses each vector,
// to simulate a server running another model.
func fakeServer(t *testing.T, skew bool) string {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Input []string `json:"input"`
		}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		vecs, err := embeddingtest.Fake{}.Embed(r.Context(), req.Input)
		require.NoError(t, err)
		data := []map[string]any{}
		for i, v := range vecs {
			if skew {
				slices.Reverse(v)
			}
			data = append(data, map[string]any{"index": i, "embedding": v})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	t.Cleanup(s.Close)
	return s.URL + "/v1"
}

func TestSemanticThroughServer(t *testing.T) {
	m := manager(t, func(c *config.Config) { c.Embed.URL = fakeServer(t, false) })
	_, err := m.DBPull(context.Background(), core.DBPullQuery{From: buildDB(t, t.TempDir(), "30.1")})
	require.NoError(t, err)

	st, err := m.ModelStatus(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "ok", st.Check)
	assert.InDelta(t, 1.0, st.Similarity, 1e-4)

	db := m.SchemaDB()
	t.Cleanup(func() { closeDB(t, db) })
	res, err := db.Search(context.Background(), core.SearchQuery{Text: "order", Limit: 3, Mode: core.ModeSemantic})
	require.NoError(t, err)
	assert.Equal(t, core.ModeSemantic, res.Mode)
	assert.NotEmpty(t, res.Hits)
}

func TestServerWithOtherModelIsRejected(t *testing.T) {
	m := manager(t, func(c *config.Config) { c.Embed.URL = fakeServer(t, true) })
	_, err := m.DBPull(context.Background(), core.DBPullQuery{From: buildDB(t, t.TempDir(), "30.1")})
	require.NoError(t, err)

	st, err := m.ModelStatus(context.Background())
	require.NoError(t, err)
	assert.Contains(t, st.Check, "embed.model_mismatch")

	db := m.SchemaDB()
	t.Cleanup(func() { closeDB(t, db) })
	res, err := db.Search(context.Background(), core.SearchQuery{Text: "order", Limit: 3, Mode: core.ModeHybrid})
	require.NoError(t, err)
	assert.Equal(t, core.ModeKeyword, res.Mode, "mismatched vectors are never used")

	_, err = db.Search(context.Background(), core.SearchQuery{Text: "order", Limit: 3, Mode: core.ModeSemantic})
	assert.Equal(t, contract.ExitUnavailable, contract.ExitCode(err))
}

func TestServerDownIsUnavailableNotInternal(t *testing.T) {
	s := httptest.NewServer(http.NotFoundHandler())
	url := s.URL + "/v1"
	s.Close()
	m := manager(t, func(c *config.Config) { c.Embed.URL = url })
	_, err := m.DBPull(context.Background(), core.DBPullQuery{From: buildDB(t, t.TempDir(), "30.1")})
	require.NoError(t, err)
	db := m.SchemaDB()
	t.Cleanup(func() { closeDB(t, db) })
	_, err = db.Search(context.Background(), core.SearchQuery{Text: "order", Limit: 3, Mode: core.ModeSemantic})
	assert.Equal(t, "embed.unavailable", code(err))
	assert.Equal(t, contract.ExitUnavailable, contract.ExitCode(err))
}

func TestModelStatusWithoutDatabase(t *testing.T) {
	st, err := manager(t, nil).ModelStatus(context.Background())
	require.NoError(t, err)
	assert.Equal(t, core.ModelInfo{Provider: "openai", Check: "no database installed"}, st)
}

func closeDB(t *testing.T, db core.SchemaDB) {
	t.Helper()
	c, ok := db.(io.Closer)
	require.True(t, ok, "the lazy database must be closable")
	assert.NoError(t, c.Close())
}

// An MCP session keeps one SchemaDB: after db_pull, the next search must see
// the new database rather than a cached "not installed" error.
func TestLazyDBRetriesAfterPull(t *testing.T) {
	m := manager(t, func(c *config.Config) { c.Embed.Provider = "none" })
	db := m.SchemaDB()
	t.Cleanup(func() { closeDB(t, db) })
	_, err := db.Show(context.Background(), "schema:Order")
	require.Equal(t, "db.unavailable", code(err))

	_, err = m.DBPull(context.Background(), core.DBPullQuery{From: buildDB(t, t.TempDir(), "30.1")})
	require.NoError(t, err)
	term, err := db.Show(context.Background(), "schema:Order")
	require.NoError(t, err)
	assert.Equal(t, "Order", term.Label)
}

// A pull in a long session must reach a database handle opened before it.
func TestLazyDBReopensAfterNewerPull(t *testing.T) {
	m := manager(t, func(c *config.Config) { c.Embed.Provider = "none" })
	_, err := m.DBPull(context.Background(), core.DBPullQuery{From: buildDB(t, t.TempDir(), "9.0")})
	require.NoError(t, err)
	db := m.SchemaDB()
	t.Cleanup(func() { closeDB(t, db) })
	_, err = db.Show(context.Background(), "schema:Order")
	require.NoError(t, err)
	lazy, ok := db.(*lazyDB)
	require.True(t, ok)
	require.Equal(t, "9.0", lazy.db.Meta(schemadb.MetaSchemaOrg))

	_, err = m.DBPull(context.Background(), core.DBPullQuery{From: buildDB(t, t.TempDir(), "30.1")})
	require.NoError(t, err)
	_, err = db.Show(context.Background(), "schema:Order")
	require.NoError(t, err)
	assert.Equal(t, "30.1", lazy.db.Meta(schemadb.MetaSchemaOrg))
}

// Download messages never carry db.url's credentials.
func TestPull_RedactsTheURL(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(srv.Close)
	for _, base := range []string{
		strings.Replace(srv.URL, "http://", "http://user:SECRET@", 1) + "/data?token=SECRET",
		"http://user:SECRET@127.0.0.1:1/data?token=SECRET", // connection refused
	} {
		_, err := manager(t, func(c *config.Config) { c.DB.URL = base }).DBPull(context.Background(), core.DBPullQuery{})
		require.Error(t, err)
		msg := fmt.Sprint(contract.ProblemsOf(err))
		assert.NotContains(t, msg, "SECRET")
		assert.Contains(t, msg, "download.failed")
	}
}
