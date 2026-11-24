//go:build !js

package tui

// Mouse (tui.mouse): a click focuses the panel, row or tab under the
// pointer, the wheel scrolls what is under it, in every workspace; the
// header's counts open the problems and the workspace tabs switch. The
// clickable boxes are recorded while the frame is laid out (frame, from
// Update), from the same layout that draws it, so they always match what
// is on the screen. Selecting text is the terminal's: shift+drag in most.

import (
	"slices"

	tea "charm.land/bubbletea/v2"
)

// hit is a clickable box of the current frame. click gets the pointer's
// position; wheel the direction (1 down, -1 up). Later hits lie on top.
type hit struct {
	r     rect
	click func(m *Model, x, y int) tea.Cmd
	wheel func(m *Model, d int) tea.Cmd
}

func (m *Model) addHit(h hit) {
	if h.r.w > 0 && h.r.h > 0 {
		m.hits = append(m.hits, h)
	}
}

// spans are the cell ranges [x0, x1) of parts drawn side by side from x,
// sep cells apart.
func spans(x int, parts []string, sep int) [][2]int {
	out := make([][2]int, 0, len(parts))
	for _, p := range parts {
		w := width(p)
		out = append(out, [2]int{x, x + w})
		x += w + sep
	}
	return out
}

// addTabHits makes each tab of a tab row (spans relative to x0, on row y,
// clipped to clip) switch to it.
func (m *Model) addTabHits(x0, y int, sp [][2]int, clip rect, set func(m *Model, i int) tea.Cmd) {
	for i, s := range sp {
		a, b := x0+s[0], min(x0+s[1], clip.x+clip.w-1)
		if b <= a || y < clip.y || y >= clip.y+clip.h {
			continue
		}
		i := i
		m.addHit(hit{r: rect{a, y, b - a, 1}, click: func(m *Model, _, _ int) tea.Cmd { return set(m, i) }})
	}
}

// frameHits records the boxes every workspace shares: the header's
// counts and the workspace tabs.
func (m *Model) frameHits() {
	if m.countsX > 0 {
		m.addHit(hit{r: rect{m.countsX, 0, m.w - m.countsX, 1}, click: func(m *Model, _, _ int) tea.Cmd {
			m.openProblems()
			return nil
		}})
	}
	for i, s := range m.wsSpans {
		i := i
		m.addHit(hit{r: rect{s[0], 1, s[1] - s[0], 1}, click: func(m *Model, _, _ int) tea.Cmd {
			m.ws = i
			return nil
		}})
	}
}

// listRow is the list index under y in a panel at r whose rows start on
// its first inner line, drawn from offset; ok is false off the rows.
func listRow(r rect, y, offset, n int) (int, bool) {
	k := y - r.y - 1
	if k < 0 || k >= r.h-2 || offset+k >= n {
		return 0, false
	}
	return offset + k, true
}

// domainHits records Domain's boxes: the four lists and the main pane
// with its tabs.
func (m *Model) domainHits() {
	for p := range 4 {
		r := m.rects[p]
		p := p
		m.addHit(hit{r: r,
			click: func(m *Model, _, y int) tea.Cmd {
				ls := &m.lists[p]
				if i, ok := listRow(r, y, ls.offset, len(m.names(p))); ok && i != ls.cursor {
					ls.cursor = i
					m.scroll, m.fieldCur.row, m.lcCur.row, m.ruleCur.row = 0, 0, 0, 0
				}
				m.lastList = p
				return m.focusPanel(p)
			},
			wheel: func(m *Model, d int) tea.Cmd {
				m.focus = p
				return m.moveCursor(d)
			}})
	}
	r := m.rects[focusMain]
	m.addHit(hit{r: r,
		click: func(m *Model, _, _ int) tea.Cmd {
			if m.selKind() == "" {
				return nil
			}
			m.focus = focusMain
			return nil
		},
		wheel: func(m *Model, d int) tea.Cmd {
			if m.selKind() == "" {
				return nil
			}
			m.focus = focusMain
			return m.mainWheel(d)
		}})
	if kind := m.selKind(); kind != "" && (m.form == nil || m.form.row) {
		m.addTabHits(r.x+2, r.y+2, m.tabSpans, r, func(m *Model, i int) tea.Cmd {
			if m.selKind() != kind {
				return nil
			}
			m.tabs[kind] = i
			m.scroll, m.fieldCol = 0, 0
			m.focus = focusMain
			return nil
		})
	}
}

