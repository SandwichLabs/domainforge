//go:build !js

package bridge

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/cli"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/filesapi"
	"github.com/SandwichLabs/domainforge/internal/store"
	"github.com/SandwichLabs/domainforge/internal/store/storetest"
)

const secret = "SECRET-env-never-read-91c2"

// disk is a copy of the checkout example served by a real files API, with
// a .env, a dot directory and node_modules planted (never read), and the
// tree replies' statuses recorded.
type diskFixture struct {
	dir    string
	id     string
	api    string
	token  string
	mu     sync.Mutex
	status []int
	hold   chan chan struct{} // when set, each tree call waits on a channel sent here
	// before, when set, runs before each call reaches the handler, with
	// the call's name (tree, begin, write, rename, remove, end).
	before func(call string, r *http.Request)
	calls  []string // every call's name, in order
	srv    *httptest.Server
}

// callName is the files API call r makes: the last part of its path.
func callName(r *http.Request) string { return path.Base(r.URL.Path) }

func newDisk(t *testing.T) *diskFixture {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "checkout")
	require.NoError(t, os.CopyFS(dir, os.DirFS("../../examples/checkout")))
	return serveDiskDir(t, dir)
}

func serveDiskDir(t *testing.T, dir string) *diskFixture {
	t.Helper()
	return serveDiskDirWith(t, dir, filesapi.Roots{})
}

func serveDiskDirWith(t *testing.T, dir string, o filesapi.Roots) *diskFixture {
	t.Helper()
	ps, err := filesapi.OpenProjects([]string{dir}, o)
	require.NoError(t, err)
	token, err := filesapi.NewToken()
	require.NoError(t, err)
	d := &diskFixture{dir: dir, id: ps[0].ID, token: token}
	fh, err := filesapi.Handler(ps, token, nil)
	require.NoError(t, err)
	h := http.StripPrefix("/api/files", fh)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		d.mu.Lock()
		d.calls = append(d.calls, callName(r))
		before := d.before
		d.mu.Unlock()
		if before != nil {
			before(callName(r), r)
		}
		if d.hold != nil {
			release := make(chan struct{})
			d.hold <- release
			<-release
		}
		rec := &recorder{ResponseWriter: w}
		h.ServeHTTP(rec, r)
		d.mu.Lock()
		d.status = append(d.status, rec.code)
		d.mu.Unlock()
	}))
	t.Cleanup(func() {
		srv.Close()
		_ = ps[0].Close()
	})
	d.api = srv.URL + "/api/files"
	d.srv = srv
	return d
}

// setBefore sets (nil: clears) the hook every call runs first.
func (d *diskFixture) setBefore(f func(call string, r *http.Request)) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.before = f
}

// callsSince is the calls made after the first n.
func (d *diskFixture) callsSince(n int) []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.calls[n:]...)
}

func (d *diskFixture) nCalls() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.calls)
}

type recorder struct {
	http.ResponseWriter
	code int
}

func (r *recorder) WriteHeader(c int) { r.code = c; r.ResponseWriter.WriteHeader(c) }

func (d *diskFixture) statuses() []int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]int(nil), d.status...)
}

func (d *diskFixture) plant(t *testing.T) {
	t.Helper()
	for rel, data := range map[string]string{
		".env": "TOKEN=" + secret, ".github/workflows/ci.yml": secret, "node_modules/x/index.js": secret,
		"contexts/.secret.yaml": secret,
	} {
		p := filepath.Join(d.dir, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(data), 0o644))
	}
}

func (d *diskFixture) req(words ...string) Request {
	return Request{Args: words, Project: store.DiskPrefix + d.id, FilesAPI: d.api, Token: d.token}
}

func diskBridge() *Bridge {
	return &Bridge{Backend: func() store.Backend { return storetest.NewMemBackend() }}
}

