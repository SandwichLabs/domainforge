package gen

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/textsafe"
)

// Sources in the generated output (docs/generation.md, Sources): the
// model's citations and code locations, as x-domainforge-sources on a
// schema, a property or a tag, sources inside an x-domainforge-*
// extension, and x-domainforge-requirements; TLA+ writes them as
// comments (tla.go). An element without sources writes nothing.

// DefaultSourceKeys are what OpenAPI and JSON Schema write of a source
// unless source_keys widens it.
const DefaultSourceKeys = "ref,url"

// sourceKeysSetting is the source_keys setting both schema targets take.
var sourceKeysSetting = Setting{Key: "source_keys",
	Doc:   "which keys of each source x-domainforge-sources and x-domainforge-requirements write: a comma-separated list of ref, path, line, symbol, url and note (default ref,url; paths, symbols and notes of a code base often should not be published)",
	def:   fixed(DefaultSourceKeys),
	check: checkSourceKeys,
}

func checkSourceKeys(v string) error {
	seen := map[string]bool{}
	for _, k := range strings.Split(v, ",") {
		k = strings.TrimSpace(k)
		switch {
		case !slices.Contains(model.SourceKeys(), k):
			return fmt.Errorf("%s is not a source key: give a comma-separated list of %s", textsafe.Echo(k, MaxEcho), strings.Join(model.SourceKeys(), ", "))
		case seen[k]:
			return fmt.Errorf("%s is given twice", k)
		}
		seen[k] = true
	}
	return nil
}

// parseSourceKeys is the set of keys a source_keys value names.
func parseSourceKeys(v string) map[string]bool {
	out := map[string]bool{}
	for _, k := range strings.Split(v, ",") {
		out[strings.TrimSpace(k)] = true
	}
	return out
}

// citations is a list of sources as a node of src, keeping only keys (and
// only a url validate accepts); nil when nothing is left.
func citations(srcs []model.Source, keys map[string]bool, src *Source) *Node {
	if len(srcs) == 0 {
		return nil
	}
	var out *Node
	for _, s := range srcs {
		n := obj(src)
		set := func(key, v string) {
			if v != "" && keys[key] {
				n.set(key, str(v))
			}
		}
		set("ref", s.Ref)
		path := s.Path
		if path != "" && src != nil && src.Rebase != nil {
			// An imported element's path is relative to its own
			// project's source base: rebased, or left out (with its line).
			var ok bool
			if path, ok = src.Rebase(path); !ok {
				path, s.Line = "", nil
			}
		}
		set("path", path)
		if s.Line != nil && keys["line"] {
			n.set("line", integer(int64(*s.Line)))
		}
		set("symbol", s.Symbol)
		if model.SourceURLOK(s.URL) {
			set("url", s.URL)
		}
		set("note", s.Note)
		if n.empty() {
			continue
		}
		if out == nil {
			out = list()
		}
		out.add(n)
	}
	return out
}

// setCitations sets key to the element's sources when there are any.
func setCitations(n *Node, key string, srcs []model.Source, keys map[string]bool, src *Source) {
	if c := citations(srcs, keys, src); c != nil {
		n.set(key, c)
	}
}

// requirementsExtension is x-domainforge-requirements: the requirements
// o links, then those its emitted rules link, each once, that have an
// external ID or sources.
func (g *generator) requirementsExtension(o *model.Object, keys map[string]bool) *Node {
	var ids []string
	add := func(list []string) {
		for _, id := range list {
			if !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
	}
	add(o.Requirements)
	for _, r := range o.Rules {
		if r.Expression != "" {
			add(r.Requirements)
		}
	}
	var out *Node
	imp := g.r.ImportOf(o)
	for _, id := range ids {
		q := g.r.RequirementOf(o, id)
		if q == nil {
			continue
		}
		var src *Source
		switch qi, _, ok := model.SplitImport(id); {
		case imp != nil:
			// An inlined imported object's links are its own project's:
			// written qualified, as this project would name them.
			src = g.src.importedRequirement(imp, q)
			id = imp.Name + ":" + q.ID
		case ok:
			src = g.src.importedRequirement(g.r.Import(qi), q)
		default:
			src = g.src.requirement(q)
			id = q.ID
		}
		cs := citations(q.Sources, keys, src)
		if q.ExternalID == "" && cs == nil {
			continue
		}
		e := obj(src).set("id", str(id))
		if q.ExternalID != "" {
			e.set("external_id", str(q.ExternalID))
		}
		if cs != nil {
			e.set("sources", cs)
		}
		if out == nil {
			out = list()
		}
		out.add(e)
	}
	return out
}

// tlaSourceLines are the TLA+ comment lines of an element's sources: every
// key, through tlaComment.
func tlaSourceLines(srcs []model.Source) []string {
	var out []string
	for _, s := range srcs {
		var parts []string
		if s.Ref != "" {
			parts = append(parts, s.Ref)
		}
		if s.Path != "" {
			p := s.Path
			if s.Line != nil {
				p += ":" + strconv.Itoa(*s.Line)
			}
			parts = append(parts, p)
		}
		if s.Symbol != "" {
			parts = append(parts, s.Symbol)
		}
		if model.SourceURLOK(s.URL) {
			parts = append(parts, "<"+s.URL+">")
		}
		if s.Note != "" {
			parts = append(parts, s.Note)
		}
		if len(parts) > 0 {
			out = append(out, `\* source: `+tlaComment(strings.Join(parts, " | ")))
		}
	}
	return out
}
