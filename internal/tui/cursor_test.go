//go:build !js

package tui

import (
	"testing"

	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/gen"
	"github.com/stretchr/testify/assert"
)

// A cursor follows its element by identity across a reload: a selection by
// fragment (a rename keeps it), then by name; a key that left keeps the row
// (clamped); restore clears the key on an empty list, reanchor keeps it;
// the zero key ("", an unnamed case) is never found again.
func TestCursor_SyncRestoreReanchor(t *testing.T) {
	a, b, c := selection{"01A", "Alpha"}, selection{"01B", "Beta"}, selection{"01C", "Gamma"}
	sels := []struct {
		name     string
		cur      cursor[selection]
		keys     []selection
		reanchor bool
		row      int
		key      selection
	}{
		{"moved", cursor[selection]{0, b}, []selection{c, a, b}, false, 2, b},
		{"renamed: by fragment", cursor[selection]{0, b}, []selection{a, {"01B", "Bravo"}}, false, 1, selection{"01B", "Bravo"}},
		{"no fragment: by name", cursor[selection]{0, selection{"", "Beta"}}, []selection{a, {"", "Beta"}}, false, 1, selection{"", "Beta"}},
		{"removed: the row, clamped", cursor[selection]{2, c}, []selection{a, b}, false, 1, b},
		{"empty: restore clears", cursor[selection]{1, b}, nil, false, 0, selection{}},
		{"empty: reanchor keeps", cursor[selection]{1, b}, nil, true, 0, b},
		{"back: reanchor finds it", cursor[selection]{0, b}, []selection{a, c, b}, true, 2, b},
		{"zero key: never found", cursor[selection]{1, selection{}}, []selection{{}, a, b}, false, 1, a},
	}
	for _, tc := range sels {
		c := tc.cur
		if tc.reanchor {
			c.reanchor(tc.keys)
		} else {
			c.restore(tc.keys)
		}
		assert.Equal(t, tc.row, c.row, tc.name)
		assert.Equal(t, tc.key, c.key, tc.name)
	}

	// The Tests tab: cases by name ("" when unnamed), then the add row "".
	cases := []string{"ok", "", "bad", ""}
	c1 := cursor[string]{row: 3, key: ""} // on the add row
	c1.restore(cases)
	assert.Equal(t, 3, c1.row, "the add row stays: \"\" never matches the unnamed case")
	c2 := cursor[string]{row: 0, key: "bad"}
	c2.restore(cases)
	assert.Equal(t, 2, c2.row)
	c3 := cursor[string]{row: 1, key: ""} // an unnamed case
	c3.restore([]string{"new", "ok", "", "bad", ""})
	assert.Equal(t, 1, c3.row, "an unnamed case keeps its row")
	assert.Equal(t, "ok", c3.key)
	var s cursor[string]
	s.sync(nil)
	assert.Equal(t, cursor[string]{}, s)
}

// Generate's outputs keep the focused file by path across runs; when it
// is gone (or on the first run) the first file that changes is focused and
// the pane's cursor goes to its top.
func TestGenerate_OutputsFollowThePath(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	gw := &h.m.gw
	files := func(st ...string) {
		names := []string{"gen/a.json", "gen/b.json", "gen/c.json"}
		var fs []core.GenFile
		for i, s := range st {
			fs = append(fs, core.GenFile{Path: names[i], Status: s})
		}
		gw.run = &core.GenOut{Files: fs}
	}
	files(gen.StatusUnchanged, gen.StatusUnchanged, gen.StatusChanged)
	gw.outCur, gw.row, gw.off = cursor[string]{}, 5, 3
	h.m.syncOutputs()
	assert.Equal(t, cursor[string]{2, "gen/c.json"}, gw.outCur, "the first run: the first changed file")
	assert.Zero(t, gw.row)
	assert.Zero(t, gw.off)

	files(gen.StatusChanged, gen.StatusUnchanged, gen.StatusUnchanged)
	h.m.syncOutputs()
	assert.Equal(t, cursor[string]{2, "gen/c.json"}, gw.outCur, "still listed: kept, though another changes now")

	gw.outCur.key = "gen/gone.json"
	gw.off = 4
	h.m.syncOutputs()
	assert.Equal(t, cursor[string]{0, "gen/a.json"}, gw.outCur, "gone: the first changed file")
	assert.Zero(t, gw.off)

	files(gen.StatusUnchanged, gen.StatusUnchanged)
	gw.outCur.key = "gen/gone.json"
	h.m.syncOutputs()
	assert.Equal(t, cursor[string]{0, "gen/a.json"}, gw.outCur, "nothing changes: the first file")

	gw.run = &core.GenOut{}
	h.m.syncOutputs()
	assert.Equal(t, cursor[string]{}, gw.outCur, "no files: nothing focused")
}
