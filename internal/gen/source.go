package gen

import (
	"github.com/SandwichLabs/domainforge/internal/model"
)

// Source is the model element a part of a generated file comes from: what
// trace reports, most specific first, following Parent outwards.
type Source struct {
	Kind   string // project, context, object, field, machine, state, transition, rule, flow or step
	Label  string // as the edit commands name it: object Ordering.Order
	URI    string // its meta URI
	File   string // the project file that holds it
	Line   int    // its line there; 0 when not known (an element not yet written)
	Parent *Source
}

// Chain is s and its enclosing elements, most specific first.
func (s *Source) Chain() []*Source {
	var out []*Source
	for ; s != nil; s = s.Parent {
		out = append(out, s)
	}
	return out
}

// sources makes one Source per model element, so every node of an element
// shares it.
type sources struct {
	p       *model.Project
	project *Source
	byElem  map[any]*Source
}

func newSources(p *model.Project) *sources {
	line := p.Pos.Line
	return &sources{p: p, byElem: map[any]*Source{}, project: &Source{
		Kind: "project", Label: "project " + p.Name, URI: model.ProjectURI(p), File: model.ProjectFile, Line: line,
	}}
}

func (s *sources) memo(key any, mk func() *Source) *Source {
	if v, ok := s.byElem[key]; ok {
		return v
	}
	v := mk()
	s.byElem[key] = v
	return v
}

func posOr(pos model.Pos, file string) (string, int) {
	if pos.File != "" {
		return pos.File, pos.Line
	}
	return file, 0
}

func (s *sources) context(c *model.Context) *Source {
	return s.memo(c, func() *Source {
		f, l := posOr(c.Pos, model.ContextFile(c))
		return &Source{Kind: "context", Label: "context " + c.Name, URI: model.ContextURI(s.p, c), File: f, Line: l, Parent: s.project}
	})
}

func (s *sources) object(c *model.Context, o *model.Object) *Source {
	return s.memo(o, func() *Source {
		f, l := posOr(o.Pos, model.ObjectFile(c, o))
		return &Source{Kind: "object", Label: "object " + c.Name + "." + o.Name, URI: model.ObjectURI(s.p, c, o),
			File: f, Line: l, Parent: s.context(c)}
	})
}

func (s *sources) field(c *model.Context, o *model.Object, fl *model.Field) *Source {
	return s.memo(fl, func() *Source {
		f, l := posOr(fl.Pos, model.ObjectFile(c, o))
		return &Source{Kind: "field", Label: "field " + c.Name + "." + o.Name + "." + fl.Name,
			URI: model.FieldURI(s.p, c, o, fl), File: f, Line: l, Parent: s.object(c, o)}
	})
}

func (s *sources) machine(c *model.Context, o *model.Object, m *model.Machine) *Source {
	return s.memo(m, func() *Source {
		f, l := posOr(m.Pos, model.ObjectFile(c, o))
		return &Source{Kind: "machine", Label: "machine " + c.Name + "." + model.MachineRef(o, m),
			URI: model.MachineURI(s.p, c, o, m), File: f, Line: l, Parent: s.object(c, o)}
	})
}

func (s *sources) state(c *model.Context, o *model.Object, m *model.Machine, st *model.State) *Source {
	return s.memo(st, func() *Source {
		f, l := posOr(st.Pos, model.ObjectFile(c, o))
		return &Source{Kind: "state", Label: "state " + c.Name + "." + model.MachineRef(o, m) + "/" + st.Name,
			URI: model.StateURI(s.p, c, o, m, st), File: f, Line: l, Parent: s.machine(c, o, m)}
	})
}

func (s *sources) transition(c *model.Context, o *model.Object, m *model.Machine, t *model.Transition) *Source {
	return s.memo(t, func() *Source {
		f, l := posOr(t.Pos, model.ObjectFile(c, o))
		return &Source{Kind: "transition", Label: "transition " + c.Name + "." + model.MachineRef(o, m) + "/" + t.Key(),
			URI: model.TransitionURI(s.p, c, o, m, t), File: f, Line: l, Parent: s.machine(c, o, m)}
	})
}

func (s *sources) rule(c *model.Context, o *model.Object, r *model.Rule) *Source {
	return s.memo(r, func() *Source {
		f, l := posOr(r.Pos, model.ObjectFile(c, o))
		return &Source{Kind: "rule", Label: "rule " + r.ID, URI: model.RuleURI(s.p, c, o, r), File: f, Line: l, Parent: s.object(c, o)}
	})
}

func (s *sources) flow(c *model.Context, f *model.Flow) *Source {
	return s.memo(f, func() *Source {
		fl, l := posOr(f.Pos, model.FlowFile(c, f))
		return &Source{Kind: "flow", Label: "flow " + c.Name + "." + f.Name, URI: model.FlowURI(s.p, c, f), File: fl, Line: l, Parent: s.context(c)}
	})
}

func (s *sources) step(c *model.Context, f *model.Flow, st *model.Step) *Source {
	return s.memo(st, func() *Source {
		fl, l := posOr(st.Pos, model.FlowFile(c, f))
		return &Source{Kind: "step", Label: "step " + c.Name + "." + f.Name + "/" + st.Command, URI: model.StepURI(s.p, c, f, st),
			File: fl, Line: l, Parent: s.flow(c, f)}
	})
}

func (s *sources) requirement(q *model.Requirement) *Source {
	return s.memo(q, func() *Source {
		f, l := posOr(q.Pos, model.RequirementFile(s.p, q))
		return &Source{Kind: "requirement", Label: "requirement " + q.ID, URI: model.RequirementURI(s.p, q), File: f, Line: l, Parent: s.project}
	})
}

func (s *sources) term(t *model.Term) *Source {
	return s.memo(t, func() *Source {
		f, l := posOr(t.Pos, model.TermFile(s.p, t))
		return &Source{Kind: "term", Label: "term " + t.Name, URI: model.TermURI(s.p, t), File: f, Line: l, Parent: s.project}
	})
}
