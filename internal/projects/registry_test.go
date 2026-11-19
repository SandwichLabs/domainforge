//go:build !js

package projects

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"syscall"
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
	r := Open(tmp(t), clock())
	l, err := r.List(ctx)
	require.NoError(t, err)
	assert.Empty(t, l.Entries)
	assert.Empty(t, l.Problems)

	a, b := tmp(t), tmp(t)
	_, err = r.Touch(context.Background(), a, "A")
	require.NoError(t, err)
	_, err = r.Touch(context.Background(), b+"/./", "B")
	require.NoError(t, err)
	l, _ = r.List(ctx)
	require.Len(t, l.Entries, 2)
	assert.Equal(t, []string{b, a}, []string{l.Entries[0].Path, l.Entries[1].Path}, "newest first, paths clean")

	_, err = r.Touch(context.Background(), a, "A2")
	require.NoError(t, err)
	l, _ = r.List(ctx)
	assert.Equal(t, a, l.Entries[0].Path, "touching moves it to the front")
	assert.Equal(t, "A2", l.Entries[0].Name)

	e, ok, err := r.Update(context.Background(), a, func(e *core.ProjectEntry) { e.Archived = true })
	require.NoError(t, err)
	assert.True(t, ok)
	assert.True(t, e.Archived)
	_, ok, err = r.Update(context.Background(), filepath.Join(a, "nope"), func(e *core.ProjectEntry) { e.Archived = true })
	require.NoError(t, err)
	assert.False(t, ok)

	got, ok, err := r.Find(a)
	require.NoError(t, err)
	assert.True(t, ok)
	assert.True(t, got.Archived)

	ok, err = r.Forget(context.Background(), a)
	require.NoError(t, err)
	assert.True(t, ok)
	ok, err = r.Forget(context.Background(), a)
	require.NoError(t, err)
	assert.False(t, ok)

	info, err := os.Stat(r.Path())
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	entries, _ := os.ReadDir(filepath.Dir(r.Path()))
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	assert.Equal(t, []string{FileName, FileName + ".lock"}, names, "no temporary file is left")
}

func TestRegistry_RelativePathsAreAbsolute(t *testing.T) {
	dir := tmp(t)
	t.Chdir(dir)
	r := Open(filepath.Join(dir, "data"), clock())
	e, err := r.Touch(context.Background(), "spec", "Spec")
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, "spec"), e.Path)
	_, err = r.Touch(context.Background(), "", "x")
	assert.Equal(t, contract.ExitUsage, contract.ExitCode(err))
}

func TestRegistry_CapDropsTheOldest(t *testing.T) {
	ctx := context.Background()
	r := Open(tmp(t), clock())
	root := tmp(t)
	// The oldest is archived: it outlives the active ones past the cap.
	_, err := r.Touch(context.Background(), filepath.Join(root, "archived"), "A")
	require.NoError(t, err)
	_, _, err = r.Update(context.Background(), filepath.Join(root, "archived"), func(e *core.ProjectEntry) { e.Archived = true })
	require.NoError(t, err)
	for i := range MaxEntries + 5 {
		_, err := r.Touch(context.Background(), filepath.Join(root, fmt.Sprintf("p%03d", i)), "P")
		require.NoError(t, err)
	}
	l, _ := r.List(ctx)
	require.Len(t, l.Entries, MaxEntries)
	assert.Equal(t, filepath.Join(root, fmt.Sprintf("p%03d", MaxEntries+4)), l.Entries[0].Path)
	assert.Equal(t, filepath.Join(root, "archived"), l.Entries[MaxEntries-1].Path, "archived entries go last")
	assert.Equal(t, filepath.Join(root, "p006"), l.Entries[MaxEntries-2].Path, "the six oldest active ones went")
}

