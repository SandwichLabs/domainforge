package core

// The not-found hint of a reference (docs/project-format.md, Hints: A
// reference that names nothing): the kind from --kind or the reference's
// shape, the hint the nearest parent that exists, and the message the name
// probably meant.

import (
	"slices"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/model"
)

// refNotFound is model.not_found for ref, of kind when it is not empty.
func refNotFound(p *model.Project, ref, kind string) error {
	what := ref
	if kind != "" {
		what = kind + " " + ref
	}
	hint, near := notFoundHint(p, ref, kind)
	if near != "" && near != ref {
		what += " is not in this project (did you mean " + near + "?)"
		return notFoundMsg(what, hint)
	}
	return notFound(what, hint)
}

// shapeKind is the kind a reference's shape names, "" when only its
// resolution can tell (a bare name: a context, object or term).
func shapeKind(ref string) string {
	switch {
	case strings.HasPrefix(ref, model.URIScheme):
		return "uri"
	case strings.HasPrefix(ref, "rule:"), model.IsRuleID(strings.ToUpper(ref)):
		return KindRule
	case strings.HasPrefix(ref, "machine:"):
		return KindMachine
	case strings.HasPrefix(ref, "flow:"):
		if strings.Contains(ref, "/") {
			return KindStep
		}
		return KindFlow
	case strings.HasPrefix(strings.ToUpper(ref), "REQ-"):
		return KindRequirement
	case strings.Contains(ref, "->"):
		return KindRelation
	case strings.Contains(ref, "#"):
		_, rest, _ := strings.Cut(ref, "#")
		switch _, after, ok := strings.Cut(rest, "/"); {
		case !ok:
			return KindMachine
		case strings.Contains(after, ":"):
			return KindTransition
		}
		return KindState
	case strings.Contains(ref, "/"):
		return KindStep
	}
	switch strings.Count(ref, ".") {
	case 1:
		return KindObject // or a flow: the same parent, the context
	case 2:
		return KindField
	}
	return ""
}

// notFoundHint is the hint for a reference that names nothing, and the
// name probably meant ("" when none is near).
func notFoundHint(p *model.Project, ref, kind string) (hint, near string) {
	k := kind
	if k == "" {
		k = shapeKind(ref)
	}
	ref = strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(ref, "rule:"), "flow:"), "machine:")
	switch k {
	case "uri":
		return "domainforge export", ""
	case KindRule:
		return "domainforge rule list", "" // a number is not a typo
	case KindRequirement:
		return "domainforge req list", ""
	case KindTerm:
		return "domainforge term list", model.Nearest(ref, glossaryNames(p))
	case KindContext:
		return "domainforge context list", model.Nearest(ref, contextNames(p))
	case KindRelation:
		from, _, _ := strings.Cut(ref, "->")
		if c := model.ContextNamed(p, strings.TrimSpace(from)); c != nil {
			return "domainforge context show " + quote(c.Name), ""
		}
		return "domainforge context list", ""
	case KindMachine, KindState, KindTransition:
		return machineHint(p, ref, k)
	case KindStep:
		flowPart, cmd, _ := strings.Cut(ref, "/")
		el, err := resolve(p, flowPart, KindFlow)
		if err != nil {
			return flowHint(p, flowPart)
		}
		names := make([]string, 0, len(el.flow.Steps))
		for _, s := range el.flow.Steps {
			names = append(names, flowRef(el.ctx, el.flow)+"/"+s.Command)
		}
		return "domainforge flow show " + quote(flowRef(el.ctx, el.flow)), nearIn(flowRef(el.ctx, el.flow)+"/"+cmd, names)
	case KindFlow:
		return flowHint(p, ref)
	case KindField:
		i := strings.LastIndex(ref, ".")
		if i < 0 {
			return "domainforge object list", ""
		}
		c, o, err := findObject(p, ref[:i])
		if err != nil {
			return objectHint(p, ref[:i], KindObject)
		}
		names := make([]string, 0, len(o.Fields))
		for _, f := range o.Fields {
			names = append(names, objRef(c, o)+"."+f.Name)
		}
		return "domainforge object show " + quote(objRef(c, o)), nearIn(objRef(c, o)+"."+ref[i+1:], names)
	case KindObject:
		if kind == "" {
			// Only the shape says object: a flow of that name resolves too.
			return objectHint(p, ref, KindObject, KindFlow)
		}
		return objectHint(p, ref, KindObject)
	}
	// A bare name: a context, an object or a term, in that order on a tie.
	var names []string
	names = append(names, contextNames(p)...)
	for _, c := range p.Contexts {
		for _, o := range c.Objects {
			names = append(names, o.Name)
		}
	}
	names = append(names, glossaryNames(p)...)
	return "domainforge context list", model.Nearest(ref, names)
}

