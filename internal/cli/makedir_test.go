package cli

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/model/modeltest"
)

// A make that fails part way leaves none of the directories it made; one
// that was there stays.
func TestMakeDir_PartialFailureCleansUp(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(base, "kept"), 0o755))
	dir := filepath.Join(base, "kept", "a", "b", "c")
	mk := func(string) error { // makes two levels, then fails
		if err := os.MkdirAll(filepath.Join(base, "kept", "a", "b"), 0o755); err != nil {
			return err
		}
		return errors.New("no space left")
	}
	_, _, err := makeDir(mk, dir)
	require.Error(t, err)
	_, err = os.Stat(filepath.Join(base, "kept", "a"))
	assert.ErrorIs(t, err, os.ErrNotExist, "what it made is gone")
	_, err = os.Stat(filepath.Join(base, "kept"))
	assert.NoError(t, err, "what was there stays")

	_, made, err := makeDir(func(d string) error { return os.MkdirAll(d, 0o755) }, dir)
	require.NoError(t, err)
	assert.Equal(t, []string{dir, filepath.Dir(dir), filepath.Join(base, "kept", "a")}, made, "deepest first")
	require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(dir), "x"), nil, 0o644))
	removeMade(made)
	_, err = os.Stat(filepath.Dir(dir))
	assert.NoError(t, err, "a directory with a file in it stays, and its parents")
}

// madeFiles is always an fs.ReadLinkFS, so its Lstat is the one every
// link check sees: over files without one it is model.Lstat's listing
// fallback. Before, it fell back to fs.Stat and reported the link's
// target (a directory) instead of the link.
func TestMadeFiles_LstatNeverFollows(t *testing.T) {
	t.Parallel()
	m := modeltest.NewMemFS(map[string]string{"elsewhere/x": "x"})
	m.Link("gen", "elsewhere")
	info, err := madeFiles{Files: m}.Lstat("gen")
	require.NoError(t, err)
	assert.NotZero(t, info.Mode()&fs.ModeSymlink, "the link, not its target")
	info, err = madeFiles{Files: modeltest.LinkFS{MemFS: m}}.Lstat("gen")
	require.NoError(t, err)
	assert.NotZero(t, info.Mode()&fs.ModeSymlink)
}
