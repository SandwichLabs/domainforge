//go:build !js

package tui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// openMapping shows the mapping view of obj's fields against typ.
func (m *Model) openMapping(obj, typ string) tea.Cmd {
	s := &m.sch
	s.batch.on = false
	s.mapv = mappingView{on: true, obj: obj, typ: typ, loading: true, choice: map[string]int{}, failed: map[string]string{}, gen: s.mapv.gen}
	s.focus = focusMain
	return m.loadMapping(true)
}

// loadMapping (re)loads the mapping view's suggestions.
func (m *Model) loadMapping(log bool) tea.Cmd {
	v := &m.sch.mapv
	if m.sch.status != dbReady {
		v.loading = false
		return nil
	}
	v.gen++
	gen, obj, typ := v.gen, v.obj, v.typ
	if m.sch.mapCancel != nil {
		m.sch.mapCancel()
	}
	ctx, cancel := context.WithCancel(m.ctx)
	m.sch.mapCancel = cancel
	return readOp(m, ctx, core.SchemaSuggest(), core.SchemaSuggestIn{Object: obj, Type: typ}, func(m *Model, res core.Result[core.SchemaSuggestOut], err error, l string) tea.Cmd {
		cancel()
		v := &m.sch.mapv
		if gen != v.gen || !v.on {
			return nil
		}
		v.loading = false
		if errors.Is(err, context.Canceled) {
			return nil // a write started; it loads again after
		}
		if err != nil {
			v.err = contract.ProblemsOf(err)
			return nil
		}
		if log {
			m.logLine(l, false, "")
		}
		v.err, v.fields = nil, res.Data.Fields
		v.row = min(v.row, max(len(v.fields)-1, 0))
		return nil // keys typed while the table was empty replay (readMsg)
	})
}

// mappingEmpty reports whether the mapping view is waiting for its first
// rows: keys typed then are held, like behind a write, so space and j do
// not fall on an empty table.
func (m *Model) mappingEmpty() bool {
	v := &m.sch.mapv
	return m.ws == wsSchema && v.on && v.loading && len(v.fields) == 0
}

// mapField is the focused mapping row.
func (v *mappingView) field() *core.FieldSuggestion {
	if v.row < 0 || v.row >= len(v.fields) {
		return nil
	}
	return &v.fields[v.row]
}

// candidate is the property shown for a field: the chosen candidate, or
// the current mapping.
func (v *mappingView) candidate(f *core.FieldSuggestion) *core.PropertySuggestion {
	if len(f.Candidates) == 0 {
		return nil
	}
	if i, chose := v.choice[f.Field]; chose {
		return &f.Candidates[min(i, len(f.Candidates)-1)] // the user's pick
	}
	if f.Schema != "" {
		for i := range f.Candidates {
			if f.Candidates[i].ID == f.Schema {
				return &f.Candidates[i]
			}
		}
		return nil
	}
	return &f.Candidates[0]
}

// local finds a field of the mapping view by name, for a write's result.
func (m *Model) local(obj, typ, field string) *core.FieldSuggestion {
	v := &m.sch.mapv
	if !v.on || v.obj != obj || v.typ != typ {
		return nil
	}
	for i := range v.fields {
		if v.fields[i].Field == field {
			return &v.fields[i]
		}
	}
	return nil
}

// mappingKey handles the mapping view's keys.
func (m *Model) mappingKey(k tea.KeyPressMsg) (tea.Cmd, bool) {
	v := &m.sch.mapv
	n := len(v.fields)
	switch k.String() {
	case "j", "down":
		v.row = min(v.row+1, max(n-1, 0))
	case "k", "up":
		v.row = max(v.row-1, 0)
	case "<", "home":
		v.row = 0
	case ">", "end":
		v.row = max(n-1, 0)
	case "left", "right":
		if f := v.field(); f != nil && len(f.Candidates) > 1 {
			d := 1
			if k.String() == "left" {
				d = len(f.Candidates) - 1
			}
			cur := 0
			if c := v.candidate(f); c != nil {
				cur = slices.IndexFunc(f.Candidates, func(x core.PropertySuggestion) bool { return x.ID == c.ID })
			}
			v.choice[f.Field] = (max(cur, 0) + d) % len(f.Candidates)
		}
	case "space":
		return m.acceptField(), true
	case "a":
		return m.acceptAll(), true
	case ".":
		return m.customField(), true
	case "r":
		return m.relateField(), true
	case "esc":
		if !m.sch.back {
			// Schema was not opened from Domain just now: back to its lists.
			m.sch.mapv.on, m.sch.focus = false, sSearch
			return nil, true
		}
		return m.backToDomain(), true
	default:
		return nil, false
	}
	return nil, true
}

