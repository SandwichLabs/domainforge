package modeltest

import (
	"io/fs"
	"os"
	"path"
	"testing"

	"github.com/stretchr/testify/require"
)

// RootFS is a Files over a directory (os.Root), as store.OSFiles is.
type RootFS struct {
	root *os.Root
	fs.ReadFileFS
}

// OpenRoot opens dir as a RootFS, closed when the test ends.
func OpenRoot(t *testing.T, dir string) RootFS {
	t.Helper()
	r, err := os.OpenRoot(dir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })
	rfs, ok := r.FS().(fs.ReadFileFS)
	require.True(t, ok)
	return RootFS{r, rfs}
}

func (f RootFS) WriteFile(name string, data []byte) error {
	if dir := path.Dir(name); dir != "." {
		if err := f.root.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	return f.root.WriteFile(name, data, 0o644)
}

func (f RootFS) WriteNew(name string, data []byte) error {
	if _, err := f.root.Lstat(name); err == nil {
		return fs.ErrExist
	}
	return f.WriteFile(name, data)
}

func (f RootFS) Rename(oldname, newname string) error { return f.root.Rename(oldname, newname) }
func (f RootFS) Remove(name string) error             { return f.root.Remove(name) }

// Lstat and ReadLink make RootFS an fs.ReadLinkFS, as the native store
// is.
func (f RootFS) Lstat(name string) (fs.FileInfo, error) { return f.root.Lstat(name) }
func (f RootFS) ReadLink(name string) (string, error)   { return f.root.Readlink(name) }
