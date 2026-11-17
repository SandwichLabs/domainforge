// Package openai embeds text through an OpenAI-compatible embeddings
// endpoint: POST {base}/embeddings. llama-server (--embeddings), Ollama
// (/v1) and Workers AI (/ai/v1) all serve it, so DomainForge links no model
// runtime; the user runs the server.
//
// The package is plain Go over net/http and builds for js.
//
// The server cannot prove which model it runs, so Model() reports the model
// the caller wants. schemadb checks the vectors themselves against the
// database before trusting them.
package openai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/SandwichLabs/domainforge/internal/embed"
)

// DefaultBatch is how many texts go in one request.
const DefaultBatch = 32

// Options configure a Client.
type Options struct {
	// BaseURL is the API root that /embeddings is appended to, e.g.
	// http://127.0.0.1:8080/v1 for llama-server.
	BaseURL string
	// RequestModel is the "model" field sent to the server. llama-server
	// ignores it; Ollama and Workers AI need their own name for the model.
	// Empty sends Model.ID.
	RequestModel string
	// APIKey, when set, is sent as a bearer token.
	APIKey string
	// Model is the model the vectors must come from; its Dims is enforced.
	Model embed.Model
	// Batch caps texts per request; zero means DefaultBatch.
	Batch int
	// HTTP is the client to use; nil means one with Timeout.
	HTTP *http.Client
	// Timeout applies when HTTP is nil; zero means 30 seconds.
	Timeout time.Duration
	// UserAgent is sent with each request.
	UserAgent string
}

// Client is an embed.Embedder over HTTP. It is safe for concurrent use.
type Client struct {
	o        Options
	endpoint string
}

var _ embed.Embedder = (*Client)(nil)

// ErrUnreachable wraps transport failures: no server listening, DNS, TLS,
// timeouts. Anything else is the server answering badly.
var ErrUnreachable = errors.New("embedding server unreachable")

// New validates the options. It does not contact the server.
func New(o Options) (*Client, error) {
	u, err := url.Parse(strings.TrimSpace(o.BaseURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("embedding server URL %q must be an http or https URL", o.BaseURL)
	}
	if o.Model.Dims <= 0 {
		return nil, errors.New("embedding model dimensions not set")
	}
	if o.Batch <= 0 {
		o.Batch = DefaultBatch
	}
	if o.HTTP == nil {
		t := o.Timeout
		if t == 0 {
			t = 30 * time.Second
		}
		o.HTTP = &http.Client{Timeout: t}
	}
	return &Client{o: o, endpoint: strings.TrimRight(u.String(), "/") + "/embeddings"}, nil
}

// Model implements embed.Embedder.
func (c *Client) Model() embed.Model { return c.o.Model }

// Close implements embed.Embedder; there is nothing to release.
func (c *Client) Close() error { return nil }

// Embed implements embed.Embedder. Texts must already carry the prompt
// format (embed.Query, embed.Document). Vectors come back unit length.
func (c *Client) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	out := make([][]float32, 0, len(texts))
	for chunk := range slices.Chunk(texts, c.o.Batch) {
		vecs, err := c.post(ctx, chunk)
		if err != nil {
			return nil, err
		}
		out = append(out, vecs...)
	}
	return out, nil
}

type request struct {
	Model string   `json:"model"`
	Input []string `json:"input"`
}

type response struct {
	Data []struct {
		Index     int       `json:"index"`
		Embedding []float32 `json:"embedding"`
	} `json:"data"`
}

func (c *Client) post(ctx context.Context, texts []string) ([][]float32, error) {
	model := c.o.RequestModel
	if model == "" {
		model = c.o.Model.ID
	}
	body, err := json.Marshal(request{Model: model, Input: texts})
	if err != nil {
		return nil, fmt.Errorf("encode embeddings request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("embeddings request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if c.o.UserAgent != "" {
		req.Header.Set("User-Agent", c.o.UserAgent)
	}
	if c.o.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.o.APIKey)
	}
	resp, err := c.o.HTTP.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w at %s: %w", ErrUnreachable, c.endpoint, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return nil, fmt.Errorf("%w at %s: read response: %w", ErrUnreachable, c.endpoint, err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("embedding server %s returned %s: %s", c.endpoint, resp.Status, snippet(raw))
	}
	var r response
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, fmt.Errorf("embedding server %s: bad response: %w", c.endpoint, err)
	}
	if len(r.Data) != len(texts) {
		return nil, fmt.Errorf("embedding server %s returned %d vectors for %d texts", c.endpoint, len(r.Data), len(texts))
	}
	vecs := make([][]float32, len(texts))
	for _, d := range r.Data {
		if d.Index < 0 || d.Index >= len(texts) || vecs[d.Index] != nil {
			return nil, fmt.Errorf("embedding server %s returned a bad index %d", c.endpoint, d.Index)
		}
		if len(d.Embedding) != c.o.Model.Dims {
			return nil, fmt.Errorf("embedding server %s returned %d dimensions, want %d (is it serving %s?)",
				c.endpoint, len(d.Embedding), c.o.Model.Dims, c.o.Model.ID)
		}
		embed.Normalize(d.Embedding)
		vecs[d.Index] = d.Embedding
	}
	return vecs, nil
}

// snippet is the start of an error body, on one line.
func snippet(b []byte) string {
	s := strings.Join(strings.Fields(string(b)), " ")
	if len(s) > 300 {
		s = s[:300] + "…"
	}
	return s
}
