//go:build !js

package tui

import (
	"slices"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"

	"github.com/SandwichLabs/domainforge/internal/model"
)

// What the main pane shows.
const (
	kindContext = "context"
	kindObject  = "object"
	kindTerm    = "term"
	kindReq     = "req"
)

// tabsFor lists the main-pane tabs of an item kind.
var tabsFor = map[string][]string{
	kindContext: {"Overview", "Context map", "Sources"},
	kindObject:  {"Overview", "Fields", "Relations", "Lifecycle", "Rules", "Trace", "Sources", "Source"},
	kindTerm:    {"Definition", "Usage", "Sources"},
	kindReq:     {"Body", "Links", "Coverage", "Sources"},
}

// Short tab labels, for 80-119 columns.
var shortTabs = map[string]string{
	"Overview": "Info", "Context map": "Map", "Relations": "Rels", "Lifecycle": "Life",
	"Source": "Src", "Definition": "Def", "Sources": "Srcs",
}

// Fields table columns.
const (
	colField = iota
	colType
	colReq
	colCard
	colSchema
	colRules
	numCols
)

func matches(name, filter string) bool {
	return filter == "" || strings.Contains(strings.ToLower(name), strings.ToLower(filter))
}

func (m *Model) contextList() []*model.DocContext {
	var out []*model.DocContext
	for _, c := range m.snap.doc.Contexts {
		if matches(c.Name, m.lists[pContexts].filter) {
			out = append(out, c)
		}
	}
	return out
}

func (m *Model) selContext() *model.DocContext {
	cs := m.contextList()
	if i := m.lists[pContexts].cursor; i >= 0 && i < len(cs) {
		return cs[i]
	}
	return nil
}

func (m *Model) objectList() []*model.DocObject {
	c := m.selContext()
	if c == nil {
		return nil
	}
	var out []*model.DocObject
	for _, o := range c.Objects {
		if matches(o.Name, m.lists[pObjects].filter) {
			out = append(out, o)
		}
	}
	return out
}

func (m *Model) selObject() (*model.DocContext, *model.DocObject) {
	os := m.objectList()
	if i := m.lists[pObjects].cursor; i >= 0 && i < len(os) {
		return m.selContext(), os[i]
	}
	return nil, nil
}

func (m *Model) termList() []*model.DocTerm {
	var out []*model.DocTerm
	for _, t := range m.snap.doc.Glossary {
		if matches(t.Name, m.lists[pTerms].filter) {
			out = append(out, t)
		}
	}
	return out
}

func (m *Model) selTerm() *model.DocTerm {
	ts := m.termList()
	if i := m.lists[pTerms].cursor; i >= 0 && i < len(ts) {
		return ts[i]
	}
	return nil
}

func (m *Model) reqList() []*model.DocRequirement {
	var out []*model.DocRequirement
	for _, q := range m.snap.doc.Requirements {
		if matches(q.ID+" "+deref(q.ExternalID)+" "+deref(q.Title), m.lists[pReqs].filter) {
			out = append(out, q)
		}
	}
	return out
}

func (m *Model) selReq() *model.DocRequirement {
	qs := m.reqList()
	if i := m.lists[pReqs].cursor; i >= 0 && i < len(qs) {
		return qs[i]
	}
	return nil
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}

// names returns a list's item names, in order.
func (m *Model) names(p int) []string {
	var out []string
	switch p {
	case pContexts:
		for _, c := range m.contextList() {
			out = append(out, c.Name)
		}
	case pObjects:
		for _, o := range m.objectList() {
			out = append(out, o.Name)
		}
	case pTerms:
		for _, t := range m.termList() {
			out = append(out, t.Name)
		}
	case pReqs:
		for _, q := range m.reqList() {
			out = append(out, q.ID)
		}
	}
	return out
}

func objRef(c *model.DocContext, o *model.DocObject) string { return c.Name + "." + o.Name }

// selKind is the kind of item the main pane describes.
func (m *Model) selKind() string {
	switch m.lastList {
	case pContexts:
		if m.selContext() != nil {
			return kindContext
		}
	case pObjects:
		if _, o := m.selObject(); o != nil {
			return kindObject
		}
	case pTerms:
		if m.selTerm() != nil {
			return kindTerm
		}
	case pReqs:
		if m.selReq() != nil {
			return kindReq
		}
	}
	return ""
}

