package store

import (
	"errors"
	"io/fs"
	"strconv"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
)

const dir = "/projects/shop"

func loaded(t *testing.T, b *MemBackend, locked error) *Browser {
	t.Helper()
	f, err := OpenBrowser(b, dir, locked)
	require.NoError(t, err)
	return f
}

func TestBrowser_IsAnFS(t *testing.T) {
	b := NewMemBackend()
	b.Mkdir(dir)
	require.NoError(t, b.Write(dir, "domainforge.yaml", []byte("project: {}\n")))
	require.NoError(t, b.Write(dir, "contexts/sales/order.yaml", []byte("name: Order\n")))
	require.NoError(t, b.Write(dir, "contexts/sales/flows/checkout.yaml", []byte("x\n")))
	b.Mkdir(dir + "/empty")
	f := loaded(t, b, nil)
	require.NoError(t, fstest.TestFS(f, "domainforge.yaml", "contexts/sales/order.yaml", "contexts/sales/flows/checkout.yaml", "empty"))
}

func TestBrowser_WritesGoThroughAndOnlyThenChangeMemory(t *testing.T) {
	b := NewMemBackend()
	b.Mkdir(dir)
	f := loaded(t, b, nil)
	require.NoError(t, f.WriteFile("contexts/sales/order.yaml", []byte("a")))
	got, err := f.ReadFile("contexts/sales/order.yaml")
	require.NoError(t, err)
	assert.Equal(t, "a", string(got))
	assert.Equal(t, "a", string(loaded(t, b, nil).files["contexts/sales/order.yaml"]), "the backend has it")

	assert.ErrorIs(t, f.WriteNew("contexts/sales/order.yaml", []byte("b")), fs.ErrExist)
	assert.ErrorIs(t, f.WriteNew("contexts/sales", []byte("b")), fs.ErrExist, "a directory is in the way")
	require.NoError(t, f.WriteNew("contexts/sales/.order.yaml.1.tmp", []byte("new")))
	require.NoError(t, f.Rename("contexts/sales/.order.yaml.1.tmp", "contexts/sales/order.yaml"))
	got, _ = f.ReadFile("contexts/sales/order.yaml")
	assert.Equal(t, "new", string(got))
	_, err = f.ReadFile("contexts/sales/.order.yaml.1.tmp")
	assert.ErrorIs(t, err, fs.ErrNotExist)

	boom := errors.New("quota exceeded")
	b.Fail = func(string, string) error { return boom }
	assert.ErrorIs(t, f.WriteFile("contexts/sales/order.yaml", []byte("lost")), boom)
	assert.ErrorIs(t, f.WriteNew("x.yaml", []byte("lost")), boom)
	assert.ErrorIs(t, f.Rename("contexts/sales/order.yaml", "y.yaml"), boom)
	assert.ErrorIs(t, f.Remove("contexts/sales/order.yaml"), boom)
	got, _ = f.ReadFile("contexts/sales/order.yaml")
	assert.Equal(t, "new", string(got), "a failed write leaves memory as the backend is")
	_, err = f.ReadFile("x.yaml")
	assert.ErrorIs(t, err, fs.ErrNotExist)
	b.Fail = nil

	assert.Error(t, f.Remove("contexts/sales"), "not empty")
	require.NoError(t, f.Remove("contexts/sales/order.yaml"))
	require.NoError(t, f.Remove("contexts/sales"))
	assert.ErrorIs(t, f.Remove("contexts/sales"), fs.ErrNotExist)
	assert.Error(t, f.WriteFile("../escape", nil))
	assert.Error(t, f.WriteFile("/abs", nil))
	require.NoError(t, f.WriteFile("file", nil))
	assert.Error(t, f.WriteFile("file/under", nil), "a path under a file")
}

func TestBrowser_ReadOnlyRefusesEveryWrite(t *testing.T) {
	b := NewMemBackend()
	b.Mkdir(dir)
	require.NoError(t, b.Write(dir, "a.yaml", []byte("a")))
	writes := 0
	b.Fail = func(string, string) error { writes++; return nil }
	f := loaded(t, b, Locked("shop"))
	for _, err := range []error{
		f.WriteFile("a.yaml", nil), f.WriteNew("b.yaml", nil), f.Rename("a.yaml", "c.yaml"), f.Remove("a.yaml"),
	} {
		assert.Equal(t, contract.ExitConflict, contract.ExitCode(err))
		assert.Equal(t, CodeLocked, contract.ProblemsOf(err)[0].Code)
	}
	assert.Zero(t, writes, "nothing reached the backend")
	got, err := f.ReadFile("a.yaml")
	require.NoError(t, err)
	assert.Equal(t, "a", string(got), "reads work")
}

func TestBrowser_LoadIsCapped(t *testing.T) {
	b := NewMemBackend()
	b.Mkdir(dir)
	for i := range MaxBrowserFiles + 1 {
		require.NoError(t, b.Write(dir, "f"+strconv.Itoa(i%26)+"/"+strconv.Itoa(i), nil))
	}
	_, err := OpenBrowser(b, dir, nil)
	assert.Equal(t, "project.too_large", contract.ProblemsOf(err)[0].Code)
	_, err = OpenBrowser(b, "/projects/missing", nil)
	assert.ErrorIs(t, err, fs.ErrNotExist)
}
