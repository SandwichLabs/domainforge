//go:build !js

package bundle_test

import (
	"io/fs"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/bundle"
	"github.com/SandwichLabs/domainforge/internal/store"
	"github.com/SandwichLabs/domainforge/internal/store/storetest"
)

// diskLike is a project on a backend that stands in for a directory on
// disk, with the entries a disk project's tree skips: seen, never read.
func diskLike(t *testing.T, mem *storetest.MemBackend) *store.Browser {
	t.Helper()
	f, err := store.OpenBrowser(mem, "/disk/x", nil)
	require.NoError(t, err)
	return f
}

func skippedProject(t *testing.T) *storetest.MemBackend {
	t.Helper()
	mem := storetest.NewMemBackend()
	mem.Mkdir("/disk/x")
	require.NoError(t, mem.Write("/disk/x", "domainforge.yaml", []byte(project)))
	require.NoError(t, mem.Write("/disk/x", "gen/openapi.yaml", []byte("openapi: 3.1.0\n")))
	for _, s := range []store.Skipped{
		{Path: ".env", Kind: store.SkipFile, Size: 40, Why: "dot file"},
		{Path: ".gitignore", Kind: store.SkipFile, Size: 12, Why: "dot file"},
		{Path: "gen/.secret", Kind: store.SkipFile, Size: 7, Why: "dot file"},
		{Path: ".github", Kind: store.SkipDir, Why: "dot directory"},    // with contents on disk, never walked
		{Path: "gen/.cache", Kind: store.SkipDir, Why: "dot directory"}, // inside the layout
		{Path: "gen/node_modules", Kind: store.SkipDir, Why: "node_modules"},
		{Path: "gen/big.bin", Kind: store.SkipFile, Size: 17 << 20, Why: "over 16 MiB"},
		{Path: "contexts/a/fifo", Kind: store.SkipOther, Why: "not a regular file"},
	} {
		mem.AddSkipped("/disk/x", s)
	}
	return mem
}

// Skipped entries are seen, never read: the fingerprint counts them by
// name (and a file by size) without reading them, and the export leaves
// them out (a .env is never exported).
func TestSkippedEntries_FingerprintAndExport(t *testing.T) {
	mem := skippedProject(t)
	stamp, err := bundle.Fingerprint(diskLike(t, mem))
	require.NoError(t, err, "nothing skipped is read")
	again, err := bundle.Fingerprint(diskLike(t, mem))
	require.NoError(t, err)
	assert.Equal(t, stamp, again)

	e, err := bundle.Export(diskLike(t, mem), false)
	require.NoError(t, err)
	assert.Equal(t, []string{"domainforge.yaml", "gen/openapi.yaml"}, e.Files)
	e, err = bundle.Export(diskLike(t, mem), true)
	require.NoError(t, err)
	assert.Empty(t, e.Files)

	// A skipped file's size counts; a skipped directory's name counts.
	mem.AddSkipped("/disk/x", store.Skipped{Path: ".env", Kind: store.SkipFile, Size: 41, Why: "dot file"})
	grown, err := bundle.Fingerprint(diskLike(t, mem))
	require.NoError(t, err)
	assert.NotEqual(t, stamp, grown)
	mem.AddSkipped("/disk/x", store.Skipped{Path: "gen/.cache2", Kind: store.SkipDir, Why: "dot directory"})
	more, err := bundle.Fingerprint(diskLike(t, mem))
	require.NoError(t, err)
	assert.NotEqual(t, grown, more)
}

// Without skipped entries (OPFS) the fingerprint is what it always was.
func TestSkippedEntries_NoneLeavesTheFingerprint(t *testing.T) {
	mem := storetest.NewMemBackend()
	mem.Mkdir("/disk/x")
	require.NoError(t, mem.Write("/disk/x", "domainforge.yaml", []byte(project)))
	f := diskLike(t, mem)
	got, err := bundle.Fingerprint(f)
	require.NoError(t, err)
	plain, err := bundle.Fingerprint(fsOnly{f})
	require.NoError(t, err)
	assert.Equal(t, plain, got)
}

// fsOnly hides the Browser's Skipped (and every other method but fs.FS's).
type fsOnly struct{ f *store.Browser }

func (o fsOnly) Open(name string) (fs.File, error) { return o.f.Open(name) }
