//go:build !js

package bundle_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/bundle"
	"github.com/SandwichLabs/domainforge/internal/cli"
	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/schemadb"
	"github.com/SandwichLabs/domainforge/internal/store"
)

func checkout(t *testing.T) fs.FS {
	t.Helper()
	return os.DirFS(filepath.Join("..", "..", "examples", "checkout"))
}

// entry is a test zip's entry: a name, content and, when set, a raw
// header to start from.
type entry struct {
	name string
	data string
	hdr  *zip.FileHeader
}

func zipOf(t testing.TB, es ...entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range es {
		h := e.hdr
		if h == nil {
			h = &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		}
		w, err := zw.CreateHeader(h)
		require.NoError(t, err)
		_, err = w.Write([]byte(e.data))
		require.NoError(t, err)
	}
	require.NoError(t, zw.Close())
	return buf.Bytes()
}

func code(t *testing.T, err error) string {
	t.Helper()
	var ce *contract.Error
	require.True(t, errors.As(err, &ce), "a *contract.Error, got %v", err)
	require.NotEmpty(t, ce.Problems)
	return ce.Problems[0].Code
}

const project = "project: {name: x, namespace: com.example.x, schemaorg_version: \"30.1\"}\n"

// run runs the native CLI on dir and returns the envelope's JSON.
func run(t *testing.T, dir string, args ...string) (int, map[string]any) {
	t.Helper()
	var out, errb bytes.Buffer
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	code := cli.Run(context.Background(), append([]string{"--json", "--project", dir}, args...), &out, &errb, cli.Options{
		OpenFiles: func(dir string) (core.Files, error) { return store.Open(dir) },
		Schema: func(cli.Env) core.SchemaDB {
			return schemadb.Unavailable{Message: "none", Hint: "none"}
		},
	})
	var env map[string]any
	require.NoError(t, json.Unmarshal(out.Bytes(), &env), "%s %s", out.String(), errb.String())
	return code, env
}

func TestExport_DeterministicAndLayoutOnly(t *testing.T) {
	a, err := bundle.Export(checkout(t), false)
	require.NoError(t, err)
	b, err := bundle.Export(checkout(t), false)
	require.NoError(t, err)
	assert.Equal(t, a.Data, b.Data, "the same files zip to the same bytes")
	assert.NotContains(t, a.Files, "model.yaml", "an apply document beside the project is not part of it")
	assert.Contains(t, a.Files, "domainforge.yaml")
	assert.Contains(t, a.Files, "gen/.manifest")
	assert.Contains(t, a.Files, "gen/openapi.yaml")
	assert.IsIncreasing(t, a.Files)

	zr, err := zip.NewReader(bytes.NewReader(a.Data), int64(len(a.Data)))
	require.NoError(t, err)
	for i, f := range zr.File {
		assert.Equal(t, a.Files[i], f.Name)
		assert.True(t, f.Modified.Equal(bundle.Epoch), f.Name)
		assert.Equal(t, fs.FileMode(0o644), f.Mode(), f.Name)
		assert.Equal(t, zip.Deflate, f.Method)
	}

	specs, err := bundle.Export(checkout(t), true)
	require.NoError(t, err)
	for _, f := range specs.Files {
		assert.True(t, strings.HasPrefix(f, "gen/"), f)
	}
	assert.Contains(t, specs.Files, "gen/.manifest")
	assert.Contains(t, specs.Files, "gen/schemas/Order.json")
}

func TestExport_LeavesOutTempFiles(t *testing.T) {
	fsys := fstest.MapFS{
		"domainforge.yaml": {Data: []byte(project)},
		"contexts/a/.context.yaml.0123456789abcdef.tmp": {Data: []byte("half")},
		"notes.txt": {Data: []byte("mine")},
	}
	e, err := bundle.Export(fsys, false)
	require.NoError(t, err)
	assert.Equal(t, []string{"domainforge.yaml"}, e.Files)
}

