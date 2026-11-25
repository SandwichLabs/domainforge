//go:build !js

package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// The batch suggest view (b in Schema): one schema suggest --all or
// --context C read, a row per unmapped object (its types) and per
// unmapped, non-custom field of a mapped object (its properties), each
// mapped through schema map with space. The read is the project lane's
// (a write cancels it); the latest load wins (gen); its rows are the
// snapshot's they were read on (snapGen), and wants() reads again after
// any change, so a verb on a row waits (schWaits) until the rows are the
// current snapshot's. esc leaves at once and cancels the read.

// allContexts is the scope picker's row for the whole project.
const allContexts = "(all contexts)"

// batchView is the batch suggest view's state.
type batchView struct {
	on      bool
	scope   string // the context, "" for the whole project
	gen     int
	loading bool
	snapGen int // the snapshot the rows were read on; -1 none yet
	err     []contract.Problem
	warns   []contract.Problem // the batch's warnings: the budget, a mapping not in the database
	mode    string
	rows    []core.SuggestTarget
	choice  map[string]int    // the candidate shown per row (left/right)
	failed  map[string]string // the last map's failure per row
	cur     cursor[string]    // by target
	offset  int
}

func (v *batchView) keys() []string {
	out := make([]string, len(v.rows))
	for i, r := range v.rows {
		out[i] = r.Target
	}
	return out
}

func (v *batchView) row() *core.SuggestTarget {
	if v.cur.row < 0 || v.cur.row >= len(v.rows) {
		return nil
	}
	return &v.rows[v.cur.row]
}

// candidates are a row's options as (id, label, score): an object's types
// or a field's properties, best first.
func batchCands(r *core.SuggestTarget) [][3]string {
	var out [][3]string
	if r.Kind == "object" {
		for _, t := range r.Types {
			out = append(out, [3]string{t.ID, t.Label, fmt.Sprintf("%.2f", t.Score)})
		}
		return out
	}
	for _, c := range r.Candidates {
		out = append(out, [3]string{c.ID, c.Label, fmt.Sprintf("%.2f", c.Score)})
	}
	return out
}

// shown is the index of a row's shown candidate, or -1 when it has none.
func (v *batchView) shown(r *core.SuggestTarget) int {
	n := len(batchCands(r))
	if n == 0 {
		return -1
	}
	return min(v.choice[r.Target], n-1)
}

// current reports whether the rows shown are the current snapshot's.
func (m *Model) batchCurrent() bool {
	v := &m.sch.batch
	return !v.loading && v.snapGen == m.snap.gen
}

// batchScopeForm opens the scope picker: a context or the whole project,
// the for: object's context first.
func (m *Model) batchScopeForm() tea.Cmd {
	s := &m.sch
	switch {
	case m.snap.state != stateReady:
		return m.say("Open a project to suggest mappings")
	case s.status != dbReady:
		return m.say("No database: domainforge db pull installs it")
	}
	choices := []string{allContexts}
	for _, c := range m.snap.doc.Contexts {
		choices = append(choices, c.Name)
	}
	def := allContexts
	if c, _ := m.objectByRef(s.forRef); c != nil {
		def = c.Name
	}
	m.form = &form{create: true, title: "Suggest mappings for", fields: []*formField{choiceField("Scope", choices, def)},
		hint: "a context or every one " + m.g.dot + " enter suggest " + m.g.dot + " esc cancel",
		submit: func(m *Model, v []string) tea.Cmd {
			m.form = nil
			scope := v[0]
			if scope == allContexts {
				scope = ""
			}
			return m.openBatch(scope)
		}}
	// The focus moves to the main pane only when the batch opens (esc on
	// the form leaves Schema where it was).
	return nil
}

// openBatch shows the batch view for scope and reads it.
func (m *Model) openBatch(scope string) tea.Cmd {
	s := &m.sch
	s.mapv.on = false
	s.batch = batchView{on: true, scope: scope, gen: s.batch.gen, snapGen: -1, choice: map[string]int{}, failed: map[string]string{}}
	s.focus = focusMain
	return m.loadBatch(true)
}

