//go:build !js

package playground

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/filesapi"
)

func TestCheckAddr_RefusesNonLoopback(t *testing.T) {
	for _, addr := range []string{"127.0.0.1:8765", "127.0.0.1:0", "localhost:8765", "LOCALHOST:1", "[::1]:8765", "127.1.2.3:80"} {
		assert.NoError(t, CheckAddr(addr, false), addr)
	}
	for _, addr := range []string{":8765", "0.0.0.0:8765", "[::]:8765", "192.168.1.10:8765", "10.0.0.1:80", "example.com:80", "localhost.example.com:80"} {
		err := CheckAddr(addr, false)
		require.Error(t, err, addr)
		assert.Equal(t, "serve.not_loopback", contract.ProblemsOf(err)[0].Code, addr)
		assert.Equal(t, contract.ExitUsage, contract.ExitCode(err))
		assert.NoError(t, CheckAddr(addr, true), "--allow-remote: %s", addr)
	}
	for _, addr := range []string{"8765", "127.0.0.1", ""} {
		assert.Equal(t, "serve.bad_addr", contract.ProblemsOf(CheckAddr(addr, false))[0].Code, addr)
	}
}

func get(t *testing.T, h http.Handler, target, host string) *http.Response {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.Host = host
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Result()
}

func TestHandler_ServesThePageAndTheBuildOutputOnly(t *testing.T) {
	assets := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(assets, WasmFile), []byte("\x00asm"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(assets, WasmExecFile), []byte("// go"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(assets, "secret.txt"), []byte("no"), 0o644))
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "api:"+r.URL.Path) })
	h := Handler(Options{Assets: assets, API: api})
	const host = "127.0.0.1:8765"
	for path, ctype := range map[string]string{
		"/":               "text/html; charset=utf-8",
		"/index.html":     "text/html; charset=utf-8",
		"/app.js":         "text/javascript; charset=utf-8",
		"/worker.js":      "text/javascript; charset=utf-8",
		"/worker-lock.js": "text/javascript; charset=utf-8",
		"/style.css":      "text/css; charset=utf-8",
		"/" + WasmFile:    "application/wasm",
		"/wasm_exec.js":   "text/javascript; charset=utf-8",
	} {
		resp := get(t, h, path, host)
		assert.Equal(t, http.StatusOK, resp.StatusCode, path)
		assert.Equal(t, ctype, resp.Header.Get("Content-Type"), path)
		assert.Equal(t, CSP, resp.Header.Get("Content-Security-Policy"), path)
		assert.Equal(t, "nosniff", resp.Header.Get("X-Content-Type-Options"), path)
		assert.Empty(t, resp.Header.Get("Access-Control-Allow-Origin"), path)
	}
	for _, path := range []string{"/secret.txt", "/web.go", "/nope.js", "/../go.mod", "/assets/" + WasmFile} {
		assert.Contains(t, []int{http.StatusNotFound, http.StatusTemporaryRedirect}, get(t, h, path, host).StatusCode, path)
	}
	resp := get(t, h, "/api/schema/search?q=x", host)
	body, _ := io.ReadAll(resp.Body)
	assert.Equal(t, "api:/search", string(body), "the API is mounted with its prefix stripped")

	var logs bytes.Buffer
	dir := filepath.Join(assets, "nope")
	missing := Handler(Options{Assets: dir, Log: slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelError}))})
	resp = get(t, missing, "/"+WasmFile, host)
	body, _ = io.ReadAll(resp.Body)
	assert.Equal(t, http.StatusNotFound, resp.StatusCode)
	assert.Contains(t, string(body), "task web:build")
	assert.NotContains(t, string(body), assets, "the server's directory is not in the response")
	assert.Contains(t, logs.String(), `"level":"ERROR"`)
	assert.Contains(t, logs.String(), dir, "the log names it")
}

// A loopback server answers only to loopback names: a page on another site
// cannot reach it by pointing its own name at 127.0.0.1.
func TestHandler_ChecksTheHost(t *testing.T) {
	h := Handler(Options{Assets: t.TempDir()})
	for _, host := range []string{"127.0.0.1:8765", "localhost:8765", "[::1]:8765", "localhost"} {
		assert.Equal(t, http.StatusOK, get(t, h, "/", host).StatusCode, host)
	}
	for _, host := range []string{"evil.example:8765", "192.168.1.2:8765", "127.0.0.1.evil.example"} {
		assert.Equal(t, http.StatusMisdirectedRequest, get(t, h, "/", host).StatusCode, host)
	}
	remote := Handler(Options{Assets: t.TempDir(), AllowRemote: true})
	assert.Equal(t, http.StatusOK, get(t, remote, "/", "192.168.1.2:8765").StatusCode)
}

