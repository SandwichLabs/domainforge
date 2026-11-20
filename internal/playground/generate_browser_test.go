//go:build browser

package playground

// The Generate workspace's and the zip's exit test (W4, task web:smoke):
// the checkout example made in the browser from its template, generated
// with w, exported as a zip that the native CLI validates and finds
// nothing new to generate in, imported back as a new project that
// exports to the same bytes; Generate's tabs against the native CLI's dry
// run of the same files. Every wait is a bounded poll.

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/browser"
	"github.com/chromedp/chromedp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type genFileState struct {
	Path    string `json:"path"`
	Status  string `json:"status"`
	Added   int    `json:"added"`
	Removed int    `json:"removed"`
	Edited  bool   `json:"edited"`
}

type genState struct {
	Current bool           `json:"current"`
	Running bool           `json:"running"`
	Runs    int            `json:"runs"`
	Gen     int            `json:"gen"`
	RunGen  int            `json:"runGen"`
	Only    string         `json:"only"`
	Stamp   string         `json:"stamp"`
	Error   string         `json:"error"`
	Files   []genFileState `json:"files"`
	Totals  map[string]int `json:"totals"`
	Sel     string         `json:"sel"`
	Focus   string         `json:"focus"`
	Tab     string         `json:"tab"`
	Row     int            `json:"row"`
	Line    int            `json:"line"`
	Preview string         `json:"preview"`
	Diff    []string       `json:"diff"`
	TraceAt string         `json:"traceAt"`
	Trace   []string       `json:"trace"`
	Lint    []string       `json:"lint"`
	Targets []struct {
		Name    string `json:"name"`
		Enabled bool   `json:"enabled"`
		State   string `json:"state"`
	} `json:"targets"`
	Target    string `json:"target"`
	SetTarget string `json:"setTarget"`
	SetKey    string `json:"setKey"`
	Settings  []struct {
		Key    string `json:"key"`
		Value  string `json:"value"`
		Source string `json:"source"`
	} `json:"settings"`
	Settled bool   `json:"settled"`
	Toast   string `json:"toast"`
	Ignored int    `json:"ignored"`
	Undo    int    `json:"undo"`
	Redo    int    `json:"redo"`
	Writing bool   `json:"writing"`
	Hold    int    `json:"hold"`
}

func (b tab) gen() genState {
	b.t.Helper()
	var s genState
	require.NoError(b.t, json.Unmarshal([]byte(eval[string](b, `JSON.stringify(dfPage.generate.state)`)), &s))
	return s
}

// genSettled waits until Generate is idle: no read, write or reload in
// flight, and (in a writable tab) the dry run shown is the current
// snapshot's.
func (b tab) genSettled() {
	b.t.Helper()
	poll[bool](b, `dfPage.busy === 0 && dfPage.generate.state.settled && !dfPage.generate.state.writing && dfPage.generate.state.hold === 0 && !(dfPage.generate.state.ignored > 0)`, wait)
}

// gkeys presses keys one by one, waiting for Generate to settle after each.
func (b tab) gkeys(keys ...string) {
	b.t.Helper()
	for _, k := range keys {
		b.do(chromedp.KeyEvent(k))
		b.genSettled()
	}
}

// generateWS switches to Generate with g o and waits for its dry run.
func (b tab) generateWS() {
	b.t.Helper()
	// g is ignored while the page is busy (a reload after the example or
	// a write still landing under the parallel suite): wait for it to be
	// idle, press g o, and press again if it was ignored, a bounded few
	// times, as generated() does for w.
	for try := 0; ; try++ {
		poll[bool](b, `dfPage.busy === 0 && !dfPage.switching`, wait)
		eval[bool](b, `(() => { document.activeElement && document.activeElement.blur(); return true })()`)
		b.do(chromedp.KeyEvent("g"), chromedp.KeyEvent("o"))
		_, err := chromedp.Run(b.ctx, chromedp.Poll[bool](`dfPage.workspace === "generate"`, chromedp.WithPollingTimeout(2*time.Second), chromedp.WithPollingInterval(50*time.Millisecond)))
		if err == nil {
			break
		}
		if try == 3 {
			b.t.Fatalf("g o did not open Generate: workspace %q, busy %d", eval[string](b, `dfPage.workspace`), eval[int](b, `dfPage.busy`))
		}
	}
	b.genSettled()
}

