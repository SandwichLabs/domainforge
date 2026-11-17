package model

// claim is one element's hold on an identity (a URI fragment).
type claim struct {
	id   *string
	elem element
	what string
	pos  Pos
	// fits is true when the element's own meta URI path still matches it.
	// A copied file keeps the original's URI, so its path names the
	// original, not the copy.
	fits bool
}

// claims lists every element's identity in a fixed order: the project, then
// each context, its objects and their fields, then the glossary.
func claims(p *Project) []claim {
	out := []claim{{id: &p.ID, what: "the project", pos: p.Pos, fits: true}}
	for _, c := range p.Contexts {
		ctxPath := Kebab(c.Name)
		out = append(out, claim{&c.ID, element{ctx: c}, "context " + c.Name, c.Pos, uriPath(c.URI) == ctxPath})
		for _, o := range c.Objects {
			objPath := ctxPath + "/" + o.Name
			fits := uriPath(o.URI) == objPath
			out = append(out, claim{&o.ID, element{ctx: c, obj: o}, "object " + o.Name, o.Pos, fits})
			for _, f := range o.Fields {
				// Fields go with their object: meta.fields is keyed by name.
				out = append(out, claim{&f.ID, element{ctx: c, obj: o, field: f}, "field " + o.Name + "." + f.Name, f.Pos, fits})
			}
		}
	}
	for _, t := range p.Glossary {
		out = append(out, claim{&t.ID, element{term: t}, "term " + t.Name, t.Pos, true})
	}
	return out
}

// losers returns the claims that must give up a repeated identity. Of the
// claims on one fragment, the first whose URI still fits its element keeps
// it (so a copy of order.yaml never takes Order's identity, whatever the
// copy is called); when none or several fit, the first in order keeps it.
func losers(cs []claim) map[*string]bool {
	keeper := map[string]int{} // fragment -> index of the claim keeping it
	for i, c := range cs {
		if *c.id == "" {
			continue
		}
		k, seen := keeper[*c.id]
		if !seen || (c.fits && !cs[k].fits) {
			keeper[*c.id] = i
		}
	}
	out := map[*string]bool{}
	for i, c := range cs {
		if *c.id != "" && keeper[*c.id] != i {
			out[c.id] = true
		}
	}
	return out
}
