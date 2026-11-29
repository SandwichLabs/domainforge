//go:build !js

package bridge

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/cli"
	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/filesapi"
	"github.com/SandwichLabs/domainforge/internal/store"
	"github.com/SandwichLabs/domainforge/internal/store/storetest"
)

// Imports over the files API (slice C): a served disk project importing a
// project beside it under one import root, read natively (store.Imports)
// and through the page's path (the bridge's store.HTTPImports against
// serve's GET /{id}/import).

type fedDisk struct {
	root  string // the import root (canonical)
	condo string // the served project
	rlto  string // the imported one, not served
	*diskFixture
	roots []string // what the server's opener allows
}

// nativeIn runs words natively in dir, the CLI's way.
func nativeIn(t *testing.T, roots []string, dir string, words ...string) (int, string, string) {
	t.Helper()
	opts := cli.Options{
		OpenFiles: func(d string) (core.Files, error) { return store.Open(d) },
		Imports:   func([]string) core.ImportOpener { return store.NewImports(roots) },
		WorkDir:   dir,
	}
	var out, errb bytes.Buffer
	code := cli.Run(context.Background(), words, &out, &errb, opts)
	return code, out.String(), errb.String()
}

func mustNative(t *testing.T, roots []string, dir string, words ...string) {
	t.Helper()
	code, out, errs := nativeIn(t, roots, dir, words...)
	require.Equal(t, 0, code, "%v: %s%s", words, out, errs)
}

// newFedDisk makes rlto (Leasing.Money, RentalAgreement, a term, a
// requirement) and condo importing it by ../rlto, pinned, with a field of
// each kind and a requirement link into it; condo is served with the
// import root allowed.
func newFedDisk(t *testing.T) *fedDisk {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	f := &fedDisk{root: root, condo: filepath.Join(root, "condo"), rlto: filepath.Join(root, "rlto"), roots: []string{root}}
	for _, d := range []string{f.condo, f.rlto} {
		require.NoError(t, os.MkdirAll(d, 0o755))
	}
	for _, w := range [][]string{
		{"init", "RLTO", "--namespace", "gov.chicago.rlto"},
		{"context", "add", "Leasing"},
		{"object", "add", "Leasing.Money", "--kind", "value_object"},
		{"object", "field", "add", "Leasing.Money", "amount", "integer", "--required"},
		{"object", "field", "add", "Leasing.Money", "currency", "string", "--required"},
		{"object", "add", "Leasing.RentalAgreement", "--kind", "aggregate"},
		{"object", "field", "add", "Leasing.RentalAgreement", "id", "uuid", "--identity"},
		{"term", "add", "Tenant", "--definition", "One who rents."},
		{"req", "add", "--title", "Rent is paid"},
	} {
		mustNative(t, f.roots, f.rlto, w...)
	}
	for _, w := range [][]string{
		{"init", "Condo", "--namespace", "gov.chicago.condo"},
		{"context", "add", "Units"},
		{"object", "add", "Units.Unit", "--kind", "aggregate"},
		{"object", "field", "add", "Units.Unit", "id", "uuid", "--identity"},
		{"import", "add", "RLTO", "--path", "../rlto", "--namespace", "gov.chicago.rlto"},
		{"object", "field", "add", "Units.Unit", "rent", "RLTO:Leasing.Money", "--required"},
		{"object", "field", "add", "Units.Unit", "lease", "ref RLTO:Leasing.RentalAgreement"},
		{"req", "link", "RLTO:REQ-001", "Units.Unit"},
		{"term", "add", "Unit owner", "--definition", "Owns a unit; a Tenant rents from one."},
		{"import", "pin", "RLTO"},
	} {
		mustNative(t, f.roots, f.condo, w...)
	}
	f.diskFixture = serveFed(t, f.condo, store.NewImports(f.roots))
	return f
}

