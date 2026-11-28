//go:build unix

package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// A parent's domainforge.yaml swapped after the search judged it (a
// group-writable parent): config and the load read the bytes judged,
// never the path again, and a write's check reads through the same
// checked open, so new content is a conflict and a link or a FIFO is
// refused without being followed or blocking.
func TestDiscover_SwapAfterTheSearch(t *testing.T) {
	top, home := discoverTree(t)
	domain := mkdir(t, filepath.Join(top, "domain"))
	require.Equal(t, contract.ExitOK, newProject(t, domain).run("init", "Helpdesk", "-q").code)
	deep := mkdir(t, filepath.Join(domain, "contexts", "x"))
	pf := filepath.Join(domain, model.ProjectFile)
	judged, err := os.ReadFile(pf)
	require.NoError(t, err)
	elsewhere := filepath.Join(t.TempDir(), "elsewhere.yaml")
	require.NoError(t, os.WriteFile(elsewhere, []byte(strings.Replace(string(judged), "Helpdesk", "Elsewhere", 1)), 0o644))

	swaps := map[string]func(){
		"content": func() {
			require.NoError(t, os.WriteFile(pf, []byte(strings.Replace(string(judged), "Helpdesk", "Swapped", 1)+"output: yaml\n"), 0o644))
		},
		"link": func() {
			require.NoError(t, os.Remove(pf))
			require.NoError(t, os.Symlink(elsewhere, pf))
		},
		"fifo": func() {
			require.NoError(t, os.Remove(pf))
			require.NoError(t, syscall.Mkfifo(pf, 0o644))
		},
	}
	for name, swap := range swaps {
		run := func(args ...string) result {
			opts := discoverOptions(deep, home)
			search := opts.FindProject
			opts.FindProject = func(start string) core.ProjectSearch {
				s := search(start)
				swap() // between the search's read and everything after it
				return s
			}
			done := make(chan result, 1)
			go func() { done <- runWith(t, opts, args...) }()
			select {
			case r := <-done:
				return r
			case <-time.After(60 * time.Second):
				t.Fatalf("%s: the command blocked on the swapped file", name)
				return result{}
			}
		}
		restore := func() {
			_ = os.Remove(pf)
			require.NoError(t, os.WriteFile(pf, judged, 0o644))
		}

		// A read: the project judged, and its config (the swap's output:
		// yaml is never seen).
		r := run("export", "--json")
		require.Equal(t, contract.ExitOK, r.code, "%s: %s", name, r.stdout)
		var doc struct {
			Project struct {
				Name string `json:"name"`
			} `json:"project"`
		}
		require.NoError(t, json.Unmarshal(envelope(t, r).Data, &doc), name)
		assert.Equal(t, "Helpdesk", doc.Project.Name, name)
		restore()

		// A write of the file: refused, nothing written through a link.
		r = run("project", "edit", "--name", "Renamed", "--json")
		assert.NotEqual(t, contract.ExitOK, r.code, "%s: %s", name, r.stdout)
		switch name {
		case "content":
			assert.Equal(t, contract.ExitConflict, r.code, r.stdout)
			assert.Contains(t, r.stdout, "changed since the project was loaded")
		default:
			assert.Contains(t, r.stdout, "is not a regular file", name)
		}
		got, err := os.ReadFile(elsewhere)
		require.NoError(t, err)
		assert.Contains(t, string(got), "Elsewhere", "%s: never written through a link", name)
		restore()
	}
}
