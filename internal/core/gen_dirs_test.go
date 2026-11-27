package core

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/gen"
)

// Dropping a language removes its files and the directories those
// removals leave empty (gen/eval/go/), deepest first (ts/runtime before
// ts), never the output itself; a dry run lists the same directories the
// real run removes, and a second run changes nothing. A directory holding
// anything the run does not remove (a hand-added file, a link, an empty
// directory made by hand) stays, and so does a link the way goes through
// (the run refuses).
func TestGen_DroppedLanguageRemovesEmptyDirs(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	setup := func(t *testing.T) (string, Deps) {
		t.Helper()
		dir := copyTree(t)
		d := storeDeps(t, dir)
		_, err := GenEnable().Run(ctx, d, GenToggleIn{Target: gen.TargetEval})
		require.NoError(t, err)
		_, err = GenAll().Run(ctx, d, GenAllIn{})
		require.NoError(t, err)
		return dir, d
	}
	evalDir := func(dir, sub string) string { return filepath.Join(dir, "gen", "eval", filepath.FromSlash(sub)) }
	paths := func(ds []GenDir) []string {
		out := []string{}
		for _, x := range ds {
			assert.Equal(t, gen.TargetEval, x.Target, x.Path)
			out = append(out, x.Path)
		}
		return out
	}
	switchTo := func(t *testing.T, d Deps, langs string, want []string) {
		t.Helper()
		_, err := GenSet().Run(ctx, d, GenSetIn{Target: gen.TargetEval, Key: "languages", Value: langs})
		require.NoError(t, err)
		dry, err := GenDiff().Run(ctx, d, GenerateIn{})
		require.NoError(t, err)
		assert.Equal(t, want, paths(dry.Data.Dirs), "the dry run")
		run, err := GenAll().Run(ctx, d, GenAllIn{})
		require.NoError(t, err)
		assert.Equal(t, paths(dry.Data.Dirs), paths(run.Data.Dirs), "the real run removes what the dry run listed")
		again, err := GenAll().Run(ctx, d, GenAllIn{})
		require.NoError(t, err)
		assert.Zero(t, again.Data.Totals.New+again.Data.Totals.Changed+again.Data.Totals.Removed, "a second run changes nothing")
		assert.Empty(t, again.Data.Dirs)
		chk, err := GenDiff().Run(ctx, d, GenerateIn{Check: true})
		require.NoError(t, err)
		assert.True(t, chk.Data.UpToDate)
	}

	t.Run("ts,go to ts", func(t *testing.T) {
		dir, d := setup(t)
		switchTo(t, d, "ts", []string{"gen/eval/go"})
		_, err := os.Lstat(evalDir(dir, "go"))
		require.ErrorIs(t, err, os.ErrNotExist)
		_, err = os.Stat(evalDir(dir, ""))
		require.NoError(t, err, "the output stays")
		_, err = os.Stat(evalDir(dir, "ts/index.ts"))
		require.NoError(t, err)
	})
	t.Run("nested: ts,go to go", func(t *testing.T) {
		dir, d := setup(t)
		switchTo(t, d, "go", []string{"gen/eval/ts/runtime", "gen/eval/ts"})
		_, err := os.Lstat(evalDir(dir, "ts"))
		require.ErrorIs(t, err, os.ErrNotExist)
	})
	t.Run("an empty directory made by hand keeps its parents", func(t *testing.T) {
		dir, d := setup(t)
		require.NoError(t, os.Mkdir(evalDir(dir, "ts/runtime/mine"), 0o755))
		switchTo(t, d, "go", []string{})
		_, err := os.Stat(evalDir(dir, "ts/runtime/mine"))
		require.NoError(t, err)
		entries, err := os.ReadDir(evalDir(dir, "ts"))
		require.NoError(t, err)
		assert.Len(t, entries, 1, "runtime/ alone")
	})
	t.Run("a hand-added file keeps its directory", func(t *testing.T) {
		dir, d := setup(t)
		require.NoError(t, os.WriteFile(evalDir(dir, "go/NOTES.md"), []byte("mine\n"), 0o644))
		switchTo(t, d, "ts", []string{})
		entries, err := os.ReadDir(evalDir(dir, "go"))
		require.NoError(t, err)
		require.Len(t, entries, 1)
		assert.Equal(t, "NOTES.md", entries[0].Name())
	})
	t.Run("a link in the directory keeps it", func(t *testing.T) {
		dir, d := setup(t)
		elsewhere := t.TempDir()
		require.NoError(t, os.Symlink(elsewhere, evalDir(dir, "go/away")))
		switchTo(t, d, "ts", []string{})
		info, err := os.Lstat(evalDir(dir, "go/away"))
		require.NoError(t, err)
		assert.NotZero(t, info.Mode()&os.ModeSymlink, "the link is left")
		_, err = os.Stat(elsewhere)
		require.NoError(t, err)
	})
	t.Run("a linked directory is never removed through", func(t *testing.T) {
		dir, d := setup(t)
		// go/ moved elsewhere in the project (os.Root reads through a link
		// that stays inside it), a link to it in its place: the run refuses
		// before writing anything, and the link and its files stay.
		elsewhere := filepath.Join(dir, "moved-go")
		require.NoError(t, os.Rename(evalDir(dir, "go"), elsewhere))
		require.NoError(t, os.Symlink(filepath.Join("..", "..", "moved-go"), evalDir(dir, "go")))
		_, err := GenSet().Run(ctx, d, GenSetIn{Target: gen.TargetEval, Key: "languages", Value: "ts"})
		require.NoError(t, err)
		dry, err := GenDiff().Run(ctx, d, GenerateIn{})
		require.NoError(t, err)
		assert.Empty(t, dry.Data.Dirs, "a link is never listed")
		_, err = GenAll().Run(ctx, d, GenAllIn{})
		require.Error(t, err)
		info, err := os.Lstat(evalDir(dir, "go"))
		require.NoError(t, err)
		assert.NotZero(t, info.Mode()&os.ModeSymlink)
		_, err = os.Stat(filepath.Join(elsewhere, "bundle.go"))
		require.NoError(t, err, "nothing removed through the link")
	})
}

