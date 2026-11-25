//go:build !js

package filesapi_test

import (
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/config"
	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/filesapi"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// recOpener records what the handler asks it to open and opens the
// import's directory (projectDir joined with path) when it is under root,
// as store.Imports would (its own checks, links among them, are tested
// there and in the bridge's parity). It checks the handler names the
// served project's directory, never another.
type recOpener struct {
	mu       sync.Mutex
	asked    []string
	wrongDir []string // the project directories asked that were not dir
	dir      string   // the served project's directory
	root     string   // "" allows nothing
}

func (o *recOpener) OpenRoot(projectDir, path string) (*os.Root, error) {
	o.mu.Lock()
	o.asked = append(o.asked, path)
	if projectDir != o.dir {
		o.wrongDir = append(o.wrongDir, projectDir)
	}
	o.mu.Unlock()
	target := filepath.Join(projectDir, filepath.FromSlash(path))
	rel, err := filepath.Rel(o.root, target)
	if o.root == "" || err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil, contract.Fail(contract.ExitUsage, model.CodeImportNotAllowed, "import path "+path+" is outside the directories import_roots allows", "")
	}
	r, err := os.OpenRoot(target)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, contract.Fail(contract.ExitNotFound, model.CodeImportNotFound, "import path "+path+" is not there", "")
	}
	return r, err
}

func (o *recOpener) calls() (asked, wrong []string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]string(nil), o.asked...), append([]string(nil), o.wrongDir...)
}

// fed is a served project (proj) beside directories under one import
// root (the test's temp directory, canonical).
type fed struct {
	root, proj string
	ps         []*filesapi.Project
	op         *recOpener
	srv        *httptest.Server
}

const libProject = "project:\n  name: Lib\n  namespace: x.lib\n"

// projFile is a served project's domainforge.yaml importing each path.
func projFile(extra string, paths ...string) string {
	s := "project:\n  name: P\n  namespace: x.p\n" + extra
	if len(paths) > 0 {
		s += "imports:\n"
		for i, p := range paths {
			s += "  - name: I" + string(rune('a'+i)) + "\n    path: " + p + "\n    namespace: x.i" + string(rune('a'+i)) + "\n"
		}
	}
	return s
}

func newFed(t *testing.T, projYAML string) *fed {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	f := &fed{root: root, proj: filepath.Join(root, "proj")}
	write(t, f.proj, "domainforge.yaml", projYAML)
	f.ps, err = filesapi.OpenProjects([]string{f.proj}, filesapi.Roots{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = f.ps[0].Close() })
	f.op = &recOpener{dir: f.ps[0].Dir, root: root}
	fh, err := filesapi.HandlerWithImports(f.ps, "tok", nil, f.op)
	require.NoError(t, err)
	f.srv = httptest.NewServer(http.StripPrefix("/api/files", fh))
	t.Cleanup(f.srv.Close)
	return f
}

// get is GET route?path=p: its status, envelope and body.
func (f *fed) get(t *testing.T, route, p string) (int, contract.Envelope[json.RawMessage], string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, f.srv.URL+"/api/files/"+f.ps[0].ID+route+"?path="+url.QueryEscape(p), nil)
	require.NoError(t, err)
	req.Header.Set(filesapi.TokenHeader, "tok")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	var raw json.RawMessage
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&raw))
	var env contract.Envelope[json.RawMessage]
	require.NoError(t, json.Unmarshal(raw, &env))
	return resp.StatusCode, env, string(raw)
}

func (f *fed) tree(t *testing.T, p string) filesapi.TreeOut {
	t.Helper()
	st, env, body := f.get(t, "/import", p)
	require.Equal(t, 200, st, body)
	var out filesapi.TreeOut
	require.NoError(t, json.Unmarshal(*env.Data, &out))
	return out
}

func code(env contract.Envelope[json.RawMessage]) string {
	if len(env.Problems) == 0 {
		return ""
	}
	return env.Problems[0].Code
}

func (f *fed) setProj(t *testing.T, yml string) {
	t.Helper()
	write(t, f.proj, "domainforge.yaml", yml)
}