// loadBatch (re)reads the batch: the latest call wins.
func (m *Model) loadBatch(log bool) tea.Cmd {
	s := &m.sch
	v := &s.batch
	if s.status != dbReady || !v.on {
		return nil
	}
	v.gen++
	v.loading = true
	gen, snap := v.gen, m.snap.gen
	if s.batchCancel != nil {
		s.batchCancel()
	}
	ctx, cancel := context.WithCancel(m.ctx)
	s.batchCancel = cancel
	in := core.SchemaSuggestIn{All: v.scope == "", Context: v.scope}
	return readOp(m, ctx, core.SchemaSuggest(), in, func(m *Model, res core.Result[core.SchemaSuggestOut], err error, l string) tea.Cmd {
		cancel()
		v := &m.sch.batch
		if gen != v.gen || !v.on {
			return nil // a newer load, or the view closed
		}
		v.loading = false
		if errors.Is(err, context.Canceled) {
			return nil // a write started; wants() reads again after its reload
		}
		v.snapGen = snap
		if err != nil {
			v.err, v.rows, v.warns = contract.ProblemsOf(err), nil, nil
			v.cur.sync(nil)
			return nil
		}
		if log {
			m.logLine(l, false, "")
		}
		v.err, v.rows, v.warns, v.mode = nil, res.Data.Targets, res.Problems, res.Data.Mode
		v.cur.restore(v.keys())
		return nil
	})
}

// batchWants reads the batch again once the snapshot moved under it (a
// write here or a change on disk), when no write or its reload is due.
func (m *Model) batchWants() tea.Cmd {
	v := &m.sch.batch
	if m.ws != wsSchema || !v.on || v.loading || v.snapGen == m.snap.gen || m.busy > 0 || m.reloadW {
		return nil
	}
	return m.loadBatch(false)
}

// batchWaits reports whether key acts on a batch row while the rows are
// not the current snapshot's: it waits for them (schWaits).
func (m *Model) batchWaits(key string) bool {
	if !m.sch.batch.on || m.sch.focus != focusMain || m.batchCurrent() {
		return false
	}
	switch key {
	case "space", "left", "right", "y":
		return true
	}
	return false
}

// batchKey handles the batch view's keys.
func (m *Model) batchKey(k tea.KeyPressMsg) (tea.Cmd, bool) {
	s := &m.sch
	v := &s.batch
	if d, ok := rowMove(k.String()); ok {
		v.cur.row = moveRow(v.cur.row, d, len(v.rows))
		v.cur.sync(v.keys())
		return nil, true
	}
	switch k.String() {
	case "left", "right":
		if r := v.row(); r != nil {
			if n := len(batchCands(r)); n > 1 {
				d := 1
				if k.String() == "left" {
					d = n - 1
				}
				v.choice[r.Target] = (v.shown(r) + d) % n
			}
		}
		return nil, true
	case "space":
		return m.batchMap(), true
	case "y":
		if r := v.row(); r != nil {
			return m.copyRef(r.Target), true
		}
		return nil, true
	case "b":
		return m.batchScopeForm(), true
	case "esc":
		m.closeBatch()
		return nil, true
	}
	return nil, false
}

// closeBatch leaves the batch view and cancels its read.
func (m *Model) closeBatch() {
	s := &m.sch
	s.stopBatch()
	s.focus = s.last
}

// stopBatch closes the batch view and cancels its read: every path that
// leaves it goes through here.
func (s *schemaWS) stopBatch() {
	s.batch.on, s.batch.loading = false, false
	if s.batchCancel != nil {
		s.batchCancel()
		s.batchCancel = nil
	}
}

// batchIdentity is what a batch row was in the snapshot it was read on:
// its object by identity and the mapping state that made it a row.
type batchIdentity struct {
	objFrag, fieldFrag string
	objRef, field      string
	typ                string // a field row's object mapping
}

// batchRowIdentity finds row r's element in the snapshot (the rows are
// its own: space waits until they are).
func (m *Model) batchRowIdentity(r *core.SuggestTarget) (batchIdentity, bool) {
	c, o := m.objectByRef(r.Object)
	if o == nil {
		return batchIdentity{}, false
	}
	id := batchIdentity{objFrag: fragment(o.Meta), objRef: objRef(c, o), typ: r.Type}
	if r.Kind == "field" {
		id.field = strings.TrimPrefix(r.Target, id.objRef+".")
		for _, f := range o.Fields {
			if f.Name == id.field {
				id.fieldFrag = fragment(f.Meta)
				return id, true
			}
		}
		return batchIdentity{}, false
	}
	return id, true
}

