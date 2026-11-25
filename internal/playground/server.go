//go:build !js

// Package playground is domainforge serve: the browser playground's page,
// its wasm bundle and the read-only schema API (internal/schemaapi) on a
// loopback address. It stands in for a hosted deployment, so moving the
// playground to a host later is a host swap. docs/playground.md has
// the rules.
package playground

import (
	"context"
	"errors"
	"fmt"
	"io"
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

	"github.com/SandwichLabs/domainforge/internal/apiguard"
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
	// Files serves /api/files/* (filesapi.Handler, serve --project),
	// mounted with the prefix stripped; nil mounts nothing there.
	Files http.Handler
	// Token is the files API's launch token: the URL printed carries it
	// in its fragment (#t=<token>), never sent in a request.
	Token string
	Log   *slog.Logger
	// Warn receives what the operator must know (--allow-remote's
	// warning, where an unspecified address listens); nil discards it.
	Warn io.Writer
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

func isLoopback(host string) bool { return apiguard.IsLoopback(host) }

// handler is the playground's routes, with the security headers and, when
// hostCheck, the Host check (a page on another site cannot reach it by
// rebinding a name to 127.0.0.1). Serve decides the check from the address
// it bound.
func handler(o Options, hostCheck bool) http.Handler {
	mux := http.NewServeMux()
	if o.API != nil {
		mux.Handle("/api/schema/", http.StripPrefix("/api/schema", o.API))
	}
	if o.Files != nil {
		mux.Handle("/api/files/", http.StripPrefix("/api/files", o.Files))
	}
	mux.HandleFunc("GET /"+WasmFile, func(w http.ResponseWriter, r *http.Request) { serveAsset(w, r, o.Log, o.Assets, WasmFile) })
	mux.HandleFunc("GET /"+WasmExecFile, func(w http.ResponseWriter, r *http.Request) { serveAsset(w, r, o.Log, o.Assets, WasmExecFile) })
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) { servePage(w, r, "index.html") })
	mux.HandleFunc("GET /{file}", func(w http.ResponseWriter, r *http.Request) { servePage(w, r, r.PathValue("file")) })
	return headers(hostCheck, mux)
}

func headers(hostCheck bool, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", CSP)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		if hostCheck {
			if !apiguard.LoopbackHost(r.Host) {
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

// serveAsset serves a build output file from dir. A missing one is logged
// with the directory; the response does not name the server's paths.
func serveAsset(w http.ResponseWriter, r *http.Request, log *slog.Logger, dir, name string) {
	f, err := os.Open(filepath.Join(dir, name))
	if err != nil {
		if log != nil {
			log.Error("a playground asset is missing: run task web:build, or pass --assets", "file", name, "assets", dir, "error", err)
		}
		http.Error(w, name+" is missing on the server: run task web:build", http.StatusNotFound)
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
	// What was bound, not what was asked for, decides: a name may resolve
	// to anything.
	bound, _ := ln.Addr().(*net.TCPAddr)
	loopback := bound != nil && bound.IP.IsLoopback()
	if !loopback && !o.AllowRemote {
		_ = ln.Close()
		return contract.Fail(contract.ExitUsage, "serve.not_loopback",
			fmt.Sprintf("--addr %q bound %s, which is not a loopback address", o.Addr, ln.Addr()),
			"domainforge serve --addr "+DefaultAddr)
	}
	warn := o.Warn
	if warn == nil {
		warn = io.Discard
	}
	url := "http://" + ln.Addr().String() + "/"
	if o.AllowRemote {
		_, _ = fmt.Fprintln(warn, "warning: --allow-remote: the playground has no authentication and serves plain http, "+
			"so anyone who can reach this address can use it and its schema API. Browser storage (OPFS, Web Locks) needs a "+
			"secure context: opened from another machine over http, the page cannot keep projects.")
	}
	if bound != nil && bound.IP.IsUnspecified() {
		// Go reports 0.0.0.0 as [::] (dual stack): ask for the family
		// that was asked for.
		local := "127.0.0.1"
		if host, _, _ := net.SplitHostPort(o.Addr); strings.Contains(host, ":") {
			local = "::1"
		}
		url = "http://" + net.JoinHostPort(local, fmt.Sprint(bound.Port)) + "/"
		_, _ = fmt.Fprintf(warn, "listening on all interfaces, port %d: %s here, or this machine's address from elsewhere\n", bound.Port, url)
	}
	srv := &http.Server{
		Handler:           handler(o, loopback),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	if o.Log != nil {
		srv.ErrorLog = slog.NewLogLogger(o.Log.Handler(), slog.LevelWarn)
	}
	if o.Token != "" {
		url += "#t=" + o.Token
	}
	ready(url)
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
