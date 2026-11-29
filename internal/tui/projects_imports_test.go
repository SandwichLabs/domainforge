//go:build !js

package tui

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/store"
)

// withImportRoot allows imports beside the project (the test's own temp
// tree, where the tests put the imported project, ../rlto), as
// import_roots would.
func withImportRoot(o *Options) {
	root, err := filepath.EvalSymlinks(filepath.Dir(o.Dir))
	dir, err2 := filepath.EvalSymlinks(o.Dir)
	if err == nil && err2 == nil {
		o.Deps.Imports, o.Deps.ProjectDir = store.NewImports([]string{root}), dir
	}
}

// importsHarness is checkout importing ../rlto (loads), ../../far
// (outside import_roots) and ../gone (missing); Units of checkout
// embed RLTO's Money and link its REQ-001.
func importsHarness(t *testing.T, w, hh int, opts ...opt) *harness {
	t.Helper()
	h := newHarness(t, "checkout", w, hh, opts...)
	rlto := filepath.Join(filepath.Dir(h.dir), "rlto")
	require.NoError(t, os.MkdirAll(filepath.Join(rlto, "contexts", "leasing", "objects"), 0o755))
	for name, data := range map[string]string{
		"domainforge.yaml":                        "project: {name: RLTO, namespace: gov.rlto}\n",
		"contexts/leasing/context.yaml":           "name: Leasing\n",
		"contexts/leasing/objects/money.yaml":     "name: Money\nkind: value_object\nfields:\n  - name: amount\n    type: integer\n",
		"contexts/leasing/objects/agreement.yaml": "name: Agreement\nkind: aggregate\nfields:\n  - name: id\n    type: uuid\n    identity: true\n",
		"requirements.yaml":                       "requirements:\n  - id: REQ-001\n    title: Rent is paid\n    status: accepted\n",
		"glossary.yaml":                           "terms:\n  - name: Tenant\n    definition: One who rents.\n  - name: Landlord\n    definition: \"One who lets.\\u001b[31m\"\n",
	} {
		require.NoError(t, os.WriteFile(filepath.Join(rlto, filepath.FromSlash(name)), []byte(data), 0o644))
	}
	ctx, d := context.Background(), h.m.o.Deps
	for _, in := range []core.ImportAddIn{
		{Name: "RLTO", Path: "../rlto", Namespace: "gov.rlto"},
		{Name: "Far", Path: "../../far", Namespace: "gov.far"},
		{Name: "Gone", Path: "../gone", Namespace: "gov.gone"},
	} {
		_, err := core.ImportAdd().Run(ctx, d, in)
		require.NoError(t, err, in.Name)
	}
	if d.Imports != nil {
		_, err := core.ObjectFieldAdd().Run(ctx, d, core.FieldAddIn{Object: "Ordering.Order", Name: "rent", Type: "RLTO:Leasing.Money"})
		require.NoError(t, err)
		_, err = core.ObjectFieldAdd().Run(ctx, d, core.FieldAddIn{Object: "Ordering.Order", Name: "lease", Type: "ref RLTO:Leasing.Agreement"})
		require.NoError(t, err)
		_, err = core.ReqLink().Run(ctx, d, core.ReqLinkIn{ID: "RLTO:REQ-001", Object: "Ordering.Order"})
		require.NoError(t, err)
	}
	h.run(h.m.loadCmd())
	return h
}

// toImports shows Projects' Imports tab for the open project.
func toImports(h *harness) {
	h.t.Helper()
	h.press("g", "p")
	for h.m.pj.tab != pjImports {
		h.press("]")
	}
}

