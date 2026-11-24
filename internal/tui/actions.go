//go:build !js

package tui

import (
	"slices"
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
		if sh := deref(m.selTerm().Shard); sh != "" {
			return model.ShardFile(model.GlossaryDir, sh)
		}
		return model.GlossaryFile
	case kindReq:
		if sh := deref(m.selReq().Shard); sh != "" {
			return model.ShardFile(model.RequirementsDir, sh)
		}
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
// it (Cancel is the default). It reports whether it stopped the submit.
func (m *Model) guardOverwrite(k tea.KeyPressMsg) bool {
	f := m.form
	submit := k.String() == "enter" && f.submits()
	if !submit || f.busy || f.overwriteOK || f.create {
		return false
	}
	if f.watch == "" {
		// The element's file is not known yet: any change to the project
		// since the form opened counts.
		if m.diskStamp == "" || m.diskStamp == f.projectStamp {
			return false
		}
	} else if now, ok := m.disk[f.watch]; !ok || now == f.watchStamp {
		return false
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
	return true
}

// problemList is what the problems panel lists, in order: the last failed
// command's problems, then validate's, then the last dry run's gen.*
// findings, narrowed by the severity filter (f).
func (m *Model) problemList() []contract.Problem {
	items := m.problemItems()
	ps := make([]contract.Problem, len(items))
	for i, it := range items {
		ps[i] = it.p
	}
	return ps
}

// Where a listed problem comes from: the panel's sections.
const (
	fromFailed   = "The last command failed"
	fromValidate = "validate"
	fromGenerate = "generate"
)

type problemItem struct {
	p    contract.Problem
	from string
}

func (m *Model) problemItems() []problemItem {
	var out []problemItem
	add := func(from string, ps []contract.Problem) {
		for _, p := range ps {
			if m.probF == 0 || p.Severity == probFilters[m.probF].sev {
				out = append(out, problemItem{p, from})
			}
		}
	}
	if m.opFailed {
		add(fromFailed, m.opProbs)
	}
	add(fromValidate, m.snap.problems)
	add(fromGenerate, m.genProblems())
	return out
}

// genProblems are the gen.* findings of the current dry run.
func (m *Model) genProblems() []contract.Problem {
	if !m.genCurrent() {
		return nil
	}
	var out []contract.Problem
	for _, p := range m.lintProblems() {
		if strings.HasPrefix(p.Code, "gen.") && p.Code != core.CodeGenDisabled {
			out = append(out, p)
		}
	}
	return out
}

// probFilters are the problems panel's severity filters, in f's order.
var probFilters = []struct {
	name string
	sev  contract.Severity
}{{"all", ""}, {"errors", contract.SeverityError}, {"warnings", contract.SeverityWarning}, {"info", contract.SeverityInfo}}

// openProblems opens the problems panel at its first problem.
func (m *Model) openProblems() {
	m.overlay, m.ovScroll, m.ovCursor = overlayProblems, 0, 0
}

// problemsKey moves the panel's cursor, jumps to a problem's source
// (enter: its element in Domain, or Generate's Lint for a gen.* finding),
// applies its quick fix (.) or cycles the severity filter (f).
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
	case "f":
		m.probF = (m.probF + 1) % len(probFilters)
		m.ovCursor, m.ovScroll = 0, 0
		return nil, true
	case "enter":
		if m.ovCursor >= len(ps) {
			return nil, true
		}
		p := ps[m.ovCursor]
		if strings.HasPrefix(p.Code, "gen.") {
			m.overlay = overlayNone
			m.ws = wsGenerate
			m.gw.tab, m.gw.focus = tabLint, focusMain
			m.gw.lintRow = max(slices.IndexFunc(m.lintProblems(), func(q contract.Problem) bool {
				return q.Code == p.Code && q.Message == p.Message && q.URI == p.URI
			}), 0)
			return nil, true
		}
		if m.jumpTo(p) {
			m.overlay = overlayNone
			return m.detailCmd(m.selKey()), true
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
	frag, elem := model.Fragment(p.URI), locElement(p.Location)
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
	m.selectTarget(t)
	return true
}

// quickFixFor applies the fix a problem's code has, where one maps to an
// operation: an entity's only possible aggregate, marking an unknown
// mapping's field custom; others open the form that fixes them.
func (m *Model) quickFixFor(p contract.Problem) tea.Cmd {
	if cmd, ok := m.ruleQuickFix(p); ok {
		return cmd
	}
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
