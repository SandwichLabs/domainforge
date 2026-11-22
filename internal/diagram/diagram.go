// Package diagram lays out a state machine as a text graph, left to right,
// deterministically: one implementation for the TUI's Flows Diagram tab
// (which draws the canvas in its frame, golden-tested) and the
// playground's (the bridge's diagram, drawn in the page). Plain Go: it
// builds for js.
//
//   - Layers by BFS from the initial state (from the first state when none
//     is initial); states no chain reaches go in one last layer. Each layer
//     is a column of boxes, top-aligned, one row apart; the first layer in
//     declaration order, each next one by its first predecessor's position,
//     then declaration order.
//   - A transition to the next layer is drawn through the channel between
//     the two columns: out of a port on its source's right side, labelled
//     with its event (λ before it when guarded), along its own vertical
//     track, into a port on its target's left side (▶). One between states
//     of the same column loops back through the channel on its right into
//     the target's right side (◀). Every port has its own row, so labels
//     and segments never overlap; a crossing is ┼.
//   - Any other transition (a self loop, back to an earlier layer, out of
//     the unreachable layer) is listed under the graph.
//
// The canvas holds one rune per cell with a role, never styled strings, so
// cropping it never cuts an escape sequence. The focused state's box and
// the focused transition's path are drawn heavy, so the focus shows
// without color too.
package diagram

import (
	"slices"
	"sort"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/SandwichLabs/domainforge/internal/model"
)

// Cell roles.
const (
	RoleNone = iota
	RoleBox
	RoleName
	RoleEdge
	RoleLabel
	RoleGuard
	RoleFocus
	RoleInitial
	RoleTerminal
	RoleMuted
	RoleError
)

// Cell is one cell: one rune ("" is the tail of a wide one) and its role.
type Cell struct {
	S    string
	Role uint8
}

// Canvas is a grid of cells that grows as it is written.
type Canvas struct {
	Rows [][]Cell
}

// At is the cell at x, y (made, with the rows and cells before it).
func (c *Canvas) At(x, y int) *Cell {
	if x < 0 || y < 0 {
		return nil
	}
	for len(c.Rows) <= y {
		c.Rows = append(c.Rows, nil)
	}
	for len(c.Rows[y]) <= x {
		c.Rows[y] = append(c.Rows[y], Cell{S: " "})
	}
	return &c.Rows[y][x]
}

// Put writes s from x on row y, one cell per column (wide runes take two)
// and returns the column after it.
func (c *Canvas) Put(x, y int, s string, role uint8) int {
	for _, r := range s {
		w := ansi.StringWidth(string(r))
		if w <= 0 {
			continue
		}
		*c.At(x, y) = Cell{S: string(r), Role: role}
		if w == 2 {
			*c.At(x+1, y) = Cell{S: "", Role: role}
		}
		x += w
	}
	return x
}

// Get is the rune at x, y (a space off the canvas).
func (c *Canvas) Get(x, y int) string {
	if y < 0 || y >= len(c.Rows) || x < 0 || x >= len(c.Rows[y]) {
		return " "
	}
	return c.Rows[y][x].S
}

// Width is the widest row's width.
func (c *Canvas) Width() int {
	w := 0
	for _, r := range c.Rows {
		w = max(w, len(r))
	}
	return w
}

// Rect is a box on the canvas.
type Rect struct{ X, Y, W, H int }

// Other is a transition not drawn in the graph.
type Other struct {
	Tr   *model.DocTransition
	Kind string // "loop", "back" or "from unreachable"
}

// Diagram is a laid-out machine.
type Diagram struct {
	Canvas Canvas
	Boxes  map[string]Rect // each state's box, by name
	Other  []Other
	// EdgeRow is the row a drawn transition leaves its source on (its
	// label's row), EdgeX the column its label starts at, EdgeCells the
	// cells its path and label take as they are drawn when it is the
	// focus (heavy), by transition key (From:Event:To): the layout with no
	// focus, these cells written over it (role RoleFocus), is the layout
	// with that focus.
	EdgeRow   map[string]int
	EdgeX     map[string]int
	EdgeCells map[string][]EdgeCell
	Drawn     []string // the drawn transitions' keys, in drawing order
	// TooLarge: a cap of Options stopped the layout (Width and Height are
	// the canvas it would have needed when MaxCells did).
	TooLarge      bool
	Width, Height int
}

