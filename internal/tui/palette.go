//go:build !js

package tui

import (
	"context"
	"slices"
	"sort"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"

	"github.com/SandwichLabs/domainforge/internal/core"
)

// The command palette (: or ctrl+p) is one fuzzy box over every TUI
// action, with its key and its CLI form, the model's elements (jump),
// schema.org types (once db status says a database is installed; the
// search reads the database only, lock-free) and recent picks. enter runs
// or jumps; tab previews (an element is selected in Domain behind the box).
// A command runs as its key does, in its workspace, so the palette adds no
// second path to any action.

// Palette groups, in the order they are listed.
const (
	grpRecent   = "Recent"
	grpCommands = "Commands"
	grpObjects  = "Objects"
	grpSchema   = "Schema types"
)

type palette struct {
	in      input
	cursor  int
	off     int
	hits    []core.SchemaHit
	hitsFor string
	cancel  context.CancelFunc
	note    string // what tab previewed
}

// palItem is one row of the palette.
type palItem struct {
	group, id   string
	label, kind string // kind: the right-hand detail of an element
	key, cli    string // a command's binding and CLI form
	run         func(m *Model) tea.Cmd
	preview     func(m *Model) string
	score       int
}

// openPalette opens the palette.
func (m *Model) openPalette() tea.Cmd {
	m.pal = &palette{}
	return nil
}

func (m *Model) closePalette() {
	if p := m.pal; p != nil && p.cancel != nil {
		p.cancel()
	}
	m.pal = nil
}

// paletteKey handles a key while the palette is open.
func (m *Model) paletteKey(k tea.KeyPressMsg) tea.Cmd {
	p := m.pal
	items := m.paletteItems()
	switch k.String() {
	case "esc":
		m.closePalette()
		return nil
	case "up", "ctrl+k":
		p.cursor = max(p.cursor-1, 0)
		return nil
	case "down", "ctrl+j":
		p.cursor = min(p.cursor+1, max(len(items)-1, 0))
		return nil
	case "enter":
		if p.cursor >= len(items) {
			return nil
		}
		it := items[p.cursor]
		m.closePalette()
		m.remember(it.id)
		return it.run(m)
	case "tab":
		if p.cursor < len(items) && items[p.cursor].preview != nil {
			p.note = items[p.cursor].preview(m)
		}
		return nil
	}
	before := p.in.String()
	if !p.in.handle(k) {
		return nil
	}
	if p.in.String() != before {
		p.cursor, p.off, p.note = 0, 0, ""
		return m.paletteSearch()
	}
	return nil
}

// palettePaste types pasted text into the query.
func (m *Model) palettePaste(s string) tea.Cmd {
	m.pal.in.insert(oneLine(s))
	m.pal.cursor, m.pal.off = 0, 0
	return m.paletteSearch()
}

// remember records a pick for Recent.
func (m *Model) remember(id string) {
	m.recent = slices.DeleteFunc(m.recent, func(r string) bool { return r == id })
	m.recent = append([]string{id}, m.recent...)
	if len(m.recent) > 5 {
		m.recent = m.recent[:5]
	}
}

// paletteSearch looks the query up in schema.org: types only, keyword
// mode (no embedding: as fast as typing), once db status says a database
// is installed.
func (m *Model) paletteSearch() tea.Cmd {
	p := m.pal
	q := strings.TrimSpace(p.in.String())
	if p.cancel != nil {
		p.cancel()
		p.cancel = nil
	}
	if len([]rune(q)) < 2 {
		p.hits, p.hitsFor = nil, ""
		return nil
	}
	return m.withDB(func(m *Model) tea.Cmd {
		p := m.pal
		if p == nil || strings.TrimSpace(p.in.String()) != q {
			return nil
		}
		ctx, cancel := context.WithCancel(m.ctx)
		p.cancel = cancel
		in := core.SchemaSearchIn{Query: q, Limit: 5, Mode: core.ModeKeyword, Scope: core.ScopeType}
		return readOp(m, ctx, core.SchemaSearch(), in, func(m *Model, res core.Result[core.SchemaSearchOut], err error, _ string) tea.Cmd {
			cancel()
			if m.pal != p || strings.TrimSpace(p.in.String()) != q {
				return nil
			}
			p.cancel = nil
			if err == nil {
				p.hits, p.hitsFor = res.Data.Results, q
			}
			return nil
		})
	})
}