// acceptField maps the focused field to its shown candidate, or unmaps a
// mapped one (space toggles, as in lazygit's staging).
func (m *Model) acceptField() tea.Cmd {
	v := &m.sch.mapv
	f := v.field()
	if f == nil {
		return nil
	}
	obj, typ, name := v.obj, v.typ, f.Field
	ref := obj + "." + name
	c := v.candidate(f)
	if f.Schema != "" && (c == nil || c.ID == f.Schema) {
		// The shown property is the mapping: space takes it back.
		return runOp(m, core.SchemaUnmap(), core.SchemaUnmapIn{Target: ref}, opSpec[core.EditOut]{
			then: func(m *Model, _ core.EditOut) tea.Cmd {
				if lf := m.local(obj, typ, name); lf != nil {
					lf.Schema = ""
				}
				return tea.Batch(m.say("Unmapped "+ref), m.loadMapping(false))
			},
		})
	}
	if f.Schema != "" {
		// Another candidate chosen with left/right: remap, asking first as
		// for an object mapped to another type.
		cur, term := f.Schema, c.ID
		m.confirm = &confirmBox{title: "Map " + ref + " to " + term + "?", action: "Map",
			lines: []string{ref + " is mapped to " + cur + ". Map it to " + term + " instead?"},
			run:   func(m *Model) tea.Cmd { return m.mapFieldTo(obj, typ, name, term) }}
		return nil
	}
	if c == nil {
		return m.say("No property suggested for " + name + "; . marks it custom")
	}
	return m.mapFieldTo(obj, typ, name, c.ID)
}

// mapFieldTo maps one field of the mapping view to a property.
func (m *Model) mapFieldTo(obj, typ, name, term string) tea.Cmd {
	ref := obj + "." + name
	return runOp(m, core.SchemaMap(), core.SchemaMapIn{Target: ref, Term: term}, opSpec[core.EditOut]{
		then: func(m *Model, _ core.EditOut) tea.Cmd {
			if lf := m.local(obj, typ, name); lf != nil {
				lf.Schema, lf.Custom = term, false
			}
			delete(m.sch.mapv.failed, name)
			return tea.Batch(m.say(m.g.check+" "+ref+" "+m.g.mapped+" "+term), m.loadMapping(false))
		},
		fail: func(m *Model, ps []contract.Problem) (bool, tea.Cmd) {
			if m.local(obj, typ, name) != nil {
				m.sch.mapv.failed[name] = firstError(ps)
			}
			return false, nil
		},
	})
}

// mapJob is one field of an accept-all batch.
type mapJob struct{ field, term string }

// batch collects an accept-all's outcome.
type batch struct {
	obj, typ string
	jobs     []mapJob
	ok       int
	failed   []string
	probs    []contract.Problem
}

// acceptAll maps every unmapped, non-custom, non-identity field whose
// shown candidate scores acceptFloor or more, one write after another.
func (m *Model) acceptAll() tea.Cmd {
	v := &m.sch.mapv
	b := &batch{obj: v.obj, typ: v.typ}
	for i := range v.fields {
		f := &v.fields[i]
		if f.Schema != "" || f.Custom || f.Identity {
			continue
		}
		if c := v.candidate(f); c != nil && c.Score >= acceptFloor {
			b.jobs = append(b.jobs, mapJob{f.Field, c.ID})
		}
	}
	if len(b.jobs) == 0 {
		return m.say(fmt.Sprintf("Nothing scores %.2f or more to accept; space accepts the focused row", acceptFloor))
	}
	return m.runBatch(b, 0)
}

// runBatch runs job i, then (from its result) the next: busy never drops
// to zero in between, so held input waits for the whole batch.
func (m *Model) runBatch(b *batch, i int) tea.Cmd {
	j := b.jobs[i]
	ref := b.obj + "." + j.field
	next := func(m *Model) tea.Cmd {
		if i+1 < len(b.jobs) {
			return m.runBatch(b, i+1)
		}
		return m.batchDone(b)
	}
	return runOp(m, core.SchemaMap(), core.SchemaMapIn{Target: ref, Term: j.term}, opSpec[core.EditOut]{
		then: func(m *Model, _ core.EditOut) tea.Cmd {
			b.ok++
			if lf := m.local(b.obj, b.typ, j.field); lf != nil {
				lf.Schema, lf.Custom = j.term, false
			}
			delete(m.sch.mapv.failed, j.field)
			return next(m)
		},
		fail: func(m *Model, ps []contract.Problem) (bool, tea.Cmd) {
			b.failed = append(b.failed, j.field)
			b.probs = append(b.probs, ps...)
			if m.local(b.obj, b.typ, j.field) != nil {
				m.sch.mapv.failed[j.field] = firstError(ps)
			}
			return true, next(m)
		},
	})
}

// batchDone reports an accept-all: one toast for what mapped; failures
// stay in the rows and the problems panel.
func (m *Model) batchDone(b *batch) tea.Cmd {
	cmds := []tea.Cmd{m.loadMapping(false)}
	if len(b.failed) > 0 {
		m.fail(b.probs)
	}
	switch {
	case len(b.failed) == 0:
		cmds = append(cmds, m.say(fmt.Sprintf("%s Mapped %d field%s of %s", m.g.check, b.ok, plural(b.ok), b.obj)))
	case b.ok > 0:
		cmds = append(cmds, m.say(fmt.Sprintf("Mapped %d of %d fields; %s failed (! lists why)", b.ok, len(b.jobs), strings.Join(b.failed, ", "))))
	}
	return tea.Batch(cmds...)
}