// A list that does not read is an empty list and a warning; it is kept
// until the next write, which copies it aside first.
func TestRegistry_CorruptFile(t *testing.T) {
	ctx := context.Background()
	for name, content := range map[string]string{
		"not json":     "{nope",
		"not a list":   `{"version":1,"projects":{}}`,
		"bad version":  `{"version":"one","projects":[]}`,
		"not a object": `[1]`,
	} {
		t.Run(name, func(t *testing.T) {
			r := Open(tmp(t), clock())
			require.NoError(t, os.WriteFile(r.Path(), []byte(content), 0o600))
			l, err := r.List(ctx)
			require.NoError(t, err)
			assert.Empty(t, l.Entries)
			require.Len(t, l.Problems, 1)
			assert.Equal(t, core.CodeProjectsUnreadable, l.Problems[0].Code)
			got, _ := os.ReadFile(r.Path())
			assert.Equal(t, content, string(got), "reading never rewrites it")

			_, err = r.Touch(context.Background(), tmp(t), "New")
			require.NoError(t, err)
			kept := backups(t, r)
			require.Len(t, kept, 1)
			assert.Equal(t, content, kept[0], "the old list is kept aside")
			l, _ = r.List(ctx)
			assert.Len(t, l.Entries, 1)
			assert.Empty(t, l.Problems)
		})
	}
	t.Run("too large", func(t *testing.T) {
		r := Open(tmp(t), clock())
		require.NoError(t, os.WriteFile(r.Path(), make([]byte, MaxBytes+1), 0o600))
		l, err := r.List(ctx)
		require.NoError(t, err)
		assert.Len(t, l.Problems, 1)
	})
}

// backups are the copies of lists that did not read, oldest name first.
func backups(t *testing.T, r *Registry) []string {
	t.Helper()
	m, err := filepath.Glob(r.Path() + ".unreadable-*")
	require.NoError(t, err)
	slices.Sort(m)
	var out []string
	for _, name := range m {
		b, err := os.ReadFile(name)
		require.NoError(t, err)
		out = append(out, string(b))
	}
	return out
}

// One malformed or repeated entry is skipped with a warning; the rest
// stay, and a write keeps the original aside first, never over an earlier
// copy (the clock stands still: the names still differ).
func TestRegistry_BadEntriesAreSkipped(t *testing.T) {
	ctx := context.Background()
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	r := Open(tmp(t), func() time.Time { return at })
	good := `{"path":"/good","name":"Good","last_opened":"2026-01-01T00:00:00Z"}`
	content := `{"version":1,"projects":[` + good + `,` +
		`{"path":"relative","name":"x","last_opened":"2026-01-01T00:00:00Z"},` +
		`{"path":"/good","name":"again","last_opened":"2026-01-01T00:00:00Z"},` +
		`{"path":"/when","name":"x","last_opened":"yesterday"},` +
		`{"path":7}]}`
	require.NoError(t, os.WriteFile(r.Path(), []byte(content), 0o600))
	l, err := r.List(ctx)
	require.NoError(t, err)
	require.Len(t, l.Entries, 1)
	assert.Equal(t, "Good", l.Entries[0].Name)
	require.Len(t, l.Problems, 1)
	assert.Contains(t, l.Problems[0].Message, "4 entries")

	_, err = r.Touch(context.Background(), tmp(t), "New")
	require.NoError(t, err)
	assert.Equal(t, []string{content}, backups(t, r))
	l, _ = r.List(ctx)
	assert.Len(t, l.Entries, 2, "the good entry survives the rewrite")
	assert.Empty(t, l.Problems)

	// A second bad list at the same instant gets a copy of its own.
	require.NoError(t, os.WriteFile(r.Path(), []byte("{nope"), 0o600))
	_, err = r.Touch(context.Background(), tmp(t), "Newer")
	require.NoError(t, err)
	assert.Equal(t, []string{content, "{nope"}, backups(t, r))
}

