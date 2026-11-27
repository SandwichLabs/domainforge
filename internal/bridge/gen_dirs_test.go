//go:build !js

package bridge

import (
	"io/fs"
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
