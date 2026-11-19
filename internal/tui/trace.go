//go:build !js

package tui

import (
	"strconv"

	tea "charm.land/bubbletea/v2"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
)

// An object's Trace tab in Domain: the requirements it realises, the
// object, and every generated line that comes from it (gen locate: a
// generation in memory, so it needs nothing written). enter on a spec line
// opens it in Generate's Preview.

// domainTrace is the Trace tab's state.
type domainTrace struct {
	ref  string // the object the locations are for
	snap int    // the snapshot generation they are for
	busy bool
	out  *core.GenLocateOut
	err  []contract.Problem
	row  int // the cursor over the spec lines
}

// genWait reports whether a key acts on Generate's dry run while the one
// shown is not the current snapshot's: it waits in the input buffer (and
// everything behind it) until the run lands, so w never writes what an
// older dry run showed and t never traces a stale line.
func (m *Model) genWait(msg tea.Msg) bool {
	k, ok := msg.(tea.KeyPressMsg)
	if !ok || m.form != nil || m.confirm != nil || m.pal != nil || m.overlay != overlayNone || m.snap.state != stateReady {
		return false
	}
	if m.setsTargets(k) {
		// Settings and [1]'s space act on the targets shown: they wait for
		// the current snapshot's, not for the dry run.
		return !m.targetsCurrent()
	}
	if m.genCurrent() {
		return false
	}
	switch k.String() {
	case "w", "c", "t", "enter", "J", "K":
		return true
	}
	return false
}

// traceWants loads the Trace tab's locations when it is shown.
func (m *Model) traceWants() tea.Cmd {
	if m.selKind() != kindObject || m.curTabName() != "Trace" {
		return nil
	}
	return m.locateElem(&m.trace, m.selRef())
}

// locateElem loads gen locate of the element ref into tr, once per snapshot:
// Domain's Trace tab and the Rules workspace's Output tab.
func (m *Model) locateElem(tr *domainTrace, ref string) tea.Cmd {
	if tr.busy || (tr.ref == ref && tr.snap == m.snap.gen) {
		return nil
	}
	tr.busy = true
	snap := m.snap.gen
	return readOp(m, m.ctx, core.GenLocate(), core.GenLocateIn{Element: ref}, func(m *Model, res core.Result[core.GenLocateOut], err error, _ string) tea.Cmd {
		tr.busy = false
		if tr.ref != ref {
			tr.row = 0
		}
		tr.ref, tr.snap = ref, snap
		if err != nil {
			tr.out, tr.err = nil, contract.ProblemsOf(err)
			return nil
		}
		out := res.Data
		tr.out, tr.err = &out, nil
		tr.row = min(tr.row, max(len(out.Locations)-1, 0))
		return nil
	})
}

// traceShown reports whether the Trace tab has the selected object's
// locations.
func (m *Model) traceShown() *core.GenLocateOut {
	if m.trace.ref != m.selRef() {
		return nil
	}
	return m.trace.out
}

// traceKey moves over the spec lines and opens one (enter).
func (m *Model) traceKey(k tea.KeyPressMsg) (tea.Cmd, bool) {
	out := m.traceShown()
	n := 0
	if out != nil {
		n = len(out.Locations)
	}
	tr := &m.trace
	switch k.String() {
	case "j", "down":
		tr.row = min(tr.row+1, max(n-1, 0))
	case "k", "up":
		tr.row = max(tr.row-1, 0)
	case "<", "home":
		tr.row = 0
	case ">", "end":
		tr.row = max(n-1, 0)
	case "enter", "l", "right":
		if tr.row >= n {
			return m.say("No generated line comes from this object"), true
		}
		l := out.Locations[tr.row]
		return m.openGenerated(l.File, l.From), true
	default:
		return nil, false
	}
	return nil, true
}

// openGenerated shows a generated file's line in Generate's Preview, once
// the dry run has it.
func (m *Model) openGenerated(path string, line int) tea.Cmd {
	m.ws, m.jumping = wsGenerate, true
	m.gw.want = &genWant{path: path, line: line}
	if m.genCurrent() {
		m.syncOutputs()
	}
	return m.say("Generate " + m.g.crumb + " Preview " + m.g.crumb + " " + path + ":" + strconv.Itoa(line))
}