// serveFed serves dir with im as the server's import opener.
func serveFed(t *testing.T, dir string, im filesapi.ImportOpener) *diskFixture {
	t.Helper()
	ps, err := filesapi.OpenProjects([]string{dir}, filesapi.Roots{})
	require.NoError(t, err)
	token, err := filesapi.NewToken()
	require.NoError(t, err)
	d := &diskFixture{dir: dir, id: ps[0].ID, token: token}
	fh, err := filesapi.HandlerWithImports(ps, token, nil, im)
	require.NoError(t, err)
	h := http.StripPrefix("/api/files", fh)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		d.mu.Lock()
		d.calls = append(d.calls, r.URL.Path)
		d.mu.Unlock()
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(func() {
		srv.Close()
		_ = ps[0].Close()
	})
	d.api, d.srv = srv.URL+"/api/files", srv
	return d
}

// dirImports is store.Imports with the page's project directory
// (/disk/<id>) read as the served one: the native side of the parity.
type dirImports struct {
	im       *store.Imports
	from, to string
}

func (d dirImports) Open(projectDir, path string) (*core.ImportDir, error) {
	if projectDir == d.from {
		projectDir = d.to
	}
	return d.im.Open(projectDir, path)
}

// both runs req natively (OSFiles and store.Imports) and through the
// files API (HTTPBackend and HTTPImports), with Refuse cleared, and
// returns each's exit, stdout and stderr.
func (f *fedDisk) both(t *testing.T, b *Bridge, req Request) (native, page [3]string) {
	t.Helper()
	run := func(nat bool) [3]string {
		st := &runState{ctx: context.Background()}
		opts := b.options(req, st)
		opts.Refuse = nil
		if nat {
			opts.OpenFiles = func(dir string) (core.Files, error) {
				require.Equal(t, req.Project, dir)
				return store.Open(f.dir)
			}
			opts.Imports = func([]string) core.ImportOpener {
				return dirImports{store.NewImports(f.roots), req.Project, f.dir}
			}
		}
		var out, errb bytes.Buffer
		code := cli.Run(context.Background(), req.Args, &out, &errb, opts)
		return [3]string{strconv.Itoa(code), out.String(), errb.String()}
	}
	return run(true), run(false)
}

// importScript is what the parity runs, each with its exit on the fixture.
var importScript = []struct {
	words []string
	exit  int
}{
	{[]string{"import", "list", "--json"}, 0},
	{[]string{"import", "list"}, 0},
	{[]string{"validate", "--json"}, 0},
	{[]string{"validate", "--report", "--json"}, 0},
	{[]string{"object", "show", "Units.Unit", "--json"}, 0},
	{[]string{"object", "show", "RLTO:Leasing.Money", "--json"}, 0},
	{[]string{"term", "show", "RLTO:Tenant", "--json"}, 0},
	{[]string{"req", "show", "RLTO:REQ-001", "--json"}, 0},
	{[]string{"context", "show", "RLTO:Leasing", "--json"}, 0},
	{[]string{"export", "--import", "RLTO", "--json"}, 0},
	{[]string{"export", "--json"}, 0},
	{[]string{"gen", "all", "--dry-run", "--json"}, 0},
	{[]string{"gen", "openapi", "--dry-run"}, 0},
	{[]string{"gen", "run", "--json"}, 0},
}

func (f *fedDisk) parity(t *testing.T, b *Bridge, script []struct {
	words []string
	exit  int
}) {
	t.Helper()
	for _, step := range script {
		t.Run(strings.Join(step.words, " "), func(t *testing.T) {
			n, p := f.both(t, b, f.req(step.words...))
			assert.Equal(t, strconv.Itoa(step.exit), n[0], "native exit: %s%s", n[1], n[2])
			assert.Equal(t, n, p, "native and the page agree byte for byte")
			assert.NotContains(t, p[1]+p[2], f.root, "no server path")
			assert.NotContains(t, p[1]+p[2], "import.unavailable", "a disk project reads its imports")
		})
	}
}

