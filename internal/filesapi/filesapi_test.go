//go:build !js

package filesapi_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/bundle"
	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/filesapi"
)

// sentinel is a secret planted in entries that must never be read: no
// response body may ever carry it.
const sentinel = "SECRET-d0n0tread-7f3a"

// leaks reports whether a reply carries the sentinel: in its body, or in
// a file's bytes, which are base64 on the wire (so the body alone never
// shows them).
func leaks(body string) bool {
	if strings.Contains(body, sentinel) {
		return true
	}
	var env struct {
		Data *filesapi.TreeOut `json:"data"`
	}
	if json.Unmarshal([]byte(body), &env) != nil || env.Data == nil {
		return false
	}
	for _, f := range env.Data.Files {
		if bytes.Contains(f.Data, []byte(sentinel)) {
			return true
		}
	}
	return false
}

type served struct {
	srv      *httptest.Server
	token    string
	projects []*filesapi.Project
}

// serve serves dirs through the files API on an httptest server.
func serve(t *testing.T, o filesapi.Roots, dirs ...string) *served {
	t.Helper()
	ps, err := filesapi.OpenProjects(dirs, o)
	require.NoError(t, err)
	token, err := filesapi.NewToken()
	require.NoError(t, err)
	fh, err := filesapi.Handler(ps, token, nil)
	require.NoError(t, err)
	srv := httptest.NewServer(http.StripPrefix("/api/files", fh))
	t.Cleanup(func() {
		srv.Close()
		for _, p := range ps {
			_ = p.Close()
		}
	})
	return &served{srv: srv, token: token, projects: ps}
}

type reply struct {
	status int
	header http.Header
	body   string
	env    contract.Envelope[json.RawMessage]
}

func (s *served) get(t *testing.T, p string, headers map[string]string) reply {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, s.srv.URL+"/api/files"+p, nil)
	require.NoError(t, err)
	req.Header.Set(filesapi.TokenHeader, s.token)
	for k, v := range headers {
		if v == "" {
			req.Header.Del(k)
			continue
		}
		req.Header.Set(k, v)
	}
	return do(t, req)
}

func do(t *testing.T, req *http.Request) reply {
	t.Helper()
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	var b strings.Builder
	_, err = io.Copy(&b, resp.Body)
	require.NoError(t, err)
	r := reply{status: resp.StatusCode, header: resp.Header, body: b.String()}
	if r.status != http.StatusNotModified {
		require.NoError(t, json.Unmarshal([]byte(r.body), &r.env), "every answer is an envelope: %s", r.body)
	}
	return r
}

func (r reply) code() string {
	if len(r.env.Problems) == 0 {
		return ""
	}
	return r.env.Problems[0].Code
}

func (r reply) tree(t *testing.T) filesapi.TreeOut {
	t.Helper()
	require.True(t, r.env.OK, r.body)
	var out filesapi.TreeOut
	require.NoError(t, json.Unmarshal(*r.env.Data, &out))
	return out
}

func write(t *testing.T, root, rel, data string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(t, os.WriteFile(p, []byte(data), 0o644))
}

// project makes a small project directory.
func project(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	write(t, dir, "domainforge.yaml", "project:\n  name: Shop\n  namespace: com.example.shop\n")
	write(t, dir, "contexts/ordering/context.yaml", "name: Ordering\n")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "contexts/empty"), 0o755))
	return dir
}

func paths[T any](xs []T, p func(T) string) []string {
	out := []string{}
	for _, x := range xs {
		out = append(out, p(x))
	}
	return out
}

func filePaths(t filesapi.TreeOut) []string {
	return paths(t.Files, func(f filesapi.FileWire) string { return f.Path })
}

func skippedPaths(t filesapi.TreeOut) map[string]string {
	out := map[string]string{}
	for _, s := range t.Skipped {
		out[s.Path] = s.Kind + ":" + s.Why
	}
	return out
}