// selKey names the selected item for its show operation.
func (m *Model) selKey() string {
	switch m.selKind() {
	case kindContext:
		return kindContext + ":" + m.selContext().Name
	case kindObject:
		c, o := m.selObject()
		return kindObject + ":" + objRef(c, o)
	case kindReq:
		return kindReq + ":" + m.selReq().ID
	}
	return ""
}

func (m *Model) curTab() int {
	k := m.selKind()
	t := m.tabs[k]
	if n := len(tabsFor[k]); t >= n {
		t = 0
	}
	return t
}

func (m *Model) curTabName() string {
	k := m.selKind()
	if k == "" {
		return ""
	}
	return tabsFor[k][m.curTab()]
}

// fragment is the identity part of a meta URI (after #), or "".
func fragment(meta *model.DocMeta) string {
	if meta == nil {
		return ""
	}
	if _, f, ok := strings.Cut(meta.URI, "#"); ok {
		return f
	}
	return ""
}

// sels returns a list's items as selections, in order.
func (m *Model) sels(p int) []selection {
	var out []selection
	switch p {
	case pContexts:
		for _, c := range m.contextList() {
			out = append(out, selection{fragment(c.Meta), c.Name})
		}
	case pObjects:
		for _, o := range m.objectList() {
			out = append(out, selection{fragment(o.Meta), o.Name})
		}
	case pTerms:
		for _, t := range m.termList() {
			out = append(out, selection{fragment(t.Meta), t.Name})
		}
	case pReqs:
		for _, q := range m.reqList() {
			out = append(out, selection{q.ID, q.ID})
		}
	}
	return out
}

// find returns the index of sel in xs: by identity first, then by name.
func find(xs []selection, sel selection) int {
	if sel.id != "" {
		if i := slices.IndexFunc(xs, func(x selection) bool { return x.id == sel.id }); i >= 0 {
			return i
		}
	}
	if sel.name != "" {
		return slices.IndexFunc(xs, func(x selection) bool { return x.name == sel.name })
	}
	return -1
}

func (m *Model) fieldSels() []selection {
	_, o := m.selObject()
	if o == nil {
		return nil
	}
	out := make([]selection, 0, len(o.Fields))
	for _, f := range o.Fields {
		out = append(out, selection{fragment(f.Meta), f.Name})
	}
	return out
}

// syncField records the field under the cursor.
func (m *Model) syncField() { m.fieldCur.sync(m.fieldSels()) }

// restoreSelection puts each cursor back on the element it was on, by
// identity (then name), after a reload: other elements appearing or a
// rename do not move it.
func (m *Model) restoreSelection() {
	for p := range m.lists {
		ls := &m.lists[p]
		c := cursor[selection]{row: ls.cursor, key: ls.sel}
		c.reanchor(m.sels(p))
		ls.cursor, ls.sel = c.row, c.key
	}
	m.fieldCur.restore(m.fieldSels())
	m.restoreBehaviour()
}

// selectionChanged records the selection and loads its detail.
func (m *Model) selectionChanged() tea.Cmd {
	prevCtx := m.lists[pContexts].sel
	for p := range m.lists {
		ls := &m.lists[p]
		xs := m.sels(p)
		ls.cursor = moveRow(ls.cursor, 0, len(xs))
		ls.sel = selection{}
		if len(xs) > 0 {
			ls.sel = xs[ls.cursor]
		}
		if p == pContexts && ls.sel != prevCtx {
			m.lists[pObjects].cursor, m.lists[pObjects].offset = 0, 0
		}
	}
	m.syncField()
	m.syncBehaviour()
	if m.selKind() != "" {
		m.srcCur.sync(srcKeys(sourceRows(m.tabHolders())))
	}
	return m.detailCmd(m.selKey())
}

