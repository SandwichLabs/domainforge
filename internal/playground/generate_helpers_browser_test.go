//go:build browser

package playground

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
	Check   struct {
		Running bool           `json:"running"`
		Checks  int            `json:"checks"`
		Stopped string         `json:"stopped"`
		Gen     int            `json:"gen"`
		Passed  bool           `json:"passed"`
		Error   string         `json:"error"`
		Totals  map[string]int `json:"totals"`
		Rows    []struct {
			Module  string `json:"module"`
			Name    string `json:"name"`
			Expect  string `json:"expect"`
			Verdict string `json:"verdict"`
			States  int    `json:"states"`
			Depth   int    `json:"depth"`
			Trust   string `json:"trust"`
		} `json:"rows"`
		Row   int      `json:"row"`
		Trace []string `json:"trace"`
	} `json:"check"`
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
	return b.saved(dir)
}

// saved is the zip the last export handed the browser, as it saved it
// into dir.
func (b tab) saved(dir string) []byte {
	b.t.Helper()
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

// generated makes the checkout example, generates it with w and leaves
// Generate settled on an up-to-date run.
func (b tab) generated(name string) {
	b.t.Helper()
	b.example("commerce", name)
	b.generateWS()
	b.gkeys("1")
	// Under the parallel suite the first dry run can still be landing when
	// w is pressed: w is then ignored ("the run is updating"). Press it
	// again once settled; any other toast is a failure.
	for try := 0; ; try++ {
		b.gkeys("w")
		toast := eval[string](b, `dfPage.generate.state.toast || ""`)
		if strings.HasPrefix(toast, "✓ Wrote") {
			break
		}
		if try == 2 || !strings.Contains(toast, "updating") {
			b.t.Fatalf("w did not write: toast %q, state %+v", toast, b.gen())
		}
	}
	b.genSettled()
	st := b.gen()
	require.Equal(b.t, 0, st.Totals["new"]+st.Totals["changed"])
}