func TestList(t *testing.T) {
	dir := project(t)
	bare := t.TempDir()
	write(t, bare, "notes.txt", "x")
	s := serve(t, filesapi.Roots{}, dir, bare)
	r := s.get(t, "/", nil)
	require.Equal(t, http.StatusOK, r.status, r.body)
	var out filesapi.ListOut
	require.NoError(t, json.Unmarshal(*r.env.Data, &out))
	require.Len(t, out.Projects, 2)
	assert.Equal(t, filesapi.ProjectWire{ID: s.projects[0].ID, Name: "Shop", Status: "ok", Files: 2,
		Bytes: int64(len("project:\n  name: Shop\n  namespace: com.example.shop\n") + len("name: Ordering\n"))}, out.Projects[0])
	assert.Equal(t, "incomplete", out.Projects[1].Status)
	assert.Equal(t, filepath.Base(bare), out.Projects[1].Name, "without domainforge.yaml: the base name")
	assert.NotContains(t, r.body, dir, "no response names a server path")
	assert.NotContains(t, r.body, bare)

	require.NoError(t, os.RemoveAll(bare))
	r = s.get(t, "/", nil)
	require.NoError(t, json.Unmarshal(*r.env.Data, &out))
	assert.Equal(t, "missing", out.Projects[1].Status)
	r = s.get(t, "/"+s.projects[1].ID+"/tree", nil)
	assert.Equal(t, http.StatusNotFound, r.status)
	assert.Equal(t, filesapi.CodeNotFound, r.code())
}

// Dot entries are listed, never read (gen/.manifest is); .git and temps
// are left out entirely; node_modules and irregular files are skipped.
func TestTree_DotAndSkipped(t *testing.T) {
	dir := project(t)
	write(t, dir, ".env", "TOKEN="+sentinel)
	write(t, dir, ".github/workflows/ci.yml", sentinel)
	write(t, dir, ".git/config", sentinel)
	write(t, dir, "contexts/.git", "gitdir: "+sentinel) // a worktree's .git is a file
	write(t, dir, "node_modules/pkg/index.js", sentinel)
	write(t, dir, "gen/.manifest", "files: []\n")
	write(t, dir, "contexts/ordering/.context.yaml.0123456789abcdef.tmp", sentinel)
	write(t, dir, ".gitignore", "*\n"+sentinel)
	s := serve(t, filesapi.Roots{}, dir)
	r := s.get(t, "/"+s.projects[0].ID+"/tree", nil)
	tr := r.tree(t)
	assert.False(t, leaks(r.body), "nothing skipped is ever read")
	assert.NotContains(t, r.body, dir)
	assert.ElementsMatch(t, []string{"domainforge.yaml", "contexts/ordering/context.yaml", "gen/.manifest"}, filePaths(tr))
	assert.Equal(t, map[string]string{
		".env": "file:dot file", ".github": "dir:dot directory", ".gitignore": "file:dot file",
		"node_modules": "dir:node_modules",
	}, skippedPaths(tr))
	for _, sk := range tr.Skipped {
		if sk.Path == ".env" {
			assert.Equal(t, int64(len("TOKEN="+sentinel)), sk.Size, "a dot file's size is listed")
		}
	}
	assert.ElementsMatch(t, []string{"contexts", "contexts/ordering", "contexts/empty", "gen"}, tr.Dirs)
	assert.Equal(t, "Shop", tr.Name)
	assert.Len(t, tr.Stamp, 64)
}

func TestTree_Links(t *testing.T) {
	outside := t.TempDir()
	write(t, outside, "secret.yaml", sentinel)
	cases := []struct {
		name   string
		plant  func(dir string)
		link   string
		target string
	}{
		{"a link at a file", func(dir string) {
			require.NoError(t, os.Symlink("domainforge.yaml", filepath.Join(dir, "contexts/ordering/objects.yaml")))
		}, "contexts/ordering/objects.yaml", "domainforge.yaml"},
		{"a directory link (a parent of files)", func(dir string) {
			require.NoError(t, os.Symlink("ordering", filepath.Join(dir, "contexts/billing")))
		}, "contexts/billing", "ordering"},
		{"a link to outside the root", func(dir string) {
			require.NoError(t, os.Symlink(filepath.Join(outside, "secret.yaml"), filepath.Join(dir, "glossary.yaml")))
		}, "glossary.yaml", filepath.Join(outside, "secret.yaml")},
		{"a link to a directory outside", func(dir string) {
			require.NoError(t, os.Symlink(outside, filepath.Join(dir, "contexts/payments")))
		}, "contexts/payments", outside},
		{"a dangling link", func(dir string) {
			require.NoError(t, os.Symlink("nowhere", filepath.Join(dir, "requirements.yaml")))
		}, "requirements.yaml", "nowhere"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := project(t)
			c.plant(dir)
			s := serve(t, filesapi.Roots{}, dir)
			r := s.get(t, "/"+s.projects[0].ID+"/tree", nil)
			tr := r.tree(t)
			assert.Equal(t, []filesapi.LinkWire{{Path: c.link, Target: c.target}}, tr.Links)
			assert.ElementsMatch(t, []string{"domainforge.yaml", "contexts/ordering/context.yaml"}, filePaths(tr),
				"nothing through a link is read")
			assert.False(t, leaks(r.body), "nothing through a link is read")
			assert.NotContains(t, tr.Dirs, c.link, "a link is never descended")
		})
	}
	t.Run("the project directory given through a link", func(t *testing.T) {
		dir := project(t)
		via := filepath.Join(t.TempDir(), "via")
		require.NoError(t, os.Symlink(dir, via))
		s := serve(t, filesapi.Roots{}, via)
		assert.Equal(t, s.projects[0].Dir, realpath(t, dir), "resolved once, at startup")
	})
}

