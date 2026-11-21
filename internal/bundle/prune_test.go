package bundle

import (
	"io/fs"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/model/modeltest"
)

// removeDirs (after a failed import) prunes through
// model.RemoveEmptyDirs on both FS shapes: emptied directories go, a link
// to an empty directory stays. Before, it removed every directory above
// the paths blindly, a link among them included.
func TestRemoveDirs_NeverALink(t *testing.T) {
	fixture := func() *modeltest.MemFS {
		m := modeltest.NewMemFS(map[string]string{"keep/x": "x"})
		m.Dirs["contexts/a/objects"], m.Dirs["empty"] = true, true
		m.Link("contexts/b", "../empty")
		return m
	}
	for name, mk := range map[string]func(*modeltest.MemFS) core.Files{
		"ReadLinkFS": func(m *modeltest.MemFS) core.Files { return modeltest.LinkFS{MemFS: m} },
		"listing":    func(m *modeltest.MemFS) core.Files { return m },
	} {
		t.Run(name, func(t *testing.T) {
			m := fixture()
			files := mk(m)
			removeDirs(files, []string{"contexts/a/objects/o.yaml", "contexts/b/x.yaml", "keep/x"})
			assert.False(t, m.Dirs["contexts/a/objects"])
			assert.False(t, m.Dirs["contexts/a"])
			assert.True(t, m.Dirs["contexts"], "holds the link")
			assert.True(t, m.Dirs["keep"], "not empty")
			info, err := model.Lstat(files, "contexts/b")
			require.NoError(t, err)
			assert.NotZero(t, info.Mode()&fs.ModeSymlink, "the link stays")
		})
	}
}
