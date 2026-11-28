package core

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/model/modeltest"
)

// checkoutMem is the checkout example in a MemFS (no fs.ReadLinkFS), and
// the same as a LinkFS (with it).
func checkoutMem(t *testing.T) *modeltest.MemFS {
	t.Helper()
	root := filepath.Join("..", "..", "examples", "checkout")
	files := map[string]string{}
	require.NoError(t, filepath.WalkDir(root, func(p string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		if rel == "model.yaml" {
			return nil
		}
		data, err := os.ReadFile(p)
		files[filepath.ToSlash(rel)] = string(data)
		return err
	}))
	return modeltest.NewMemFS(files)
}

func linkShapes(t *testing.T, f func(t *testing.T, files Files, m *modeltest.MemFS)) {
	t.Run("ReadLinkFS", func(t *testing.T) {
		m := checkoutMem(t)
		f(t, modeltest.LinkFS{MemFS: m}, m)
	})
	t.Run("listing", func(t *testing.T) {
		m := checkoutMem(t)
		f(t, m, m)
	})
}

// outputOnDisk refuses a link on an output's way on both FS shapes.
// Before model.Lstat, an FS without fs.ReadLinkFS was checked with
// fs.Stat, which follows the link: gen/ -> elsewhere passed.
func TestOutputOnDisk_LinkOnEveryFS(t *testing.T) {
	t.Parallel()
	linkShapes(t, func(t *testing.T, files Files, m *modeltest.MemFS) {
		m.Files["elsewhere/x.yaml"] = []byte("x")
		m.Dirs["elsewhere"] = true
		m.Link("out", "elsewhere")
		m.Link("api.yaml", "elsewhere/x.yaml")
		assert.Contains(t, outputOnDisk(files, "out/api.yaml", false), "symbolic link on its way (out)")
		assert.Contains(t, outputOnDisk(files, "out", true), "symbolic link on its way (out)")
		assert.Contains(t, outputOnDisk(files, "api.yaml", false), "symbolic link on its way (api.yaml)")
		assert.Empty(t, outputOnDisk(files, "gen/openapi.yaml", false))
		assert.Contains(t, outputOnDisk(files, "gen/openapi.yaml/x", true), "which is a file")
		assert.Empty(t, outputOnDisk(files, "new/dir", true))
	})
}

// project delete refuses a listed generated file that is a link, or under
// one, on both FS shapes, and removes nothing.
func TestProjectDelete_LinkedGeneratedFileOnEveryFS(t *testing.T) {
	t.Parallel()
	for _, at := range []string{"gen/openapi.yaml", "gen/schemas"} {
		linkShapes(t, func(t *testing.T, files Files, m *modeltest.MemFS) {
			p, err := model.Load(files)
			require.NoError(t, err)
			for k := range m.Files {
				if k == at || strings.HasPrefix(k, at+"/") {
					m.Files["outside/"+strings.TrimPrefix(k, "gen/")] = m.Files[k]
					delete(m.Files, k)
				}
			}
			delete(m.Dirs, at)
			m.Dirs["outside"] = true
			m.Link(at, "../outside/"+strings.TrimPrefix(at, "gen/"))
			_, err = planDelete(files, p)
			require.Error(t, err, at)
			assert.Equal(t, CodeLinkedFiles, codeOf(err), at)
		})
	}
}

// Delete prunes through model.RemoveEmptyDirs: the directories it
// reports are those it removed, and a context directory swapped for a
// link to an empty directory after the plan is left (and not reported).
func TestProjectDelete_PruneNeverRemovesALink(t *testing.T) {
	t.Parallel()
	linkShapes(t, func(t *testing.T, files Files, m *modeltest.MemFS) {
		p, err := model.Load(files)
		require.NoError(t, err)
		pl, err := planDelete(files, p)
		require.NoError(t, err)
		require.Contains(t, pl.dirs, "contexts/ordering")
		probs := pl.apply(files)
		require.Empty(t, probs)
		assert.Equal(t, pl.removed, []string{"contexts", "contexts/ordering", "contexts/ordering/flows", "contexts/ordering/objects",
			"contexts/payments", "contexts/payments/objects", "gen", "gen/schemas"})
		assert.Empty(t, m.Paths(), "every file went")

		// Plan again on a fresh copy, then swap a directory for a link.
		m2 := checkoutMem(t)
		var f2 Files = m2
		if _, ok := files.(modeltest.LinkFS); ok {
			f2 = modeltest.LinkFS{MemFS: m2}
		}
		p2, err := model.Load(f2)
		require.NoError(t, err)
		pl2, err := planDelete(f2, p2)
		require.NoError(t, err)
		m2.Dirs["empty"] = true
		for k := range m2.Files {
			if strings.HasPrefix(k, "gen/schemas/") {
				delete(m2.Files, k)
			}
		}
		delete(m2.Dirs, "gen/schemas")
		m2.Link("gen/schemas", "../empty")
		_ = pl2.apply(f2)
		assert.NotContains(t, pl2.removed, "gen/schemas")
		info, err := model.Lstat(f2, "gen/schemas")
		require.NoError(t, err)
		assert.NotZero(t, info.Mode()&fs.ModeSymlink, "the link stays")
	})
}

// failLstat is a LinkFS whose Lstat of one path fails (not "not there").
type failLstat struct {
	modeltest.LinkFS
	at string
}

func (f failLstat) Lstat(name string) (fs.FileInfo, error) {
	if name == f.at {
		return nil, &fs.PathError{Op: "lstat", Path: name, Err: fs.ErrPermission}
	}
	return f.LinkFS.Lstat(name)
}

// A listed generated file whose way cannot be checked for links refuses
// the delete (model.unreadable), never counts as "no link".
func TestProjectDelete_RefusesAnUncheckedWay(t *testing.T) {
	t.Parallel()
	m := checkoutMem(t)
	files := failLstat{LinkFS: modeltest.LinkFS{MemFS: m}, at: "gen/schemas"}
	p, err := model.Load(files)
	require.NoError(t, err)
	_, err = planDelete(files, p)
	require.Error(t, err)
	assert.Equal(t, model.CodeUnreadable, codeOf(err))
	assert.Contains(t, err.Error(), "gen/schemas")
}

// planDelete is planDeleteWith with no generation counter.
func planDelete(files Files, p *model.Project) (*deletePlan, error) {
	return planDeleteWith(Deps{}, files, p)
}
