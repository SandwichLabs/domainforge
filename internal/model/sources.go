package model

import (
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"

	"github.com/SandwichLabs/domainforge/internal/contract"
)

// Sources (docs/project-format.md, Sources): citations and code locations
// on requirements, terms, contexts, objects, fields, machines, transitions,
// rules, flows and steps. A source is a value of its element: no identity,
// no meta entry, moved, copied and removed with it.

// Source is one citation or code location.
type Source struct {
	Ref    string `json:"ref,omitempty"`
	Path   string `json:"path,omitempty"`
	Line   *int   `json:"line,omitempty"`
	Symbol string `json:"symbol,omitempty"`
	URL    string `json:"url,omitempty"`
	Note   string `json:"note,omitempty"`
}

// Source limits and problem codes.
const (
	MaxSources      = 64
	MaxSourceRef    = 512
	MaxSourceSymbol = 512
	MaxSourcePath   = MaxPath
	MaxSourceURL    = 2048
	MaxSourceNote   = 4096
	MaxSourceLine   = 1<<31 - 1

	CodeSourceEmpty     = "source.empty"
	CodeSourceBadURL    = "source.bad_url"
	CodeSourceBadPath   = "source.bad_path"
	CodeSourceBadLine   = "source.bad_line"
	CodeSourceURLToken  = "source.url_token"
	CodeSourceDuplicate = "source.duplicate"
)

// SourceKeys are a source's keys, in the order they are written.
func SourceKeys() []string { return []string{"ref", "path", "line", "symbol", "url", "note"} }

// cloneSources copies a list of sources (nil stays nil).
func cloneSources(s []Source) []Source {
	if s == nil {
		return nil
	}
	out := make([]Source, len(s))
	for i, x := range s {
		out[i] = x
		out[i].Line = clonePtr(x.Line)
	}
	return out
}

// SameSource reports two sources equal but for their note.
func SameSource(a, b Source) bool { return sameSource(a, b) }

// sameSource reports two sources equal but for their note.
func sameSource(a, b Source) bool {
	return a.Ref == b.Ref && a.Path == b.Path && a.Symbol == b.Symbol && a.URL == b.URL && eqLine(a.Line, b.Line)
}

func eqLine(a, b *int) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// SourcesEqual reports two lists equal, notes included.
func SourcesEqual(a, b []Source) bool {
	return slices.EqualFunc(a, b, func(x, y Source) bool { return sameSource(x, y) && x.Note == y.Note })
}

// SourceTooLong says which field of a source is over its limit, or "".
func SourceTooLong(s Source) string {
	for _, f := range []struct {
		key string
		n   int
		max int
	}{{"ref", len(s.Ref), MaxSourceRef}, {"path", len(s.Path), MaxSourcePath}, {"symbol", len(s.Symbol), MaxSourceSymbol},
		{"url", len(s.URL), MaxSourceURL}, {"note", len(s.Note), MaxSourceNote}} {
		if f.n > f.max {
			return fmt.Sprintf("its %s is %d bytes long; the limit is %d", f.key, f.n, f.max)
		}
	}
	return ""
}

// SourceFault is one structural fault of a source (model.invalid): a field
// over its limit, or holding a hidden rune, or not UTF-8.
func SourceFault(s Source) string {
	for _, f := range []struct {
		key, v string
		max    int
		note   bool
	}{
		{"ref", s.Ref, MaxSourceRef, false}, {"path", s.Path, MaxSourcePath, false},
		{"symbol", s.Symbol, MaxSourceSymbol, false}, {"url", s.URL, MaxSourceURL, false},
		{"note", s.Note, MaxSourceNote, true},
	} {
		switch {
		case len(f.v) > f.max:
			return fmt.Sprintf("its %s is %d bytes long; the limit is %d", f.key, len(f.v), f.max)
		case !utf8.ValidString(f.v):
			return fmt.Sprintf("its %s is not UTF-8", f.key)
		case !f.note && strings.ContainsFunc(f.v, HiddenRune):
			return fmt.Sprintf("its %s holds a control, line break or format character", f.key)
		case f.note && strings.ContainsFunc(f.v, func(r rune) bool { return ControlRune(r) && r != '\n' && r != '\t' && r != '\r' }):
			return fmt.Sprintf("its %s holds a control character", f.key)
		}
	}
	return ""
}

