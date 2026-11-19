//go:build !js

// Package playground is domainforge serve: the browser playground's page,
// its wasm bundle and the read-only schema API (internal/schemaapi) on a
// loopback address. It stands in for a hosted deployment, so moving the
// playground to a host later is a host swap. CLAUDE.md (Browser playground)
// has the rules.
package playground

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/web"
)

// DefaultAddr is where serve listens unless --addr says otherwise.
const DefaultAddr = "127.0.0.1:8765"

// Build output served from the assets directory, and nothing else from it.
const (
	WasmFile     = "domainforge.wasm"
	WasmExecFile = "wasm_exec.js"
)

// CSP is the page's Content-Security-Policy: everything from this origin,
// wasm compilation, and the two Google Fonts hosts (the design's faces; the
// page falls back to system fonts without them).
const CSP = "default-src 'self'; script-src 'self' 'wasm-unsafe-eval'; worker-src 'self'; connect-src 'self'; " +
	"style-src 'self' https://fonts.googleapis.com; font-src https://fonts.gstatic.com; img-src 'self' data:; " +
	"frame-ancestors 'none'; base-uri 'none'; form-action 'none'"

// Options configures a Server.
type Options struct {
	Addr        string
	AllowRemote bool
	// Assets is the directory holding WasmFile and WasmExecFile.
	Assets string
	// API serves /api/schema/* (schemaapi.Handler), mounted with the
	// prefix stripped.
	API http.Handler
	Log *slog.Logger
}

// CheckAddr refuses an address that is not loopback (an empty host, an
// unspecified address, a LAN address or a name other than localhost)
// unless allowRemote is set.
func CheckAddr(addr string, allowRemote bool) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return contract.Fail(contract.ExitUsage, "serve.bad_addr",
			fmt.Sprintf("--addr %q is not host:port", addr), "domainforge serve --addr "+DefaultAddr)
	}
	if allowRemote || isLoopback(host) {
		return nil
	}
	return contract.Fail(contract.ExitUsage, "serve.not_loopback",
		fmt.Sprintf("--addr %q is reachable from other machines; the playground serves loopback only", addr),
		"domainforge serve --addr "+DefaultAddr+" (or --allow-remote, over plain http, where the page has no browser storage)")
}

func isLoopback(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// Handler is the playground's routes, with the security headers and, for
// a loopback server, the Host check (a page on another site cannot reach
// it by rebinding a name to 127.0.0.1).
func Handler(o Options) http.Handler {
	mux := http.NewServeMux()
	if o.API != nil {
		mux.Handle("/api/schema/", http.StripPrefix("/api/schema", o.API))
	}
	mux.HandleFunc("GET /"+WasmFile, func(w http.ResponseWriter, r *http.Request) { serveAsset(w, r, o.Assets, WasmFile) })
	mux.HandleFunc("GET /"+WasmExecFile, func(w http.ResponseWriter, r *http.Request) { serveAsset(w, r, o.Assets, WasmExecFile) })
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) { servePage(w, r, "index.html") })
	mux.HandleFunc("GET /{file}", func(w http.ResponseWriter, r *http.Request) { servePage(w, r, r.PathValue("file")) })
	return headers(o.AllowRemote, mux)
}

func headers(allowRemote bool, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", CSP)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		if !allowRemote {
			host, _, err := net.SplitHostPort(r.Host)
			if err != nil {
				host = r.Host
			}
			if !isLoopback(strings.Trim(host, "[]")) {
				http.Error(w, "the playground answers to localhost only", http.StatusMisdirectedRequest)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// servePage serves one embedded file; there is no directory listing.
func servePage(w http.ResponseWriter, r *http.Request, name string) {
	data, err := fs.ReadFile(web.FS, name)
	if err != nil || name == "web.go" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", contentType(name))
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeContent(w, r, name, time.Time{}, strings.NewReader(string(data)))
}

// serveAsset serves a build output file from dir.
func serveAsset(w http.ResponseWriter, r *http.Request, dir, name string) {
	f, err := os.Open(filepath.Join(dir, name))
	if err != nil {
		http.Error(w, name+" is missing from "+dir+": run task web:build", http.StatusNotFound)
		return
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", contentType(name))
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeContent(w, r, name, st.ModTime(), f)
}

func contentType(name string) string {
	switch path.Ext(name) {
	case ".wasm":
		return "application/wasm"
	case ".js":
		return "text/javascript; charset=utf-8"
	case ".html":
		return "text/html; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	}
	if t := mime.TypeByExtension(path.Ext(name)); t != "" {
		return t
	}
	return "application/octet-stream"
}

// Serve listens on o.Addr (after CheckAddr), calls ready with the URL
// once it is listening, and serves until ctx is done.
func Serve(ctx context.Context, o Options, ready func(url string)) error {
	if err := CheckAddr(o.Addr, o.AllowRemote); err != nil {
		return err
	}
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", o.Addr)
	if err != nil {
		return contract.Fail(contract.ExitUnavailable, "serve.listen",
			"cannot listen on "+o.Addr+": "+err.Error(), "domainforge serve --addr 127.0.0.1:0")
	}
	srv := &http.Server{
		Handler:           Handler(o),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	if o.Log != nil {
		srv.ErrorLog = slog.NewLogLogger(o.Log.Handler(), slog.LevelWarn)
	}
	ready("http://" + ln.Addr().String() + "/")
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	select {
	case err := <-done:
		return fmt.Errorf("serve: %w", err)
	case <-ctx.Done():
	}
	shut, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(shut); err != nil {
		return fmt.Errorf("shut down: %w", err)
	}
	if err := <-done; err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("serve: %w", err)
	}
	return nil
}