// paletteItems lists what the query matches, grouped: Recent (empty query
// only), Commands, Objects, Schema types.
func (m *Model) paletteItems() []palItem {
	q := strings.TrimSpace(m.pal.in.String())
	cmds := m.paletteCommands()
	elems := m.paletteElements()
	var out []palItem
	if q == "" {
		all := append(slices.Clone(cmds), elems...)
		for _, id := range m.recent {
			if i := slices.IndexFunc(all, func(it palItem) bool { return it.id == id }); i >= 0 {
				it := all[i]
				it.group = grpRecent
				out = append(out, it)
			}
		}
		return append(out, cmds...)
	}
	match := func(items []palItem, limit int) []palItem {
		var got []palItem
		for _, it := range items {
			if s, ok := fuzzy(q, it.label+" "+it.kind); ok {
				if it.kind == "field" {
					s -= 2 // an object before its fields
				}
				it.score = s
				got = append(got, it)
			}
		}
		sort.SliceStable(got, func(i, j int) bool { return got[i].score > got[j].score })
		if len(got) > limit {
			got = got[:limit]
		}
		return got
	}
	out = append(out, match(cmds, 8)...)
	out = append(out, match(elems, 12)...)
	if p := m.pal; p.hitsFor == q {
		for _, h := range p.hits {
			id := h.ID
			out = append(out, palItem{group: grpSchema, id: "schema:" + id, label: oneLine(strings.TrimPrefix(id, "schema:")), kind: oneLine(h.Kind),
				run: func(m *Model) tea.Cmd { return m.schemaFor("", strings.TrimPrefix(id, "schema:")) }})
		}
	}
	return out
}

// fuzzy scores s for q: every rune of q in order (case-insensitive), more
// for runs, word starts and a plain substring.
func fuzzy(q, s string) (int, bool) {
	qr := []rune(strings.ToLower(q))
	orig := []rune(s)
	sr := []rune(strings.ToLower(s))
	score, j, last, runs := 0, 0, -2, 0
	for i, r := range sr {
		if j < len(qr) && r == qr[j] {
			score++
			if i == last+1 {
				score += 3
			} else if qr[j] != ' ' {
				runs++
			}
			if i == 0 || !unicode.IsLetter(sr[i-1]) && !unicode.IsDigit(sr[i-1]) || unicode.IsUpper(orig[i]) {
				score += 2
			}
			last = i
			j++
		}
	}
	if j < len(qr) || runs > (len(qr)+1)/2 {
		return 0, false // scattered letters are not a match
	}
	ls, lq := strings.ToLower(s), strings.ToLower(q)
	if name, _, _ := strings.Cut(ls, " "); name == lq || strings.HasSuffix(name, "."+lq) {
		score += 20 // the name itself, or its last part (Ordering.Order for order)
	}
	if strings.HasPrefix(ls, lq) {
		score += 15
	} else if strings.Contains(ls, lq) {
		score += 10
	}
	return score - len(sr)/12, true
}

// pressOf is the key press a palette command stands for.
func pressOf(k string) tea.KeyPressMsg {
	switch k {
	case "space":
		return tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}
	case "enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter}
	}
	if c, ok := strings.CutPrefix(k, "ctrl+"); ok {
		return tea.KeyPressMsg{Code: []rune(c)[0], Mod: tea.ModCtrl}
	}
	return tea.KeyPressMsg{Code: []rune(k)[0], Text: k}
}

