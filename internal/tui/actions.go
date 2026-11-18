//go:build !js

package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// selFile is the project file that holds the selected element (or the
// field's object), as the snapshot's per-file stamps name it.
func (m *Model) selFile() string {
	switch m.selKind() {
	case kindTerm:
		return model.GlossaryFile
	case kindReq:
		return model.RequirementsFile
	}
	d := m.details[m.selKey()]
	switch {
	case d.object != nil:
		return d.object.File
	case d.context != nil:
		return d.context.File
	}
	return ""
}

// guardOverwrite stops a submit when the file the form edits changed on
// disk since it opened: a confirm asks before the form's values overwrite
// it (Cancel is the default).
func (m *Model) guardOverwrite(k tea.KeyPressMsg) (tea.Cmd, bool) {
	f := m.form
	submit := k.String() == "enter" && (f.row || f.cur == len(f.fields)-1)
	if !submit || f.busy || f.overwriteOK || f.create {
		return nil, false
	}
	if f.watch == "" {
		// The element's file is not known yet: any change to the project
		// since the form opened counts.
		if m.diskStamp == "" || m.diskStamp == f.projectStamp {
			return nil, false
		}
	} else if now, ok := m.disk[f.watch]; !ok || now == f.watchStamp {
		return nil, false
	}
	m.confirm = &confirmBox{
		title:  "It changed on disk",
		action: "Overwrite",
		lines: []string{changedWhat(f.watch) + " changed on disk since this form opened.",
			"Save the form over it? Cancel keeps the form; ctrl+l reloads and drops it."},
		run: func(m *Model) tea.Cmd {
			if m.form != f {
				return nil
			}
			f.overwriteOK = true
			cmd, _ := f.handle(m, tea.KeyPressMsg{Code: tea.KeyEnter})
			return cmd
		},
	}
	return nil, true
}

// problemList is what the problems overlay lists, in order: the last
// failed command's problems, then validate's.
func (m *Model) problemList() []contract.Problem {
	var ps []contract.Problem
	if m.opFailed {
		ps = append(ps, m.opProbs...)
	}
	return append(ps, m.snap.problems...)
}

// problemsKey moves the overlay's cursor, jumps to a problem's element
// (enter) or applies its quick fix (.).
func (m *Model) problemsKey(k tea.KeyPressMsg) (tea.Cmd, bool) {
	ps := m.problemList()
	switch k.String() {
	case "j", "down":
		m.ovCursor = min(m.ovCursor+1, max(len(ps)-1, 0))
		return nil, true
	case "k", "up":
		m.ovCursor = max(m.ovCursor-1, 0)
		return nil, true
	case "<", "home":
		m.ovCursor = 0
		return nil, true
	case ">", "end":
		m.ovCursor = max(len(ps)-1, 0)
		return nil, true
	case "enter":
		if m.ovCursor < len(ps) && m.jumpTo(ps[m.ovCursor]) {
			m.overlay = overlayNone
			return nil, true
		}
		return m.say("This problem names no element to go to"), true
	case ".":
		if m.ovCursor < len(ps) {
			return m.quickFixFor(ps[m.ovCursor]), true
		}
		return nil, true
	}
	return nil, false
}

// target is where a problem points: an element of the model.
type target struct {
	ctx   *model.DocContext
	obj   *model.DocObject
	field *model.DocField
	term  *model.DocTerm
	req   *model.DocRequirement
}

// locate finds a problem's element by its URI's identity, else by the
// element its location names in parentheses (Order.total, R-001).
func (m *Model) locate(p contract.Problem) (target, bool) {
	frag := ""
	if _, f, ok := strings.Cut(p.URI, "#"); ok {
		frag = f
	}
	elem := ""
	if i := strings.LastIndexByte(p.Location, '('); i >= 0 && strings.HasSuffix(p.Location, ")") {
		elem = p.Location[i+1 : len(p.Location)-1]
	}
	if strings.Contains(p.URI, "/requirements/") {
		elem = p.URI[strings.LastIndexByte(p.URI, '/')+1:]
	}
	for _, q := range m.snap.doc.Requirements {
		if elem == q.ID {
			return target{req: q}, true
		}
	}
	for _, t := range m.snap.doc.Glossary {
		if frag != "" && fragment(t.Meta) == frag {
			return target{term: t}, true
		}
	}
	for _, c := range m.snap.doc.Contexts {
		if frag != "" && fragment(c.Meta) == frag {
			return target{ctx: c}, true
		}
		for _, o := range c.Objects {
			if t, ok := locateIn(c, o, frag, elem); ok {
				return t, true
			}
		}
	}
	return target{}, false
}

