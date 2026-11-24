//go:build !js

package tui

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// toSources focuses the selected item's Sources tab.
func toSources(h *harness) {
	h.t.Helper()
	k := h.m.selKind()
	h.m.tabs[k] = slices.Index(tabsFor[k], "Sources")
	h.m.focus = focusMain
	require.True(h.t, h.m.inSources())
}

// fillSource types a source into the open source form from its Ref field
// on: ref, path, line, symbol, url (empty ones skipped), then submits.
func fillSource(h *harness, vals ...string) {
	h.t.Helper()
	require.NotNil(h.t, h.m.form)
	for h.m.form.field().label != "Ref" {
		h.press("tab")
	}
	for _, v := range vals {
		h.press("ctrl+u")
		if v != "" {
			h.typ(v)
		}
		h.press("tab")
	}
	for h.m.form != nil && !h.m.form.submits() {
		h.press("tab")
	}
	h.press("enter")
}

// writeObjectSources hand-writes sources: into order.yaml, before fields:.
func writeObjectSources(t *testing.T, h *harness, yaml string) {
	t.Helper()
	path := filepath.Join(h.dir, "contexts/ordering/objects/order.yaml")
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	s := strings.Replace(string(b), "\nfields:\n", "\nsources:\n"+yaml+"fields:\n", 1)
	require.NotEqual(t, string(b), s)
	require.NoError(t, os.WriteFile(path, []byte(s), 0o644))
}

func TestSources_AddEditRemoveClearUndo(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.selectObject("Ordering", "Order")
	toSources(h)
	assert.Contains(t, h.frame(), "No sources yet")

	h.press("n")
	require.NotNil(t, h.m.form)
	assert.Equal(t, "On", h.m.form.fields[0].label, "an object's tab picks which element: the object first")
	fillSource(h, "MCC § 13-72-065(A)", "app/src/order.ts", "42", "Order.place", "https://example.org/mcc")
	require.Nil(t, h.m.form, h.lastLog())
	assert.Equal(t, `domainforge source add Ordering.Order --kind object --source '{"ref":"MCC § 13-72-065(A)","path":"app/src/order.ts","line":42,"symbol":"Order.place","url":"https://example.org/mcc"}'`, h.lastLog())
	order := h.read("contexts/ordering/objects/order.yaml")
	assert.Contains(t, order, "sources:\n  - ref: MCC § 13-72-065(A)\n    path: app/src/order.ts\n    line: 42\n")

	// A second one, on a field, picked by name.
	h.press("n")
	h.press("ctrl+u")
	h.typ("total")
	require.Equal(t, "field Ordering.Order.total", h.m.form.fields[0].value())
	fillSource(h, "RFC 9457")
	assert.Equal(t, `domainforge source add Ordering.Order.total --kind field --source '{"ref":"RFC 9457"}'`, h.lastLog())
	f := h.frame()
	assert.Contains(t, f, "object Ordering.Order")
	assert.Contains(t, f, "field Ordering.Order.total")
	require.Equal(t, 1, h.m.srcCur.row, "the cursor is on what the write added")

	// Edit the object's: only what changed, the rest of the list as shown.
	h.press("k", "e")
	require.NotNil(t, h.m.form)
	fillSource(h, "MCC § 13-72-066")
	assert.Equal(t, `domainforge source set Ordering.Order --kind object --source '{"ref":"MCC § 13-72-066","path":"app/src/order.ts","line":42,"symbol":"Order.place","url":"https://example.org/mcc"}'`, h.lastLog())

	// o opens its url; then remove it (asks; Cancel first).
	h.press("o")
	assert.Equal(t, []string{"https://example.org/mcc"}, h.opened)
	h.press("d")
	require.NotNil(t, h.m.confirm)
	h.press("enter")
	assert.Contains(t, h.read("contexts/ordering/objects/order.yaml"), "13-72-066", "cancel keeps it")
	h.press("d", "tab", "enter")
	assert.Equal(t, "domainforge source clear Ordering.Order --kind object", h.lastLog(), "the last one goes with clear")
	assert.NotContains(t, h.read("contexts/ordering/objects/order.yaml"), "13-72-066")

	// x clears the field's; u brings them back byte for byte.
	before := h.read("contexts/ordering/objects/order.yaml")
	h.press("x", "tab", "enter")
	assert.Equal(t, "domainforge source clear Ordering.Order.total --kind field", h.lastLog())
	assert.NotContains(t, h.read("contexts/ordering/objects/order.yaml"), "RFC 9457")
	h.press("u")
	assert.Equal(t, before, h.read("contexts/ordering/objects/order.yaml"))
}

