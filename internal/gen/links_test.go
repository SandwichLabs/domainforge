package gen

import (
	"io/fs"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/model/modeltest"
)

// linkedDir refuses a linked directory on the way on both FS shapes: the
// listing fallback (model.LinkAlong) sees a link an FS without
// fs.ReadLinkFS lists. Before, such an FS was never checked, and a write
// went through gen/ -> elsewhere.
func TestLinkedDir_EveryFS(t *testing.T) {
	t.Parallel()
	fixture := func() *modeltest.MemFS {
		m := modeltest.NewMemFS(map[string]string{"elsewhere/x": "x", "real/gen/x": "x"})
		m.Link("gen", "elsewhere")
		m.Link("real/out.yaml", "../elsewhere/x")
		return m
	}
	for name, fsys := range map[string]model.FS{
		"ReadLinkFS": modeltest.LinkFS{MemFS: fixture()},
		"listing":    fixture(),
	} {
		t.Run(name, func(t *testing.T) {
			assert.ErrorContains(t, linkedDir(fsys, "gen/openapi.yaml"), "gen is a symbolic link")
			assert.ErrorContains(t, linkedDir(fsys, "gen/schemas/a.json"), "gen is a symbolic link")
			// A link at the name itself is the rename's to replace.
			assert.NoError(t, linkedDir(fsys, "real/out.yaml"))
			assert.NoError(t, linkedDir(fsys, "real/gen/x"))
			assert.NoError(t, linkedDir(fsys, "missing/x"))
			assert.NoError(t, linkedDir(fsys, "top.yaml"))
			err := writeGenerated(fsys, "gen/openapi.yaml", []byte("x"))
			assert.ErrorContains(t, err, "symbolic link")
		})
	}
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

// A way that cannot be checked refuses the write: never "no link".
func TestLinkedDir_RefusesAnUncheckedWay(t *testing.T) {
	t.Parallel()
	m := modeltest.NewMemFS(map[string]string{"gen/schemas/a.json": "{}"})
	f := failLstat{LinkFS: modeltest.LinkFS{MemFS: m}, at: "gen/schemas"}
	err := linkedDir(f, "gen/schemas/a.json")
	assert.ErrorIs(t, err, fs.ErrPermission)
	assert.ErrorContains(t, err, "cannot check gen/schemas")
	assert.NoError(t, linkedDir(f, "gen/openapi.yaml"))
	assert.Error(t, writeGenerated(f, "gen/schemas/a.json", []byte("x")))
	assert.Equal(t, "{}", string(m.Files["gen/schemas/a.json"]), "nothing written")
}
