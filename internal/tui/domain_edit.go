//go:build !js

package tui

// The Domain workspace's writes: new, edit, rename and delete of contexts, objects, fields, terms and requirements.

import (
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// edited is what a successful write does next: say so, and keep the
// selection on the element (by name) through the reload.
func (m *Model) edited(msg string, sel func(m *Model)) func(m *Model, out core.EditOut) tea.Cmd {
	return func(m *Model, _ core.EditOut) tea.Cmd {
		m.closeForm()
		if sel != nil {
			sel(m)
		}
		return m.say(m.g.check + " " + msg)
	}
}

// formFail keeps the form open with the operation's message when a write
// is refused, so the user can correct it.
func formFail(m *Model, ps []contract.Problem) (bool, tea.Cmd) {
	if !m.owned {
		return false, nil // the form it was for is gone; report it as usual
	}
	m.form.busy = false
	msgs := make([]string, 0, len(ps))
	for _, p := range ps {
		if p.Severity == contract.SeverityError {
			msgs = append(msgs, p.Message)
		}
	}
	if len(msgs) == 0 && len(ps) > 0 {
		msgs = append(msgs, ps[0].Message)
	}
	m.form.err = strings.Join(msgs, "; ")
	m.fail(ps)
	return true, nil
}

func textField(label, val string) *formField { return &formField{label: label, in: newInput(val)} }

func choiceField(label string, choices []string, cur string) *formField {
	f := &formField{label: label, choices: choices}
	if i := slices.Index(choices, cur); i >= 0 {
		f.choice = i
	}
	return f
}

// newItem opens the inline form for a new element of the focused list.
func (m *Model) newItem() tea.Cmd {
	p := m.focus
	if p == focusMain {
		p = m.lastList
	}
	switch p {
	case pContexts:
		m.form = &form{create: true, title: "New context", fields: []*formField{textField("Name", ""), textField("Description", "")},
			submit: func(m *Model, v []string) tea.Cmd {
				return runOp(m, core.ContextAdd(), core.ContextAddIn{Name: v[0], Description: v[1]}, opSpec[core.EditOut]{
					then: m.edited("Added context "+v[0], func(m *Model) {
						m.lists[pContexts].sel, m.lastList, m.focus = selection{name: v[0]}, pContexts, pContexts
					}),
					fail: formFail,
				})
			}}
	case pObjects:
		c := m.selContext()
		if c == nil {
			return m.say("Add a context first: press 1, then n")
		}
		m.form = &form{create: true, title: "New object in " + c.Name, fields: []*formField{
			textField("Name", ""), choiceField("Kind", model.Kinds(), model.KindAggregate),
			{label: "Aggregate", complete: m.aggregateSuggestions(c)}, textField("Description", ""),
		}, submit: func(m *Model, v []string) tea.Cmd {
			in := core.ObjectAddIn{Object: c.Name + "." + v[0], Kind: v[1], Aggregate: v[2], Description: v[3]}
			return runOp(m, core.ObjectAdd(), in, opSpec[core.EditOut]{
				then: m.edited("Added "+kindLabel(v[1])+" "+v[0], func(m *Model) {
					m.lists[pObjects].sel, m.lastList, m.focus = selection{name: v[0]}, pObjects, pObjects
				}),
				fail: formFail,
			})
		}}
	case pTerms:
		fields := []*formField{textField("Term", ""), textField("Definition", "")}
		shards, inDir := m.shardsOf(model.GlossaryDir)
		var shard *formField
		if inDir {
			sel := ""
			if t := m.selTerm(); t != nil {
				sel = deref(t.Shard)
			}
			shard = shardField(shards, defaultShard(shards, sel))
			fields = append(fields, shard)
		}
		m.form = &form{create: true, title: "New term", fields: fields,
			submit: func(m *Model, v []string) tea.Cmd {
				in := core.TermAddIn{Name: v[0], Definition: v[1]}
				if shard != nil {
					if why := shardCheck(shard); why != "" {
						m.refuseInline(why)
						return nil
					}
					in.Shard = new(string)
					*in.Shard = shard.value()
				}
				return runOp(m, core.TermAdd(), in, opSpec[core.EditOut]{
					then: m.edited("Added term "+v[0], func(m *Model) {
						m.lists[pTerms].sel, m.lastList, m.focus = selection{name: v[0]}, pTerms, pTerms
					}),
					fail: formFail,
				})
			}}
	case pReqs:
		fields := []*formField{
			textField("Title", ""), choiceField("Status", model.RequirementStatuses(), "draft"), textField("Body", ""),
			textField("External ID", ""),
		}
		shards, inDir := m.shardsOf(model.RequirementsDir)
		var shard *formField
		if inDir {
			sel := ""
			if q := m.selReq(); q != nil {
				sel = deref(q.Shard)
			}
			shard = shardField(shards, defaultShard(shards, sel))
			fields = append(fields, shard)
		}
		m.form = &form{create: true, title: "New requirement", fields: fields, submit: func(m *Model, v []string) tea.Cmd {
			in := core.ReqAddIn{Title: v[0], Status: v[1], Body: v[2], ExternalID: v[3]}
			if shard != nil {
				if why := shardCheck(shard); why != "" {
					m.refuseInline(why)
					return nil
				}
				in.Shard = new(string)
				*in.Shard = shard.value()
			}
			return runOp(m, core.ReqAdd(), in, opSpec[core.EditOut]{
				then: func(m *Model, out core.EditOut) tea.Cmd {
					id := strings.TrimPrefix(out.Element, "requirement ")
					return m.edited("Added "+id, func(m *Model) {
						m.lists[pReqs].sel, m.lastList, m.focus = selection{id, id}, pReqs, pReqs
					})(m, out)
				},
				fail: formFail,
			})
		}}
	}
	return nil
}

// editItem opens an inline form for the selected element's short fields.
func (m *Model) editItem() tea.Cmd {
	switch m.selKind() {
	case kindContext:
		c := m.selContext()
		m.form = &form{title: "Edit context " + c.Name, fields: []*formField{textField("Description", deref(c.Description))},
			hint: "enter save · E opens $EDITOR · esc cancel",
			submit: func(m *Model, v []string) tea.Cmd {
				return runOp(m, core.ContextEdit(), core.ContextEditIn{Context: c.Name, Description: &v[0]},
					opSpec[core.EditOut]{then: m.edited("Updated "+c.Name, nil), fail: formFail})
			}}
	case kindObject:
		c, o := m.selObject()
		ref := objRef(c, o)
		kind, agg, desc := deref(o.Kind), deref(o.Aggregate), deref(o.Description)
		m.form = &form{title: "Edit " + ref, fields: []*formField{
			choiceField("Kind", model.Kinds(), kind),
			{label: "Aggregate", in: newInput(agg), complete: m.aggregateSuggestions(c)},
			textField("Description", desc),
		}, submit: func(m *Model, v []string) tea.Cmd {
			in := core.ObjectEditIn{Object: ref}
			in.Kind = changed(kind, v[0])
			in.Aggregate = changed(agg, v[1])
			in.Description = changed(desc, v[2])
			if in.Kind == nil && in.Aggregate == nil && in.Description == nil {
				m.form = nil
				return m.say("Nothing changed")
			}
			return runOp(m, core.ObjectEdit(), in, opSpec[core.EditOut]{then: m.edited("Updated "+ref, nil), fail: formFail})
		}}
	case kindTerm:
		return m.editTerm()
	case kindReq:
		return m.editReq()
	}
	return nil
}

// editTerm opens the inline form for the selected term: its definition,
// lists and, in a dir layout, its shard.
func (m *Model) editTerm() tea.Cmd {
	t := m.selTerm()
	def, syn, forb := deref(t.Definition), strings.Join(t.Synonyms, ", "), strings.Join(t.Forbidden, ", ")
	fields := []*formField{textField("Definition", def), textField("Synonyms", syn), textField("Forbidden", forb)}
	was := deref(t.Shard)
	var shard *formField
	if shards, inDir := m.shardsOf(model.GlossaryDir); inDir {
		shard = shardField(shards, was)
		fields = append(fields, shard)
	}
	m.form = &form{title: "Edit term " + t.Name, fields: fields,
		hint: "comma-separated lists · enter save · esc cancel", submit: func(m *Model, v []string) tea.Cmd {
			in := core.TermEditIn{Term: t.Name, Definition: changed(def, v[0])}
			if shard != nil {
				if why := shardCheck(shard); why != "" {
					m.refuseInline(why)
					return nil
				}
				in.Shard = changed(was, shard.value())
			}
			if v[1] != syn {
				l := splitList(v[1])
				in.Synonyms = &l
			}
			if v[2] != forb {
				l := splitList(v[2])
				in.Forbidden = &l
			}
			if in.Definition == nil && in.Synonyms == nil && in.Forbidden == nil && in.Shard == nil {
				m.form = nil
				return m.say("Nothing changed")
			}
			return runOp(m, core.TermEdit(), in, opSpec[core.EditOut]{then: m.edited("Updated "+t.Name, nil), fail: formFail})
		}}
	return nil
}

// editReq opens the inline form for the selected requirement: title,
// status, external ID and, in a dir layout, its shard.
func (m *Model) editReq() tea.Cmd {
	q := m.selReq()
	title, status := deref(q.Title), deref(q.Status)
	if status == "" {
		status = "draft"
	}
	ext, was := deref(q.ExternalID), deref(q.Shard)
	fields := []*formField{
		textField("Title", title), choiceField("Status", model.RequirementStatuses(), status), textField("External ID", ext),
	}
	var shard *formField
	if shards, inDir := m.shardsOf(model.RequirementsDir); inDir {
		shard = shardField(shards, was)
		fields = append(fields, shard)
	}
	m.form = &form{title: "Edit " + q.ID, fields: fields, hint: "enter save · E edits the body in $EDITOR · esc cancel", submit: func(m *Model, v []string) tea.Cmd {
		in := core.ReqEditIn{ID: q.ID, Title: changed(title, v[0]), Status: changed(status, v[1]), ExternalID: changed(ext, v[2])}
		if shard != nil {
			if why := shardCheck(shard); why != "" {
				m.refuseInline(why)
				return nil
			}
			in.Shard = changed(was, shard.value())
		}
		if in.Title == nil && in.Status == nil && in.ExternalID == nil && in.Shard == nil {
			m.form = nil
			return m.say("Nothing changed")
		}
		return runOp(m, core.ReqEdit(), in, opSpec[core.EditOut]{then: m.edited("Updated "+q.ID, nil), fail: formFail})
	}}
	return nil
}

// changed is v as a "set" pointer when it differs from was.
func changed(was, v string) *string {
	if strings.TrimSpace(was) == strings.TrimSpace(v) {
		return nil
	}
	return &v
}

func splitList(s string) []string {
	out := []string{}
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return []string{""} // an empty value clears
	}
	return out
}

