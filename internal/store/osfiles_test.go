//go:build !js

package store

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/model"
)

func TestOSFiles_RoundTripsAFile(t *testing.T) {
	f, err := Open(t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = f.Close() })

	require.NoError(t, f.WriteFile("domainforge.yaml", []byte("name: checkout\n")))
	got, err := f.ReadFile("domainforge.yaml")
	require.NoError(t, err)
	assert.Equal(t, "name: checkout\n", string(got))

	require.NoError(t, f.Remove("domainforge.yaml"))
	_, err = f.ReadFile("domainforge.yaml")
	assert.Error(t, err)
}

func TestOSFiles_RefusesToEscapeTheProject(t *testing.T) {
	f, err := Open(t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = f.Close() })

	assert.Error(t, f.WriteFile("../escaped.yaml", []byte("x")))
}

func TestOSFiles_WriteFileCreatesParents(t *testing.T) {
	f, err := Open(t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = f.Close() })

	require.NoError(t, f.WriteFile("contexts/ordering/objects/order.yaml", []byte("name: Order\n")))
	got, err := f.ReadFile("contexts/ordering/objects/order.yaml")
	require.NoError(t, err)
	assert.Equal(t, "name: Order\n", string(got))
}

// The checkout example through the real filesystem: loaded, saved into a
// fresh directory byte for byte, then a context rename moves its directory
// and leaves no empty one behind.
func TestOSFiles_SavesTheCheckoutExample(t *testing.T) {
	src, err := Open("../../examples/checkout")
	require.NoError(t, err)
	t.Cleanup(func() { _ = src.Close() })
	p, err := model.Load(src)
	require.NoError(t, err)

	p.Detach() // written to another directory
	dir := t.TempDir()
	dst, err := Open(dir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = dst.Close() })
	ch, err := model.Save(p, dst, model.SystemULIDs())
	require.NoError(t, err)
	assert.Len(t, ch.Files, 17)

	require.NoError(t, fs.WalkDir(src, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || name == "model.yaml" || strings.HasPrefix(name, "gen/") {
			return err
		}
		want, err := src.ReadFile(name)
		require.NoError(t, err)
		got, err := dst.ReadFile(name)
		require.NoError(t, err, name)
		assert.Equal(t, string(want), string(got), name)
		return nil
	}))

	require.NoError(t, model.RenameContext(p, p.Contexts[1], "Billing"))
	require.NoError(t, model.RenameObject(p, p.Contexts[0].Objects[1], "Amount")) // Money
	ch, err = model.Save(p, dst, model.SystemULIDs())
	require.NoError(t, err)
	_, err = os.Stat(filepath.Join(dir, "contexts", "payments"))
	assert.ErrorIs(t, err, fs.ErrNotExist, "the emptied context directory is removed")
	_, err = os.Stat(filepath.Join(dir, "contexts", "billing", "objects", "payment.yaml"))
	assert.NoError(t, err)
	_, err = os.Stat(filepath.Join(dir, "contexts", "ordering", "objects", "money.yaml"))
	assert.ErrorIs(t, err, fs.ErrNotExist)
	moves := 0
	for _, c := range ch.Files {
		if c.Op == model.OpMove {
			moves++
		}
	}
	assert.Equal(t, 3, moves)
	entries, err := os.ReadDir(filepath.Join(dir, "contexts", "ordering", "objects"))
	require.NoError(t, err)
	for _, e := range entries {
		assert.NotContains(t, e.Name(), ".tmp", "no temporary files left")
	}

	again, err := model.Load(dst)
	require.NoError(t, err)
	ch, err = model.Save(again, dst, model.SystemULIDs())
	require.NoError(t, err)
	assert.True(t, ch.Empty())
}

func TestOSFiles_RenameReplacesItsTarget(t *testing.T) {
	f, err := Open(t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = f.Close() })
	require.NoError(t, f.WriteFile("a/x.yaml", []byte("old")))
	require.NoError(t, f.WriteFile("a/.x.yaml.tmp", []byte("new")))
	require.NoError(t, f.Rename("a/.x.yaml.tmp", "a/x.yaml"))
	got, err := f.ReadFile("a/x.yaml")
	require.NoError(t, err)
	assert.Equal(t, "new", string(got))
	require.NoError(t, f.Remove("a/x.yaml"))
	require.NoError(t, f.Remove("a"))
}

// Saving through a symlinked domainforge.yaml writes through the link, and
// a replaced file keeps its permissions.
func TestOSFiles_SaveKeepsSymlinksAndModes(t *testing.T) {
	src, err := Open("../../examples/checkout")
	require.NoError(t, err)
	t.Cleanup(func() { _ = src.Close() })
	dir := t.TempDir()
	require.NoError(t, fs.WalkDir(src, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || name == "model.yaml" {
			return err
		}
		if d.IsDir() {
			return os.MkdirAll(filepath.Join(dir, name), 0o755)
		}
		data, err := src.ReadFile(name)
		require.NoError(t, err)
		return os.WriteFile(filepath.Join(dir, name), data, 0o600)
	}))
	// os.Root refuses links that leave the project, so the shared file is
	// inside it.
	require.NoError(t, os.Mkdir(filepath.Join(dir, "config"), 0o755))
	shared := filepath.Join(dir, "config", "shared.yaml")
	require.NoError(t, os.Rename(filepath.Join(dir, model.ProjectFile), shared))
	require.NoError(t, os.Symlink("config/shared.yaml", filepath.Join(dir, model.ProjectFile)))

	f, err := Open(dir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = f.Close() })
	p, err := model.Load(f)
	require.NoError(t, err)
	p.Name = "Checkout Two"
	p.Glossary[0].Definition = "Changed."
	_, err = model.Save(p, f, model.SystemULIDs())
	require.NoError(t, err)

	info, err := os.Lstat(filepath.Join(dir, model.ProjectFile))
	require.NoError(t, err)
	assert.NotZero(t, info.Mode()&fs.ModeSymlink, "still a symlink")
	data, err := os.ReadFile(shared)
	require.NoError(t, err)
	assert.Contains(t, string(data), "name: Checkout Two")
	info, err = os.Stat(filepath.Join(dir, model.GlossaryFile))
	require.NoError(t, err)
	assert.Equal(t, fs.FileMode(0o600), info.Mode().Perm())
}
