//go:build browser

package playground

// Imports of a disk project (REQ-053 slice C; docs/playground.md, Disk
// projects): serve resolves them under the serving user's import_roots
// (DOMAINFORGE_IMPORT_ROOTS here), the page shows the real status, the
// imported terms in Domain's Language panel, and an outside edit to the
// import reloads the page with the pin drift shown.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/store"
)

// fedSession is condo (served) importing rlto (not served) under one
// import root, behind the files proxy.
type fedSession struct {
	diskSession
	root, condo, rlto string
	direct            string // serve's own URL (the proxy's target)
	cli               func(dir string, args ...string)
}

func newFedSession(t *testing.T) fedSession {
	t.Helper()
	if runtime.GOOS != "linux" && os.Getenv("DOMAINFORGE_CHROME") == "" {
		t.Skip("set DOMAINFORGE_CHROME to run the browser test here")
	}
	bin, assets := build(t)
	tmp := t.TempDir()
	root, err := filepath.EvalSymlinks(tmp)
	require.NoError(t, err)
	home := filepath.Join(root, "home")
	disk := filepath.Join(root, "disk")
	env := append(isolated(t, home), "DOMAINFORGE_IMPORT_ROOTS="+disk)
	condo, rlto := filepath.Join(disk, "condo"), filepath.Join(disk, "rlto")
	for _, d := range []string{condo, rlto} {
		require.NoError(t, os.MkdirAll(d, 0o755))
	}
	cli := func(dir string, args ...string) {
		t.Helper()
		out, code := native(t, bin, env, dir, args...)
		require.Equal(t, 0, code, "%v: %s", args, out)
	}
	for _, a := range [][]string{
		{"init", "RLTO", "--namespace", "gov.chicago.rlto"},
		{"context", "add", "Leasing"},
		{"object", "add", "Leasing.Money", "--kind", "value_object"},
		{"object", "field", "add", "Leasing.Money", "amount", "integer", "--required"},
		{"term", "add", "Tenant", "--definition", "One who rents."},
	} {
		cli(rlto, a...)
	}
	for _, a := range [][]string{
		{"init", "Condo", "--namespace", "gov.chicago.condo"},
		{"context", "add", "Units"},
		{"object", "add", "Units.Unit", "--kind", "aggregate"},
		{"object", "field", "add", "Units.Unit", "id", "uuid", "--identity"},
		{"import", "add", "RLTO", "--path", "../rlto", "--namespace", "gov.chicago.rlto"},
		{"object", "field", "add", "Units.Unit", "rent", "RLTO:Leasing.Money", "--required"},
		{"import", "pin", "RLTO"},
	} {
		cli(condo, a...)
	}
	served := serve(t, bin, assets, env, "--project", condo)
	direct, token, ok := strings.Cut(served, "#t=")
	require.True(t, ok, served)
	proxy, base := newFilesProxy(t, direct)
	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.ExecPath(chrome(t)),
		chromedp.UserDataDir(filepath.Join(tmp, "chrome")),
		chromedp.WindowSize(1360, 1000),
	)
	actx, cancel := chromedp.NewExecAllocator(context.Background(), opts...)
	t.Cleanup(cancel)
	s := diskSession{session: session{tmp: tmp, home: home, url: base + "#t=" + token, bin: bin, env: env, actx: actx}, base: base, token: token, dirs: []string{condo}, proxy: proxy}
	return fedSession{diskSession: s, root: root, condo: condo, rlto: rlto, direct: direct, cli: cli}
}

