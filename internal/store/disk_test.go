package store_test

import (
	"errors"
	"io/fs"
	"strconv"
	"testing"

	"github.com/SandwichLabs/domainforge/internal/store"
	"github.com/SandwichLabs/domainforge/internal/store/storetest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// unreadable asserts err is the project.unreadable refusal of a path the
// playground does not follow, never "missing".
func unreadable(t *testing.T, err error, what string) {
	t.Helper()
	require.Error(t, err, what)
	assert.NotErrorIs(t, err, fs.ErrNotExist, what)
	var ce *contract.Error
	require.ErrorAs(t, err, &ce, what)
	assert.Equal(t, model.CodeUnreadable, ce.Problems[0].Code, what)
	assert.Equal(t, contract.ExitUnavailable, ce.Exit, what)
}

// A project on disk with links: one at a file (the target of a write), one
// at a directory (a parent), and one planted at a temp file's name.
func linkedProject(t *testing.T) (*storetest.MemBackend, *store.Browser) {
	t.Helper()
	b := storetest.NewMemBackend()
	b.Mkdir(dir)
	require.NoError(t, b.Write(dir, "domainforge.yaml", []byte("project: {}\n")))
	require.NoError(t, b.Write(dir, "contexts/sales/context.yaml", []byte("name: Sales\n")))
	b.AddLink(dir, "gen/openapi.yaml", "/etc/passwd")
	b.AddLink(dir, "contexts/shared", "../../elsewhere")
	b.AddLink(dir, "contexts/sales/.context.yaml.0011223344556677.tmp", "/tmp/planted")
	return b, loaded(t, b, nil)
}

func TestBrowser_LinksAreSeenNeverFollowed(t *testing.T) {
	cases := []struct {
		name, path, target string
	}{
		{"at a file", "gen/openapi.yaml", "/etc/passwd"},
		{"at a directory", "contexts/shared", "../../elsewhere"},
		{"at a temp name", "contexts/sales/.context.yaml.0011223344556677.tmp", "/tmp/planted"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b, f := linkedProject(t)
			info, err := f.Lstat(c.path)
			require.NoError(t, err)
			assert.Equal(t, fs.ModeSymlink, info.Mode().Type(), "Lstat says it is a link")
			target, err := f.ReadLink(c.path)
			require.NoError(t, err)
			assert.Equal(t, c.target, target)
			l, err := model.LinkAlong(f, c.path)
			require.NoError(t, err)
			assert.Equal(t, c.path, l, "model sees the link as natively")

			_, err = f.Open(c.path)
			unreadable(t, err, "open")
			_, err = f.ReadFile(c.path)
			unreadable(t, err, "read")
			_, err = fs.Stat(f, c.path)
			unreadable(t, err, "stat follows, so it refuses")
			unreadable(t, f.WriteFile(c.path, []byte("x")), "write through")
			unreadable(t, f.Remove(c.path), "remove")
			require.NoError(t, f.WriteNew("x.tmp", []byte("x")))
			unreadable(t, f.Rename("x.tmp", c.path), "rename over")
			assert.ErrorIs(t, f.WriteNew(c.path, []byte("x")), fs.ErrExist, "an exclusive create finds something there")

			// Nothing reached the backend at the link.
			tree, err := b.LoadTree(dir)
			require.NoError(t, err)
			assert.Equal(t, c.target, tree.Links[c.path])
			_, wrote := tree.Files[c.path]
			assert.False(t, wrote)
		})
	}
}

func TestBrowser_PathsThroughALinkAreRefused(t *testing.T) {
	_, f := linkedProject(t)
	under := "contexts/shared/objects/order.yaml"
	_, err := f.Open(under)
	unreadable(t, err, "open under")
	_, err = f.Lstat(under)
	unreadable(t, err, "lstat under")
	_, err = f.ReadLink(under)
	unreadable(t, err, "readlink under")
	unreadable(t, f.WriteNew(under, []byte("x")), "create under")
	unreadable(t, f.WriteFile(under, []byte("x")), "write under")
	_, err = fs.ReadDir(f, "contexts/shared")
	unreadable(t, err, "list a linked directory")

	l, err := model.LinkAlong(f, under)
	require.NoError(t, err)
	assert.Equal(t, "contexts/shared", l, "LinkAlong stops at the parent link")

	entries, err := fs.ReadDir(f, "contexts")
	require.NoError(t, err)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name()+":"+e.Type().String())
	}
	assert.Equal(t, []string{"sales:d---------", "shared:L---------"}, names, "ReadDir lists the link as a link")
}