// EdgeCell is one cell of a focused transition: where, and its rune.
type EdgeCell struct {
	X, Y int
	S    string
}

// Glyphs are the text glyphs the diagram uses: ASCII picks the ASCII box
// and line set; the rest are the caller's (λ, ▸, ◉, …).
type Glyphs struct {
	ASCII                              bool
	Guard, Initial, Terminal, Ellipsis string
}

// lines are the box and line glyphs, light and heavy.
type lines struct {
	h, v, tl, tr, bl, br       string // boxes
	eh, ev, etl, etr, ebl, ebr string // edges (square corners)
	cross, right, left, tee    string
	fh, fv, ftl, ftr, fbl, fbr string // the focus: heavy
	ftee                       string
}

// BoxHeavy is how a focused state's box is drawn over the layout with no
// focus: each light glyph on its border mapped to the heavy one (a port's
// tee to the heavy side: the TUI draws no tee on a focused box), its name
// in RoleFocus. The layout with no focus, its box redrawn so, is the
// layout with that state the focus.
func BoxHeavy(ascii bool) map[string]string {
	l := newLines(ascii)
	return map[string]string{l.h: l.fh, l.v: l.fv, l.tl: l.ftl, l.tr: l.ftr, l.bl: l.fbl, l.br: l.fbr, l.tee: l.fv}
}

func newLines(ascii bool) lines {
	if ascii {
		return lines{h: "-", v: "|", tl: "+", tr: "+", bl: "+", br: "+",
			eh: "-", ev: "|", etl: "+", etr: "+", ebl: "+", ebr: "+",
			cross: "+", right: ">", left: "<", tee: "+",
			fh: "=", fv: "#", ftl: "#", ftr: "#", fbl: "#", fbr: "#", ftee: "#"}
	}
	return lines{h: "─", v: "│", tl: "╭", tr: "╮", bl: "╰", br: "╯",
		eh: "─", ev: "│", etl: "┌", etr: "┐", ebl: "└", ebr: "┘",
		cross: "┼", right: "▶", left: "◀", tee: "├",
		fh: "━", fv: "┃", ftl: "┏", ftr: "┓", fbl: "┗", fbr: "┛", ftee: "┣"}
}

// EdgeH is the horizontal edge glyph (the TUI's table rule).
func EdgeH(ascii bool) string { return newLines(ascii).eh }

// Diagram limits: names and labels are cut to these widths.
const (
	MaxBoxName = 22
	MaxLabel   = 18
)

// TrKey is a transition's name, From:Event:To.
func TrKey(t *model.DocTransition) string { return t.From + ":" + t.Event + ":" + t.To }

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}

// Layout lays out mach. focusState and focusTr (a transition key) are
// drawn heavy; either may be empty. clean makes model text safe for a
// cell (the TUI's oneLine, textsafe.OneLine).
func Layout(mach *model.DocMachine, g Glyphs, clean func(string) string, focusState, focusTr string) Diagram {
	return LayoutWith(mach, g, clean, Options{FocusState: focusState, FocusTr: focusTr})
}

// Options are a layout's: the focus, whether to record each drawn
// transition's focused cells (EdgeCells: the playground draws the focus
// itself; the TUI does not pay for it), and caps checked as it goes: the
// canvas's width × height before anything is drawn (MaxCells), and the
// recorded cells while edges are drawn (MaxEdgeCells), each stopping the
// layout with TooLarge set. Zero is no cap.
type Options struct {
	FocusState, FocusTr string
	EdgeCells           bool
	MaxCells            int
	MaxEdgeCells        int
}

