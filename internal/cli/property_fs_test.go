//go:build !js

package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/store"
)

// Property 6: filesystem reality. For every write fixture, learn the files
// its real run writes, then plant a link at each (to a file outside the
// project and to another project file), at its directory, and at the
// temporary names beside it; run the project on a case-folding disk with
// the written file's directory spelled in another case; and run it in a
// subdirectory of a git repository. Nothing outside the files the operation
// means to write may change, a link is never written through, and nothing
// exits 70.

// writtenFiles runs a fixture once and returns the project files it changed
// (relative to the project), and the snapshot before and after.
func writtenFiles(t *testing.T, opName string, fx fixture) (paths []string, ok bool) {
	t.Helper()
	s, in := prepared(t, fx)
	before := snapshot(t, s.root)
	r := runFixture(t, s, opName, fx, in, nil)
	require.Equal(t, contract.ExitOK, r.code, trimmed(r.stdout))
	for _, c := range filesOnly(before.diff(snapshot(t, s.root))) {
		if p, ok := strings.CutPrefix(c.path, "proj/"); ok {
			paths = append(paths, p)
		}
	}
	return paths, len(paths) > 0
}

// fsTargets picks the written files to plant links at: all in full mode,
// else the first and the last.
func fsTargets(paths []string) []string {
	if fullProperties || len(paths) <= 2 {
		return paths
	}
	return []string{paths[0], paths[len(paths)-1]}
}

func TestProperty_LinksAreNeverWrittenThrough(t *testing.T) {
	cleanEnv(t)
	writeFixtures(t, func(t *testing.T, opName string, fx fixture) {
		if fx.writesOutside != "" {
			t.Skip("it writes " + fx.writesOutside + ", not the project")
		}
		paths, ok := writtenFiles(t, opName, fx)
		require.True(t, ok)
		for _, w := range fsTargets(paths) {
			// A link at the file, to a file outside the project and to
			// another file of the project.
			for _, inside := range []bool{false, true} {
				t.Run(fmt.Sprintf("link at %s (inside %v)", w, inside), func(t *testing.T) {
					s, in := prepared(t, fx)
					victim := filepath.Join(s.root, "outside", "victim.txt")
					target := victim
					if inside {
						v := insideVictim(paths)
						if v == "" {
							t.Skip("it writes every project file: none is left to point at")
						}
						target = filepath.Join(s.dir, v)
					} else {
						old, err := os.ReadFile(filepath.Join(s.dir, w))
						if err == nil {
							require.NoError(t, os.WriteFile(victim, old, 0o644))
						} else {
							require.NoError(t, os.WriteFile(victim, []byte("victim\n"), 0o644))
						}
					}
					abs := filepath.Join(s.dir, w)
					require.NoError(t, os.MkdirAll(filepath.Dir(abs), 0o755))
					_ = os.Remove(abs)
					require.NoError(t, os.Symlink(target, abs))
					guard := snapshotFile(t, target)
					r := runFixture(t, s, opName, fx, in, nil)
					checkEnvelope(t, opName+" with a link at "+w, r)
					assert.Equal(t, guard, snapshotFile(t, target), "the link's target changed: written through (%s)", trimmed(r.stdout))
					if fi, err := os.Lstat(abs); err == nil && r.code == contract.ExitOK && fi.Mode()&fs.ModeSymlink != 0 {
						// Left alone is fine only if the op had nothing to
						// write there after all.
						assert.Equal(t, guard, snapshotFile(t, target))
					}
					noTempLeft(t, s.dir)
				})
			}
			// The file's directory a link to a copy outside the project.
			if dir := path.Dir(w); dir != "." {
				t.Run("link at directory "+dir, func(t *testing.T) {
					s, in := prepared(t, fx)
					real := filepath.Join(s.dir, dir)
					copyDir := filepath.Join(s.root, "outside", "dircopy")
					if _, err := os.Stat(real); err == nil {
						require.NoError(t, os.Rename(real, copyDir))
					} else {
						require.NoError(t, os.MkdirAll(copyDir, 0o755))
					}
					require.NoError(t, os.MkdirAll(filepath.Dir(real), 0o755))
					require.NoError(t, os.Symlink(copyDir, real))
					outside := snapshot(t, filepath.Join(s.root, "outside"))
					r := runFixture(t, s, opName, fx, in, nil)
					checkEnvelope(t, opName+" with a link at "+dir, r)
					assert.Empty(t, describe(outside.diff(snapshot(t, filepath.Join(s.root, "outside")))),
						"files outside the project changed through a linked directory: %s", trimmed(r.stdout))
				})
			}
			// Links at the temporary names beside the file: the fixed
			// part of the pattern (.name.<random>.tmp) and the bare one.
			t.Run("links at temporary names of "+w, func(t *testing.T) {
				s, in := prepared(t, fx)
				base := path.Base(w)
				for _, tmp := range []string{"." + base + ".tmp", "." + base + ".0000000000000000.tmp", "." + base + "..tmp"} {
					abs := filepath.Join(s.dir, path.Dir(w), tmp)
					require.NoError(t, os.MkdirAll(filepath.Dir(abs), 0o755))
					require.NoError(t, os.Symlink(filepath.Join(s.root, "outside", "keep.txt"), abs))
				}
				outside := snapshot(t, filepath.Join(s.root, "outside"))
				r := runFixture(t, s, opName, fx, in, nil)
				checkEnvelope(t, opName+" with links at temporary names", r)
				if fx.deletesProject {
					// A link in contexts/ or gen/ stops it; one beside a file
					// at the root is not among the project's files.
					assert.Contains(t, []int{contract.ExitOK, contract.ExitConflict}, r.code, trimmed(r.stdout))
				} else {
					assert.Equal(t, contract.ExitOK, r.code, "a planted temporary name must not stop the write: %s", trimmed(r.stdout))
				}
				assert.Empty(t, describe(outside.diff(snapshot(t, filepath.Join(s.root, "outside")))))
			})
		}
	})
}

