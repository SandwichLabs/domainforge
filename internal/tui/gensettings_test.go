//go:build !js

package tui

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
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

// toTargetSettings focuses [1] on the target named name (its summary's
// first word) and opens the Settings tab from there.
func toTargetSettings(h *harness, name string) {
	h.t.Helper()
	h.press("1", "<")
	for range 4 {
		if n, _ := h.m.genTargetName(); n == name {
			break
		}
		h.press("j")
	}
	h.press("enter")
	for h.m.gw.tab != tabSettings {
		h.press("]")
	}
	require.True(h.t, h.m.inSettings())
}

// Settings follows [1]'s cursor while [1] has (or last had) the focus,
// else the focused output's target: a disabled target, with no outputs
// in the dry run, is reached through [1], its verbs act on it, and the
// header names it, never another target's file.
func TestGenSettings_FollowsTargetsCursor(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.press("g", "o", "1", "<", "j", "space") // disable jsonschema
	require.Equal(t, "domainforge gen disable jsonschema", h.lastLog())
	h.press("2", ">", "<") // moves in [2]: the output's target (openapi)
	assert.Equal(t, "openapi", h.m.gw.setTarget)
	toTargetSettings(h, "jsonschema")
	assert.Equal(t, "jsonschema", h.m.genSetTarget().Name)
	head := strings.Split(h.frame(), "\n")[3]
	assert.Contains(t, head, "Settings of jsonschema")
	assert.NotContains(t, head, "gen/openapi.yaml", "the header names no file of another target")
	assert.Contains(t, h.frame(), "jsonschema  JSON Schema 2020-12", "the tab's first line names the target")

	h.press("<", "space") // enabled
	assert.Equal(t, "domainforge gen enable jsonschema", h.lastLog())
	h.press("<", "j", "j") // base_uri
	_, rows, i := h.m.setCur()
	require.Equal(t, "base_uri", rows[i].key)
	h.press("e", "ctrl+u")
	h.typ("https://x.example/s/")
	h.press("enter")
	assert.Equal(t, "domainforge gen set jsonschema base_uri https://x.example/s/", h.lastLog())
	h.press("x")
	assert.Equal(t, "domainforge gen unset jsonschema base_uri", h.lastLog())

	// Back in [2]: the output's target again.
	h.press("2", "<")
	assert.Equal(t, "openapi", h.m.genSetTarget().Name)
}

// The same, typed while a write is in flight: the keys wait and land on
// [1]'s target.
func TestGenSettings_FollowsTargetsCursorWhileBusy(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.press("g", "o", "1", "<", "j")
	h.hold()
	h.press("space")                                         // disable jsonschema: in flight
	h.press("2", ">", "<", "1", "enter", "]", "]", "]", "]") // [2], then [1] on JSON Schema, Settings
	h.press("<", "space")                                    // enabled: enable it again
	h.release()
	var lines []string
	for _, l := range h.m.log {
		lines = append(lines, l.line)
	}
	assert.Equal(t, []string{"domainforge gen disable jsonschema", "domainforge gen enable jsonschema"},
		slices.DeleteFunc(lines, func(l string) bool { return !strings.Contains(l, "gen enable") && !strings.Contains(l, "gen disable") }))
	assert.Equal(t, "jsonschema", h.m.genSetTarget().Name)
	assert.True(t, h.m.genSetTarget().Enabled)
}

// A gen: section that does not resolve (gen targets and the dry run
// fail) still shows its rows, each with its problem, and can be repaired
// from the tab: x removes a key the target does not have, e fixes a value.
func TestGenSettings_RepairsABrokenSection(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	orig := h.read("domainforge.yaml")
	h.write("domainforge.yaml", orig+"gen:\n  openapi:\n    settings:\n      version: \"2.0\"\n      colour: red\n")
	h.press("g", "o")
	h.send(pollTickMsg{})
	require.NotEmpty(t, h.m.gw.targetsErr, "gen targets fails")
	assert.Contains(t, h.frame(), "OpenAPI 3.1", "[1] still lists the targets")
	toTargetSettings(h, "openapi")
	f := h.frame()
	assert.Contains(t, f, "colour")
	assert.Contains(t, f, "is not a setting of openapi")
	assert.Contains(t, f, `is "2.0", not one of 3.1.0, 3.1.1`)

	h.press(">") // colour, the last row
	_, rows, i := h.m.setCur()
	require.Equal(t, "colour", rows[i].key)
	h.press("e")
	assert.Contains(t, h.m.toast, "x removes it")
	h.press("x")
	assert.Equal(t, "domainforge gen unset openapi colour", h.lastLog())
	toSettings(h, "version")
	h.press("e", "down", "enter")
	assert.Contains(t, logLines(h), "domainforge gen set openapi version 3.1.1")
	assert.Empty(t, h.m.gw.targetsErr, "it resolves again")
	assert.Equal(t, orig+"gen:\n  openapi:\n    settings:\n      version: 3.1.1\n", h.read("domainforge.yaml"))
	assert.True(t, h.m.genCurrent())
	assert.Empty(t, h.m.gw.runErr, "the dry run works again")
}