// example makes a project from a template through the picker's New from
// example: one click on its Create, under name.
func (b tab) example(template, name string) {
	b.t.Helper()
	n := eval[int](b, `dfPage.entries.length`)
	b.do(chromedp.Click(chromedp.ID("project-button")))
	poll[bool](b, fmt.Sprintf(`!!document.querySelector("#example-list li[data-template='%s'] button")`, template), wait)
	b.do(chromedp.SetValue(chromedp.CSS(fmt.Sprintf(`#example-list li[data-template=%q] input`, template)), name))
	b.click(fmt.Sprintf(`#example-list li[data-template=%q] button`, template))
	poll[bool](b, fmt.Sprintf(`dfPage.entries.length === %d && dfPage.busy === 0`, n+1), wait)
	e := eval[string](b, fmt.Sprintf(`JSON.stringify(dfPage.entries[%d])`, n))
	require.Contains(b.t, e, `"line":"init `+name+` --template `+template+`"`)
	require.Contains(b.t, e, `"exit":0`)
	require.True(b.t, eval[bool](b, fmt.Sprintf(`dfPage.project === %q && dfPage.writable`, name)))
}

// downloads makes the browser save downloads into a new directory.
func (b tab) downloads() string {
	b.t.Helper()
	dir := b.t.TempDir()
	_, err := chromedp.CallBrowser(b.ctx, browser.SetDownloadBehavior, browser.SetDownloadBehaviorParams{
		Behavior: browser.SetDownloadBehaviorBehaviorAllow, DownloadPath: dir})
	require.NoError(b.t, err)
	return dir
}

// export runs Export .zip (specs: generated specs only) and returns the
// zip as the browser saved it into dir.
func (b tab) export(dir string, specs bool) []byte {
	b.t.Helper()
	eval[bool](b, `(() => { dfPage.lastExport = null; return true })()`)
	b.click("#export-button")
	b.dialog("Export")
	if specs != eval[bool](b, `document.getElementById("export-specs").checked`) {
		b.click("#export-specs")
	}
	b.click("#export-go")
	poll[bool](b, `!!dfPage.lastExport`, wait)
	name := eval[string](b, `dfPage.lastExport.name`)
	size := eval[int](b, `dfPage.lastExport.size`)
	p := filepath.Join(dir, name)
	deadline := time.Now().Add(wait)
	for {
		if st, err := os.Stat(p); err == nil && st.Size() == int64(size) {
			break
		}
		require.True(b.t, time.Now().Before(deadline), "the browser saved no %s (%d bytes) in %s", name, size, dir)
		time.Sleep(50 * time.Millisecond) // a file the browser writes: no page state to poll
	}
	data, err := os.ReadFile(p)
	require.NoError(b.t, err)
	require.NoError(b.t, os.Remove(p)) // the next export of the same name lands fresh
	return data
}

// importFile runs Import with the file at path into a new project name,
// and returns the import's reply.
func (b tab) importFile(path, name string) map[string]any {
	b.t.Helper()
	eval[bool](b, `(() => { dfPage.lastImport = null; return true })()`)
	b.click("#import-button")
	b.dialog("Import")
	b.do(chromedp.SetUploadFiles(chromedp.ID("import-file"), []string{path}), chromedp.SetValue(chromedp.ID("import-name"), name))
	b.click("#import-go")
	poll[bool](b, `!!dfPage.lastImport && dfPage.busy === 0`, wait)
	var r map[string]any
	require.NoError(b.t, json.Unmarshal([]byte(eval[string](b, `JSON.stringify(dfPage.lastImport)`)), &r))
	return r
}