// SourceIssue is a semantic problem of one source: its code, the key it is
// about (for Problem.Field) and a message.
type SourceIssue struct {
	Code, Key, Message string
}

// CheckSource returns the semantic problems of one source, errors first
// (source.empty, source.bad_path, source.bad_line, source.bad_url), then
// the warning source.url_token.
func CheckSource(s Source) []SourceIssue {
	var out []SourceIssue
	if s.Ref == "" && s.Path == "" && s.URL == "" {
		out = append(out, SourceIssue{CodeSourceEmpty, "", "a source needs a ref, a path or a url"})
	}
	if s.Path != "" && !CleanRelPath(s.Path, false).OK() {
		out = append(out, SourceIssue{CodeSourceBadPath, "path", fmt.Sprintf("the path %q is not a clean relative path (no leading /, backslash, empty, . or .. segment), relative to the source base", ClipAt(s.Path, 64))})
	}
	if s.Line != nil {
		switch {
		case *s.Line < 1 || *s.Line > MaxSourceLine:
			out = append(out, SourceIssue{CodeSourceBadLine, "line", fmt.Sprintf("line %d is not a line number (1 to %d)", *s.Line, MaxSourceLine)})
		case s.Path == "":
			out = append(out, SourceIssue{CodeSourceBadLine, "line", "a line needs a path"})
		}
	}
	if s.URL != "" {
		if why := urlFault(s.URL); why != "" {
			out = append(out, SourceIssue{CodeSourceBadURL, "url", fmt.Sprintf("the url %q %s", ClipAt(s.URL, 64), why)})
		} else if name := tokenParam(s.URL); name != "" {
			out = append(out, SourceIssue{CodeSourceURLToken, "url", fmt.Sprintf("the url's query parameter %q looks like a credential; a source URL is committed and written into generated files", ClipAt(name, 64))})
		}
	}
	return out
}

// SourceURLOK reports whether a url is one validate accepts (generators
// leave any other out).
func SourceURLOK(u string) bool { return urlFault(u) == "" }

func urlFault(raw string) string {
	if strings.ContainsFunc(raw, func(r rune) bool { return r == ' ' || HiddenRune(r) || r == '\t' }) {
		return "holds white space or a control character"
	}
	u, err := url.Parse(raw)
	switch {
	case err != nil:
		return "does not parse"
	case u.Scheme != "https" && u.Scheme != "http":
		return "is not an absolute https or http URL"
	case u.Opaque != "" || u.Hostname() == "":
		return "has no host"
	case u.User != nil:
		return "carries user information (user:password@); a citation must not carry a credential"
	}
	return ""
}

var tokenNames = []string{"token", "key", "secret", "signature", "sig", "password", "auth", "access_token", "private_token"}

// tokenParam is the first query parameter named like a credential, read
// from the raw query (split on & and ;, each name unescaped when it can
// be), so a query that does not parse is still scanned.
func tokenParam(raw string) string {
	_, query, ok := strings.Cut(raw, "?")
	if !ok {
		return ""
	}
	query, _, _ = strings.Cut(query, "#")
	for _, pair := range strings.FieldsFunc(query, func(r rune) bool { return r == '&' || r == ';' }) {
		name, _, _ := strings.Cut(pair, "=")
		if un, err := url.QueryUnescape(name); err == nil {
			name = un
		}
		if slices.Contains(tokenNames, strings.ToLower(strings.TrimSpace(name))) {
			return name
		}
	}
	return ""
}

// SourceHolder is one element that carries sources, as the walk over a
// project finds it.
type SourceHolder struct {
	Kind    string // context, object, field, machine, transition, rule, flow, step, term, requirement
	Label   string // as a problem names it (Order.total, R-001)
	Loc     string // its problem location
	URI     string // its meta URI (empty without an identity)
	Sources *[]Source
	// Within lists the URIs of the elements it is inside (its context,
	// object, machine, flow), outermost first.
	Within []string
}

// Holder kinds.
const (
	HolderContext     = "context"
	HolderObject      = "object"
	HolderField       = "field"
	HolderMachine     = "machine"
	HolderTransition  = "transition"
	HolderRule        = "rule"
	HolderFlow        = "flow"
	HolderStep        = "step"
	HolderTerm        = "term"
	HolderRequirement = "requirement"
)