func TestBrowser_DiskImports(t *testing.T) {
	t.Parallel()
	s := newFedSession(t)
	b := s.open(t, nil, "?dftest", true)
	key := b.diskKey("Condo")
	b.openDisk(key)

	// Projects › Imports: ok, its terms; only the entry's path shown.
	b.pTab("Imports")
	poll[bool](b, `(() => { const i = dfPage.projectsWS.state.imports; return !!i && i.list.length === 1 && dfPage.busy === 0 })()`, wait)
	im := b.importsShown()
	require.NotNil(t, im)
	assert.Equal(t, "ok", im.List[0].Status, "%+v", im.List[0])
	assert.Equal(t, "../rlto", im.List[0].Path)
	pb := b.pBody()
	assert.Contains(t, pb, "Tenant")
	assert.NotContains(t, pb, s.root, "no server path")

	// Domain's Language panel: the imported term, marked, not a row.
	b.domain()
	poll[bool](b, `!document.getElementById("x-terms").hidden && dfPage.busy === 0`, wait)
	xt := eval[string](b, `document.getElementById("x-terms").textContent`)
	assert.Contains(t, xt, "⇲ RLTO")
	assert.Contains(t, xt, "Tenant")
	assert.Zero(t, eval[int](b, `document.querySelectorAll("#l-terms [data-term]").length`), "imported terms are not rows of the local list")
	// One import list for the snapshot: the Imports tab's read is the
	// Language panel's too (the session's).
	assert.Equal(t, 1, eval[int](b, `dfPage.domain.state.imported.reads`), "one import list per snapshot")
	// Simplified: the Language entry counts the imported terms too, and
	// they are read-only cards, not a bulleted list.
	b.size(390, 844, "simple")
	poll[bool](b, `document.getElementById("d-to-terms").textContent.includes("imported")`, wait)
	n := eval[int](b, `dfPage.domain.state.imported.count`)
	require.Positive(t, n)
	assert.Equal(t, fmt.Sprintf("Language · %d + %d imported", eval[int](b, `dfPage.session.S.snap.doc.glossary.length`), n), eval[string](b, `document.getElementById("d-to-terms").textContent`))
	assert.Equal(t, "none", eval[string](b, `getComputedStyle(document.getElementById("x-terms")).listStyleType`))
	assert.Equal(t, "56px", eval[string](b, `getComputedStyle(document.querySelector("#x-terms .imported-term")).minHeight`), "a card beside the terms' 56 px ones")
	b.size(1360, 1000, "advanced")
	assert.Equal(t, 1, eval[int](b, `dfPage.domain.state.imported.reads`), "a layout change asks nothing")
	// The field's type into RLTO resolves: validate finds no unknown type.
	out := b.run("validate --json").Stdout
	assert.NotContains(t, out, "import.unavailable")
	assert.NotContains(t, out, "model.unknown_type")

	// Nothing changed on disk: focus checks the stamp (the project's and
	// the import's lines) and reloads nothing.
	ds := eval[string](b, `dfPage.session.S.snap.diskStamp`)
	require.Contains(t, ds, "\n../rlto\t", "the snapshot's stamp carries the import's")
	b.focusWindow()
	b.focusWindow()
	assert.Zero(t, b.stamps().Reloads, "no edit, no reload")
	assert.Zero(t, b.stamps().Notices)

	// The page's stamp check builds its import lines as Go does
	// (store.HTTPImports.Stamps): at most model.MaxImports of them, in
	// code point order (an astral character after U+E000–U+FFFF, where
	// JavaScript's < puts it before), so a run that read more imports, or
	// such paths, does not reload on every focus.
	paths := []string{"../a\uE000", "../a\U0001F600", "../a\uFFFD", "../aa", "../a\U00010000", "../a\u00e9", "../rlto"}
	for i := len(paths); i < 70; i++ {
		paths = append(paths, "../n"+strconv.Itoa(i))
	}
	pj, err := json.Marshal(paths)
	require.NoError(t, err)
	js := eval[string](b, fmt.Sprintf(`dfPage.bridge.send("stamp", {project: %q, imports: %s}).then((r) => r.ok ? r.stamp : "failed: " + r.error)`, key, pj))
	first, jsLines, ok := strings.Cut(js, "\n")
	require.True(t, ok, js)
	h := &store.HTTPImports{Base: strings.TrimSuffix(s.direct, "/") + "/api/files", Token: s.token}
	for _, p := range paths {
		_, _ = h.Open(store.DiskPrefix+strings.TrimPrefix(key, "disk:"), p)
	}
	assert.Equal(t, h.Stamps(), "\n"+jsLines, "the page's import lines are Go's")
	var order []string
	for _, l := range strings.Split(jsLines, "\n")[:6] {
		order = append(order, strings.Split(l, "\t")[0])
	}
	assert.Equal(t, []string{"../aa", "../a\u00e9", "../a\uE000", "../a\uFFFD", "../a\U00010000", "../a\U0001F600"}, order, "code point order")
	eval[bool](b, fmt.Sprintf(`(() => { dfPage.session.S.snap.diskStamp = %q; return true })()`, first+h.Stamps()))
	b.focusWindow()
	assert.Zero(t, b.stamps().Reloads, "a run's 70 imports' stamp is the page's")
	// Back to the snapshot's own stamp (its run read ../rlto only).
	eval[bool](b, fmt.Sprintf(`(() => { dfPage.session.S.snap.diskStamp = %q; return true })()`, ds))

	// An outside edit to the import (not to the project): focus reloads
	// the page, and the import shows its pin drift.
	gen := b.snapGen()
	s.cli(s.rlto, "term", "add", "Landlord", "--definition", "One who lets.")
	b.focusWindow()
	poll[bool](b, fmt.Sprintf(`dfPage.session.S.gen > %d && dfPage.busy === 0`, gen), 20*time.Second)
	assert.GreaterOrEqual(t, b.stamps().Notices, 1, "changed on disk; reloaded")
	poll[bool](b, `document.getElementById("x-terms").textContent.includes("Landlord") && dfPage.busy === 0`, wait)
	b.projectsWS()
	b.pTab("Imports")
	poll[bool](b, `(() => { const i = dfPage.projectsWS.state.imports; return !!i && i.list.length === 1 && i.list[0].status === "changed" && dfPage.busy === 0 })()`, wait)
	assert.Contains(t, b.pBody(), "changed (pin drift)")
	// The header counts validate's report: the stale pin is a warning
	// there, never the gate's error.
	assert.True(t, eval[bool](b, `dfPage.session.S.snap.problems.some((p) => p.code === "import.changed" && p.severity === "warning")`), "the snapshot holds the stale pin as a warning")
	assert.False(t, eval[bool](b, `dfPage.session.S.snap.problems.some((p) => p.code === "import.changed" && p.severity === "error")`))
	warn := b.run("validate --json").Stdout
	assert.Contains(t, warn, "import.changed")
}