func realpath(t *testing.T, p string) string {
	t.Helper()
	r, err := filepath.EvalSymlinks(p)
	require.NoError(t, err)
	return r
}

// Bombs fail fast: an oversized (sparse) file is skipped by its size,
// never read; a FIFO is never opened; 10 001 entries and 33 directories
// deep are project.too_large.
func TestTree_Bombs(t *testing.T) {
	t.Run("a sparse oversized file", func(t *testing.T) {
		dir := project(t)
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "gen"), 0o755))
		f, err := os.Create(filepath.Join(dir, "gen/big.json"))
		require.NoError(t, err)
		require.NoError(t, f.Truncate(1<<40)) // a terabyte, none of it on disk
		require.NoError(t, f.Close())
		s := serve(t, filesapi.Roots{}, dir)
		tr := s.get(t, "/"+s.projects[0].ID+"/tree", nil).tree(t)
		require.Len(t, tr.Skipped, 1)
		assert.Equal(t, filesapi.SkippedWire{Path: "gen/big.json", Kind: "file", Size: 1 << 40, Why: "over 16 MiB"}, tr.Skipped[0])
	})
	t.Run("a FIFO", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("no FIFOs")
		}
		dir := project(t)
		require.NoError(t, mkfifo(filepath.Join(dir, "contexts/ordering/objects.yaml")))
		require.NoError(t, mkfifo(filepath.Join(dir, ".pipe")))
		s := serve(t, filesapi.Roots{}, dir)
		tr := s.get(t, "/"+s.projects[0].ID+"/tree", nil).tree(t)
		assert.Equal(t, map[string]string{"contexts/ordering/objects.yaml": "other:not a regular file", ".pipe": "other:not a regular file"},
			skippedPaths(tr))
	})
	t.Run("10 001 entries", func(t *testing.T) {
		dir := project(t)
		many := filepath.Join(dir, "gen", "many")
		require.NoError(t, os.MkdirAll(many, 0o755))
		for i := range filesapi.MaxEntries {
			require.NoError(t, os.WriteFile(filepath.Join(many, "f"+itoa(i)), nil, 0o644))
		}
		s := serve(t, filesapi.Roots{}, dir)
		r := s.get(t, "/"+s.projects[0].ID+"/tree", nil)
		assert.Equal(t, http.StatusBadRequest, r.status)
		assert.Equal(t, "project.too_large", r.code())
		assert.Contains(t, r.env.Problems[0].Message, "project Shop is too large")
		assert.NotContains(t, r.body, dir)
	})
	for _, c := range []struct {
		depth int
		ok    bool
	}{{filesapi.MaxDepth, true}, {filesapi.MaxDepth + 1, false}} {
		t.Run("depth "+itoa(c.depth), func(t *testing.T) {
			dir := project(t)
			p := dir
			for range c.depth {
				p = filepath.Join(p, "d")
			}
			require.NoError(t, os.MkdirAll(p, 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(p, "x.yaml"), []byte("x"), 0o644))
			s := serve(t, filesapi.Roots{}, dir)
			r := s.get(t, "/"+s.projects[0].ID+"/tree", nil)
			if c.ok {
				assert.True(t, r.env.OK, r.body)
				return
			}
			assert.Equal(t, "project.too_large", r.code())
		})
	}
	t.Run("over 64 MiB in all", func(t *testing.T) {
		dir := project(t)
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "gen"), 0o755))
		for i := range 5 {
			f, err := os.Create(filepath.Join(dir, "gen", "part"+itoa(i)))
			require.NoError(t, err)
			require.NoError(t, f.Truncate(filesapi.MaxFile-1)) // sparse: counted by size, the cap hit before reading
			require.NoError(t, f.Close())
		}
		s := serve(t, filesapi.Roots{}, dir)
		r := s.get(t, "/"+s.projects[0].ID+"/tree", nil)
		assert.Equal(t, "project.too_large", r.code())
	})
}