// paletteCommands is every TUI action: its key, its CLI form (cliform,
// from the selection where it takes one), and how it runs: as its key, in
// its workspace.
func (m *Model) paletteCommands() []palItem {
	ref := m.selRef()
	if ref == "" {
		ref = "<ref>"
	}
	obj := "<Context.Object>"
	if m.selKind() == kindObject {
		obj = m.selRef()
	}
	target, file := "openapi", "gen/openapi.yaml"
	if t := m.genTarget(); t != nil {
		target = t.Name
	}
	if f := m.genFile(); f != nil {
		file = f.Path
	}
	type c struct {
		label, key string
		ws         int // -1: anywhere
		cli        string
	}
	cli := m.cliLine
	list := []c{
		{"Problems panel", "!", -1, cli("validate", core.EmptyIn{})},
		{"Undo the last edit", "u", -1, "domainforge project restore --file - --yes"},
		{"Redo", "ctrl+r", -1, "domainforge project restore --file - --yes"},
		{"Reload the project", "R", -1, cli("export", core.EmptyIn{})},
		{"Toggle the command log", "@", -1, ""},
		{"Cycle screen mode", "+", -1, ""},
		{"Help", "?", -1, ""},
		{"Go to Domain", "g d", wsDomain, ""},
		{"Go to Schema", "g s", wsSchema, ""},
		{"Go to Generate", "g o", wsGenerate, ""},
		{"New element in the focused list", "n", wsDomain, cli("object.add", core.ObjectAddIn{Object: "<Context.Name>", Kind: "aggregate"})},
		{"Edit the selection", "e", wsDomain, cli("object.edit", core.ObjectEditIn{Object: obj, Description: strPtr("<text>")})},
		{"Rename the selection", "r", wsDomain, cli("rename", core.RenameIn{Ref: ref, NewName: "<new>"})},
		{"Delete the selection", "d", wsDomain, cli("rm", core.RmIn{Ref: ref, Yes: true})},
		{"Move the object to another context", "m", wsDomain, cli("object.mv", core.ObjectMvIn{Object: obj, Context: "<Context>"})},
		{"Link a requirement", "L", wsDomain, cli("req.link", core.ReqLinkIn{ID: "REQ-<nnn>", Object: obj})},
		{"Find a schema.org type for the object", "s", wsDomain, cli("schema.search", core.SchemaSearchIn{Query: "<words>", For: obj})},
		{"Copy the reference", "y", wsDomain, ""},
		{"Show the object's spec lines (Trace)", "t", wsDomain, cli("gen.locate", core.GenLocateIn{Element: obj})},
		{"Search schema.org", "/", wsSchema, cli("schema.search", core.SchemaSearchIn{Query: "<words>"})},
		{"Dry run every target", "X", wsGenerate, cli("gen.all", core.GenAllIn{DryRun: true})},
		{"Dry run the focused target", "x", wsGenerate, cli("gen."+target, core.GenTargetIn{DryRun: true})},
		{"Write the generated files", "w", wsGenerate, cli("gen.all", core.GenAllIn{})},
		{"Commit the written files", "c", wsGenerate, "git add -- <files> && git commit -m <message> -- <files>"},
		{"Enable or disable the target", "space", wsGenerate, cli("gen.disable", core.GenToggleIn{Target: target})},
		{"Trace the line under the cursor", "t", wsGenerate, cli("gen.trace", core.TraceIn{Location: file + ":<line>"})},
	}
	out := make([]palItem, 0, len(list))
	for _, x := range list {
		x := x
		it := palItem{group: grpCommands, id: "cmd:" + x.label, label: x.label, key: x.key, cli: x.cli}
		it.run = func(m *Model) tea.Cmd {
			if x.ws >= 0 {
				m.ws = x.ws
			}
			if strings.HasPrefix(x.key, "g ") {
				return nil
			}
			k := pressOf(x.key)
			if m.mustHold(k) {
				return m.hold(k) // the same gates as the key itself
			}
			return m.dispatch(k)
		}
		it.preview = func(*Model) string {
			if x.cli == "" {
				return x.label + ": press " + x.key
			}
			return x.cli
		}
		out = append(out, it)
	}
	return out
}

func strPtr(s string) *string { return &s }

// paletteElements are the model's elements, each a jump to Domain.
func (m *Model) paletteElements() []palItem {
	var out []palItem
	add := func(id, label, kind string, t target) {
		out = append(out, palItem{group: grpObjects, id: "el:" + id, label: label, kind: kind,
			run: func(m *Model) tea.Cmd { m.selectTarget(t); return m.detailCmd(m.selKey()) },
			preview: func(m *Model) string {
				m.selectTarget(t)
				m.focus = m.lastList
				return label
			}})
	}
	for _, c := range m.snap.doc.Contexts {
		add(fragment(c.Meta)+c.Name, oneLine(c.Name), "context", target{ctx: c})
		for _, o := range c.Objects {
			add(fragment(o.Meta)+o.Name, oneLine(objRef(c, o)), kindLabel(deref(o.Kind)), target{ctx: c, obj: o})
			for _, f := range o.Fields {
				add(fragment(f.Meta)+f.Name, oneLine(objRef(c, o)+"."+f.Name), "field", target{ctx: c, obj: o, field: f})
			}
		}
	}
	for _, t := range m.snap.doc.Glossary {
		add(fragment(t.Meta)+t.Name, oneLine(t.Name), "term", target{term: t})
	}
	for _, q := range m.snap.doc.Requirements {
		add(q.ID, oneLine(q.ID+" "+deref(q.Title)), "requirement", target{req: q})
	}
	return out
}