// The plan's exit property, natively: the export, read back and written
// to a directory, validates, generates nothing new, and exports again to
// the same bytes.
func TestRoundTrip_OpensUnchangedInTheCLI(t *testing.T) {
	e, err := bundle.Export(checkout(t), false)
	require.NoError(t, err)
	a, err := bundle.Read(e.Data)
	require.NoError(t, err)
	assert.Empty(t, a.Skipped)
	dir := t.TempDir()
	files, err := store.Open(dir)
	require.NoError(t, err)
	require.NoError(t, bundle.Write(files, a))
	require.NoError(t, files.Close())

	code, env := run(t, dir, "validate")
	assert.Equal(t, 0, code, "%v", env)
	code, env = run(t, dir, "gen", "all", "--dry-run")
	require.Equal(t, 0, code, "%v", env)
	data, ok := env["data"].(map[string]any)
	require.True(t, ok, "%v", env)
	totals, ok := data["totals"].(map[string]any)
	require.True(t, ok, "%v", data)
	for _, k := range []string{"new", "changed", "removed", "stale"} {
		assert.EqualValues(t, 0, totals[k], k)
	}
	again, err := bundle.Export(os.DirFS(dir), false)
	require.NoError(t, err)
	assert.Equal(t, e.Data, again.Data)
}

func TestRead_WrapperAndSkipped(t *testing.T) {
	data := zipOf(t,
		entry{name: "shop/", hdr: &zip.FileHeader{Name: "shop/"}},
		entry{name: "shop/domainforge.yaml", data: project},
		entry{name: "shop/contexts/ordering/context.yaml", data: "name: Ordering\n"},
		entry{name: "shop/README.md", data: "# hi"},
		entry{name: "shop/.DS_Store", data: "x"},
		entry{name: "__MACOSX/shop/._domainforge.yaml", data: "x"},
		entry{name: "shop/gen/.openapi.yaml.0123456789abcdef.tmp", data: "x"},
		entry{name: "shop/empty/", hdr: &zip.FileHeader{Name: "shop/empty/"}},
	)
	a, err := bundle.Read(data)
	require.NoError(t, err)
	assert.Equal(t, "shop", a.Wrapper)
	var paths []string
	for _, f := range a.Files {
		paths = append(paths, f.Path)
	}
	assert.Equal(t, []string{"contexts/ordering/context.yaml", "domainforge.yaml"}, paths)
	why := map[string]string{}
	for _, s := range a.Skipped {
		why[s.Path] = s.Why
	}
	assert.Contains(t, why["shop/README.md"], "not part of a DomainForge project")
	assert.Equal(t, "macOS metadata", why["shop/.DS_Store"])
	assert.Equal(t, "macOS metadata", why["__MACOSX/shop/._domainforge.yaml"])
	assert.Contains(t, why["shop/gen/.openapi.yaml.0123456789abcdef.tmp"], "temporary")
	assert.Contains(t, why["shop/empty/"], "empty directory")
	assert.Len(t, why, 5)

	// Two folders at the top are no wrapper; nor is a folder without
	// domainforge.yaml.
	_, err = bundle.Read(zipOf(t, entry{name: "a/domainforge.yaml", data: project}, entry{name: "b/x", data: ""}))
	assert.Equal(t, bundle.CodeNotProject, code(t, err))
	_, err = bundle.Read(zipOf(t, entry{name: "gen/openapi.yaml", data: "x"}))
	assert.Equal(t, bundle.CodeNotProject, code(t, err), "a specs-only zip is not a project")
}

// rawZip writes one entry whose header fields the test sets itself
// (CreateRaw: the declared sizes are taken as given).
func rawZip(t *testing.T, h *zip.FileHeader, body []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.CreateHeader(&zip.FileHeader{Name: "domainforge.yaml", Method: zip.Store})
	require.NoError(t, err)
	_, _ = w.Write([]byte(project))
	w, err = zw.CreateRaw(h)
	require.NoError(t, err)
	_, err = w.Write(body)
	require.NoError(t, err)
	require.NoError(t, zw.Close())
	return buf.Bytes()
}

func deflated(t *testing.T, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.CreateHeader(&zip.FileHeader{Name: "x", Method: zip.Deflate})
	require.NoError(t, err)
	_, _ = w.Write(data)
	require.NoError(t, zw.Close())
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	require.NoError(t, err)
	rc, err := zr.File[0].OpenRaw()
	require.NoError(t, err)
	var out bytes.Buffer
	_, _ = out.ReadFrom(rc)
	return out.Bytes()
}

