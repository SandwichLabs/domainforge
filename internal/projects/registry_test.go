//go:build !js

package projects

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
)

// clock returns a clock that advances a second per call.
func clock() func() time.Time {
	t := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	return func() time.Time { t = t.Add(time.Second); return t }
}

func TestRegistry_TouchListFindForget(t *testing.T) {
	ctx := context.Background()
	r := Open(t.TempDir(), clock())
	l, err := r.List(ctx)
	require.NoError(t, err)
	assert.Empty(t, l.Entries)
	assert.Empty(t, l.Problems)

	a, b := t.TempDir(), t.TempDir()
	_, err = r.Touch(a, "A")
	require.NoError(t, err)
	_, err = r.Touch(b+"/./", "B")
	require.NoError(t, err)
	l, _ = r.List(ctx)
	require.Len(t, l.Entries, 2)
	assert.Equal(t, []string{b, a}, []string{l.Entries[0].Path, l.Entries[1].Path}, "newest first, paths clean")

	_, err = r.Touch(a, "A2")
	require.NoError(t, err)
	l, _ = r.List(ctx)
	assert.Equal(t, a, l.Entries[0].Path, "touching moves it to the front")
	assert.Equal(t, "A2", l.Entries[0].Name)

	e, ok, err := r.Update(a, func(e *core.ProjectEntry) { e.Archived = true })
	require.NoError(t, err)
	assert.True(t, ok)
	assert.True(t, e.Archived)
	_, ok, err = r.Update(filepath.Join(a, "nope"), func(e *core.ProjectEntry) { e.Archived = true })
	require.NoError(t, err)
	assert.False(t, ok)

	got, ok, err := r.Find(a)
	require.NoError(t, err)
	assert.True(t, ok)
	assert.True(t, got.Archived)

	ok, err = r.Forget(a)
	require.NoError(t, err)
	assert.True(t, ok)
	ok, err = r.Forget(a)
	require.NoError(t, err)
	assert.False(t, ok)

	info, err := os.Stat(r.Path())
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	entries, _ := os.ReadDir(filepath.Dir(r.Path()))
	assert.Len(t, entries, 1, "no temporary file is left")
}

func TestRegistry_RelativePathsAreAbsolute(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	r := Open(filepath.Join(dir, "data"), clock())
	e, err := r.Touch("spec", "Spec")
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, "spec"), e.Path)
	_, err = r.Touch("", "x")
	assert.Equal(t, contract.ExitUsage, contract.ExitCode(err))
}

func TestRegistry_CapDropsTheOldest(t *testing.T) {
	ctx := context.Background()
	r := Open(t.TempDir(), clock())
	root := t.TempDir()
	for i := range MaxEntries + 5 {
		_, err := r.Touch(filepath.Join(root, fmt.Sprintf("p%03d", i)), "P")
		require.NoError(t, err)
	}
	l, _ := r.List(ctx)
	require.Len(t, l.Entries, MaxEntries)
	assert.Equal(t, filepath.Join(root, fmt.Sprintf("p%03d", MaxEntries+4)), l.Entries[0].Path)
	assert.Equal(t, filepath.Join(root, "p005"), l.Entries[MaxEntries-1].Path, "the five oldest went")
}

// A list that does not read is an empty list and a warning; it is kept
// until the next write, which keeps it aside first.
func TestRegistry_CorruptFile(t *testing.T) {
	ctx := context.Background()
	for name, content := range map[string]string{
		"not json":  "{nope",
		"bad entry": `{"version":1,"projects":[{"path":"relative","name":"x","last_opened":"2026-01-01T00:00:00Z","archived":false}]}`,
		"repeated": `{"version":1,"projects":[{"path":"/a","name":"x","last_opened":"2026-01-01T00:00:00Z"},` +
			`{"path":"/a","name":"y","last_opened":"2026-01-01T00:00:00Z"}]}`,
		"bad time": `{"version":1,"projects":[{"path":"/a","name":"x","last_opened":"yesterday"}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			r := Open(t.TempDir(), clock())
			require.NoError(t, os.WriteFile(r.Path(), []byte(content), 0o600))
			l, err := r.List(ctx)
			require.NoError(t, err)
			assert.Empty(t, l.Entries)
			require.Len(t, l.Problems, 1)
			assert.Equal(t, core.CodeProjectsUnreadable, l.Problems[0].Code)
			got, _ := os.ReadFile(r.Path())
			assert.Equal(t, content, string(got), "reading never rewrites it")

			_, err = r.Touch(t.TempDir(), "New")
			require.NoError(t, err)
			kept, err := os.ReadFile(r.Path() + ".unreadable")
			require.NoError(t, err)
			assert.Equal(t, content, string(kept), "the old list is kept aside")
			l, _ = r.List(ctx)
			assert.Len(t, l.Entries, 1)
			assert.Empty(t, l.Problems)
		})
	}
	t.Run("too large", func(t *testing.T) {
		r := Open(t.TempDir(), clock())
		require.NoError(t, os.WriteFile(r.Path(), make([]byte, MaxBytes+1), 0o600))
		l, err := r.List(ctx)
		require.NoError(t, err)
		assert.Len(t, l.Problems, 1)
	})
}

// The list is never read or written through a symbolic link.
func TestRegistry_RefusesALink(t *testing.T) {
	ctx := context.Background()
	r := Open(t.TempDir(), clock())
	victim := filepath.Join(t.TempDir(), "victim.json")
	content := `{"version":1,"projects":[]}`
	require.NoError(t, os.WriteFile(victim, []byte(content), 0o600))
	require.NoError(t, os.Symlink(victim, r.Path()))

	l, err := r.List(ctx)
	require.NoError(t, err)
	require.Len(t, l.Problems, 1)
	assert.Contains(t, l.Problems[0].Message, "symbolic link")

	_, err = r.Touch(t.TempDir(), "X")
	require.Error(t, err)
	assert.Equal(t, core.CodeProjectsUnreadable, contract.ProblemsOf(err)[0].Code)
	got, _ := os.ReadFile(victim)
	assert.Equal(t, content, string(got), "the link's target is untouched")
	fi, err := os.Lstat(r.Path())
	require.NoError(t, err)
	assert.NotZero(t, fi.Mode()&os.ModeSymlink, "the link is left as it was")
}

// A temporary file name taken by a link does not redirect the write:
// temporary files are created exclusively under a random name.
func TestRegistry_WritesAreAtomic(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	r := Open(dir, clock())
	_, err := r.Touch(t.TempDir(), "A")
	require.NoError(t, err)
	before, _ := os.ReadFile(r.Path())
	// A write that fails part way (the directory read only) leaves the
	// list as it was.
	require.NoError(t, os.Chmod(dir, 0o500))
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	if _, err := r.Touch(t.TempDir(), "B"); err == nil {
		t.Skip("the directory is writable anyway (running as root)")
	}
	after, _ := os.ReadFile(r.Path())
	assert.Equal(t, before, after)
	l, _ := r.List(ctx)
	assert.Len(t, l.Entries, 1)
}
