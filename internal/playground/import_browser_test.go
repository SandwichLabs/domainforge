//go:build browser

package playground

// Import and New from example (W4): refusals with clear messages (and
// nothing left behind), an apply document, every example in one click,
// and an imported copy that shares its original's identity, acted on from
// Schema and Domain (the wrong-target class of bug).

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/bundle"
)

// checkoutZip is the checkout example exported natively, with extra files
// added (name -> content) and, when hdrs is set, raw entries.
func checkoutZip(t *testing.T, extra map[string]string, hdrs ...*zip.FileHeader) []byte {
	t.Helper()
	e, err := bundle.Export(os.DirFS(filepath.Join(repoRoot(), "examples", "checkout")), false)
	require.NoError(t, err)
	zr, err := zip.NewReader(bytes.NewReader(e.Data), int64(len(e.Data)))
	require.NoError(t, err)
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, f := range zr.File {
		require.NoError(t, zw.Copy(f))
	}
	for name, content := range extra {
		w, err := zw.Create(name)
		require.NoError(t, err)
		_, _ = w.Write([]byte(content))
	}
	for _, h := range hdrs {
		w, err := zw.CreateHeader(h)
		require.NoError(t, err)
		_, _ = w.Write([]byte("x"))
	}
	require.NoError(t, zw.Close())
	return buf.Bytes()
}

func writeTemp(t *testing.T, name string, data []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	require.NoError(t, os.WriteFile(p, data, 0o644))
	return p
}

func (b tab) projectNames() []string {
	b.t.Helper()
	var names []string
	require.NoError(b.t, json.Unmarshal([]byte(eval[string](b, `dfPage.send("list").then(r => JSON.stringify(r.projects))`)), &names))
	return names
}

// Each refusal names what is wrong, imports nothing and leaves no
// project behind; the open project stays open.
func TestBrowser_ImportRefusals(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.example("crud", "keep")
	link := &zip.FileHeader{Name: "contexts/link", Method: zip.Store}
	link.SetMode(fs.ModeSymlink | 0o777)
	many := func() []byte {
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		for i := 0; i <= bundle.MaxEntries; i++ {
			_, err := zw.CreateHeader(&zip.FileHeader{Name: "gen/" + strings.Repeat("x", 1+i%50) + "/" + string(rune('a'+i%26)) + string(rune('a'+(i/26)%26)) + string(rune('a'+(i/676)%26)), Method: zip.Store})
			require.NoError(t, err)
		}
		require.NoError(t, zw.Close())
		return buf.Bytes()
	}
	cases := []struct {
		name, file string
		data       []byte
		want       string
	}{
		{"traversal", "evil.zip", checkoutZip(t, map[string]string{"contexts/../../x.yaml": "x"}), "import.bad_name"},
		{"symlink", "link.zip", checkoutZip(t, nil, link), "symbolic link"},
		{"no project", "specs.zip", func() []byte {
			var buf bytes.Buffer
			zw := zip.NewWriter(&buf)
			w, _ := zw.Create("gen/openapi.yaml")
			_, _ = w.Write([]byte("openapi: 3.1.0\n"))
			require.NoError(t, zw.Close())
			return buf.Bytes()
		}(), "import.not_project"},
		{"many entries", "many.zip", many(), "import.too_large"},
		{"not a document", "notes.yaml", []byte("objects: [1, 2\n"), "Nothing was imported"},
		{"oversized entry", "big.zip", func() []byte {
			var buf bytes.Buffer
			zw := zip.NewWriter(&buf)
			w, _ := zw.Create("domainforge.yaml")
			_, _ = w.Write([]byte("project: {name: x}\n"))
			w, err := zw.CreateRaw(&zip.FileHeader{Name: "gen/big.yaml", Method: zip.Store, CompressedSize64: 1, UncompressedSize64: bundle.MaxEntry + 1})
			require.NoError(t, err)
			_, _ = w.Write([]byte("x"))
			require.NoError(t, zw.Close())
			return buf.Bytes()
		}(), "import.too_large"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			one := tab{t: t, ctx: one.ctx}
			r := one.importFile(writeTemp(t, c.file, c.data), "bad-"+strings.ReplaceAll(c.name, " ", "-"))
			assert.Equal(t, false, r["ok"])
			msg := eval[string](one, `document.getElementById("import-error").textContent`)
			assert.Contains(t, msg, c.want)
			assert.Contains(t, msg, "Nothing was imported")
			one.do(chromedp.KeyEvent(kb.Escape))
			one.closed()
			assert.Equal(t, []string{"keep"}, one.projectNames(), "no project left behind")
			assert.Equal(t, "keep", eval[string](one, `dfPage.project`))
			// The worker kept it open, with its lock: the page is right.
			assert.Equal(t, `{"project":"keep","writable":true}`, eval[string](one, `dfPage.send("status").then(r => JSON.stringify({project: r.project, writable: r.writable}))`))
		})
	}
	ok(t, one.run("object add Catalog.Shelf --kind entity"))

	// A name in use is refused before anything is read.
	r0 := eval[bool](one, `(() => { dfPage.lastImport = null; return true })()`)
	require.True(t, r0)
	one.click("#import-button")
	one.dialog("Import")
	one.do(chromedp.SetUploadFiles(chromedp.ID("import-file"), []string{writeTemp(t, "keep.zip", checkoutZip(t, nil))}),
		chromedp.SetValue(chromedp.ID("import-name"), "keep"))
	one.click("#import-go")
	assert.Contains(t, eval[string](one, `document.getElementById("import-error").textContent`), "exists already")
	assert.True(t, eval[bool](one, `dfPage.lastImport === null`))
	one.do(chromedp.KeyEvent(kb.Escape))
	one.closed()
}

