//go:build !js

package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/gen"
)

// toSettings opens Generate's Settings tab on the openapi target, the
// cursor on key.
func toSettings(h *harness, key string) {
	h.t.Helper()
	h.press("g", "o", "1", "<", "enter")
	for h.m.gw.tab != tabSettings {
		h.press("]")
	}
	require.True(h.t, h.m.inSettings())
	h.press("<")
	for range 20 {
		if t, rows, i := h.m.setCur(); t != nil && rows[i].key == key {
			return
		}
		h.press("j")
	}
	h.t.Fatalf("no setting %s:\n%s", key, h.frame())
}

// setRowOf is the Settings tab's row for key, as shown.
func setRowOf(h *harness, key string) setRow {
	h.t.Helper()
	t := h.m.genSetTarget()
	require.NotNil(h.t, t)
	for _, r := range setRows(t) {
		if r.key == key {
			return r
		}
	}
	h.t.Fatalf("no row %s", key)
	return setRow{}
}

// Each kind of setting is edited in place: a choice through a picker, a
// yes/no flipped, text in a cell; x unsets. Each is one logged write and
// one undo step, and the dry run runs again with the new settings.
func TestGenSettings_EditEachKind(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	orig := h.read("domainforge.yaml")
	toSettings(h, "version")
	assert.Contains(t, h.frame(), "version           3.1.0")

	h.press("e")
	require.True(t, h.m.isGenSetForm())
	assert.Contains(t, h.frame(), "3.1.1", "the picker lists the values")
	h.press("down", "enter")
	assert.Nil(t, h.m.form)
	assert.Equal(t, "domainforge gen set openapi version 3.1.1", h.lastLog())
	assert.Equal(t, orig+"gen:\n  openapi:\n    settings:\n      version: 3.1.1\n", h.read("domainforge.yaml"))
	assert.Equal(t, gen.FromProject, setRowOf(h, "version").source)
	assert.Contains(t, h.frame(), "file")
	assert.Len(t, h.m.undo, 1)
	assert.True(t, h.m.genCurrent(), "the dry run ran again")
	assert.Contains(t, string(h.m.genFile().Data), "openapi: \"3.1.1\"", "with the new setting")

	// A yes/no flips with space (or enter).
	toSettings(h, "strict_responses")
	h.press("space")
	assert.Equal(t, "domainforge gen set openapi strict_responses true", h.lastLog())
	assert.Equal(t, "true", setRowOf(h, "strict_responses").value)
	h.press("enter")
	assert.Equal(t, "domainforge gen set openapi strict_responses false", h.lastLog())

	// Text in the cell.
	toSettings(h, "api_version")
	h.press("e", "ctrl+u")
	h.typ("2.0.0")
	h.press("enter")
	assert.Equal(t, "domainforge gen set openapi api_version 2.0.0", h.lastLog())
	assert.Equal(t, "2.0.0", setRowOf(h, "api_version").value)

	// x unsets; on a default it says so and writes nothing.
	h.press("x")
	assert.Equal(t, "domainforge gen unset openapi api_version", h.lastLog())
	assert.Equal(t, gen.FromDefault, setRowOf(h, "api_version").source)
	n := len(h.m.log)
	h.press("x")
	assert.Len(t, h.m.log, n, "nothing to unset")
	assert.Contains(t, h.m.toast, "at its default already")

	// enabled: space disables the target.
	toSettings(h, "enabled")
	h.press("space")
	assert.Equal(t, "domainforge gen disable openapi", h.lastLog())
	assert.Equal(t, "false", setRowOf(h, "enabled").value)
	h.press("x")
	assert.Contains(t, h.m.toast, "enabled has no unset")

	// Every write is one undo step; undoing them all gives the file back.
	assert.Len(t, h.m.undo, 6)
	for range 6 {
		h.press("u")
	}
	assert.Equal(t, orig, h.read("domainforge.yaml"))
	assert.Equal(t, gen.FromDefault, setRowOf(h, "version").source)
}

