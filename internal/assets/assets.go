//go:build !js

// Package assets is the native install seam (core.Assets): it downloads,
// verifies and caches the schema.org database, the embedding model and the
// llama.cpp libraries, and opens the database lazily for schema commands.
package assets

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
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
	"github.com/SandwichLabs/domainforge/internal/embed"
	"github.com/SandwichLabs/domainforge/internal/embed/kronk"
	"github.com/SandwichLabs/domainforge/internal/schemadb"
)

// Manager implements core.Assets over the local cache.
type Manager struct {
	cfg      config.Config
	log      *slog.Logger
	build    string
	client   *http.Client
	progress func(format string, args ...any)
	// pulls counts installs, so an open lazy database can see it is stale.
	pulls atomic.Uint64
}

var _ core.Assets = (*Manager)(nil)

// Options configure a Manager.
type Options struct {
	Version string // sent in the User-Agent
	// Progress receives human-readable download progress; nil discards it.
	Progress func(format string, args ...any)
}

// New returns a Manager for the resolved configuration.
func New(cfg config.Config, log *slog.Logger, opts Options) *Manager {
	p := opts.Progress
	if p == nil {
		p = func(string, ...any) {}
	}
	return &Manager{cfg: cfg, log: log, build: opts.Version, progress: p,
		client: &http.Client{Timeout: 30 * time.Minute}}
}

func (m *Manager) dbDir() string {
	return filepath.Join(m.cfg.DB.Dir, "v"+strconv.Itoa(schemadb.FormatVersion))
}

func (m *Manager) libDir() string { return filepath.Join(m.cfg.Embed.Dir, "llama.cpp") }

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
	src, sha := q.From, ""
	if src == "" {
		rel, base, err := m.release(ctx, q.Version)
		if err != nil {
			return core.DBInfo{}, err
		}
		src, sha = base+"/"+rel.Path, rel.SHA256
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
	if err := m.fetch(ctx, src, tmp.Name(), sha, "the schema.org database"); err != nil {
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

// release reads the manifest and finds a version in it.
func (m *Manager) release(ctx context.Context, version string) (schemadb.Release, string, error) {
	if m.cfg.DB.URL == "" {
		return schemadb.Release{}, "", contract.Fail(contract.ExitUnavailable, "db.no_source",
			"no database download location is configured (db.url) yet",
			"domainforge db pull --from <schemaorg-VERSION.db>")
	}
	base := strings.TrimSuffix(m.cfg.DB.URL, "/") + "/v" + strconv.Itoa(schemadb.FormatVersion)
	r, _, err := m.open(ctx, base+"/"+schemadb.ManifestName)
	if err != nil {
		return schemadb.Release{}, "", err
	}
	defer func() { _ = r.Close() }()
	var man schemadb.Manifest
	if err := json.NewDecoder(io.LimitReader(r, 1<<20)).Decode(&man); err != nil {
		return schemadb.Release{}, "", contract.Fail(contract.ExitUnavailable, "db.bad_manifest",
			"cannot read the database manifest: "+err.Error(), "")
	}
	rel, ok := man.Find(version)
	if !ok {
		return schemadb.Release{}, "", contract.Fail(contract.ExitNotFound, "db.version_not_found",
			fmt.Sprintf("schema.org %q is not published (latest is %s)", version, man.Latest), "domainforge db pull")
	}
	if path.IsAbs(rel.Path) || strings.Contains(rel.Path, "..") {
		return schemadb.Release{}, "", contract.Fail(contract.ExitUnavailable, "db.bad_manifest",
			"the manifest has an unsafe path: "+rel.Path, "")
	}
	return rel, base, nil
}

// modelFile is the model the active database needs and where it lives.
type modelFile struct {
	embed.Model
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
		return modelFile{}, schemadb.NotInstalled().Err()
	}
	db, err := schemadb.Open(inst[0].Path, schemadb.Options{})
	if err != nil {
		return modelFile{}, fmt.Errorf("open %s: %w", inst[0].Path, err)
	}
	defer func() { _ = db.Close() }()
	mf := modelFile{Model: db.Model(), URL: db.Meta(schemadb.MetaModelURL)}
	mf.Bytes, _ = strconv.ParseInt(db.Meta(schemadb.MetaModelBytes), 10, 64)
	switch {
	case m.cfg.Embed.Model != "":
		mf.Path = m.cfg.Embed.Model
	case mf.URL != "":
		mf.Path = filepath.Join(m.cfg.Embed.Dir, path.Base(mf.URL))
	}
	return mf, nil
}

// verified reports whether a model file was downloaded and checked: a
// marker file holds the SHA-256 that was verified, so loads do not rehash
// 300 MB.
func verified(p, sha string) bool {
	b, err := os.ReadFile(p + ".sha256")
	return err == nil && strings.TrimSpace(string(b)) == sha && fileExists(p)
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func (m *Manager) kronkOptions(mf modelFile) kronk.Options {
	device := m.cfg.Embed.Device
	if device == "gpu" {
		device = "auto"
	}
	return kronk.Options{
		LibDir: m.libDir(), ModelPath: mf.Path, Processor: device, Model: mf.Model,
		LibVersion: m.cfg.Embed.LibVersion,
		Log:        func(msg string, args ...any) { m.log.Debug(msg, args...) },
	}
}

// ModelStatus implements core.Assets.
func (m *Manager) ModelStatus(context.Context) (core.ModelInfo, error) {
	st := core.ModelInfo{Provider: m.cfg.Embed.Provider}
	mf, err := m.activeModel()
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) || contract.ExitCode(err) == contract.ExitUnavailable {
			return st, nil // no database: nothing to need yet
		}
		return st, err
	}
	st.ID, st.Dims, st.Path, st.Bytes = mf.ID, mf.Dims, mf.Path, mf.Bytes
	st.Installed = mf.Path != "" && (m.cfg.Embed.Model != "" && fileExists(mf.Path) || verified(mf.Path, mf.SHA256))
	st.Libs, st.LibsInstalled = kronk.Installed(m.kronkOptions(mf))
	return st, nil
}