func (m *Model) moveCursor(d int) tea.Cmd {
	if m.focus == focusMain {
		return nil
	}
	ls := &m.lists[m.focus]
	n := len(m.names(m.focus))
	if n == 0 {
		return nil
	}
	ls.cursor = moveRow(ls.cursor, d, n)
	m.lastList = m.focus
	m.scroll, m.fieldCur.row, m.lcCur.row, m.ruleCur.row = 0, 0, 0, 0
	return m.selectionChanged()
}

func (m *Model) focusPanel(p int) tea.Cmd {
	m.focus = p
	if p != focusMain {
		m.lastList = p
	}
	m.scroll = 0
	return m.selectionChanged()
}

// inFields reports whether the main pane is focused on an object's Fields
// table.
func (m *Model) inFields() bool {
	return m.focus == focusMain && m.selKind() == kindObject && m.curTabName() == "Fields"
}

// domainKey handles a key in the Domain workspace.
func (m *Model) domainKey(k tea.KeyPressMsg) tea.Cmd {
	if m.snap.state != stateReady {
		if key.Matches(k, m.keys.Editor) && m.snap.state == stateError {
			return m.editProblemFile()
		}
		return nil
	}
	if m.focus == focusMain {
		if cmd, ok := m.mainKey(k); ok {
			return cmd
		}
	}
	km := m.keys
	switch {
	case key.Matches(k, km.Down):
		return m.moveCursor(1)
	case key.Matches(k, km.Up):
		return m.moveCursor(-1)
	case key.Matches(k, km.Top):
		return m.moveCursor(-1 << 30)
	case key.Matches(k, km.Bottom):
		return m.moveCursor(1 << 30)
	case key.Matches(k, km.NextPanel):
		return m.focusPanel((m.focus + 1) % 5)
	case key.Matches(k, km.PrevPanel):
		return m.focusPanel((m.focus + 4) % 5)
	case key.Matches(k, km.Panel):
		return m.focusPanel(int(k.String()[0] - '1'))
	case key.Matches(k, km.Open):
		if m.focus != focusMain && m.selKind() != "" {
			m.focus = focusMain
		}
		return nil
	case key.Matches(k, km.Back):
		if m.backWS >= 0 && k.String() == "esc" {
			// Back where the jump came from (Generate's Trace, the palette):
			// esc only, as in Flows and Rules; h and left stay in Domain.
			m.ws, m.backWS = m.backWS, -1
			return nil
		}
		if m.focus == focusMain {
			m.focus = m.lastList
		} else if m.lists[m.focus].filter != "" {
			m.lists[m.focus].filter = ""
			return m.selectionChanged()
		}
		return nil
	case key.Matches(k, km.NextTab), key.Matches(k, km.PrevTab):
		kind := m.selKind()
		if n := len(tabsFor[kind]); n > 0 {
			d := 1
			if key.Matches(k, km.PrevTab) {
				d = n - 1
			}
			m.tabs[kind] = (m.curTab() + d) % n
			m.scroll, m.fieldCol = 0, 0
		}
		return nil
	case key.Matches(k, km.Filter):
		if m.focus != focusMain {
			m.filtering = true
		}
		return nil
	case key.Matches(k, km.New):
		return m.newItem()
	case key.Matches(k, km.Edit):
		return m.editItem()
	case key.Matches(k, km.Editor):
		return m.editorItem()
	case key.Matches(k, km.Delete):
		return m.deleteItem()
	case key.Matches(k, km.Rename):
		return m.renameItem()
	case key.Matches(k, km.Copy):
		return m.copyRef(m.selRef())
	case key.Matches(k, km.Move):
		return m.moveObject()
	case key.Matches(k, km.Link):
		return m.linkReq()
	case key.Matches(k, km.Schema):
		return m.findSchema()
	case key.Matches(k, km.Lifecycle):
		return m.lifecycleToFlows()
	case key.Matches(k, km.Trace):
		if m.selKind() != kindObject {
			return m.say("Select an object to see the spec lines it generates")
		}
		m.tabs[kindObject] = slices.Index(tabsFor[kindObject], "Trace")
		m.focus, m.scroll = focusMain, 0
		return nil
	case key.Matches(k, km.Custom), key.Matches(k, km.Toggle):
		return m.say("Focus the Fields table (enter) to mark fields custom or toggle Req")
	}
	return nil
}

