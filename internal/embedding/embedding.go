// Package embedding is the text-embedding seam: tools/dbbuild embeds schema.org
// terms with it, and schema search embeds queries with the same model.
//
// The prompt formats here are part of the database contract. The database
// stores them in its meta table, and every embedder (an OpenAI-compatible
// server through internal/embedding/openai) must use them, or rankings will not
// match.
package embedding

import (
	"context"
	"math"
	"strings"
)

// Prompt formats from the EmbeddingGemma 2 model card (the SearchQuery and
// titled-Document prompts).
const (
	QueryFormat    = "task: search result | query: {query}"
	DocumentFormat = "title: {title} | text: {text}"
)

// Query formats a search query for embedding.
func Query(q string) string {
	return strings.Replace(QueryFormat, "{query}", q, 1)
}

// Document formats a titled document for embedding.
func Document(title, text string) string {
	return strings.NewReplacer("{title}", title, "{text}", text).Replace(DocumentFormat)
}

// Model identifies the model that produced a set of vectors. Vectors from
// different models or dimensions are not comparable.
type Model struct {
	ID     string `json:"id"`     // e.g. "ggml-org/embeddinggemma-2-GGUF:Q8_0"
	SHA256 string `json:"sha256"` // of the GGUF file
	Dims   int    `json:"dims"`
}

// Embedder turns already-formatted texts into vectors, one per text, each
// of Model().Dims length.
type Embedder interface {
	Embed(ctx context.Context, texts []string) ([][]float32, error)
	Model() Model
	Close() error
}

// Normalize scales v to unit length in place, so cosine similarity is a dot
// product. A zero vector is left unchanged.
func Normalize(v []float32) {
	var sum float64
	for _, x := range v {
		sum += float64(x) * float64(x)
	}
	if sum == 0 {
		return
	}
	inv := float32(1 / math.Sqrt(sum))
	for i := range v {
		v[i] *= inv
	}
}

// Dot is the dot product of two equal-length vectors.
func Dot(a, b []float32) float32 {
	var s float32
	for i := range a {
		s += a[i] * b[i]
	}
	return s
}