// ModelPull implements core.Assets.
func (m *Manager) ModelPull(ctx context.Context) (core.ModelInfo, error) {
	mf, err := m.activeModel()
	if err != nil {
		return core.ModelInfo{}, err
	}
	if mf.Dims == 0 || mf.URL == "" {
		return core.ModelInfo{}, contract.Fail(contract.ExitUnavailable, "embed.unavailable",
			"the installed database was built without vectors, so there is no model to pull", "")
	}
	if err := m.pullModel(ctx, mf); err != nil {
		return core.ModelInfo{}, err
	}
	return m.ModelStatus(ctx)
}

func (m *Manager) pullModel(ctx context.Context, mf modelFile) error {
	if m.cfg.Embed.Model == "" && !verified(mf.Path, mf.SHA256) {
		if err := os.MkdirAll(filepath.Dir(mf.Path), 0o755); err != nil {
			return fmt.Errorf("create %s: %w", filepath.Dir(mf.Path), err)
		}
		part := mf.Path + ".part"
		if err := m.fetch(ctx, mf.URL, part, mf.SHA256, "the embedding model"); err != nil {
			return err
		}
		if err := os.Rename(part, mf.Path); err != nil {
			return fmt.Errorf("install %s: %w", mf.Path, err)
		}
		if err := os.WriteFile(mf.Path+".sha256", []byte(mf.SHA256+"\n"), 0o644); err != nil {
			return fmt.Errorf("record checksum: %w", err)
		}
		m.progress("installed the embedding model at %s", mf.Path)
	}
	opts := m.kronkOptions(mf)
	if _, ok := kronk.Installed(opts); !ok {
		if m.cfg.Offline {
			return contract.Fail(contract.ExitUnavailable, "offline",
				"cannot download the llama.cpp libraries with --offline", "run again without --offline")
		}
		m.progress("downloading the llama.cpp libraries into %s", opts.LibDir)
		v, err := kronk.Install(ctx, opts)
		if err != nil {
			return contract.Fail(contract.ExitUnavailable, "download.failed", err.Error(), "")
		}
		m.progress("installed llama.cpp %s", v)
	}
	return nil
}

// embedder is the schemadb.EmbedderFunc for the configured provider.
func (m *Manager) embedder(ctx context.Context, want embed.Model) (embed.Embedder, error) {
	if m.cfg.Embed.Provider != "kronk" {
		return nil, contract.Fail(contract.ExitUnavailable, "embed.unavailable",
			"embed.provider "+m.cfg.Embed.Provider+" is not supported yet", "set embed.provider to kronk")
	}
	mf, err := m.activeModel()
	if err != nil {
		return nil, err
	}
	if mf.Model != want {
		return nil, fmt.Errorf("active database changed while searching")
	}
	st, err := m.ModelStatus(ctx)
	if err != nil {
		return nil, err
	}
	if m.cfg.Embed.Model != "" && st.Installed {
		// A user-supplied file must be the model the vectors were built with.
		got, err := hashFile(mf.Path)
		if err != nil {
			return nil, err
		}
		if !strings.EqualFold(got, mf.SHA256) {
			return nil, contract.Fail(contract.ExitUnavailable, "embed.model_mismatch",
				fmt.Sprintf("embed.model %s is not the model this database was built with (%s)", mf.Path, mf.ID),
				"unset embed.model and run domainforge model pull")
		}
	}
	if !st.Installed || !st.LibsInstalled {
		if !m.cfg.Embed.AutoPull || m.cfg.Offline {
			return nil, contract.Fail(contract.ExitUnavailable, "embed.unavailable",
				"the embedding model is not installed", "domainforge model pull")
		}
		if err := m.pullModel(ctx, mf); err != nil {
			return nil, err
		}
	}
	e, err := kronk.New(ctx, m.kronkOptions(mf))
	if err != nil {
		return nil, contract.Fail(contract.ExitUnavailable, "embed.unavailable", err.Error(), "domainforge model pull")
	}
	return e, nil
}

func hashFile(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", fmt.Errorf("open %s: %w", p, err)
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", fmt.Errorf("hash %s: %w", p, err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