// A value core refuses keeps the form open with the reason; the same
// value writes nothing; esc cancels.
func TestGenSettings_RefusedAndUnchanged(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	orig := h.read("domainforge.yaml")
	toSettings(h, "server")
	h.press("e", "ctrl+u")
	h.typ("ftp://nope")
	h.press("enter")
	require.NotNil(t, h.m.form, "the form stays")
	assert.Contains(t, h.m.form.err, "http(s) URL")
	assert.Contains(t, h.frame(), "http(s) URL", "the reason shows under the row")
	assert.Equal(t, orig, h.read("domainforge.yaml"))
	h.press("esc")
	assert.Nil(t, h.m.form)

	n := len(h.m.log)
	h.press("e", "enter")
	assert.Nil(t, h.m.form)
	assert.Len(t, h.m.log, n, "the value shown: nothing written")
	assert.Contains(t, h.m.toast, "Nothing changed")
	assert.Empty(t, h.m.undo)

	// The output is checked as gen resolves it.
	toSettings(h, "output")
	h.press("e", "ctrl+u")
	h.typ("../out.yaml")
	h.press("enter")
	require.NotNil(t, h.m.form)
	assert.Contains(t, h.m.form.err, "inside the project")
}

// Keys typed while a settings write is in flight wait, then act on the
// targets read after it: two spaces on a yes/no flip it twice.
func TestGenSettings_BurstWhileWriting(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toSettings(h, "strict_responses")
	h.hold()
	h.press("space", "space", "k", "e")
	h.release()
	var sets []string
	for _, l := range h.m.log {
		if strings.Contains(l.line, "gen set") {
			sets = append(sets, l.line)
		}
	}
	assert.Equal(t, []string{
		"domainforge gen set openapi strict_responses true",
		"domainforge gen set openapi strict_responses false",
	}, sets)
	assert.Equal(t, "false", setRowOf(h, "strict_responses").value)
	require.NotNil(t, h.m.form, "k then e opened transitions' picker after the writes")
	assert.Equal(t, genSetAt+"openapi/transitions", h.m.form.at)
}

// Keys typed while the targets and dry run are read wait for the targets,
// then run on them.
func TestGenSettings_WaitForTheTargets(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toSettings(h, "pagination")
	h.press("esc", "g", "d")
	addNotes(h) // a new snapshot: the targets shown are stale
	h.hold()
	h.press("g", "o", "enter", "space", "e", "down", "enter")
	require.False(t, h.m.targetsCurrent())
	assert.NotEmpty(t, h.m.keybuf, "the keys wait for the targets")
	h.release()
	assert.Equal(t, "domainforge gen set openapi pagination offset", h.lastLog())
	assert.Equal(t, "offset", setRowOf(h, "pagination").value, "space said why not; e opened the picker, enter took the next value")
}

// A form edits domainforge.yaml: a change of that file on disk asks
// before the submit; a change elsewhere does not.
func TestGenSettings_ChangedOnDisk(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toSettings(h, "api_version")
	h.press("e", "ctrl+u")
	h.typ("1.2.3")
	h.write("contexts/ordering/objects/money.yaml", h.read("contexts/ordering/objects/money.yaml")+"# note\n")
	h.send(pollTickMsg{})
	h.press("enter")
	assert.Nil(t, h.m.confirm, "another file changed: no question")
	assert.Equal(t, "1.2.3", setRowOf(h, "api_version").value)

	h.press("e", "ctrl+u")
	h.typ("1.2.4")
	h.write("domainforge.yaml", h.read("domainforge.yaml")+"# by hand\n")
	h.send(pollTickMsg{})
	h.press("enter")
	require.NotNil(t, h.m.confirm, "domainforge.yaml changed: it asks")
	assert.Equal(t, "It changed on disk", h.m.confirm.title)
	h.press("tab", "enter") // Overwrite
	assert.Equal(t, "1.2.4", setRowOf(h, "api_version").value)
	assert.Contains(t, h.read("domainforge.yaml"), "# by hand")
}

