// Package embeddingtest holds the tests' embedder, Fake: a test double,
// never used outside tests.
package embeddingtest

import (
	"context"
	"hash/fnv"
	"strings"
	"unicode"

	"github.com/SandwichLabs/domainforge/internal/embedding"
)

// Fake is a deterministic bag-of-words embedder for tests: texts that share
// words get similar vectors. It needs no model, so tests and CI can exercise
// semantic search and rank fusion without a 300 MB download.
type Fake struct {
	Dims int // default 64
	// ModelID defaults to "fake"; set it to simulate a model mismatch.
	ModelID string
}

// Embed implements embedding.Embedder.
func (f Fake) Embed(_ context.Context, texts []string) ([][]float32, error) {
	dims := f.dims()
	out := make([][]float32, len(texts))
	for i, t := range texts {
		v := make([]float32, dims)
		for _, w := range words(t) {
			h := fnv.New32a()
			_, _ = h.Write([]byte(w))
			v[h.Sum32()%uint32(dims)]++
		}
		embedding.Normalize(v)
		out[i] = v
	}
	return out, nil
}

// Model implements embedding.Embedder.
func (f Fake) Model() embedding.Model {
	id := f.ModelID
	if id == "" {
		id = "fake"
	}
	return embedding.Model{ID: id, SHA256: "fake", Dims: f.dims()}
}

// Close implements embedding.Embedder.
func (Fake) Close() error { return nil }

func (f Fake) dims() int {
	if f.Dims <= 0 {
		return 64
	}
	return f.Dims
}

// prompt words are dropped so they do not dominate the fake similarity.
var promptWords = map[string]bool{"task": true, "search": true, "result": true, "query": true, "title": true, "text": true, "none": true}

func words(s string) []string {
	var out []string
	for _, w := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		if len(w) > 2 && !promptWords[w] {
			out = append(out, strings.TrimSuffix(w, "s"))
		}
	}
	return out
}
