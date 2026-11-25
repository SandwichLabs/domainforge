//go:build !js

package store_test

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/filesapi"
	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/store"
)

// serveWith serves dir with o, answering each call through hook first
// (nil: none).
func serveWith(t *testing.T, dir string, o filesapi.Roots, hook func(w http.ResponseWriter, r *http.Request) bool) (*store.HTTPBackend, string) {
	t.Helper()
	ps, err := filesapi.OpenProjects([]string{dir}, o)
	require.NoError(t, err)
	token, err := filesapi.NewToken()
	require.NoError(t, err)
	fh, err := filesapi.Handler(ps, token, nil)
	require.NoError(t, err)
	h := http.StripPrefix("/api/files", fh)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hook != nil && hook(w, r) {
			return
		}
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(func() {
		srv.Close()
		_ = ps[0].Close()
	})
	return &store.HTTPBackend{Base: srv.URL + "/api/files", Token: token, Session: &store.DiskSession{}}, store.DiskPrefix + ps[0].ID
}

// On a disk that folds case and leaves a rename's target under another
// spelling (faked on Linux: the probe says it folds, Respell renames the
// target, the server reads the spelling back), the Browser and the
// HTTPBackend key the file as the disk spells it: the next write's
// precondition names the file that is there, and so does its remove.
func TestHTTPBackend_SpellingARenameLeaves(t *testing.T) {
	dir := mkProject(t, "Shop")
	put(t, dir, "docs/Notes.md", "one\n")
	respell := func(root *os.Root, to string) {
		require.NoError(t, root.Rename(to, path.Dir(to)+"/"+strings.ToUpper(path.Base(to))))
	}
	hb, at := serveWith(t, dir, filesapi.Roots{Probe: func(*os.Root) bool { return true }, Respell: respell}, nil)
	defer func() { _ = hb.Close() }()
	f, err := store.OpenBrowser(hb, at, nil)
	require.NoError(t, err)

	tmp, err := model.WriteTemp(f, "docs/notes.md", []byte("two\n"))
	require.NoError(t, err)
	require.NoError(t, f.Rename(tmp, "docs/notes.md"))
	entries, err := fs.ReadDir(f, "docs")
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, "NOTES.MD", entries[0].Name(), "the Browser keys the file as the disk spells it")
	got, err := f.ReadFile("docs/notes.md")
	require.NoError(t, err)
	assert.Equal(t, "two\n", string(got))

	tmp, err = model.WriteTemp(f, "docs/notes.md", []byte("three\n"))
	require.NoError(t, err)
	require.NoError(t, f.Rename(tmp, "docs/notes.md"), "its precondition names NOTES.MD, the file there")
	b, err := os.ReadFile(filepath.Join(dir, "docs/NOTES.MD"))
	require.NoError(t, err)
	assert.Equal(t, "three\n", string(b))
	require.NoError(t, f.Remove("docs/Notes.md"))
	es, err := os.ReadDir(filepath.Join(dir, "docs"))
	require.NoError(t, err)
	assert.Empty(t, es)
}

// Each failure of a write call as the command reports it: through the
// Browser and model.WriteFailed, as model.Apply and gen.Apply do
// (contract.md, Files API's table).
func TestHTTPBackend_WriteFailuresKeepTheirCode(t *testing.T) {
	cases := []struct {
		name string
		at   string // the call answered with problem
		code string // the wire's
		exit int
		want string // in the envelope
	}{
		{"files.changed at a rename", "rename", filesapi.CodeChanged, 5, model.CodeConflict},
		{"files.changed at begin", "begin", filesapi.CodeChanged, 5, model.CodeConflict},
		{"files.busy at begin", "begin", filesapi.CodeBusy, 5, model.CodeConflict},
		{"files.lease_lost at a write", "write", filesapi.CodeLeaseLost, 5, model.CodeConflict},
		{"files.unauthorized", "write", filesapi.CodeUnauthorized, 2, filesapi.CodeUnauthorized},
		{"api.busy", "rename", "api.busy", 4, "api.busy"},
		{"files.unavailable", "write", filesapi.CodeUnavailable, 4, filesapi.CodeUnavailable},
		{"files.link", "write", filesapi.CodeLink, 5, model.CodeWriteFailed},
		{"files.bad_path", "rename", filesapi.CodeBadPath, 2, model.CodeWriteFailed},
		{"files.too_large", "write", filesapi.CodeTooLarge, 2, model.CodeWriteFailed},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := mkProject(t, "Shop")
			hb, at := serveWith(t, dir, filesapi.Roots{}, func(w http.ResponseWriter, r *http.Request) bool {
				if path.Base(r.URL.Path) != c.at {
					return false
				}
				w.Header().Set(filesapi.ExitHeader, itoa(c.exit))
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(409)
				_, _ = w.Write([]byte(`{"ok":false,"data":null,"problems":[{"code":"` + c.code + `","severity":"error","message":"wire says no"}],"next":[]}`))
				return true
			})
			defer func() { _ = hb.Close() }()
			f, err := store.OpenBrowser(hb, at, nil)
			require.NoError(t, err)
			_, err = model.Apply(f, &model.Changes{Files: []model.Change{{Op: model.OpUpdate, Path: "contexts/ordering/context.yaml", Data: []byte("name: Sales\n")}}})
			require.Error(t, err)
			ce := (*contract.Error)(nil)
			require.ErrorAs(t, err, &ce)
			assert.Equal(t, c.want, ce.Problems[0].Code, ce.Problems[0].Message)
			if c.want == model.CodeConflict {
				assert.Equal(t, contract.ExitConflict, ce.Exit)
				assert.Equal(t, "contexts/ordering/context.yaml", ce.Problems[0].Location)
			}
			if c.want == model.CodeWriteFailed {
				assert.Equal(t, contract.ExitUnavailable, ce.Exit)
				assert.Contains(t, ce.Problems[0].Message, "wire says no")
			}
		})
	}
}

func itoa(i int) string { return string(rune('0' + i)) }
