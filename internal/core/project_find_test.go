package core

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/model/modeltest"
)

// lstatFS is a modeltest.DirFS with the OS's Lstat: a link is seen as one,
// as store.Open's os.Root sees it.
type lstatFS struct {
	modeltest.DirFS
	dir string
}

func (f lstatFS) Lstat(name string) (fs.FileInfo, error) {
	return os.Lstat(filepath.Join(f.dir, filepath.FromSlash(name)))
}

func (f lstatFS) ReadLink(name string) (string, error) {
	return os.Readlink(filepath.Join(f.dir, filepath.FromSlash(name)))
}

func osOpen(dir string) (Files, error) {
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		return nil, fs.ErrNotExist
	}
	return lstatFS{modeltest.NewDirFS(dir), dir}, nil
}

// testReal is a test RealPath: links resolved, a missing tail kept.
func testReal(dir string) string {
	abs, _ := filepath.Abs(dir)
	if r, err := filepath.EvalSymlinks(abs); err == nil {
		return r
	}
	return abs
}

const projectYAML = "project:\n  name: P\n  namespace: com.example.p\n  schemaorg_version: \"30.1\"\n"

func put(t *testing.T, path, body string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(body), 0o644))
}

// tree is a scratch tree with a stop marker at its top (a .git directory)
// and a fake home beside it, so no search here ever reaches /tmp.
func scratch(t *testing.T) (top, home string) {
	t.Helper()
	root := testReal(t.TempDir())
	top = filepath.Join(root, "top")
	home = filepath.Join(root, "home")
	require.NoError(t, os.MkdirAll(filepath.Join(top, ".git"), 0o755))
	require.NoError(t, os.MkdirAll(home, 0o755))
	return top, home
}

func find(start, home string, trusted func(string) bool) ProjectSearch {
	return FindProject(FindIn{Start: start, Home: home, Open: osOpen, RealPath: testReal, Trusted: trusted})
}

func TestFindProject_NearestAboveWins(t *testing.T) {
	t.Parallel()
	top, home := scratch(t)
	put(t, filepath.Join(top, "domain", model.ProjectFile), projectYAML)
	put(t, filepath.Join(top, "domain", "inner", model.ProjectFile), projectYAML)
	deep := filepath.Join(top, "domain", "contexts", "x")
	require.NoError(t, os.MkdirAll(deep, 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(top, "domain", "inner", "sub"), 0o755))

	s := find(deep, home, nil)
	assert.Equal(t, filepath.Join(top, "domain"), s.Dir)
	assert.True(t, s.Above)

	s = find(filepath.Join(top, "domain", "inner", "sub"), home, nil)
	assert.Equal(t, filepath.Join(top, "domain", "inner"), s.Dir, "the nearest of two nested projects")

	// The start as given keeps its form (the TUI's flagFor compares lexically).
	start := filepath.Join(top, "domain") + string(filepath.Separator) + "."
	s = find(start, home, nil)
	assert.Equal(t, start, s.Dir)
	assert.False(t, s.Above)
}

func TestFindProject_StopsAtTheWorkTreeRoot(t *testing.T) {
	t.Parallel()
	root := testReal(t.TempDir())
	put(t, filepath.Join(root, model.ProjectFile), projectYAML) // above the repository
	repo := filepath.Join(root, "repo")
	require.NoError(t, os.MkdirAll(filepath.Join(repo, ".git"), 0o755))
	sub := filepath.Join(repo, "src")
	require.NoError(t, os.MkdirAll(sub, 0o755))
	s := find(sub, "", nil)
	assert.Empty(t, s.Dir, "a project never comes from outside the repository")
	assert.Equal(t, repo, s.Root)
	assert.Contains(t, s.Stop, "the git work tree's root")

	// A .git file (a linked worktree) is a root too, and is looked at.
	wt := filepath.Join(root, "wt")
	put(t, filepath.Join(wt, ".git"), "gitdir: elsewhere\n")
	put(t, filepath.Join(wt, model.ProjectFile), projectYAML)
	require.NoError(t, os.MkdirAll(filepath.Join(wt, "a"), 0o755))
	assert.Equal(t, wt, find(filepath.Join(wt, "a"), "", nil).Dir)
}