// A directory that cannot be removed (its parent read-only) stays with a
// gen.dir_kept warning: the run succeeds, the manifest no longer lists the
// removed files, and the next run changes nothing.
func TestGen_ReadOnlyParentKeepsTheDirWithAWarning(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	ctx := context.Background()
	dir := copyTree(t)
	d := storeDeps(t, dir)
	_, err := GenEnable().Run(ctx, d, GenToggleIn{Target: gen.TargetEval})
	require.NoError(t, err)
	_, err = GenAll().Run(ctx, d, GenAllIn{})
	require.NoError(t, err)
	_, err = GenSet().Run(ctx, d, GenSetIn{Target: gen.TargetEval, Key: "languages", Value: "ts"})
	require.NoError(t, err)
	out := filepath.Join(dir, "gen", "eval")
	require.NoError(t, os.Chmod(out, 0o555))
	t.Cleanup(func() { _ = os.Chmod(out, 0o755) })

	run, err := GenAll().Run(ctx, d, GenAllIn{})
	require.NoError(t, err, "a failed prune never fails the run")
	assert.Empty(t, run.Data.Dirs)
	n := 0
	for _, p := range run.Problems {
		if p.Code == gen.CodeDirKept {
			n++
			assert.Equal(t, "gen/eval/go", p.Location)
		}
	}
	assert.Equal(t, 1, n)
	entries, err := os.ReadDir(filepath.Join(out, "go"))
	require.NoError(t, err)
	assert.Empty(t, entries, "the go files are gone, the directory stays")
	files, err := d.Files()
	require.NoError(t, err)
	m := gen.ReadManifest(files)
	require.NotNil(t, m)
	for _, e := range m.Files {
		assert.NotContains(t, e.Path, "gen/eval/go/")
	}
	again, err := GenAll().Run(ctx, d, GenAllIn{})
	require.NoError(t, err)
	assert.Zero(t, again.Data.Totals.New+again.Data.Totals.Changed+again.Data.Totals.Removed)
}