// The Imports tab lists each import's path as written, namespace, pin,
// fingerprint and status (ok, not allowed, missing), and the imported
// names the project writes; nothing in it writes, and it says the import
// commands are the CLI's.
func TestImports_TabListsStatusAndUses(t *testing.T) {
	h := importsHarness(t, 120, 44, withImportRoot)
	toImports(h)
	require.NotNil(t, h.m.imp.out, "%v", h.m.imp.err)
	f := h.frame()
	for _, want := range []string{"RLTO", "✓ ok", "../rlto", "gov.rlto", "not pinned", "sha256:",
		"Far", "✖ not allowed", "../../far", "Gone", "✖ missing",
		"⇲ RLTO:Leasing.Money embedded · field Ordering.Order.rent", "⇲ RLTO:REQ-001 requirement",
		"domainforge import add|rm|pin"} {
		assert.Contains(t, f, want)
	}
	parent := filepath.Dir(h.dir)
	for _, p := range []string{"rlto", "far", "gone"} {
		assert.NotContains(t, f, filepath.Join(parent, p), "only the entry's path, never the resolved one")
	}
	assert.NotContains(t, f, filepath.Dir(parent)+"/far")
	assert.Equal(t, 0, h.m.busy, "import list is a read")
	// No key on the tab starts an operation (its verbs are Projects',
	// on the row, through their dialogs: none is the tab's).
	logs := len(h.m.log)
	h.press("l", "j", "k", "e", "space", "enter")
	assert.Equal(t, logs, len(h.m.log), "no operation ran")
	assert.Equal(t, 0, h.m.busy)
	assert.Nil(t, h.m.confirm)
}

// Without Deps.Imports (no import_roots read here) every import is
// unloaded; its entry is shown as written.
func TestImports_UnloadedWithoutTheSeam(t *testing.T) {
	h := importsHarness(t, 120, 36)
	toImports(h)
	f := h.frame()
	assert.Contains(t, f, "⚠ unloaded")
	assert.Equal(t, 3, strings.Count(f, "unloaded"))
}

// A write cancels the import list in flight; its result is dropped and
// the tab reads again after the write's reload.
func TestImports_AWriteCancelsTheReadAndItReadsAgain(t *testing.T) {
	h := importsHarness(t, 120, 36, withImportRoot)
	h.press("g", "p")
	h.m.imp.snap = -1 // Domain's Language panel read it at start: as if not yet
	h.hold()
	for h.m.pj.tab != pjImports {
		h.press("]")
	}
	require.True(t, h.m.imp.busy)
	seq := h.m.imp.seq
	// A write elsewhere while the read waits: the term form from Domain.
	h.press("g", "d")
	h.m.cancelProjectReads()
	assert.False(t, h.m.imp.busy)
	assert.Greater(t, h.m.imp.seq, seq)
	h.release()
	// Domain's Language panel reads it again for its imported terms; the
	// cancelled read never installs, so what is there is this snapshot's.
	if h.m.imp.out != nil {
		assert.Equal(t, h.m.snap.gen, h.m.imp.snap)
	}
	h.press("g", "p")
	require.NotNil(t, h.m.imp.out, "shown again, it reads again")
	assert.Len(t, h.m.imp.out, 3)
}

// The list is the session's: after a model change it is read again, and
// a result from an older snapshot never stays.
func TestImports_ReadsAgainAfterAChange(t *testing.T) {
	h := importsHarness(t, 120, 36, withImportRoot)
	toImports(h)
	require.Len(t, h.m.imp.out[0].Uses, 3)
	_, err := core.ReqUnlink().Run(context.Background(), h.m.o.Deps, core.ReqLinkIn{ID: "RLTO:REQ-001", Object: "Ordering.Order"})
	require.NoError(t, err)
	h.run(h.m.loadCmd())
	h.press("j") // any message: wants runs
	assert.Equal(t, h.m.snap.gen, h.m.imp.snap)
	assert.Len(t, h.m.imp.out[0].Uses, 2)
}

// Imported names are marked where they are drawn: the field's type in
// Fields, the object's requirement links.
func TestImports_MarkedInDomain(t *testing.T) {
	h := importsHarness(t, 120, 36, withImportRoot)
	h.selectObject("Ordering", "Order")
	h.m.tabs[kindObject] = 0
	require.Equal(t, "Overview", h.m.curTabName())
	assert.Contains(t, h.frame(), "RLTO:REQ-001 ⇲RLTO")
	h.m.tabs[kindObject] = 1
	require.Equal(t, "Fields", h.m.curTabName())
	assert.Contains(t, h.frame(), "⇲ RLTO:Leasing")
	h.m.tabs[kindObject] = 2
	require.Equal(t, "Relations", h.m.curTabName())
	h.run(h.m.wants())
	assert.Contains(t, h.frame(), "RLTO:Leasing.Agreement ⇲RLTO")
}

// The tab fits small terminals.
func TestImports_SmallTerminals(t *testing.T) {
	for _, sz := range [][2]int{{80, 24}, {70, 20}} {
		h := importsHarness(t, sz[0], sz[1], withImportRoot)
		toImports(h)
		h.press("l")
		for range 6 {
			h.press("j")
		}
		_ = h.frame() // exactly w×h, checked by frame
	}
}