// model.WriteTemp never writes through a link planted at a temp name: it
// takes another random name.
func TestBrowser_WriteTempSkipsAPlantedLink(t *testing.T) {
	_, f := linkedProject(t)
	tmp, err := model.WriteTemp(f, "contexts/sales/context.yaml", []byte("new"))
	require.NoError(t, err)
	assert.NotEqual(t, "contexts/sales/.context.yaml.0011223344556677.tmp", tmp)
	got, err := f.ReadFile(tmp)
	require.NoError(t, err)
	assert.Equal(t, "new", string(got))
}

func TestBrowser_SkippedEntries(t *testing.T) {
	b := storetest.NewMemBackend()
	b.Mkdir(dir)
	require.NoError(t, b.Write(dir, "domainforge.yaml", []byte("project: {}\n")))
	b.AddSkipped(dir, store.Skipped{Path: ".env", Kind: store.SkipFile, Size: 42, Why: "dot file"})
	b.AddSkipped(dir, store.Skipped{Path: ".github", Kind: store.SkipDir, Why: "dot directory"})
	b.AddSkipped(dir, store.Skipped{Path: "contexts/sales/fifo", Kind: store.SkipOther, Why: "not a regular file"})
	b.AddSkipped(dir, store.Skipped{Path: "docs/video.mp4", Kind: store.SkipFile, Size: 17 << 20, Why: "over 16 MiB"})
	f := loaded(t, b, nil)

	for p, want := range map[string]struct {
		mode fs.FileMode
		size int64
	}{
		".env": {0, 42}, ".github": {fs.ModeDir, 0}, "contexts/sales/fifo": {fs.ModeIrregular, 0},
		"docs/video.mp4": {0, 17 << 20},
	} {
		info, err := f.Lstat(p)
		require.NoError(t, err, p)
		assert.Equal(t, want.mode, info.Mode().Type(), p)
		assert.Equal(t, want.size, info.Size(), p)
		st, err := fs.Stat(f, p)
		require.NoError(t, err, "fs.Stat says a skipped entry is there: %s", p)
		assert.Equal(t, want.mode, st.Mode().Type(), p)
		assert.Equal(t, want.size, st.Size(), p)
		assert.True(t, f.Skipped(p), p)
		_, err = f.ReadFile(p)
		unreadable(t, err, p)
		_, err = f.Open(p)
		unreadable(t, err, p)
		unreadable(t, f.Remove(p), p)
		unreadable(t, f.WriteFile(p, nil), p)
		assert.ErrorIs(t, f.WriteNew(p, nil), fs.ErrExist, p)
	}
	_, err := f.Open(".github/workflows/ci.yml")
	unreadable(t, err, "under a skipped directory")
	// A directory holding only a skipped entry is not empty.
	assert.Error(t, f.Remove("contexts/sales"))
	assert.Error(t, f.Remove("docs"))
	_, err = model.RemoveEmptyDirs(f, []string{"contexts/sales", "docs"})
	require.NoError(t, err)
	_, err = f.Lstat("contexts/sales")
	require.NoError(t, err, "RemoveEmptyDirs keeps a directory with a skipped entry")
}

