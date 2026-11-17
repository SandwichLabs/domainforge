//go:build !js

package store

import (
	"io/fs"
	"os"
	"path/filepath"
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

	dir := t.TempDir()
	dst, err := Open(dir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = dst.Close() })
	ch, err := model.Save(p, dst, model.SystemULIDs())
	require.NoError(t, err)
	assert.Len(t, ch.Writes, 11)

	require.NoError(t, fs.WalkDir(src, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || name == "model.yaml" {
			return err
		}
		want, err := src.ReadFile(name)
		require.NoError(t, err)
		got, err := dst.ReadFile(name)
		require.NoError(t, err, name)
		assert.Equal(t, string(want), string(got), name)
		return nil
	}))

	p.Contexts[1].Name = "Billing"
	model.RewriteStaleNames(p)
	_, err = model.Save(p, dst, model.SystemULIDs())
	require.NoError(t, err)
	_, err = os.Stat(filepath.Join(dir, "contexts", "payments"))
	assert.ErrorIs(t, err, fs.ErrNotExist)
	_, err = os.Stat(filepath.Join(dir, "contexts", "billing", "objects", "payment.yaml"))
	assert.NoError(t, err)
}