// One apply document becomes a project: init, then apply -f with it.
func TestBrowser_ImportDocument(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	model, err := os.ReadFile(filepath.Join(repoRoot(), "examples", "checkout", "model.yaml"))
	require.NoError(t, err)
	r := one.importFile(writeTemp(t, "shop.yaml", model), "shop")
	require.Equal(t, true, r["ok"], "%v", r)
	poll[bool](one, `dfPage.project === "shop" && dfPage.writable && dfPage.busy === 0`, wait)
	lines := eval[[]string](one, `dfPage.entries.map(e => e.shown)`)
	assert.Equal(t, []string{"domainforge init shop", "domainforge apply -f shop.yaml"}, lines)
	one.domain()
	assert.Equal(t, []string{"Ordering", "Payments"}, one.rows("contexts"))
	assert.Equal(t, "✖ 0", eval[string](one, `document.getElementById("errors").textContent`))
}

// Every example in one click: it validates and generates.
func TestBrowser_Examples(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	for _, tpl := range [][2]string{{"commerce", "checkout"}, {"booking", "booking"}, {"crud", "catalog"}, {"event-sourced", "accounts"}} {
		def := eval[string](one, `(() => { document.getElementById("project-button").click(); const v = document.querySelector("#example-list li[data-template='`+tpl[0]+`'] input").value; document.getElementById("projects").close(); return v })()`)
		assert.Equal(t, tpl[1], def, "the default name")
		one.example(tpl[0], tpl[1])
		poll[bool](one, `dfPage.busy === 0 && dfPage.counts > 0`, wait)
		assert.Equal(t, "✖ 0", eval[string](one, `document.getElementById("errors").textContent`), tpl[0])
		one.generateWS()
		st := one.gen()
		assert.Empty(t, st.Error, tpl[0])
		assert.NotEmpty(t, st.Files, tpl[0])
	}
	// A name in use is refused inline.
	one.do(chromedp.Click(chromedp.ID("project-button")))
	one.do(chromedp.SetValue(chromedp.CSS(`#example-list li[data-template='crud'] input`), "booking"))
	one.click(`#example-list li[data-template='crud'] button`)
	assert.Contains(t, eval[string](one, `document.getElementById("example-error").textContent`), "exists already")
	assert.Equal(t, "accounts", eval[string](one, `dfPage.project`))
}

