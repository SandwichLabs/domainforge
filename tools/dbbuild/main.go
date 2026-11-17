//go:build !js

// Command dbbuild builds the schema.org database that `domainforge db pull`
// installs, in the bucket layout CI uploads:
//
//	<out>/v1/schemaorg-<version>.db                 the database, for local use
//	<out>/v1/schemaorg-<version>-<sha12>.db.zst     what clients download
//	<out>/v1/manifest.json                          upload this last
//
// The download is named after its own hash, so the bucket can cache it
// forever: rebuilding a version (built_at changes the bytes) publishes a new
// file instead of overwriting one that edge caches still hold.
//
// Usage:
//
//	go run ./tools/dbbuild -model path/to/embeddinggemma-2-Q8_0.gguf
//	go run ./tools/dbbuild -keyword-only   # no vectors, no model needed
//	go run ./tools/dbbuild -model … -base-manifest https://domainforge.sandwichlabs.dev/data/v1/manifest.json
//
// The embeddings server comes from the same configuration as the CLI's
// queries (internal/config, through Viper): -embed-url, else
// DOMAINFORGE_EMBED_URL, else embed.url in the user config file (-config,
// $DOMAINFORGE_CONFIG or ~/.config/domainforge/config.yaml), else
// http://127.0.0.1:8080/v1. embed.model and embed.api_key_env resolve the
// same way, and the API key is read from the variable embed.api_key_env names.
package main

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"
	"github.com/spf13/viper"

	"github.com/SandwichLabs/domainforge/internal/config"
	"github.com/SandwichLabs/domainforge/internal/embed"
	"github.com/SandwichLabs/domainforge/internal/embed/openai"
	"github.com/SandwichLabs/domainforge/internal/schemadb"
	"github.com/SandwichLabs/domainforge/internal/schemaorg"
)

// Pinned inputs. Bump the schema.org release and model together with a
// re-run of TestEvalModes in internal/schemadb.
const (
	defaultSchemaOrgVersion = "30.1"
	schemaOrgURL            = "https://raw.githubusercontent.com/schemaorg/schemaorg/v%[1]s/data/releases/%[1]s/schemaorg-current-https.jsonld"

	defaultModelID     = "ggml-org/embeddinggemma-2-GGUF:Q8_0"
	defaultModelURL    = "https://huggingface.co/ggml-org/embeddinggemma-2-GGUF/resolve/main/embeddinggemma-2-Q8_0.gguf"
	defaultModelSHA256 = "2188ac1deca4b77dffefd603c2776a9d76d9d74ec01841392982ebb840b09135"
	defaultDims        = 768

	defaultEmbedURL = "http://127.0.0.1:8080/v1"
)

type options struct {
	version, source, out          string
	model, modelID, modelURL, sha string
	dims                          int
	embedURL, embedModel, apiKey  string
	configFile                    string
	skipModelCheck                bool
	keywordOnly                   bool
	baseManifest                  string
}

