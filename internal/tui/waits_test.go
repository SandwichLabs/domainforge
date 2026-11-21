//go:build !js

package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/SandwichLabs/domainforge/internal/projects"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The rules for which input waits for a workspace's results, pinned as a
// matrix: each workspace with its results pending or not, under each thing
// that can take input first (a form, a dialog, the palette, an overlay, a
// filter, a pending g), for keys, clicks, wheels, pastes and the held
// wrappers. The guards differ per workspace on purpose (Schema's has no
// palette check, Projects holds clicks and wheels, the mapping view holds
// everything): a refactor must keep every cell. Each cell is whether the
// event waits (as replay and altKey ask: gated or waitResults) and whether
// it is held when typed (mustHold).
func TestWaits_Matrix(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	m := h.m
	m.o.Deps.Projects = &projects.Registry{}
	base := *m
	r := m.rects[sSearch]
	click := tea.MouseClickMsg{X: r.x + 1, Y: r.y + 1, Button: tea.MouseLeft}

	type ws struct {
		name    string
		pending func(m *Model)
		keys    []string
	}
	spaces := []ws{
		{"projects", func(m *Model) { m.ws, m.pj.listDone = wsProjects, false }, []string{"j", "o"}},
		{"generate", func(m *Model) { m.ws, m.gw.runSnap = wsGenerate, -1 }, []string{"w", "c", "j", "space"}},
		{"generate-targets", func(m *Model) {
			m.ws, m.gw.focus, m.gw.targetsSnap, m.gw.runSnap = wsGenerate, gTargets, -1, m.snap.gen
		}, []string{"space", "w"}},
		{"flows", func(m *Model) { m.ws, m.fw.sim.busy = wsFlows, true }, []string{"x", "E", "j"}},
		{"rules", func(m *Model) { m.ws, m.rw.scaf.busy = wsRules, true }, []string{"a", "d"}},
		{"schema", func(m *Model) { m.ws, m.sch.focus, m.sch.debouncing = wsSchema, sSearch, true }, []string{"m", "enter", "j"}},
		{"mapping", func(m *Model) {
			m.ws, m.sch.focus = wsSchema, focusMain
			m.sch.mapv = mappingView{on: true, loading: true}
		}, []string{"j", "space"}},
		{"domain", func(m *Model) { m.ws = wsDomain }, []string{"n", "enter"}},
	}
	captures := []struct {
		name string
		set  func(m *Model)
	}{
		{"none", func(*Model) {}},
		{"form", func(m *Model) { m.form = &form{} }},
		{"confirm", func(m *Model) { m.confirm = &confirmBox{} }},
		{"palette", func(m *Model) { m.pal = &palette{} }},
		{"overlay", func(m *Model) { m.overlay = overlayHelp }},
		{"filter", func(m *Model) { m.filtering = true }},
		{"pendingG", func(m *Model) { m.pendingG = true }},
		{"busy", func(m *Model) { m.busy = 1 }},
	}
	var b strings.Builder
	for _, w := range spaces {
		for _, pend := range []bool{false, true} {
			for _, c := range captures {
				*m = base
				m.o.Deps.Projects = &projects.Registry{}
				w.pending(m)
				if !pend {
					// The same workspace with its results in.
					m.pj.listDone, m.gw.runSnap, m.gw.targetsSnap = true, m.snap.gen, m.snap.gen
					m.fw.sim.busy, m.rw.scaf.busy, m.sch.debouncing = false, false, false
					m.sch.mapv.loading = false
				}
				c.set(m)
				msgs := []struct {
					name string
					msg  tea.Msg
				}{
					{"click", click},
					{"wheel", tea.MouseWheelMsg{X: 1, Y: 1, Button: tea.MouseWheelDown}},
					{"paste", tea.PasteMsg{Content: "x"}},
				}
				for _, k := range w.keys {
					msgs = append(msgs,
						struct {
							name string
							msg  tea.Msg
						}{k, keyMsg(k)},
						struct {
							name string
							msg  tea.Msg
						}{"verb(" + k + ")", heldVerb{k: keyMsg(k)}},
						struct {
							name string
							msg  tea.Msg
						}{"aimed(" + k + ")", aimedKey{k: keyMsg(k)}},
						struct {
							name string
							msg  tea.Msg
						}{"formKey(" + k + ")", formKey{k: keyMsg(k)}})
				}
				fmt.Fprintf(&b, "%s pending=%v %s:", w.name, pend, c.name)
				for _, x := range msgs {
					fmt.Fprintf(&b, " %s=%s", x.name, bit(m.gated() || m.waitResults(x.msg))+bit(m.mustHold(x.msg)))
				}
				b.WriteString("\n")
			}
		}
	}
	*m = base
	require.NotEmpty(t, b.String())
	golden(t, "waits_matrix.txt", b.String())
}

