//go:build !js

package model_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/model/modeltest"
)

// A directory whose parent was swapped for a link (between a plan and its
// apply) is never removed through it: DirFS's os.Remove would follow the
// link, so RemoveEmptyDirs checks the whole way, not the directory alone.
func TestRemoveEmptyDirs_NeverThroughALinkedParent(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "real", "b"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "own", "b"), 0o755))
	require.NoError(t, os.Symlink("real", filepath.Join(dir, "a")))
	removed, err := model.RemoveEmptyDirs(modeltest.NewDirFS(dir), []string{"a/b", "own/b"})
	require.NoError(t, err)
	assert.Equal(t, []string{"own/b"}, removed, "only the directory with no link on its way")
	_, err = os.Stat(filepath.Join(dir, "real", "b"))
	require.NoError(t, err, "the link's target is untouched")
}
