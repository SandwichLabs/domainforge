package web

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Every file the page serves (its modules, markup and styles) is in the
// embed list: a module left out of web.go's //go:embed is a 404 at import
// and a dead page. What is not served (Go, Markdown) stays out.
func TestFS_EmbedsEveryServedFile(t *testing.T) {
	entries, err := os.ReadDir(".")
	require.NoError(t, err)
	served := map[string]bool{".js": true, ".html": true, ".css": true}
	n := 0
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		_, err := fs.Stat(FS, name)
		if served[filepath.Ext(name)] {
			n++
			assert.NoError(t, err, "%s is served but not in web.go's //go:embed list", name)
		} else {
			assert.Error(t, err, "%s is not a page file but is embedded", name)
		}
	}
	assert.Greater(t, n, 10, "the page's files were found")
}