func TestDiskImports_Parity(t *testing.T) {
	f := newFedDisk(t)
	b := diskBridge()
	f.parity(t, b, importScript)

	// The page read the import through serve, never natively.
	var importCalls int
	for _, c := range f.callsSince(0) {
		if strings.HasSuffix(c, "/import") {
			importCalls++
		}
	}
	assert.Positive(t, importCalls)

	// Pin drift: an outside edit to the import is import.changed, a
	// warning under --report, and an error in the gate; gen refuses
	// (gen.blocked).
	mustNative(t, f.roots, f.rlto, "term", "add", "Landlord", "--definition", "One who lets.")
	f.parity(t, b, []struct {
		words []string
		exit  int
	}{
		{[]string{"import", "list", "--json"}, 0},
		{[]string{"validate", "--report", "--json"}, 0},
		{[]string{"validate", "--json"}, 1},
		{[]string{"gen", "all", "--dry-run", "--json"}, 0},
		{[]string{"gen", "check", "--json"}, 2},
		{[]string{"term", "show", "RLTO:Landlord", "--json"}, 0},
	})
	_, p := f.both(t, b, f.req("validate", "--report", "--json"))
	assert.Contains(t, p[1], `"import.changed"`)
}

// The import's states each read the same natively and in the page: not
// allowed (outside import_roots, a link at the import or its parent),
// missing, another namespace, the project itself, two entries on one
// directory.
func TestDiskImports_RefusalsParity(t *testing.T) {
	f := newFedDisk(t)
	outside, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	mustNative(t, nil, outside, "init", "Out", "--namespace", "gov.out")
	require.NoError(t, os.Symlink(f.rlto, filepath.Join(f.root, "rlto-link")))
	// A project whose domainforge.yaml is a link, and one that is a
	// directory: neither loads, natively or through serve.
	require.NoError(t, os.MkdirAll(filepath.Join(f.root, "linkfile"), 0o755))
	require.NoError(t, os.Symlink(filepath.Join(f.rlto, "domainforge.yaml"), filepath.Join(f.root, "linkfile", "domainforge.yaml")))
	require.NoError(t, os.MkdirAll(filepath.Join(f.root, "dirfile", "domainforge.yaml"), 0o755))
	require.NoError(t, os.Symlink(f.root, filepath.Join(f.root, "parent-link")))
	rel, err := filepath.Rel(f.condo, outside)
	require.NoError(t, err)
	for _, w := range [][]string{
		{"import", "add", "Out", "--path", filepath.ToSlash(rel), "--namespace", "gov.out"},
		{"import", "add", "Linked", "--path", "../rlto-link", "--namespace", "gov.linked"},
		{"import", "add", "Parent", "--path", "../parent-link/rlto", "--namespace", "gov.parent"},
		{"import", "add", "Gone", "--path", "../gone", "--namespace", "gov.gone"},
		{"import", "add", "Wrong", "--path", "../rlto", "--namespace", "gov.wrong"},
		{"import", "add", "Self", "--path", "../condo", "--namespace", "gov.chicago.condo"},
		{"import", "add", "Again", "--path", "../rlto", "--namespace", "gov.chicago.rlto"},
		{"import", "add", "Up", "--path", "../..", "--namespace", "gov.up"},
		{"import", "add", "Root", "--path", "..", "--namespace", "gov.root"},
		{"import", "add", "LinkFile", "--path", "../linkfile", "--namespace", "gov.linkfile"},
		{"import", "add", "DirFile", "--path", "../dirfile", "--namespace", "gov.dirfile"},
	} {
		mustNative(t, f.roots, f.condo, w...)
	}
	b := diskBridge()
	f.parity(t, b, []struct {
		words []string
		exit  int
	}{
		{[]string{"import", "list", "--json"}, 0},
		{[]string{"validate", "--json"}, 0}, // validate loads only the imports the model names
	})
	_, p := f.both(t, b, f.req("import", "list", "--json"))
	var env struct {
		Data core.ImportListOut
	}
	require.NoError(t, json.Unmarshal([]byte(p[1]), &env))
	status := map[string]string{}
	for _, v := range env.Data.Imports {
		status[v.Name] = v.Status + " " + v.State
	}
	assert.Equal(t, map[string]string{
		"RLTO": "ok loaded", "Out": "not_allowed import.not_allowed", "Linked": "not_allowed import.not_allowed",
		"Parent": "not_allowed import.not_allowed", "Gone": "missing import.not_found",
		"Wrong": "error import.namespace_mismatch", "Self": "error import.self", "Again": "error import.duplicate",
		"Up": "not_allowed import.not_allowed", "Root": "missing import.not_found",
		"LinkFile": "error import.unreadable", "DirFile": "error import.unreadable",
	}, status)
}