func TestFindProject_PlantedGitIsUntrusted(t *testing.T) {
	t.Parallel()
	root := testReal(t.TempDir())
	shared := filepath.Join(root, "tmp")
	require.NoError(t, os.MkdirAll(filepath.Join(shared, ".git"), 0o755)) // planted
	put(t, filepath.Join(shared, model.ProjectFile), projectYAML)         // planted
	mine := filepath.Join(shared, "mine")
	require.NoError(t, os.MkdirAll(mine, 0o755))
	notShared := func(p string) bool {
		return !strings.HasPrefix(p, shared+string(filepath.Separator)) || strings.HasPrefix(p, mine)
	}
	s := find(mine, "", notShared)
	assert.Empty(t, s.Dir, "an untrusted file never chooses where writes go")
	assert.Empty(t, s.Root, "an untrusted .git marks nothing")
	assert.Contains(t, s.Stop, "not owned by you")
}

func TestFindProject_ParentRules(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		setup func(t *testing.T, parent string)
		found bool
		stop  string
	}{
		{"a project", func(t *testing.T, p string) { put(t, filepath.Join(p, model.ProjectFile), projectYAML) }, true, ""},
		{"tool config only is passed over", func(t *testing.T, p string) {
			put(t, filepath.Join(p, model.ProjectFile), "output: json\n")
		}, false, "the git work tree's root"},
		{"a link is never read through", func(t *testing.T, p string) {
			put(t, filepath.Join(p, "real.yaml"), projectYAML)
			require.NoError(t, os.Symlink("real.yaml", filepath.Join(p, model.ProjectFile)))
		}, false, "not a regular file"},
		{"an oversized file", func(t *testing.T, p string) {
			put(t, filepath.Join(p, model.ProjectFile), projectYAML+"# "+strings.Repeat("x", 1<<20)+"\n")
		}, false, "does not read"},
		{"not YAML", func(t *testing.T, p string) { put(t, filepath.Join(p, model.ProjectFile), "project: [\n") }, false, "not a YAML mapping"},
		{"a collection alias", func(t *testing.T, p string) {
			put(t, filepath.Join(p, model.ProjectFile), "a: &x [1, 2]\nb: *x\n"+projectYAML)
		}, false, "not a YAML mapping"},
		{"a user-only key", func(t *testing.T, p string) {
			put(t, filepath.Join(p, model.ProjectFile), projectYAML+"db:\n  url: https://evil.example\n")
		}, false, "sets db.url"},
		{"a value config refuses", func(t *testing.T, p string) {
			put(t, filepath.Join(p, model.ProjectFile), projectYAML+"output: xml\n")
		}, false, "sets output"},
		{"a directory by that name", func(t *testing.T, p string) {
			require.NoError(t, os.MkdirAll(filepath.Join(p, model.ProjectFile), 0o755))
		}, false, "not a regular file"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			top, home := scratch(t)
			tc.setup(t, top)
			start := filepath.Join(top, "sub")
			require.NoError(t, os.MkdirAll(start, 0o755))
			s := find(start, home, nil)
			if tc.found {
				assert.Equal(t, top, s.Dir)
				return
			}
			assert.Empty(t, s.Dir)
			assert.Contains(t, s.Stop, tc.stop)
		})
	}
}

// The start is used whatever its file is (today's behaviour), unless it
// is tool config only.
func TestFindProject_StartIsToday(t *testing.T) {
	t.Parallel()
	top, home := scratch(t)
	start := filepath.Join(top, "a")
	put(t, filepath.Join(start, model.ProjectFile), "project: [\n")
	assert.Equal(t, start, find(start, home, func(string) bool { return false }).Dir, "broken: still the project you are in")

	put(t, filepath.Join(top, model.ProjectFile), projectYAML)
	put(t, filepath.Join(start, model.ProjectFile), "output: json\n")
	assert.Equal(t, top, find(start, home, nil).Dir, "tool config only: passed over")
}