// editorItem edits the selected element's long text in $EDITOR.
func (m *Model) editorItem() tea.Cmd {
	switch m.selKind() {
	case kindContext:
		c := m.selContext()
		return m.editText(deref(c.Description), func(m *Model, s string) tea.Cmd {
			return runOp(m, core.ContextEdit(), core.ContextEditIn{Context: c.Name, Description: &s},
				opSpec[core.EditOut]{then: m.edited("Updated "+c.Name, nil)})
		})
	case kindObject:
		c, o := m.selObject()
		ref := objRef(c, o)
		return m.editText(deref(o.Description), func(m *Model, s string) tea.Cmd {
			return runOp(m, core.ObjectEdit(), core.ObjectEditIn{Object: ref, Description: &s},
				opSpec[core.EditOut]{then: m.edited("Updated "+ref, nil)})
		})
	case kindTerm:
		t := m.selTerm()
		return m.editText(deref(t.Definition), func(m *Model, s string) tea.Cmd {
			return runOp(m, core.TermEdit(), core.TermEditIn{Term: t.Name, Definition: &s},
				opSpec[core.EditOut]{then: m.edited("Updated "+t.Name, nil)})
		})
	case kindReq:
		q := m.selReq()
		return m.editText(deref(q.Body), func(m *Model, s string) tea.Cmd {
			return runOp(m, core.ReqEdit(), core.ReqEditIn{ID: q.ID, Body: &s},
				opSpec[core.EditOut]{then: m.edited("Updated "+q.ID, nil)})
		})
	}
	return nil
}