// SourceHolders lists every element that can carry sources, in model order:
// requirements, terms, then each context with its objects (fields,
// machines and transitions, rules) and flows (steps).
func SourceHolders(p *Project) []SourceHolder {
	var out []SourceHolder
	add := func(h SourceHolder) { out = append(out, h) }
	for _, q := range p.Requirements {
		add(SourceHolder{HolderRequirement, q.ID, location(orFile(q.Pos, RequirementFile(p, q)), q.ID), RequirementURI(p, q), &q.Sources, nil})
	}
	for _, t := range p.Glossary {
		add(SourceHolder{HolderTerm, t.Name, location(orFile(t.Pos, TermFile(p, t)), t.Name), idURI(t.ID, TermURI(p, t)), &t.Sources, nil})
	}
	for _, c := range p.Contexts {
		cu := idURI(c.ID, ContextURI(p, c))
		add(SourceHolder{HolderContext, c.Name, ctxLoc(c), cu, &c.Sources, nil})
		for _, o := range c.Objects {
			ou := idURI(o.ID, ObjectURI(p, c, o))
			in := []string{cu, ou}
			add(SourceHolder{HolderObject, o.Name, objLoc(c, o), ou, &o.Sources, in[:1]})
			for _, f := range o.Fields {
				add(SourceHolder{HolderField, o.Name + "." + f.Name, fieldLoc(c, o, f), idURI(f.ID, FieldURI(p, c, o, f)), &f.Sources, in})
			}
			for _, m := range o.Machines {
				mu := idURI(m.ID, MachineURI(p, c, o, m))
				add(SourceHolder{HolderMachine, o.Name + "#" + m.Name, machineLoc(c, o, m), mu, &m.Sources, in})
				for _, t := range m.Transitions {
					add(SourceHolder{HolderTransition, o.Name + "#" + m.Name + "/" + t.Key(), transitionLoc(c, o, m, t), idURI(t.ID, TransitionURI(p, c, o, m, t)), &t.Sources, []string{cu, ou, mu}})
				}
			}
			for _, r := range o.Rules {
				add(SourceHolder{HolderRule, r.ID, ruleLoc(c, o, r), idURI(r.UID, RuleURI(p, c, o, r)), &r.Sources, in})
			}
		}
		for _, f := range c.Flows {
			fu := idURI(f.ID, FlowURI(p, c, f))
			add(SourceHolder{HolderFlow, f.Name, flowLoc(c, f), fu, &f.Sources, []string{cu}})
			for _, s := range f.Steps {
				add(SourceHolder{HolderStep, f.Name + "/" + s.Command, stepLoc(c, f, s), idURI(s.ID, StepURI(p, c, f, s)), &s.Sources, []string{cu, fu}})
			}
		}
	}
	return out
}

func idURI(id, uri string) string {
	if !IsULID(id) {
		return ""
	}
	return uri
}

// structural source problems: more than MaxSources on an element, a
// source field over its limit or holding a hidden rune (model.invalid).
func (b *blocker) sources(p *Project) {
	for _, h := range SourceHolders(p) {
		srcs := *h.Sources
		if len(srcs) > MaxSources {
			b.add(CodeInvalid, h.Loc, "%s %s has %d sources; the limit is %d", h.Kind, Clip(h.Label), len(srcs), MaxSources)
			continue
		}
		for i, s := range srcs {
			if why := SourceFault(s); why != "" {
				b.add(CodeInvalid, h.Loc, "source %d of %s %s: %s", i+1, h.Kind, Clip(h.Label), why)
			}
		}
	}
}

// checkSources reports the semantic source problems of every element:
// source.empty, bad_path, bad_line, bad_url (errors), url_token and
// duplicate (warnings), each at its element with Problem.Field.
func (v *validator) checkSources() {
	for _, h := range SourceHolders(v.p) {
		srcs := *h.Sources
		if len(srcs) > MaxSources {
			continue
		}
		for i, s := range srcs {
			if SourceFault(s) != "" {
				continue
			}
			for _, is := range CheckSource(s) {
				sev := contract.SeverityError
				if is.Code == CodeSourceURLToken {
					sev = contract.SeverityWarning
				}
				field := "sources/" + strconv.Itoa(i)
				if is.Key != "" {
					field += "/" + is.Key
				}
				v.probs = append(v.probs, contract.Problem{Code: is.Code, Severity: sev, Location: h.Loc, Field: field,
					Message: fmt.Sprintf("source %d of %s %s: %s", i+1, h.Kind, h.Label, is.Message)})
			}
			for j := range i {
				if sameSource(srcs[j], s) {
					v.probs = append(v.probs, contract.Problem{Code: CodeSourceDuplicate, Severity: contract.SeverityWarning, Location: h.Loc,
						Field:   "sources/" + strconv.Itoa(i),
						Message: fmt.Sprintf("sources %d and %d of %s %s are the same; remove one", j+1, i+1, h.Kind, h.Label)})
					break
				}
			}
		}
	}
}