// The Settings tab's toast says why it shows nothing.
func TestGenSettings_NoSettingsSaysWhy(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	assert.Contains(t, h.m.noSettings(), "Reading the settings")
	h.m.gw.cfgErr = []contract.Problem{{Message: "cannot read domainforge.yaml"}}
	assert.Equal(t, "The settings did not read: cannot read domainforge.yaml", h.m.noSettings())
}

// Moving the output leaves the old file: the toast says so, and the dry
// run lists it as stale (left alone).
func TestGenSettings_MovedOutputIsStale(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toSettings(h, "output")
	h.press("e", "ctrl+u")
	h.typ("api/openapi.yaml")
	h.press("enter")
	assert.Contains(t, logLines(h), "domainforge gen set openapi output api/openapi.yaml")
	assert.Contains(t, h.m.toast, "files generated at gen/openapi.yaml stay")
	require.True(t, h.m.genCurrent())
	i := slices.IndexFunc(h.m.genFiles(), func(f core.GenFile) bool { return f.Path == "gen/openapi.yaml" })
	require.GreaterOrEqual(t, i, 0)
	assert.Equal(t, gen.StatusStale, h.m.genFiles()[i].Status)
	assert.Contains(t, h.frame(), "! gen/openapi.yaml               stale")
	assert.False(t, writes(h.m.genFiles()[i]))
	// Its Diff says why it is left alone.
	h.press("2", "<", "j", "]", "]")
	require.Equal(t, tabDiff, h.m.gw.tab)
	require.Equal(t, "gen/openapi.yaml", h.m.gw.outCur.key)
	assert.Contains(t, h.frame(), "wrote this file, but writes elsewhere now")
}

// A write that left domainforge.yaml as it was but wrote the project's
// pending normalisation does not say nothing changed.
func TestGenSettings_NormalisingNoOpToast(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	setDone("x")(h.m, core.EditOut{Action: core.ActionUpdated,
		Files: []core.FileChange{{Op: "move", Path: "contexts/ordering/objects/cash.yaml", From: "contexts/ordering/objects/money.yaml"}}})
	assert.NotContains(t, h.m.toast, "Nothing changed")
	assert.Contains(t, h.m.toast, "pending changes (1 file")
}

// At 80 columns the cell form's hint fits, and a long value is seen whole
// by moving the cursor through it: the cell scrolls around the cursor.
func TestGenSettings_LongValueAt80(t *testing.T) {
	h := newHarness(t, "checkout", 80, 24)
	toSettings(h, "server")
	long := "https://api.example.com/very/long/base/path/for/the/server/end"
	h.press("e", "ctrl+u")
	h.typ(long)
	f := h.frame()
	assert.Contains(t, f, "enter set · esc cancel", "the hint fits")
	assert.Contains(t, f, "/server/end", "the end, at the cursor")
	h.press("ctrl+a")
	assert.Contains(t, h.frame(), "https://api.example.com/very", "the start, at the cursor")
	h.press("enter")
	assert.Equal(t, "domainforge gen set openapi server "+long, h.lastLog())
}

// A palette flip is labelled with the value it sets; when the value
// changes before it lands (it waited for the rows), it does nothing and
// says so, rather than set the opposite.
func TestGenSettings_PaletteFlipChecksTheValue(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	toSettings(h, "strict_responses")
	h.press("g", "d")
	h.write("domainforge.yaml", h.read("domainforge.yaml")+"gen:\n  openapi:\n    settings:\n      strict_responses: true\n")
	h.send(pollTickMsg{})
	h.hold()
	h.press("g", "o")
	require.False(t, h.m.targetsCurrent())
	h.press(":")
	h.typ("strict_responses")
	items := h.m.paletteItems()
	require.NotEmpty(t, items)
	require.Equal(t, "Set openapi.strict_responses to true", items[0].label, "as shown before the rows are read again")
	h.press("enter")
	h.release()
	assert.Contains(t, h.m.toast, "Not done: Set openapi.strict_responses to true")
	assert.Equal(t, "true", setRowOf(h, "strict_responses").value)
	assert.NotContains(t, h.lastLog(), "gen set")

	// With the rows current, the label is the value it sets.
	h.press(":")
	h.typ("strict_responses")
	require.Equal(t, "Set openapi.strict_responses to false", h.m.paletteItems()[0].label)
	h.press("enter")
	assert.Equal(t, "domainforge gen set openapi strict_responses false", h.lastLog())
}