// A list a newer DomainForge wrote is read for what parses, with a warning,
// and never written.
func TestRegistry_NewerVersion(t *testing.T) {
	ctx := context.Background()
	r := Open(tmp(t), clock())
	content := `{"version":2,"projects":[{"path":"/a","name":"A","last_opened":"2026-01-01T00:00:00Z","colour":"red"}],"sync":true}`
	require.NoError(t, os.WriteFile(r.Path(), []byte(content), 0o600))
	l, err := r.List(ctx)
	require.NoError(t, err)
	require.Len(t, l.Entries, 1)
	require.Len(t, l.Problems, 1)
	assert.Equal(t, CodeNewerVersion, l.Problems[0].Code)
	for _, f := range []func() error{
		func() error { _, err := r.Touch(context.Background(), tmp(t), "B"); return err },
		func() error { _, err := r.Forget(context.Background(), "/a"); return err },
		func() error {
			_, _, err := r.Update(context.Background(), "/a", func(e *core.ProjectEntry) { e.Archived = true })
			return err
		},
	} {
		err := f()
		require.Error(t, err)
		assert.Equal(t, CodeNewerVersion, contract.ProblemsOf(err)[0].Code)
	}
	got, _ := os.ReadFile(r.Path())
	assert.Equal(t, content, string(got))
}

// Fields this version does not know survive a rewrite.
func TestRegistry_KeepsUnknownFields(t *testing.T) {
	r := Open(tmp(t), clock())
	content := `{"version":1,"projects":[{"path":"/a","name":"A","last_opened":"2026-01-01T00:00:00Z","colour":"red","tags":["x"]}],"sync":{"on":true}}`
	require.NoError(t, os.WriteFile(r.Path(), []byte(content), 0o600))
	_, err := r.Touch(context.Background(), tmp(t), "B")
	require.NoError(t, err)
	var doc struct {
		Sync     map[string]bool            `json:"sync"`
		Projects []map[string]any           `json:"projects"`
		Other    map[string]json.RawMessage `json:"-"`
	}
	data, err := os.ReadFile(r.Path())
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(data, &doc))
	assert.Equal(t, map[string]bool{"on": true}, doc.Sync)
	require.Len(t, doc.Projects, 2)
	a := doc.Projects[1]
	assert.Equal(t, "/a", a["path"])
	assert.Equal(t, "red", a["colour"])
	assert.Equal(t, []any{"x"}, a["tags"])
}

// Times are written to the nanosecond and ordered as times: switches less
// than a second apart, and a whole second, still order.
func TestRegistry_FastSwitchesOrder(t *testing.T) {
	ctx := context.Background()
	base := time.Date(2026, 1, 1, 0, 0, 5, 0, time.UTC)
	steps := []time.Duration{0, 500 * time.Millisecond, 520 * time.Millisecond, time.Second, 1001 * time.Millisecond}
	i := 0
	r := Open(tmp(t), func() time.Time { d := steps[i]; i++; return base.Add(d) })
	root := tmp(t)
	var want []string
	for n := range steps {
		p := filepath.Join(root, fmt.Sprintf("p%d", n))
		_, err := r.Touch(context.Background(), p, "P")
		require.NoError(t, err)
		want = append([]string{p}, want...)
	}
	l, _ := r.List(ctx)
	var got []string
	for _, e := range l.Entries {
		got = append(got, e.Path)
	}
	assert.Equal(t, want, got)
	// Written by an older version: whole seconds still read and order.
	require.NoError(t, os.WriteFile(r.Path(), []byte(`{"version":1,"projects":[`+
		`{"path":"/a","name":"A","last_opened":"2026-01-01T00:00:05Z"},`+
		`{"path":"/b","name":"B","last_opened":"2026-01-01T00:00:05.5Z"}]}`), 0o600))
	l, _ = r.List(ctx)
	require.Len(t, l.Entries, 2)
	assert.Equal(t, "/b", l.Entries[0].Path)
}

// Two processes changing the list at once lose no update: each Registry
// value here stands for a process (its own mutex), so only the lock file
// keeps them apart.
func TestRegistry_ConcurrentWritersLoseNothing(t *testing.T) {
	ctx := context.Background()
	dir, root := tmp(t), tmp(t)
	const writers, each = 8, 10
	var wg sync.WaitGroup
	for w := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := Open(dir, nil)
			for i := range each {
				_, err := r.Touch(context.Background(), filepath.Join(root, fmt.Sprintf("w%d-%d", w, i)), "P")
				assert.NoError(t, err)
			}
		}()
	}
	wg.Wait()
	l, err := Open(dir, nil).List(ctx)
	require.NoError(t, err)
	assert.Len(t, l.Entries, writers*each)
	assert.Empty(t, l.Problems)
}