// batchGuarded is a schema map refused, under the write lock, unless the
// row's element is still what the row showed: the object by identity
// under the same reference, unmapped (an object row) or mapped to the
// row's type with the field unmapped and not custom (a field row).
func batchGuarded(op core.Op[core.SchemaMapIn, core.EditOut], id batchIdentity) core.Op[core.SchemaMapIn, core.EditOut] {
	run := op.Run
	op.Run = func(ctx context.Context, d core.Deps, in core.SchemaMapIn) (core.Result[core.EditOut], error) {
		exp, err := core.Export().Run(ctx, d, core.ExportIn{})
		if err != nil {
			return core.Result[core.EditOut]{}, err
		}
		if why := batchStale(&exp.Data, id); why != "" {
			return core.Result[core.EditOut]{}, contract.Fail(contract.ExitConflict, codeChangedSinceShown, why+"; nothing was written", "")
		}
		return run(ctx, d, in)
	}
	return op
}

// batchStale says why id's element no longer is what its row showed.
func batchStale(doc *model.Document, id batchIdentity) string {
	for _, c := range doc.Contexts {
		for _, o := range c.Objects {
			if id.objFrag == "" || fragment(o.Meta) != id.objFrag {
				continue
			}
			switch ref := objRef(c, o); {
			case ref != id.objRef:
				return id.objRef + " is " + ref + " now"
			case id.field == "" && deref(o.Schema) != "":
				return ref + " is mapped since the suggestion was shown"
			case id.field == "":
				return ""
			case deref(o.Schema) != id.typ:
				return ref + " is not mapped to " + id.typ + " any more"
			}
			for _, f := range o.Fields {
				if fragment(f.Meta) == id.fieldFrag && f.Name == id.field {
					if deref(f.Schema) != "" || deref(f.Custom) {
						return id.objRef + "." + id.field + " is mapped or custom since the suggestion was shown"
					}
					return ""
				}
			}
			return id.objRef + "." + id.field + " is gone"
		}
	}
	return id.objRef + " is gone"
}

// batchMap maps the focused row to its shown candidate (schema map): an
// object to a type, a field to a property.
func (m *Model) batchMap() tea.Cmd {
	v := &m.sch.batch
	r := v.row()
	if r == nil {
		return m.say("No row: every object and field in scope is mapped or custom")
	}
	i := v.shown(r)
	if i < 0 {
		return m.say("Nothing suggested for " + oneLine(r.Target))
	}
	target, term := r.Target, batchCands(r)[i][0]
	id, ok := m.batchRowIdentity(r)
	if !ok {
		return m.say(oneLine(target) + " is not in the project any more")
	}
	if why := batchStale(&m.snap.doc, id); why != "" {
		return m.say(oneLine(why))
	}
	return runOp(m, batchGuarded(core.SchemaMap(), id), core.SchemaMapIn{Target: target, Term: term}, opSpec[core.EditOut]{
		then: func(m *Model, _ core.EditOut) tea.Cmd {
			delete(m.sch.batch.failed, target)
			return m.say(m.g.check + " " + oneLine(target) + " " + m.g.mapped + " " + term)
		},
		fail: func(m *Model, ps []contract.Problem) (bool, tea.Cmd) {
			if m.sch.batch.on {
				m.sch.batch.failed[target] = firstError(ps)
			}
			return false, nil
		},
	})
}