func itoa(i int) string { return strconv.Itoa(i) }

// An external writer between two trees: the stamp changes (200), an
// unchanged tree is 304, and a write back of the same bytes is no change.
func TestTree_Conditional(t *testing.T) {
	dir := project(t)
	s := serve(t, filesapi.Roots{}, dir)
	at := "/" + s.projects[0].ID + "/tree"
	first := s.get(t, at, nil)
	tr := first.tree(t)
	etag := first.header.Get("ETag")
	assert.Equal(t, `"`+tr.Stamp+`"`, etag)

	again := s.get(t, at, map[string]string{"If-None-Match": etag})
	assert.Equal(t, http.StatusNotModified, again.status)
	assert.Empty(t, again.body)

	write(t, dir, "contexts/ordering/context.yaml", "name: Ordering\ndescription: changed\n")
	changed := s.get(t, at, map[string]string{"If-None-Match": etag})
	assert.Equal(t, http.StatusOK, changed.status)
	assert.NotEqual(t, tr.Stamp, changed.tree(t).Stamp)

	write(t, dir, "contexts/ordering/context.yaml", "name: Ordering\n")
	back := s.get(t, at, map[string]string{"If-None-Match": etag})
	assert.Equal(t, http.StatusNotModified, back.status, "the same bytes again: the stamp counts contents, not times")

	st := s.get(t, "/"+s.projects[0].ID+"/stamp", nil)
	var so filesapi.StampOut
	require.NoError(t, json.Unmarshal(*st.env.Data, &so))
	assert.Equal(t, tr.Stamp, so.Stamp)

	// A dot file counts by size and time, never its bytes.
	write(t, dir, ".env", "A=1")
	assert.Equal(t, http.StatusOK, s.get(t, at, map[string]string{"If-None-Match": etag}).status)
}

// The guards, in order: the Host, same origin, the token; then the call.
func TestGuards(t *testing.T) {
	dir := project(t)
	s := serve(t, filesapi.Roots{}, dir)
	id := s.projects[0].ID
	cases := []struct {
		name    string
		method  string
		path    string
		headers map[string]string
		host    string
		status  int
		code    string
	}{
		{"the token", "GET", "/" + id + "/tree", nil, "", 200, ""},
		{"no token", "GET", "/" + id + "/tree", map[string]string{filesapi.TokenHeader: ""}, "", 401, filesapi.CodeUnauthorized},
		{"a wrong token", "GET", "/" + id + "/tree", map[string]string{filesapi.TokenHeader: flipFirst(s.token)}, "", 401, filesapi.CodeUnauthorized},
		{"a prefix of the token", "GET", "/", map[string]string{filesapi.TokenHeader: s.token[:10]}, "", 401, filesapi.CodeUnauthorized},
		{"cross-site, with the token", "GET", "/", map[string]string{"Sec-Fetch-Site": "cross-site"}, "", 403, "api.forbidden"},
		{"another origin", "GET", "/", map[string]string{"Origin": "http://evil.example"}, "", 403, "api.forbidden"},
		{"cross-site and no token: forbidden first", "GET", "/", map[string]string{"Sec-Fetch-Site": "cross-site", filesapi.TokenHeader: ""}, "", 403, "api.forbidden"},
		{"a rebound host name", "GET", "/", nil, "evil.example:80", 403, "api.forbidden"},
		{"localhost", "GET", "/", nil, "localhost:1", 200, ""},
		{"an unknown id", "GET", "/0123456789abcdef/tree", nil, "", 404, filesapi.CodeNotFound},
		{"a bad id", "GET", "/..%2f..%2fetc/tree", nil, "", 404, filesapi.CodeNotFound},
		{"a write without a lease", "POST", "/" + id + "/write", nil, "", 409, filesapi.CodeLeaseLost},
		{"a write as a GET", "GET", "/" + id + "/write", nil, "", 400, "api.bad_request"},
		{"begin without a stamp", "POST", "/" + id + "/begin", nil, "", 400, "api.bad_request"},
		{"end of no lease", "POST", "/" + id + "/end", nil, "", 200, ""},
		{"a method the route has not", "DELETE", "/" + id + "/tree", nil, "", 400, "api.bad_request"},
		{"no such call", "GET", "/" + id + "/files", nil, "", 400, "api.bad_request"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			req, err := http.NewRequest(c.method, s.srv.URL+"/api/files"+c.path, strings.NewReader("{}"))
			require.NoError(t, err)
			req.Header.Set(filesapi.TokenHeader, s.token)
			req.Header.Set("Content-Type", "application/json")
			for k, v := range c.headers {
				if v == "" {
					req.Header.Del(k)
				} else {
					req.Header.Set(k, v)
				}
			}
			if c.host != "" {
				req.Host = c.host
			}
			r := do(t, req)
			assert.Equal(t, c.status, r.status, r.body)
			assert.Equal(t, c.code, r.code(), r.body)
			assert.NotEmpty(t, r.header.Get(filesapi.ExitHeader))
			if c.code == "files.not_found" {
				assert.NotContains(t, r.body, dir)
			}
		})
	}
}