// Domain's Language panel lists a loaded import's terms under the local
// ones, marked and read-only: no row (the cursor and clicks stop at the
// local terms), the definition through oneLine (an escape never reaches
// the terminal), filtered as the list is; a read held across a reload
// shows nothing of the older snapshot.
func TestImports_TermsInTheLanguagePanel(t *testing.T) {
	h := importsHarness(t, 120, 36, withImportRoot)
	h.press("g", "d")
	h.run(h.m.wants())
	f := h.frame()
	assert.Contains(t, f, "⇲RLTO imported, read-only (2)")
	assert.Contains(t, f, "⇲RLTO Tenant — One who rents.")
	assert.Contains(t, f, "⇲RLTO Landlord")
	assert.NotContains(t, f, "\x1b[31m")
	n := len(h.m.names(pTerms))
	h.m.focus = pTerms
	for range n + 3 {
		h.press("j")
	}
	assert.Less(t, h.m.lists[pTerms].cursor, n, "imported terms are not rows")

	// A click on an imported line, or a wheel over one, never selects it:
	// the cursor stays on a local term.
	h.m.lists[pTerms].cursor = 0
	sel := h.m.selKey()
	for _, line := range []string{"⇲RLTO Tenant", "⇲RLTO Landlord", "⇲RLTO imported, read-only"} {
		h.click(line, 0)
		assert.Equal(t, 0, h.m.lists[pTerms].cursor, "a click on %q", line)
		assert.Equal(t, sel, h.m.selKey(), "a click on %q selects nothing", line)
	}
	for range n + 3 {
		h.wheel("⇲RLTO Tenant", 0, true)
	}
	assert.Equal(t, n-1, h.m.lists[pTerms].cursor, "the wheel stops at the last local term")

	// Held: a reload lands before the read's result; the older result
	// never shows, and the newer snapshot's read replaces it.
	h.m.imp.snap = -1 // as if this snapshot's read had not run: it is held
	h.hold()
	h.run(h.m.wants())
	require.True(t, h.m.imp.busy)
	h.holding = false
	h.run(h.m.loadCmd()) // another snapshot lands before the read's result
	h.holding = true
	assert.NotContains(t, h.frame(), "⇲RLTO Tenant", "no snapshot's terms but the current one's")
	h.release()
	assert.Equal(t, h.m.snap.gen, h.m.imp.snap, "what the panel shows after the release is the current snapshot's read")
	h.run(h.m.wants())
	assert.Contains(t, h.frame(), "⇲RLTO Tenant", "the current snapshot's read replaces it")
}

// As the page does: an import list that failed says so in the Language
// panel (the local terms stand), and an import's terms past the cap are
// counted, never silently left out.
func TestImports_TermsErrorAndCap(t *testing.T) {
	h := importsHarness(t, 120, 36, withImportRoot)
	h.press("g", "d")
	h.run(h.m.wants())
	require.Equal(t, h.m.snap.gen, h.m.imp.snap)
	keep := h.m.imp
	h.m.imp.out, h.m.imp.err = nil, []contract.Problem{{Code: "import.error", Message: "boom\n\x1b[2Jagain"}}
	lines := h.m.importedTerms(78, "")
	require.Len(t, lines, 1)
	assert.Contains(t, lines[0], `Imported terms could not be read: boom\n[2Jagain`)
	assert.NotContains(t, lines[0], "\x1b[2J")

	h.m.imp = keep
	var terms []core.ImportTerm
	for i := range maxUsesShown + 7 {
		terms = append(terms, core.ImportTerm{Name: "T" + strconv.Itoa(i)})
	}
	h.m.imp.out = []core.ImportView{{Name: "Big", TermCount: len(terms), Terms: terms}}
	lines = h.m.importedTerms(78, "")
	require.Len(t, lines, 1+maxUsesShown+1, "the heading, the cap's terms, the count of the rest")
	assert.Contains(t, lines[len(lines)-1], "7 more (domainforge import list lists them)")
	assert.Len(t, h.m.importedTerms(78, "T1"), 1+111, "filtered first, then capped: T1, T10–T19, T100–T199")
}

