package modeltest

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// CopyTree copies the files under src for which keep (given the
// slash-separated path relative to src) is true to dst.
func CopyTree(t *testing.T, src, dst string, keep func(string) bool) {
	t.Helper()
	require.NoError(t, fs.WalkDir(os.DirFS(src), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !keep(p) {
			return err
		}
		data, err := os.ReadFile(filepath.Join(src, p))
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Join(dst, filepath.Dir(p)), 0o755); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dst, p), data, 0o644)
	}))
}

// CopyProject copies the project under src (examples/checkout, spec/) to
// dst without a model.yaml: the example's apply document, which the loader
// ignores and which a test that applies or exports would otherwise find as
// a file in the project.
func CopyProject(t *testing.T, src, dst string) {
	t.Helper()
	CopyTree(t, src, dst, func(p string) bool { return p != "model.yaml" })
}
