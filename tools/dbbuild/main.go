//go:build !js

// Command dbbuild builds the schema.org database that `domainforge db pull`
// installs, in the bucket layout CI uploads:
//
//	<out>/v1/schemaorg-<version>.db       the database, for local use
//	<out>/v1/schemaorg-<version>.db.zst   what clients download
//	<out>/v1/manifest.json                upload this last
//
// Usage:
//
//	go run ./tools/dbbuild -model path/to/embeddinggemma-2-Q8_0.gguf
//	go run ./tools/dbbuild -keyword-only   # no vectors, no model needed
package main

import (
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
	"strconv"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"

	"github.com/SandwichLabs/domainforge/internal/embed"
	"github.com/SandwichLabs/domainforge/internal/embed/kronk"
	"github.com/SandwichLabs/domainforge/internal/schemadb"
	"github.com/SandwichLabs/domainforge/internal/schemaorg"
)

// Pinned inputs. Bump the schema.org release and model together with a
// re-run of the Kronk spike.
const (
	defaultSchemaOrgVersion = "30.1"
	schemaOrgURL            = "https://raw.githubusercontent.com/schemaorg/schemaorg/v%[1]s/data/releases/%[1]s/schemaorg-current-https.jsonld"

	defaultModelID     = "ggml-org/embeddinggemma-2-GGUF:Q8_0"
	defaultModelURL    = "https://huggingface.co/ggml-org/embeddinggemma-2-GGUF/resolve/main/embeddinggemma-2-Q8_0.gguf"
	defaultModelSHA256 = "2188ac1deca4b77dffefd603c2776a9d76d9d74ec01841392982ebb840b09135"
	defaultDims        = 768
)

type options struct {
	version, source, out          string
	model, modelID, modelURL, sha string
	dims                          int
	libDir, device                string
	keywordOnly                   bool
}

func main() {
	var o options
	flag.StringVar(&o.version, "version", defaultSchemaOrgVersion, "schema.org release")
	flag.StringVar(&o.source, "schemaorg", "", "schema.org JSON-LD file or URL (default: the release's current-https file on GitHub)")
	flag.StringVar(&o.out, "out", "dist/db", "output directory")
	flag.StringVar(&o.model, "model", "", "GGUF embedding model file (required unless -keyword-only)")
	flag.StringVar(&o.modelID, "model-id", defaultModelID, "model ID recorded in the database")
	flag.StringVar(&o.modelURL, "model-url", defaultModelURL, "where clients download the model")
	flag.StringVar(&o.sha, "model-sha256", defaultModelSHA256, "expected SHA-256 of -model")
	flag.IntVar(&o.dims, "dims", defaultDims, "embedding dimensions")
	flag.StringVar(&o.libDir, "lib-dir", filepath.Join(".cache", "llama.cpp"), "llama.cpp library directory")
	flag.StringVar(&o.device, "device", "auto", "llama.cpp backend: auto, cpu, metal, cuda, vulkan, rocm")
	flag.BoolVar(&o.keywordOnly, "keyword-only", false, "build without vectors")
	flag.Parse()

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
	if err := writeManifest(dir, rel); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "wrote %s (%d bytes compressed, sha256 %s)\n", rel.Path, rel.Bytes, rel.SHA256)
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
	ko := kronk.Options{
		LibDir: o.libDir, ModelPath: o.model, Processor: o.device,
		Model: embed.Model{ID: o.modelID, SHA256: got, Dims: o.dims},
	}
	if _, err := kronk.Install(ctx, ko); err != nil {
		return nil, err
	}
	return kronk.New(ctx, ko)
}

func read(ctx context.Context, src string) ([]byte, error) {
	if !strings.HasPrefix(src, "https://") && !strings.HasPrefix(src, "http://") {
		b, err := os.ReadFile(src)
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
	zPath := dbPath + ".zst"
	out, err := os.Create(zPath)
	if err != nil {
		return schemadb.Release{}, fmt.Errorf("create %s: %w", zPath, err)
	}
	defer func() { _ = out.Close() }()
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
		return schemadb.Release{}, fmt.Errorf("stat %s: %w", zPath, err)
	}
	return schemadb.Release{
		SchemaOrgVersion: version, Path: filepath.Base(zPath), SHA256: hex.EncodeToString(h.Sum(nil)),
		Bytes: st.Size(), BuiltAt: builtAt.UTC().Format(time.RFC3339),
	}, nil
}

// writeManifest adds or replaces rel in dir's manifest and makes it latest
// when it is the newest version.
func writeManifest(dir string, rel schemadb.Release) error {
	path := filepath.Join(dir, schemadb.ManifestName)
	man := schemadb.Manifest{Format: schemadb.FormatVersion}
	if b, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(b, &man); err != nil {
			return fmt.Errorf("read %s: %w", path, err)
		}
	}
	kept := []schemadb.Release{rel}
	for _, r := range man.Databases {
		if r.SchemaOrgVersion != rel.SchemaOrgVersion {
			kept = append(kept, r)
		}
	}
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