// unzip writes a zip's files into a new directory.
func unzip(t *testing.T, data []byte) string {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	require.NoError(t, err)
	dir := t.TempDir()
	for _, f := range zr.File {
		require.False(t, strings.Contains(f.Name, ".."), f.Name)
		rc, err := f.Open()
		require.NoError(t, err)
		var b bytes.Buffer
		_, err = b.ReadFrom(rc)
		require.NoError(t, err)
		require.NoError(t, rc.Close())
		p := filepath.Join(dir, filepath.FromSlash(f.Name))
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, b.Bytes(), 0o644))
	}
	return dir
}

// nativeGen is the native CLI's gen all --dry-run envelope on dir.
type nativeGen struct {
	OK   bool `json:"ok"`
	Data struct {
		Files []struct {
			Path    string `json:"path"`
			Status  string `json:"status"`
			Added   int    `json:"added"`
			Removed int    `json:"removed"`
			Edited  bool   `json:"edited"`
			Diff    string `json:"diff"`
		} `json:"files"`
		Totals map[string]int `json:"totals"`
	} `json:"data"`
	Problems []struct {
		Code string `json:"code"`
	} `json:"problems"`
}

func (s session) nativeDry(t *testing.T, dir string) nativeGen {
	t.Helper()
	out, code := native(t, s.bin, s.env, dir, "gen", "all", "--dry-run", "--json")
	require.Equal(t, 0, code, out)
	var g nativeGen
	require.NoError(t, json.Unmarshal([]byte(out), &g))
	return g
}

// sameRun asserts the page's dry run is the native one's, file by file.
func sameRun(t *testing.T, st genState, g nativeGen) {
	t.Helper()
	require.Len(t, st.Files, len(g.Data.Files))
	for i, f := range g.Data.Files {
		assert.Equal(t, genFileState{f.Path, f.Status, f.Added, f.Removed, f.Edited}, st.Files[i])
	}
	assert.Equal(t, g.Data.Totals, st.Totals)
	var codes []string
	for _, p := range g.Problems {
		codes = append(codes, p.Code)
	}
	assert.Equal(t, codes, st.Lint)
}

// selectOutput clicks an output row and waits.
func (b tab) selectOutput(path string) {
	b.t.Helper()
	b.click(fmt.Sprintf(`#l-outputs [data-path=%q]`, path))
	b.genSettled()
	require.Equal(b.t, path, b.gen().Sel)
}

