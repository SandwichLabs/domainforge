package modeltest

import (
	"io/fs"
	"os"
	"path/filepath"
)

// DirFS is a model.FS on a directory, for the tests. It goes through the
// OS paths, so unlike RootFS it follows symbolic links.
type DirFS struct {
	fs.FS
	dir string
}

// NewDirFS is a DirFS on dir.
func NewDirFS(dir string) DirFS { return DirFS{os.DirFS(dir), dir} }

func (d DirFS) ReadFile(name string) ([]byte, error) { return fs.ReadFile(d.FS, name) }

func (d DirFS) WriteFile(name string, data []byte) error {
	p := filepath.Join(d.dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, data, 0o644)
}

func (d DirFS) WriteNew(name string, data []byte) error {
	p := filepath.Join(d.dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

func (d DirFS) Rename(o, n string) error {
	return os.Rename(filepath.Join(d.dir, filepath.FromSlash(o)), filepath.Join(d.dir, filepath.FromSlash(n)))
}

func (d DirFS) Remove(name string) error {
	return os.Remove(filepath.Join(d.dir, filepath.FromSlash(name)))
}