// importedName follows core's SplitImport: NAME:rest with rest never
// empty, NAME an import of the snapshot; types through ParseType.
func TestImports_ImportedNameIsCoresRule(t *testing.T) {
	h := importsHarness(t, 120, 36, withImportRoot)
	for name, want := range map[string]string{
		"RLTO:Leasing.Money": "RLTO", "RLTO:REQ-001": "RLTO", "ref RLTO:Leasing.Agreement": "RLTO",
		"list RLTO:Leasing.Money": "RLTO", "RLTO:": "", "RLTO": "", ":REQ-001": "", "Nope:REQ-001": "",
		"ref RLTO:": "", "list RLTO:": "", "Leasing.Money": "",
	} {
		imp, ok := h.m.importedName(name)
		assert.Equal(t, want, imp, name)
		assert.Equal(t, want != "", ok, name)
		_, _, core := model.SplitImport(strings.TrimPrefix(strings.TrimPrefix(name, "ref "), "list "))
		if !core {
			assert.False(t, ok, "%q: core's SplitImport rejects it", name)
		}
	}
}

// Without Deps.Imports no read runs for the panel, and it shows none.
func TestImports_NoTermsWithoutTheSeam(t *testing.T) {
	h := importsHarness(t, 120, 36)
	h.press("g", "d")
	h.run(h.m.wants())
	assert.False(t, h.m.imp.busy)
	assert.NotContains(t, h.frame(), "imported, read-only")
}

// In a Language panel too short for the local and imported lines, the
// imported ones overflow below: the cursor, moved to the last local term
// by key or wheel, stays drawn, its counter says n/n, and a click on the
// panel's last drawn line selects only a local term.
func TestImports_TermsOverflowTheLanguagePanel(t *testing.T) {
	h := importsHarness(t, 80, 10, withImportRoot)
	h.press("g", "d")
	h.run(h.m.wants())
	require.NotEmpty(t, h.m.importedTerms(78, ""), "this snapshot's terms were read")
	h.m.focus = pTerms
	names := h.m.names(pTerms)
	n := len(names)
	for range n + 5 {
		h.press("j")
	}
	require.Equal(t, n-1, h.m.lists[pTerms].cursor)
	f := h.frame()
	assert.Contains(t, f, names[n-1], "the cursor's row is drawn:\n%s", f)
	assert.Contains(t, f, strconv.Itoa(n)+"/"+strconv.Itoa(n))
	r := h.m.rects[pTerms]
	require.Greater(t, r.h, 2)
	assert.Less(t, r.h-2, n+len(h.m.importedTerms(r.w-2, "")), "the panel is too short for every line: it overflows")
	h.send(tea.MouseClickMsg{X: r.x + 2, Y: r.y + r.h - 2, Button: tea.MouseLeft})
	assert.Less(t, h.m.lists[pTerms].cursor, n)
	assert.Equal(t, "term", h.m.selKind())
	h.press("k")
	assert.Contains(t, h.frame(), names[n-2])
	_ = h.frame() // exactly w×h, checked by frame
}

// The snapshot counts validate's report, not its gate: a stale pin is a
// warning in the header, as validate --report has it, never an error
// (the gate's), and nothing else moves.
func TestSnapshot_StalePinIsAWarning(t *testing.T) {
	h := importsHarness(t, 120, 36, withImportRoot)
	ctx, d := context.Background(), h.m.o.Deps
	_, err := core.ImportPin().Run(ctx, d, core.ImportPinIn{Name: "RLTO"})
	require.NoError(t, err)
	before := loadSnapshot(ctx, d, 1)
	require.Equal(t, stateReady, before.state)
	rlto := filepath.Join(filepath.Dir(h.dir), "rlto", "contexts", "leasing", "objects", "money.yaml")
	require.NoError(t, os.WriteFile(rlto, []byte("name: Money\nkind: value_object\nfields:\n  - name: amount\n    type: integer\n  - name: note\n    type: string\n"), 0o644))
	after := loadSnapshot(ctx, d, 2)
	require.Equal(t, stateReady, after.state)
	stale := 0
	for _, p := range after.problems {
		if p.Code == model.CodeImportChanged {
			stale++
			assert.Equal(t, contract.SeverityWarning, p.Severity)
		}
	}
	assert.Equal(t, 1, stale, "%v", after.problems)
	assert.Equal(t, before.errors, after.errors, "a stale pin is no error in the header")
	assert.Equal(t, before.warnings+1, after.warnings)
}