// mainKey handles keys while the main pane has focus; ok is false for keys
// it leaves to the workspace.
func (m *Model) mainKey(k tea.KeyPressMsg) (tea.Cmd, bool) {
	km := m.keys
	if m.curTabName() == "Sources" {
		if cmd, ok := m.sourcesKey(m.domainSources(), k); ok {
			return cmd, true
		}
	}
	if m.selKind() == kindObject {
		switch m.curTabName() {
		case "Trace":
			if cmd, ok := m.traceKey(k); ok {
				return cmd, true
			}
		case "Lifecycle":
			if cmd, ok := m.lifecycleTabKey(k); ok {
				return cmd, true
			}
		case "Rules":
			if cmd, ok := m.rulesTabKey(k); ok {
				return cmd, true
			}
		}
	}
	if m.inFields() {
		defer m.syncField()
		_, o := m.selObject()
		n := len(o.Fields)
		switch k.String() {
		case "j", "down":
			m.fieldCur.row = min(m.fieldCur.row+1, max(n-1, 0))
			return nil, true
		case "k", "up":
			m.fieldCur.row = max(m.fieldCur.row-1, 0)
			return nil, true
		case "<", "home":
			m.fieldCur.row = 0
			return nil, true
		case ">", "end":
			m.fieldCur.row = max(n-1, 0)
			return nil, true
		case "tab", "right", "l":
			m.fieldCol = (m.fieldCol + 1) % numCols
			return nil, true
		case "shift+tab", "left":
			m.fieldCol = (m.fieldCol + numCols - 1) % numCols
			return nil, true
		case "enter", "e":
			return m.editCell(), true
		case "space":
			if m.fieldCol == colReq {
				return m.toggleRequired(), true
			}
			return m.say("space toggles the Req cell"), true
		case ".":
			return m.toggleCustom(), true
		case "n":
			return m.newFieldRow(), true
		case "d":
			return m.deleteField(), true
		case "r":
			m.fieldCol = colField
			return m.editCell(), true
		case "y":
			return m.copyRef(m.fieldRef()), true
		case "E":
			return m.editFieldDescription(), true
		}
		return nil, false
	}
	switch {
	case key.Matches(k, km.Down):
		m.scroll++
		return nil, true
	case key.Matches(k, km.Up):
		m.scroll = max(m.scroll-1, 0)
		return nil, true
	case key.Matches(k, km.Top):
		m.scroll = 0
		return nil, true
	case key.Matches(k, km.Bottom):
		m.scroll = 1 << 20
		return nil, true
	case key.Matches(k, km.Open):
		return nil, true
	case key.Matches(k, km.Editor) && m.curTabName() == "Source":
		return m.editObjectFile(), true
	}
	return nil, false
}

// selRef is the selected item's reference, as the CLI takes it.
func (m *Model) selRef() string {
	switch m.selKind() {
	case kindContext:
		return m.selContext().Name
	case kindObject:
		c, o := m.selObject()
		return objRef(c, o)
	case kindTerm:
		return m.selTerm().Name
	case kindReq:
		return m.selReq().ID
	}
	return ""
}

func (m *Model) selField() *model.DocField {
	_, o := m.selObject()
	if o == nil || m.fieldCur.row >= len(o.Fields) {
		return nil
	}
	return o.Fields[m.fieldCur.row]
}

func (m *Model) fieldRef() string {
	c, o := m.selObject()
	f := m.selField()
	if f == nil {
		return ""
	}
	return objRef(c, o) + "." + f.Name
}

// copyRef copies a reference to the clipboard (OSC 52).
func (m *Model) copyRef(ref string) tea.Cmd {
	if ref == "" {
		return nil
	}
	return tea.Batch(tea.SetClipboard(ref), m.say("Copied "+ref))
}

// findSchema opens Schema for the selected object: the query is its name
// and description, scoped to types (objects map to types; the prefix is
// there to delete), and m maps it to the type picked.
func (m *Model) findSchema() tea.Cmd {
	if m.selKind() != kindObject {
		return m.say("Select an object to find its schema.org type")
	}
	_, o := m.selObject()
	return m.schemaFor(m.selRef(), m.prefill(o))
}