// A lock held past the wait fails with projects.locked, and the list is
// unchanged.
func TestRegistry_LockTimesOut(t *testing.T) {
	dir := tmp(t)
	r := Open(dir, clock())
	_, err := r.Touch(context.Background(), tmp(t), "A")
	require.NoError(t, err)
	before, _ := os.ReadFile(r.Path())
	unlock, busy, err := lockFile(r.Path() + ".lock")
	require.NoError(t, err)
	require.False(t, busy)
	defer unlock()
	other := Open(dir, clock())
	other.wait = 50 * time.Millisecond
	_, err = other.Touch(context.Background(), tmp(t), "B")
	require.Error(t, err)
	assert.Equal(t, CodeLocked, contract.ProblemsOf(err)[0].Code)
	after, _ := os.ReadFile(r.Path())
	assert.Equal(t, before, after)
}

// A symbolic link to a listed project is the same project.
func TestRegistry_AliasIsTheSameProject(t *testing.T) {
	r := Open(tmp(t), clock())
	real := filepath.Join(tmp(t), "real")
	require.NoError(t, os.MkdirAll(real, 0o755))
	real, err := filepath.EvalSymlinks(real)
	require.NoError(t, err)
	alias := filepath.Join(tmp(t), "alias")
	require.NoError(t, os.Symlink(real, alias))
	_, err = r.Touch(context.Background(), real, "Real")
	require.NoError(t, err)
	_, _, err = r.Update(context.Background(), real, func(e *core.ProjectEntry) { e.Archived = true })
	require.NoError(t, err)
	e, ok, err := r.Find(alias)
	require.NoError(t, err)
	require.True(t, ok)
	assert.True(t, e.Archived)
	assert.Equal(t, real, e.Path)
	// A path below the alias that does not exist yet resolves through it.
	c, err := Canon(filepath.Join(alias, "new", "dir"))
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(real, "new", "dir"), c)
}

// The list is never read or written through a symbolic link.
func TestRegistry_RefusesALink(t *testing.T) {
	ctx := context.Background()
	r := Open(tmp(t), clock())
	victim := filepath.Join(tmp(t), "victim.json")
	content := `{"version":1,"projects":[]}`
	require.NoError(t, os.WriteFile(victim, []byte(content), 0o600))
	require.NoError(t, os.Symlink(victim, r.Path()))

	l, err := r.List(ctx)
	require.NoError(t, err)
	require.Len(t, l.Problems, 1)
	assert.Contains(t, l.Problems[0].Message, "symbolic link")

	_, err = r.Touch(context.Background(), tmp(t), "X")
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
	dir := tmp(t)
	r := Open(dir, clock())
	_, err := r.Touch(context.Background(), tmp(t), "A")
	require.NoError(t, err)
	before, _ := os.ReadFile(r.Path())
	// A write that fails part way (the directory read only) leaves the
	// list as it was.
	require.NoError(t, os.Chmod(dir, 0o500))
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	if _, err := r.Touch(context.Background(), tmp(t), "B"); err == nil {
		t.Skip("the directory is writable anyway (running as root)")
	}
	after, _ := os.ReadFile(r.Path())
	assert.Equal(t, before, after)
	l, _ := r.List(ctx)
	assert.Len(t, l.Entries, 1)
}

// tmp is a temporary directory by its canonical name (on macOS /var is a
// link to /private/var, and the list keeps canonical paths).
func tmp(t *testing.T) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	return d
}

