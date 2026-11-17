package model

import (
	"fmt"

	"github.com/SandwichLabs/domainforge/internal/contract"
)

// CodeMissingID is the problem code for Plan given an element without an
// identity: a caller bug (call AssignIDs first; Save does).
const CodeMissingID = "model.missing_id"

// claim is one element's hold on an identity (a URI fragment).
type claim struct {
	id   *string
	uri  string // the meta URI it was read with, if any
	ref  element
	what string // "object Order", for messages
	elem string // "Order.id", for locations
	pos  Pos
	// fits is true when the element's own meta URI path still matches it.
	// A copied file keeps the original's URI, so its path names the
	// original, not the copy.
	fits bool
}

// claims lists every element's identity in a fixed order: the project, then
// each context, its objects and their fields, then the glossary.
func claims(p *Project) []claim {
	out := []claim{{id: &p.ID, uri: p.URI, what: "the project", elem: "project", pos: p.Pos, fits: true}}
	for _, c := range p.Contexts {
		ctxPath := Kebab(c.Name)
		out = append(out, claim{&c.ID, c.URI, element{ctx: c}, "context " + c.Name, c.Name, c.Pos, uriPath(c.URI) == ctxPath})
		for _, o := range c.Objects {
			fits := uriPath(o.URI) == ctxPath+"/"+o.Name
			out = append(out, claim{&o.ID, o.URI, element{ctx: c, obj: o}, "object " + o.Name, o.Name, o.Pos, fits})
			for _, f := range o.Fields {
				// Fields go with their object: meta.fields is keyed by name.
				out = append(out, claim{&f.ID, f.URI, element{ctx: c, obj: o, field: f},
					"field " + o.Name + "." + f.Name, o.Name + "." + f.Name, f.Pos, fits})
			}
			// So do machines, their states and transitions, and rules.
			for _, m := range o.Machines {
				mref := o.Name + "#" + m.Name
				out = append(out, claim{&m.ID, m.URI, element{ctx: c, obj: o, sub: m}, "machine " + mref, mref, m.Pos, fits})
				for _, st := range m.States {
					out = append(out, claim{&st.ID, st.URI, element{ctx: c, obj: o, sub: st},
						"state " + mref + "/" + st.Name, mref + "/" + st.Name, st.Pos, fits})
				}
				for _, t := range m.Transitions {
					out = append(out, claim{&t.ID, t.URI, element{ctx: c, obj: o, sub: t},
						"transition " + mref + "/" + t.Key(), mref + "/" + t.Key(), t.Pos, fits})
				}
			}
			for _, r := range o.Rules {
				out = append(out, claim{&r.UID, r.URI, element{ctx: c, obj: o, sub: r}, "rule " + r.ID, r.ID, r.Pos, fits})
			}
		}
		for _, f := range c.Flows {
			fits := uriPath(f.URI) == ctxPath+"/flow:"+f.Name
			out = append(out, claim{&f.ID, f.URI, element{ctx: c, sub: f}, "flow " + c.Name + "." + f.Name, f.Name, f.Pos, fits})
			for _, s := range f.Steps {
				out = append(out, claim{&s.ID, s.URI, element{ctx: c, sub: s},
					"step " + c.Name + "." + f.Name + "/" + s.Command, f.Name + "/" + s.Command, s.Pos, fits})
			}
		}
	}
	for _, t := range p.Glossary {
		out = append(out, claim{&t.ID, t.URI, element{term: t}, "term " + t.Name, t.Name, t.Pos, true})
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

// AssignIDs gives a new ULID from ids to every element that has none, whose
// identity is not a ULID, or whose identity another element keeps (a copied
// file). Elements that already have a sound identity keep it. ids may be nil
// when nothing needs one; otherwise a nil ids is a model.missing_id error.
func AssignIDs(p *Project, ids IDs) error {
	cs := claims(p)
	lost := losers(cs)
	for _, c := range cs {
		if IsULID(*c.id) && !lost[c.id] {
			continue
		}
		if ids == nil {
			return missingID(c, "no identity source was given")
		}
		id, err := ids.NewID()
		if err != nil {
			return &contract.Error{Exit: contract.ExitInternal, Err: err, Problems: []contract.Problem{{
				Code: CodeMissingID, Severity: contract.SeverityError, Message: "mint an identity: " + err.Error(),
			}}}
		}
		*c.id = id
	}
	return nil
}

// checkIDs is Plan's precondition: every element has its own ULID.
func checkIDs(p *Project) error {
	cs := claims(p)
	lost := losers(cs)
	for _, c := range cs {
		switch {
		case !IsULID(*c.id):
			return missingID(c, "it has no identity")
		case lost[c.id]:
			return missingID(c, "another element has the same identity")
		}
	}
	return nil
}

func missingID(c claim, why string) *contract.Error {
	return &contract.Error{Exit: contract.ExitInternal, Problems: []contract.Problem{{
		Code: CodeMissingID, Severity: contract.SeverityError,
		Message:  fmt.Sprintf("%s cannot be written: %s; call model.AssignIDs first (Save does)", c.what, why),
		Location: location(c.pos, c.elem),
	}}}
}

// ReleaseCopiedIDs gives up the identities that elements hold only as
// copies (a copied file keeps its source's fragments): of the elements
// that share a fragment, the one whose own meta URI still names it keeps
// it (see losers), and the others lose it, to be given a new one by
// AssignIDs. Call it before RefreshURIs, which rewrites every URI to fit
// its element and would make the copy look like the original.
func ReleaseCopiedIDs(p *Project) {
	cs := claims(p)
	for id := range losers(cs) {
		*id = ""
	}
}