func TestBrowser_GenerateExit(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	dl := one.downloads()
	one.example("commerce", "checkout")
	one.generateWS()

	// Never generated: every file new, as the native CLI says of the same
	// files.
	st := one.gen()
	require.True(t, st.Current)
	require.Empty(t, st.Error)
	src := t.TempDir()
	writeFiles(t, src, one.files())
	sameRun(t, st, s.nativeDry(t, src))
	assert.Equal(t, "", st.Only)
	assert.NotEmpty(t, st.Stamp)
	for _, f := range st.Files {
		if f.Path != "gen/.manifest" {
			assert.Equal(t, "new", f.Status, f.Path)
		}
	}

	// Preview is the file the native CLI generates; Trace names the line's
	// source as gen trace does.
	gend := t.TempDir()
	writeFiles(t, gend, one.files())
	out, code := native(t, s.bin, s.env, gend, "gen", "all")
	require.Equal(t, 0, code, out)
	want, err := os.ReadFile(filepath.Join(gend, "gen", "openapi.yaml"))
	require.NoError(t, err)
	one.selectOutput("gen/openapi.yaml")
	one.gkeys("l")
	assert.Equal(t, "Preview", one.gen().Tab)
	assert.Equal(t, strings.TrimSuffix(string(want), "\n"), one.gen().Preview)
	one.gkeys("j", "j", "j", "j", "j")
	st = one.gen()
	require.Equal(t, 6, st.Line)
	one.gkeys("t")
	poll[bool](one, `dfPage.generate.state.trace.length > 0`, wait)
	st = one.gen()
	assert.Equal(t, "Trace", st.Tab)
	assert.Equal(t, "gen/openapi.yaml:6", st.TraceAt)
	tr, code := native(t, s.bin, s.env, gend, "gen", "trace", "gen/openapi.yaml:6", "--json")
	require.Equal(t, 0, code, tr)
	var trace struct {
		Data struct {
			Sources []struct {
				Label string `json:"label"`
			} `json:"sources"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(tr), &trace))
	var labels []string
	for _, x := range trace.Data.Sources {
		labels = append(labels, x.Label)
	}
	assert.Equal(t, labels, st.Trace)

	// w writes what the dry run showed; the run after it has nothing new.
	one.do(chromedp.KeyEvent("1")) // the toolbar keeps the focus off a button
	one.gkeys("w")
	poll[bool](one, `dfPage.generate.state.toast.startsWith("✓ Wrote")`, wait)
	one.genSettled()
	st = one.gen()
	assert.Equal(t, 0, st.Totals["new"]+st.Totals["changed"]+st.Totals["removed"])
	assert.Equal(t, 0, st.Undo, "generated files are not on the undo stack")
	assert.Contains(t, one.lastLine(), "domainforge gen all")
	for _, p := range []string{"gen/openapi.yaml", "gen/.manifest", "gen/schemas/Order.json"} {
		assert.Contains(t, one.files(), p)
	}
	assert.Equal(t, string(want), one.files()["gen/openapi.yaml"])

	// A model change: the Diff tab is the native diff, line for line.
	one.behind("object", "field", "add", "Ordering.Order", "note", "string")
	one.ping()
	one.generateWS()
	st = one.gen()
	src = t.TempDir()
	writeFiles(t, src, one.files())
	g := s.nativeDry(t, src)
	sameRun(t, st, g)
	one.selectOutput("gen/openapi.yaml")
	one.click("#g-tab-1")
	one.genSettled()
	assert.Equal(t, "Diff", one.gen().Tab)
	var nativeDiff string
	for _, f := range g.Data.Files {
		if f.Path == "gen/openapi.yaml" {
			nativeDiff = f.Diff
		}
	}
	lines := strings.Split(strings.TrimSuffix(nativeDiff, "\n"), "\n")
	require.Greater(t, len(lines), 3)
	var wantRows []string
	for _, l := range lines[2:] { // after --- and +++
		if !strings.HasPrefix(l, `\`) {
			wantRows = append(wantRows, l)
		}
	}
	assert.Equal(t, wantRows, one.gen().Diff)
	// J goes to the next hunk.
	one.gkeys("3", "J")
	assert.True(t, strings.HasPrefix(one.gen().Diff[one.gen().Row], "@@"), "on a hunk header")
	one.gkeys("1", "w")
	poll[bool](one, `dfPage.generate.state.toast.startsWith("✓ Wrote")`, wait)
	one.genSettled()

	// Export: the zip, unzipped, validates natively and generates nothing new.
	data := one.export(dl, false)
	dir := unzip(t, data)
	out, code = native(t, s.bin, s.env, dir, "validate", "--json")
	assert.Equal(t, 0, code, out)
	g = s.nativeDry(t, dir)
	assert.Equal(t, 0, g.Data.Totals["new"]+g.Data.Totals["changed"]+g.Data.Totals["removed"]+g.Data.Totals["stale"], "%+v", g.Data.Totals)
	assert.Equal(t, data, one.export(dl, false), "the same project exports to the same bytes")

	// Specs only: gen/ and the manifest.
	specs := one.export(dl, true)
	zr, err := zip.NewReader(bytes.NewReader(specs), int64(len(specs)))
	require.NoError(t, err)
	for _, f := range zr.File {
		assert.True(t, strings.HasPrefix(f.Name, "gen/"), f.Name)
	}

	// Import the export as a new project: it opens, and exports to the
	// same bytes.
	zipPath := filepath.Join(t.TempDir(), "checkout.zip")
	require.NoError(t, os.WriteFile(zipPath, data, 0o644))
	r := one.importFile(zipPath, "copy")
	require.Equal(t, true, r["ok"], "%v", r)
	poll[bool](one, `dfPage.project === "copy" && dfPage.writable && dfPage.busy === 0`, wait)
	assert.Equal(t, data, one.export(dl, false), "export, import, export: the same bytes")
	assert.Equal(t, "0", strings.TrimPrefix(eval[string](one, `document.getElementById("errors").textContent`), "✖ "))
}