func TestRead_Refusals(t *testing.T) {
	ok := entry{name: "domainforge.yaml", data: project}
	link := &zip.FileHeader{Name: "contexts/link", Method: zip.Store}
	link.SetMode(fs.ModeSymlink | 0o777)
	fifo := &zip.FileHeader{Name: "contexts/fifo", Method: zip.Store}
	fifo.SetMode(fs.ModeNamedPipe | 0o644)
	dirLink := &zip.FileHeader{Name: "contexts/d/", Method: zip.Store}
	dirLink.SetMode(fs.ModeSymlink | 0o777)
	enc := &zip.FileHeader{Name: "contexts/e", Method: zip.Store, Flags: 0x1}
	bzip := &zip.FileHeader{Name: "contexts/b", Method: 12}
	deep := "contexts/" + strings.Repeat("d/", bundle.MaxDepth) + "x.yaml"

	zeros := make([]byte, bundle.MaxEntry+1)
	bomb := deflated(t, zeros)
	liar := &zip.FileHeader{Name: "contexts/bomb", Method: zip.Deflate, CompressedSize64: uint64(len(bomb)), UncompressedSize64: 10}
	big := &zip.FileHeader{Name: "contexts/big", Method: zip.Deflate, CompressedSize64: uint64(len(bomb)), UncompressedSize64: uint64(len(zeros))}

	cases := []struct {
		name string
		data []byte
		code string
	}{
		{"not a zip", []byte("project: {name: x}\n"), bundle.CodeNotZip},
		{"empty", nil, bundle.CodeNotZip},
		{"no project", zipOf(t, entry{name: "contexts/a/context.yaml", data: "x"}), bundle.CodeNotProject},
		{"dot dot", zipOf(t, ok, entry{name: "contexts/../../etc/passwd", data: "x"}), bundle.CodeBadPath},
		{"leading dot dot", zipOf(t, ok, entry{name: "../x", data: "x"}), bundle.CodeBadPath},
		{"absolute", zipOf(t, ok, entry{name: "/etc/passwd", data: "x"}), bundle.CodeBadPath},
		{"backslash", zipOf(t, ok, entry{name: `contexts\..\x`, data: "x"}), bundle.CodeBadPath},
		{"drive letter", zipOf(t, ok, entry{name: "C:/x", data: "x"}), bundle.CodeBadPath},
		{"drive letter inside", zipOf(t, ok, entry{name: "contexts/c:x", data: "x"}), bundle.CodeBadPath},
		{"NUL", zipOf(t, ok, entry{name: "contexts/a\x00b", data: "x"}), bundle.CodeBadPath},
		{"control", zipOf(t, ok, entry{name: "contexts/a\x1bb", data: "x"}), bundle.CodeBadPath},
		{"C1 control", zipOf(t, ok, entry{name: "contexts/a\u0085b", data: "x"}), bundle.CodeBadPath},
		{"invalid UTF-8", zipOf(t, ok, entry{name: "contexts/a\xffb", data: "x"}), bundle.CodeBadPath},
		{"empty segment", zipOf(t, ok, entry{name: "contexts//x", data: "x"}), bundle.CodeBadPath},
		{"dot segment", zipOf(t, ok, entry{name: "contexts/./x", data: "x"}), bundle.CodeBadPath},
		{"long name", zipOf(t, ok, entry{name: "contexts/" + strings.Repeat("a", bundle.MaxPath), data: "x"}), bundle.CodeBadPath},
		{"too deep", zipOf(t, ok, entry{name: deep, data: "x"}), bundle.CodeTooLarge},
		{"duplicate", zipOf(t, ok, entry{name: "contexts/a.yaml", data: "x"}, entry{name: "contexts/a.yaml", data: "y"}), bundle.CodeDuplicate},
		{"duplicate ignoring case", zipOf(t, ok, entry{name: "contexts/A.yaml", data: "x"}, entry{name: "contexts/a.yaml", data: "y"}), bundle.CodeDuplicate},
		{"file and directory", zipOf(t, ok, entry{name: "contexts/a", data: "x"}, entry{name: "contexts/A/b", data: "y"}), bundle.CodeDuplicate},
		{"file and directory entry", zipOf(t, ok, entry{name: "contexts/a", data: "x"}, entry{name: "contexts/a/", hdr: &zip.FileHeader{Name: "contexts/a/"}}), bundle.CodeDuplicate},
		{"symlink", zipOf(t, ok, entry{name: "contexts/link", data: "/etc/passwd", hdr: link}), bundle.CodeBadEntry},
		{"symlink directory", zipOf(t, ok, entry{name: "contexts/d/", hdr: dirLink}), bundle.CodeBadEntry},
		{"named pipe", zipOf(t, ok, entry{name: "contexts/fifo", hdr: fifo}), bundle.CodeBadEntry},
		{"encrypted", rawZip(t, enc, []byte("x")), bundle.CodeBadEntry},
		{"unknown method", rawZip(t, bzip, []byte("x")), bundle.CodeBadEntry},
		{"declared too large", rawZip(t, big, bomb), bundle.CodeTooLarge},
		{"bomb under a small declared size", rawZip(t, liar, bomb), ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := bundle.Read(c.data)
			require.Error(t, err)
			if c.code != "" {
				assert.Equal(t, c.code, code(t, err))
			} else {
				assert.Contains(t, []string{bundle.CodeTooLarge, bundle.CodeNotZip, bundle.CodeBadEntry}, code(t, err))
			}
		})
	}
}