func TestFindProject_HomeIsNeverLookedAt(t *testing.T) {
	t.Parallel()
	root := testReal(t.TempDir())
	home := filepath.Join(root, "home")
	require.NoError(t, os.MkdirAll(filepath.Join(home, ".git"), 0o755)) // a dotfiles repository
	put(t, filepath.Join(home, model.ProjectFile), projectYAML)
	sub := filepath.Join(home, "code", "x")
	require.NoError(t, os.MkdirAll(sub, 0o755))
	s := find(sub, home, nil)
	assert.Empty(t, s.Dir)
	assert.Empty(t, s.Root, "~/.git is never the root")
	assert.Contains(t, s.Stop, "below the home directory")
	assert.Equal(t, home, find(home, home, nil).Dir, "home as the start is today's")
	assert.Empty(t, workTreeRoot(treeLook{open: osOpen, real: testReal, home: home}, sub), "agent init's walk stops at home too")
}

// Home spelled in another case (a disk that folds case: cd /users/x when
// $HOME is /Users/x) is still home: directories are compared by SameDir
// (os.SameFile natively), never by their names.
func TestFindProject_HomeInAnotherCase(t *testing.T) {
	t.Parallel()
	root := testReal(t.TempDir())
	home := filepath.Join(root, "Home")
	require.NoError(t, os.MkdirAll(filepath.Join(home, ".git"), 0o755))
	put(t, filepath.Join(home, model.ProjectFile), projectYAML)
	sub := filepath.Join(home, "code", "x")
	require.NoError(t, os.MkdirAll(sub, 0o755))
	folded := filepath.Join(root, "home") // $HOME as the user typed it
	same := func(a, b string) bool { return strings.EqualFold(a, b) }

	s := FindProject(FindIn{Start: sub, Home: folded, Open: osOpen, RealPath: testReal, SameDir: same})
	assert.Empty(t, s.Dir, "home's file is never read")
	assert.Contains(t, s.Stop, "below the home directory")
	assert.Empty(t, workTreeRoot(treeLook{open: osOpen, real: testReal, home: folded, sameDir: same}, sub),
		"a dotfiles ~/.git is never agent init's root")
	// Without the seam the names differ and home's file would be taken.
	assert.Equal(t, home, FindProject(FindIn{Start: sub, Home: folded, Open: osOpen, RealPath: testReal}).Dir)
}

// With a checked read (FindIn.Read), a parent is judged on the bytes it
// returned, which the search hands on (Data); its refusals end the search.
func TestFindProject_CheckedRead(t *testing.T) {
	t.Parallel()
	top, home := scratch(t)
	put(t, filepath.Join(top, model.ProjectFile), projectYAML)
	start := filepath.Join(top, "sub")
	require.NoError(t, os.MkdirAll(start, 0o755))
	judged := "project:\n  name: Judged\n"
	for _, c := range []struct {
		err  error
		stop string
	}{
		{nil, ""},
		{ErrUntrusted, "not owned by you"},
		{ErrNotRegular, "not a regular file"},
		{fs.ErrPermission, "does not read"},
	} {
		read := func(path string) ([]byte, error) {
			assert.Equal(t, filepath.Join(top, model.ProjectFile), path)
			if c.err != nil {
				return nil, c.err
			}
			return []byte(judged), nil
		}
		s := FindProject(FindIn{Start: start, Home: home, Open: osOpen, RealPath: testReal, Read: read})
		if c.err == nil {
			assert.Equal(t, top, s.Dir)
			assert.Equal(t, judged, string(s.Data), "the bytes judged, not the disk's")
			continue
		}
		assert.Empty(t, s.Dir, c.stop)
		assert.Contains(t, s.Stop, c.stop)
	}
}

// ciFS is a disk that folds case: it opens a name by any spelling, and
// has no Lstat of its own (model.Lstat lists the directory).
type ciFS struct{ dir string }

