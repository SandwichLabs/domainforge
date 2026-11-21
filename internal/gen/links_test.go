package gen

import (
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
			err := writeAtomic(fsys, "gen/openapi.yaml", []byte("x"))
			assert.ErrorContains(t, err, "symbolic link")
		})
	}
}
