//go:build !js

package bridge

import (
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/store"
)

// In the browser, over OPFS (MemBackend) and over a disk project
// (HTTPBackend, filesapi's remove with dir), dropping the go language
// removes gen/eval/go/ with its files, as natively; the dry run lists it.
func TestGen_DroppedLanguageRemovesEmptyDirInTheBrowser(t *testing.T) {
	steps := func(t *testing.T, run func(words ...string) Reply) {
		t.Helper()
		for _, w := range [][]string{{"gen", "enable", "eval"}, {"gen", "set", "eval", "languages", "ts,go"}, {"gen", "all"},
			{"gen", "set", "eval", "languages", "ts"}} {
			res := run(append(w, "--json")...)
			require.Equal(t, 0, res["exit"], w, res["stdout"], res["stderr"])
		}
		dry := run("gen", "diff", "--json")
		require.Equal(t, 0, dry["exit"], dry["stdout"])
		assert.Contains(t, dry["stdout"], `"dirs": [
      {
        "path": "gen/eval/go",
        "target": "eval"
      }
    ]`)
		res := run("gen", "all", "--json")
		require.Equal(t, 0, res["exit"], res["stdout"], res["stderr"])
		assert.Contains(t, res["stdout"], `"path": "gen/eval/go"`)
		again := run("gen", "all", "--json")
		require.Equal(t, 0, again["exit"])
		assert.Contains(t, again["stdout"], `"dirs": []`, "a second run removes nothing")
	}

	t.Run("OPFS", func(t *testing.T) {
		b, mem := project(t)
		at := Request{Project: "/projects/x", Writable: true}
		steps(t, func(words ...string) Reply { return b.Run(with(at, words...)) })
		f, err := store.OpenBrowser(mem, "/projects/x", nil)
		require.NoError(t, err)
		_, err = fs.Stat(f, "gen/eval/go")
		require.ErrorIs(t, err, fs.ErrNotExist)
		_, err = fs.Stat(f, "gen/eval/ts/index.ts")
		require.NoError(t, err)
	})
	t.Run("disk", func(t *testing.T) {
		d := newDisk(t)
		b := diskBridge()
		steps(t, func(words ...string) Reply { return b.Run(d.wreq("", words...)) })
		_, err := os.Lstat(filepath.Join(d.dir, "gen", "eval", "go"))
		require.ErrorIs(t, err, os.ErrNotExist)
		_, err = os.Stat(filepath.Join(d.dir, "gen", "eval", "ts", "index.ts"))
		require.NoError(t, err)
	})
}

// A directory another writer fills between the run's listing and its
// remove ("not empty" from OPFS, files.changed from a disk project) stays
// with a gen.dir_kept warning; the run succeeds and is up to date after.
func TestGen_PruneRefusedInTheBrowserIsAWarning(t *testing.T) {
	prepare := func(t *testing.T, run func(words ...string) Reply) {
		t.Helper()
		for _, w := range [][]string{{"gen", "enable", "eval"}, {"gen", "all"}, {"gen", "set", "eval", "languages", "ts"}} {
			res := run(append(w, "--json")...)
			require.Equal(t, 0, res["exit"], w, res["stdout"], res["stderr"])
		}
	}
	kept := func(t *testing.T, run func(words ...string) Reply) {
		t.Helper()
		res := run("gen", "all", "--json")
		require.Equal(t, 0, res["exit"], res["stdout"], res["stderr"])
		env := envelope(t, res)
		n := 0
		for _, p := range env.Problems {
			if p.Code == "gen.dir_kept" {
				n++
				assert.Equal(t, "gen/eval/go", p.Location)
			}
		}
		assert.Equal(t, 1, n, res["stdout"])
		assert.Contains(t, res["stdout"], `"dirs": []`)
		diff := run("gen", "diff", "--json")
		assert.Contains(t, diff["stdout"], `"up_to_date": true`, "the manifest was written")
	}

	t.Run("OPFS", func(t *testing.T) {
		b, mem := project(t)
		at := Request{Project: "/projects/x", Writable: true}
		run := func(words ...string) Reply { return b.Run(with(at, words...)) }
		prepare(t, run)
		mem.Fail = func(op, name string) error {
			if op == "remove" && name == "gen/eval/go" {
				return errors.New("InvalidModificationError: the directory is not empty")
			}
			return nil
		}
		kept(t, run)
	})
	t.Run("disk", func(t *testing.T) {
		d := newDisk(t)
		b := diskBridge()
		run := func(words ...string) Reply { return b.Run(d.wreq("", words...)) }
		prepare(t, run)
		goDir := filepath.Join(d.dir, "gen", "eval", "go")
		d.setBefore(func(call string, _ *http.Request) {
			// The go files are gone and the directory's remove is next:
			// another writer adds a file first.
			if entries, err := os.ReadDir(goDir); call == "remove" && err == nil && len(entries) == 0 {
				_ = os.WriteFile(filepath.Join(goDir, "theirs.txt"), []byte("theirs\n"), 0o644)
			}
		})
		kept(t, run)
		_, err := os.Stat(filepath.Join(goDir, "theirs.txt"))
		require.NoError(t, err)
	})
}