// zip64Tail is an end of central directory record that defers to zip64,
// a zip64 locator pointing at loc, and before them pre: crafted archives
// whose fields would overflow a careless bound.
func zip64Tail(pre []byte, loc uint64) []byte {
	out := append([]byte{}, pre...)
	l := make([]byte, 20)
	copy(l, "PK\x06\x07")
	binary.LittleEndian.PutUint64(l[8:], loc)
	out = append(out, l...)
	e := make([]byte, 22)
	copy(e, "PK\x05\x06")
	binary.LittleEndian.PutUint16(e[8:], 0xffff)
	binary.LittleEndian.PutUint16(e[10:], 0xffff)
	binary.LittleEndian.PutUint32(e[12:], 0xffffffff)
	binary.LittleEndian.PutUint32(e[16:], 0xffffffff)
	return append(out, e...)
}

// zip64Record is a zip64 end record declaring entries at offset.
func zip64Record(declared, size, offset uint64) []byte {
	r := make([]byte, 56)
	copy(r, "PK\x06\x06")
	binary.LittleEndian.PutUint64(r[32:], declared)
	binary.LittleEndian.PutUint64(r[40:], size)
	binary.LittleEndian.PutUint64(r[48:], offset)
	return r
}

func crafted() map[string][]byte {
	return map[string][]byte{
		"zip64 locator near the end":     zip64Tail(nil, 40),
		"zip64 locator past the end":     zip64Tail(nil, 1<<63),
		"zip64 offset that wraps":        zip64Tail(zip64Record(1, 0, ^uint64(0)-10), 0),
		"zip64 offset past the end":      zip64Tail(zip64Record(1, 0, 1<<40), 0),
		"zip64 size larger than the dir": zip64Tail(zip64Record(1, 1<<62, 1<<62), 0),
	}
}

func TestRead_CraftedZip64(t *testing.T) {
	for name, data := range crafted() {
		t.Run(name, func(t *testing.T) {
			_, err := bundle.Read(data)
			require.Error(t, err)
			assert.Equal(t, bundle.CodeNotZip, code(t, err))
		})
	}
}

func TestRead_TotalOverCap(t *testing.T) {
	zeros := make([]byte, bundle.MaxEntry)
	bomb := deflated(t, zeros)
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.CreateHeader(&zip.FileHeader{Name: "domainforge.yaml", Method: zip.Store})
	_, _ = w.Write([]byte(project))
	for i := 0; i <= bundle.MaxTotal/bundle.MaxEntry; i++ {
		w, err := zw.CreateRaw(&zip.FileHeader{Name: "gen/" + strings.Repeat("x", i+1), Method: zip.Deflate,
			CompressedSize64: uint64(len(bomb)), UncompressedSize64: uint64(len(zeros))})
		require.NoError(t, err)
		_, _ = w.Write(bomb)
	}
	require.NoError(t, zw.Close())
	_, err := bundle.Read(buf.Bytes())
	assert.Equal(t, bundle.CodeTooLarge, code(t, err))
}

