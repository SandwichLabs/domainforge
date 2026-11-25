package model

import (
	"maps"
	"slices"
)

// Clone returns a deep copy of p, load baseline included.
func Clone(p *Project) *Project {
	q := *p
	q.loaded = maps.Clone(p.loaded)
	q.notes = slices.Clone(p.notes)
	q.Gen = slices.Clone(p.Gen)
	q.Imports = nil
	for _, i := range p.Imports {
		q.Imports = append(q.Imports, cloneImport(i))
	}
	q.GlossaryShards = slices.Clone(p.GlossaryShards)
	q.RequirementsShards = slices.Clone(p.RequirementsShards)
	for i, t := range q.Gen {
		tt := *t
		tt.Settings = maps.Clone(t.Settings)
		tt.BoolKeys = slices.Clone(t.BoolKeys)
		q.Gen[i] = &tt
	}
	q.Contexts = make([]*Context, len(p.Contexts))
	for i, c := range p.Contexts {
		cc := *c
		cc.Refs = maps.Clone(c.Refs)
		cc.Sources = cloneSources(c.Sources)
		cc.Relations = make([]*Relation, len(c.Relations))
		for j, r := range c.Relations {
			rr := *r
			cc.Relations[j] = &rr
		}
		cc.Objects = make([]*Object, len(c.Objects))
		for j, o := range c.Objects {
			oo := *o
			oo.Refs = maps.Clone(o.Refs)
			oo.Requirements = slices.Clone(o.Requirements)
			oo.Sources = cloneSources(o.Sources)
			oo.Fields = make([]*Field, len(o.Fields))
			for k, f := range o.Fields {
				oo.Fields[k] = cloneField(f)
			}
			oo.Machines = make([]*Machine, len(o.Machines))
			for k, m := range o.Machines {
				oo.Machines[k] = cloneMachine(m)
			}
			oo.Rules = make([]*Rule, len(o.Rules))
			for k, r := range o.Rules {
				oo.Rules[k] = cloneRule(r)
			}
			cc.Objects[j] = &oo
		}
		cc.Flows = make([]*Flow, len(c.Flows))
		for j, f := range c.Flows {
			cc.Flows[j] = cloneFlow(f)
		}
		q.Contexts[i] = &cc
	}
	q.Glossary = make([]*Term, len(p.Glossary))
	for i, t := range p.Glossary {
		tt := *t
		tt.Synonyms, tt.Forbidden = slices.Clone(t.Synonyms), slices.Clone(t.Forbidden)
		tt.Sources = cloneSources(t.Sources)
		q.Glossary[i] = &tt
	}
	q.Requirements = make([]*Requirement, len(p.Requirements))
	for i, r := range p.Requirements {
		rr := *r
		rr.Acceptance = slices.Clone(r.Acceptance)
		rr.Sources = cloneSources(r.Sources)
		q.Requirements[i] = &rr
	}
	return &q
}

func cloneField(f *Field) *Field {
	ff := *f
	ff.Enum = slices.Clone(f.Enum)
	ff.Min, ff.Max = clonePtr(f.Min), clonePtr(f.Max)
	ff.MinLength, ff.MaxLength = clonePtr(f.MinLength), clonePtr(f.MaxLength)
	ff.Scale = clonePtr(f.Scale)
	ff.Sources = cloneSources(f.Sources)
	return &ff
}

func clonePtr[T any](v *T) *T {
	if v == nil {
		return nil
	}
	c := *v
	return &c
}

func cloneMachine(m *Machine) *Machine {
	mm := *m
	mm.Sources = cloneSources(m.Sources)
	mm.States = make([]*State, len(m.States))
	for i, s := range m.States {
		ss := *s
		mm.States[i] = &ss
	}
	mm.Transitions = make([]*Transition, len(m.Transitions))
	for i, t := range m.Transitions {
		tt := *t
		tt.Actions = slices.Clone(t.Actions)
		tt.Effects = maps.Clone(t.Effects)
		tt.Sources = cloneSources(t.Sources)
		mm.Transitions[i] = &tt
	}
	return &mm
}