// locateIn matches an object, one of its fields or one of its rules.
func locateIn(c *model.DocContext, o *model.DocObject, frag, elem string) (target, bool) {
	is := func(meta *model.DocMeta) bool { return frag != "" && fragment(meta) == frag }
	if is(o.Meta) || elem == o.Name || elem == c.Name+"."+o.Name {
		return target{ctx: c, obj: o}, true
	}
	for _, f := range o.Fields {
		if is(f.Meta) || elem == o.Name+"."+f.Name || elem == c.Name+"."+o.Name+"."+f.Name {
			return target{ctx: c, obj: o, field: f}, true
		}
	}
	for _, r := range o.Rules {
		if elem == r.ID {
			return target{ctx: c, obj: o}, true
		}
	}
	return target{}, false
}

// jumpTo selects a problem's element in Domain and focuses the tab that
// shows it.
func (m *Model) jumpTo(p contract.Problem) bool {
	t, ok := m.locate(p)
	if !ok {
		return false
	}
	m.ws = wsDomain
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
	return true
}

// quickFixFor applies the fix a problem's code has, where one maps to an
// operation: an entity's only possible aggregate, marking an unknown
// mapping's field custom; others open the form that fixes them.
func (m *Model) quickFixFor(p contract.Problem) tea.Cmd {
	t, ok := m.locate(p)
	switch {
	case !ok:
	case p.Code == model.CodeEntityWithoutAggregate && t.obj != nil:
		var roots []string
		for _, o := range t.ctx.Objects {
			if deref(o.Kind) == model.KindAggregate {
				roots = append(roots, o.Name)
			}
		}
		ref := objRef(t.ctx, t.obj)
		if len(roots) == 1 && deref(t.obj.Kind) == model.KindEntity {
			m.overlay = overlayNone
			return runOp(m, core.ObjectEdit(), core.ObjectEditIn{Object: ref, Aggregate: &roots[0]},
				opSpec[core.EditOut]{then: m.edited(ref+" belongs to "+roots[0], nil)})
		}
		m.jumpTo(p)
		m.overlay = overlayNone
		return m.editItem()
	case p.Code == model.CodeSchemaUnknown && t.field != nil:
		ref := objRef(t.ctx, t.obj) + "." + t.field.Name
		m.overlay = overlayNone
		return runOp(m, core.ObjectFieldEdit(), core.FieldEditIn{Field: ref, Custom: boolPtr(true)},
			opSpec[core.EditOut]{then: m.edited(ref+" is custom: deliberately unmapped", nil)})
	case p.Code == model.CodeForbiddenSynonym:
		m.jumpTo(p)
		m.overlay = overlayNone
		if t.field != nil {
			m.fieldCol = colField
			return m.editCell()
		}
		return m.renameItem()
	case p.Code == model.CodeMissingTerm && t.obj != nil:
		m.overlay = overlayNone
		m.focus, m.lastList = pTerms, pTerms
		cmd := m.newItem()
		if m.form != nil {
			m.form.fields[0].in.set(t.obj.Name)
		}
		return cmd
	}
	if p.Hint != "" {
		return m.say("No quick fix here; on the command line: " + oneLine(p.Hint))
	}
	return m.say("No quick fix for this problem")
}

func changedWhat(file string) string {
	if file == "" {
		return "The project"
	}
	return oneLine(file)
}

// suspendable is canSuspend's decision: our process group is a job of its
// own (not the session leader's) and SIGTSTP is not ignored.
func suspendable(pgrp, sid int, tstpIgnored bool) bool {
	return !tstpIgnored && pgrp > 0 && pgrp != sid
}
