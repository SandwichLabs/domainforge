//go:build !js

package tui

import (
	"fmt"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
)

// An object's Trace tab in Domain: the requirements it realises, the
// object, and every generated line that comes from it (gen locate: a
// generation in memory, so it needs nothing written). enter on a spec line
// opens it in Generate's Preview.

// locateState is the Trace tab's state.
type locateState struct {
	ref  string // the object the locations are for
	snap int    // the snapshot generation they are for
	busy bool
	out  *core.GenLocateOut
	err  []contract.Problem
	row  int // the cursor over the spec lines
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
func (m *Model) locateElem(tr *locateState, ref string) tea.Cmd {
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

// objectTrace is Domain's Trace tab for an object: requirements, the
// object, the generated lines that come from it.
func (m *Model) objectTrace(iw, ih int) []string {
	st, g := m.st, m.g
	c, o := m.selObject()
	var out []string
	out = append(out, " "+st.bold.Render("Requirements"))
	if len(o.Requirements) == 0 {
		out = append(out, "   "+st.muted.Render("none linked "+g.dash+" L links one"))
	}
	for _, id := range o.Requirements {
		title, status := "", ""
		for _, q := range m.snap.doc.Requirements {
			if q.ID == id {
				title, status = deref(q.Title), deref(q.Status)
			}
		}
		out = append(out, "   "+st.muted.Render(oneLine(id))+" "+st.text.Render(oneLine(title))+"  "+m.statusGlyph(status, false)+" "+st.muted.Render(oneLine(status)))
	}
	gl, _ := g.kind(deref(o.Kind))
	file := ""
	if d := m.detailFor(); d.object != nil {
		file = d.object.File
	}
	out = append(out, "   "+st.muted.Render(g.arrow), " "+st.bold.Render("Object"),
		"   "+st.accent.Render(gl)+" "+st.text.Render(oneLine(objRef(c, o)))+"  "+st.muted.Render(oneLine(file)),
		"   "+st.muted.Render(g.arrow))
	tr := m.trace
	loc := m.traceShown()
	switch {
	case loc == nil && len(tr.err) > 0 && tr.ref == m.selRef():
		return append(out, " "+st.er.Render(fitStyled(g.errG+" "+oneLine(tr.err[0].Message), iw-2, g.ellipsis)))
	case loc == nil || tr.busy:
		return append(out, " "+st.bold.Render("Spec lines")+"  "+st.accent.Render(m.spinGlyph())+" "+st.muted.Render("generating in memory"+g.ellipsis))
	}
	out = append(out, " "+st.bold.Render("Spec lines")+st.muted.Render(fmt.Sprintf("  %d %s enter opens one in Generate %s Preview", len(loc.Locations), g.dot, g.crumb)))
	if len(loc.Locations) == 0 {
		return append(out, "   "+st.muted.Render("No target generates anything from it."))
	}
	head := len(out)
	var rows []string
	for i, l := range loc.Locations {
		cur := m.focus == focusMain && i == tr.row
		mark := "  "
		if cur {
			mark = st.accent.Render(g.cursor) + " "
		}
		span := oneLine(l.File) + ":" + strconv.Itoa(l.From)
		if l.To > l.From {
			span += "-" + strconv.Itoa(l.To)
		}
		label := oneLine(l.Label)
		if l.Direct {
			label = oneLine(l.Kind)
		}
		left := mark + st.on(st.text, cur).Render(span) + st.on(st.muted, cur).Render("  "+oneLine(strings.TrimSpace(l.Text)))
		rows = append(rows, " "+m.row(left, st.on(st.muted, cur).Render(label), iw-3, cur))
	}
	vis := max(ih-head, 1)
	start := window(tr.row, 0, len(rows), vis)
	return append(out, rows[start:]...)
}