// editText runs $EDITOR on text and hands the result to apply, unless it
// is unchanged. Saving it empty when it was not asks first (an editor
// that failed to save looks the same), and the temporary file goes either
// way.
func (m *Model) editText(text string, apply func(m *Model, s string) tea.Cmd) tea.Cmd {
	c, read, err := m.o.EditText(text)
	if err != nil {
		m.fail([]contract.Problem{{Code: "editor.failed", Severity: contract.SeverityError, Message: err.Error()}})
		return nil
	}
	return m.runEditor(c, func(m *Model) tea.Cmd {
		s, err := read()
		if err != nil {
			m.fail([]contract.Problem{{Code: "editor.failed", Severity: contract.SeverityError, Message: err.Error()}})
			return nil
		}
		s = strings.TrimRight(s, "\n")
		was := strings.TrimRight(text, "\n")
		switch {
		case s == was:
			return m.say("Unchanged")
		case strings.TrimSpace(s) == "" && strings.TrimSpace(was) != "":
			m.confirm = &confirmBox{title: "Clear it?", action: "Clear",
				lines: []string{"The editor saved an empty text. Clear the text it held?"},
				run:   func(m *Model) tea.Cmd { return apply(m, "") }}
			return nil
		}
		return apply(m, s)
	}, func() { _, _ = read() })
}

