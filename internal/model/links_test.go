package model

import (
	"errors"
	"io/fs"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/model/modeltest"
)

// linkFixture is a tree with a link to a directory, a link to a file, a
// dangling link and a link to an empty directory.
func linkFixture() *modeltest.MemFS {
	m := modeltest.NewMemFS(map[string]string{
		"real/a.yaml":   "a",
		"elsewhere/b":   "b",
		"contexts/c.yi": "c",
	})
	m.Dirs["empty"] = true
	m.Link("gen", "real")
	m.Link("file.yaml", "real/a.yaml")
	m.Link("dangling", "nowhere")
	m.Link("contexts/x/objects", "../../empty")
	return m
}

// Both FS shapes give the same answers: the fallback reads the listing,
// never fs.Stat, so a link is a link without fs.ReadLinkFS too.
func eachFS(t *testing.T, f func(t *testing.T, fsys FS)) {
	t.Run("ReadLinkFS", func(t *testing.T) { f(t, modeltest.LinkFS{MemFS: linkFixture()}) })
	t.Run("listing", func(t *testing.T) { f(t, linkFixture()) })
}

func TestLstat_NeverFollows(t *testing.T) {
	eachFS(t, func(t *testing.T, fsys FS) {
		for _, name := range []string{"gen", "file.yaml", "dangling", "contexts/x/objects"} {
			info, err := Lstat(fsys, name)
			require.NoError(t, err, name)
			assert.NotZero(t, info.Mode()&fs.ModeSymlink, "%s is a link", name)
		}
		info, err := Lstat(fsys, "real/a.yaml")
		require.NoError(t, err)
		assert.True(t, info.Mode().IsRegular())
		info, err = Lstat(fsys, "real")
		require.NoError(t, err)
		assert.True(t, info.IsDir())
		info, err = Lstat(fsys, ".")
		require.NoError(t, err)
		assert.True(t, info.IsDir())
		_, err = Lstat(fsys, "missing/x")
		assert.ErrorIs(t, err, fs.ErrNotExist)
		_, err = Lstat(fsys, "real/missing")
		assert.ErrorIs(t, err, fs.ErrNotExist)
		_, err = Lstat(fsys, "../x")
		assert.Error(t, err)
	})
}

func TestLstat_CaselessListing(t *testing.T) {
	m := modeltest.NewMemFS(map[string]string{"Contexts/Ordering/context.yaml": "x"})
	m.Caseless = true
	info, err := Lstat(m, "contexts/ordering/context.yaml")
	require.NoError(t, err)
	assert.True(t, info.Mode().IsRegular())
}

func TestLinkAlong(t *testing.T) {
	eachFS(t, func(t *testing.T, fsys FS) {
		for name, want := range map[string]string{
			"gen/a.yaml":           "gen",
			"gen":                  "gen",
			"file.yaml":            "file.yaml",
			"contexts/x/objects/o": "contexts/x/objects",
			"real/a.yaml":          "",
			"missing/a/b":          "",
			".":                    "",
		} {
			got, err := LinkAlong(fsys, name)
			require.NoError(t, err, name)
			assert.Equal(t, want, got, name)
		}
	})
}

func TestRemoveEmptyDirs_NeverALink(t *testing.T) {
	eachFS(t, func(t *testing.T, fsys FS) {
		require.NoError(t, fsys.WriteFile("a/b/c/x.yaml", []byte("x")))
		require.NoError(t, fsys.Remove("a/b/c/x.yaml"))
		removed, err := RemoveEmptyDirs(fsys, append(ParentDirs([]string{"a/b/c/x.yaml"}, "."),
			"contexts/x/objects", "empty", "real", "gen", "missing"))
		require.NoError(t, err)
		// The link to an empty directory stays; so does a full directory,
		// and the link's target is not touched through it.
		assert.Equal(t, []string{"a", "a/b", "a/b/c", "empty"}, removed)
		info, err := Lstat(fsys, "contexts/x/objects")
		require.NoError(t, err)
		assert.NotZero(t, info.Mode()&fs.ModeSymlink)
		_, err = Lstat(fsys, "real/a.yaml")
		assert.NoError(t, err)
	})
}

func TestRemoveEmptyDirs_GoesOnPastAFailure(t *testing.T) {
	m := modeltest.NewMemFS(nil)
	m.Dirs["a"], m.Dirs["b"] = true, true
	f := failRemove{MemFS: m, fail: "a"}
	removed, err := RemoveEmptyDirs(f, []string{"a", "b"})
	assert.Equal(t, []string{"b"}, removed)
	var pe *PruneError
	require.ErrorAs(t, err, &pe)
	assert.Equal(t, "a", pe.Dir)
	assert.ErrorIs(t, err, errBoom)
}