// One import list per snapshot for both readers (Projects' Imports tab
// and Domain's imported terms), held across a change on disk: the held
// reply, asked for the snapshot before, installs nothing; the snapshot
// after reads once, and both readers show its list.
func TestBrowser_DiskImportsOneHeldRead(t *testing.T) {
	t.Parallel()
	s := newFedSession(t)
	b := s.open(t, nil, "?dftest", true)
	key := b.diskKey("Condo")
	b.openDisk(key)
	b.domain()
	poll[bool](b, `!document.getElementById("x-terms").hidden && dfPage.busy === 0`, wait)
	b.projectsWS()
	b.pTab("Imports")
	reads := eval[int](b, `dfPage.domain.state.imported.reads`)
	require.Equal(t, 1, reads, "the Imports tab shows the Language panel's list: one read")
	g0 := b.snapGen()
	reading := func() int { return eval[int](b, `dfPage.projectsWS.state.importsReading`) }

	// A change on disk; its snapshot's list is held.
	b.hold()
	editOutside(t, s.condo, "domainforge.yaml", "name: Condo", "name: Condo2")
	eval[bool](b, `(() => { window.dispatchEvent(new Event("focus")); return true })()`)
	for try := 0; try < 200 && !(reading() != 0 && b.snapGen() > g0); try++ {
		b.releaseWhere(`(d) => true`)
		eval[bool](b, `new Promise((r) => setTimeout(() => r(true), 25))`)
	}
	first := reading()
	require.NotZero(t, first, "the snapshot after asked")
	g1 := b.snapGen()
	// Another change while that list is held: the snapshot moves again.
	editOutside(t, s.condo, "domainforge.yaml", "name: Condo2", "name: Condo3")
	eval[bool](b, `(() => { window.dispatchEvent(new Event("focus")); return true })()`)
	for try := 0; try < 200 && !(reading() != 0 && reading() != first && b.snapGen() > g1); try++ {
		b.releaseWhere(fmt.Sprintf(`(d) => d.id !== %d`, first))
		eval[bool](b, `new Promise((r) => setTimeout(() => r(true), 25))`)
	}
	require.NotEqual(t, first, reading(), "the newest snapshot asked again")
	b.releaseWhere(fmt.Sprintf(`(d) => d.id === %d`, first))
	im := b.importsShown()
	require.NotNil(t, im)
	assert.Equal(t, g0, im.Gen, "the held reply installed nothing: the list shown is still the first snapshot's")
	b.release()
	b.pjSettled()
	im = b.importsShown()
	require.NotNil(t, im)
	assert.Equal(t, b.snapGen(), im.Gen, "the current snapshot's list")
	assert.Equal(t, reads+2, eval[int](b, `dfPage.domain.state.imported.reads`), "one read per snapshot, for both readers")
	b.domain()
	poll[bool](b, `document.getElementById("x-terms").textContent.includes("Tenant") && dfPage.busy === 0`, wait)
	assert.Equal(t, b.snapGen(), eval[int](b, `dfPage.domain.state.imported.gen`))
	assert.Equal(t, reads+2, eval[int](b, `dfPage.domain.state.imported.reads`), "Domain asks nothing more")
}