// decodeSources reads an element's sources: block or flow mappings with
// the keys of SourceKeys, a null value being the key left out.
func (d decoder) sources(n *yaml.Node) []Source {
	var out []Source
	for _, sn := range d.seq(n, "sources") {
		v := d.mapping(sn, "a source", SourceKeys()...)
		s := Source{
			Ref:    d.str(v["ref"], "ref"),
			Path:   d.str(v["path"], "path"),
			Line:   d.line(v["line"]),
			Symbol: d.str(v["symbol"], "symbol"),
			URL:    d.str(v["url"], "url"),
			Note:   d.str(v["note"], "note"),
		}
		out = append(out, s)
	}
	return out
}

// line reads a source's line: any integer (validate says which are line
// numbers), so a bad one is kept and reported rather than dropped.
func (d decoder) line(n *yaml.Node) *int {
	n = deref(n)
	if n == nil || isNull(n) {
		return nil
	}
	var v int64
	if n.Kind != yaml.ScalarNode || n.Tag != "!!int" || n.Decode(&v) != nil || v < -(1<<40) || v > 1<<40 {
		d.fail(n, "line must be a whole number")
		return nil
	}
	i := int(v)
	return &i
}

// sourcesNode renders a list of sources as block mappings.
func sourcesNode(srcs []Source) *yaml.Node {
	seq := seqNode(false)
	for _, s := range srcs {
		m := mapNode()
		putStr(m, "ref", s.Ref)
		putStr(m, "path", s.Path)
		if s.Line != nil {
			put(m, "line", &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: strconv.Itoa(*s.Line)})
		}
		putStr(m, "symbol", s.Symbol)
		putStr(m, "url", s.URL)
		putStr(m, "note", s.Note)
		if len(m.Content) == 0 {
			m.Style = yaml.FlowStyle
		}
		seq.Content = append(seq.Content, m)
	}
	return seq
}

// putSources writes an element's sources; an empty list is left out.
func putSources(m *yaml.Node, srcs []Source) {
	if len(srcs) > 0 {
		put(m, "sources", sourcesNode(srcs))
	}
}

// putDocSources writes a document element's sources when present (an
// empty list too: it clears).
func putDocSources(m *yaml.Node, srcs []Source) {
	if srcs == nil {
		return
	}
	if len(srcs) == 0 {
		n := seqNode(true)
		put(m, "sources", n)
		return
	}
	put(m, "sources", sourcesNode(srcs))
}

// optSources is a document's sources: nil (absent) when the element has
// none.
func optSources(s []Source) []Source {
	if len(s) == 0 {
		return nil
	}
	return cloneSources(s)
}

// docSources reads a document's sources: nil when absent or null, an empty
// non-nil list for [].
func (d decoder) docSources(n *yaml.Node) []Source {
	n = deref(n)
	if n == nil || isNull(n) {
		return nil
	}
	out := d.sources(n)
	if out == nil {
		out = []Source{}
	}
	return out
}

// MaxSourceText caps the text of one source given on the command line.
const MaxSourceText = MaxPayloadBytes

// ParseSource reads one source given as JSON or YAML (a --source flag),
// as strictly as a file: a mapping of SourceKeys. The problems are parse
// errors (model.parse_error) located at "source".
func ParseSource(text string) (Source, []contract.Problem) {
	var probs []contract.Problem
	d := decoder{file: "source", probs: &probs}
	root := d.parse([]byte(text))
	if len(probs) > 0 {
		return Source{}, probs
	}
	if root == nil || deref(root).Kind != yaml.MappingNode {
		return Source{}, []contract.Problem{{Code: CodeParseError, Severity: contract.SeverityError, Location: "source",
			Message: "a source is a mapping: {ref: …, url: …, path: …, line: …, symbol: …, note: …}"}}
	}
	got := d.sources(&yaml.Node{Kind: yaml.SequenceNode, Content: []*yaml.Node{root}})
	if len(probs) > 0 {
		return Source{}, probs
	}
	return got[0], nil
}