// A folding backend (a case-insensitive disk): every lookup finds the stored
// spelling, a new name under a stored directory takes its spelling, and an
// exclusive create under another spelling finds the file.
func TestBrowser_CaseFolding(t *testing.T) {
	b := storetest.NewMemBackend()
	b.Fold = true
	b.Mkdir(dir)
	require.NoError(t, b.Write(dir, "domainforge.yaml", []byte("project: {}\n")))
	require.NoError(t, b.Write(dir, "contexts/Ordering/objects/Order.yaml", []byte("old")))
	b.AddLink(dir, "gen/Link.yaml", "/x")
	f := loaded(t, b, nil)

	t.Run("lookups", func(t *testing.T) {
		for _, p := range []string{"contexts/ordering/objects/order.yaml", "CONTEXTS/ORDERING/OBJECTS/ORDER.YAML", "contexts/Ordering/objects/Order.yaml"} {
			got, err := f.ReadFile(p)
			require.NoError(t, err, p)
			assert.Equal(t, "old", string(got), p)
			_, err = fs.Stat(f, p)
			require.NoError(t, err, p)
			_, err = f.Lstat(p)
			require.NoError(t, err, p)
		}
		_, err := fs.ReadDir(f, "contexts/ordering")
		require.NoError(t, err)
		info, err := f.Lstat("GEN/link.YAML")
		require.NoError(t, err)
		assert.Equal(t, fs.ModeSymlink, info.Mode().Type(), "a link is found under any spelling")
		_, err = f.Open("gen/link.yaml")
		unreadable(t, err, "a folded link")
		_, err = f.ReadFile("contexts/ordering/objects/missing.yaml")
		assert.ErrorIs(t, err, fs.ErrNotExist)
	})
	t.Run("exclusive create under another spelling", func(t *testing.T) {
		assert.ErrorIs(t, f.WriteNew("contexts/ordering/objects/order.yaml", []byte("x")), fs.ErrExist)
		assert.ErrorIs(t, f.WriteNew("Domainforge.YAML", []byte("x")), fs.ErrExist)
	})
	t.Run("a new name takes its directory's spelling", func(t *testing.T) {
		require.NoError(t, f.WriteNew("contexts/ordering/objects/.order.yaml.1.tmp", []byte("new")))
		tree, err := b.LoadTree(dir)
		require.NoError(t, err)
		assert.Contains(t, tree.Files, "contexts/Ordering/objects/.order.yaml.1.tmp")
		assert.NotContains(t, tree.Dirs, "contexts/ordering", "no second spelling of the directory")
	})
	t.Run("rename over another spelling replaces it in place", func(t *testing.T) {
		require.NoError(t, f.Rename("contexts/ordering/objects/.order.yaml.1.tmp", "contexts/ordering/objects/order.yaml"))
		tree, err := b.LoadTree(dir)
		require.NoError(t, err)
		assert.Equal(t, "new", string(tree.Files["contexts/Ordering/objects/Order.yaml"]))
		assert.Len(t, tree.Files, 2, "one file, its spelling kept")
		got, err := f.ReadFile("contexts/ordering/objects/order.yaml")
		require.NoError(t, err)
		assert.Equal(t, "new", string(got))
	})
	t.Run("rename onto its own other spelling is no change", func(t *testing.T) {
		require.NoError(t, f.Rename("contexts/ordering/objects/order.yaml", "contexts/Ordering/objects/ORDER.yaml"))
		got, err := f.ReadFile("contexts/Ordering/objects/Order.yaml")
		require.NoError(t, err)
		assert.Equal(t, "new", string(got))
	})
	t.Run("write and remove under another spelling", func(t *testing.T) {
		require.NoError(t, f.WriteFile("CONTEXTS/ordering/objects/order.yaml", []byte("w")))
		tree, err := b.LoadTree(dir)
		require.NoError(t, err)
		assert.Equal(t, "w", string(tree.Files["contexts/Ordering/objects/Order.yaml"]))
		require.NoError(t, f.Remove("contexts/ordering/objects/ORDER.yaml"))
		_, err = f.ReadFile("contexts/Ordering/objects/Order.yaml")
		assert.ErrorIs(t, err, fs.ErrNotExist)
		require.NoError(t, f.Remove("contexts/ordering/objects"))
		require.NoError(t, f.Remove("contexts/ORDERING"))
		tree, err = b.LoadTree(dir)
		require.NoError(t, err)
		assert.NotContains(t, tree.Dirs, "contexts/Ordering")
	})
}

// A case-sensitive backend never folds: another spelling is another name.
func TestBrowser_NoFoldingWithoutCaseInsensitive(t *testing.T) {
	b := storetest.NewMemBackend()
	b.Mkdir(dir)
	require.NoError(t, b.Write(dir, "contexts/Ordering/a.yaml", []byte("a")))
	f := loaded(t, b, nil)
	_, err := f.ReadFile("contexts/ordering/a.yaml")
	assert.ErrorIs(t, err, fs.ErrNotExist)
	require.NoError(t, f.WriteNew("contexts/ordering/a.yaml", []byte("b")))
	tree, err := b.LoadTree(dir)
	require.NoError(t, err)
	assert.Len(t, tree.Files, 2)
}