// paletteLines draws the palette box's rows in w cells and h rows, keeping
// the cursor in view.
func (m *Model) paletteLines(w, h int) []string {
	st, g := m.st, m.g
	p := m.pal
	items := m.paletteItems()
	p.cursor = min(p.cursor, max(len(items)-1, 0))
	q := p.in.view(st, true, w-4)
	lines := []string{" " + st.accent.Render(g.prompt+" ") + q, ""}
	type row struct {
		text string
		item int
	}
	var rows []row
	group := ""
	for i, it := range items {
		if it.group != group {
			group = it.group
			rows = append(rows, row{text: " " + st.muted.Render(group), item: -1})
		}
		cur := i == p.cursor
		mark := "  "
		if cur {
			mark = st.accent.Render(g.cursor) + " "
		}
		left := mark + st.on(st.text, cur).Render(it.label)
		right := ""
		switch {
		case it.key != "":
			right = st.on(st.key, cur).Render(it.key)
			if it.cli != "" {
				right += st.on(st.muted, cur).Render("  " + fitStyled(oneLine(it.cli), max(w/2-6, 8), g.ellipsis))
			}
		case it.kind != "":
			right = st.on(st.muted, cur).Render(it.kind)
		}
		rows = append(rows, row{text: m.row(left, right, w-1, cur), item: i})
	}
	if len(items) == 0 {
		rows = append(rows, row{text: " " + st.muted.Render("No match"), item: -1})
	}
	if strings.TrimSpace(p.in.String()) == "" {
		rows = append(rows, row{text: " " + st.muted.Render("Type to search commands, objects, fields, terms, requirements and schema.org types"), item: -1})
	}
	vis := max(h-len(lines)-2, 1)
	at := slices.IndexFunc(rows, func(r row) bool { return r.item == p.cursor })
	if at < 0 {
		at = 0
	}
	p.off = window(at, p.off, len(rows), vis)
	if p.off > 0 && p.off == at && rows[at-1].item < 0 {
		p.off-- // keep the group's title with its first row
	}
	for _, r := range rows[p.off:min(p.off+vis, len(rows))] {
		lines = append(lines, r.text)
	}
	for len(lines) < h-1 {
		lines = append(lines, "")
	}
	foot := "enter run or go " + g.dot + " tab preview " + g.dot + " " + g.updown + " move " + g.dot + " esc close"
	if p.note != "" {
		foot = g.arrow + " " + oneLine(p.note)
	}
	return append(lines[:h-1], " "+st.muted.Render(fitStyled(foot, w-2, g.ellipsis)))
}

// target selection, shared by the problems panel, the palette and trace.

// selectTarget selects t in Domain and focuses the tab that shows it.
func (m *Model) selectTarget(t target) {
	if m.ws != wsDomain {
		m.backWS, m.ws, m.jumping = m.ws, wsDomain, true
	}
	for i := range m.lists {
		m.lists[i].filter = ""
	}
	switch {
	case t.req != nil:
		m.lists[pReqs].sel, m.lastList = selection{t.req.ID, t.req.ID}, pReqs
	case t.term != nil:
		m.lists[pTerms].sel, m.lastList = selection{fragment(t.term.Meta), t.term.Name}, pTerms
	case t.obj != nil:
		m.lists[pContexts].sel = selection{fragment(t.ctx.Meta), t.ctx.Name}
		m.lists[pObjects].sel, m.lastList = selection{fragment(t.obj.Meta), t.obj.Name}, pObjects
		if t.field != nil {
			m.tabs[kindObject] = 1 // Fields
			m.fieldSel = selection{fragment(t.field.Meta), t.field.Name}
		}
	default:
		m.lists[pContexts].sel, m.lastList = selection{fragment(t.ctx.Meta), t.ctx.Name}, pContexts
	}
	m.restoreSelection()
	m.focus = focusMain
	m.scroll = 0
}