// LayoutWith lays out mach with o.
func LayoutWith(mach *model.DocMachine, g Glyphs, clean func(string) string, o Options) Diagram {
	focusState, focusTr := o.FocusState, o.FocusTr
	d := Diagram{Boxes: map[string]Rect{}, EdgeRow: map[string]int{}, EdgeX: map[string]int{}, EdgeCells: map[string][]EdgeCell{}}
	if mach == nil || len(mach.States) == 0 {
		return d
	}
	l := &layout{mach: mach, g: g, clean: clean, dg: newLines(g.ASCII), focusState: focusState, focusTr: focusTr, d: &d,
		decl: map[string]int{}, layer: map[string]int{}, pos: map[string]int{}, boxY: map[string]int{},
		right: map[string][]*dEdge{}, left: map[string][]*dEdge{}, trackX: map[*dEdge]int{}, opts: o}
	for i, s := range mach.States {
		if _, dup := l.decl[s.Name]; !dup {
			l.decl[s.Name] = i
		}
	}
	l.layers()
	l.columns()
	l.classify()
	l.ports()
	l.place()
	// The canvas's size is known from the placement: over the cap, nothing
	// is drawn (no canvas is allocated).
	if w, h := l.extent(); o.MaxCells > 0 && w*h > o.MaxCells {
		d.TooLarge = true
		d.Width, d.Height = w, h
		return d
	}
	l.drawBoxes()
	// The focused edge last, so its heavy path shows over the others.
	slices.SortStableFunc(l.edges, func(a, b *dEdge) int {
		fa, fb := TrKey(a.tr) == focusTr, TrKey(b.tr) == focusTr
		switch {
		case fa == fb:
			return 0
		case fa:
			return 1
		}
		return -1
	})
	for _, e := range l.edges {
		l.drawEdge(e)
		if l.d.TooLarge {
			return d // the recorded cells passed their cap: stopped at once
		}
	}
	return d
}

// extent is the canvas's width and height the placement gives: the
// columns and their channels' tracks, the tallest column.
func (l *layout) extent() (int, int) {
	w, h := 0, 0
	for i, col := range l.cols {
		w = max(w, l.colX[i]+l.colW[i])
		for _, n := range col {
			h = max(h, l.boxY[n]+l.inner(n)+2)
		}
	}
	for _, x := range l.trackX {
		w = max(w, x+1)
	}
	return w, h
}

// layout is one diagram being laid out.
type layout struct {
	mach                *model.DocMachine
	g                   Glyphs
	clean               func(string) string
	dg                  lines
	focusState, focusTr string
	d                   *Diagram

	decl        map[string]int // declaration order
	layer       map[string]int
	last        int // the last layer
	unreachable bool
	cols        [][]string
	pos         map[string]int // position in its column
	edges       []*dEdge
	right, left map[string][]*dEdge // each box's ports, top to bottom
	boxY        map[string]int
	colX, colW  []int
	trackX      map[*dEdge]int
	opts        Options
	edgeCells   int // the cells recorded so far
}

// dEdge is a transition the graph draws.
type dEdge struct {
	tr         *model.DocTransition
	same       bool // within a column: back into the target's right side
	col        int  // the column it leaves
	srcY, dstY int
}

// layers numbers the states by BFS from the initial ones; the rest go in
// one last layer.
func (l *layout) layers() {
	var queue []string
	for _, s := range l.mach.States {
		if _, ok := l.layer[s.Name]; deref(s.Initial) && !ok {
			l.layer[s.Name] = 0
			queue = append(queue, s.Name)
		}
	}
	if len(queue) == 0 {
		l.layer[l.mach.States[0].Name] = 0
		queue = append(queue, l.mach.States[0].Name)
	}
	for len(queue) > 0 {
		from := queue[0]
		queue = queue[1:]
		for _, t := range l.mach.Transitions {
			_, known := l.decl[t.To]
			if _, seen := l.layer[t.To]; t.From == from && known && !seen {
				l.layer[t.To] = l.layer[from] + 1
				queue = append(queue, t.To)
			}
		}
	}
	for _, n := range l.layer {
		l.last = max(l.last, n)
	}
	for _, s := range l.mach.States {
		if _, ok := l.layer[s.Name]; !ok {
			l.layer[s.Name] = l.last + 1
			l.unreachable = true
		}
	}
	if l.unreachable {
		l.last++
	}
}

