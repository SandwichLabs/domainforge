//go:build !js

package store

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// MakeDir makes the missing names under the nearest directory, never
// through a link there; a directory that exists, even named by a link,
// is fine, as with MkdirAll.
func TestMakeDir_NeverThroughALink(t *testing.T) {
	base := t.TempDir()
	require.NoError(t, MakeDir(filepath.Join(base, "a", "b")))
	info, err := os.Stat(filepath.Join(base, "a", "b"))
	require.NoError(t, err)
	assert.True(t, info.IsDir())

	other := filepath.Join(base, "other")
	require.NoError(t, os.Mkdir(other, 0o755))
	link := filepath.Join(base, "link")
	require.NoError(t, os.Symlink(other, link))
	assert.Error(t, MakeDir(filepath.Join(link, "new")))
	entries, err := os.ReadDir(other)
	require.NoError(t, err)
	assert.Empty(t, entries)
	assert.NoError(t, MakeDir(link), "an existing directory named by a link")

	file := filepath.Join(base, "file")
	require.NoError(t, os.WriteFile(file, nil, 0o644))
	assert.Error(t, MakeDir(file))
	assert.Error(t, MakeDir(filepath.Join(file, "sub")))
}