var errBoom = errors.New("boom")

type failRemove struct {
	*modeltest.MemFS
	fail string
}

func (f failRemove) Remove(name string) error {
	if name == f.fail {
		return errBoom
	}
	return f.MemFS.Remove(name)
}

func TestParentDirs(t *testing.T) {
	assert.ElementsMatch(t, []string{"contexts/a/objects", "contexts/a"},
		ParentDirs([]string{"contexts/a/objects/x.yaml", "contexts/a/context.yaml", "glossary.yaml"}, ContextsDir))
	assert.ElementsMatch(t, []string{"contexts/a", "contexts"}, ParentDirs([]string{"contexts/a/x"}, "."))
}

// A model file that is a link is written through, so it stays a link, on
// both FS shapes. Before model.Lstat an FS without fs.ReadLinkFS had the
// link replaced by a regular file.
func TestWriteModelFile_LinkWrittenThroughOnEveryFS(t *testing.T) {
	eachFS(t, func(t *testing.T, fsys FS) {
		require.NoError(t, writeModelFile(fsys, "file.yaml", []byte("new")))
		info, err := Lstat(fsys, "file.yaml")
		require.NoError(t, err)
		assert.NotZero(t, info.Mode()&fs.ModeSymlink, "still a link")
		data, err := fs.ReadFile(fsys, "real/a.yaml")
		require.NoError(t, err)
		assert.Equal(t, "new", string(data))
	})
}

// Apply prunes through RemoveEmptyDirs: a context directory that is a
// link to an empty directory is not removed.
func TestApply_PruneKeepsALinkedDir(t *testing.T) {
	eachFS(t, func(t *testing.T, fsys FS) {
		require.NoError(t, fsys.WriteFile("contexts/y/objects/o.yaml", []byte("o")))
		_, err := Apply(fsys, &Changes{Files: []Change{{Op: OpDelete, Path: "contexts/y/objects/o.yaml"}}})
		require.NoError(t, err)
		_, err = Lstat(fsys, "contexts/y")
		assert.ErrorIs(t, err, fs.ErrNotExist, "an emptied directory goes")
		info, err := Lstat(fsys, "contexts/x/objects")
		require.NoError(t, err)
		assert.NotZero(t, info.Mode()&fs.ModeSymlink)
	})
}

// unsortedFS lists directories in reverse order (a ReadDirFS need not
// sort): the listing fallback must not rely on order.
type unsortedFS struct{ *modeltest.MemFS }

func (u unsortedFS) ReadDir(name string) ([]fs.DirEntry, error) {
	entries, err := fs.ReadDir(u.MemFS, name)
	slices.Reverse(entries)
	return entries, err
}

func TestLstat_UnsortedListing(t *testing.T) {
	m := linkFixture()
	m.Files["real/b.yaml"], m.Files["real/c.yaml"] = []byte("b"), []byte("c")
	m.Link("real/z", "a.yaml")
	u := unsortedFS{m}
	for name, link := range map[string]bool{"real/a.yaml": false, "real/b.yaml": false, "real/c.yaml": false, "real/z": true, "gen": true, "file.yaml": true} {
		info, err := Lstat(u, name)
		require.NoError(t, err, name)
		assert.Equal(t, link, info.Mode()&fs.ModeSymlink != 0, name)
	}
	got, err := LinkAlong(u, "gen/x")
	require.NoError(t, err)
	assert.Equal(t, "gen", got)
}

// An exact match wins over one ignoring case; two entries matching only
// ignoring case are an error, never "no link".
func TestLstat_FoldMatches(t *testing.T) {
	m := modeltest.NewMemFS(map[string]string{"d/Foo": "file", "d/FOO": "file"})
	m.Link("d/foo", "Foo")
	info, err := Lstat(m, "d/foo")
	require.NoError(t, err)
	assert.NotZero(t, info.Mode()&fs.ModeSymlink, "the exact entry, a link")
	info, err = Lstat(m, "d/FOO")
	require.NoError(t, err)
	assert.True(t, info.Mode().IsRegular())

	m = modeltest.NewMemFS(map[string]string{"d/Foo": "file", "d/FOO": "file"})
	_, err = Lstat(m, "d/foo")
	assert.ErrorIs(t, err, ErrAmbiguousName)
	_, err = LinkAlong(m, "d/foo/x")
	assert.ErrorIs(t, err, ErrAmbiguousName)

	// One fold match on a case-sensitive FS that does not open the name:
	// not there.
	m = modeltest.NewMemFS(map[string]string{"d/Foo": "file"})
	_, err = Lstat(m, "d/foo")
	assert.ErrorIs(t, err, fs.ErrNotExist)
}