// customField marks the focused field custom, deliberately unmapped (which
// clears a mapping), or unmarks it.
func (m *Model) customField() tea.Cmd {
	v := &m.sch.mapv
	f := v.field()
	if f == nil {
		return nil
	}
	obj, typ, name := v.obj, v.typ, f.Field
	ref := obj + "." + name
	on := !f.Custom
	msg := ref + " is no longer custom"
	if on {
		msg = ref + " is custom: deliberately unmapped"
	}
	return runOp(m, core.ObjectFieldEdit(), core.FieldEditIn{Field: ref, Custom: boolPtr(on)}, opSpec[core.EditOut]{
		then: func(m *Model, _ core.EditOut) tea.Cmd {
			if lf := m.local(obj, typ, name); lf != nil {
				lf.Custom = on
				if on {
					lf.Schema = ""
				}
			}
			return tea.Batch(m.say(msg), m.loadMapping(false))
		},
	})
}

// relation is what a candidate's expected type is mapped from in the
// project: the field could hold that object.
func (m *Model) relation(obj string, f *core.FieldSuggestion, c *core.PropertySuggestion) string {
	if c == nil {
		return ""
	}
	oc, _ := m.objectByRef(obj)
	for _, r := range c.Range {
		for _, x := range m.snap.doc.Contexts {
			for _, o := range x.Objects {
				if deref(o.Schema) != r {
					continue
				}
				name := o.Name
				if oc != nil && x.Name != oc.Name {
					name = x.Name + "." + o.Name
				}
				t := name
				if deref(o.Kind) == model.KindAggregate {
					t = "ref " + name
				}
				if strings.HasPrefix(f.Type, "list ") {
					t = "list " + t
				}
				return t
			}
		}
	}
	return ""
}

// relateField sets the focused field's type to the object mapped to its
// candidate's expected type.
func (m *Model) relateField() tea.Cmd {
	v := &m.sch.mapv
	f := v.field()
	if f == nil {
		return nil
	}
	t := m.relation(v.obj, f, v.candidate(f))
	switch {
	case t == "":
		return m.say("r relates a field to the object mapped to its expected type; none is mapped in this project")
	case t == f.Type:
		return m.say(f.Field + " already holds " + t)
	}
	obj, typ, name := v.obj, v.typ, f.Field
	ref := obj + "." + name
	return runOp(m, core.ObjectFieldEdit(), core.FieldEditIn{Field: ref, Type: &t}, opSpec[core.EditOut]{
		then: func(m *Model, _ core.EditOut) tea.Cmd {
			if lf := m.local(obj, typ, name); lf != nil {
				lf.Type = t
			}
			return tea.Batch(m.say(ref+" is now "+t), m.loadMapping(false))
		},
	})
}

// createFromType opens the new-object form for the focused type, then
// adds the object and maps it.
func (m *Model) createFromType() tea.Cmd {
	s := &m.sch
	id := m.focusTerm()
	switch {
	case id == "":
		return m.say("Search for a type first, then c creates an object from it")
	case !isTypeKind(m.termKind(id)):
		return m.say("c creates an object from a type: " + id + " is a " + m.termKind(id))
	case m.snap.state != stateReady:
		return m.say("Open a project to create objects")
	}
	var ctxs []string
	for _, c := range m.snap.doc.Contexts {
		ctxs = append(ctxs, c.Name)
	}
	if len(ctxs) == 0 {
		return m.say("Add a context first: in Domain press 1, then n")
	}
	def := ""
	if c, _ := m.objectByRef(s.forRef); c != nil {
		def = c.Name
	} else if c := m.selContext(); c != nil {
		def = c.Name
	}
	label := m.termLabel(id)
	m.form = &form{create: true, title: "New object from " + id, fields: []*formField{
		choiceField("Context", ctxs, def), textField("Name", label), choiceField("Kind", model.Kinds(), model.KindAggregate),
	}, hint: "then maps it to " + id + " " + m.g.dot + " enter next " + m.g.dot + " esc cancel",
		submit: func(m *Model, v []string) tea.Cmd {
			ref := v[0] + "." + v[1]
			return runOp(m, core.ObjectAdd(), core.ObjectAddIn{Object: ref, Kind: v[2]}, opSpec[core.EditOut]{
				then: func(m *Model, _ core.EditOut) tea.Cmd {
					m.closeForm()
					m.sch.forRef, m.sch.forID = ref, "" // m maps it now (and retries a failed map)
					return runOp(m, core.SchemaMap(), core.SchemaMapIn{Target: ref, Term: id}, opSpec[core.EditOut]{
						then: func(m *Model, _ core.EditOut) tea.Cmd {
							return m.say(m.g.check + " Created " + ref + " " + m.g.mapped + " " + id)
						},
						fail: func(m *Model, ps []contract.Problem) (bool, tea.Cmd) {
							m.fail(ps)
							return true, tea.Batch(m.loadCmd(), m.say("Created "+ref+", but mapping it failed (! lists why); m retries"))
						},
					})
				},
				fail: formFail,
			})
		}}
	s.focus = focusMain
	return nil
}
