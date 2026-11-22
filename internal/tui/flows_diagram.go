//go:build !js

package tui

// The Flows workspace's Diagram tab: a state machine laid out as a text
// graph by internal/diagram (one implementation, shared with the
// playground's Diagram), drawn here on the frame. The canvas holds one
// rune per cell with a role, never styled strings, so cropping it to the
// pane's width (horizontal scroll) never cuts an escape sequence.

import (
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	diag "github.com/SandwichLabs/domainforge/internal/diagram"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// Cell roles (internal/diagram's).
const (
	roleNone     = diag.RoleNone
	roleBox      = diag.RoleBox
	roleName     = diag.RoleName
	roleEdge     = diag.RoleEdge
	roleLabel    = diag.RoleLabel
	roleGuard    = diag.RoleGuard
	roleFocus    = diag.RoleFocus
	roleInitial  = diag.RoleInitial
	roleTerminal = diag.RoleTerminal
	roleMuted    = diag.RoleMuted
	roleError    = diag.RoleError
)

// canvas is internal/diagram's grid of cells.
type canvas = diag.Canvas

// renderCanvas draws rows [y0, y0+h) of c cropped to columns [x0, x0+w),
// each line exactly w cells. A wide rune cut by the crop becomes a space.
func renderCanvas(c *canvas, style func(role uint8) lipgloss.Style, x0, w, y0, h int) []string {
	var out []string
	for y := y0; y < y0+h && y < len(c.Rows); y++ {
		var b strings.Builder
		row := c.Rows[y]
		run, runRole := "", uint8(0)
		flush := func() {
			if run != "" {
				b.WriteString(style(runRole).Render(run))
				run = ""
			}
		}
		for x := x0; x < x0+w; x++ {
			cl := diag.Cell{S: " "}
			if x < len(row) {
				cl = row[x]
			}
			switch {
			case cl.S == "" && x == x0:
				cl.S = " " // the tail of a wide rune whose head is cropped
			case cl.S == "":
				continue
			case ansi.StringWidth(cl.S) == 2 && x == x0+w-1:
				cl.S = " " // a wide rune the right edge would cut
			}
			if cl.Role != runRole {
				flush()
				runRole = cl.Role
			}
			run += cl.S
		}
		flush()
		out = append(out, b.String())
	}
	return out
}

// diagram is a laid-out machine.
type diagram struct {
	cv    canvas
	boxes map[string]rect // each state's box, by name
	other []diagramEdge   // transitions not drawn in the graph
	// edgeRow is the row a drawn transition leaves its source on (its
	// label's row), by transition key.
	edgeRow map[string]int
	edgeX   map[string]int
}

type diagramEdge struct {
	tr   *model.DocTransition
	kind string // "loop", "back" or "from unreachable"
}

// Diagram limits: names and labels are cut to these widths.
const (
	maxBoxName = diag.MaxBoxName
	maxLabel   = diag.MaxLabel
)

// diagramGlyphs are the glyphs internal/diagram takes from the theme.
func diagramGlyphs(g glyphs) diag.Glyphs {
	return diag.Glyphs{ASCII: g.ascii, Guard: g.guard, Initial: g.initial, Terminal: g.terminal, Ellipsis: g.ellipsis}
}

// layoutDiagram lays out mach (internal/diagram). focusState and focusTr
// (a transition key) are drawn heavy; either may be empty.
func layoutDiagram(mach *model.DocMachine, g glyphs, focusState, focusTr string) diagram {
	l := diag.Layout(mach, diagramGlyphs(g), oneLine, focusState, focusTr)
	d := diagram{cv: l.Canvas, boxes: map[string]rect{}, edgeRow: l.EdgeRow, edgeX: l.EdgeX}
	for n, r := range l.Boxes {
		d.boxes[n] = rect{r.X, r.Y, r.W, r.H}
	}
	for _, o := range l.Other {
		d.other = append(d.other, diagramEdge{o.Tr, o.Kind})
	}
	return d
}

// truncRight cuts s to w cells, ending in ell when cut.
func truncRight(s string, w int, ell string) string { return diag.TruncRight(s, w, ell) }