// readScript is the read operations the parity test runs, each with the
// exit it has on the checkout example: their output must be byte-equal
// over OSFiles and over HTTPBackend.
var readScript = []struct {
	words []string
	exit  int
}{
	{[]string{"validate", "--json"}, 0}, {[]string{"validate"}, 0}, {[]string{"export", "--json"}, 0}, {[]string{"export"}, 0},
	{[]string{"project", "show", "--json"}, 0}, {[]string{"context", "list", "--json"}, 0},
	{[]string{"context", "show", "Ordering", "--json"}, 0}, {[]string{"object", "list", "--json"}, 0},
	{[]string{"object", "show", "Ordering.Order", "--json"}, 0}, {[]string{"machine", "list", "--json"}, 0},
	{[]string{"machine", "show", "Ordering.Order#lifecycle", "--json"}, 0}, {[]string{"flow", "list", "--json"}, 0},
	{[]string{"flow", "show", "Ordering.PlaceOrder", "--json"}, 0}, {[]string{"term", "list", "--json"}, 0},
	{[]string{"req", "list", "--json"}, 0}, {[]string{"rule", "list", "--json"}, 0}, {[]string{"rule", "test", "--report", "--json"}, 0},
	{[]string{"source", "list", "--json"}, 0}, {[]string{"import", "list", "--json"}, 0},
	{[]string{"gen", "targets", "--json"}, 0}, {[]string{"gen", "settings", "--json"}, 0},
	{[]string{"gen", "run", "--json"}, 0}, {[]string{"gen", "run"}, 0}, {[]string{"gen", "all", "--dry-run", "--json"}, 0},
	{[]string{"gen", "openapi", "--dry-run"}, 0},
	{[]string{"gen", "check", "--json"}, 2}, // tla.disabled: the example leaves tla off
}

// The same commands, with the same options but the files, read the same
// project from disk natively (OSFiles) and through the files API
// (HTTPBackend): byte-equal output, the exit each is known to have, and
// a tree call made for each. Refuse is cleared on both sides, so the dry
// runs A1 refuses are compared too.
func TestDisk_ReadParity(t *testing.T) {
	d := newDisk(t)
	d.plant(t)
	b := diskBridge()
	for _, step := range readScript {
		t.Run(strings.Join(step.words, " "), func(t *testing.T) {
			req := d.req(step.words...)
			run := func(native bool) (int, string, string) {
				st := &runState{ctx: context.Background()}
				opts := b.options(req, st)
				opts.Refuse = nil
				if native {
					opts.OpenFiles = func(dir string) (core.Files, error) {
						require.Equal(t, req.Project, dir)
						return store.Open(d.dir)
					}
				}
				var out, errb bytes.Buffer
				code := cli.Run(context.Background(), req.Args, &out, &errb, opts)
				return code, out.String(), errb.String()
			}
			nc, nout, nerr := run(true)
			calls := len(d.statuses())
			hc, hout, herr := run(false)
			assert.Equal(t, step.exit, nc, "native exit: %s%s", nout, nerr)
			assert.Equal(t, nc, hc, "exit")
			assert.Equal(t, nout, hout, "stdout")
			assert.Equal(t, nerr, herr, "stderr")
			assert.Greater(t, len(d.statuses()), calls, "the run read the tree through the files API")
			assert.NotContains(t, hout+herr, d.dir, "no server path")
			assert.NotContains(t, hout+herr, secret)
		})
	}
}

