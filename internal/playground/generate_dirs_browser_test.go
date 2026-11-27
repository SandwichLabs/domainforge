//go:build browser

package playground

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// The Outputs list shows a directory the dry run would remove (its
// removals leave it empty) as one line after the files, never a cursor row.
func TestBrowser_GenerateListsRemovedDirs(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.example("commerce", "dirs")
	one.behind("gen", "enable", "eval")
	one.behind("gen", "all")
	one.behind("gen", "set", "eval", "languages", "ts")
	one.ping()
	one.generateWS()
	one.genSettled()
	row := `document.querySelector("#l-outputs [data-dir='gen/eval/go']")`
	poll[bool](one, row+` !== null`, wait)
	assert.Contains(t, eval[string](one, row+`.textContent`), "gen/eval/go/")
	assert.Contains(t, eval[string](one, row+`.textContent`), "empty directory")
	assert.Equal(t, "presentation", eval[string](one, row+`.getAttribute("role")`))
}
