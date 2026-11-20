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
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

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