// bit is a boolean as one character.
func bit(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

// A read's result replays the input that waited for it, after giving a
// form the result opened its id: a held enter then submits a form its
// write's result can close (m.owned), never one with id 0.
func TestReplay_AReadsFormHasItsIDBeforeHeldKeys(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	got := -1
	f := &form{create: true, title: "test", fields: []*formField{{label: "name"}}, submit: func(m *Model, _ []string) tea.Cmd {
		got = m.form.id
		return nil
	}}
	h.m.keybuf = []tea.Msg{keyMsg("enter")}
	h.send(readMsg{epoch: h.m.epoch, apply: func(m *Model) tea.Cmd { m.form = f; return nil }})
	require.Empty(t, h.m.keybuf, "the held enter replayed")
	require.NotEqual(t, -1, got, "the form was submitted")
	require.NotZero(t, got, "with its id")
}

// dimmedHints are the labels of the footer's keys drawn dimmed now.
func dimmedHints(m *Model) (dim, lit []string) {
	for _, k := range m.hints() {
		if m.dimmed(k) {
			dim = append(dim, k.key+" "+k.label)
		} else {
			lit = append(lit, k.key+" "+k.label)
		}
	}
	return dim, lit
}

// An archived project dims exactly the footer's keys that write: never a
// read (a dry run, a simulation, a scaffold, why matched), always every
// write (I/T, enter on a Lifecycle state, F, Settings' edits).
func TestFooter_ArchivedDimsExactlyTheWrites(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.m.pj.hereArchived = true
	require.True(t, h.m.readOnly())

	h.selectObject("Ordering", "Order")
	toLifecycle(h)
	dim, lit := dimmedHints(h.m)
	assert.Subset(t, dim, []string{"n add", "enter transition", "c guard", "I/T initial/terminal", "d delete", "u undo"})
	assert.Subset(t, lit, []string{"f in Flows", "j/k select"})

	h.press("g", "o")
	dim, lit = dimmedHints(h.m)
	assert.Subset(t, lit, []string{"x dry run", "t trace", "X dry run all"})
	assert.Subset(t, dim, []string{"w write files"})
	var c hint
	for _, k := range h.m.hints() {
		if k.key == "c" {
			c = k
		}
	}
	require.Equal(t, "c", c.key)
	assert.True(t, h.m.dimmed(c), "c is dimmed, on or off (%s)", c.label)

	toFlows(h, fStates, "Placed")
	dim, lit = dimmedHints(h.m)
	assert.Subset(t, lit, []string{"x simulate", "enter diagram", "o in Domain"})
	assert.Subset(t, dim, []string{"n new state", "a add transition", "I/T initial/terminal", "r rename", "d delete"})

	toRules(h, "R-002")
	dim, lit = dimmedHints(h.m)
	assert.Subset(t, lit, []string{"t test", "T all tests", "S scaffold"})
	assert.Subset(t, dim, []string{"n new rule", "e edit", "d delete"})

	h.press("g", "s")
	_, lit = dimmedHints(h.m)
	assert.Subset(t, lit, []string{"w why matched", "p pending", "R recheck"})

	h.m.pj.hereArchived = false
	dim, _ = dimmedHints(h.m)
	assert.Empty(t, dim, "nothing is dimmed in a project that is not archived")
}
