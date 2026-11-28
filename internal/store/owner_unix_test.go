//go:build unix

package store

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The current user's own files are trusted; a missing entry is not.
func TestTrust_OwnFilesAndMissing(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	f := filepath.Join(dir, "domainforge.yaml")
	require.NoError(t, os.WriteFile(f, []byte("x: 1\n"), 0o644))
	trusted := Trust(dir)
	assert.True(t, trusted(f))
	assert.False(t, trusted(filepath.Join(dir, "missing")))
	if os.Geteuid() != 0 {
		// /etc/passwd's owner is root: trusted too.
		if _, err := os.Lstat("/etc/passwd"); err == nil {
			assert.True(t, trusted("/etc/passwd"))
		}
	}
}
