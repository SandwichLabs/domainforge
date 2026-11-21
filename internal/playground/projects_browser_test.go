//go:build browser

package playground

import (
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/chromedp/chromedp/kb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The Projects workspace's journey by keys and clicks: a blank project
// and one from an example, open, Settings edited (one write, undone, its
// line replayed natively), duplicate (the copy is native project
// duplicate's, with new identities; the source unchanged to the byte),
// rename of the open project and of another, delete with the typed name,
// export from Projects.
func TestBrowser_ProjectsJourney(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	b := s.tab(t, nil)
	b.projectsWS()
	assert.Contains(t, b.pBody(), "No projects in this browser yet")

	// n: a blank project; a bad name and a taken one are refused inline.
	b.press("n")
	b.dialog("New project")
	b.fill(map[string]string{"name": "Bad Name"})
	assert.Contains(t, b.formError(), "lower case")
	b.fill(map[string]string{"name": "blank"})
	b.closed()
	b.pjSettled()
	assert.Equal(t, "blank", eval[string](b, `dfPage.project`))
	assert.Contains(t, b.lastLine(), "init blank")
	b.projectsWS()
	b.press("n")
	b.dialog("New project")
	b.fill(map[string]string{"name": "blank"})
	assert.Contains(t, b.formError(), "exists already")
	b.escForm()

	// 2, j to the commerce example, enter: from example.
	b.pkeys("2")
	for b.pj().Example != "commerce" {
		b.pkeys("j")
	}
	assert.Contains(t, b.pBody(), "--template commerce")
	b.press(kb.Enter)
	b.dialog("New from example")
	assert.Equal(t, "checkout", eval[string](b, `document.querySelector("dialog[open] [name=name]").value`))
	b.fill(map[string]string{"name": "shop"})
	b.closed()
	b.pjSettled()
	assert.Equal(t, "shop", eval[string](b, `dfPage.project`))
	assert.Contains(t, b.lastLine(), "init shop --template commerce")

	// Open blank again (o on its row), then shop with enter.
	b.projectsWS()
	assert.Equal(t, []string{"blank", "shop"}, b.pj().Projects)
	b.pick("blank")
	b.pkeys("o")
	assert.Equal(t, "blank", eval[string](b, `dfPage.project`))
	b.projectsWS()
	b.pick("shop")
	b.pkeys(kb.Enter)
	assert.Equal(t, "shop", eval[string](b, `dfPage.project`))
	b.projectsWS()

	// Overview of the open project: the snapshot's counts and project show.
	b.pick("shop")
	body := b.pBody()
	assert.Contains(t, body, "Contexts2")
	assert.Contains(t, body, "Objects11")
	assert.Contains(t, body, "openapi on")
	// Of another project: its directory only.
	b.pick("blank")
	st := b.pj()
	require.NotNil(t, st.Info)
	assert.True(t, st.Info.YAML)
	assert.Greater(t, st.Info.Files, 0)
	assert.False(t, st.Info.Held)
	assert.Contains(t, b.pBody(), "Last opened")
	// Files of another project, and the Settings tab says to open it.
	b.pTab("Files")
	assert.Contains(t, b.pj().Files, "domainforge.yaml")
	b.pTab("Settings")
	assert.Contains(t, b.pBody(), "open blank first")

	// Settings of the open project: one project edit, undone, replayed.
	b.pick("shop")
	b.pTab("Settings")
	before := b.files()
	b.press("e")
	b.dialog("Settings of shop")
	n := b.actions()
	b.fill(map[string]string{"name": "Shop Two", "namespace": "com.example.shoptwo"})
	b.closed()
	b.pjSettled()
	require.Equal(t, n+1, b.actions(), "one write")
	line := b.lastLine()
	assert.Equal(t, "domainforge project edit --name 'Shop Two' --namespace com.example.shoptwo", line)
	after := b.files()
	assert.Contains(t, b.pBody(), "Shop Two")
	dir := t.TempDir()
	writeFiles(t, dir, before)
	argv := parseLine(t, line)
	out, code := native(t, s.bin, s.env, dir, append(argv, "--json")...)
	require.Equal(t, 0, code, out)
	assert.Equal(t, after, localFiles(t, dir), "the line replays natively to the same files")
	b.pkeys("u")
	assert.Equal(t, before, b.files(), "undone")
	b.pkeys("U")
	assert.Equal(t, after, b.files(), "redone")

	// Duplicate shop (open) as shop-copy: native project duplicate's copy.
	src := b.opfsRaw("shop")
	srcFiles := b.files()
	b.pick("shop")
	b.press("D")
	b.dialog("Duplicate shop")
	assert.Equal(t, "shop-copy", eval[string](b, `document.querySelector("dialog[open] [name=dest]").value`))
	b.fill(map[string]string{"name": "Shop Copy"})
	b.closed()
	b.pjSettled()
	assert.Equal(t, "domainforge project duplicate /projects/shop /projects/shop-copy --name 'Shop Copy'", b.lastLine())
	assert.Equal(t, src, b.opfsRaw("shop"), "the source is byte-identical")
	assert.Equal(t, "shop-copy", b.pj().Sel, "the copy is selected")
	assert.Equal(t, "shop", eval[string](b, `dfPage.project`), "the open project stays open")
	nsrc := filepath.Join(t.TempDir(), "src")
	writeFiles(t, nsrc, srcFiles)
	ndst := filepath.Join(t.TempDir(), "dst")
	out, code = native(t, s.bin, s.env, filepath.Dir(nsrc), "project", "duplicate", nsrc, ndst, "--name", "Shop Copy", "--json")
	require.Equal(t, 0, code, out)
	wantExport, code := native(t, s.bin, s.env, ndst, "export", "--json")
	require.Equal(t, 0, code)
	b.pkeys("o")
	require.Equal(t, "shop-copy", eval[string](b, `dfPage.project`))
	copyFiles := b.files()
	gotExport := b.run("export --json")
	ok(t, gotExport)
	assert.Equal(t, exportJSON(t, wantExport), exportJSON(t, gotExport.Stdout), "the copy is native project duplicate's")
	cdir := t.TempDir()
	writeFiles(t, cdir, copyFiles)
	out, code = native(t, s.bin, s.env, cdir, "validate", "--json")
	assert.Equal(t, 0, code, out)
	assert.Empty(t, sharedFragments(srcFiles, copyFiles), "new identities")
	_, ok := copyFiles["gen/.manifest"]
	assert.False(t, ok, "no generated files")

	// Rename the open project (shop-copy → copy2): it reopens under the
	// new name, the old directory is gone; a taken name is refused.
	b.projectsWS()
	b.pick("shop-copy")
	b.press("r")
	b.dialog("Rename shop-copy")
	b.fill(map[string]string{"to": "blank"})
	assert.Contains(t, b.formError(), "exists already")
	b.fill(map[string]string{"to": "copy2"})
	b.closed()
	b.pjSettled()
	assert.Equal(t, "copy2", eval[string](b, `dfPage.project`))
	assert.True(t, eval[bool](b, `dfPage.writable`))
	assert.Equal(t, []string{"blank", "copy2", "shop"}, b.opfsList())
	assert.Equal(t, copyFiles, b.files(), "every file moved")
	assert.Equal(t, "copy2", b.pj().Sel)
	// Rename another project (blank → empty1).
	b.pick("blank")
	blankRaw := b.opfsRaw("blank")
	b.press("r")
	b.dialog("Rename blank")
	b.fill(map[string]string{"to": "empty1"})
	b.closed()
	b.pjSettled()
	assert.Equal(t, []string{"copy2", "empty1", "shop"}, b.opfsList())
	assert.Equal(t, blankRaw, b.opfsRaw("empty1"), "the bytes moved")
	assert.Equal(t, "copy2", eval[string](b, `dfPage.project`), "the open project stays")

	// Export from Projects: another project's zip, without opening it.
	dl := b.downloads()
	b.pick("shop")
	eval[bool](b, `(() => { dfPage.lastExport = null; return true })()`)
	b.press("x")
	b.dialog("Export shop.zip")
	b.click("#export-go")
	zipDir := unzip(t, b.saved(dl))
	assert.Equal(t, "shop.zip", eval[string](b, `dfPage.lastExport.name`))
	assert.Equal(t, after, localFiles(t, zipDir), "shop's files, not the open project's")
	assert.Equal(t, "copy2", eval[string](b, `dfPage.project`))

	// Delete: the name must be typed; the open project too.
	b.pick("empty1")
	b.press("d")
	b.dialog("Delete empty1")
	b.fill(map[string]string{"confirm": "empty"})
	assert.Contains(t, b.formError(), "exactly")
	b.fill(map[string]string{"confirm": "empty1"})
	b.closed()
	b.pjSettled()
	assert.Equal(t, []string{"copy2", "shop"}, b.opfsList())
	b.pick("copy2")
	b.press("d")
	b.dialog("Delete copy2")
	b.fill(map[string]string{"confirm": "copy2"})
	b.closed()
	b.pjSettled()
	assert.Equal(t, "", eval[string](b, `dfPage.project`))
	assert.Equal(t, []string{"shop"}, b.pj().Projects)
	assert.Equal(t, "shop", b.pj().Sel, "the row that took its place")

	// With no project open the verbs still work: a duplicate core refuses
	// (a name over 128 bytes) leaves nothing; a good one makes the copy.
	shopRaw := b.opfsRaw("shop")
	b.press("D")
	b.dialog("Duplicate shop")
	b.fill(map[string]string{"dest": "long", "name": strings.Repeat("x", 200)})
	assert.NotEmpty(t, b.formError(), "refused")
	b.escForm()
	b.pjSettled()
	assert.Equal(t, []string{"shop"}, b.opfsList(), "no copy left behind")
	b.press("D")
	b.dialog("Duplicate shop")
	b.fill(map[string]string{"dest": "shop-2"})
	b.closed()
	b.pjSettled()
	assert.Equal(t, []string{"shop", "shop-2"}, b.opfsList())
	assert.Equal(t, shopRaw, b.opfsRaw("shop"))
	assert.Equal(t, "", eval[string](b, `dfPage.project`))

	// The page cannot hand the bridge other directories: only the worker's
	// duplicate does.
	res := eval[int](b, `dfPage.send("run", {argv: ["validate", "--project", "/projects/shop", "--json"], others: {"/projects/shop": true}}).then(r => r.exit)`)
	assert.NotEqual(t, 0, res)

	// Every CLI form the palette shows reads back as a command.
	b.press(":")
	b.dialog("")
	for _, l := range b.paletteLines() {
		parseLine(t, l)
	}
	b.escForm()
}

// sharedFragments are the meta URI fragments two projects' files share.
func sharedFragments(a, b map[string]string) []string {
	re := regexp.MustCompile(`#([0-9A-Z]{26})`)
	seen := map[string]bool{}
	for _, c := range a {
		for _, m := range re.FindAllStringSubmatch(c, -1) {
			seen[m[1]] = true
		}
	}
	var out []string
	for _, c := range b {
		for _, m := range re.FindAllStringSubmatch(c, -1) {
			if seen[m[1]] {
				out = append(out, m[1])
				seen[m[1]] = false
			}
		}
	}
	return out
}