// A settings write undone and redone (ctrl+r) gives the file each way.
func TestGenSettings_Redo(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	orig := h.read("domainforge.yaml")
	toSettings(h, "pagination")
	h.press("e", "down", "enter")
	set := h.read("domainforge.yaml")
	require.NotEqual(t, orig, set)
	h.press("u")
	assert.Equal(t, orig, h.read("domainforge.yaml"))
	assert.Equal(t, "cursor", setRowOf(h, "pagination").value)
	h.press("ctrl+r")
	assert.Equal(t, set, h.read("domainforge.yaml"))
	assert.Equal(t, "offset", setRowOf(h, "pagination").value)
	assert.Len(t, h.m.undo, 1)
	assert.Empty(t, h.m.redo)
}

// brokenGen hand-writes a gen: section that does not resolve: a value
// outside its list, a key openapi does not have, and enabled and output
// indented under settings: (keys other rows have), then opens Settings
// on openapi.
func brokenGen(h *harness) {
	h.t.Helper()
	h.write("domainforge.yaml", h.read("domainforge.yaml")+
		"gen:\n  openapi:\n    output: gen/api.yaml\n    settings:\n      version: \"2.0\"\n      colour: red\n      enabled: false\n      output: x.yaml\n")
	h.press("g", "o")
	h.send(pollTickMsg{})
	toTargetSettings(h, "openapi")
}

// staleOutput moves openapi's output, leaving gen/openapi.yaml stale, and
// focuses it in [2].
func staleOutput(h *harness) {
	h.t.Helper()
	toSettings(h, "output")
	h.press("e", "ctrl+u")
	h.typ("api/openapi.yaml")
	h.press("enter", "2", "<", "j", "]", "]") // Settings, past Check, to Diff
	require.Equal(h.t, tabDiff, h.m.gw.tab)
}

// Keys under settings: named like other rows (enabled, output) are rows of
// their own: the cursor reaches them and x removes them (settings.KEY),
// never the target's own output.
func TestGenSettings_ClashingKeysHaveTheirOwnRows(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	orig := h.read("domainforge.yaml")
	brokenGen(h)
	_, rows, _ := h.m.setCur()
	var ids []string
	for _, r := range rows {
		ids = append(ids, r.id)
	}
	assert.Contains(t, ids, "settings.enabled")
	assert.Contains(t, ids, "settings.output")
	h.press(">")
	_, rows, i := h.m.setCur()
	require.Equal(t, "settings.output", rows[i].id)
	h.press("x")
	assert.Contains(t, logLines(h), "domainforge gen unset openapi settings.output")
	_, rows, i = h.m.setCur()
	assert.Equal(t, "settings.enabled", rows[i].id, "the cursor stays on the rows: the one before (it was last)")
	h.press("k")
	_, rows, i = h.m.setCur()
	require.Equal(t, "colour", rows[i].id)
	h.press("x")
	_, rows, i = h.m.setCur()
	assert.Equal(t, "settings.enabled", rows[i].id, "the next row, not back to enabled")
	_, rows, i = h.m.setCur()
	require.Equal(t, "settings.enabled", rows[i].id)
	h.press("x")
	assert.Contains(t, logLines(h), "domainforge gen unset openapi settings.enabled")
	assert.Equal(t, orig+"gen:\n  openapi:\n    output: gen/api.yaml\n    settings:\n      version: \"2.0\"\n", h.read("domainforge.yaml"))
	assert.Equal(t, "gen/api.yaml", setRowOf(h, "output").value, "the target's own output stays")
}

// The tla target's runs setting (how many runs of each flow its module
// interleaves) is a setting like any other: the Settings tab lists it.
func TestGenSettings_TLARuns(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.press("g", "o", "1", "<")
	for range 10 {
		if tg := h.m.genTarget(); tg != nil && tg.Name == "tla" {
			break
		}
		h.press("j")
	}
	require.Equal(t, "tla", h.m.genTarget().Name)
	h.press("enter")
	for h.m.gw.tab != tabSettings {
		h.press("]")
	}
	tg := h.m.genSetTarget()
	require.NotNil(t, tg)
	require.Equal(t, "tla", tg.Name)
	assert.Equal(t, "runs", setRowOf(h, "runs").key)
	assert.Contains(t, h.frame(), "runs")
}