// importGet is a raw GET of an import call with path p (as given).
func (d *diskFixture) importGet(t *testing.T, id, route, p string) (int, contract.Envelope[json.RawMessage]) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, d.api+"/"+id+route+"?path="+url.QueryEscape(p), nil)
	require.NoError(t, err)
	req.Header.Set(filesapi.TokenHeader, d.token)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	var env contract.Envelope[json.RawMessage]
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&env))
	return resp.StatusCode, env
}

// The wire refuses what the page could send that no entry would: an
// absolute path, a path out of the roots, a second ?path=, an unknown
// project; a served project whose domainforge.yaml sets import_roots is
// a config error (natively every command is), and never widens the
// server's roots.
func TestDiskImports_WireRefusals(t *testing.T) {
	f := newFedDisk(t)
	cases := []struct {
		name, id, path, code string
		status               int
	}{
		{"ok", f.id, "../rlto", "", 200},
		{"absolute", f.id, f.rlto, "import.not_allowed", 400},
		{"dot dot out of the roots", f.id, "../..", "import.not_allowed", 400},
		{"dot dot to the root itself, which no entry names", f.id, "..", "import.not_allowed", 400},
		{"a project under the roots no entry names", f.id, "../condo", "import.not_allowed", 400},
		{"the entry's path spelled another way", f.id, "../RLTO", "import.not_allowed", 400},
		{"a backslash", f.id, `..\rlto`, "import.not_allowed", 400},
		{"empty", f.id, "", "import.not_allowed", 400},
		{"not served", "0123456789abcdef", "../rlto", "files.not_found", 404},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			for _, route := range []string{"/import", "/import/stamp"} {
				st, env := f.importGet(t, c.id, route, c.path)
				assert.Equal(t, c.status, st, route)
				if c.code == "" {
					assert.True(t, env.OK, route)
					continue
				}
				require.NotEmpty(t, env.Problems, route)
				assert.Equal(t, c.code, env.Problems[0].Code, route)
				assert.NotContains(t, env.Problems[0].Message, f.root, "no server path")
			}
		})
	}
	// Two ?path= values.
	req, err := http.NewRequest(http.MethodGet, f.api+"/"+f.id+"/import?path=../rlto&path=../x", nil)
	require.NoError(t, err)
	req.Header.Set(filesapi.TokenHeader, f.token)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, 400, resp.StatusCode)
	// No token: unauthorized before anything.
	resp, err = http.Get(f.api + "/" + f.id + "/import?path=../rlto")
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, 401, resp.StatusCode)

	// A project file that sets import_roots.
	yml := filepath.Join(f.condo, "domainforge.yaml")
	data, err := os.ReadFile(yml)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(yml, append(data, []byte("import_roots: /\n")...), 0o644))
	st, env := f.importGet(t, f.id, "/import", "../rlto")
	assert.Equal(t, 400, st)
	require.NotEmpty(t, env.Problems)
	assert.Equal(t, "config.invalid", env.Problems[0].Code)
	assert.Contains(t, env.Problems[0].Message, "import_roots cannot be set in a project file")
	// Natively that file is a config error for every command.
	code, out, errs := nativeIn(t, f.roots, f.condo, "validate", "--json")
	assert.Equal(t, 2, code, out+errs)
	assert.Contains(t, out+errs, "import_roots cannot be set in a project file")
}

// A server with no import_roots allows nothing; an OPFS project never
// reads an import (import.unavailable), however the server is set.
func TestDiskImports_NoRootsAndOPFS(t *testing.T) {
	f := newFedDisk(t)
	none := serveFed(t, f.condo, store.NewImports(nil))
	b := diskBridge()
	res := b.Run(Request{Args: []string{"import", "list", "--json"}, Project: store.DiskPrefix + none.id, FilesAPI: none.api, Token: none.token})
	assert.Contains(t, res["stdout"], `"import.not_allowed"`)
	assert.NotContains(t, res["stdout"], f.root)
	nilIm := serveFed(t, f.condo, nil)
	res = b.Run(Request{Args: []string{"import", "list", "--json"}, Project: store.DiskPrefix + nilIm.id, FilesAPI: nilIm.api, Token: nilIm.token})
	assert.Contains(t, res["stdout"], `"import.not_allowed"`)

	// The same project in OPFS: unloaded.
	mem := storetest.NewMemBackend()
	mem.Mkdir("/projects/condo")
	require.NoError(t, filepath.WalkDir(f.condo, func(p string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(f.condo, p)
		return mem.Write("/projects/condo", filepath.ToSlash(rel), data)
	}))
	ob := &Bridge{Backend: func() store.Backend { return mem }}
	res = ob.Run(Request{Args: []string{"import", "list", "--json"}, Project: "/projects/condo", Writable: true, FilesAPI: f.api, Token: f.token})
	assert.Contains(t, res["stdout"], `"import.unavailable"`)
	for _, c := range f.callsSince(0) {
		assert.NotContains(t, c, "/import", "an OPFS project never asks serve for an import")
	}
}

