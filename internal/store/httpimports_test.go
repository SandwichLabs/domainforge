//go:build !js

package store_test

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/filesapi"
	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/store"
)

// Stamps lists at most model.MaxImports imports (the page's stamp check,
// web/disk.js, asks no more), in code point order (Go's string order;
// disk.js's byCodePoint, not JavaScript's UTF-16 order): a path with an
// astral character sorts after one with U+E000–U+FFFF.
func TestHTTPImports_StampsCapAndOrder(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set(filesapi.ExitHeader, "3")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"ok":false,"data":null,"problems":[{"code":"import.not_found","severity":"error","message":"not there"}],"next":[]}`))
	}))
	t.Cleanup(srv.Close)
	h := &store.HTTPImports{Base: srv.URL, Token: "t"}
	dir := store.DiskPrefix + "0123456789abcdef"
	var paths []string
	mixed := []string{"../a\U0001F600", "../a\uE000", "../a\U00010000", "../a\uFFFD", "../az", "../a\u00e9"}
	paths = append(paths, mixed...)
	for i := len(paths); i < model.MaxImports+6; i++ {
		paths = append(paths, "../p"+strconv.Itoa(i))
	}
	for _, p := range paths {
		_, err := h.Open(dir, p)
		require.Error(t, err)
	}
	lines := strings.Split(strings.TrimPrefix(h.Stamps(), "\n"), "\n")
	require.Len(t, lines, model.MaxImports)
	var got []string
	for _, l := range lines {
		p, st, ok := strings.Cut(l, "\t")
		require.True(t, ok)
		assert.Equal(t, "!import.not_found", st)
		got = append(got, p)
	}
	slices.Sort(paths)
	assert.Equal(t, paths[:model.MaxImports], got)
	assert.Equal(t, []string{"../az", "../a\u00e9", "../a\uE000", "../a\uFFFD", "../a\U00010000", "../a\U0001F600"}, got[:6], "code point order")
}