// Every op the bridge runs on a disk project: reads run; in a tab that
// does not hold the project's Web Lock (req.Writable false: slice B's
// page) writes, dry runs included, are project.read_only naming the
// project; in one that does they write; and the commands that make, copy
// or remove a project directory on /disk/ are project.unavailable either
// way.
func TestDisk_Refusals(t *testing.T) {
	d := newDisk(t)
	b := diskBridge()
	disk := store.DiskPrefix + d.id
	cases := []struct {
		name  string
		req   Request
		exit  int
		code  string
		wrote bool
	}{
		{"validate", d.req("validate", "--json"), 0, "", false},
		{"apply --dry-run", d.req("apply", "-f", "-", "--dry-run", "--json"), 5, "project.read_only", false},
		{"gen diff in a read-only tab (a dry run: refused up front)", d.req("gen", "run", "--json"), 5, "project.read_only", false},
		{"gen diff in a writable tab", d.wreq("", "gen", "run", "--json"), 0, "", false},
		{"context add in a writable tab", d.wreq("", "context", "add", "Shipping", "--json"), 0, "", true},
		{"init in a writable tab", d.wreq("", "init", "X", "--json"), 4, "project.unavailable", false},
		{"delete in a writable tab", d.wreq("", "project", "delete", ".", "--yes", "--json"), 4, "project.unavailable", false},
		{"gen all --dry-run", d.req("gen", "all", "--dry-run", "--json"), 5, "project.read_only", false},
		{"fmt", d.req("fmt", "--json"), 5, "project.read_only", false},
		{"context add", d.req("context", "add", "Billing", "--json"), 5, "project.read_only", false},
		{"init on a disk project", d.req("init", "X", "--json"), 4, "project.unavailable", false},
		{"init --dry-run on a disk project", d.req("init", "X", "--dry-run", "--json"), 4, "project.unavailable", false},
		{"delete the disk project", d.req("project", "delete", ".", "--yes", "--json"), 4, "project.unavailable", false},
		{"delete by absolute path", Request{Args: []string{"project", "delete", disk, "--yes", "--json"}, Project: "/projects/x", Writable: true}, 4, "project.unavailable", false},
		{"duplicate the disk project", d.req("project", "duplicate", ".", "/projects/y", "--json"), 4, "project.unavailable", false},
		{"duplicate into /disk/", Request{Args: []string{"project", "duplicate", ".", disk, "--json"}, Project: "/projects/x", Writable: true}, 4, "project.unavailable", false},
		{"init with --project on /disk/", Request{Args: []string{"init", "X", "--project", disk, "--json"}, Project: "/projects/x", Writable: true}, 4, "project.unavailable", false},
		{"init with --project= on /disk/", Request{Args: []string{"init", "X", "--project=" + disk, "--json"}, Project: "/projects/x", Writable: true}, 4, "project.unavailable", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			c.req.Stdin = "contexts:\n  - name: Billing\n"
			res := b.Run(c.req)
			assert.Equal(t, c.exit, res["exit"], res["stdout"], res["stderr"])
			if c.code != "" {
				assert.Equal(t, c.code, envelope(t, res).Problems[0].Code)
			}
			assert.Equal(t, c.wrote, res["wrote"])
			assert.NotContains(t, res["stdout"], "/disk/", "messages name the project, not its engine directory")
		})
	}
}

// export.zip of a disk project: never a skipped entry, never its bytes.
func TestDisk_ExportZipLeavesSkippedOut(t *testing.T) {
	d := newDisk(t)
	d.plant(t)
	b := diskBridge()
	res := b.ExportZip([]Value{val(map[string]any{"project": store.DiskPrefix + d.id, "filesApi": d.api, "token": d.token})})
	require.Equal(t, true, res["ok"], res)
	data, ok := res["data"].([]byte)
	require.True(t, ok)
	assert.False(t, bytes.Contains(data, []byte(secret)), "no skipped bytes in the zip")
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	require.NoError(t, err)
	for _, f := range zr.File {
		assert.False(t, strings.Contains(f.Name, ".env") || strings.Contains(f.Name, ".github") ||
			strings.Contains(f.Name, "node_modules") || strings.Contains(f.Name, ".secret"), f.Name)
		rc, err := f.Open()
		require.NoError(t, err)
		body, err := io.ReadAll(rc)
		_ = rc.Close()
		require.NoError(t, err)
		assert.False(t, bytes.Contains(body, []byte(secret)), "no skipped bytes in %s (decompressed)", f.Name)
	}
	assert.NotEmpty(t, zr.File)

	imp := b.ImportZip([]Value{val(data), val(map[string]any{"project": store.DiskPrefix + d.id})}, true)
	assert.Equal(t, false, imp["ok"])
	assert.Equal(t, "project.unavailable", imp["code"], "an import never writes a disk project")
}