func TestRead_ManyEntries(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for i := 0; i <= bundle.MaxEntries; i++ {
		_, err := zw.CreateHeader(&zip.FileHeader{Name: "gen/" + strconv.Itoa(i), Method: zip.Store})
		require.NoError(t, err)
	}
	require.NoError(t, zw.Close())
	data := buf.Bytes()
	_, err := bundle.Read(data)
	assert.Equal(t, bundle.CodeTooLarge, code(t, err))

	// The end record declares 3: the central directory's records are
	// counted all the same, before the reader builds its list.
	end := bytes.LastIndex(data, []byte("PK\x05\x06"))
	binary.LittleEndian.PutUint16(data[end+8:], 3)
	binary.LittleEndian.PutUint16(data[end+10:], 3)
	_, err = bundle.Read(data)
	assert.Equal(t, bundle.CodeTooLarge, code(t, err))
}

func TestRead_OversizedArchive(t *testing.T) {
	_, err := bundle.Read(make([]byte, bundle.MaxArchive+1))
	assert.Equal(t, bundle.CodeTooLarge, code(t, err))
}

// A write that fails part way removes what the import created: nothing of
// it is left.
func TestWrite_AllOrNothing(t *testing.T) {
	e, err := bundle.Export(checkout(t), false)
	require.NoError(t, err)
	a, err := bundle.Read(e.Data)
	require.NoError(t, err)
	mem := store.NewMemBackend()
	mem.Mkdir("/p")
	n := 0
	mem.Fail = func(op, _ string) error {
		if op == "write" {
			if n++; n == 4 {
				return errors.New("quota exceeded")
			}
		}
		return nil
	}
	files, err := store.OpenBrowser(mem, "/p", nil)
	require.NoError(t, err)
	err = bundle.Write(files, a)
	assert.Equal(t, bundle.CodeWriteFailed, code(t, err))
	left, dirs, err := mem.Load("/p")
	require.NoError(t, err)
	assert.Empty(t, left, "every file the import created is removed")
	assert.Empty(t, dirs, "and the directories it made")
}

// Exclusive creates: an import never replaces a file that is there.
func TestWrite_NeverReplaces(t *testing.T) {
	a, err := bundle.Read(zipOf(t, entry{name: "domainforge.yaml", data: project}, entry{name: "glossary.yaml", data: "terms: []\n"}))
	require.NoError(t, err)
	mem := store.NewMemBackend()
	mem.Mkdir("/p")
	require.NoError(t, mem.Write("/p", "glossary.yaml", []byte("mine")))
	files, err := store.OpenBrowser(mem, "/p", nil)
	require.NoError(t, err)
	assert.Equal(t, bundle.CodeWriteFailed, code(t, bundle.Write(files, a)))
	left, _, _ := mem.Load("/p")
	assert.Equal(t, map[string][]byte{"glossary.yaml": []byte("mine")}, left)
}

// A copied object file shares its original's identity: the import keeps
// the bytes as they are (the identity rules sort it out on the first
// write), and validate names the duplicate.
func TestImport_DuplicateFragmentKeepsBytes(t *testing.T) {
	order, err := fs.ReadFile(checkout(t), "contexts/ordering/objects/order.yaml")
	require.NoError(t, err)
	e, err := bundle.Export(checkout(t), false)
	require.NoError(t, err)
	zr, err := zip.NewReader(bytes.NewReader(e.Data), int64(len(e.Data)))
	require.NoError(t, err)
	var es []entry
	for _, f := range zr.File {
		rc, _ := f.Open()
		var b bytes.Buffer
		_, _ = b.ReadFrom(rc)
		es = append(es, entry{name: f.Name, data: b.String()})
	}
	copyOf := strings.Replace(string(order), "name: Order\n", "name: OrderCopy\n", 1)
	es = append(es, entry{name: "contexts/ordering/objects/aa-copy.yaml", data: copyOf})
	a, err := bundle.Read(zipOf(t, es...))
	require.NoError(t, err)
	dir := t.TempDir()
	files, err := store.Open(dir)
	require.NoError(t, err)
	require.NoError(t, bundle.Write(files, a))
	require.NoError(t, files.Close())
	got, err := os.ReadFile(filepath.Join(dir, "contexts", "ordering", "objects", "aa-copy.yaml"))
	require.NoError(t, err)
	assert.Equal(t, copyOf, string(got))
	_, env := run(t, dir, "validate")
	raw, _ := json.Marshal(env["problems"])
	assert.Contains(t, string(raw), "meta.duplicate_id")
}

