package store_test

import (
	"errors"
	"io/fs"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/SandwichLabs/domainforge/internal/store"
	"github.com/SandwichLabs/domainforge/internal/store/storetest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
)

const dir = "/projects/shop"

func loaded(t *testing.T, b *storetest.MemBackend, locked error) *store.Browser {
	t.Helper()
	f, err := store.OpenBrowser(b, dir, locked)
	require.NoError(t, err)
	return f
}

func TestBrowser_IsAnFS(t *testing.T) {
	b := storetest.NewMemBackend()
	b.Mkdir(dir)
	require.NoError(t, b.Write(dir, "domainforge.yaml", []byte("project: {}\n")))
	require.NoError(t, b.Write(dir, "contexts/sales/order.yaml", []byte("name: Order\n")))
	require.NoError(t, b.Write(dir, "contexts/sales/flows/checkout.yaml", []byte("x\n")))
	b.Mkdir(dir + "/empty")
	f := loaded(t, b, nil)
	require.NoError(t, fstest.TestFS(f, "domainforge.yaml", "contexts/sales/order.yaml", "contexts/sales/flows/checkout.yaml", "empty"))
}

func TestBrowser_WritesGoThroughAndOnlyThenChangeMemory(t *testing.T) {
	b := storetest.NewMemBackend()
	b.Mkdir(dir)
	f := loaded(t, b, nil)
	require.NoError(t, f.WriteFile("contexts/sales/order.yaml", []byte("a")))
	got, err := f.ReadFile("contexts/sales/order.yaml")
	require.NoError(t, err)
	assert.Equal(t, "a", string(got))
	fresh, err := loaded(t, b, nil).ReadFile("contexts/sales/order.yaml")
	require.NoError(t, err)
	assert.Equal(t, "a", string(fresh), "the backend has it")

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
	b := storetest.NewMemBackend()
	b.Mkdir(dir)
	require.NoError(t, b.Write(dir, "a.yaml", []byte("a")))
	writes := 0
	b.Fail = func(string, string) error { writes++; return nil }
	f := loaded(t, b, store.Locked("shop"))
	for _, err := range []error{
		f.WriteFile("a.yaml", nil), f.WriteNew("b.yaml", nil), f.Rename("a.yaml", "c.yaml"), f.Remove("a.yaml"),
	} {
		assert.Equal(t, contract.ExitConflict, contract.ExitCode(err))
		assert.Equal(t, store.CodeLocked, contract.ProblemsOf(err)[0].Code)
	}
	assert.Zero(t, writes, "nothing reached the backend")
	got, err := f.ReadFile("a.yaml")
	require.NoError(t, err)
	assert.Equal(t, "a", string(got), "reads work")
}

func TestBrowser_LoadIsCapped(t *testing.T) {
	b := storetest.NewMemBackend()
	b.Mkdir(dir)
	// 26 directories and the files under them: entries count both.
	for i := range store.MaxBrowserEntries - 26 + 1 {
		require.NoError(t, b.Write(dir, "f"+strconv.Itoa(i%26)+"/"+strconv.Itoa(i), nil))
	}
	_, err := store.OpenBrowser(b, dir, nil)
	assert.Equal(t, "project.too_large", contract.ProblemsOf(err)[0].Code)
	assert.Equal(t, contract.ExitUsage, contract.ExitCode(err))
	_, err = store.OpenBrowser(b, "/projects/missing", nil)
	assert.ErrorIs(t, err, fs.ErrNotExist)

	// Depth: 32 directories along a path load, 33 do not, with or without
	// a file at the bottom.
	deep := func(n int) string {
		parts := make([]string, n)
		for i := range parts {
			parts[i] = "d"
		}
		return strings.Join(parts, "/")
	}
	ok := storetest.NewMemBackend()
	ok.Mkdir(dir)
	require.NoError(t, ok.Write(dir, deep(store.MaxBrowserDepth)+"/x.yaml", nil))
	_, err = store.OpenBrowser(ok, dir, nil)
	require.NoError(t, err)
	for _, name := range []string{deep(store.MaxBrowserDepth+1) + "/x.yaml"} {
		over := storetest.NewMemBackend()
		over.Mkdir(dir)
		require.NoError(t, over.Write(dir, name, nil))
		_, err = store.OpenBrowser(over, dir, nil)
		assert.Equal(t, "project.too_large", contract.ProblemsOf(err)[0].Code)
	}
	empty := storetest.NewMemBackend()
	empty.Mkdir(dir)
	empty.Mkdir(dir + "/" + deep(store.MaxBrowserDepth+1))
	_, err = store.OpenBrowser(empty, dir, nil)
	assert.Equal(t, "project.too_large", contract.ProblemsOf(err)[0].Code, "an empty directory too deep")
}

func TestBrowser_WroteTracksWrites(t *testing.T) {
	b := storetest.NewMemBackend()
	b.Mkdir(dir)
	require.NoError(t, b.Write(dir, "a.yaml", []byte("a")))
	f := loaded(t, b, nil)
	_, _ = f.ReadFile("a.yaml")
	assert.False(t, f.Wrote(), "reads are not writes")
	require.NoError(t, f.WriteFile("b.yaml", []byte("b")))
	assert.True(t, f.Wrote())
	ro := loaded(t, b, store.Locked("shop"))
	_ = ro.WriteFile("c.yaml", nil)
	assert.False(t, ro.Wrote(), "a refused write reached nothing")
}

// Lstat is Stat (OPFS has no links) and ReadLink says no name is a link,
// so model.Lstat asks it directly instead of listing a directory per write.
func TestBrowser_LstatIsStat(t *testing.T) {
	b := storetest.NewMemBackend()
	b.Mkdir(dir)
	f := loaded(t, b, nil)
	require.NoError(t, f.WriteFile("contexts/a/x.yaml", []byte("x")))
	var _ fs.ReadLinkFS = f
	info, err := f.Lstat("contexts/a/x.yaml")
	require.NoError(t, err)
	assert.True(t, info.Mode().IsRegular())
	assert.Equal(t, int64(1), info.Size())
	info, err = f.Lstat("contexts/a")
	require.NoError(t, err)
	assert.True(t, info.IsDir())
	_, err = f.Lstat("missing")
	assert.ErrorIs(t, err, fs.ErrNotExist)
	_, err = f.Lstat("../x")
	assert.ErrorIs(t, err, fs.ErrInvalid)
	_, err = f.ReadLink("contexts/a/x.yaml")
	assert.ErrorIs(t, err, fs.ErrInvalid)
	_, err = f.ReadLink("missing")
	assert.ErrorIs(t, err, fs.ErrNotExist)
}
