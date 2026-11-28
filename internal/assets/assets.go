//go:build !js

// Package assets is the native install seam (core.Assets): it downloads,
// verifies and caches the schema.org database and the embedding model file,
// opens the database lazily for schema commands, and connects schema search
// to the configured embeddings server.
package assets

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/SandwichLabs/domainforge/internal/config"
	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/embedding"
	"github.com/SandwichLabs/domainforge/internal/embedding/openai"
	"github.com/SandwichLabs/domainforge/internal/schemadb"
)

// Manager implements core.Assets over the local cache.
type Manager struct {
	cfg      config.Config
	log      *slog.Logger
	build    string
	client   *http.Client
	progress func(format string, args ...any)
	getenv   func(string) string
	gh       gitHub
	// pulls counts installs, so an open lazy database can see it is stale.
	pulls atomic.Uint64
}

var _ core.Assets = (*Manager)(nil)

// Options configure a Manager.
type Options struct {
	Version string // sent in the User-Agent
	// Progress receives human-readable download progress; nil discards it.
	Progress func(format string, args ...any)
	// Getenv reads the embedding API key from the variable embed.api_key_env
	// names; nil means os.Getenv.
	Getenv func(string) string
	// GitHubAPI is the GitHub REST API base a github:// db.url is read
	// from; empty means https://api.github.com. Tests set it.
	GitHubAPI string
	// GitHubTransport carries github:// requests; nil means
	// http.DefaultTransport. Tests pass an httptest TLS server's.
	GitHubTransport http.RoundTripper
	// GitHubToken returns the token for a github:// source, "" for none. It
	// runs only when a pull reads a github:// db.url. Nil means GH_TOKEN,
	// then GITHUB_TOKEN, then gh auth token --hostname github.com; tests
	// set it, so none reads the real variables or runs gh.
	GitHubToken func(context.Context) string
}

// New returns a Manager for the resolved configuration.
func New(cfg config.Config, log *slog.Logger, opts Options) *Manager {
	p := opts.Progress
	if p == nil {
		p = func(string, ...any) {}
	}
	getenv := opts.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	return &Manager{cfg: cfg, log: log, build: opts.Version, progress: p, getenv: getenv,
		client: &http.Client{Timeout: 30 * time.Minute}, gh: newGitHub(opts)}
}

func (m *Manager) dbDir() string {
	return filepath.Join(m.cfg.DB.Dir, "v"+strconv.Itoa(schemadb.FormatVersion))
}

// installed lists installed databases, newest first.
func (m *Manager) installed() ([]core.DBInstall, error) {
	matches, err := filepath.Glob(filepath.Join(m.dbDir(), "schemaorg-*.db"))
	if err != nil {
		return nil, fmt.Errorf("list databases: %w", err)
	}
	out := []core.DBInstall{}
	for _, p := range matches {
		db, err := schemadb.Open(p, schemadb.Options{})
		if err != nil {
			m.log.Warn("skipping unreadable database", "path", p, "err", err)
			continue
		}
		st, _ := os.Stat(p)
		mdl := db.Model()
		inst := core.DBInstall{
			SchemaOrgVersion: db.Meta(schemadb.MetaSchemaOrg), Path: p,
			ModelID: mdl.ID, Dims: mdl.Dims, BuiltAt: db.Meta(schemadb.MetaBuiltAt),
		}
		if st != nil {
			inst.Bytes = st.Size()
		}
		_ = db.Close()
		out = append(out, inst)
	}
	versions := make([]string, len(out))
	byVersion := map[string]core.DBInstall{}
	for i, inst := range out {
		versions[i] = inst.SchemaOrgVersion
		byVersion[inst.SchemaOrgVersion] = inst
	}
	schemadb.SortNewestFirst(versions)
	for i, v := range versions {
		out[i] = byVersion[v]
	}
	return out, nil
}

// DBStatus implements core.Assets.
func (m *Manager) DBStatus(context.Context) (core.DBInfo, error) {
	inst, err := m.installed()
	if err != nil {
		return core.DBInfo{}, err
	}
	st := core.DBInfo{Dir: m.dbDir(), Installed: inst}
	if len(inst) > 0 {
		st.Active = inst[0].SchemaOrgVersion
	}
	return st, nil
}

