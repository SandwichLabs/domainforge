// Command kronk-spike answers the phase 0 questions about in-process query
// embedding through Kronk, before anything in DomainForge depends on it:
//
//   - does it run, cgo-free, on Linux and macOS?
//   - how long do the native library download, Init and model load take?
//   - what does one query embedding cost?
//   - how much does linking Kronk add to the binary?
//
// It lives in its own module so Kronk's dependency tree never reaches the
// main module or the wasm build. See README.md for how to run it and where
// results go.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"time"

	"github.com/ardanlabs/kronk/sdk/kronk"
	"github.com/ardanlabs/kronk/sdk/kronk/model"
	"github.com/ardanlabs/kronk/sdk/tools/libs"
)

// Defaults follow the original EmbeddingGemma prompt format. Whether
// EmbeddingGemma 2 uses the same prefixes is unverified: check its model card
// and pass -query-prefix / -doc-prefix if it differs. Workers AI must use the
// same prefixes and dimensions, or local and hosted rankings will not match.
const (
	defaultQueryPrefix = "task: search result | query: "
	defaultDocPrefix   = "title: none | text: "
)

type results struct {
	Platform      string        `json:"platform"`
	GoVersion     string        `json:"go_version"`
	KronkVersion  string        `json:"kronk_version"`
	LlamaLibs     string        `json:"llama_libs"`
	BinaryBytes   int64         `json:"binary_bytes"`
	Model         string        `json:"model"`
	ModelBytes    int64         `json:"model_bytes"`
	Dims          int           `json:"dims"`
	QueryPrefix   string        `json:"query_prefix"`
	LibDownloadMS float64       `json:"lib_download_ms"`
	InitMS        float64       `json:"init_ms"`
	LoadMS        float64       `json:"load_ms"`
	FirstQueryMS  float64       `json:"first_query_ms"`
	QueryP50MS    float64       `json:"query_p50_ms"`
	QueryP95MS    float64       `json:"query_p95_ms"`
	DocBatchMS    float64       `json:"doc_batch_ms"`
	Rankings      []ranking     `json:"rankings"`
	Errors        []string      `json:"errors,omitempty"`
	Queries       int           `json:"queries"`
	Runs          int           `json:"runs"`
	Elapsed       time.Duration `json:"-"`
}

type ranking struct {
	Query string   `json:"query"`
	Top   []string `json:"top"`
}

func main() {
	modelPath := flag.String("model", "", "path to an EmbeddingGemma 2 GGUF file (required)")
	libDir := flag.String("lib-dir", ".cache/libs", "where Kronk installs llama.cpp")
	dims := flag.Int("dims", 768, "embedding dimensions (Matryoshka truncation)")
	runs := flag.Int("runs", 5, "times to embed each query, for latency percentiles")
	queryPrefix := flag.String("query-prefix", defaultQueryPrefix, "prefix added to every query")
	docPrefix := flag.String("doc-prefix", defaultDocPrefix, "prefix added to every document")
	out := flag.String("out", "", "write results JSON here as well as stdout")
	flag.Parse()

	if *modelPath == "" {
		fmt.Fprintln(os.Stderr, "kronk-spike: -model is required (see README.md)")
		os.Exit(2)
	}
	res, err := run(context.Background(), *modelPath, *libDir, *dims, *runs, *queryPrefix, *docPrefix)
	if err != nil {
		res.Errors = append(res.Errors, err.Error())
	}
	b, _ := json.MarshalIndent(res, "", "  ")
	fmt.Println(string(b))
	if *out != "" {
		if werr := os.WriteFile(*out, append(b, '\n'), 0o644); werr != nil {
			fmt.Fprintln(os.Stderr, "kronk-spike: write results:", werr)
		}
	}
	if err != nil {
		os.Exit(1)
	}
}