// An outside edit to the import changes its stamp in the run's diskStamp
// (what the page compares), and the import's status to changed.
func TestDiskImports_OutsideEditChangesStamp(t *testing.T) {
	f := newFedDisk(t)
	b := diskBridge()
	req := f.req("validate", "--json")
	req.Stamp = true
	first := b.Run(req)
	ds, _ := first["diskStamp"].(string)
	require.Contains(t, ds, "\n../rlto\t", "the run's stamp carries the import's")
	again := b.Run(req)
	assert.Equal(t, ds, again["diskStamp"], "no edit, the same stamp")
	st, env := f.importGet(t, f.id, "/import/stamp", "../rlto")
	require.Equal(t, 200, st)
	var stamp filesapi.StampOut
	require.NoError(t, json.Unmarshal(*env.Data, &stamp))
	assert.True(t, strings.HasSuffix(ds, "\n../rlto\t"+stamp.Stamp), "import/stamp is the stamp the run read")

	mustNative(t, f.roots, f.rlto, "term", "add", "Landlord", "--definition", "One who lets.")
	after := b.Run(req)
	assert.NotEqual(t, ds, after["diskStamp"])
	assert.Contains(t, after["stdout"], `"import.changed"`)
	res := b.Run(f.req("import", "list", "--json"))
	assert.Contains(t, res["stdout"], `"status": "changed"`)

	// The import's files outside what Load reads never move its stamp.
	require.NoError(t, os.MkdirAll(filepath.Join(f.rlto, "gen"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(f.rlto, "gen", "openapi.yaml"), []byte("x"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(f.rlto, "notes.txt"), []byte(secret), 0o644))
	later := b.Run(req)
	assert.Equal(t, after["diskStamp"], later["diskStamp"])
	_, env = f.importGet(t, f.id, "/import", "../rlto")
	assert.NotContains(t, string(*env.Data), "notes.txt")
	assert.NotContains(t, string(*env.Data), "openapi.yaml")
}

// importStatus is import list's status and state of the import name, run
// through the page's path.
func (f *fedDisk) importStatus(t *testing.T, b *Bridge, name string) string {
	t.Helper()
	res := b.Run(f.req("import", "list", "--json"))
	var env struct {
		Data core.ImportListOut
	}
	out, _ := res["stdout"].(string)
	require.NoError(t, json.Unmarshal([]byte(out), &env), out)
	for _, v := range env.Data.Imports {
		if v.Name == name {
			return v.Status + " " + v.State
		}
	}
	return ""
}

// Bombs in an imported tree fail fast with the import's own problem, the
// project still loading: too many entries, too deep, a sparse file over
// the file cap (listed, never read), a FIFO (never opened), a link inside
// it (listed, never followed), a dot file (never read).
func TestDiskImports_CapsAndBombs(t *testing.T) {
	objects := func(f *fedDisk) string { return filepath.Join(f.rlto, "contexts", "leasing", "objects") }
	cases := []struct {
		name  string
		plant func(t *testing.T, f *fedDisk)
		want  string
	}{
		{"over the entry cap", func(t *testing.T, f *fedDisk) {
			for i := range filesapi.MaxEntries + 1 {
				require.NoError(t, os.Mkdir(filepath.Join(f.rlto, "contexts", "c"+strconv.Itoa(i)), 0o755))
			}
		}, "error import.too_large"},
		{"many files Load never reads (left out, not counted)", func(t *testing.T, f *fedDisk) {
			for i := range filesapi.MaxEntries + 1 {
				require.NoError(t, os.WriteFile(filepath.Join(objects(f), "x"+strconv.Itoa(i)+".yml"), []byte(secret), 0o644))
			}
		}, "ok loaded"},
		{"deep directories where Load never reads (left out)", func(t *testing.T, f *fedDisk) {
			p := filepath.Join(f.rlto, "contexts", "leasing", "flows")
			for range filesapi.MaxDepth + 1 {
				p = filepath.Join(p, "d")
			}
			require.NoError(t, os.MkdirAll(p, 0o755))
		}, "ok loaded"},
		{"a sparse file over the file cap", func(t *testing.T, f *fedDisk) {
			fh, err := os.Create(filepath.Join(objects(f), "big.yaml"))
			require.NoError(t, err)
			require.NoError(t, fh.Truncate(1<<40))
			require.NoError(t, fh.Close())
		}, "error import.unreadable"},
		{"a FIFO", func(t *testing.T, f *fedDisk) {
			if err := mkfifoAt(filepath.Join(objects(f), "pipe.yaml")); errors.Is(err, errors.ErrUnsupported) {
				t.Skip("no FIFOs here")
			} else {
				require.NoError(t, err)
			}
		}, "error import.unreadable"},
		{"a link to a file outside", func(t *testing.T, f *fedDisk) {
			out := filepath.Join(t.TempDir(), "secret.yaml")
			require.NoError(t, os.WriteFile(out, []byte(secret), 0o644))
			require.NoError(t, os.Symlink(out, filepath.Join(objects(f), "linked.yaml")))
		}, "error import.unreadable"},
		{"a dot file", func(t *testing.T, f *fedDisk) {
			require.NoError(t, os.WriteFile(filepath.Join(f.rlto, "contexts", ".env"), []byte(secret), 0o644))
		}, "ok loaded"}, // listed by name and size, never read; the fingerprint is the model files'
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFedDisk(t)
			c.plant(t, f)
			b := diskBridge()
			assert.Equal(t, c.want, f.importStatus(t, b, "RLTO"))
			res := b.Run(f.req("export", "--json"))
			assert.Equal(t, 0, res["exit"], "the project still loads: %s", res["stdout"])
			out, _ := res["stdout"].(string)
			errs, _ := res["stderr"].(string)
			assert.NotContains(t, out+errs, secret)
			_, env := f.importGet(t, f.id, "/import", "../rlto")
			if env.Data != nil {
				assert.NotContains(t, string(*env.Data), base64.StdEncoding.EncodeToString([]byte(secret)), "never read")
			}
		})
	}
}