// machineHint is the hint for a machine, state or transition reference
// (kind k) that names nothing.
func machineHint(p *model.Project, ref, k string) (string, string) {
	objPart, rest, hasHash := strings.Cut(ref, "#")
	if !hasHash {
		return machineFormHint(p, ref, k)
	}
	mach, sub, hasSub := strings.Cut(rest, "/")
	c, o, err := findObject(p, objPart)
	if err != nil {
		return objectHint(p, objPart, KindObject)
	}
	m := model.MachineNamed(o, mach)
	if m == nil {
		names := make([]string, 0, len(o.Machines))
		for _, x := range o.Machines {
			names = append(names, objRef(c, o)+"#"+x.Name)
		}
		return "domainforge machine list --object " + quote(objRef(c, o)), nearIn(objRef(c, o)+"#"+mach, names)
	}
	mref := machineRef(c, o, m)
	if hasSub && !strings.Contains(sub, ":") {
		names := make([]string, 0, len(m.States))
		for _, s := range m.States {
			names = append(names, mref+"/"+s.Name)
		}
		return "domainforge machine show " + quote(mref), nearIn(mref+"/"+sub, names)
	}
	return "domainforge machine show " + quote(mref), ""
}

// objectHint is the hint for Context.Object (or a bare Object) that names
// no element of kinds (an object, a flow or both): the context's contents
// when the context exists, and only names of those kinds, so the name it
// suggests resolves as the same kind.
func objectHint(p *model.Project, ref string, kinds ...string) (string, string) {
	objects, flows := slices.Contains(kinds, KindObject), slices.Contains(kinds, KindFlow)
	list := "domainforge object list"
	if !objects {
		list = "domainforge flow list"
	}
	ctxName, name, ok := strings.Cut(ref, ".")
	if !ok {
		var names []string
		for _, c := range p.Contexts {
			names = append(names, childNames(c, objects, flows, false)...)
		}
		return list, model.Nearest(ref, names)
	}
	c := model.ContextNamed(p, ctxName)
	if c == nil {
		return "domainforge context list", nearIn(ref, contextNames(p))
	}
	return "domainforge context show " + quote(c.Name), nearIn(c.Name+"."+name, childNames(c, objects, flows, true))
}

// childNames is a context's objects' and flows' names, qualified by the
// context when qualified is set.
func childNames(c *model.Context, objects, flows, qualified bool) []string {
	prefix := ""
	if qualified {
		prefix = c.Name + "."
	}
	var names []string
	if objects {
		for _, o := range c.Objects {
			names = append(names, prefix+o.Name)
		}
	}
	if flows {
		for _, f := range c.Flows {
			names = append(names, prefix+f.Name)
		}
	}
	return names
}

// flowHint is the hint for Context.Flow (or a bare Flow) that names no
// flow: only flows are suggested.
func flowHint(p *model.Project, ref string) (string, string) {
	return objectHint(p, ref, KindFlow)
}

// machineFormHint is the hint for a machine, state or transition reference
// without its #: no name near it is one of those kinds, so it suggests only
// the machine an object of that exact name has (when it has one, the
// machine reference resolves) and lists the machines.
func machineFormHint(p *model.Project, ref, kind string) (string, string) {
	c, o, err := findObject(p, ref)
	if err != nil {
		return "domainforge machine list", ""
	}
	hint := "domainforge machine list --object " + quote(objRef(c, o))
	if kind == KindMachine && len(o.Machines) == 1 {
		return hint, machineRef(c, o, o.Machines[0])
	}
	return hint, ""
}

// nearIn is the candidate nearest to ref, comparing the last segment only
// (the parent is the same), or "" when none is near.
func nearIn(ref string, candidates []string) string {
	last := func(s string) string {
		if i := strings.LastIndexAny(s, "./#"); i >= 0 {
			return s[i+1:]
		}
		return s
	}
	lasts := make([]string, len(candidates))
	for i, c := range candidates {
		lasts[i] = last(c)
	}
	n := model.Nearest(last(ref), lasts)
	if n == "" {
		return ""
	}
	for i, l := range lasts {
		if l == n {
			return candidates[i]
		}
	}
	return ""
}

func contextNames(p *model.Project) []string {
	out := make([]string, 0, len(p.Contexts))
	for _, c := range p.Contexts {
		out = append(out, c.Name)
	}
	return out
}

func glossaryNames(p *model.Project) []string {
	out := make([]string, 0, len(p.Glossary))
	for _, t := range p.Glossary {
		out = append(out, t.Name)
	}
	return out
}
