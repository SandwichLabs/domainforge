//go:build browser

package playground

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A tab waiting on a project's lock never turns writable on a directory
// that is no finished project by the time the lock is granted: a rename
// that marked the old directory ("renamed to …") and whose tab closed
// before the remove, an import marker, or a directory without
// domainforge.yaml. The waiting tab closes it with a notice (renamed, removed
// or incomplete), and the list shows the directory as incomplete.
func TestBrowser_WorkerLockGrantChecksKind(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		plant func(one tab)
		say   string
	}{
		{"renamed", func(one tab) {
			one.plantDir("q", map[string]string{"domainforge.yaml": one.files()["domainforge.yaml"]})
			one.plant("p", ".domainforge-import", []byte("renamed to q\n"))
		}, "p was renamed to q in another tab"},
		{"importing", func(one tab) { one.plant("p", ".domainforge-import", []byte("import in progress\n")) }, "p was removed in another tab"},
		{"incomplete", func(one tab) {
			require.True(t, opfs[bool](one, `await (await (await root.getDirectoryHandle("projects")).getDirectoryHandle("p")).removeEntry("domainforge.yaml"); return true;`))
		}, "p is no finished project any more"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newSession(t)
			one := s.tab(t, nil)
			one.create("p")
			two := s.tab(t, one.ctx) // p, read-only, queued on the lock
			poll[bool](two, `dfPage.project === "p" && !dfPage.writable && dfPage.busy === 0`, wait)
			c.plant(one)
			one.create("other") // one lets go of p's lock
			poll[bool](two, `(dfPage.project === "" || dfPage.writable) && dfPage.busy === 0`, wait)
			require.False(t, eval[bool](two, `dfPage.writable`), "never writable on a marked or incomplete directory")
			assert.Equal(t, "", eval[string](two, `dfPage.project`))
			assert.Contains(t, eval[string](two, `document.getElementById("notice-text").textContent`), c.say)
			// Nothing holds p now: a list that cannot lock a marked one
			// removes it, else it is listed as incomplete; never a project.
			list := eval[map[string]any](two, `dfPage.send("list")`)
			assert.NotContains(t, list["projects"], "p")
			if c.name == "incomplete" {
				assert.Contains(t, list["incomplete"], "p")
			}
		})
	}
}