// import add through the page: serve reads only an entry the project's
// domainforge.yaml names, and the new entry is not written yet when
// import add loads it, so the add (and its dry run) shows the new import
// import.not_allowed where natively it loads, and --pin is refused; once
// written, the next command reads it as natively (docs/playground.md,
// Imports (C), Where the page differs from native).
func TestDiskImports_AddThroughThePage(t *testing.T) {
	f := newFedDisk(t)
	require.NoError(t, os.CopyFS(filepath.Join(f.root, "rlto2"), os.DirFS(f.rlto)))
	b := diskBridge()
	add := func(words ...string) Reply {
		req := f.req(append([]string{"import", "add", "Two", "--path", "../rlto2", "--namespace", "gov.chicago.rlto", "--json"}, words...)...)
		req.Writable = true
		return b.Run(req)
	}
	pin := add("--pin")
	assert.NotEqual(t, 0, pin["exit"], "--pin needs it loaded: %s", pin["stdout"])
	assert.Contains(t, pin["stdout"], "import.not_allowed")
	res := add()
	assert.Equal(t, 0, res["exit"], "%s%s", res["stdout"], res["stderr"])
	yml, err := os.ReadFile(filepath.Join(f.condo, "domainforge.yaml"))
	require.NoError(t, err)
	assert.Contains(t, string(yml), "../rlto2")
	// Written, it is an entry: read as natively (here a duplicate of
	// RLTO's namespace).
	assert.Equal(t, "error import.duplicate", f.importStatus(t, b, "Two"))
	n, p := f.both(t, b, f.req("import", "list", "--json"))
	assert.Equal(t, n, p)
}