// flipFirst is token with its first character another one, so it is
// never the token.
func flipFirst(token string) string {
	c := byte('a')
	if token[0] == c {
		c = 'b'
	}
	return string(c) + token[1:]
}

// The token is checked before a slot is taken: with every slot held, a
// request without it is still 401, never api.busy; one with it is busy.
func TestGuards_TokenBeforeSlot(t *testing.T) {
	dir := project(t)
	s := serve(t, filesapi.Roots{}, dir)
	release := filesapi.HoldProject(s.projects[0])
	var once sync.Once
	var wg sync.WaitGroup
	done := make(chan struct{})
	defer func() { close(done); once.Do(release); wg.Wait() }()
	for range filesapi.MaxConcurrent {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// A held call bounced while the poller below had a slot of its
			// own tries again, so every slot ends up held.
			for {
				req, _ := http.NewRequest(http.MethodGet, s.srv.URL+"/api/files/"+s.projects[0].ID+"/stamp", nil)
				req.Header.Set(filesapi.TokenHeader, s.token)
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					return
				}
				_ = resp.Body.Close()
				if resp.StatusCode != http.StatusServiceUnavailable {
					return
				}
				select {
				case <-done:
					return
				default:
				}
			}
		}()
	}
	busy := false
	// Until every slot is taken: the deadline only bounds the wait.
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); {
		if r := s.get(t, "/0000000000000000/tree", nil); r.code() == "api.busy" {
			busy = true
			break
		}
		time.Sleep(time.Millisecond)
	}
	require.True(t, busy, "the held calls take every slot")
	r := s.get(t, "/", map[string]string{filesapi.TokenHeader: ""})
	assert.Equal(t, http.StatusUnauthorized, r.status)
	assert.Equal(t, filesapi.CodeUnauthorized, r.code())
}

func TestOpenProjects(t *testing.T) {
	a, b := project(t), project(t)
	inner := filepath.Join(a, "contexts")
	file := filepath.Join(a, "domainforge.yaml")
	link := filepath.Join(t.TempDir(), "a-again")
	require.NoError(t, os.Symlink(a, link))
	home := t.TempDir()
	cases := []struct {
		name string
		dirs []string
		why  string
	}{
		{"two projects", []string{a, b}, ""},
		{"the same directory twice", []string{a, a}, "named twice"},
		{"the same directory through a link", []string{a, link}, "named twice"},
		{"one inside another", []string{a, inner}, "overlaps"},
		{"one around another", []string{inner, a}, "overlaps"},
		{"a file", []string{file}, "is not a directory"},
		{"nothing there", []string{filepath.Join(a, "nope")}, "does not exist"},
		{"/", []string{"/"}, "root of the filesystem"},
		{"home", []string{home}, "home directory"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ps, err := filesapi.OpenProjects(c.dirs, filesapi.Roots{Home: home})
			if c.why == "" {
				require.NoError(t, err)
				for _, p := range ps {
					assert.True(t, filesapi.ValidID(p.ID), p.ID)
					_ = p.Close()
				}
				assert.NotEqual(t, ps[0].ID, ps[1].ID)
				again, err := filesapi.OpenProjects(c.dirs[:1], filesapi.Roots{Home: home})
				require.NoError(t, err)
				assert.Equal(t, ps[0].ID, again[0].ID, "stable across launches")
				_ = again[0].Close()
				return
			}
			require.Error(t, err)
			assert.Equal(t, filesapi.CodeBadProject, contract.ProblemsOf(err)[0].Code)
			assert.Contains(t, contract.ProblemsOf(err)[0].Message, c.why)
			assert.Equal(t, contract.ExitUsage, contract.ExitCode(err))
		})
	}
}