// insideVictim is a project file the fixture does not write: what an
// inside link points at.
func insideVictim(written []string) string {
	for _, p := range []string{"requirements.yaml", "glossary.yaml", "domainforge.yaml", "contexts/ordering/context.yaml"} {
		if !containsPath(written, p) {
			return p
		}
	}
	return "" // it writes them all (project delete)
}

func containsPath(ps []string, p string) bool {
	for _, x := range ps {
		if x == p {
			return true
		}
	}
	return false
}

func snapshotFile(t *testing.T, p string) string {
	t.Helper()
	data, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return "<absent>"
	}
	require.NoError(t, err)
	return string(data)
}

// noTempLeft fails when a run left a temporary file behind (a planted link
// is not one: it is a link).
func noTempLeft(t *testing.T, dir string) {
	t.Helper()
	for p, v := range snapshot(t, dir) {
		if strings.HasSuffix(p, ".tmp") && !strings.HasPrefix(v, "-> ") {
			t.Errorf("a temporary file was left behind: %s", p)
		}
	}
}

// TestProperty_ProjectInAGitRepository runs every write fixture with the
// project in a subdirectory of a git repository: the same files change as
// in a plain directory, and nothing in the repository outside the project.
func TestProperty_ProjectInAGitRepository(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git")
	}
	cleanEnv(t)
	writeFixtures(t, func(t *testing.T, opName string, fx fixture) {
		var plain []string
		if fx.writesOutside == "" {
			var ok bool
			plain, ok = writtenFiles(t, opName, fx)
			require.True(t, ok)
		}
		s, in := prepared(t, fx)
		cmd := exec.Command(git, "init", "-q", s.root)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
		before := snapshot(t, s.root)
		r := runFixture(t, s, opName, fx, in, nil)
		checkEnvelope(t, opName+" in a git repository", r)
		require.Equal(t, contract.ExitOK, r.code, trimmed(r.stdout))
		var got []string
		for _, c := range filesOnly(before.diff(snapshot(t, s.root))) {
			p, inProject := strings.CutPrefix(c.path, "proj/")
			if fx.writesOutside != "" && fx.outside(c.path) {
				continue
			}
			assert.True(t, inProject, "a file outside the project changed: %s", c.path)
			got = append(got, p)
		}
		if fx.writesOutside != "" {
			return
		}
		assert.Equal(t, plain, got, "the files written differ from a plain directory's")
	})
}