// A flip or unset without a form refuses once domainforge.yaml changed
// since the targets shown were read.
func TestGenSettings_FormlessVerbsRefuseAStaleView(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toSettings(h, "strict_responses")
	orig := h.read("domainforge.yaml")
	h.write("domainforge.yaml", orig+"# by hand\n")
	h.press("space")
	assert.Equal(t, orig+"# by hand\n", h.read("domainforge.yaml"), "nothing written")
	assert.Equal(t, codeChangedSinceShown, h.m.opProbs[0].Code)
	// The reload that follows shows the file as it is; then it works.
	h.press("space")
	assert.Equal(t, "true", setRowOf(h, "strict_responses").value)
}

// An archived project's settings are read-only.
func TestGenSettings_ReadOnly(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	orig := h.read("domainforge.yaml")
	toSettings(h, "strict_responses")
	h.m.pj.hereArchived = true
	h.press("space")
	assert.Equal(t, codeReadOnly, h.m.opProbs[0].Code)
	h.press("j", "j", "x")
	toSettings(h, "version")
	h.press("e")
	assert.Nil(t, h.m.form)
	assert.Equal(t, orig, h.read("domainforge.yaml"))
}

// The palette lists the Settings verbs for the row under the cursor, with
// their CLI forms, and not the dry run x would otherwise be.
func TestGenSettings_Palette(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toSettings(h, "path_style")
	h.press(":")
	h.typ("path_style")
	items := h.m.paletteItems()
	require.NotEmpty(t, items)
	assert.Equal(t, "Edit openapi.path_style", items[0].label)
	assert.Equal(t, "domainforge gen set openapi path_style '<value>'", items[0].cli)
	h.press("esc", ":")
	for _, it := range h.m.paletteItems() {
		assert.NotEqual(t, "Dry run openapi", it.label, "x unsets here")
	}
	h.typ("edit openapi.path")
	h.press("enter")
	require.True(t, h.m.isGenSetForm(), "the palette runs e")
	h.press("down", "enter")
	assert.Equal(t, "domainforge gen set openapi path_style snake", h.lastLog())

	h.press(":")
	h.typ("unset openapi.path")
	items = h.m.paletteItems()
	require.NotEmpty(t, items)
	assert.Equal(t, "domainforge gen unset openapi path_style", items[0].cli)
	h.press("enter")
	assert.Equal(t, "domainforge gen unset openapi path_style", h.lastLog())
}

// A click on a Settings row selects it.
func TestGenSettings_Mouse(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toSettings(h, "enabled")
	h.click("pagination", 3)
	_, rows, i := h.m.setCur()
	assert.Equal(t, "pagination", rows[i].key)
	h.click("decimal", 3)
	_, rows, i = h.m.setCur()
	assert.Equal(t, "decimal", rows[i].key)
}

// Projects' Settings tab points to Generate's.
func TestGenSettings_ProjectsPointsThere(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.press("g", "p")
	for h.m.pj.tab != pjSettings {
		h.press("]")
	}
	assert.Contains(t, h.frame(), "Generators, their output and settings: Generate's")
}

// Wheel notches over the Settings tab move its cursor.
func TestGenSettings_Wheel(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toSettings(h, "enabled")
	x, y := h.at("pagination", 3)
	h.send(tea.MouseWheelMsg{X: x + 1, Y: y, Button: tea.MouseWheelDown})
	_, rows, i := h.m.setCur()
	assert.Equal(t, "output", rows[i].key)
}

// Moves typed in Settings before the targets are read wait with the verbs
// after them, so the verb lands on the row the moves reach, not on the
// first row.
func TestGenSettings_TypeAheadBeforeTheTargets(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.hold()
	h.press("g", "o")
	h.click("Settings", 3)
	require.True(t, h.m.inSettings())
	require.False(t, h.m.targetsCurrent())
	h.press("j", "j", "j", "j", "j", "j", "j", "j", "j", "space") // strict_responses
	h.release()
	var lines []string
	for _, l := range h.m.log {
		lines = append(lines, l.line)
		assert.NotContains(t, l.line, "gen disable", "space never reached enabled")
	}
	assert.Contains(t, lines, "domainforge gen set openapi strict_responses true")
	assert.Equal(t, "true", setRowOf(h, "strict_responses").value)
	assert.Equal(t, "openapi", h.m.gw.setTarget, "pinned once the targets are read")
}