// columns orders each layer: the first by declaration, the next ones by
// their first predecessor's position, then declaration.
func (l *layout) columns() {
	l.cols = make([][]string, l.last+1)
	for i := range l.cols {
		var col []string
		for _, s := range l.mach.States {
			if l.layer[s.Name] == i && !slices.Contains(col, s.Name) {
				col = append(col, s.Name)
			}
		}
		if i > 0 && !(l.unreachable && i == l.last) {
			sort.SliceStable(col, func(a, b int) bool {
				fa, fb := l.firstPred(col[a], i), l.firstPred(col[b], i)
				if fa != fb {
					return fa < fb
				}
				return l.decl[col[a]] < l.decl[col[b]]
			})
		}
		for j, n := range col {
			l.pos[n] = j
		}
		l.cols[i] = col
	}
}

// firstPred is the position of n's first predecessor in layer i-1.
func (l *layout) firstPred(n string, i int) int {
	best := 1 << 30
	for _, t := range l.mach.Transitions {
		if p, ok := l.pos[t.From]; ok && t.To == n && l.layer[t.From] == i-1 {
			best = min(best, p)
		}
	}
	return best
}

// classify sorts the transitions: drawn (to the next layer, or within a
// column) or listed under the graph.
func (l *layout) classify() {
	seen := map[string]bool{}
	for _, t := range l.mach.Transitions {
		_, fromOK := l.decl[t.From]
		_, toOK := l.decl[t.To]
		key := TrKey(t)
		if seen[key] || !fromOK || !toOK {
			continue // a duplicate, or a state that is not there: validate reports it
		}
		seen[key] = true
		from, to := l.layer[t.From], l.layer[t.To]
		switch {
		case t.From == t.To:
			l.d.Other = append(l.d.Other, Other{t, "loop"})
		case l.unreachable && from == l.last:
			l.d.Other = append(l.d.Other, Other{t, "from unreachable"})
		case to == from+1:
			l.edges = append(l.edges, &dEdge{tr: t, col: from})
		case to == from:
			l.edges = append(l.edges, &dEdge{tr: t, col: from, same: true})
		default:
			l.d.Other = append(l.d.Other, Other{t, "back"})
		}
	}
	for _, e := range l.edges {
		l.right[e.tr.From] = append(l.right[e.tr.From], e)
		if e.same {
			l.right[e.tr.To] = append(l.right[e.tr.To], e)
		} else {
			l.left[e.tr.To] = append(l.left[e.tr.To], e)
		}
	}
}

// inner is a box's inner height: a row per port on its busier side.
func (l *layout) inner(n string) int { return max(1, len(l.right[n]), len(l.left[n])) }

// ports places the boxes' rows, then orders each box's ports by the row
// of the box at the other end, and gives each edge its rows.
func (l *layout) ports() {
	for _, col := range l.cols {
		y := 0
		for _, n := range col {
			l.boxY[n] = y
			y += l.inner(n) + 3
		}
	}
	other := func(e *dEdge, n string) (string, int) {
		if e.tr.From == n {
			return e.tr.To, 0
		}
		return e.tr.From, 1
	}
	for _, col := range l.cols {
		for _, n := range col {
			for _, ps := range [][]*dEdge{l.right[n], l.left[n]} {
				sort.SliceStable(ps, func(a, b int) bool {
					na, oa := other(ps[a], n)
					nb, ob := other(ps[b], n)
					switch {
					case l.boxY[na] != l.boxY[nb]:
						return l.boxY[na] < l.boxY[nb]
					case oa != ob:
						return oa < ob
					}
					return l.decl[na] < l.decl[nb]
				})
			}
			for i, e := range l.right[n] {
				if e.tr.From == n {
					e.srcY = l.boxY[n] + 1 + i
				} else {
					e.dstY = l.boxY[n] + 1 + i
				}
			}
			for i, e := range l.left[n] {
				e.dstY = l.boxY[n] + 1 + i
			}
		}
	}
}

// label is an edge's label: its event, λ first when guarded.
func (l *layout) label(t *model.DocTransition) string {
	s := l.clean(t.Event)
	if deref(t.Guard) != "" {
		s = l.g.Guard + " " + s
	}
	return TruncRight(s, MaxLabel, l.g.Ellipsis)
}

