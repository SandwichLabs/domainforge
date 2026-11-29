//go:build !js

package bundle_test

import (
	"archive/zip"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/bundle"
	"github.com/SandwichLabs/domainforge/internal/store"
	"github.com/SandwichLabs/domainforge/internal/store/storetest"
)

// sharded is the checkout example in the dir layout: its glossary in two
// shards and an empty one, its requirements in one, each declared.
func sharded(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	src := filepath.Join("..", "..", "examples", "checkout")
	require.NoError(t, filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		if rel == "model.yaml" {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		out := filepath.Join(dir, rel)
		require.NoError(t, os.MkdirAll(filepath.Dir(out), 0o755))
		return os.WriteFile(out, data, 0o644)
	}))
	pf, err := os.ReadFile(filepath.Join(dir, "domainforge.yaml"))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "domainforge.yaml"), append(pf, []byte("layout:\n  glossary: dir\n  requirements: dir\n")...), 0o644))
	for _, kind := range []string{"glossary", "requirements"} {
		require.NoError(t, os.MkdirAll(filepath.Join(dir, kind), 0o755))
		require.NoError(t, os.Rename(filepath.Join(dir, kind+".yaml"), filepath.Join(dir, kind, "main.yaml")))
	}
	require.NoError(t, os.WriteFile(filepath.Join(dir, "glossary", "empty.yaml"), []byte("terms: []\n"), 0o644))
	code, env := run(t, dir, "term", "add", "Shelf", "--shard", "ch-13-72", "--definition", "Where products wait.")
	require.Equal(t, 0, code, "%v", env)
	code, env = run(t, dir, "validate")
	require.Equal(t, 0, code, "%v", env)
	return dir
}

// A sharded project zips and imports unchanged: every shard file (the
// empty one too) comes back byte for byte, natively and through the
// playground's OPFS store, validates, and zips again to the same bytes.
func TestRoundTrip_Sharded(t *testing.T) {
	dir := sharded(t)
	e, err := bundle.Export(os.DirFS(dir), false)
	require.NoError(t, err)
	for _, p := range []string{"glossary/ch-13-72.yaml", "glossary/empty.yaml", "glossary/main.yaml", "requirements/main.yaml"} {
		assert.Contains(t, e.Files, p)
	}
	assert.NotContains(t, e.Files, "glossary.yaml")
	a, err := bundle.Read(e.Data)
	require.NoError(t, err)
	assert.Empty(t, a.Skipped)

	// Natively.
	out := t.TempDir()
	files, err := store.Open(out)
	require.NoError(t, err)
	require.NoError(t, bundle.Write(files, a))
	require.NoError(t, files.Close())
	code, env := run(t, out, "validate")
	assert.Equal(t, 0, code, "%v", env)
	again, err := bundle.Export(os.DirFS(out), false)
	require.NoError(t, err)
	assert.Equal(t, e.Data, again.Data)

	// Through the browser store (OPFS's seam).
	mem := storetest.NewMemBackend()
	mem.Mkdir("/p")
	bf, err := store.OpenBrowser(mem, "/p", nil)
	require.NoError(t, err)
	require.NoError(t, bundle.Write(bf, a))
	got, _, err := mem.Load("/p")
	require.NoError(t, err)
	for _, p := range e.Files {
		want, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(p)))
		require.NoError(t, err)
		assert.Equal(t, string(want), string(got[p]), p)
	}
	assert.Len(t, got, len(e.Files))
}

// Hostile and odd shard entries: a name that is no shard, a nested file,
// a temporary file and a link are left out or refused, a path that climbs
// out or two spellings of one shard are refused, nothing written.
func TestRead_HostileShards(t *testing.T) {
	base := []entry{{name: "domainforge.yaml", data: project + "layout: {glossary: dir}\n"}, {name: "glossary/main.yaml", data: "terms: []\n"}}
	with := func(es ...entry) []byte { return zipOf(t, append(append([]entry{}, base...), es...)...) }
	link := &zip.FileHeader{Name: "glossary/link.yaml", Method: zip.Store}
	link.SetMode(fs.ModeSymlink | 0o777)

	skipped := []struct {
		name, path, why string
	}{
		{"upper case", "glossary/Condos.yaml", "not a shard name"},
		{"yml", "glossary/terms.yml", "not a shard name"},
		{"nested", "glossary/sub/x.yaml", "not part of a DomainForge project"},
		{"readme", "requirements/README.md", "not part of a DomainForge project"},
		{"temporary", "glossary/.main.yaml.0123456789abcdef.tmp", "temporary"},
		{"dot file", "glossary/.hidden.yaml", "not part of a DomainForge project"},
		{"device name", "glossary/con.yaml", "not a shard name"},
		{"too long", "glossary/" + strings.Repeat("a", 65) + ".yaml", "not a shard name"},
	}
	for _, c := range skipped {
		t.Run(c.name, func(t *testing.T) {
			a, err := bundle.Read(with(entry{name: c.path, data: "terms: []\n"}))
			require.NoError(t, err)
			var paths []string
			for _, f := range a.Files {
				paths = append(paths, f.Path)
			}
			assert.Equal(t, []string{"domainforge.yaml", "glossary/main.yaml"}, paths)
			require.Len(t, a.Skipped, 1)
			assert.Equal(t, c.path, a.Skipped[0].Path)
			assert.Contains(t, a.Skipped[0].Why, c.why)
		})
	}

	refused := []struct {
		name string
		data []byte
		code string
	}{
		{"climbs out", with(entry{name: "glossary/../../x.yaml", data: "x"}), bundle.CodeBadName},
		{"link", with(entry{name: "glossary/link.yaml", hdr: link}), bundle.CodeBadEntry},
		{"two spellings", with(entry{name: "GLOSSARY/main.yaml", data: "terms: []\n"}), bundle.CodeDuplicate},
		{"shard and dir", with(entry{name: "glossary/main.yaml/x.yaml", data: "x"}), bundle.CodeDuplicate},
		{"backslash", with(entry{name: "glossary\\main.yaml", data: "x"}), bundle.CodeBadName},
	}
	for _, c := range refused {
		t.Run(c.name, func(t *testing.T) {
			_, err := bundle.Read(c.data)
			require.Error(t, err)
			assert.Equal(t, c.code, code(t, err))
		})
	}
}

// Past 1024 shards the import still writes the files as they are (a zip
// is the project's files), and the project then does not load
// (model.too_large), as on disk: nothing is read past the cap.
func TestImport_TooManyShards(t *testing.T) {
	es := []entry{{name: "domainforge.yaml", data: project + "layout: {glossary: dir}\n"}}
	for i := 0; i <= 1024; i++ {
		es = append(es, entry{name: fmt.Sprintf("glossary/s-%04d.yaml", i), data: "terms: []\n"})
	}
	a, err := bundle.Read(zipOf(t, es...))
	require.NoError(t, err)
	dir := t.TempDir()
	files, err := store.Open(dir)
	require.NoError(t, err)
	require.NoError(t, bundle.Write(files, a))
	require.NoError(t, files.Close())
	code, env := run(t, dir, "validate")
	assert.NotEqual(t, 0, code)
	assert.Contains(t, fmt.Sprint(env["problems"]), "model.too_large")
}
