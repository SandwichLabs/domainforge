package core

import (
	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// removalHints rewrites the hints of the problems a removal introduced
// that are there because a referrer still names what was removed: the
// referrer's fix, never the command that re-creates the removed element
// (docs/project-format.md, Edits, Confirmation). Each problem is matched
// to its referrer by the URI it carries and to a removed object by the
// name the referrer holds, never by message text.
// Only a removal (destructive) is rewritten.
func removalHints(destructive bool, before, after *model.Project, probs []contract.Problem) []contract.Problem {
	if !destructive || before == nil || len(probs) == 0 {
		return probs
	}
	rb, ra := model.Resolve(before), model.Resolve(after)
	// removed reports whether name, read from o (after's object), named an
	// object before the removal and names none now.
	removed := func(o *model.Object, name string) bool {
		ob := objectIn(before, o)
		return ob != nil && rb.Object(ob, name) != nil && ra.Object(o, name) == nil
	}
	out := make([]contract.Problem, len(probs))
	copy(out, probs)
	for i, p := range out {
		if p.URI == "" {
			continue
		}
		els := byFragment(after, p.URI)
		if len(els) != 1 {
			continue
		}
		el := els[0]
		switch {
		case p.Code == model.CodeUnknownType && el.kind == KindField:
			t, err := model.ParseType(el.fld.Type)
			if err != nil || t.Primitive != "" || t.Import != "" || !removed(el.obj, t.Target()) {
				continue
			}
			ref := quote(el.ctx.Name + "." + el.obj.Name + "." + el.fld.Name)
			out[i].Hint = "domainforge object field edit " + ref + " --type <type>, or domainforge object field rm " + ref
		case p.Code == model.CodeUnknownEvent && el.kind == KindTransition:
			if !removed(el.obj, el.tr.Event) {
				continue
			}
			ref := quote(machineRef(el.ctx, el.obj, el.mach) + "/" + el.tr.Key())
			out[i].Hint = "domainforge machine transition edit " + ref + " --event <Event>, or domainforge rm " + ref
		case p.Code == model.CodeFlowUnknownObject && (el.kind == KindFlow || el.kind == KindStep):
			out[i].Hint = "domainforge flow show " + quote(flowRef(el.ctx, el.flow))
		}
	}
	return out
}

// objectIn is the object of p with o's identity, else nil.
func objectIn(p *model.Project, o *model.Object) *model.Object {
	if o == nil || o.ID == "" {
		return nil
	}
	for _, c := range p.Contexts {
		for _, x := range c.Objects {
			if x.ID == o.ID {
				return x
			}
		}
	}
	return nil
}
