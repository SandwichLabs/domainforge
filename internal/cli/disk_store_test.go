//go:build !js

package cli

import (
	"bytes"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/store"
	"github.com/SandwichLabs/domainforge/internal/store/storetest"
)

// Real commands over store.Browser on a backend that stands in for a
// project directory on disk (docs/playground.md, Disk projects): a
// case-insensitive one, and one with links.

const diskDir = "/disk/0123456789abcdef"

// memRun runs args over b with the checkout example's model on -f.
func memRun(t *testing.T, b store.Backend, ids model.IDs, args ...string) result {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(exampleDir, "model.yaml"))
	require.NoError(t, err)
	return runWith(t, Options{
		Seams: SchemaOnly(func(Env) core.SchemaDB { return knownTerms{} }),
		OpenFiles: func(d string) (core.Files, error) {
			require.Equal(t, diskDir, d)
			return store.OpenBrowser(b, d, nil)
		},
		IDs: ids, WorkDir: diskDir,
		ReadFile: func(path string) (io.ReadCloser, error) {
			if path == "model.yaml" {
				return io.NopCloser(bytes.NewReader(data)), nil
			}
			return nil, fs.ErrNotExist
		},
	}, args...)
}

func memOK(t *testing.T, b store.Backend, ids model.IDs, args ...string) string {
	t.Helper()
	r := memRun(t, b, ids, args...)
	require.Equal(t, contract.ExitOK, r.code, "%v: %s%s", args, r.stdout, r.stderr)
	return r.stdout
}

// respelled copies src's tree into a new folding backend with the
// contexts/ordering directory spelled contexts/Ordering and its
// objects/order.yaml spelled objects/Order.yaml: a project renamed by hand
// on a case-insensitive disk (macOS, Windows).
func respelled(t *testing.T, src *storetest.MemBackend) *storetest.MemBackend {
	t.Helper()
	tree, err := src.LoadTree(diskDir)
	require.NoError(t, err)
	b := storetest.NewMemBackend()
	b.Fold = true
	b.Mkdir(diskDir)
	n := 0
	for p, data := range tree.Files {
		if rest, ok := strings.CutPrefix(p, "contexts/ordering/"); ok {
			p = "contexts/Ordering/" + strings.Replace(rest, "objects/order.yaml", "objects/Order.yaml", 1)
			n++
		}
		require.NoError(t, b.Write(diskDir, p, data))
	}
	require.Positive(t, n)
	return b
}

// notFolding hides a folding backend's case-insensitivity from the
// Browser: what store.Browser did before it folded.
type notFolding struct{ *storetest.MemBackend }

func (b notFolding) LoadTree(dir string) (store.Tree, error) {
	t, err := b.MemBackend.LoadTree(dir)
	t.CaseInsensitive = false
	return t, err
}

func exampleOnFoldingDisk(t *testing.T) *storetest.MemBackend {
	t.Helper()
	b := storetest.NewMemBackend()
	b.Fold = true
	b.Mkdir(diskDir)
	ids := seededIDs(3)
	memOK(t, b, ids, "init", "Checkout", "--namespace", "com.example.checkout")
	memOK(t, b, ids, "apply", "-f", "model.yaml")
	return respelled(t, b)
}

// An edit of an object whose file the disk spells another way writes it in
// place and never removes the file it just wrote under the other spelling;
// a Browser that ignored the fold would lose it.
func TestDiskStore_FoldingKeepsTheFileAnEditWrote(t *testing.T) {
	edits := [][]string{
		{"object", "edit", "Ordering.Order", "--description", "Edited on a case-insensitive disk."},
		{"object", "field", "add", "Ordering.Order", "note", "string"},
	}
	for _, args := range edits {
		t.Run(strings.Join(args[:2], " "), func(t *testing.T) {
			b := exampleOnFoldingDisk(t)
			memOK(t, b, seededIDs(4), args...)

			tree, err := b.LoadTree(diskDir)
			require.NoError(t, err)
			order, ok := tree.Files["contexts/Ordering/objects/Order.yaml"]
			require.True(t, ok, "the object's file is still there, under the disk's spelling")
			assert.NotEmpty(t, order)
			for p := range tree.Files {
				assert.False(t, strings.HasPrefix(p, "contexts/ordering/"), "no second spelling: %s", p)
			}
			memOK(t, b, seededIDs(5), "validate", "--check")
			show := memOK(t, b, seededIDs(5), "object", "show", "Ordering.Order", "--json")
			if args[1] == "edit" {
				assert.Contains(t, show, "Edited on a case-insensitive disk.")
			} else {
				assert.Contains(t, show, `"note"`)
			}
		})
	}

	t.Run("control: without folding the edit removes what it wrote", func(t *testing.T) {
		b := exampleOnFoldingDisk(t)
		r := memRun(t, notFolding{b}, seededIDs(4), edits[0]...)
		tree, err := b.LoadTree(diskDir)
		require.NoError(t, err)
		_, kept := tree.Files["contexts/Ordering/objects/Order.yaml"]
		assert.Equal(t, contract.ExitOK, r.code, r.stdout+r.stderr)
		assert.False(t, kept, "the unfolded Browser wrote the file in place, then removed it as the old spelling: what folding prevents")
	})
}

