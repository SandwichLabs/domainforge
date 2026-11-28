//go:build unix

package core

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/model"
)

// A FIFO named domainforge.yaml in a parent ends the search without being
// opened (an open would block).
func TestFindProject_FIFOParent(t *testing.T) {
	t.Parallel()
	top, home := scratch(t)
	require.NoError(t, syscall.Mkfifo(filepath.Join(top, model.ProjectFile), 0o644))
	start := filepath.Join(top, "sub")
	require.NoError(t, os.MkdirAll(start, 0o755))
	s := find(start, home, nil)
	assert.Empty(t, s.Dir)
	assert.Contains(t, s.Stop, "not a regular file")
}