// A project moved and linked back from its old name is still its entry:
// find, unarchive and forget reach it through either name.
func TestRegistry_MovedAndLinkedBack(t *testing.T) {
	ctx := context.Background()
	r := Open(tmp(t), clock())
	root := tmp(t)
	p1 := filepath.Join(root, "p1")
	require.NoError(t, os.Mkdir(p1, 0o755))
	_, err := r.Touch(ctx, p1, "P1")
	require.NoError(t, err)
	_, _, err = r.Update(ctx, p1, func(e *core.ProjectEntry) { e.Archived = true })
	require.NoError(t, err)
	real := filepath.Join(root, "p1real")
	require.NoError(t, os.Rename(p1, real))
	require.NoError(t, os.Symlink(real, p1))

	for _, name := range []string{p1, real} {
		e, ok, err := r.Find(name)
		require.NoError(t, err)
		require.True(t, ok, name)
		assert.True(t, e.Archived, name)
	}
	e, ok, err := r.Update(ctx, real, func(e *core.ProjectEntry) { e.Archived = false })
	require.NoError(t, err)
	require.True(t, ok)
	assert.False(t, e.Archived)
	ok, err = r.Forget(ctx, p1)
	require.NoError(t, err)
	assert.True(t, ok)
	l, _ := r.List(ctx)
	assert.Empty(t, l.Entries)
}

// Waiting for another process's lock holds nothing in this process (a
// list answers meanwhile) and stops when ctx is done.
func TestRegistry_LockWaitHonoursContext(t *testing.T) {
	dir := tmp(t)
	r := Open(dir, clock())
	_, err := r.Touch(context.Background(), tmp(t), "A")
	require.NoError(t, err)
	unlock, busy, err := lockFile(r.Path() + ".lock")
	require.NoError(t, err)
	require.False(t, busy)
	defer unlock()
	r.wait = time.Hour
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := r.Touch(ctx, tmp(t), "B")
		done <- err
	}()
	l, err := r.List(context.Background()) // r.mu is free while Touch waits
	require.NoError(t, err)
	assert.Len(t, l.Entries, 1)
	select {
	case err := <-done:
		t.Fatalf("Touch did not wait for the lock: %v", err)
	default:
	}
	cancel()
	err = <-done
	require.Error(t, err)
	assert.Equal(t, CodeLocked, contract.ProblemsOf(err)[0].Code)
}

// A lock that cannot be taken for another reason than another holder (no
// locks on this file system) does not refuse the change: it goes ahead,
// and list warns.
func TestRegistry_NoLocksGoesAheadUnlocked(t *testing.T) {
	ctx := context.Background()
	r := Open(tmp(t), clock())
	r.tryLock = func(string) (func(), bool, error) { return nil, false, syscall.ENOLCK }
	_, err := r.Touch(ctx, tmp(t), "A")
	require.NoError(t, err)
	l, err := r.List(ctx)
	require.NoError(t, err)
	assert.Len(t, l.Entries, 1)
	require.Len(t, l.Problems, 1)
	assert.Equal(t, CodeUnlocked, l.Problems[0].Code)

	r.tryLock = lockFile // locks work again: the warning goes
	_, err = r.Touch(ctx, tmp(t), "B")
	require.NoError(t, err)
	l, _ = r.List(ctx)
	assert.Empty(t, l.Problems)
}

// The lock file where there is no flock: exclusive, with the holder's pid
// and time; one older than 30 s was left by a dead process and is taken
// over, one younger is busy.
func TestExclusiveLock(t *testing.T) {
	name := filepath.Join(tmp(t), "projects.json.lock")
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	unlock, busy, err := exclusiveLock(name, clock)
	require.NoError(t, err)
	require.False(t, busy)
	data, err := os.ReadFile(name)
	require.NoError(t, err)
	assert.Equal(t, fmt.Sprintf("%d %s\n", os.Getpid(), now.Format(time.RFC3339Nano)), string(data))
	_, busy, err = exclusiveLock(name, clock)
	require.NoError(t, err)
	assert.True(t, busy, "held")
	now = now.Add(29 * time.Second)
	_, busy, _ = exclusiveLock(name, clock)
	assert.True(t, busy, "not stale yet")
	now = now.Add(2 * time.Second)
	unlock2, busy, err := exclusiveLock(name, clock)
	require.NoError(t, err)
	assert.False(t, busy, "stale: taken over")
	data, _ = os.ReadFile(name)
	assert.Contains(t, string(data), now.Format(time.RFC3339Nano), "it records the new holder")
	unlock2()
	_, err = os.Stat(name)
	assert.ErrorIs(t, err, os.ErrNotExist, "unlock removes it")
	unlock() // the dead holder's unlock removes nothing that is there
}