// mainWheel scrolls Domain's main pane: the row cursor of a table tab,
// else the text.
func (m *Model) mainWheel(d int) tea.Cmd {
	switch {
	case m.inFields():
		_, o := m.selObject()
		m.fieldCur.row = moveRow(m.fieldCur.row, d, len(o.Fields))
		m.syncField()
	case m.inSources():
		p := m.domainSources()
		rows := srcKeys(sourceRows(p.holders))
		p.cur.row = moveRow(p.cur.row, d, len(rows))
		p.cur.sync(rows)
	case m.inTab("Lifecycle"):
		m.lcCur.row = moveRow(m.lcCur.row, d, len(m.lcRows()))
		m.syncBehaviour()
	case m.inTab("Rules"):
		m.ruleCur.row = moveRow(m.ruleCur.row, d, len(m.ruleRows()))
		m.syncBehaviour()
	case m.inTab("Trace"):
		k := "j"
		if d < 0 {
			k = "k"
		}
		cmd, _ := m.traceKey(tea.KeyPressMsg{Code: rune(k[0]), Text: k})
		return cmd
	default:
		m.scroll = max(m.scroll+d, 0)
	}
	return nil
}

// schemaMainWheel scrolls Schema's main pane: the batch view's or the
// mapping view's cursor, else the focused term's text.
func (m *Model) schemaMainWheel(d int) tea.Cmd {
	down := tea.KeyPressMsg{Code: 'j', Text: "j"}
	if d < 0 {
		down = tea.KeyPressMsg{Code: 'k', Text: "k"}
	}
	switch {
	case m.sch.batch.on:
		m.sch.focus = focusMain
		cmd, _ := m.batchKey(down)
		return cmd
	case m.sch.mapv.on:
		m.sch.focus = focusMain
		cmd, _ := m.mappingKey(down)
		return cmd
	case m.focusTerm() == "":
		return nil
	}
	m.sch.focus = focusMain
	return m.schemaMove(d)
}

// schemaHits records Schema's boxes: Search (its result rows), Hierarchy,
// In this project, and the main pane with its tabs.
func (m *Model) schemaHits() {
	s := &m.sch
	if r := m.rects[sSearch]; r.w > 0 {
		m.addHit(hit{r: r,
			click: func(m *Model, _, y int) tea.Cmd {
				if i, ok := m.resultAt(r, y); ok {
					return m.schemaSelect(sSearch, i)
				}
				return m.schemaFocus(sSearch)
			},
			wheel: func(m *Model, d int) tea.Cmd {
				m.sch.focus = sSearch
				return m.schemaMove(d)
			}})
	}
	for _, p := range []int{sHier, sProject} {
		r := m.rects[p]
		p := p
		m.addHit(hit{r: r,
			click: func(m *Model, _, y int) tea.Cmd {
				off, n := s.hOffset, len(m.hierRows())
				if p == sProject {
					off, n = s.pOffset, len(m.projectRows())
				}
				if i, ok := listRow(r, y, off, n); ok {
					return m.schemaSelect(p, i)
				}
				return m.schemaFocus(p)
			},
			wheel: func(m *Model, d int) tea.Cmd {
				m.sch.focus = p
				return m.schemaMove(d)
			}})
	}
	r := m.rects[focusMain]
	m.addHit(hit{r: r,
		click: func(m *Model, _, _ int) tea.Cmd {
			if m.focusTerm() == "" && !m.sch.mapv.on && !m.sch.batch.on {
				return nil
			}
			return m.schemaFocus(focusMain)
		},
		wheel: (*Model).schemaMainWheel})
	if !s.mapv.on && !s.batch.on && m.focusTerm() != "" && m.form == nil {
		m.addTabHits(r.x+2, r.y+3, m.tabSpans, r, func(m *Model, i int) tea.Cmd {
			tabs := m.schemaTabs()
			if i >= len(tabs) {
				return nil
			}
			m.sch.tab[tabSet(tabs)] = i
			m.sch.scroll = 0
			return m.schemaFocus(focusMain)
		})
	}
}

