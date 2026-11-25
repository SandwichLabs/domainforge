//go:build unix

package store

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/model"
)

// A FIFO among a project's or an import's files is refused, never opened
// (an open would block until a writer came).
func TestOpen_FIFOIsRefusedNotOpened(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	proj := filepath.Join(base, "condo")
	writeProject(t, proj, "gov.condo")
	imp := filepath.Join(base, "rlto")
	writeProject(t, imp, "gov.rlto")
	for _, dir := range []string{proj, imp} {
		require.NoError(t, syscall.Mkfifo(filepath.Join(dir, "glossary.yaml"), 0o644))
	}
	files, err := Open(proj)
	require.NoError(t, err)
	defer func() { _ = files.Close() }()
	_, err = model.Load(files)
	assert.ErrorIs(t, err, errSpecial)

	d, err := NewImports([]string{base}).Open(proj, "../rlto")
	require.NoError(t, err)
	defer func() { _ = d.Close() }()
	_, err = model.Load(d.FS)
	assert.ErrorIs(t, err, errSpecial)
}

// A root that is a link to / or to the home directory allows nothing.
func TestNewImports_LinkedRootToEverything(t *testing.T) {
	base := t.TempDir()
	home, err := os.UserHomeDir()
	require.NoError(t, err)
	for name, target := range map[string]string{"slash": "/", "home": home} {
		link := filepath.Join(base, name)
		require.NoError(t, os.Symlink(target, link))
		assert.Empty(t, NewImports([]string{link}).roots, name)
	}
}