// state is the state named n.
func (l *layout) state(n string) *model.DocState {
	for _, s := range l.mach.States {
		if s.Name == n {
			return s
		}
	}
	return nil
}

// name is a box's text: ▸ or ◉ (or both) before the state's name, a long
// name cut in the middle so both ends show (Awaiting…Confirmation).
func (l *layout) name(n string) string {
	lead := ""
	if st := l.state(n); st != nil {
		if deref(st.Initial) {
			lead = l.g.Initial
		}
		if deref(st.Terminal) {
			lead += l.g.Terminal
		}
		if lead != "" {
			lead += " "
		}
	}
	return lead + TruncMid(l.clean(n), MaxBoxName-ansi.StringWidth(lead), l.g.Ellipsis, 1, 2)
}

// place gives each column its x and width, and each channel's edges their
// tracks.
func (l *layout) place() {
	x := 0
	l.colX, l.colW = make([]int, len(l.cols)), make([]int, len(l.cols))
	for i, col := range l.cols {
		w := 0
		for _, n := range col {
			w = max(w, ansi.StringWidth(l.name(n))+4)
		}
		l.colX[i], l.colW[i] = x, w
		x += w
		var ch []*dEdge
		lw := 0
		for _, e := range l.edges {
			if e.col == i {
				ch = append(ch, e)
				lw = max(lw, ansi.StringWidth(l.label(e.tr)))
			}
		}
		ch = trackOrder(ch, func(e *dEdge) (left []int, right int, key [2]int) {
			if e.same {
				return []int{e.srcY, e.dstY}, -1, [2]int{e.srcY, e.dstY}
			}
			return []int{e.srcY}, e.dstY, [2]int{e.srcY, e.dstY}
		})
		for k, e := range ch {
			l.trackX[e] = x + 2 + lw + 1 + k
		}
		if i < len(l.cols)-1 || len(ch) > 0 {
			x += 2 + lw + 1 + len(ch) + 2
		}
	}
}

// drawBoxes draws every state's box, the focused one heavy.
func (l *layout) drawBoxes() {
	cv, dg := &l.d.Canvas, l.dg
	for i, col := range l.cols {
		for _, n := range col {
			bx, by, bw, bh := l.colX[i], l.boxY[n], l.colW[i], l.inner(n)+2
			l.d.Boxes[n] = Rect{bx, by, bw, bh}
			h, v, tl, tr, bl, br, role := dg.h, dg.v, dg.tl, dg.tr, dg.bl, dg.br, uint8(RoleBox)
			if n == l.focusState {
				h, v, tl, tr, bl, br, role = dg.fh, dg.fv, dg.ftl, dg.ftr, dg.fbl, dg.fbr, RoleFocus
			}
			cv.Put(bx, by, tl+strings.Repeat(h, bw-2)+tr, role)
			for r := 1; r < bh-1; r++ {
				cv.Put(bx, by+r, v, role)
				cv.Put(bx+1, by+r, strings.Repeat(" ", bw-2), RoleNone)
				cv.Put(bx+bw-1, by+r, v, role)
			}
			cv.Put(bx, by+bh-1, bl+strings.Repeat(h, bw-2)+br, role)
			cv.Put(bx+2, by+1, l.name(n), l.nameRole(n))
		}
	}
}

func (l *layout) nameRole(n string) uint8 {
	st := l.state(n)
	switch {
	case n == l.focusState:
		return RoleFocus
	case st != nil && deref(st.Initial):
		return RoleInitial
	case st != nil && deref(st.Terminal):
		return RoleTerminal
	}
	return RoleName
}

// edgePen is how one edge is drawn: light, or heavy when focused.
type edgePen struct {
	focus  bool
	h, v   string
	role   uint8
	cv     *Canvas
	put    func(x, y int, s string, role uint8) int // the canvas's Put, or a recorder
	dg     lines
	up     bool // the target is above the source
	level  bool // on one row
	trackX int
}

