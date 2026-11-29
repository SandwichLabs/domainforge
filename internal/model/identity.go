package model

import (
	"fmt"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
)

// CodeMissingID is the problem code for Plan given an element without an
// identity: a caller bug (call AssignIDs first; core's edit does).
const CodeMissingID = "model.missing_id"

// claim is one element's hold on an identity (a URI fragment).
type claim struct {
	id   *string
	uri  string // the meta URI it was read with, if any
	ref  element
	what string // "object Order", for messages
	elem string // "Order.id", for locations
	pos  Pos
	// rank is how surely the element is the one its meta URI was minted
	// for, when another element carries the same fragment: rankFits when
	// the URI's path still names it, rankFile when it is still in the file
	// the URI's path names (renamed by hand, not copied), else rankNone. A
	// copied file keeps the original's URI, so its path names the
	// original, not the copy, and the copy is in another file.
	rank int
}

// Claim ranks, best last.
const (
	rankNone = iota
	rankFile
	rankFits
)

// rankOf ranks an element's hold on its URI: fits (the URI path names it),
// else whether file is the file the URI path names (want maps the path to
// that file, "" when it names none).
func rankOf(fits bool, file string, want string) int {
	switch {
	case fits:
		return rankFits
	case want != "" && strings.EqualFold(file, want): // Order.yaml on a caseless disk
		return rankFile
	}
	return rankNone
}

// contextFileOf is the context.yaml a context URI path names
// (ordering: contexts/ordering/context.yaml).
func contextFileOf(path string) string {
	if path == "" || strings.Contains(path, "/") {
		return ""
	}
	return "contexts/" + path + "/context.yaml"
}

// objectFileOf is the file an object URI path names (ordering/Order:
// contexts/ordering/objects/order.yaml).
func objectFileOf(path string) string {
	ctx, name, ok := strings.Cut(path, "/")
	if !ok || name == "" || strings.Contains(name, "/") || strings.HasPrefix(name, "flow:") {
		return ""
	}
	return "contexts/" + ctx + "/objects/" + Kebab(name) + ".yaml"
}

// flowFileOf is the file a flow URI path names (ordering/flow:PlaceOrder:
// contexts/ordering/flows/place-order.yaml).
func flowFileOf(path string) string {
	ctx, name, ok := strings.Cut(path, "/flow:")
	if !ok || name == "" || strings.Contains(ctx, "/") || strings.Contains(name, "/") {
		return ""
	}
	return "contexts/" + ctx + "/flows/" + Kebab(name) + ".yaml"
}

// claims lists every element's identity in a fixed order: the project, then
// each context, its objects and their fields, then the glossary.
func claims(p *Project) []claim {
	out := []claim{{id: &p.ID, uri: p.URI, what: "the project", elem: "project", pos: p.Pos, rank: rankFits}}
	for _, c := range p.Contexts {
		ctxPath := Kebab(c.Name)
		cp := uriPath(c.URI)
		out = append(out, claim{&c.ID, c.URI, element{ctx: c}, "context " + c.Name, c.Name, c.Pos,
			rankOf(cp == ctxPath, c.Pos.File, contextFileOf(cp))})
		for _, o := range c.Objects {
			op := uriPath(o.URI)
			fits := rankOf(op == ctxPath+"/"+o.Name, o.Pos.File, objectFileOf(op))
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
			fp := uriPath(f.URI)
			fits := rankOf(fp == ctxPath+"/flow:"+f.Name, f.Pos.File, flowFileOf(fp))
			out = append(out, claim{&f.ID, f.URI, element{ctx: c, sub: f}, "flow " + c.Name + "." + f.Name, f.Name, f.Pos, fits})
			for _, s := range f.Steps {
				out = append(out, claim{&s.ID, s.URI, element{ctx: c, sub: s},
					"step " + c.Name + "." + f.Name + "/" + s.Command, f.Name + "/" + s.Command, s.Pos, fits})
			}
		}
	}
	for _, t := range p.Glossary {
		out = append(out, claim{&t.ID, t.URI, element{term: t}, "term " + t.Name, t.Name, t.Pos, rankFits})
	}
	return out
}

// losers returns the claims that must give up a repeated identity, each
// with the claim that keeps it. Of the claims on one fragment, the best
// ranked keeps it: the one whose URI still names it, else the one still in
// the file its URI names, else the first in order. That is a guess from
// what the files say, usually right (a copy of order.yaml is a new file
// whose URI still names Order) but not always (an original renamed and
// moved by hand while a copy took its old file), so the meta.duplicate_id
// warning says how to choose the other.
func losers(cs []claim) map[*string]claim {
	keeper := map[string]int{} // fragment -> index of the claim keeping it
	for i, c := range cs {
		if *c.id == "" {
			continue
		}
		k, seen := keeper[*c.id]
		if !seen || c.rank > cs[k].rank {
			keeper[*c.id] = i
		}
	}
	out := map[*string]claim{}
	for i, c := range cs {
		if *c.id != "" && keeper[*c.id] != i {
			out[c.id] = cs[keeper[*c.id]]
		}
	}
	return out
}

// lostID reports whether id is among lost.
func lostID(lost map[*string]claim, id *string) bool {
	_, ok := lost[id]
	return ok
}

// AssignIDs gives a new ULID from ids to every element that has none, whose
// identity is not a ULID, or whose identity another element keeps (a copied
// file). Elements that already have a sound identity keep it. ids may be nil
// when nothing needs one; otherwise a nil ids is a model.missing_id error.
func AssignIDs(p *Project, ids IDs) error {
	cs := claims(p)
	lost := losers(cs)
	for _, c := range cs {
		if IsULID(*c.id) && !lostID(lost, c.id) {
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
		case lostID(lost, c.id):
			return missingID(c, "another element has the same identity")
		}
	}
	return nil
}

func missingID(c claim, why string) *contract.Error {
	return &contract.Error{Exit: contract.ExitInternal, Problems: []contract.Problem{{
		Code: CodeMissingID, Severity: contract.SeverityError,
		Message:  fmt.Sprintf("%s cannot be written: %s; call model.AssignIDs first (core's edit does)", c.what, why),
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