// A manifest in the zip that lists files outside gen/ (or the model's own)
// is vetted by gen: a run never touches them.
func TestImport_HostileManifest(t *testing.T) {
	man := `{"generated_by": "domainforge", "model": "df://com.example.x", "files": [
	  {"path": "domainforge.yaml", "target": "openapi", "sha256": "00"},
	  {"path": "../outside.yaml", "target": "openapi", "sha256": "00"},
	  {"path": "gen/openapi.yaml", "target": "openapi", "sha256": "00"}]}`
	a, err := bundle.Read(zipOf(t, entry{name: "domainforge.yaml", data: project}, entry{name: "gen/.manifest", data: man}))
	require.NoError(t, err)
	dir := t.TempDir()
	files, err := store.Open(dir)
	require.NoError(t, err)
	require.NoError(t, bundle.Write(files, a))
	require.NoError(t, files.Close())
	code, env := run(t, dir, "gen", "all", "--yes")
	require.Equal(t, 0, code, "%v", env)
	got, err := os.ReadFile(filepath.Join(dir, "domainforge.yaml"))
	require.NoError(t, err)
	assert.Equal(t, project, string(got), "the model's file is not the generators'")
	_, err = os.Stat(filepath.Join(filepath.Dir(dir), "outside.yaml"))
	assert.ErrorIs(t, err, fs.ErrNotExist)
}

func TestFingerprint(t *testing.T) {
	a := fstest.MapFS{"domainforge.yaml": {Data: []byte(project)}}
	fa, err := bundle.Fingerprint(a)
	require.NoError(t, err)
	a[".domainforge.yaml.0123456789abcdef.tmp"] = &fstest.MapFile{Data: []byte("x")}
	fb, err := bundle.Fingerprint(a)
	require.NoError(t, err)
	assert.Equal(t, fa, fb, "temp files do not count")
	a["gen/openapi.yaml"] = &fstest.MapFile{Data: []byte("x")}
	fc, err := bundle.Fingerprint(a)
	require.NoError(t, err)
	assert.NotEqual(t, fa, fc)
	a["gen/openapi.yaml"] = &fstest.MapFile{Data: []byte("y")}
	fd, err := bundle.Fingerprint(a)
	require.NoError(t, err)
	assert.NotEqual(t, fc, fd)
}

func FuzzRead(f *testing.F) {
	e, err := bundle.Export(os.DirFS(filepath.Join("..", "..", "examples", "checkout")), false)
	if err != nil {
		f.Fatal(err)
	}
	f.Add(e.Data)
	f.Add(zipOf(f, entry{name: "x/domainforge.yaml", data: project}, entry{name: "x/../y", data: "z"}))
	f.Add([]byte("PK\x05\x06" + strings.Repeat("\x00", 18)))
	for _, data := range crafted() {
		f.Add(data)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		a, err := bundle.Read(data)
		if err != nil {
			var ce *contract.Error
			if !errors.As(err, &ce) {
				t.Fatalf("an untyped error: %v", err)
			}
			return
		}
		total := 0
		for _, f := range a.Files {
			if !bundle.InLayout(f.Path) || !fs.ValidPath(f.Path) {
				t.Fatalf("imported %q", f.Path)
			}
			total += len(f.Data)
		}
		if total > bundle.MaxTotal {
			t.Fatalf("read %d bytes", total)
		}
	})
}