// TestProperty_CaseFoldingDisk runs every write fixture on a simulated
// case-insensitive disk (caseFS: macOS and Windows defaults) with the
// directory of the first file it writes spelled in another case. The
// operation must succeed as on a case-sensitive disk, leave no two paths
// that differ only in case, and leave the same model (export) as there.
func TestProperty_CaseFoldingDisk(t *testing.T) {
	cleanEnv(t)
	writeFixtures(t, func(t *testing.T, opName string, fx fixture) {
		if fx.writesOutside != "" || fx.project == "empty" || fx.deletesProject {
			t.Skip("no project directory to alias, or no model after it")
		}
		paths, ok := writtenFiles(t, opName, fx)
		require.True(t, ok)

		plain, in := prepared(t, fx)
		rp := runFixture(t, plain, opName, fx, in, nil)
		require.Equal(t, contract.ExitOK, rp.code)
		want := exportOf(t, plain.dir, nil)

		s, in := prepared(t, fx)
		alias := aliasDir(t, s.dir, paths)
		if alias == "" {
			t.Skip("every written file is at the project root")
		}
		o := &runOpts{files: func(dir string) (core.Files, error) { return openCaseFS(dir) }, config: s.configFile()}
		if fx.schema != nil {
			o.schema = fx.schema()
		}
		r := cliRun(t, s.dir, opName, in, o)
		checkEnvelope(t, opName+" on a case-folding disk", r)
		if r.code == contract.ExitConflict && strings.Contains(r.stdout, `"model.conflict"`) {
			knownBug(t, "case conflict")
		}
		require.Equal(t, rp.code, r.code, "with %s spelled %s: %s", strings.ToLower(alias), alias, trimmed(r.stdout))
		noCaseTwins(t, s.dir)
		assert.Equal(t, sortedExport(t, want), sortedExport(t, exportOf(t, s.dir, o)), "the model differs from a case-sensitive disk's")

		// fmt on the aliased layout must not lose anything either (a move
		// from Objects/x.yaml to objects/x.yaml is a write and a removal
		// of the same file there).
		f := cliRun(t, s.dir, "fmt", map[string]any{}, o)
		checkEnvelope(t, "fmt on a case-folding disk", f)
		noCaseTwins(t, s.dir)
		assert.Equal(t, sortedExport(t, want), sortedExport(t, exportOf(t, s.dir, o)), "fmt changed the model on a case-folding disk")
	})
}

func noCaseTwins(t *testing.T, dir string) {
	t.Helper()
	seen := map[string]string{}
	for p := range snapshot(t, dir) {
		k := strings.ToLower(p)
		assert.Empty(t, seen[k], "two paths differ only in case: %s and %s", seen[k], p)
		seen[k] = p
	}
}

// sortedExport is an export with its contexts in name order: export lists
// them in the order of their directories' names (byte order), which a
// case-aliased directory changes.
func sortedExport(t *testing.T, data string) string {
	t.Helper()
	var doc map[string]any
	require.NoError(t, json.Unmarshal([]byte(data), &doc))
	if cs, ok := doc["contexts"].([]any); ok {
		sort.SliceStable(cs, func(i, j int) bool {
			a, _ := cs[i].(map[string]any)
			b, _ := cs[j].(map[string]any)
			return fmt.Sprint(a["name"]) < fmt.Sprint(b["name"])
		})
	}
	out, err := json.MarshalIndent(doc, "", " ")
	require.NoError(t, err)
	return string(out)
}

// exportOf is the project's export, as JSON data.
func exportOf(t *testing.T, dir string, o *runOpts) string {
	t.Helper()
	r := cliRun(t, dir, "export", map[string]any{}, o)
	require.Equal(t, contract.ExitOK, r.code, trimmed(r.stdout))
	return string(decodeEnvelope(t, r.stdout).Data)
}

// aliasDir respells the directory of the first written file that is in an
// existing directory below the root (contexts/ordering -> contexts/Ordering)
// and returns its new spelling.
func aliasDir(t *testing.T, dir string, written []string) string {
	t.Helper()
	for _, w := range written {
		d := path.Dir(w)
		if d == "." {
			continue
		}
		if _, err := os.Stat(filepath.Join(dir, d)); err != nil {
			continue
		}
		base := path.Base(d)
		respelt := path.Join(path.Dir(d), strings.ToUpper(base[:1])+base[1:])
		if respelt == d {
			respelt = path.Join(path.Dir(d), strings.ToLower(base[:1])+base[1:])
		}
		require.NoError(t, os.Rename(filepath.Join(dir, d), filepath.Join(dir, respelt)))
		return respelt
	}
	return ""
}