func TestSources_NothingChangedWritesNothing(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	writeObjectSources(t, h, "  - ref: A\n")
	h.press("R")
	h.selectObject("Ordering", "Order")
	toSources(h)
	h.press("e", "enter", "enter", "enter", "enter", "enter", "enter")
	assert.Nil(t, h.m.form)
	assert.Empty(t, h.m.log)
}

// TestSources_StaleListIsRefused: an edit or a removal of a list that
// changed on disk since it was shown writes nothing (the guard under the
// write lock), and says so.
func TestSources_StaleListIsRefused(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	writeObjectSources(t, h, "  - ref: A\n  - ref: B\n")
	h.press("R")
	h.selectObject("Ordering", "Order")
	toSources(h)
	h.press("j") // on B
	// On disk, A goes (no poll: the snapshot still shows A, B).
	path := filepath.Join(h.dir, "contexts/ordering/objects/order.yaml")
	b, _ := os.ReadFile(path)
	require.NoError(t, os.WriteFile(path, []byte(strings.Replace(string(b), "  - ref: A\n", "", 1)), 0o644))
	want := h.read("contexts/ordering/objects/order.yaml")

	h.press("e")
	fillSource(h, "B2")
	require.NotNil(t, h.m.form, "refused: the form stays")
	assert.Contains(t, h.m.form.err, "changed since they were shown")
	assert.Equal(t, want, h.read("contexts/ordering/objects/order.yaml"), "nothing written")
	h.press("esc")

	h.press("d", "tab", "enter")
	assert.Equal(t, want, h.read("contexts/ordering/objects/order.yaml"), "a removal of a stale list writes nothing")
	assert.True(t, hasCode(h.m.opProbs, codeChangedSinceShown), "%v", h.m.opProbs)
}

// TestSources_WrongTargetIsRefused: a source add aimed at an element
// that is no longer the one shown (renamed away, another made under its
// name) is refused, never lands on the other.
func TestSources_WrongTargetIsRefused(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.selectObject("Ordering", "Order")
	toSources(h)
	h.press("n")
	// Behind the TUI's back (no poll): Order becomes Buyer and a new
	// Ordering.Order is made, with another identity.
	ctx, d := context.Background(), h.m.o.Deps
	_, err := core.ObjectRename().Run(ctx, d, core.ObjectRenameIn{Object: "Ordering.Order", NewName: "Buyer"})
	require.NoError(t, err)
	_, err = core.ObjectAdd().Run(ctx, d, core.ObjectAddIn{Object: "Ordering.Order", Kind: "aggregate"})
	require.NoError(t, err)

	fillSource(h, "X")
	require.NotNil(t, h.m.form, "refused: the form stays")
	assert.Contains(t, h.m.form.err, "is Ordering.Buyer now")
	assert.NotContains(t, h.read("contexts/ordering/objects/order.yaml"), "ref: X", "never on the new Order")
	assert.NotContains(t, h.read("contexts/ordering/objects/buyer.yaml"), "ref: X")
}

// TestSources_HeldKeysLandOnTheRowShown: keys typed while a source write
// is in flight replay after it, on the rows the reload shows, by key.
func TestSources_HeldKeysLandOnTheRowShown(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	writeObjectSources(t, h, "  - ref: A\n  - ref: B\n  - ref: C\n")
	h.press("R")
	h.selectObject("Ordering", "Order")
	toSources(h)
	h.press("e")
	h.press("ctrl+u")
	h.typ("A2")
	h.hold()
	h.press("enter", "enter", "enter", "enter", "enter", "enter") // through to the note, saving
	require.Positive(t, h.m.busy)
	h.press("j", "d") // typed ahead: the next row, then delete
	assert.Nil(t, h.m.confirm, "held")
	h.release()
	require.NotNil(t, h.m.confirm)
	assert.Contains(t, h.m.confirm.lines[0], "B", "d lands on the row after A2, as shown")
	assert.Contains(t, h.read("contexts/ordering/objects/order.yaml"), "ref: A2")
}

// TestSources_HostileValues: a hand-written source with a javascript:
// url and escapes in its text is drawn safely, o never opens it, and a
// note of several lines survives an edit of the ref.
func TestSources_HostileValues(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	writeObjectSources(t, h, `  - ref: "evil\e]8;;x\a\e[2J"
    symbol: "s\e[31m"
    url: "javascript:alert(1)"
    note: "line one\nline two"
`)
	h.press("R")
	h.selectObject("Ordering", "Order")
	toSources(h)
	require.Len(t, h.m.domainSources().holders[0].srcs, 1)
	noEscapes(t, h)
	assert.Contains(t, h.frame(), "javascript:alert(1)")
	h.press("o")
	assert.Empty(t, h.opened, "not an http(s) link: never opened")

	// The edit form, focused on the hostile ref, the cursor on each of its
	// characters in turn (before, under and after it all reach the screen).
	h.press("e")
	require.NotNil(t, h.m.form)
	assert.True(t, h.m.form.fields[len(h.m.form.fields)-1].readOnly, "a note of several lines is not flattened")
	h.press("home")
	for range 12 {
		noEscapes(t, h)
		h.press("right")
	}
	fillSource(h, "good")
	assert.Contains(t, h.read("contexts/ordering/objects/order.yaml"), "line one\\nline two", h.lastLog())
}