// An import list for the Language panel that fails (here its run's tree:
// serve answers files.busy) installs its error for its snapshot and shows
// it; it is not asked again off its own render (no loop), only for a new
// snapshot, which reads the terms once serve answers again.
func TestBrowser_DiskImportsFailedListNotRetried(t *testing.T) {
	t.Parallel()
	s := newFedSession(t)
	b := s.open(t, nil, "?dftest", true)
	key := b.diskKey("Condo")
	// The Language panel's read is held before it starts; then every tree
	// serve is asked for fails.
	b.arm("run.held:import list")
	b.projectsWS()
	b.pkeys("3")
	sel := fmt.Sprintf(`#l-disk li[data-disk=%q]`, key)
	poll[bool](b, fmt.Sprintf(`!!document.querySelector(%q)`, sel), wait)
	b.click(sel)
	b.pjSettled()
	b.do(chromedp.KeyEvent("o")) // not pkeys: the held read keeps the page busy
	b.await("run.held:import list")
	s.proxy.answer("/tree", -1, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Domainforge-Exit", "5")
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"ok":false,"data":null,"problems":[{"code":"files.busy","severity":"error","message":"another command (another tab or browser) is writing this project","hint":"run the command again"}],"next":[]}`))
	})
	reads := eval[int](b, `dfPage.domain.state.imported.reads`)
	require.Equal(t, 1, reads)
	b.resume("run.held:import list")
	poll[bool](b, `(() => { const i = dfPage.domain.state.imported; return i.reads > 1 || (i.error !== "" && !i.reading) })()`, wait)
	// Worker round trips, then renders (the workspaces shown) ask nothing
	// more.
	for range 3 {
		eval[bool](b, `dfPage.send("testRunning").then(() => true)`)
	}
	require.Equal(t, reads, eval[int](b, `dfPage.domain.state.imported.reads`), "a failed read is not asked again off its own render")
	b.domain()
	b.projectsWS()
	b.domain()
	assert.Equal(t, reads, eval[int](b, `dfPage.domain.state.imported.reads`), "a failed read is not asked again for its snapshot")
	xt := eval[string](b, `document.getElementById("x-terms").textContent`)
	assert.Contains(t, xt, "Imported terms could not be read")
	assert.Contains(t, xt, "another command")
	assert.False(t, eval[bool](b, `document.getElementById("x-terms").hidden`))

	// serve answers again; a new snapshot (an outside edit, focus) reads
	// the terms once.
	s.proxy.clear()
	gen := b.snapGen()
	editOutside(t, s.condo, "domainforge.yaml", "name: Condo", "name: Condo2")
	b.focusWindow()
	poll[bool](b, fmt.Sprintf(`dfPage.session.S.gen > %d && dfPage.busy === 0 && !dfPage.domain.state.imported.reading`, gen), 20*time.Second)
	poll[bool](b, `document.getElementById("x-terms").textContent.includes("Tenant") && dfPage.busy === 0`, wait)
	assert.Equal(t, reads+1, eval[int](b, `dfPage.domain.state.imported.reads`))
}