func run(ctx context.Context, modelPath, libDir string, dims, runs int, qp, dp string) (results, error) {
	res := results{
		Platform:     runtime.GOOS + "/" + runtime.GOARCH,
		GoVersion:    runtime.Version(),
		KronkVersion: depVersion("github.com/ardanlabs/kronk"),
		Model:        filepath.Base(modelPath),
		Dims:         dims,
		QueryPrefix:  qp,
		Queries:      len(queries),
		Runs:         runs,
	}
	if exe, err := os.Executable(); err == nil {
		if st, err := os.Stat(exe); err == nil {
			res.BinaryBytes = st.Size()
		}
	}
	st, err := os.Stat(modelPath)
	if err != nil {
		return res, fmt.Errorf("model: %w", err)
	}
	res.ModelBytes = st.Size()

	logf := func(_ context.Context, msg string, args ...any) {
		fmt.Fprintln(os.Stderr, append([]any{"kronk:", msg}, args...)...)
	}

	t := time.Now()
	lib, err := libs.New(libs.WithBasePath(libDir))
	if err != nil {
		return res, fmt.Errorf("libs: %w", err)
	}
	tag, err := lib.Download(ctx, logf)
	if err != nil {
		return res, fmt.Errorf("download llama.cpp libraries: %w", err)
	}
	res.LibDownloadMS = ms(time.Since(t))
	res.LlamaLibs = fmt.Sprintf("%+v", tag)

	t = time.Now()
	if err := kronk.Init(kronk.WithLibPath(lib.LibsPath())); err != nil {
		return res, fmt.Errorf("kronk init: %w", err)
	}
	res.InitMS = ms(time.Since(t))

	t = time.Now()
	krn, err := kronk.New(model.WithModelFiles([]string{modelPath}))
	if err != nil {
		return res, fmt.Errorf("load model: %w", err)
	}
	res.LoadMS = ms(time.Since(t))
	defer func() { _ = krn.Unload(context.Background()) }()
	if !krn.ModelInfo().IsEmbedModel {
		return res, fmt.Errorf("%s is not an embedding model", res.Model)
	}
	return res, measure(ctx, krn, &res, dims, runs, qp, dp)
}

// measure embeds the corpus once as a batch, then each query alone, runs
// times, recording latencies and the top documents for each query.
func measure(ctx context.Context, krn *kronk.Kronk, res *results, dims, runs int, qp, dp string) error {
	embed := func(texts []string) ([][]float32, error) {
		resp, err := krn.Embeddings(ctx, model.D{"input": texts, "dimensions": dims})
		if err != nil {
			return nil, err
		}
		vs := make([][]float32, len(resp.Data))
		for _, d := range resp.Data {
			if len(d.Embedding) != dims {
				return nil, fmt.Errorf("got %d dimensions, want %d", len(d.Embedding), dims)
			}
			vs[d.Index] = d.Embedding
		}
		return vs, nil
	}

	// Documents: one batch, as tools/dbbuild will embed schema.org terms.
	docTexts := make([]string, len(docs))
	for i, d := range docs {
		docTexts[i] = dp + d.text
	}
	t := time.Now()
	docVecs, err := embed(docTexts)
	if err != nil {
		return fmt.Errorf("embed documents: %w", err)
	}
	res.DocBatchMS = ms(time.Since(t))

	// Queries: one at a time, as `domainforge schema search` will.
	var lat []float64
	for r := range runs {
		for _, q := range queries {
			t = time.Now()
			vs, err := embed([]string{qp + q})
			if err != nil {
				return fmt.Errorf("embed query %q: %w", q, err)
			}
			d := ms(time.Since(t))
			if r == 0 && len(lat) == 0 {
				res.FirstQueryMS = d
			}
			lat = append(lat, d)
			if r == 0 {
				res.Rankings = append(res.Rankings, ranking{Query: q, Top: top(vs[0], docVecs, 3)})
			}
		}
	}
	slices.Sort(lat)
	res.QueryP50MS = pct(lat, 0.50)
	res.QueryP95MS = pct(lat, 0.95)
	return nil
}

// top returns the IDs of the k documents closest to q by cosine similarity.
func top(q []float32, docVecs [][]float32, k int) []string {
	type scored struct {
		id    string
		score float64
	}
	s := make([]scored, len(docVecs))
	for i, v := range docVecs {
		s[i] = scored{docs[i].id, cosine(q, v)}
	}
	slices.SortFunc(s, func(a, b scored) int {
		switch {
		case a.score > b.score:
			return -1
		case a.score < b.score:
			return 1
		}
		return 0
	})
	ids := make([]string, 0, k)
	for _, x := range s[:min(k, len(s))] {
		ids = append(ids, fmt.Sprintf("%s (%.3f)", x.id, x.score))
	}
	return ids
}

func cosine(a, b []float32) float64 {
	var dot, na, nb float64
	for i := range a {
		dot += float64(a[i]) * float64(b[i])
		na += float64(a[i]) * float64(a[i])
		nb += float64(b[i]) * float64(b[i])
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / (math.Sqrt(na) * math.Sqrt(nb))
}

func pct(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	return sorted[int(math.Ceil(p*float64(len(sorted))))-1]
}

func ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

func depVersion(path string) string {
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, d := range bi.Deps {
			if d.Path == path {
				return d.Version
			}
		}
	}
	return "unknown"
}