func main() {
	var o options
	flag.StringVar(&o.version, "version", defaultSchemaOrgVersion, "schema.org release")
	flag.StringVar(&o.source, "schemaorg", "", "schema.org JSON-LD file or URL (default: the release's current-https file on GitHub)")
	flag.StringVar(&o.out, "out", "dist/db", "output directory")
	flag.StringVar(&o.model, "model", "", "the GGUF file the server runs, hashed and recorded (required unless -keyword-only)")
	flag.StringVar(&o.modelID, "model-id", defaultModelID, "model ID recorded in the database")
	flag.StringVar(&o.modelURL, "model-url", defaultModelURL, "where clients download the model")
	flag.StringVar(&o.sha, "model-sha256", defaultModelSHA256, "expected SHA-256 of -model")
	flag.IntVar(&o.dims, "dims", defaultDims, "embedding dimensions")
	flag.StringVar(&o.embedURL, "embed-url", "", "OpenAI-compatible embeddings server running -model, e.g. llama-server --embeddings (default: embed.url, else "+defaultEmbedURL+")")
	flag.StringVar(&o.embedModel, "embed-model", "", "model name sent to the server (default: embed.model, else -model-id)")
	flag.StringVar(&o.configFile, "config", "", "user config file (default: $"+config.ConfigEnv+", else ~/.config/domainforge/config.yaml)")
	flag.BoolVar(&o.skipModelCheck, "skip-model-check", false, "build even when the server's /models does not list -model's file name")
	flag.BoolVar(&o.keywordOnly, "keyword-only", false, "build without vectors")
	flag.StringVar(&o.baseManifest, "base-manifest", "", "published manifest (file or URL) whose other releases to keep; a 404 means none")
	flag.Parse()
	if err := resolveEmbed(&o, viper.New(), os.Getenv); err != nil {
		fmt.Fprintln(os.Stderr, "dbbuild:", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, o); err != nil {
		fmt.Fprintln(os.Stderr, "dbbuild:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, o options) error {
	if o.model == "" && !o.keywordOnly {
		return errors.New("-model is required (or pass -keyword-only)")
	}
	if o.source == "" {
		o.source = fmt.Sprintf(schemaOrgURL, o.version)
	}
	raw, err := read(ctx, o.source)
	if err != nil {
		return err
	}
	vocab, err := schemaorg.Parse(strings.NewReader(string(raw)))
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "parsed schema.org %s: %d terms\n", o.version, len(vocab.Terms))

	var emb embed.Embedder
	info := schemadb.BuildInfo{SchemaOrgVersion: o.version, BuiltAt: time.Now()}
	if !o.keywordOnly {
		if emb, err = loadModel(ctx, o); err != nil {
			return err
		}
		defer func() { _ = emb.Close() }()
		st, _ := os.Stat(o.model)
		info.ModelURL, info.ModelBytes = o.modelURL, st.Size()
		start := time.Now()
		info.Progress = func(done, total int) {
			if done == total || done%320 == 0 {
				fmt.Fprintf(os.Stderr, "embedded %d/%d terms (%s)\n", done, total, time.Since(start).Round(time.Second))
			}
		}
	}

	dir := filepath.Join(o.out, "v"+strconv.Itoa(schemadb.FormatVersion))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create %s: %w", dir, err)
	}
	dbPath := filepath.Join(dir, schemadb.FileName(o.version))
	_ = os.Remove(dbPath)
	if err := schemadb.Build(ctx, dbPath, vocab, emb, info); err != nil {
		return err
	}
	rel, err := compress(dbPath, o.version, info.BuiltAt)
	if err != nil {
		return err
	}
	base, err := loadManifest(ctx, o.baseManifest, filepath.Join(dir, schemadb.ManifestName))
	if err != nil {
		return err
	}
	if err := writeManifest(dir, base, rel); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "wrote %s (%d bytes compressed, sha256 %s)\n", rel.Path, rel.Bytes, rel.SHA256)
	return nil
}

// resolveEmbed fills the embedding settings the flags left empty from the
// CLI's configuration: DOMAINFORGE_* env, then the user config file. The
// project file is not read; dbbuild runs in this repo, not in a project.
func resolveEmbed(o *options, v *viper.Viper, getenv func(string) string) error {
	cfg, err := config.Load(v, config.Sources{UserFile: o.configFile})
	if err != nil {
		return err
	}
	if o.embedURL == "" {
		o.embedURL = cmp.Or(cfg.Embed.URL, defaultEmbedURL)
	}
	if o.embedModel == "" {
		o.embedModel = cfg.Embed.Model
	}
	o.apiKey = getenv(cfg.Embed.APIKeyEnv)
	return nil
}

func loadModel(ctx context.Context, o options) (embed.Embedder, error) {
	got, err := sha256File(o.model)
	if err != nil {
		return nil, err
	}
	if o.sha != "" && got != o.sha {
		return nil, fmt.Errorf("%s has SHA-256 %s, want %s (pass -model-sha256 for another model)", o.model, got, o.sha)
	}
	// New validates the URL and refuses a key over plain http to another
	// host, so build the client before the /models check sends that key.
	emb, err := openai.New(openai.Options{
		BaseURL: o.embedURL, RequestModel: o.embedModel, APIKey: o.apiKey, Timeout: 5 * time.Minute,
		Model: embed.Model{ID: o.modelID, SHA256: got, Dims: o.dims},
	})
	if err != nil {
		return nil, err
	}
	// The server must run the file just hashed. A database built from some
	// other model is self-consistent, so nothing downstream would notice
	// until clients with the right model fail the parity check.
	if !o.skipModelCheck {
		if err := checkServerModel(ctx, o.embedURL, o.apiKey, o.model); err != nil {
			_ = emb.Close()
			return nil, err
		}
	}
	return emb, nil
}

// checkServerModel asks the server what it serves (GET {url}/models) and
// requires an entry whose ID ends in -model's file name, as llama-server's
// does (it reports the -m path or its --alias).
func checkServerModel(ctx context.Context, base, apiKey, model string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(base, "/")+"/models", nil)
	if err != nil {
		return fmt.Errorf("check the embeddings server: %w", err)
	}
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("check the embeddings server at %s (start one with: llama-server --embeddings -m %s): %w",
			openai.Redact(base), model, err)
	}
	defer func() { _ = resp.Body.Close() }()
	var list struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&list); err != nil {
		return fmt.Errorf("check the embeddings server: read /models: %w", err)
	}
	want := filepath.Base(model)
	var ids []string
	for _, m := range list.Data {
		if filepath.Base(m.ID) == want {
			return nil
		}
		ids = append(ids, m.ID)
	}
	return fmt.Errorf("the embeddings server serves %v, not %s; restart it with -m %s, or pass -skip-model-check",
		ids, want, model)
}