// The example built through the browser's Files on a case-insensitive disk
// prints and writes what it does on a real disk, a second generation
// changes nothing, a second apply changes nothing, and export then apply
// is a no-op.
func TestDiskStore_FoldingRoundTrips(t *testing.T) {
	steps := [][]string{
		{"init", "Checkout", "--namespace", "com.example.checkout"},
		{"apply", "-f", "model.yaml", "--json"},
		{"object", "edit", "Ordering.Order", "--description", "An order, from the playground."},
		{"object", "field", "add", "Ordering.Order", "note", "string"},
		{"gen", "all"},
		{"gen", "all", "--json"},
	}
	plain, folding := storetest.NewMemBackend(), storetest.NewMemBackend()
	folding.Fold = true
	plain.Mkdir(diskDir)
	folding.Mkdir(diskDir)
	pIDs, fIDs := seededIDs(7), seededIDs(7)
	for _, args := range steps {
		want := memOK(t, plain, pIDs, args...)
		got := memOK(t, folding, fIDs, args...)
		assert.Equal(t, want, got, "%v prints the same", args)
	}
	pt, err := plain.LoadTree(diskDir)
	require.NoError(t, err)
	ft, err := folding.LoadTree(diskDir)
	require.NoError(t, err)
	assert.Equal(t, pt.Files, ft.Files, "byte-equal trees")

	r := memRun(t, folding, fIDs, "apply", "-f", "model.yaml", "--check")
	assert.Equal(t, contract.ExitInvalid, r.code, "apply of the original model would change the edited project: %s", r.stdout)

	export := memOK(t, folding, fIDs, "export")
	dry := runWith(t, Options{
		Seams:     SchemaOnly(func(Env) core.SchemaDB { return knownTerms{} }),
		OpenFiles: func(d string) (core.Files, error) { return store.OpenBrowser(folding, d, nil) },
		IDs:       fIDs, WorkDir: diskDir,
		ReadFile: func(string) (io.ReadCloser, error) { return io.NopCloser(strings.NewReader(export)), nil },
	}, "apply", "-f", "export.yaml", "--check")
	assert.Equal(t, contract.ExitOK, dry.code, "export then apply is a no-op: %s%s", dry.stdout, dry.stderr)
	after, err := folding.LoadTree(diskDir)
	require.NoError(t, err)
	assert.Equal(t, ft.Files, after.Files)
}

// A generated output that is a symbolic link on disk is never written
// through or replaced from the playground (natively gen replaces it): the
// run fails, the link stays, and nothing is left beside it.
func TestDiskStore_GenRefusesALinkedOutput(t *testing.T) {
	b := storetest.NewMemBackend()
	b.Mkdir(diskDir)
	ids := seededIDs(3)
	memOK(t, b, ids, "init", "Checkout", "--namespace", "com.example.checkout")
	memOK(t, b, ids, "apply", "-f", "model.yaml")
	memOK(t, b, ids, "gen", "all")
	tree, err := b.LoadTree(diskDir)
	require.NoError(t, err)
	before := len(tree.Files)
	require.NoError(t, b.Remove(diskDir, "gen/openapi.yaml"))
	b.AddLink(diskDir, "gen/openapi.yaml", "/etc/passwd")

	r := memRun(t, b, ids, "gen", "all", "--json")
	assert.Equal(t, contract.ExitUnavailable, r.code, r.stdout)
	assert.Contains(t, r.stdout, "symbolic link")
	tree, err = b.LoadTree(diskDir)
	require.NoError(t, err)
	assert.Equal(t, "/etc/passwd", tree.Links["gen/openapi.yaml"])
	assert.Len(t, tree.Files, before-1, "no file written in its place, no temp file left")

	// A link at a parent: gen's own check refuses before any write.
	b2 := storetest.NewMemBackend()
	b2.Mkdir(diskDir)
	memOK(t, b2, ids, "init", "Checkout", "--namespace", "com.example.checkout")
	memOK(t, b2, ids, "apply", "-f", "model.yaml")
	b2.AddLink(diskDir, "gen/schemas", "/tmp")
	r = memRun(t, b2, ids, "gen", "all", "--json")
	assert.NotEqual(t, contract.ExitOK, r.code, r.stdout)
	tree, err = b2.LoadTree(diskDir)
	require.NoError(t, err)
	for p := range tree.Files {
		assert.False(t, strings.HasPrefix(p, "gen/schemas/"), p)
	}
}