// A load that lists two spellings of one name on a folding disk, or one
// path as two kinds, is refused, as is a link or skipped entry over the
// caps.
func TestBrowser_LoadRefusesWhatADiskCannotHold(t *testing.T) {
	t.Run("two spellings of an unlisted directory", func(t *testing.T) {
		// Neither A nor a is listed: they come from their files' paths.
		for range 20 { // map order varies: every order refuses
			_, err := store.OpenBrowser(treeBackend{store.Tree{
				Files:           map[string][]byte{"A/x.yaml": nil, "a/y.yaml": nil, "b.yaml": nil},
				CaseInsensitive: true,
			}}, dir, nil)
			assert.ErrorContains(t, err, "one name on a case-insensitive disk")
		}
		_, err := store.OpenBrowser(treeBackend{store.Tree{
			Files: map[string][]byte{"A/x.yaml": nil}, Skipped: []store.Skipped{{Path: "a/.env", Kind: store.SkipFile}},
			CaseInsensitive: true,
		}}, dir, nil)
		assert.ErrorContains(t, err, "one name on a case-insensitive disk", "a skipped entry's directory too")
		f, err := store.OpenBrowser(treeBackend{store.Tree{Files: map[string][]byte{"A/x.yaml": nil, "a/y.yaml": nil}}}, dir, nil)
		require.NoError(t, err, "a case-sensitive disk holds both")
		assert.False(t, f.Skipped("A/x.yaml"))
	})
	t.Run("two spellings", func(t *testing.T) {
		b := storetest.NewMemBackend()
		b.Mkdir(dir)
		require.NoError(t, b.Write(dir, "a.yaml", nil))
		require.NoError(t, b.Write(dir, "A.yaml", nil))
		b.Fold = true
		_, err := store.OpenBrowser(b, dir, nil)
		assert.ErrorContains(t, err, "one name on a case-insensitive disk")
	})
	t.Run("a link that is also a file", func(t *testing.T) {
		_, err := store.OpenBrowser(treeBackend{store.Tree{Files: map[string][]byte{"a": nil}, Links: map[string]string{"a": "b"}}}, dir, nil)
		assert.ErrorContains(t, err, "listed as a link")
	})
	t.Run("a skipped entry with a file under it", func(t *testing.T) {
		_, err := store.OpenBrowser(treeBackend{store.Tree{Files: map[string][]byte{".git/x": nil}, Skipped: []store.Skipped{{Path: ".git", Kind: store.SkipDir}}}}, dir, nil)
		assert.ErrorContains(t, err, "listed as skipped")
	})
	t.Run("bad paths", func(t *testing.T) {
		for _, p := range []string{"../x", "/abs", ".", "a//b"} {
			_, err := store.OpenBrowser(treeBackend{store.Tree{Links: map[string]string{p: "x"}}}, dir, nil)
			assert.Error(t, err, p)
			_, err = store.OpenBrowser(treeBackend{store.Tree{Skipped: []store.Skipped{{Path: p}}}}, dir, nil)
			assert.Error(t, err, p)
		}
	})
	t.Run("entries over the cap", func(t *testing.T) {
		links := map[string]string{}
		for i := range store.MaxBrowserEntries + 1 {
			links["l"+string(rune('a'+i%26))+"/"+strconv.Itoa(i)] = "x"
		}
		_, err := store.OpenBrowser(treeBackend{store.Tree{Links: links}}, dir, nil)
		var ce *contract.Error
		require.True(t, errors.As(err, &ce))
		assert.Equal(t, "project.too_large", ce.Problems[0].Code)
	})
	t.Run("too deep", func(t *testing.T) {
		deep := "a"
		for range store.MaxBrowserDepth {
			deep += "/a"
		}
		_, err := store.OpenBrowser(treeBackend{store.Tree{Skipped: []store.Skipped{{Path: deep + "/x"}}}}, dir, nil)
		var ce *contract.Error
		require.True(t, errors.As(err, &ce))
		assert.Equal(t, "project.too_large", ce.Problems[0].Code)
	})
}

// treeBackend is a store.TreeLoader that returns a fixed tree and refuses writes.
type treeBackend struct{ t store.Tree }

func (b treeBackend) LoadTree(string) (store.Tree, error) { return b.t, nil }
func (b treeBackend) Load(string) (map[string][]byte, []string, error) {
	return b.t.Files, b.t.Dirs, nil
}
func (treeBackend) Write(string, string, []byte) error  { return errors.ErrUnsupported }
func (treeBackend) Rename(string, string, string) error { return errors.ErrUnsupported }
func (treeBackend) Remove(string, string) error         { return errors.ErrUnsupported }