var errNotFound = errors.New("not found")

func read(ctx context.Context, src string) ([]byte, error) {
	if !strings.HasPrefix(src, "https://") && !strings.HasPrefix(src, "http://") {
		b, err := os.ReadFile(src)
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("read %s: %w", src, errNotFound)
		}
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", src, err)
		}
		return b, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, src, nil)
	if err != nil {
		return nil, fmt.Errorf("request %s: %w", src, err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", src, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("download %s: %w", src, errNotFound)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download %s: HTTP %d", src, resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", src, err)
	}
	return b, nil
}

// compress writes <db>.zst and returns its manifest entry.
func compress(dbPath, version string, builtAt time.Time) (schemadb.Release, error) {
	in, err := os.Open(dbPath)
	if err != nil {
		return schemadb.Release{}, fmt.Errorf("open %s: %w", dbPath, err)
	}
	defer func() { _ = in.Close() }()
	tmpPath := dbPath + ".zst.tmp"
	out, err := os.Create(tmpPath)
	if err != nil {
		return schemadb.Release{}, fmt.Errorf("create %s: %w", tmpPath, err)
	}
	defer func() { _ = out.Close() }()
	defer func() { _ = os.Remove(tmpPath) }()
	h := sha256.New()
	zw, err := zstd.NewWriter(io.MultiWriter(out, h), zstd.WithEncoderLevel(zstd.SpeedBestCompression))
	if err != nil {
		return schemadb.Release{}, fmt.Errorf("compress: %w", err)
	}
	if _, err := io.Copy(zw, in); err != nil {
		return schemadb.Release{}, fmt.Errorf("compress: %w", err)
	}
	if err := zw.Close(); err != nil {
		return schemadb.Release{}, fmt.Errorf("compress: %w", err)
	}
	st, err := out.Stat()
	if err != nil {
		return schemadb.Release{}, fmt.Errorf("stat %s: %w", tmpPath, err)
	}
	if err := out.Close(); err != nil {
		return schemadb.Release{}, fmt.Errorf("write %s: %w", tmpPath, err)
	}
	sum := hex.EncodeToString(h.Sum(nil))
	zPath := filepath.Join(filepath.Dir(dbPath), ReleaseName(version, sum))
	if err := os.Rename(tmpPath, zPath); err != nil {
		return schemadb.Release{}, fmt.Errorf("rename %s: %w", tmpPath, err)
	}
	return schemadb.Release{
		SchemaOrgVersion: version, Path: filepath.Base(zPath), SHA256: sum,
		Bytes: st.Size(), BuiltAt: builtAt.UTC().Format(time.RFC3339),
	}, nil
}

// ReleaseName is the published name of a compressed database.
func ReleaseName(version, sha string) string {
	return fmt.Sprintf("schemaorg-%s-%s.db.zst", version, sha[:12])
}

// loadManifest reads the manifest to merge into: src when set (a published
// one; HTTP 404 or a missing file mean nothing is published yet), otherwise
// the local one from an earlier build.
func loadManifest(ctx context.Context, src, local string) (schemadb.Manifest, error) {
	man := schemadb.Manifest{Format: schemadb.FormatVersion}
	if src == "" {
		src = local
	}
	b, err := read(ctx, src)
	if errors.Is(err, errNotFound) {
		return man, nil
	}
	if err != nil {
		return man, err
	}
	if err := json.Unmarshal(b, &man); err != nil {
		return man, fmt.Errorf("read %s: %w", src, err)
	}
	if man.Format != schemadb.FormatVersion {
		return man, fmt.Errorf("%s is format %d, want %d", src, man.Format, schemadb.FormatVersion)
	}
	return man, nil
}

// writeManifest adds or replaces rel in man, makes it latest when it is the
// newest version, and writes the result to dir.
func writeManifest(dir string, man schemadb.Manifest, rel schemadb.Release) error {
	path := filepath.Join(dir, schemadb.ManifestName)
	kept := []schemadb.Release{rel}
	for _, r := range man.Databases {
		if r.SchemaOrgVersion != rel.SchemaOrgVersion {
			kept = append(kept, r)
		}
	}
	slices.SortFunc(kept, func(a, b schemadb.Release) int {
		return schemadb.CompareVersions(b.SchemaOrgVersion, a.SchemaOrgVersion)
	})
	man.Databases = kept
	if man.Latest == "" || schemadb.CompareVersions(rel.SchemaOrgVersion, man.Latest) >= 0 {
		man.Latest = rel.SchemaOrgVersion
	}
	b, err := json.MarshalIndent(man, "", "  ")
	if err != nil {
		return fmt.Errorf("encode manifest: %w", err)
	}
	if err := os.WriteFile(path, append(b, '\n'), 0o644); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}

func sha256File(p string) (string, error) {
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