// Hold the tree reply, cancel the command, then release: run.cancelled,
// never a hang or exit 70; the next command runs.
func TestDisk_CancelWhileTreeHeld(t *testing.T) {
	d := newDisk(t)
	d.hold = make(chan chan struct{})
	b := diskBridge()
	req := d.req("validate", "--json")
	req.ID = 7
	done := make(chan Reply, 1)
	go func() { done <- b.Run(req) }()
	release := <-d.hold // the tree call is in the server
	assert.True(t, b.Cancel(7))
	res := <-done
	close(release)
	assert.Equal(t, 4, res["exit"])
	assert.Equal(t, "run.cancelled", envelope(t, res).Problems[0].Code)

	go func() {
		for r := range d.hold {
			close(r)
		}
	}()
	t.Cleanup(func() { close(d.hold) })
	assert.Equal(t, 0, b.Run(d.req("validate", "--json"))["exit"])
}

// An external writer (the CLI, an editor) between two commands: the first
// reload is a 304 reusing the kept tree, the one after the write a 200
// that sees it.
func TestDisk_ExternalWriterBetweenLoads(t *testing.T) {
	d := newDisk(t)
	b := diskBridge()
	show := func() string {
		res := b.Run(d.req("context", "show", "Ordering", "--json"))
		require.Equal(t, 0, res["exit"], res["stdout"])
		out, _ := res["stdout"].(string)
		return out
	}
	first := show()
	assert.Equal(t, first, show())
	p := filepath.Join(d.dir, "contexts/ordering/context.yaml")
	data, err := os.ReadFile(p)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(p, []byte(strings.Replace(string(data), "Taking and tracking customer orders.", "Edited outside", 1)), 0o644))
	after := show()
	assert.Contains(t, after, "Edited outside")
	assert.Equal(t, []int{200, 304, 200}, d.statuses())
}

// Messages about a disk project name it, never /disk/<id> or a path.
func TestDisk_MessagesNameTheProject(t *testing.T) {
	d := newDisk(t)
	b := diskBridge()
	r := d.req("validate", "--json")
	r.Token = "stale"
	res := b.Run(r)
	assert.Equal(t, 2, res["exit"])
	assert.Equal(t, filesapi.CodeUnauthorized, envelope(t, res).Problems[0].Code)

	r = d.req("validate", "--json")
	r.Project = store.DiskPrefix + "0123456789abcdef"
	res = b.Run(r)
	assert.Equal(t, 3, res["exit"])
	assert.Equal(t, "project.not_found", envelope(t, res).Problems[0].Code)

	r = d.req("validate", "--json")
	r.FilesAPI = ""
	res = b.Run(r)
	assert.Equal(t, 4, res["exit"])
	assert.Equal(t, filesapi.CodeUnavailable, envelope(t, res).Problems[0].Code)

	require.NoError(t, os.Remove(filepath.Join(d.dir, "domainforge.yaml")))
	res = b.Run(d.req("validate", "--json"))
	assert.NotEqual(t, 0, res["exit"])
	stdout, _ := res["stdout"].(string)
	stderr, _ := res["stderr"].(string)
	for _, out := range []string{stdout, stderr} {
		assert.NotContains(t, out, "/disk/")
		assert.NotContains(t, out, d.dir)
	}
}

// A load the Browser refuses (two spellings on a disk that folds case) is
// project.unreadable naming the project, never project.not_found naming
// /disk/<id>.
func TestDisk_RefusedLoadNamesTheProject(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "checkout")
	require.NoError(t, os.CopyFS(dir, os.DirFS("../../examples/checkout")))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "Notes.txt"), []byte("a"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("b"), 0o644))
	d := serveDiskDirWith(t, dir, filesapi.Roots{Probe: func(*os.Root) bool { return true }})
	res := diskBridge().Run(d.req("validate", "--json"))
	assert.Equal(t, 4, res["exit"], res["stdout"], res["stderr"])
	stdout, _ := res["stdout"].(string)
	stderr, _ := res["stderr"].(string)
	out := stdout + stderr
	assert.Contains(t, out, `"project.unreadable"`)
	assert.Contains(t, out, "project Checkout")
	assert.NotContains(t, out, "/disk/")
}