// editObjectFile opens the selected object's file in $EDITOR and reloads.
func (m *Model) editObjectFile() tea.Cmd {
	d, ok := m.details[m.selKey()]
	if !ok || d.object == nil {
		return nil
	}
	return m.runEditor(m.o.EditFile(filepath.Join(m.o.Dir, filepath.FromSlash(d.object.File)), 0), nil, nil)
}

// editProblemFile opens the file a load error names, at its line.
func (m *Model) editProblemFile() tea.Cmd {
	for _, p := range m.snap.problems {
		file, line := splitLocation(p.Location)
		if file == "" {
			continue
		}
		return m.runEditor(m.o.EditFile(filepath.Join(m.o.Dir, filepath.FromSlash(file)), line), nil, nil)
	}
	return nil
}

// splitLocation splits "path:12" into the path and line.
func splitLocation(loc string) (string, int) {
	loc, _, _ = strings.Cut(loc, " ")
	if i := strings.LastIndexByte(loc, ':'); i > 0 {
		if n, err := strconv.Atoi(loc[i+1:]); err == nil {
			return loc[:i], n
		}
	}
	return loc, 0
}

// renameItem opens an inline rename of the selected element; references
// follow (the rename operations rewrite them).
func (m *Model) renameItem() tea.Cmd {
	kind := m.selKind()
	ref := m.selRef()
	var run func(m *Model, name string) tea.Cmd
	switch kind {
	case kindContext:
		run = func(m *Model, name string) tea.Cmd {
			return runOp(m, core.ContextRename(), core.ContextRenameIn{Context: ref, NewName: name}, m.renameSpec(ref, name, pContexts))
		}
	case kindObject:
		run = func(m *Model, name string) tea.Cmd {
			return runOp(m, core.ObjectRename(), core.ObjectRenameIn{Object: ref, NewName: name}, m.renameSpec(ref, name, pObjects))
		}
	case kindTerm:
		run = func(m *Model, name string) tea.Cmd {
			return runOp(m, core.TermRename(), core.TermRenameIn{Term: ref, NewName: name}, m.renameSpec(ref, name, pTerms))
		}
	case kindReq:
		return m.say("Requirement IDs are fixed; press e to change the title")
	default:
		return nil
	}
	old := ref
	if kind == kindObject {
		_, o := m.selObject()
		old = o.Name
	}
	m.form = &form{title: "Rename " + kind + " " + ref, fields: []*formField{textField("New name", old)},
		hint:   "references follow · enter rename · esc cancel",
		submit: func(m *Model, v []string) tea.Cmd { return run(m, v[0]) }}
	return nil
}

func (m *Model) renameSpec(ref, name string, p int) opSpec[core.EditOut] {
	return opSpec[core.EditOut]{then: m.edited("Renamed "+ref+" to "+name, func(m *Model) { m.lists[p].sel.name = name }), fail: formFail}
}

// deleteItem asks to delete the selected element, naming what the removal
// takes with it and breaks (a dry run of the removal).
func (m *Model) deleteItem() tea.Cmd {
	ref := m.selRef()
	switch m.selKind() {
	case kindContext:
		return confirmRemove(m, "context "+ref, core.ContextRm(),
			core.ContextRmIn{Context: ref, DryRun: true}, core.ContextRmIn{Context: ref, Yes: true})
	case kindObject:
		return confirmRemove(m, "object "+ref, core.ObjectRm(),
			core.ObjectRmIn{Object: ref, DryRun: true}, core.ObjectRmIn{Object: ref, Yes: true})
	case kindTerm:
		return confirmRemove(m, "term "+ref, core.TermRm(),
			core.TermRmIn{Term: ref, DryRun: true}, core.TermRmIn{Term: ref, Yes: true})
	case kindReq:
		return confirmRemove(m, "requirement "+ref, core.ReqRm(),
			core.ReqRmIn{ID: ref, DryRun: true}, core.ReqRmIn{ID: ref, Yes: true})
	}
	return nil
}