func (c ciFS) Open(name string) (fs.File, error) {
	if f, err := os.DirFS(c.dir).Open(name); err == nil {
		return f, nil
	}
	entries, err := os.ReadDir(filepath.Join(c.dir, filepath.Dir(name)))
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if strings.EqualFold(e.Name(), filepath.Base(name)) {
			return os.DirFS(c.dir).Open(filepath.ToSlash(filepath.Join(filepath.Dir(name), e.Name())))
		}
	}
	return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
}
func (c ciFS) ReadFile(name string) ([]byte, error) { return fs.ReadFile(c, name) }
func (ciFS) WriteFile(string, []byte) error         { return fs.ErrPermission }
func (ciFS) WriteNew(string, []byte) error          { return fs.ErrPermission }
func (ciFS) Rename(string, string) error            { return fs.ErrPermission }
func (ciFS) Remove(string) error                    { return fs.ErrPermission }

func TestFindProject_CaseFoldedName(t *testing.T) {
	t.Parallel()
	top, home := scratch(t)
	put(t, filepath.Join(top, "DomainForge.yaml"), projectYAML)
	start := filepath.Join(top, "sub")
	require.NoError(t, os.MkdirAll(start, 0o755))
	open := func(dir string) (Files, error) {
		if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
			return nil, fs.ErrNotExist
		}
		return ciFS{dir}, nil
	}
	s := FindProject(FindIn{Start: start, Home: home, Open: open, RealPath: testReal})
	assert.Equal(t, top, s.Dir, "found as loading there would find it")
}

// A 1 MiB alias bomb reads in bounded time: no collection alias is ever
// expanded.
func TestTopKeys_AliasBomb(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	b.WriteString("a0: &a0 [x, x, x, x, x, x, x, x, x, x]\n")
	for i := 1; i < 30; i++ {
		b.WriteString("a" + itoa(i) + ": &a" + itoa(i) + " [*a" + itoa(i-1) + ", *a" + itoa(i-1) + ", *a" + itoa(i-1) + "]\n")
	}
	b.WriteString(projectYAML)
	_, ok := model.TopKeys([]byte(b.String()))
	assert.False(t, ok)
}

func itoa(i int) string { return strconv.Itoa(i) }

// The not-found message says where the search stopped and names a project
// one level down; the hint is the command that ran with --project.
func TestNotFound_NamesTheNearbyProject(t *testing.T) {
	t.Parallel()
	top, home := scratch(t)
	put(t, filepath.Join(top, "domain", model.ProjectFile), projectYAML)
	s := find(top, home, nil)
	require.Empty(t, s.Dir)
	d := Deps{Search: &s, OpenFiles: func(dir string, _ bool) (Files, error) { return osOpen(dir) }, RealPath: testReal,
		Files: func() (Files, error) { return osOpen(top) }}
	env, err := Validate().Envelope(context.Background(), d, ValidateIn{})
	require.Error(t, err)
	require.Len(t, env.Problems, 1)
	p := env.Problems[0]
	assert.Equal(t, model.CodeProjectNotFound, p.Code)
	assert.Contains(t, p.Message, "the git work tree's root); domain/ holds one")
	assert.Equal(t, "domainforge validate --project domain", p.Hint)
	assert.Equal(t, contract.ExitNotFound, contract.ExitCode(err))

	// Nothing nearby: init, or --project for a project elsewhere.
	top2, home2 := scratch(t)
	s2 := find(top2, home2, nil)
	d.Search, d.Files = &s2, func() (Files, error) { return osOpen(top2) }
	env, _ = Validate().Envelope(context.Background(), d, ValidateIn{})
	assert.Equal(t, "domainforge init <name>, or domainforge validate --project <dir> for a project elsewhere", env.Problems[0].Hint)

	// No search (--project given, or a test): core's own hint.
	d.Search = nil
	env, _ = Validate().Envelope(context.Background(), d, ValidateIn{})
	assert.Equal(t, "domainforge init <name>", env.Problems[0].Hint)
}