func (p edgePen) hline(x0, x1, y int) {
	for x := x0; x <= x1; x++ {
		if c := p.cv.Get(x, y); !p.focus && (c == p.dg.ev || c == p.dg.fv) {
			p.put(x, y, p.dg.cross, RoleEdge)
		} else {
			p.put(x, y, p.h, p.role)
		}
	}
}

func (p edgePen) vline(x, y0, y1 int) {
	if y0 > y1 {
		y0, y1 = y1, y0
	}
	for y := y0; y <= y1; y++ {
		if c := p.cv.Get(x, y); !p.focus && (c == p.dg.eh || c == p.dg.fh) {
			p.put(x, y, p.dg.cross, RoleEdge)
		} else {
			p.put(x, y, p.v, p.role)
		}
	}
}

// corner draws the track's turn on row y: where the line comes in from
// the left (top) or leaves to the right or the left.
func (p edgePen) corner(y int, top, toRight bool) {
	dg := p.dg
	c := ""
	switch {
	case p.level:
		c = p.h
	case top && !p.up:
		c = pick(p.focus, dg.ftr, dg.etr) // ┐ down
	case top:
		c = pick(p.focus, dg.fbr, dg.ebr) // ┘ up
	case toRight && !p.up:
		c = pick(p.focus, dg.fbl, dg.ebl) // └ then right
	case toRight:
		c = pick(p.focus, dg.ftl, dg.etl) // ┌ then right
	case !p.up:
		c = pick(p.focus, dg.fbr, dg.ebr) // ┘ then left
	default:
		c = pick(p.focus, dg.ftr, dg.etr) // ┐ then left
	}
	p.put(p.trackX, y, c, p.role)
}

// drawEdge draws one transition: out of its source's port, labelled, along
// its track, into its target's port; and records the cells it takes when
// it is the focus (a dry draw, heavy, that writes nothing).
func (l *layout) drawEdge(e *dEdge) {
	key := TrKey(e.tr)
	cv := &l.d.Canvas
	l.edge(e, key == l.focusTr, cv.Put)
	srcX := l.colX[e.col] + l.colW[e.col] - 1
	l.d.EdgeRow[key], l.d.EdgeX[key] = e.srcY, srcX+2
	l.d.Drawn = append(l.d.Drawn, key)
	if !l.opts.EdgeCells {
		return
	}
	var cells []EdgeCell
	l.edge(e, true, func(x, y int, s string, _ uint8) int {
		for _, r := range s {
			w := ansi.StringWidth(string(r))
			if w <= 0 {
				continue
			}
			if l.opts.MaxEdgeCells > 0 && l.edgeCells >= l.opts.MaxEdgeCells {
				l.d.TooLarge = true
				return x
			}
			l.edgeCells++
			cells = append(cells, EdgeCell{x, y, string(r)})
			x += w
		}
		return x
	})
	l.d.EdgeCells[key] = cells
}

// edge draws e through put, heavy when focus.
func (l *layout) edge(e *dEdge, focus bool, put func(x, y int, s string, role uint8) int) {
	dg := l.dg
	p := edgePen{focus: focus, h: dg.eh, v: dg.ev, role: RoleEdge, cv: &l.d.Canvas, put: put, dg: dg,
		up: e.dstY < e.srcY, level: e.dstY == e.srcY, trackX: l.trackX[e]}
	if focus {
		p.h, p.v, p.role = dg.fh, dg.fv, RoleFocus
	}
	srcX := l.colX[e.col] + l.colW[e.col] - 1 // the source's right border
	tx := p.trackX
	p.hline(srcX+1, tx, e.srcY)
	p.vline(tx, e.srcY, e.dstY)
	p.corner(e.srcY, true, true)
	if e.same {
		p.hline(srcX+2, tx, e.dstY)
		p.corner(e.dstY, false, false)
		put(srcX+1, e.dstY, dg.left, p.role)
	} else {
		tgt := l.colX[e.col+1]
		p.hline(tx, tgt-2, e.dstY)
		p.corner(e.dstY, false, true)
		put(tgt-1, e.dstY, dg.right, p.role)
	}
	l.drawLabel(e, srcX, focus, put)
}