func (m *Model) deleteField() tea.Cmd {
	ref := m.fieldRef()
	if ref == "" {
		return nil
	}
	return confirmRemove(m, "field "+ref, core.ObjectFieldRm(),
		core.FieldRmIn{Field: ref, DryRun: true}, core.FieldRmIn{Field: ref, Yes: true})
}

// confirmRemove dry-runs a removal, then opens the confirm dialog with
// what it would take along (also) and the problems it would leave.
//
// with are more things the removal takes with it that core does not list
// as elements (a step's failure paths), counted by the caller: "1 failure
// path".
func confirmRemove[In any](m *Model, label string, op core.Op[In, core.EditOut], dry, yes In, with ...string) tea.Cmd {
	return runOp(m, op, dry, opSpec[core.EditOut]{quiet: true, then: func(m *Model, out core.EditOut) tea.Cmd {
		var lines []string
		removes, rest := removedWith(out, with)
		if removes != "" {
			lines = append(lines, removes)
		}
		if n := len(rest); n > 0 {
			also := rest
			if n > 4 {
				also = append(slices.Clone(also[:3]), fmt.Sprintf("and %d more", n-3))
			}
			lead := "Also changes: "
			if strings.HasPrefix(label, "state ") {
				// rm leaves a removed state's transitions in place, for
				// validation to report: they are not changed, they dangle.
				lead = "These transitions will point at a missing state: "
			}
			lines = append(lines, lead+strings.Join(also, ", ")+".")
		}
		// onOpDone has put the dry run's problems in opProbs: they are what
		// the removal would leave, not what has happened.
		probs := m.opProbs
		m.opProbs = nil
		if len(probs) > 0 {
			lines = append(lines, fmt.Sprintf("It leaves %d problem%s:", len(probs), pluralS(len(probs))))
		}
		for i, p := range probs {
			if i == 4 && len(probs) > 5 {
				lines = append(lines, fmt.Sprintf("  %s and %d more (the problems panel lists them after)", m.g.ellipsis, len(probs)-4))
				break
			}
			lines = append(lines, "  "+m.g.warn+" "+p.Message)
		}
		if len(lines) == 0 {
			lines = []string{"Nothing else refers to it."}
		} else if len(rest) == 0 && len(probs) == 0 {
			lines = append(lines, "Nothing else refers to it.")
		}
		m.confirm = &confirmBox{title: "Delete " + label + "?", lines: lines, action: "Delete",
			run: func(m *Model) tea.Cmd {
				return runOp(m, op, yes, opSpec[core.EditOut]{then: m.edited("Deleted "+label, nil)})
			}}
		return nil
	}})
}

// removedWith splits a removal's also: what goes with the element (core's
// relation removed: a machine's states and transitions, a flow's steps, a
// context's objects; and the caller's with), counted by kind into one
// sentence, and the rest (what it breaks or changes).
func removedWith(out core.EditOut, with []string) (string, []string) {
	var inside []string
	counts := map[string]int{}
	var rest []string
	for i, a := range out.AlsoRefs {
		if a.Relation == core.RelRemoved {
			if counts[a.Kind] == 0 {
				inside = append(inside, a.Kind)
			}
			counts[a.Kind]++
		} else if i < len(out.Also) {
			rest = append(rest, out.Also[i])
		}
	}
	var parts []string
	for _, k := range inside {
		if n := counts[k]; n > 0 {
			parts = append(parts, plainCount(n, k))
		}
	}
	for _, w := range with {
		if !strings.HasPrefix(w, "0 ") {
			parts = append(parts, w)
		}
	}
	if len(parts) == 0 {
		return "", rest
	}
	return "Removes " + andList(parts) + " with it.", rest
}

// andList joins phrases: "a", "a and b", "a, b and c".
func andList(xs []string) string {
	if len(xs) < 2 {
		return strings.Join(xs, "")
	}
	return strings.Join(xs[:len(xs)-1], ", ") + " and " + xs[len(xs)-1]
}