// caseFS is a case-insensitive, case-preserving view of a directory: each
// name resolves, component by component, to the entry whose name equals it
// ignoring case, as on macOS and Windows.
type caseFS struct {
	dir   string
	inner *store.OSFiles
}

func openCaseFS(dir string) (*caseFS, error) {
	inner, err := store.Open(dir)
	if err != nil {
		return nil, err
	}
	return &caseFS{dir: dir, inner: inner}, nil
}

// resolve maps name to the spelling on disk of each existing component.
func (c *caseFS) resolve(name string) string {
	if name == "." || name == "" {
		return name
	}
	parts := strings.Split(name, "/")
	cur := ""
	for i, p := range parts {
		next := path.Join(cur, p)
		if _, err := os.Lstat(filepath.Join(c.dir, next)); err != nil {
			entries, err := os.ReadDir(filepath.Join(c.dir, cur))
			found := false
			if err == nil {
				for _, e := range entries {
					if strings.EqualFold(e.Name(), p) {
						next, found = path.Join(cur, e.Name()), true
						break
					}
				}
			}
			if !found {
				return path.Join(append([]string{cur}, parts[i:]...)...)
			}
		}
		cur = next
	}
	return cur
}

func (c *caseFS) exists(name string) bool {
	_, err := os.Lstat(filepath.Join(c.dir, name))
	return err == nil
}

func (c *caseFS) Open(name string) (fs.File, error)     { return c.inner.Open(c.resolve(name)) }
func (c *caseFS) ReadFile(name string) ([]byte, error)  { return c.inner.ReadFile(c.resolve(name)) }
func (c *caseFS) WriteFile(name string, b []byte) error { return c.inner.WriteFile(c.resolve(name), b) }
func (c *caseFS) Remove(name string) error              { return c.inner.Remove(c.resolve(name)) }
func (c *caseFS) Lstat(name string) (fs.FileInfo, error) {
	return c.inner.Lstat(c.resolve(name))
}
func (c *caseFS) ReadLink(name string) (string, error) { return c.inner.ReadLink(c.resolve(name)) }
func (c *caseFS) Chmod(name string, mode fs.FileMode) error {
	return c.inner.Chmod(c.resolve(name), mode)
}

func (c *caseFS) WriteNew(name string, b []byte) error {
	r := c.resolve(name)
	if c.exists(r) {
		return &fs.PathError{Op: "write", Path: name, Err: fs.ErrExist}
	}
	return c.inner.WriteNew(r, b)
}

// Rename keeps the new spelling, replacing whatever the new name resolves
// to; a rename that only changes case renames the entry in place.
func (c *caseFS) Rename(oldname, newname string) error {
	ro := c.resolve(oldname)
	parent := c.resolve(path.Dir(newname))
	tgt := path.Join(parent, path.Base(newname))
	if alias := c.resolve(newname); alias != tgt && alias != ro && c.exists(alias) {
		if err := c.inner.Remove(alias); err != nil {
			return err
		}
	}
	return c.inner.Rename(ro, tgt)
}

var _ core.Files = (*caseFS)(nil)

func TestCaseFS_ResolvesIgnoringCase(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "Contexts", "Ordering"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "Contexts", "Ordering", "Context.yaml"), []byte("x"), 0o644))
	c, err := openCaseFS(dir)
	require.NoError(t, err)
	got, err := c.ReadFile("contexts/ordering/context.yaml")
	require.NoError(t, err)
	assert.Equal(t, "x", string(got))
	require.ErrorIs(t, c.WriteNew("contexts/ordering/CONTEXT.YAML", []byte("y")), fs.ErrExist)
	require.NoError(t, c.Rename("contexts/ordering", "contexts/ordering"))
	_, err = os.Stat(filepath.Join(dir, "Contexts", "ordering", "Context.yaml"))
	require.NoError(t, err, "a case-only rename respells the entry")
}