// noEscapes checks the raw frame (escapes kept, not stripped) holds none
// of the sequences the tests' data carries: an OSC 8 link or OSC 2 title,
// BEL, a clear-screen, a color only the data asks for.
func noEscapes(t *testing.T, h *harness) {
	t.Helper()
	raw := h.m.Render()
	for _, bad := range []string{"\x1b]8;;x", "\x07", "\x1b[2J", "s\x1b[31m", "\x1b]2;"} {
		assert.NotContains(t, raw, bad)
	}
}

// TestTermDefinitionEscapesNeverReachTheTerminal: a hand-written
// definition with escapes, shown and edited in its inline form.
func TestTermDefinitionEscapesNeverReachTheTerminal(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	path := filepath.Join(h.dir, "glossary.yaml")
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	evil := "terms:\n  - name: Evil\n    definition: \"a\\e]2;title\\a\\e[2Jb\"\n"
	require.NoError(t, os.WriteFile(path, []byte(strings.Replace(string(b), "terms:\n", evil, 1)), 0o644))
	h.press("R", "3")
	h.m.lists[pTerms].sel = selection{name: "Evil"}
	h.m.restoreSelection()
	require.Equal(t, "Evil", h.m.selTerm().Name)
	noEscapes(t, h)
	h.press("e", "home")
	require.NotNil(t, h.m.form)
	for range 10 {
		noEscapes(t, h)
		h.press("right")
	}
}

func TestSources_TermRequirementContextAndRule(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.press("3")
	toSources(h)
	h.press("n")
	assert.NotEqual(t, "On", h.m.form.fields[0].label, "one element: no picker")
	fillSource(h, "Glossary of commerce")
	assert.Equal(t, `domainforge source add Order --kind term --source '{"ref":"Glossary of commerce"}'`, h.lastLog())
	assert.Contains(t, h.read("glossary.yaml"), "Glossary of commerce")

	h.press("esc", "4")
	toSources(h)
	h.press("n")
	fillSource(h, "", "", "", "", "https://example.org/req")
	assert.Equal(t, `domainforge source add REQ-001 --kind requirement --source '{"url":"https://example.org/req"}'`, h.lastLog())

	h.press("esc", "1")
	toSources(h)
	assert.Equal(t, "context Ordering", h.m.domainSources().holders[0].label())
	assert.True(t, slices.ContainsFunc(h.m.domainSources().holders, func(x srcHolder) bool { return x.kind == "step" }), "a context's tab covers its flows' steps")

	// The Rules workspace: a rule's own tab.
	h.press("esc", "g", "r", "2")
	for i := 0; i < 20 && (h.m.rwRule() == nil || h.m.rwRule().kind != rkRule); i++ {
		h.press("j")
	}
	require.Equal(t, rkRule, h.m.rwRule().kind)
	h.m.rw.tab, h.m.rw.focus = rtSources, focusMain
	h.press("n")
	fillSource(h, "Pricing policy")
	assert.Contains(t, h.lastLog(), "domainforge source add R-")
	assert.Contains(t, h.lastLog(), "--kind rule")
	assert.Contains(t, h.frame(), "Pricing policy")
}

// TestSources_EveryKindReachesCore adds a source through the On picker to
// each kind the earlier tests do not (a context, a flow, a step, a
// machine, a transition): each reference and --kind must resolve to that
// element, and the write lands in its file.
func TestSources_EveryKindReachesCore(t *testing.T) {
	for _, tc := range []struct {
		kind string
		obj  bool // the object's tab (else the context's)
	}{{"context", false}, {"flow", false}, {"step", false}, {"machine", true}, {"transition", true}} {
		t.Run(tc.kind, func(t *testing.T) {
			h := newHarness(t, "checkout", 120, 36)
			if tc.obj {
				h.selectObject("Ordering", "Order")
			} else {
				h.press("1")
			}
			toSources(h)
			i := slices.IndexFunc(h.m.domainSources().holders, func(x srcHolder) bool { return x.kind == tc.kind })
			require.GreaterOrEqual(t, i, 0)
			target := h.m.domainSources().holders[i]
			h.press("n")
			on := h.m.form.fields[0]
			require.Equal(t, "On", on.label)
			on.choice = slices.Index(on.filtered(), target.label())
			require.GreaterOrEqual(t, on.choice, 0)
			fillSource(h, "Cite "+tc.kind)
			assert.Contains(t, h.lastLog(), "domainforge source add "+quoteRef(target.ref)+" --kind "+tc.kind+" ", h.lastLog())
			got, ok := findHolder(allHolders(&h.m.snap.doc), target.key)
			require.True(t, ok)
			require.Len(t, got.srcs, 1)
			assert.Equal(t, "Cite "+tc.kind, got.srcs[0].Ref, "on that element, after the reload")
		})
	}
}