// The import's tree is only what model.Load reads (model.LoadReads),
// walked under the tree's rules: no other file under contexts/ (notes, a
// .yml, a directory in objects/) is listed or read, while a dot .yaml and
// node_modules where Load would look stay listed, never read.
func TestImport_ScopeAndRules(t *testing.T) {
	f := newFed(t, projFile("", "../lib"))
	lib := filepath.Join(f.root, "lib")
	for rel, data := range map[string]string{
		"domainforge.yaml": libProject, "glossary.yaml": "terms: []\n", "contexts/a/context.yaml": "name: A\n",
		"contexts/a/objects/o.yaml": "name: O\nkind: entity\n",
		"contexts/.env":             sentinel, "notes.txt": sentinel, "gen/openapi.yaml": sentinel, ".git/config": sentinel,
		"contexts/node_modules/x.js": sentinel, "contexts/readme.md": sentinel, "contexts/a/notes.txt": sentinel,
		"contexts/a/objects/x.yml": sentinel, "contexts/a/objects/readme.md": sentinel, "contexts/a/flows/d/f.yaml": sentinel,
		"contexts/a/objects/.hidden.yaml": sentinel, "glossary/notes.txt": sentinel, "requirements/Bad.yaml": sentinel,
	} {
		write(t, lib, rel, data)
	}
	out := f.tree(t, "../lib")
	var files []string
	for _, fw := range out.Files {
		files = append(files, fw.Path)
		assert.NotContains(t, string(fw.Data), sentinel)
	}
	assert.ElementsMatch(t, []string{"domainforge.yaml", "glossary.yaml", "contexts/a/context.yaml", "contexts/a/objects/o.yaml"}, files)
	var skipped []string
	for _, s := range out.Skipped {
		skipped = append(skipped, s.Path)
	}
	assert.ElementsMatch(t, []string{"contexts/node_modules", "contexts/a/objects/.hidden.yaml"}, skipped)
	assert.ElementsMatch(t, []string{"contexts", "contexts/a", "contexts/a/objects", "contexts/a/flows", "glossary", "requirements"}, out.Dirs)
	assert.Empty(t, out.Links)
	assert.NotEmpty(t, out.Stamp)
	asked, wrong := f.op.calls()
	assert.Equal(t, []string{"../lib"}, asked)
	assert.Empty(t, wrong, "the opener is asked from the served project's directory")
}

// A path no imports: entry of the served project's domainforge.yaml
// names is refused with the native code before the opener is asked, and
// never echoed: a directory under import_roots that no entry names is
// never read, whatever it holds.
func TestImport_OnlyListedPaths(t *testing.T) {
	f := newFed(t, projFile("", "../lib"))
	write(t, filepath.Join(f.root, "lib"), "domainforge.yaml", libProject)
	other := filepath.Join(f.root, "other")
	write(t, other, "domainforge.yaml", libProject)
	write(t, other, "requirements/prod.txt", sentinel)
	write(t, f.root, "domainforge.yaml", libProject)
	for _, p := range []string{"../other", "..", "../lib/../other", "../LIB", "../lib/", "./../lib"} {
		for _, route := range []string{"/import", "/import/stamp"} {
			st, env, body := f.get(t, route, p)
			assert.Equal(t, 400, st, "%s %s: %s", route, p, body)
			assert.Equal(t, model.CodeImportNotAllowed, code(env), "%s %s", route, p)
			assert.NotContains(t, body, "other", "%s %s: the path is not echoed", route, p)
			assert.NotContains(t, body, sentinel)
			assert.NotContains(t, body, f.root)
		}
	}
	asked, _ := f.op.calls()
	assert.Empty(t, asked, "the opener is never asked for an unlisted path")

	// .. is read only when an entry names it exactly.
	f.setProj(t, projFile("", ".."))
	assert.Equal(t, "domainforge.yaml", f.tree(t, "..").Files[0].Path)
	st, env, _ := f.get(t, "/import", "../lib")
	assert.Equal(t, 400, st)
	assert.Equal(t, model.CodeImportNotAllowed, code(env))
}

