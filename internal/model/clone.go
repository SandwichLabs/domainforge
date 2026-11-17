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
	q.Contexts = make([]*Context, len(p.Contexts))
	for i, c := range p.Contexts {
		cc := *c
		cc.Refs = maps.Clone(c.Refs)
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
			oo.Fields = make([]*Field, len(o.Fields))
			for k, f := range o.Fields {
				ff := *f
				ff.Enum = slices.Clone(f.Enum)
				oo.Fields[k] = &ff
			}
			cc.Objects[j] = &oo
		}
		q.Contexts[i] = &cc
	}
	q.Glossary = make([]*Term, len(p.Glossary))
	for i, t := range p.Glossary {
		tt := *t
		tt.Synonyms, tt.Forbidden = slices.Clone(t.Synonyms), slices.Clone(t.Forbidden)
		q.Glossary[i] = &tt
	}
	q.Requirements = make([]*Requirement, len(p.Requirements))
	for i, r := range p.Requirements {
		rr := *r
		rr.Acceptance = slices.Clone(r.Acceptance)
		q.Requirements[i] = &rr
	}
	return &q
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
			so := sc.Objects[j]
			o.ID, o.URI, o.Refs, o.Pos = so.ID, so.URI, so.Refs, so.Pos
			for k, f := range o.Fields {
				sf := so.Fields[k]
				f.ID, f.URI, f.Pos = sf.ID, sf.URI, sf.Pos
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
