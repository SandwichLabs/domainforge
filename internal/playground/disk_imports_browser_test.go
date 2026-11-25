//go:build browser

package playground

// Imports of a disk project (REQ-053 slice C; docs/playground.md, Disk
// projects): serve resolves them under the serving user's import_roots
// (DOMAINFORGE_IMPORT_ROOTS here), the page shows the real status, the
// imported terms in Domain's Language panel, and an outside edit to the
// import reloads the page with the pin drift shown.

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBrowser_DiskImports(t *testing.T) {
	t.Parallel()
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
	base, token, ok := strings.Cut(served, "#t=")
	require.True(t, ok, served)
	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.ExecPath(chrome(t)),
		chromedp.UserDataDir(filepath.Join(tmp, "chrome")),
		chromedp.WindowSize(1360, 1000),
	)
	actx, cancel := chromedp.NewExecAllocator(context.Background(), opts...)
	t.Cleanup(cancel)
	s := diskSession{session: session{tmp: tmp, home: home, url: served, bin: bin, env: env, actx: actx}, base: base, token: token, dirs: []string{condo}}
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
	assert.NotContains(t, pb, root, "no server path")

	// Domain's Language panel: the imported term, marked, not a row.
	b.domain()
	poll[bool](b, `!document.getElementById("x-terms").hidden && dfPage.busy === 0`, wait)
	xt := eval[string](b, `document.getElementById("x-terms").textContent`)
	assert.Contains(t, xt, "⇲ RLTO")
	assert.Contains(t, xt, "Tenant")
	assert.Zero(t, eval[int](b, `document.querySelectorAll("#l-terms [data-term]").length`), "imported terms are not rows of the local list")
	// The field's type into RLTO resolves: validate finds no unknown type.
	out := b.run("validate --json").Stdout
	assert.NotContains(t, out, "import.unavailable")
	assert.NotContains(t, out, "model.unknown_type")

	// An outside edit to the import (not to the project): focus reloads
	// the page, and the import shows its pin drift.
	gen := b.snapGen()
	cli(rlto, "term", "add", "Landlord", "--definition", "One who lets.")
	b.focusWindow()
	poll[bool](b, fmt.Sprintf(`dfPage.session.S.gen > %d && dfPage.busy === 0`, gen), 20*time.Second)
	assert.GreaterOrEqual(t, b.stamps().Notices, 1, "changed on disk; reloaded")
	poll[bool](b, `document.getElementById("x-terms").textContent.includes("Landlord") && dfPage.busy === 0`, wait)
	b.projectsWS()
	b.pTab("Imports")
	poll[bool](b, `(() => { const i = dfPage.projectsWS.state.imports; return !!i && i.list.length === 1 && i.list[0].status === "changed" && dfPage.busy === 0 })()`, wait)
	assert.Contains(t, b.pBody(), "changed (pin drift)")
	warn := b.run("validate --json").Stdout
	assert.Contains(t, warn, "import.changed")
}