// resultAt is the search hit drawn on row y of the Search panel at r:
// results start under the query line and the subtitle, from the scroll
// offset, with the focused hit's why lines under it.
func (m *Model) resultAt(r rect, y int) (int, bool) {
	s := &m.sch
	k := y - r.y - 3
	if k < 0 || len(s.res) == 0 {
		return 0, false
	}
	why := 0
	if s.why && s.cursor < len(s.res) && s.sel != "" {
		why = len(m.whyLines(s.res[s.cursor], r.w-2))
	}
	line := 0
	for i := s.offset; i < len(s.res); i++ {
		if k == line {
			return i, true
		}
		line++
		if i == s.cursor {
			if k < line+why {
				return i, true // its why
			}
			line += why
		}
		if line > k {
			break
		}
	}
	return 0, false
}

// schemaSelect focuses a Schema list and puts its cursor on row i.
func (m *Model) schemaSelect(p, i int) tea.Cmd {
	s := &m.sch
	s.focus = p
	switch p {
	case sSearch:
		s.cursor = i
		s.last = sSearch
		m.hitChanged()
	case sHier:
		s.hCursor = i
		s.last = sHier
	case sProject:
		s.pCursor = i
		s.last = sProject
	}
	s.mapv.on, s.batch.on = false, false
	s.scroll = 0
	return m.termCmd(m.focusTerm())
}

// generateHits records Generate's boxes: Targets, Outputs and History
// (their rows), and the main pane with its tabs.
func (m *Model) generateHits() {
	gw := &m.gw
	for p := range numGenPanels {
		r := m.rects[p]
		p := p
		m.addHit(hit{r: r,
			click: func(m *Model, _, y int) tea.Cmd {
				m.genFocus(p)
				switch p {
				case gTargets:
					if i, ok := listRow(r, y, 0, m.targetRows()); ok {
						return m.genMove(i - gw.tCur)
					}
				case gOutputs:
					n := len(m.genFiles())
					if i, ok := listRow(rect{r.x, r.y, r.w, r.h - 1}, y, window(gw.outCur.row, 0, n, r.h-3), n); ok {
						return m.genMove(i - gw.outCur.row)
					}
				case gHistory:
					n := len(gw.history)
					if i, ok := listRow(r, y, window(gw.hCur, 0, n, r.h-2), n); ok {
						return m.genMove(i - gw.hCur)
					}
				}
				return nil
			},
			wheel: func(m *Model, d int) tea.Cmd {
				m.genFocus(p)
				return m.genMove(d)
			}})
	}
	r := m.rects[focusMain]
	m.addHit(hit{r: r,
		click: func(m *Model, _, _ int) tea.Cmd {
			m.genFocus(focusMain)
			return nil
		},
		wheel: func(m *Model, d int) tea.Cmd {
			m.genFocus(focusMain)
			return m.genMove(d)
		}})
	if m.form == nil {
		m.addTabHits(r.x+2, r.y+2, m.tabSpans, r, func(m *Model, i int) tea.Cmd {
			m.genSetTab(i)
			m.genFocus(focusMain)
			return nil
		})
		// The Settings rows drawn (genMain records where): a click
		// selects one.
		for _, sh := range gw.setHits {
			k := sh.key
			m.addHit(hit{r: rect{r.x + 1, r.y + 1 + sh.y, r.w - 2, 1}, click: func(m *Model, _, _ int) tea.Cmd {
				m.genFocus(focusMain)
				m.gw.setKey = k
				return nil
			}})
		}
	}
}