// An imported copy of an object file shares its original's identities.
// Schema's for: object, its field rows, and Domain's edit act on the
// element shown (by name, since the fragment is shared), never on the
// other one.
func TestBrowser_ImportDuplicateFragment(t *testing.T) {
	t.Parallel()
	order, err := os.ReadFile(filepath.Join(repoRoot(), "examples", "checkout", "contexts", "ordering", "objects", "order.yaml"))
	require.NoError(t, err)
	// aa- sorts first: a first match by fragment would find the copy.
	copyOf := strings.Replace(string(order), "name: Order\n", "name: OrderCopy\n", 1)
	data := checkoutZip(t, map[string]string{"contexts/ordering/objects/aa-copy.yaml": copyOf})
	s := newSession(t)
	one := s.tab(t, nil)
	r := one.importFile(writeTemp(t, "dup.zip", data), "dup")
	require.Equal(t, true, r["ok"], "%v", r)
	poll[bool](one, `dfPage.project === "dup" && dfPage.busy === 0`, wait)
	files := one.files()
	assert.Equal(t, copyOf, files["contexts/ordering/objects/aa-copy.yaml"], "imported as it is")
	one.domain()
	require.Contains(t, one.rows("objects"), "OrderCopy")
	assert.NotEqual(t, "⚠ 0", eval[string](one, `document.getElementById("warnings").textContent`), "validate names the duplicate")

	// Schema for the copy: uncheck its customer row and apply.
	one.click(`#l-contexts [data-name="Ordering"]`)
	one.click(`#l-objects [data-name="OrderCopy"]`)
	one.keys("s")
	poll[bool](one, `dfPage.workspace === "schema"`, wait)
	one.settled()
	require.Equal(t, "Ordering.OrderCopy", one.sch().ForRef)
	one.query("type: order")
	one.to("schema:Order")
	one.skeys(kb.Enter, "m")
	poll[bool](one, `dfPage.schema.state.suggFresh && dfPage.schema.state.tab === "Properties"`, wait)
	one.settled()
	rows := one.sch().Rows
	i := -1
	for j, row := range rows {
		if row.Field == "customer" {
			i = j
		}
	}
	require.GreaterOrEqual(t, i, 0, "%+v", rows)
	one.skeys("<")
	for k := 0; k < i; k++ {
		one.skeys("j")
	}
	one.skeys(" ", "m")
	assert.Equal(t, "domainforge schema unmap Ordering.OrderCopy.customer", one.lastLine())
	after := one.files()
	assert.Equal(t, string(order), after["contexts/ordering/objects/order.yaml"], "the original is untouched")
	assert.NotContains(t, after["contexts/ordering/objects/aa-copy.yaml"], "schema: schema:customer")

	// Domain: an edit of the original acts on the original.
	one.domain()
	one.click(`#l-objects [data-name="Order"]`)
	one.keys("e")
	one.dialog("Edit Ordering.Order")
	one.fill(map[string]string{"desc": "The original."})
	one.closed()
	assert.Equal(t, "domainforge object edit Ordering.Order --description 'The original.'", one.lastLine())
	after2 := one.files()
	assert.Contains(t, after2["contexts/ordering/objects/order.yaml"], "description: The original.")
	// A write normalises the copy's file name; find it by its object.
	copies := 0
	for p, c := range after2 {
		if strings.Contains(c, "name: OrderCopy\n") {
			copies++
			assert.NotContains(t, c, "The original.", p)
			assert.NotContains(t, c, "schema: schema:customer", p)
		}
	}
	assert.Equal(t, 1, copies)
}

// Import and New from example open another project: while a write is in
// flight they are refused (nothing opens, nothing is created), and work
// once it lands.
func TestBrowser_ImportWhileBusy(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.generated("busyimport")
	one.gkeys("1")
	one.hold()
	one.press(" ")
	poll[bool](one, `dfPage.generate.state.writing`, wait)
	one.rawClick("#import-button")
	assert.False(t, one.dialogOpen(), "Import does not open while busy")
	assert.Contains(t, eval[string](one, `document.getElementById("notice-text").textContent`), "Busy")
	one.release()
	one.genSettled()
	assert.Equal(t, []string{"busyimport"}, one.projectNames())

	// The example's Create while busy is refused inline.
	one.do(chromedp.Click(chromedp.ID("project-button")))
	one.dialog("Projects")
	one.do(chromedp.SetValue(chromedp.CSS(`#example-list li[data-template='booking'] input`), "later"))
	one.hold()
	eval[bool](one, `(() => { dfPage.bridge.worker.onmessage({data: {type: "status", files: "changed"}}); return true })()`)
	poll[bool](one, `dfPage.generate.state.hold > 0`, wait)
	one.rawClick(`#example-list li[data-template='booking'] button`)
	poll[bool](one, `document.getElementById("example-error").textContent.includes("Busy")`, wait)
	one.release()
	one.genSettled()
	assert.Equal(t, []string{"busyimport"}, one.projectNames())
	one.click(`#example-list li[data-template='booking'] button`)
	poll[bool](one, `dfPage.project === "later" && dfPage.busy === 0`, wait)
}