// batchLines draws the batch view.
func (m *Model) batchLines(iw, ih int) []string {
	st, g := m.st, m.g
	v := &m.sch.batch
	scope := "every context"
	if v.scope != "" {
		scope = v.scope
	}
	head := " " + st.bold.Render("Suggested mappings") + st.muted.Render("  "+oneLine(scope))
	if v.mode != "" {
		head += st.muted.Render("  " + g.dot + " " + v.mode)
	}
	if v.loading {
		head += "  " + st.accent.Render(g.spinner[m.spinFrame%len(g.spinner)])
	}
	lines := []string{fitStyled(head, iw, g.ellipsis), st.border.Render(strings.Repeat(g.h, iw))}
	switch {
	case len(v.err) > 0:
		lines = append(lines, " "+st.er.Render(fitStyled(oneLine(g.errG+" "+v.err[0].Message), iw-2, g.ellipsis)))
		if v.err[0].Code == core.CodeSuggestTooLarge {
			lines = append(lines, " "+st.muted.Render(g.text("b picks one context to narrow it")))
		}
		return lines
	case v.loading && len(v.rows) == 0:
		return append(lines, " "+st.muted.Render("Scoring "+oneLine(scope)+g.ellipsis))
	}
	for _, p := range v.warns {
		if p.Severity == contract.SeverityInfo {
			continue
		}
		lines = append(lines, " "+st.warning.Render(fitStyled(oneLine(g.warn+" "+p.Message), iw-2, g.ellipsis)))
	}
	if len(v.rows) == 0 {
		return append(lines, " "+st.muted.Render("Nothing to suggest: every object in scope is mapped, and its fields mapped or custom."))
	}
	cw := max(iw*2/5, 10)
	focused := m.sch.focus == focusMain
	var rows []string
	for i := range v.rows {
		rows = append(rows, m.batchRow(&v.rows[i], focused && i == v.cur.row, cw, iw))
	}
	foot := m.batchFooter(iw)
	vh := max(ih-len(lines)-len(foot), 1)
	v.offset = window(v.cur.row, v.offset, len(rows), vh)
	rows = rows[min(v.offset, len(rows)):]
	if len(rows) > vh {
		rows = rows[:vh]
	}
	lines = append(lines, rows...)
	for len(lines) < ih-len(foot) {
		lines = append(lines, "")
	}
	return append(lines, foot...)
}

func (m *Model) batchRow(r *core.SuggestTarget, cur bool, cw, iw int) string {
	st, g := m.st, m.g
	v := &m.sch.batch
	lead := st.on(st.text, cur).Render("  ")
	if cur {
		lead = st.on(st.accent, cur).Render(fit(g.cursor, 1, "")) + st.on(st.text, cur).Render(" ")
	}
	mark := g.dot // a field
	if _, o := m.objectByRef(r.Target); o != nil && r.Kind == "object" {
		mark, _ = g.kind(deref(o.Kind))
	}
	gl := st.on(st.accent, cur).Render(fit(mark, 2, ""))
	name := st.on(st.bold, cur).Render(fit(oneLine(r.Target), cw, g.ellipsis))
	prop, score := st.on(st.muted, cur).Render(g.dash), ""
	if i := v.shown(r); i >= 0 {
		c := batchCands(r)[i]
		prop = st.on(st.text, cur).Render(m.dbText(c[1]))
		score = st.on(st.muted, cur).Render(" " + c[2])
	}
	line := lead + gl + name + st.on(st.text, cur).Render("  ") + prop + score
	if msg := v.failed[r.Target]; msg != "" {
		line += st.on(st.er, cur).Render("  " + g.errG + " " + oneLine(msg))
	}
	line = fitStyled(line, iw-1, g.ellipsis)
	if cur {
		line += st.on(st.text, cur).Render(pad(iw - 1 - width(line)))
	}
	return " " + line
}

// batchFooter is the focused row's detail and the keys.
func (m *Model) batchFooter(iw int) []string {
	st, g := m.st, m.g
	v := &m.sch.batch
	out := []string{st.border.Render(strings.Repeat(g.h, iw))}
	if r := v.row(); r != nil {
		parts := []string{oneLine(r.Target)}
		if r.Kind == "field" {
			parts = append(parts, oneLine(r.FieldType)+" of "+oneLine(r.Object)+" "+g.mapped+" "+oneLine(r.Type))
		}
		if i := v.shown(r); i >= 0 {
			c := batchCands(r)[i]
			parts = append(parts, fmt.Sprintf("%s %s %s (%d/%d)", g.arrow, oneLine(c[0]), c[2], i+1, len(batchCands(r))))
		}
		out = append(out, " "+st.muted.Render(fitStyled(strings.Join(parts, "  "+g.dot+"  "), iw-2, g.ellipsis)))
	}
	return append(out, " "+st.muted.Render(fitStyled(g.text("space map "+g.dot+" ←→ candidate "+g.dot+" b scope "+g.dot+" esc back"), iw-2, g.ellipsis)))
}
