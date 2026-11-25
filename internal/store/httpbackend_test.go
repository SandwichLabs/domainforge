//go:build !js

package store_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/filesapi"
	"github.com/SandwichLabs/domainforge/internal/store"
)

type diskServer struct {
	srv    *httptest.Server
	token  string
	ids    []string
	mu     sync.Mutex
	status []int // every tree reply's status, in order
}

// serveDisk serves dirs through a real filesapi handler, recording each
// reply's status.
func serveDisk(t *testing.T, dirs ...string) *diskServer {
	t.Helper()
	ps, err := filesapi.OpenProjects(dirs, filesapi.Roots{})
	require.NoError(t, err)
	token, err := filesapi.NewToken()
	require.NoError(t, err)
	d := &diskServer{token: token}
	for _, p := range ps {
		d.ids = append(d.ids, p.ID)
	}
	fh, err := filesapi.Handler(ps, token, nil)
	require.NoError(t, err)
	h := http.StripPrefix("/api/files", fh)
	d.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := &statusRec{ResponseWriter: w}
		h.ServeHTTP(rec, r)
		d.mu.Lock()
		d.status = append(d.status, rec.code)
		d.mu.Unlock()
	}))
	t.Cleanup(func() {
		d.srv.Close()
		for _, p := range ps {
			_ = p.Close()
		}
	})
	return d
}

type statusRec struct {
	http.ResponseWriter
	code int
}

func (s *statusRec) WriteHeader(c int) { s.code = c; s.ResponseWriter.WriteHeader(c) }

func (d *diskServer) statuses() []int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]int(nil), d.status...)
}

func (d *diskServer) backend(s *store.DiskSession) *store.HTTPBackend {
	return &store.HTTPBackend{Base: d.srv.URL + "/api/files", Token: d.token, Session: s}
}

func mkProject(t *testing.T, name string) string {
	t.Helper()
	dir := t.TempDir()
	put(t, dir, "domainforge.yaml", "project:\n  name: "+name+"\n")
	put(t, dir, "contexts/ordering/context.yaml", "name: Ordering\n")
	return dir
}

func put(t *testing.T, root, rel, data string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(t, os.WriteFile(p, []byte(data), 0o644))
}

func code(err error) string {
	ps := contract.ProblemsOf(err)
	if len(ps) == 0 {
		return ""
	}
	return ps[0].Code
}

// The conditional tree: a second Load is a 304 reusing the kept tree; an
// external writer between two Loads makes it a 200 with the new bytes.
func TestHTTPBackend_ConditionalTree(t *testing.T) {
	dir := mkProject(t, "Shop")
	d := serveDisk(t, dir)
	sess := &store.DiskSession{}
	at := store.DiskPrefix + d.ids[0]

	f, err := store.OpenBrowser(d.backend(sess), at, nil)
	require.NoError(t, err)
	data, err := f.ReadFile("contexts/ordering/context.yaml")
	require.NoError(t, err)
	assert.Equal(t, "name: Ordering\n", string(data))

	_, err = store.OpenBrowser(d.backend(sess), at, nil)
	require.NoError(t, err)
	put(t, dir, "contexts/ordering/context.yaml", "name: Ordering\ndescription: edited\n")
	f, err = store.OpenBrowser(d.backend(sess), at, nil)
	require.NoError(t, err)
	data, err = f.ReadFile("contexts/ordering/context.yaml")
	require.NoError(t, err)
	assert.Equal(t, "name: Ordering\ndescription: edited\n", string(data), "never a stale kept tree")
	assert.Equal(t, []int{200, 304, 200}, d.statuses())
	assert.Equal(t, "Shop", d.backend(sess).ProjectName(at))
}

// Two projects alternate: a kept tree serves only its own id.
func TestHTTPBackend_TwoProjects(t *testing.T) {
	a, b := mkProject(t, "Alpha"), mkProject(t, "Beta")
	put(t, b, "glossary.yaml", "terms: []\n")
	d := serveDisk(t, a, b)
	sess := &store.DiskSession{}
	for range 2 {
		fa, err := store.OpenBrowser(d.backend(sess), store.DiskPrefix+d.ids[0], nil)
		require.NoError(t, err)
		fb, err := store.OpenBrowser(d.backend(sess), store.DiskPrefix+d.ids[1], nil)
		require.NoError(t, err)
		_, err = fa.ReadFile("glossary.yaml")
		assert.Error(t, err, "Alpha has no glossary")
		_, err = fb.ReadFile("glossary.yaml")
		assert.NoError(t, err)
	}
	assert.Equal(t, []int{200, 200, 304, 304}, d.statuses())
}

