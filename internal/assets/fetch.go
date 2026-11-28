//go:build !js

package assets

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/klauspost/compress/zstd"

	"github.com/SandwichLabs/domainforge/internal/config"
	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
)

// isRemote reports whether src needs the network.
func isRemote(src string) bool {
	return strings.HasPrefix(src, "http://") || strings.HasPrefix(src, "https://")
}

// open returns a reader for a local path, a file:// URL or an http(s) URL,
// and its size when known (-1 otherwise).
func (m *Manager) open(ctx context.Context, src string) (io.ReadCloser, int64, error) {
	if isRemote(src) {
		shown := config.RedactURL(src) // db.url can carry credentials
		if m.cfg.Offline {
			return nil, 0, contract.Fail(contract.ExitUnavailable, "offline",
				"cannot download "+shown+" with --offline", "run again without --offline")
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, src, nil)
		if err != nil {
			return nil, 0, fmt.Errorf("request %s: %w", shown, redactErr(err))
		}
		req.Header.Set("User-Agent", "domainforge/"+m.build)
		resp, err := m.client.Do(req)
		if err != nil {
			return nil, 0, contract.Fail(contract.ExitUnavailable, "download.failed",
				"cannot download "+shown+": "+redactErr(err).Error(), "check the network and the URL")
		}
		if resp.StatusCode != http.StatusOK {
			_ = resp.Body.Close()
			return nil, 0, contract.Fail(contract.ExitUnavailable, "download.failed",
				fmt.Sprintf("cannot download %s: HTTP %d", shown, resp.StatusCode), "check the URL (db.url, or the model URL in the database)")
		}
		return resp.Body, resp.ContentLength, nil
	}
	path := src
	if u, err := url.Parse(src); err == nil && u.Scheme == "file" {
		path = u.Path
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, contract.Fail(contract.ExitNotFound, core.CodeFileNotFound, "cannot open "+path+": "+err.Error(), "")
	}
	size := int64(-1)
	if st, err := f.Stat(); err == nil {
		size = st.Size()
	}
	return f, size, nil
}

// source is what a download reads: how to open it, how to name it in
// messages (never with credentials) and whether it is zstd.
type source struct {
	open  func(context.Context) (io.ReadCloser, int64, error)
	shown string
	zst   bool
}

// pathSource is a local path, a file:// URL or an http(s) URL; it is zstd
// when it ends in .zst.
func (m *Manager) pathSource(src string) source {
	return source{
		open:  func(ctx context.Context) (io.ReadCloser, int64, error) { return m.open(ctx, src) },
		shown: config.RedactURL(src), // db.url can carry credentials
		zst:   strings.HasSuffix(src, ".zst"),
	}
}

// fetch copies src to dst, checking its SHA-256 when wantSHA is set and
// decompressing zstd when src ends in .zst.
func (m *Manager) fetch(ctx context.Context, src, dst, wantSHA, what string) error {
	return m.fetchSource(ctx, m.pathSource(src), dst, wantSHA, what)
}

// fetchSource copies a source to dst, checking its SHA-256 when wantSHA is
// set and decompressing zstd when the source is (the checksum is of the
// compressed bytes, as published). dst is removed on any error.
func (m *Manager) fetchSource(ctx context.Context, s source, dst, wantSHA, what string) (err error) {
	r, size, err := s.open(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	shown := s.shown
	if size > 0 {
		m.progress("downloading %s (%.1f MB) from %s", what, float64(size)/1e6, shown)
	} else {
		m.progress("downloading %s from %s", what, shown)
	}

	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return fmt.Errorf("create %s: %w", dst, err)
	}
	defer func() {
		if cerr := out.Close(); err == nil && cerr != nil {
			err = fmt.Errorf("write %s: %w", dst, cerr)
		}
		if err != nil {
			_ = os.Remove(dst)
		}
	}()

	h := sha256.New()
	body := io.TeeReader(r, h)
	if s.zst {
		zr, zerr := zstd.NewReader(body)
		if zerr != nil {
			return fmt.Errorf("decompress %s: %w", shown, zerr)
		}
		defer zr.Close()
		if _, err := io.Copy(out, zr); err != nil {
			return fmt.Errorf("decompress %s: %w", shown, redactErr(err))
		}
		// Drain anything after the zstd frame so the checksum covers it all.
		if _, err := io.Copy(io.Discard, body); err != nil {
			return fmt.Errorf("read %s: %w", shown, redactErr(err))
		}
	} else if _, err := io.Copy(out, body); err != nil {
		return fmt.Errorf("download %s: %w", shown, redactErr(err))
	}

	if got := hex.EncodeToString(h.Sum(nil)); wantSHA != "" && !strings.EqualFold(got, wantSHA) {
		return contract.Fail(contract.ExitUnavailable, "download.checksum",
			fmt.Sprintf("%s failed its checksum (got %s, want %s); the file was deleted", what, got, wantSHA),
			"try again; if it keeps failing, report it")
	}
	return nil
}

// redactErr strips credentials from the URL a *url.Error carries (the
// HTTP client's errors repeat the request URL).
func redactErr(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		c := *ue
		c.URL = config.RedactURL(c.URL)
		return &c
	}
	return err
}
