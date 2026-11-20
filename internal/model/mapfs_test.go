package model

import (
	"io/fs"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMapFS_IsAnFS(t *testing.T) {
	m := mapFS{
		"domainforge.yaml":                  []byte("project: x\n"),
		"glossary.yaml":                     nil,
		"contexts/ordering/context.yaml":    []byte("name: Ordering\n"),
		"contexts/ordering/objects/a.yaml":  []byte("name: A\n"),
		"contexts/ordering/objects/b.yaml":  []byte("name: B\n"),
		"contexts/shipping/flows/ship.yaml": []byte("name: Ship\n"),
	}
	require.NoError(t, fstest.TestFS(m, "domainforge.yaml", "glossary.yaml", "contexts/ordering/context.yaml",
		"contexts/ordering/objects/a.yaml", "contexts/ordering/objects/b.yaml", "contexts/shipping/flows/ship.yaml"))
	require.NoError(t, fstest.TestFS(mapFS{}))
}

// Invalid names do not exist, and a name that is a file and a prefix of
// others is a file: as fstest.MapFS has them.
func TestMapFS_AgreesWithFstest(t *testing.T) {
	m := mapFS{"a": []byte("file"), "a/b": []byte("under"), "c/d": []byte("x")}
	ref := fstest.MapFS{"a": {Data: []byte("file")}, "a/b": {Data: []byte("under")}, "c/d": {Data: []byte("x")}}
	for _, name := range []string{"/a", "../a", "a/", "./a", "a//b", ""} {
		_, err := m.Open(name)
		assert.ErrorIs(t, err, fs.ErrNotExist, "%q", name)
		_, refErr := ref.Open(name)
		assert.ErrorIs(t, refErr, fs.ErrNotExist, "fstest: %q", name)
	}
	list := func(fsys fs.FS) map[string]bool {
		es, err := fs.ReadDir(fsys, ".")
		require.NoError(t, err)
		out := map[string]bool{}
		for _, e := range es {
			out[e.Name()] = e.IsDir()
		}
		return out
	}
	assert.Equal(t, map[string]bool{"a": false, "c": true}, list(m))
	assert.Equal(t, list(ref), list(m))
	data, err := fs.ReadFile(m, "a")
	require.NoError(t, err)
	assert.Equal(t, "file", string(data))
}
