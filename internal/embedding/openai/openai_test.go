package openai

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/embedding"
)

var model = embedding.Model{ID: "test/model", Dims: 2}

// server answers like llama-server, but in reverse index order, which the
// client must undo.
func server(t *testing.T, handle func(w http.ResponseWriter, req request)) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/embeddings", r.URL.Path)
		assert.Equal(t, http.MethodPost, r.Method)
		var req request
		require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		handle(w, req)
	}))
	t.Cleanup(s.Close)
	return s
}

func reply(w http.ResponseWriter, vecs [][]float32) {
	type item struct {
		Index     int       `json:"index"`
		Embedding []float32 `json:"embedding"`
	}
	var data []item
	for i := len(vecs) - 1; i >= 0; i-- {
		data = append(data, item{i, vecs[i]})
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": data})
}

func TestEmbedBatchesOrdersAndNormalizes(t *testing.T) {
	var calls []request
	s := server(t, func(w http.ResponseWriter, req request) {
		calls = append(calls, req)
		vecs := make([][]float32, len(req.Input))
		for i := range vecs {
			vecs[i] = []float32{3, float32(len(req.Input[i]))}
		}
		reply(w, vecs)
	})
	c, err := New(Options{BaseURL: s.URL + "/v1/", Model: model, Batch: 2})
	require.NoError(t, err)

	got, err := c.Embed(context.Background(), []string{"a", "bbbb", "c"})
	require.NoError(t, err)
	require.Len(t, calls, 2, "three texts in batches of two")
	assert.Equal(t, "test/model", calls[0].Model, "the model ID is sent when no request model is set")
	assert.Equal(t, []string{"c"}, calls[1].Input)
	require.Len(t, got, 3)
	assert.InDelta(t, 0.6, got[1][0], 1e-6, "vector for bbbb is (3,4) normalized")
	assert.InDelta(t, 0.8, got[1][1], 1e-6)
	assert.InDelta(t, float32(1), embedding.Dot(got[0], got[0]), 1e-6)
}

func TestEmbedSendsKeyAndRequestModel(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer secret", r.Header.Get("Authorization"))
		var req request
		require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		assert.Equal(t, "embeddinggemma2", req.Model)
		reply(w, [][]float32{{1, 0}})
	}))
	t.Cleanup(s.Close)
	c, err := New(Options{BaseURL: s.URL, Model: model, APIKey: "secret", RequestModel: "embeddinggemma2"})
	require.NoError(t, err)
	_, err = c.Embed(context.Background(), []string{"x"})
	require.NoError(t, err)
}

func TestEmbedErrors(t *testing.T) {
	cases := map[string]struct {
		handle func(w http.ResponseWriter, req request)
		want   string
	}{
		"wrong dims": {func(w http.ResponseWriter, _ request) { reply(w, [][]float32{{1, 2, 3}}) }, "returned 3 dimensions, want 2"},
		"too few":    {func(w http.ResponseWriter, _ request) { reply(w, nil) }, "returned 0 vectors for 1 texts"},
		"status": {func(w http.ResponseWriter, _ request) {
			http.Error(w, `{"error":"model not found"}`, http.StatusNotFound)
		}, `404 Not Found: {"error":"model not found"}`},
		"not json": {func(w http.ResponseWriter, _ request) { _, _ = w.Write([]byte("<html>")) }, "bad response"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			c, err := New(Options{BaseURL: server(t, tc.handle).URL + "/v1", Model: model})
			require.NoError(t, err)
			_, err = c.Embed(context.Background(), []string{"x"})
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
			assert.False(t, errors.Is(err, ErrUnreachable))
		})
	}
}

func TestEmbedUnreachable(t *testing.T) {
	s := httptest.NewServer(http.NotFoundHandler())
	url := s.URL
	s.Close()
	c, err := New(Options{BaseURL: url, Model: model})
	require.NoError(t, err)
	_, err = c.Embed(context.Background(), []string{"x"})
	assert.ErrorIs(t, err, ErrUnreachable)
}

func TestNewValidates(t *testing.T) {
	for _, u := range []string{"", "localhost:8080", "ftp://x/v1"} {
		_, err := New(Options{BaseURL: u, Model: model})
		assert.Error(t, err, u)
	}
	_, err := New(Options{BaseURL: "http://x/v1"})
	assert.Error(t, err, "dims are required")
}

func TestSecretsStayOutOfErrorsAndPlainHTTP(t *testing.T) {
	_, err := New(Options{BaseURL: "http://gpu.example:8080/v1", Model: model, APIKey: "k"})
	require.Error(t, err, "a key never goes over plain http to another host")
	_, err = New(Options{BaseURL: "http://127.0.0.1:8080/v1", Model: model, APIKey: "k"})
	require.NoError(t, err)

	c, err := New(Options{BaseURL: "http://user:hunter2@127.0.0.1:1/client/v4/accounts/abc123/ai/v1", Model: model})
	require.NoError(t, err)
	_, err = c.Embed(context.Background(), []string{"x"})
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "hunter2")
	assert.NotContains(t, err.Error(), "abc123")
	assert.Contains(t, err.Error(), "http://127.0.0.1:1")
}