// TestSources_URLRoundTrip: a url with & and a query survives the form,
// --source and the file byte for byte, and the edit form shows it back.
func TestSources_URLRoundTrip(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.press("3")
	toSources(h)
	h.press("n")
	const u = "https://example.org/law?a=1&b=2#s<3>"
	fillSource(h, "", "", "", "", u)
	require.Nil(t, h.m.form, h.lastLog())
	got, _ := findHolder(allHolders(&h.m.snap.doc), h.m.domainSources().holders[0].key)
	require.Len(t, got.srcs, 1)
	assert.Equal(t, u, got.srcs[0].URL)
	h.press("e")
	assert.Equal(t, u, h.m.form.fields[4].value())
	h.press("esc")
}

// TestSources_HeldAddAndNote: an add and an $EDITOR note each hold the
// keys typed behind them, which replay on the rows the reload shows.
func TestSources_HeldAddAndNote(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	writeObjectSources(t, h, "  - ref: A\n")
	h.press("R")
	h.selectObject("Ordering", "Order")
	toSources(h)
	h.press("n")
	h.press("tab")
	h.typ("B")
	h.hold()
	h.press("enter", "enter", "enter", "enter", "enter", "enter")
	require.Positive(t, h.m.busy)
	h.press("k", "d") // up to A, then delete: held
	assert.Nil(t, h.m.confirm)
	h.release()
	require.NotNil(t, h.m.confirm)
	assert.Contains(t, h.m.confirm.lines[0], "A", "k moved from the added B to A")
	h.press("esc")

	h.text = "a note\nof two lines"
	h.hold()
	h.press("E")
	h.press("j") // held behind the editor
	h.release()
	got, _ := findHolder(allHolders(&h.m.snap.doc), h.m.domainSources().holders[0].key)
	assert.Equal(t, "a note\nof two lines", got.srcs[0].Note)
	assert.Equal(t, 1, h.m.srcCur.row, "j replayed after the note's write")
}

// TestSources_PaletteListsWhatTheKeysDo: in a Sources tab the palette's
// n e d x verbs are the tab's (the source under the cursor), never the
// item's, in Domain and in Rules.
func TestSources_PaletteListsWhatTheKeysDo(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	writeObjectSources(t, h, "  - ref: A\n")
	h.press("R")
	h.selectObject("Ordering", "Order")
	toSources(h)
	byKey := func() map[string]string {
		out := map[string]string{}
		for _, c := range h.m.paletteCommands() {
			if c.ws == h.m.ws {
				out[c.key] = c.label
			}
		}
		return out
	}
	k := byKey()
	assert.Equal(t, "Edit source A of Ordering.Order", k["e"])
	assert.Equal(t, "Delete source A of Ordering.Order", k["d"])
	assert.Equal(t, "Add a source to object Ordering.Order", k["n"])
	assert.Equal(t, "Clear the sources of object Ordering.Order", k["x"])
	for _, c := range h.m.paletteCommands() {
		assert.NotEqual(t, "Edit object Ordering.Order", c.label)
		assert.NotEqual(t, "Delete object Ordering.Order", c.label)
	}

	h.press("esc", "g", "r", "2")
	for i := 0; i < 20 && (h.m.rwRule() == nil || h.m.rwRule().kind != rkRule); i++ {
		h.press("j")
	}
	h.m.rw.tab, h.m.rw.focus = rtSources, focusMain
	k = byKey()
	assert.Contains(t, k["n"], "Add a source to rule R-")
	assert.NotContains(t, k["e"], "Edit rule")
	assert.NotContains(t, k["d"], "Delete rule")
}

// TestSources_ShardBomb: a shard directory with more entries than the cap
// is listed only up to it.
func TestSources_ShardBomb(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	dir := filepath.Join(h.dir, "glossary")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	for i := range maxShardEntries + 20 {
		require.NoError(t, os.WriteFile(filepath.Join(dir, "s"+strconv.Itoa(i)+".yaml"), nil, 0o644))
	}
	_, files := fingerprint(h.m.o.Deps)
	n := 0
	for p := range files {
		if strings.HasPrefix(p, "glossary/") {
			n++
		}
	}
	assert.Equal(t, maxShardEntries, n)
}
