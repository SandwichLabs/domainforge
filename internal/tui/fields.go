//go:build !js

package tui

import (
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// The Fields table: n adds a row, e (or enter) edits the focused cell,
// tab moves between cells, enter commits, esc cancels.

func boolPtr(b bool) *bool { return &b }

// newFieldRow opens a new row at the end of the table: Field, Type, Req.
func (m *Model) newFieldRow() tea.Cmd {
	c, o := m.selObject()
	if o == nil {
		return nil
	}
	ref := objRef(c, o)
	m.form = &form{title: "New field", row: true, rowIdx: -1, fields: []*formField{
		{label: "Field"},
		{label: "Type", complete: m.typeSuggestions(c)},
		{label: "Req", toggle: true},
	}, hint: "tab next cell · ↑↓ pick a type · space toggles Req · enter add · esc cancel",
		submit: func(m *Model, v []string) tea.Cmd {
			in := core.FieldAddIn{Object: ref, Name: v[0], Type: v[1], Required: v[2] == "true"}
			return runOp(m, core.ObjectFieldAdd(), in, opSpec[core.EditOut]{
				then: m.edited("Added field "+v[0], func(m *Model) { m.fieldSel = selection{name: v[0]} }),
				fail: formFail,
			})
		}}
	m.focus = focusMain
	return nil
}

// editCell edits the focused cell of the Fields table.
func (m *Model) editCell() tea.Cmd {
	c, _ := m.selObject()
	f := m.selField()
	if f == nil {
		return m.newFieldRow()
	}
	ref := m.fieldRef()
	cell := func(fl *formField, run func(m *Model, v string) tea.Cmd) {
		m.form = &form{title: "Edit " + ref, row: true, rowIdx: m.fieldRow, col: m.fieldCol, fields: []*formField{fl},
			hint: "enter save · esc cancel", submit: func(m *Model, v []string) tea.Cmd { return run(m, v[0]) }}
	}
	switch m.fieldCol {
	case colField:
		cell(textField("Field", f.Name), func(m *Model, v string) tea.Cmd {
			return runOp(m, core.ObjectFieldRename(), core.FieldRenameIn{Field: ref, NewName: v},
				opSpec[core.EditOut]{then: m.edited("Renamed "+ref+" to "+v, nil), fail: formFail})
		})
		m.form.hint = "references follow · enter rename · esc cancel"
	case colType:
		fl := &formField{label: "Type", in: newInput(deref(f.Type)), complete: m.typeSuggestions(c)}
		cell(fl, func(m *Model, v string) tea.Cmd {
			return runOp(m, core.ObjectFieldEdit(), core.FieldEditIn{Field: ref, Type: &v},
				opSpec[core.EditOut]{then: m.edited(ref+" is now "+v, nil), fail: formFail})
		})
		m.form.hint = "↑↓ pick: primitives, objects in scope, ref X, list T · enter save · esc cancel"
	case colReq:
		return m.toggleRequired()
	case colCard:
		return m.say("Card follows the type and Req: list T is 0..* or 1..*, otherwise 0..1 or 1")
	case colSchema:
		fl := textField("schema.org", deref(f.Schema))
		cell(fl, func(m *Model, v string) tea.Cmd {
			return runOp(m, core.ObjectFieldEdit(), core.FieldEditIn{Field: ref, Schema: &v},
				opSpec[core.EditOut]{then: m.edited("Mapped "+ref, nil), fail: formFail})
		})
		m.form.hint = "a property (schema:orderDate); empty clears · s finds a type for the object first"
		if _, o := m.selObject(); deref(o.Schema) != "" {
			// Suggestions from schema suggest against the object's type.
			complete, load := m.propertySuggestions(objRef(c, o), f.Name, deref(f.Schema))
			fl.complete = complete
			fl.sugg = complete("")
			m.form.hint = "↑↓ pick a suggested property of " + deref(o.Schema) + " · empty clears · enter save · esc cancel"
			return load
		}
	case colRules:
		return m.say("Constraints: domainforge object field edit " + ref + " --min/--max/--enum/--pattern; rules are CLI only in v1")
	}
	return nil
}

func (m *Model) toggleRequired() tea.Cmd {
	f := m.selField()
	if f == nil {
		return nil
	}
	ref := m.fieldRef()
	on := !deref(f.Required)
	msg := ref + " is optional"
	if on {
		msg = ref + " is required"
	}
	return runOp(m, core.ObjectFieldEdit(), core.FieldEditIn{Field: ref, Required: boolPtr(on)},
		opSpec[core.EditOut]{then: m.edited(msg, nil)})
}

// toggleCustom marks the field deliberately unmapped (the board's ". to
// mark as custom"), or unmarks it.
func (m *Model) toggleCustom() tea.Cmd {
	f := m.selField()
	if f == nil {
		return nil
	}
	ref := m.fieldRef()
	on := !deref(f.Custom)
	msg := ref + " is no longer custom"
	if on {
		msg = ref + " is custom: deliberately unmapped"
	}
	return runOp(m, core.ObjectFieldEdit(), core.FieldEditIn{Field: ref, Custom: boolPtr(on)},
		opSpec[core.EditOut]{then: m.edited(msg, nil)})
}

func (m *Model) editFieldDescription() tea.Cmd {
	f := m.selField()
	if f == nil {
		return nil
	}
	ref := m.fieldRef()
	return m.editText(deref(f.Description), func(m *Model, s string) tea.Cmd {
		return runOp(m, core.ObjectFieldEdit(), core.FieldEditIn{Field: ref, Description: &s},
			opSpec[core.EditOut]{then: m.edited("Updated "+ref, nil)})
	})
}

// moveObject picks another context and moves the object there.
func (m *Model) moveObject() tea.Cmd {
	if m.selKind() != kindObject {
		return m.say("Select an object to move it")
	}
	c, o := m.selObject()
	ref := objRef(c, o)
	var others []string
	for _, x := range m.snap.doc.Contexts {
		if x.Name != c.Name {
			others = append(others, x.Name)
		}
	}
	if len(others) == 0 {
		return m.say("There is no other context to move it to")
	}
	m.form = &form{title: "Move " + ref, fields: []*formField{choiceField("To context", others, "")},
		hint: "type to filter · ↑↓ pick · references follow · enter move · esc cancel",
		submit: func(m *Model, v []string) tea.Cmd {
			if v[0] == "" {
				m.form.busy = false
				return nil
			}
			return runOp(m, core.ObjectMv(), core.ObjectMvIn{Object: ref, Context: v[0]}, opSpec[core.EditOut]{
				then: m.edited("Moved "+ref+" to "+v[0], func(m *Model) {
					m.lists[pContexts].sel, m.lists[pObjects].sel.name = selection{name: v[0]}, o.Name
				}),
				fail: formFail,
			})
		}}
	return nil
}

// linkReq links the selected object to a requirement, or the selected
// requirement to an object.
func (m *Model) linkReq() tea.Cmd {
	switch m.selKind() {
	case kindObject:
		c, o := m.selObject()
		ref := objRef(c, o)
		var reqs []string
		for _, q := range m.snap.doc.Requirements {
			if !slices.Contains(o.Requirements, q.ID) {
				reqs = append(reqs, q.ID+" "+deref(q.Title))
			}
		}
		if len(reqs) == 0 {
			return m.say("No requirement left to link; add one in [4] with n")
		}
		m.form = &form{title: "Link " + ref + " to a requirement", fields: []*formField{choiceField("Requirement", reqs, "")},
			hint: "type to filter · ↑↓ pick · enter link · esc cancel",
			submit: func(m *Model, v []string) tea.Cmd {
				id, _, _ := strings.Cut(v[0], " ")
				return runOp(m, core.ReqLink(), core.ReqLinkIn{ID: id, Object: ref},
					opSpec[core.EditOut]{then: m.edited("Linked "+ref+" to "+id, nil), fail: formFail})
			}}
	case kindReq:
		q := m.selReq()
		var objs []string
		for _, c := range m.snap.doc.Contexts {
			for _, o := range c.Objects {
				if !slices.Contains(o.Requirements, q.ID) {
					objs = append(objs, objRef(c, o))
				}
			}
		}
		if len(objs) == 0 {
			return m.say("Every object already links " + q.ID)
		}
		m.form = &form{title: "Link " + q.ID + " to an object", fields: []*formField{choiceField("Object", objs, "")},
			hint: "type to filter · ↑↓ pick · enter link · esc cancel",
			submit: func(m *Model, v []string) tea.Cmd {
				return runOp(m, core.ReqLink(), core.ReqLinkIn{ID: q.ID, Object: v[0]},
					opSpec[core.EditOut]{then: m.edited("Linked "+v[0]+" to "+q.ID, nil), fail: formFail})
			}}
	default:
		return m.say("Select an object or a requirement to link them")
	}
	return nil
}

// initForm creates a project here (the Projects landing).
func (m *Model) initForm() *form {
	return &form{create: true, title: "New project", fields: []*formField{textField("Name", ""), textField("Namespace", "")},
		hint: "namespace is optional (com.example.<name>) · enter create · esc cancel",
		submit: func(m *Model, v []string) tea.Cmd {
			return runOp(m, core.Init(), core.InitIn{Name: v[0], Namespace: v[1]}, opSpec[core.InitOut]{
				then: func(m *Model, _ core.InitOut) tea.Cmd {
					m.closeForm()
					m.ws, m.focus, m.lastList = wsDomain, pContexts, pContexts
					return m.say(m.g.check + " Created project " + v[0])
				},
				fail: formFail,
			})
		}}
}

// typeSuggestions completes the Type cell: primitives, the context's
// objects (embedded), ref X for aggregates (here and in other contexts as
// Context.Name), and list T.
func (m *Model) typeSuggestions(c *model.DocContext) func(string) []string {
	var cands []string
	cands = append(cands, model.Primitives()...)
	for _, o := range c.Objects {
		switch deref(o.Kind) {
		case model.KindAggregate:
			cands = append(cands, "ref "+o.Name)
		case model.KindValueObject, model.KindEntity:
			cands = append(cands, o.Name)
		}
	}
	for _, x := range m.snap.doc.Contexts {
		if x == c {
			continue
		}
		for _, o := range x.Objects {
			if deref(o.Kind) == model.KindAggregate {
				cands = append(cands, "ref "+x.Name+"."+o.Name)
			}
		}
	}
	for _, t := range slices.Clone(cands) {
		cands = append(cands, "list "+t)
	}
	return func(q string) []string {
		q = strings.ToLower(strings.TrimSpace(q))
		if q == "" {
			return nil
		}
		var prefix, contains []string
		for _, t := range cands {
			l := strings.ToLower(t)
			switch {
			case l == q:
			case strings.HasPrefix(l, q):
				prefix = append(prefix, t)
			case strings.Contains(l, q):
				contains = append(contains, t)
			}
		}
		out := append(prefix, contains...)
		if len(out) > 8 {
			out = out[:8]
		}
		return out
	}
}

// aggregateSuggestions completes an entity's aggregate.
func (m *Model) aggregateSuggestions(c *model.DocContext) func(string) []string {
	var aggs []string
	for _, o := range c.Objects {
		if deref(o.Kind) == model.KindAggregate {
			aggs = append(aggs, o.Name)
		}
	}
	return func(q string) []string {
		var out []string
		for _, a := range aggs {
			if strings.HasPrefix(strings.ToLower(a), strings.ToLower(q)) && !strings.EqualFold(a, q) {
				out = append(out, a)
			}
		}
		return out
	}
}