func TestHTTPBackend_Failures(t *testing.T) {
	dir := mkProject(t, "Shop")
	d := serveDisk(t, dir)
	at := store.DiskPrefix + d.ids[0]

	t.Run("a write before a load, and a locked tab, refuse", func(t *testing.T) {
		hb := d.backend(nil)
		require.Error(t, hb.Write(at, ".x.0123456789abcdef.tmp", nil), "no load: no stamp to begin with")
		require.Error(t, hb.Remove(at, "x"))
		f, err := store.OpenBrowser(hb, at, store.Locked("Shop"))
		require.NoError(t, err)
		assert.Equal(t, store.CodeLocked, code(f.WriteFile("x.yaml", nil)))
		assert.Equal(t, contract.ExitConflict, contract.ExitCode(f.WriteNew("y.yaml", nil)))
		assert.Equal(t, []int{200}, d.statuses()[len(d.statuses())-1:], "nothing but the tree was sent")
	})
	t.Run("an unknown id is project.not_found", func(t *testing.T) {
		_, err := store.OpenBrowser(d.backend(nil), store.DiskPrefix+"0123456789abcdef", nil)
		assert.Equal(t, "project.not_found", code(err))
		assert.Equal(t, contract.ExitNotFound, contract.ExitCode(err))
		_, err = store.OpenBrowser(d.backend(nil), "/disk/../projects/x", nil)
		assert.Equal(t, "project.not_found", code(err))
	})
	t.Run("a wrong token", func(t *testing.T) {
		hb := d.backend(nil)
		hb.Token = "nope"
		_, err := store.OpenBrowser(hb, at, nil)
		assert.Equal(t, filesapi.CodeUnauthorized, code(err))
		assert.Contains(t, contract.ProblemsOf(err)[0].Hint, "URL domainforge serve printed")
	})
	unavailableFrom := func(t *testing.T, h http.HandlerFunc, timeout time.Duration) error {
		t.Helper()
		srv := httptest.NewServer(h)
		t.Cleanup(srv.Close)
		_, err := store.OpenBrowser(&store.HTTPBackend{Base: srv.URL, Token: "t", Timeout: timeout}, at, nil)
		return err
	}
	for _, c := range []struct {
		name string
		h    http.HandlerFunc
	}{
		{"not an envelope", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("<html>")) }},
		{"an exit 70", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set(filesapi.ExitHeader, "70")
			_, _ = w.Write([]byte(`{"ok":false,"data":null,"problems":[{"code":"internal","severity":"error","message":"boom"}],"next":[]}`))
		}},
		{"a failure without an exit", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"ok":false,"data":null,"problems":[],"next":[]}`))
		}},
		{"a 304 for no kept tree", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotModified) }},
		{"a file whose hash is wrong", func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode(contract.Success(filesapi.TreeOut{Stamp: "s",
				Files: []filesapi.FileWire{{Path: "a.yaml", Size: 1, SHA256: "00", Data: []byte("x")}}}, nil, nil))
		}},
		{"a path out of the project", func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode(contract.Success(filesapi.TreeOut{Stamp: "s", Dirs: []string{"../etc"}}, nil, nil))
		}},
		{"no stamp", func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode(contract.Success(filesapi.TreeOut{}, nil, nil))
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			err := unavailableFrom(t, c.h, 0)
			assert.Equal(t, filesapi.CodeUnavailable, code(err), err)
			assert.Equal(t, contract.ExitUnavailable, contract.ExitCode(err))
		})
	}
	t.Run("serve gone", func(t *testing.T) {
		srv := httptest.NewServer(http.NotFoundHandler())
		srv.Close()
		_, err := store.OpenBrowser(&store.HTTPBackend{Base: srv.URL, Token: "t"}, at, nil)
		assert.Equal(t, filesapi.CodeUnavailable, code(err))
	})
	release := make(chan struct{})
	var held atomic.Int32
	hang := func(w http.ResponseWriter, r *http.Request) {
		held.Add(1)
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}
	t.Cleanup(func() { close(release) })
	t.Run("past its deadline", func(t *testing.T) {
		err := unavailableFrom(t, hang, 50*time.Millisecond)
		assert.Equal(t, filesapi.CodeUnavailable, code(err))
		assert.Contains(t, err.Error(), "did not answer")
	})
	t.Run("the caller's cancellation stays run.cancelled", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(hang))
		t.Cleanup(srv.Close)
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		before := held.Load()
		go func() {
			_, err := store.OpenBrowser(&store.HTTPBackend{Base: srv.URL, Token: "t", Ctx: ctx}, at, nil)
			done <- err
		}()
		for held.Load() == before { // hold: the request is in the server
			time.Sleep(time.Millisecond)
		}
		cancel()
		err := <-done
		assert.Equal(t, contract.CodeCancelled, code(err))
	})
}

// Links and skipped entries reach the Browser as they are; a .env's bytes
// are never in memory.
func TestHTTPBackend_LinksAndSkipped(t *testing.T) {
	dir := mkProject(t, "Shop")
	put(t, dir, ".env", "SECRET=x")
	require.NoError(t, os.Symlink("context.yaml", filepath.Join(dir, "contexts/ordering/objects.yaml")))
	d := serveDisk(t, dir)
	f, err := store.OpenBrowser(d.backend(nil), store.DiskPrefix+d.ids[0], nil)
	require.NoError(t, err)
	target, err := f.ReadLink("contexts/ordering/objects.yaml")
	require.NoError(t, err)
	assert.Equal(t, "context.yaml", target)
	_, err = f.ReadFile("contexts/ordering/objects.yaml")
	assert.Equal(t, "project.unreadable", code(err))
	assert.True(t, f.Skipped(".env"))
	_, err = f.ReadFile(".env")
	assert.Equal(t, "project.unreadable", code(err))
	assert.False(t, strings.Contains(err.Error(), dir))
}