// drawLabel writes an edge's label after a short stub on its source row,
// and marks the port on the box.
func (l *layout) drawLabel(e *dEdge, srcX int, focus bool, put func(x, y int, s string, role uint8) int) {
	cv, dg := &l.d.Canvas, l.dg
	lr, gr := uint8(RoleLabel), uint8(RoleGuard)
	if focus {
		lr, gr = RoleFocus, RoleFocus
	}
	text, lx := l.label(e.tr), srcX+2
	if deref(e.tr.Guard) != "" {
		lx = put(lx, e.srcY, l.g.Guard, gr)
		text = strings.TrimPrefix(text, l.g.Guard)
	}
	put(lx, e.srcY, text, lr)
	switch {
	case focus:
		put(srcX, e.srcY, dg.ftee, RoleFocus)
	case cv.Get(srcX, e.srcY) == dg.v:
		put(srcX, e.srcY, dg.tee, RoleBox)
	}
}

func pick(heavy bool, a, b string) string {
	if heavy {
		return a
	}
	return b
}

// TruncRight cuts s to w cells, ending in ell when cut.
func TruncRight(s string, w int, ell string) string {
	if ansi.StringWidth(s) <= w {
		return s
	}
	return ansi.Truncate(s, w, ell)
}

// TruncMid shortens s to w cells with ell in the middle, so both ends
// show; num/den of the room goes to the tail.
func TruncMid(s string, w int, ell string, num, den int) string {
	sw, ew := ansi.StringWidth(s), ansi.StringWidth(ell)
	if sw <= w {
		return s
	}
	if w <= ew+2 {
		return TruncRight(s, w, ell)
	}
	keep := w - ew
	head := ansi.Truncate(s, keep-keep*num/den, "")
	room := keep - ansi.StringWidth(head)
	cut := sw - room
	tail := ansi.TruncateLeft(s, cut, "")
	for ansi.StringWidth(tail) > room && cut < sw { // a wide rune at the cut: cut it whole
		cut++
		tail = ansi.TruncateLeft(s, cut, "")
	}
	return head + ell + tail
}

// trackOrder orders a channel's edges, one track each from the left: an
// edge whose segment ends at its track from the left on a row (its source
// row; a same-column edge's target row too) goes before any edge whose
// segment starts at its track and runs right on that row (a forward
// edge's target row), so no two segments share a row. Otherwise by key;
// a cycle (rare) falls back to key order.
func trackOrder[E any](es []E, rows func(E) (left []int, right int, key [2]int)) []E {
	n := len(es)
	before, indeg := trackPrecedence(es, rows)
	less := func(a, b int) bool {
		_, _, ka := rows(es[a])
		_, _, kb := rows(es[b])
		if ka != kb {
			return ka[0] < kb[0] || (ka[0] == kb[0] && ka[1] < kb[1])
		}
		return a < b
	}
	done := make([]bool, n)
	out := make([]E, 0, n)
	for len(out) < n {
		pick := smallest(n, func(i int) bool { return !done[i] && indeg[i] == 0 }, less)
		if pick < 0 { // a cycle: the smallest left
			pick = smallest(n, func(i int) bool { return !done[i] }, less)
		}
		done[pick] = true
		out = append(out, es[pick])
		for _, b := range before[pick] {
			indeg[b]--
		}
	}
	return out
}

// trackPrecedence lists, for each edge, the edges that must come after it,
// and how many must come before each.
func trackPrecedence[E any](es []E, rows func(E) (left []int, right int, key [2]int)) ([][]int, []int) {
	before := make([][]int, len(es))
	indeg := make([]int, len(es))
	for a := range es {
		la, _, _ := rows(es[a])
		for b := range es {
			if _, rb, _ := rows(es[b]); a != b && rb >= 0 && slices.Contains(la, rb) {
				before[a] = append(before[a], b)
				indeg[b]++
			}
		}
	}
	return before, indeg
}

// smallest is the least index i < n that ok accepts, by less; -1 if none.
func smallest(n int, ok func(int) bool, less func(a, b int) bool) int {
	pick := -1
	for i := range n {
		if ok(i) && (pick < 0 || less(i, pick)) {
			pick = i
		}
	}
	return pick
}