// The entries are read from disk on each call: one edited away (to a
// path of the same length, so the file's size is unchanged) is refused
// on the next call, and one added is allowed.
func TestImport_EntryEditedAwayBetweenCalls(t *testing.T) {
	f := newFed(t, projFile("", "../lib"))
	write(t, filepath.Join(f.root, "lib"), "domainforge.yaml", libProject)
	write(t, filepath.Join(f.root, "lix"), "domainforge.yaml", libProject)
	f.tree(t, "../lib")
	st, _, _ := f.get(t, "/import/stamp", "../lib")
	require.Equal(t, 200, st)
	f.setProj(t, projFile("", "../lix"))
	for _, route := range []string{"/import", "/import/stamp"} {
		st, env, _ := f.get(t, route, "../lib")
		assert.Equal(t, 400, st, route)
		assert.Equal(t, model.CodeImportNotAllowed, code(env), route)
	}
	f.tree(t, "../lix")
	// A project file that does not load names no import.
	f.setProj(t, "project: [\n")
	st, env, _ := f.get(t, "/import", "../lix")
	assert.Equal(t, 400, st)
	assert.Equal(t, model.CodeImportNotAllowed, code(env))
}

// The import's directory must hold a regular domainforge.yaml: none is
// import.not_found and anything else there (a link, a directory)
// import.unreadable, in the words native loading uses.
func TestImport_TargetNeedsAProjectFile(t *testing.T) {
	f := newFed(t, projFile("", "../none", "../linked", "../dir"))
	require.NoError(t, os.MkdirAll(filepath.Join(f.root, "none", "contexts"), 0o755))
	write(t, filepath.Join(f.root, "real"), "domainforge.yaml", libProject)
	require.NoError(t, os.MkdirAll(filepath.Join(f.root, "linked"), 0o755))
	require.NoError(t, os.Symlink(filepath.Join(f.root, "real", "domainforge.yaml"), filepath.Join(f.root, "linked", "domainforge.yaml")))
	require.NoError(t, os.MkdirAll(filepath.Join(f.root, "dir", "domainforge.yaml"), 0o755))
	for _, c := range []struct{ path, code, msg string }{
		{"../none", model.CodeImportNotFound, "../none is not a DomainForge project (no domainforge.yaml with a project: section)"},
		{"../linked", model.CodeImportUnreadable, "../linked does not load: project.unreadable at domainforge.yaml"},
		{"../dir", model.CodeImportUnreadable, "../dir does not load: project.unreadable at domainforge.yaml"},
	} {
		for _, route := range []string{"/import", "/import/stamp"} {
			st, env, body := f.get(t, route, c.path)
			assert.NotEqual(t, 200, st, "%s %s: %s", route, c.path, body)
			assert.Equal(t, c.code, code(env), "%s %s", route, c.path)
			if len(env.Problems) > 0 {
				assert.Equal(t, c.msg, env.Problems[0].Message)
			}
		}
	}
}

// The user-only keys are refused in the served project's domainforge.yaml
// exactly as config.Load refuses them natively: by viper's own key
// lookup (case-insensitive), so the wire and native agree on every
// spelling.
func TestImport_UserOnlyKeysAsNative(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv(config.ConfigEnv, "")
	for _, c := range []struct {
		yaml string
		bad  bool
	}{
		{"import_roots: /\n", true},
		{"Import_Roots: /\n", true},
		{"IMPORT_ROOTS: /\n", true},
		{"Embed: {URL: http://x}\n", true},
		{"embed:\n  Api_Key_Env: X\n", true},
		{"DB: {Auto_Pull: false}\n", true},
		{"db: {URL: http://x}\n", true},
		{"importroots: /\n", false},
		{"embed: {model: m}\n", false},
		{"tool:\n  import_roots: /\n", false},
		{"", false},
	} {
		t.Run(c.yaml, func(t *testing.T) {
			f := newFed(t, projFile(c.yaml, "../lib"))
			write(t, filepath.Join(f.root, "lib"), "domainforge.yaml", libProject)
			st, env, body := f.get(t, "/import", "../lib")
			_, nerr := config.Load(viper.New(), config.Sources{ProjectDir: f.proj})
			native := ""
			if ps := contract.ProblemsOf(nerr); len(ps) > 0 {
				native = ps[0].Code
			}
			wire := code(env)
			if c.bad {
				assert.Equal(t, config.CodeInvalid, native, "natively: %v", nerr)
				assert.Equal(t, 400, st, body)
			} else {
				assert.NoError(t, nerr)
				assert.Equal(t, 200, st, body)
			}
			assert.Equal(t, native, wire, "the wire and native agree: %s / %v", body, nerr)
		})
	}
}