// The case probe: this disk does not fold (Linux's tmpfs and ext4); a
// faked probe is what the tree reports.
func TestProbeFold(t *testing.T) {
	dir := project(t)
	if runtime.GOOS == "linux" {
		root, err := os.OpenRoot(dir)
		require.NoError(t, err)
		defer func() { _ = root.Close() }()
		assert.False(t, filesapi.ProbeFold(root))
		entries, err := os.ReadDir(dir)
		require.NoError(t, err)
		for _, e := range entries {
			assert.False(t, strings.Contains(e.Name(), "probe"), "the probe file is removed")
		}
	}
	s := serve(t, filesapi.Roots{Probe: func(*os.Root) bool { return true }}, dir)
	assert.True(t, s.get(t, "/"+s.projects[0].ID+"/tree", nil).tree(t).CaseInsensitive)
}

// The files API's copies of bundle's rules agree with bundle's.
func TestAgreesWithBundle(t *testing.T) {
	assert.Equal(t, bundle.MaxEntry, filesapi.MaxFile)
	for _, n := range []string{".a.yaml.0123456789abcdef.tmp", "x/.a.0123456789abcdef.tmp", ".a.0123456789ABCDEF.tmp",
		"a.0123456789abcdef.tmp", ".a.yaml.tmp", ".domainforge-case-probe.0011223344556677.tmp", "a.yaml"} {
		assert.Equal(t, bundle.IsTemp(n), filesapi.IsTemp(n), n)
	}
}

// GET /{id}/sizes is the tree's file list with sizes from a walk that
// reads nothing: no data, no sentinel, the skipped entries left out (they
// are not files a tree reads), sorted; the guards and caps of a tree.
func TestSizes(t *testing.T) {
	dir := project(t)
	write(t, dir, ".env", "TOKEN="+sentinel)
	write(t, dir, "node_modules/pkg/index.js", sentinel)
	write(t, dir, "gen/.manifest", "files: []\n")
	s := serve(t, filesapi.Roots{}, dir)
	id := s.projects[0].ID
	r := s.get(t, "/"+id+"/sizes", nil)
	require.True(t, r.env.OK, r.body)
	assert.NotContains(t, r.body, sentinel)
	assert.NotContains(t, r.body, `"sha256"`, "no file's hash or bytes")
	assert.Equal(t, 1, strings.Count(r.body, `"data"`), "the envelope's data only, no file's bytes")
	assert.NotContains(t, r.body, dir)
	var out filesapi.SizesOut
	require.NoError(t, json.Unmarshal(*r.env.Data, &out))
	assert.Equal(t, []filesapi.SizeWire{
		{Path: "contexts/ordering/context.yaml", Size: int64(len("name: Ordering\n"))},
		{Path: "domainforge.yaml", Size: int64(len("project:\n  name: Shop\n  namespace: com.example.shop\n"))},
		{Path: "gen/.manifest", Size: int64(len("files: []\n"))},
	}, out.Files)

	assert.Equal(t, filesapi.CodeNotFound, s.get(t, "/0123456789abcdef/sizes", nil).code())
	assert.Equal(t, http.StatusUnauthorized, s.get(t, "/"+id+"/sizes", map[string]string{filesapi.TokenHeader: ""}).status)

	many := filepath.Join(dir, "gen", "many")
	require.NoError(t, os.MkdirAll(many, 0o755))
	for i := range filesapi.MaxEntries {
		require.NoError(t, os.WriteFile(filepath.Join(many, "f"+itoa(i)), nil, 0o644))
	}
	r = s.get(t, "/"+id+"/sizes", nil)
	assert.Equal(t, "project.too_large", r.code())
}