// DBPull implements core.Assets.
func (m *Manager) DBPull(ctx context.Context, q core.DBPullQuery) (core.DBInfo, error) {
	src, sha := m.pathSource(q.From), ""
	if q.From == "" {
		rel, s, err := m.release(ctx, q.Version)
		if err != nil {
			return core.DBInfo{}, err
		}
		src, sha = s, rel.SHA256
	}
	if err := os.MkdirAll(m.dbDir(), 0o755); err != nil {
		return core.DBInfo{}, fmt.Errorf("create %s: %w", m.dbDir(), err)
	}
	tmp, err := os.CreateTemp(m.dbDir(), ".pull-*.db")
	if err != nil {
		return core.DBInfo{}, fmt.Errorf("create temporary file: %w", err)
	}
	_ = tmp.Close()
	defer func() { _ = os.Remove(tmp.Name()) }()
	if err := m.fetchSource(ctx, src, tmp.Name(), sha, "the schema.org database"); err != nil {
		return core.DBInfo{}, err
	}

	db, err := schemadb.Open(tmp.Name(), schemadb.Options{})
	if err != nil {
		return core.DBInfo{}, contract.Fail(contract.ExitInvalid, "db.invalid",
			"the downloaded file is not a DomainForge schema database: "+err.Error(), "")
	}
	version := db.Meta(schemadb.MetaSchemaOrg)
	_ = db.Close()
	if version == "" || strings.ContainsAny(version, `/\`) {
		return core.DBInfo{}, contract.Fail(contract.ExitInvalid, "db.invalid", "the database has no valid schema.org version", "")
	}
	if q.Version != "" && version != q.Version {
		return core.DBInfo{}, contract.Fail(contract.ExitInvalid, "db.invalid",
			fmt.Sprintf("wanted schema.org %s but the file holds %s", q.Version, version), "")
	}
	dst := filepath.Join(m.dbDir(), schemadb.FileName(version))
	if err := os.Chmod(tmp.Name(), 0o644); err != nil { // CreateTemp makes it 0600
		return core.DBInfo{}, fmt.Errorf("install %s: %w", dst, err)
	}
	if err := os.Rename(tmp.Name(), dst); err != nil {
		return core.DBInfo{}, fmt.Errorf("install %s: %w", dst, err)
	}
	m.pulls.Add(1)
	m.progress("installed schema.org %s database at %s", version, dst)
	return m.DBStatus(ctx)
}

// release reads the manifest at db.url (a mirror, a file:// URL or a
// github:// repository) and finds a version in it.
func (m *Manager) release(ctx context.Context, version string) (schemadb.Release, source, error) {
	if m.cfg.DB.URL == "" {
		return schemadb.Release{}, source{}, contract.Fail(contract.ExitUnavailable, "db.no_source",
			"no database download location is configured (db.url) yet",
			core.DBPullHint("")+" (or domainforge db pull --from FILE)")
	}
	if config.IsGitHub(m.cfg.DB.URL) {
		return m.gitHubRelease(ctx, version)
	}
	base := strings.TrimSuffix(m.cfg.DB.URL, "/") + "/v" + strconv.Itoa(schemadb.FormatVersion)
	r, _, err := m.open(ctx, base+"/"+schemadb.ManifestName)
	if err != nil {
		return schemadb.Release{}, source{}, err
	}
	defer func() { _ = r.Close() }()
	var man schemadb.Manifest
	if err := json.NewDecoder(io.LimitReader(r, 1<<20)).Decode(&man); err != nil {
		return schemadb.Release{}, source{}, contract.Fail(contract.ExitUnavailable, "db.bad_manifest",
			"cannot read the database manifest: "+err.Error(), "")
	}
	rel, err := find(man, version)
	if err != nil {
		return schemadb.Release{}, source{}, err
	}
	if path.IsAbs(rel.Path) || strings.Contains(rel.Path, "..") {
		return schemadb.Release{}, source{}, contract.Fail(contract.ExitUnavailable, "db.bad_manifest",
			"the manifest has an unsafe path: "+rel.Path, "")
	}
	return rel, m.pathSource(base + "/" + rel.Path), nil
}

// find is the manifest's release for a version ("" means its latest).
func find(man schemadb.Manifest, version string) (schemadb.Release, error) {
	rel, ok := man.Find(version)
	if !ok {
		return schemadb.Release{}, contract.Fail(contract.ExitNotFound, "db.version_not_found",
			fmt.Sprintf("schema.org %q is not published (latest is %s)", version, man.Latest), "domainforge db pull")
	}
	return rel, nil
}

// modelFile is the model the active database needs and where embed pull
// puts it.
type modelFile struct {
	embedding.Model
	URL   string
	Bytes int64
	Path  string
}

func (m *Manager) activeModel() (modelFile, error) {
	inst, err := m.installed()
	if err != nil {
		return modelFile{}, err
	}
	if len(inst) == 0 {
		return modelFile{}, schemadb.NotInstalled(m.cfg.DB.URL).Err()
	}
	db, err := schemadb.Open(inst[0].Path, schemadb.Options{})
	if err != nil {
		return modelFile{}, fmt.Errorf("open %s: %w", inst[0].Path, err)
	}
	defer func() { _ = db.Close() }()
	mf := modelFile{Model: db.Model(), URL: db.Meta(schemadb.MetaModelURL)}
	mf.Bytes, _ = strconv.ParseInt(db.Meta(schemadb.MetaModelBytes), 10, 64)
	if mf.URL != "" {
		mf.Path = filepath.Join(m.cfg.Embed.Dir, path.Base(mf.URL))
	}
	return mf, nil
}

// verified reports whether a model file was downloaded and checked: a
// marker file holds the SHA-256 that was verified, so status does not rehash
// 300 MB.
func verified(p, sha string) bool {
	b, err := os.ReadFile(p + ".sha256")
	return err == nil && strings.TrimSpace(string(b)) == sha && fileExists(p)
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// ModelStatus implements core.Assets. With a server configured it also
// checks the server's vectors against the active database.
func (m *Manager) ModelStatus(ctx context.Context) (core.ModelInfo, error) {
	st := core.ModelInfo{Provider: m.cfg.Embed.Provider}
	if m.cfg.Embed.URL != "" {
		st.Server = openai.Redact(m.cfg.Embed.URL)
	}
	mf, err := m.activeModel()
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) || contract.ExitCode(err) == contract.ExitUnavailable {
			st.Check = "no database installed"
			return st, nil
		}
		return st, err
	}
	st.ID, st.Dims, st.Path, st.Bytes = mf.ID, mf.Dims, mf.Path, mf.Bytes
	st.Installed = mf.Path != "" && verified(mf.Path, mf.SHA256)
	st.Check, st.Similarity = m.checkServer(ctx, mf)
	return st, nil
}

// checkServer reports whether semantic search would work, and the parity
// similarity when it would.
func (m *Manager) checkServer(ctx context.Context, mf modelFile) (string, float32) {
	switch {
	case m.cfg.Embed.Provider == "none":
		return "off: embed.provider is none", 0
	case mf.Dims == 0:
		return "off: the database was built without vectors", 0
	case m.cfg.Embed.URL == "":
		return "off: embed.url is not set", 0
	}
	inst, err := m.installed()
	if err != nil || len(inst) == 0 {
		return "no database installed", 0
	}
	db, err := schemadb.Open(inst[0].Path, schemadb.Options{Embedder: m.embedder})
	if err != nil {
		return "error: " + err.Error(), 0
	}
	defer func() { _ = db.Close() }()
	sim, err := db.VerifyEmbedder(ctx)
	if err != nil {
		if ps := contract.ProblemsOf(err); len(ps) > 0 {
			return ps[0].Code + ": " + ps[0].Message, sim
		}
		return "error: " + err.Error(), sim
	}
	return "ok", sim
}

// ModelPull implements core.Assets. It downloads the GGUF the database was
// built with, for a local server such as llama-server to load.
func (m *Manager) ModelPull(ctx context.Context) (core.ModelInfo, error) {
	mf, err := m.activeModel()
	if err != nil {
		return core.ModelInfo{}, err
	}
	if mf.Dims == 0 || mf.URL == "" {
		return core.ModelInfo{}, contract.Fail(contract.ExitUnavailable, schemadb.CodeEmbedUnavailable,
			"the installed database was built without vectors, so there is no model to pull", "")
	}
	if !verified(mf.Path, mf.SHA256) {
		if err := os.MkdirAll(filepath.Dir(mf.Path), 0o755); err != nil {
			return core.ModelInfo{}, fmt.Errorf("create %s: %w", filepath.Dir(mf.Path), err)
		}
		part := mf.Path + ".part"
		if err := m.fetch(ctx, mf.URL, part, mf.SHA256, "the embedding model"); err != nil {
			return core.ModelInfo{}, err
		}
		if err := os.Rename(part, mf.Path); err != nil {
			return core.ModelInfo{}, fmt.Errorf("install %s: %w", mf.Path, err)
		}
		if err := os.WriteFile(mf.Path+".sha256", []byte(mf.SHA256+"\n"), 0o644); err != nil {
			return core.ModelInfo{}, fmt.Errorf("record checksum: %w", err)
		}
		m.progress("installed the embedding model at %s", mf.Path)
	}
	return m.ModelStatus(ctx)
}

// queryTimeout bounds one query embedding, so a hung server degrades search
// to keyword results instead of stalling it.
const queryTimeout = 15 * time.Second

// embedder is the schemadb.EmbedderFunc for the configured server. It does
// not contact the server; schemadb's parity check does.
func (m *Manager) embedder(_ context.Context, want embedding.Model) (embedding.Embedder, error) {
	if m.cfg.Embed.URL == "" {
		return nil, contract.Fail(contract.ExitUnavailable, schemadb.CodeEmbedUnavailable,
			"no embedding server is configured (embed.url)",
			"run an OpenAI-compatible embeddings server and set embed.url, e.g. llama-server --embeddings -m <model> with http://127.0.0.1:8080/v1")
	}
	if m.cfg.Offline && !loopback(m.cfg.Embed.URL) {
		return nil, contract.Fail(contract.ExitUnavailable, "offline",
			"embed.url is not on this machine and --offline is set", "run again without --offline")
	}
	c, err := openai.New(openai.Options{
		BaseURL: m.cfg.Embed.URL, RequestModel: m.cfg.Embed.Model, Model: want,
		APIKey: m.getenv(m.cfg.Embed.APIKeyEnv), Timeout: queryTimeout,
		UserAgent: "domainforge/" + m.build,
	})
	if err != nil {
		return nil, contract.Fail(contract.ExitUsage, "embed.bad_url", err.Error(), "")
	}
	return c, nil
}

// loopback reports whether a URL's host is this machine.
func loopback(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && openai.Loopback(u.Hostname())
}