// The import's stamp is a metadata stamp (each file's size, times and
// inode, never its bytes, so a stamp check hashes nothing): the same
// bytes written again move it, and the tree's stamp is the stamp
// check's. A file the tree cannot read fails the stamp with the tree's
// code (the stamp opens it, reading nothing), so the page's stamp of a
// refused import matches its run's and focus does not reload it.
func TestImport_StampIsMetadata(t *testing.T) {
	f := newFed(t, projFile("", "../lib"))
	lib := filepath.Join(f.root, "lib")
	write(t, lib, "domainforge.yaml", libProject)
	write(t, lib, "glossary.yaml", "terms: []\n")
	stamp := func() string {
		t.Helper()
		st, env, body := f.get(t, "/import/stamp", "../lib")
		require.Equal(t, 200, st, body)
		var s filesapi.StampOut
		require.NoError(t, json.Unmarshal(*env.Data, &s))
		return s.Stamp
	}
	tree := f.tree(t, "../lib")
	first := stamp()
	assert.Equal(t, tree.Stamp, first, "the tree's stamp is the stamp check's")
	assert.Equal(t, first, stamp(), "nothing changed")
	fh, err := os.OpenFile(filepath.Join(lib, "glossary.yaml"), os.O_WRONLY|os.O_TRUNC, 0)
	require.NoError(t, err)
	_, err = fh.WriteString("terms: []\n")
	require.NoError(t, err)
	require.NoError(t, fh.Close())
	again := stamp()
	assert.NotEqual(t, first, again, "the same bytes written again move a metadata stamp")
	assert.Equal(t, f.tree(t, "../lib").Stamp, again)

	if os.Geteuid() == 0 {
		return // root reads a mode-000 file
	}
	require.NoError(t, os.Chmod(filepath.Join(lib, "glossary.yaml"), 0))
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(lib, "glossary.yaml"), 0o644) })
	_, senv, _ := f.get(t, "/import/stamp", "../lib")
	_, tenv, _ := f.get(t, "/import", "../lib")
	assert.Equal(t, model.CodeImportUnreadable, code(tenv))
	assert.Equal(t, code(tenv), code(senv), "a stamp refuses what its tree refuses")
}

// Any ?path= gets an envelope, never a server path, and the opener is
// asked only for a path an entry of the served project names, exactly as
// written: a request can never name a directory of its own.
func FuzzImportPath(f *testing.F) {
	dir := f.TempDir()
	writeF(f, dir, "domainforge.yaml", projFile("", "../lib", ".."))
	ps, err := filesapi.OpenProjects([]string{dir}, filesapi.Roots{})
	if err != nil {
		f.Fatal(err)
	}
	f.Cleanup(func() { _ = ps[0].Close() })
	op := &recOpener{dir: ps[0].Dir}
	fh, err := filesapi.HandlerWithImports(ps, "tok", nil, op)
	if err != nil {
		f.Fatal(err)
	}
	h := http.StripPrefix("/api/files", fh)
	for _, s := range []string{"../lib", "..", "/etc", "../../x", `..\x`, "a/../../b", "../con", "", "../a:b", strings.Repeat("../", 400), "../lib/", "../LIB"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, p string) {
		op.mu.Lock()
		op.asked = op.asked[:0]
		op.mu.Unlock()
		for _, route := range []string{"/import", "/import/stamp"} {
			req, err := http.NewRequest(http.MethodGet, "http://127.0.0.1/api/files/"+ps[0].ID+route+"?path="+url.QueryEscape(p), nil)
			if err != nil {
				return
			}
			req.Header.Set(filesapi.TokenHeader, "tok")
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			var env contract.Envelope[json.RawMessage]
			if json.Unmarshal(rec.Body.Bytes(), &env) != nil {
				t.Fatalf("%q: not an envelope: %s", p, rec.Body.String())
			}
			if strings.Contains(rec.Body.String(), dir) {
				t.Fatalf("%q leaked the server's path", p)
			}
		}
		asked, wrong := op.calls()
		if len(wrong) > 0 {
			t.Fatalf("the opener was asked from %q", wrong)
		}
		for _, a := range asked {
			if a != "../lib" && a != ".." {
				t.Fatalf("the opener was asked for %q, which no entry names", a)
			}
		}
	})
}