func cloneRule(r *Rule) *Rule {
	rr := *r
	rr.Requirements = slices.Clone(r.Requirements)
	rr.Sources = cloneSources(r.Sources)
	rr.Tests = make([]*RuleTest, len(r.Tests))
	for i, t := range r.Tests {
		tt := *t
		tt.Payload = clonePayloadMap(t.Payload)
		rr.Tests[i] = &tt
	}
	return &rr
}

func cloneFlow(f *Flow) *Flow {
	ff := *f
	ff.Refs = maps.Clone(f.Refs)
	ff.Requirements = slices.Clone(f.Requirements)
	ff.Sources = cloneSources(f.Sources)
	ff.Instances = cloneValues(f.Instances)
	for _, in := range ff.Instances {
		in.With = clonePayloadMap(in.With)
	}
	ff.Interruptions = cloneValues(f.Interruptions)
	for _, it := range ff.Interruptions {
		it.Instances = slices.Clone(it.Instances)
	}
	ff.Steps = make([]*Step, len(f.Steps))
	for i, s := range f.Steps {
		ss := *s
		ss.Instances = slices.Clone(s.Instances)
		ss.Holds = slices.Clone(s.Holds)
		ss.Releases = slices.Clone(s.Releases)
		ss.Sources = cloneSources(s.Sources)
		ss.Failures = make([]*Failure, len(s.Failures))
		for j, fl := range s.Failures {
			x := *fl
			x.Instances = slices.Clone(fl.Instances)
			ss.Failures[j] = &x
		}
		ff.Steps[i] = &ss
	}
	return &ff
}

// cloneValues copies a list of flat values (no pointers inside); nil
// stays nil.
func cloneValues[T any](xs []*T) []*T {
	if xs == nil {
		return nil
	}
	out := make([]*T, len(xs))
	for i, x := range xs {
		y := *x
		out[i] = &y
	}
	return out
}

// adopt copies what a write settled (identities, URIs, refs, positions) from
// the planned copy back into the caller's project, element by element. The
// two have the same shape: src is a Clone of dst.
func adopt(dst, src *Project) {
	dst.ID, dst.URI, dst.Pos = src.ID, src.URI, src.Pos
	for i, c := range dst.Contexts {
		sc := src.Contexts[i]
		c.ID, c.URI, c.Refs, c.Pos = sc.ID, sc.URI, sc.Refs, sc.Pos
		for j, r := range c.Relations {
			r.Pos = sc.Relations[j].Pos
		}
		for j, o := range c.Objects {
			adoptObject(o, sc.Objects[j])
		}
		for j, f := range c.Flows {
			sf := sc.Flows[j]
			f.ID, f.URI, f.Refs, f.Pos = sf.ID, sf.URI, sf.Refs, sf.Pos
			for k, s := range f.Steps {
				ss := sf.Steps[k]
				s.ID, s.URI, s.Pos = ss.ID, ss.URI, ss.Pos
			}
		}
	}
	for i, t := range dst.Glossary {
		st := src.Glossary[i]
		t.ID, t.URI, t.Pos = st.ID, st.URI, st.Pos
	}
	for i, r := range dst.Requirements {
		r.Pos = src.Requirements[i].Pos
	}
}

func adoptObject(o, so *Object) {
	o.ID, o.URI, o.Refs, o.Pos = so.ID, so.URI, so.Refs, so.Pos
	for k, f := range o.Fields {
		sf := so.Fields[k]
		f.ID, f.URI, f.Pos = sf.ID, sf.URI, sf.Pos
	}
	for k, m := range o.Machines {
		sm := so.Machines[k]
		m.ID, m.URI, m.Pos = sm.ID, sm.URI, sm.Pos
		for x, s := range m.States {
			ss := sm.States[x]
			s.ID, s.URI, s.Pos = ss.ID, ss.URI, ss.Pos
		}
		for x, t := range m.Transitions {
			st := sm.Transitions[x]
			t.ID, t.URI, t.Pos = st.ID, st.URI, st.Pos
		}
	}
	for k, r := range o.Rules {
		sr := so.Rules[k]
		r.UID, r.URI, r.Pos = sr.UID, sr.URI, sr.Pos
		for x, t := range r.Tests {
			t.Pos = sr.Tests[x].Pos
		}
	}
}