func TestServe_PrintsTheBoundAddressAndStops(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	urls := make(chan string, 1)
	done := make(chan error, 1)
	go func() {
		done <- Serve(ctx, Options{Addr: "127.0.0.1:0", Assets: t.TempDir()}, func(u string) { urls <- u })
	}()
	var u string
	select {
	case u = <-urls:
	case <-time.After(5 * time.Second):
		t.Fatal("no URL")
	}
	require.True(t, strings.HasPrefix(u, "http://127.0.0.1:"), u)
	assert.NotEqual(t, "http://127.0.0.1:0/", u)
	resp, err := http.Get(u)
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	cancel()
	require.NoError(t, <-done)

	err = Serve(context.Background(), Options{Addr: "0.0.0.0:0"}, func(string) { t.Fatal("must not listen") })
	assert.Equal(t, "serve.not_loopback", contract.ProblemsOf(err)[0].Code)
}

// serveUntil runs Serve until the test ends and returns its URL.
func serveUntil(t *testing.T, o Options) string {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	urls := make(chan string, 1)
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, o, func(u string) { urls <- u }) }()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	select {
	case u := <-urls:
		return u
	case err := <-done:
		t.Fatalf("serve: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("no URL")
	}
	return ""
}

func status(t *testing.T, u, host string) int {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, u, nil)
	require.NoError(t, err)
	req.Host = host
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	_ = resp.Body.Close()
	return resp.StatusCode
}

// --allow-remote warns, and a loopback bind keeps the Host check, decided
// from the address bound rather than the one asked for.
func TestServe_AllowRemote(t *testing.T) {
	var warn bytes.Buffer
	u := serveUntil(t, Options{Addr: "localhost:0", AllowRemote: true, Assets: t.TempDir(), Warn: &warn})
	assert.Contains(t, warn.String(), "no authentication")
	assert.Contains(t, warn.String(), "plain http")
	assert.Contains(t, warn.String(), "secure context")
	assert.Equal(t, http.StatusOK, status(t, u, strings.TrimSuffix(strings.TrimPrefix(u, "http://"), "/")))
	assert.Equal(t, http.StatusMisdirectedRequest, status(t, u, "evil.example"), "a loopback bind keeps the Host check")

	// An unspecified bind prints a URL that works here and says where it
	// listens; other machines' Host names are answered.
	var all bytes.Buffer
	u = serveUntil(t, Options{Addr: "0.0.0.0:0", AllowRemote: true, Assets: t.TempDir(), Warn: &all})
	require.True(t, strings.HasPrefix(u, "http://127.0.0.1:"), u)
	assert.Contains(t, all.String(), "all interfaces")
	assert.Equal(t, http.StatusOK, status(t, u, "192.168.1.2:8765"))
}

// With --project, the URL carries the launch's token in its fragment and
// /api/files/ is mounted; without, neither.
func TestServe_FilesAndToken(t *testing.T) {
	files := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "files:"+r.URL.Path) })
	u := serveUntil(t, Options{Addr: "127.0.0.1:0", Assets: t.TempDir(), Files: files, Token: "tok_EN"})
	base, frag, ok := strings.Cut(u, "#")
	require.True(t, ok, u)
	assert.Equal(t, "t=tok_EN", frag)
	resp, err := http.Get(base + "api/files/abc/tree")
	require.NoError(t, err)
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	assert.Equal(t, "files:/abc/tree", string(body))

	plain := serveUntil(t, Options{Addr: "127.0.0.1:0", Assets: t.TempDir()})
	assert.NotContains(t, plain, "#")
	resp, err = http.Get(plain + "api/files/")
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusNotFound, resp.StatusCode)
}

// Through the playground's whole handler (serve --project always checks
// the Host: --allow-remote is refused with it), a rebound Host gets the
// playground's plain-text 421 before the files API sees the request; the
// files API's own 403 envelope is the check behind it.
func TestHandler_FilesBehindTheHostCheck(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "domainforge.yaml"), []byte("project:\n  name: Shop\n"), 0o644))
	ps, err := filesapi.OpenProjects([]string{dir}, filesapi.Roots{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = ps[0].Close() })
	files, err := filesapi.Handler(ps, "tok", nil)
	require.NoError(t, err)
	get := func(h http.Handler, host string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "http://"+host+"/api/files/"+ps[0].ID+"/tree", nil)
		req.Header.Set(filesapi.TokenHeader, "tok")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	full := handler(Options{Files: files}, true)
	rec := get(full, "evil.example")
	assert.Equal(t, http.StatusMisdirectedRequest, rec.Code)
	assert.True(t, strings.HasPrefix(rec.Header().Get("Content-Type"), "text/plain"), rec.Header().Get("Content-Type"))
	assert.Empty(t, rec.Header().Get(filesapi.ExitHeader), "the files API never saw it")
	assert.Equal(t, http.StatusOK, get(full, "127.0.0.1:8765").Code)

	rec = get(handler(Options{Files: files}, false), "evil.example")
	assert.Equal(t, http.StatusForbidden, rec.Code, "without the playground's check, the files API's own")
	assert.Contains(t, rec.Body.String(), `"api.forbidden"`)
}