// flowsHits records Flows' boxes: the four lists (their rows), and the
// main pane with a machine's tabs.
func (m *Model) flowsHits() {
	fw := &m.fw
	for p := range numFlowPanels {
		r := m.rects[p]
		p := p
		m.addHit(hit{r: r,
			click: func(m *Model, _, y int) tea.Cmd {
				fw := &m.fw
				n := len(m.fwItems(p))
				if i, ok := listRow(r, y, window(fw.cur[p].row, 0, n, r.h-2), n); ok && i != fw.cur[p].row {
					m.fwFocus(p)
					m.fwMove(i - fw.cur[p].row)
				}
				m.fwFocus(p)
				return nil
			},
			wheel: func(m *Model, d int) tea.Cmd {
				m.fwFocus(p)
				m.fwMove(d)
				return nil
			}})
	}
	r := m.rects[focusMain]
	m.addHit(hit{r: r,
		click: func(m *Model, _, _ int) tea.Cmd {
			m.fwFocus(focusMain)
			return nil
		},
		wheel: func(m *Model, d int) tea.Cmd {
			m.fwFocus(focusMain)
			m.fwMove(d)
			return nil
		}})
	if !fw.flowShown && m.fwMachine() != nil && (m.form == nil || m.form.row) {
		m.addTabHits(r.x+2, r.y+2, m.tabSpans, r, func(m *Model, i int) tea.Cmd {
			m.fw.tab, m.fw.voff, m.fw.follow = i, 0, true
			m.fwFocus(focusMain)
			return nil
		})
	}
}

// onClick runs the click of the topmost box under the pointer.
func (m *Model) onClick(ms tea.Mouse) tea.Cmd {
	if ms.Button != tea.MouseLeft || !m.mouseOK() {
		return nil
	}
	for _, h := range slices.Backward(m.hits) {
		if h.click != nil && h.r.has(ms.X, ms.Y) {
			return h.click(m, ms.X, ms.Y)
		}
	}
	return nil
}

// mouseOK reports whether the mouse may move focus: only in NORMAL mode
// with no overlay or pending prefix.
func (m *Model) mouseOK() bool {
	return m.mode() == modeNormal && m.overlay == overlayNone && !m.pendingG
}

// onWheel scrolls the box under the pointer.
func (m *Model) onWheel(ms tea.Mouse) tea.Cmd {
	if !m.mouseOK() {
		return nil
	}
	d := 1
	switch ms.Button {
	case tea.MouseWheelUp:
		d = -1
	case tea.MouseWheelDown:
	default:
		return nil
	}
	for _, h := range slices.Backward(m.hits) {
		if h.wheel != nil && h.r.has(ms.X, ms.Y) {
			return h.wheel(m, d)
		}
	}
	return nil
}

// rulesHits records Rules' boxes: the three lists (their rows), and the
// main pane with a rule's tabs.
func (m *Model) rulesHits() {
	for p := range numRulePanels {
		r := m.rects[p]
		p := p
		m.addHit(hit{r: r,
			click: func(m *Model, _, y int) tea.Cmd {
				rw := &m.rw
				n := len(m.rwItems(p))
				m.rwFocus(p)
				if i, ok := listRow(r, y, window(rw.cur[p].row, 0, n, r.h-2), n); ok && i != rw.cur[p].row {
					m.rwMove(i - rw.cur[p].row)
				}
				return nil
			},
			wheel: func(m *Model, d int) tea.Cmd {
				m.rwFocus(p)
				m.rwMove(d)
				return nil
			}})
	}
	r := m.rects[focusMain]
	m.addHit(hit{r: r,
		click: func(m *Model, _, _ int) tea.Cmd {
			if m.rwRule() != nil {
				m.rwFocus(focusMain)
			}
			return nil
		},
		wheel: func(m *Model, d int) tea.Cmd {
			if m.rwRule() != nil {
				m.rwFocus(focusMain)
				m.rwMove(d)
			}
			return nil
		}})
	if m.rwRule() != nil && (m.form == nil || m.form.row) {
		m.addTabHits(r.x+2, r.y+3, m.tabSpans, r, func(m *Model, i int) tea.Cmd {
			m.rw.tab, m.rw.scroll = i, 0
			m.rwFocus(focusMain)
			return nil
		})
	}
}
