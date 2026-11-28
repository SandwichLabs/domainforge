// Package model is the DomainForge project model: plain Go types for a
// project's contexts, objects, glossary and requirements, the YAML project
// directory they are read from and written to (docs/project-format.md), the
// meta: URIs that carry identity, and validation.
//
// The package is plain Go and builds for GOOS=js. It reads through fs.FS and
// writes through FS, the same shape as core.Files, so it never touches the
// operating system directly. It does not import core; core imports it.
package model

import (
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/SandwichLabs/domainforge/internal/contract"
)

// Object kinds.
const (
	KindAggregate   = "aggregate"
	KindEntity      = "entity"
	KindValueObject = "value_object"
	KindEvent       = "event"
	KindService     = "service"
)

// Kinds lists the object kinds in the order the spec gives them.
func Kinds() []string {
	return []string{KindAggregate, KindEntity, KindValueObject, KindEvent, KindService}
}

// RelationKinds lists the context relationship kinds.
func RelationKinds() []string {
	return []string{
		"customer_supplier", "conformist", "anticorruption_layer", "shared_kernel",
		"open_host", "published_language", "partnership", "separate_ways",
	}
}

// RelationRoles lists the sides a context can take in a relationship. A role
// is optional: symmetric kinds (shared_kernel, partnership, separate_ways)
// have none.
func RelationRoles() []string { return []string{"upstream", "downstream"} }

// Requirement statuses.
func RequirementStatuses() []string { return []string{"draft", "accepted", "done", "dropped"} }

// Reserved context names. They are path segments of glossary and requirement
// URIs (df://<ns>/glossary/…), so no context may take them, in any case.
const (
	ReservedGlossary     = "glossary"
	ReservedRequirements = "requirements"
)

// Project is a whole DomainForge project.
type Project struct {
	ID               string         `json:"id,omitempty"` // ULID; the project's meta.uri fragment
	URI              string         `json:"uri,omitempty"`
	Name             string         `json:"name"`
	Namespace        string         `json:"namespace"`
	SchemaorgVersion string         `json:"schemaorg_version,omitempty"`
	Contexts         []*Context     `json:"contexts"`
	Glossary         []*Term        `json:"glossary"`
	Requirements     []*Requirement `json:"requirements"`
	// Gen is domainforge.yaml's gen: section, the generators' settings,
	// sorted by target name. DomainForge reads it and never rewrites it
	// (the file is edited in place, project: and meta: only); it is not
	// part of the export document.
	Gen []*GenTarget `json:"-"`
	// Layout is domainforge.yaml's layout: section (file or dir for the
	// glossary and the requirements), and SourceBase its sources.base:
	// both model data, read strictly, never written.
	Layout     Layout `json:"-"`
	SourceBase string `json:"-"`
	// Imports is domainforge.yaml's imports: (Federation), with each
	// import's model once loaded (core loads them; model never opens
	// another directory).
	Imports []*Import `json:"-"`
	// Shards lists each dir-layout kind's shards as loaded (empty ones
	// too), so a save keeps a shard that is left with no elements.
	GlossaryShards     []string `json:"-"`
	RequirementsShards []string `json:"-"`
	Pos                Pos      `json:"-"`

	// loaded maps each file Load read to the SHA-256 of its bytes: the
	// baseline Plan checks so it never removes a file it did not load or
	// overwrites one changed since. It is empty for a project built in
	// memory.
	loaded map[string]string
	// notes are findings from Load that are not errors (ignored files);
	// Validate reports them.
	notes []contract.Problem
	// seed is domainforge.yaml as Plan renders it when there is none on
	// disk (SeedProjectFile).
	seed []byte
}

// GenTarget is one target's entry in domainforge.yaml's gen: section. The
// model reads its shape strictly; internal/gen checks the name, the output
// path and the settings.
type GenTarget struct {
	Name     string            // openapi, jsonschema, tla
	Enabled  *bool             // nil: enabled
	Output   string            // a path relative to the project root; empty: the target's default
	Settings map[string]string // the target's settings, as written
	// BoolKeys are the settings that are yes/no: written as YAML booleans
	// when set to true or false (any other setting is written as a
	// string). Not read from the file; gen set fills it in.
	BoolKeys []string
	// PruneEnabled says Enabled was cleared because it equalled the
	// target's default and nothing else was left (gen enable|disable|set|
	// unset): the file's enabled: goes, and the entry with it. Not read
	// from the file.
	PruneEnabled bool
	Pos          Pos
}

// Context is a bounded context.
type Context struct {
	ID          string      `json:"id,omitempty"`
	URI         string      `json:"uri,omitempty"` // meta.uri as last written
	Name        string      `json:"name"`
	Description string      `json:"description,omitempty"`
	Sources     []Source    `json:"sources,omitempty"`
	Relations   []*Relation `json:"relations,omitempty"`
	Objects     []*Object   `json:"objects"`
	// Flows are the context's use cases, one file each under flows/.
	Flows []*Flow `json:"flows,omitempty"`
	// Refs is meta.refs: each name the file refers to, as written, mapped to
	// the URI it resolved to when the file was last written.
	Refs map[string]string `json:"refs,omitempty"`
	Pos  Pos               `json:"-"`
}

// Relation is one side of a relationship between two contexts.
type Relation struct {
	To   string `json:"to"`
	Kind string `json:"kind"`
	Role string `json:"role,omitempty"`
	Note string `json:"note,omitempty"`
	Pos  Pos    `json:"-"`
}

// Object is an aggregate, entity, value object, event or service.
type Object struct {
	ID           string   `json:"id,omitempty"`
	URI          string   `json:"uri,omitempty"`
	Name         string   `json:"name"`
	Kind         string   `json:"kind"`
	Aggregate    string   `json:"aggregate,omitempty"` // entities: the aggregate they belong to
	Description  string   `json:"description,omitempty"`
	Schema       string   `json:"schema,omitempty"`
	Requirements []string `json:"requirements,omitempty"`
	Sources      []Source `json:"sources,omitempty"`
	Fields       []*Field `json:"fields,omitempty"`
	// Machines are the object's state machines (its lifecycle), and Rules
	// its business rules; both are written in the object's file.
	Machines []*Machine `json:"machines,omitempty"`
	Rules    []*Rule    `json:"rules,omitempty"`
	// Refs is meta.refs; see Context.Refs.
	Refs map[string]string `json:"refs,omitempty"`
	Pos  Pos               `json:"-"`
}

// Field is one field of an object.
type Field struct {
	ID          string   `json:"id,omitempty"`
	URI         string   `json:"uri,omitempty"`
	Name        string   `json:"name"`
	Type        string   `json:"type"`
	Required    bool     `json:"required,omitempty"`
	Identity    bool     `json:"identity,omitempty"`
	Description string   `json:"description,omitempty"`
	Schema      string   `json:"schema,omitempty"`
	Custom      bool     `json:"custom,omitempty"`
	Enum        []string `json:"enum,omitempty"`
	// Field constraints (docs/project-behaviour.md, Rules): bounds for numbers,
	// lengths for strings and lists, a pattern and a format for strings.
	// Nil means unset; zero is a bound.
	Min *float64 `json:"min,omitempty"`
	Max *float64 `json:"max,omitempty"`
	// Scale is a decimal field's places (0 to 18): a value with more is
	// refused, never rounded (project-behaviour.md, Exact decimals).
	Scale     *int     `json:"scale,omitempty"`
	MinLength *int     `json:"min_length,omitempty"`
	MaxLength *int     `json:"max_length,omitempty"`
	Pattern   string   `json:"pattern,omitempty"`
	Format    string   `json:"format,omitempty"`
	Sources   []Source `json:"sources,omitempty"`
	Pos       Pos      `json:"-"`
}

// HasConstraints reports whether any field constraint is set.
func (f *Field) HasConstraints() bool {
	return f.Min != nil || f.Max != nil || f.MinLength != nil || f.MaxLength != nil || f.Pattern != "" || f.Format != ""
}

// Term is a glossary entry.
type Term struct {
	ID         string   `json:"id,omitempty"`
	URI        string   `json:"uri,omitempty"`
	Name       string   `json:"name"`
	Definition string   `json:"definition,omitempty"`
	Synonyms   []string `json:"synonyms,omitempty"`
	Forbidden  []string `json:"forbidden,omitempty"`
	Sources    []Source `json:"sources,omitempty"`
	// Shard is the shard of glossary/ the term is written to (the dir
	// layout); empty in the file layout.
	Shard string `json:"shard,omitempty"`
	Pos   Pos    `json:"-"`
}

// Requirement is a numbered requirement. Its ID (REQ-001) is its identity.
type Requirement struct {
	ID         string   `json:"id"`
	ExternalID string   `json:"external_id,omitempty"`
	Title      string   `json:"title"`
	Status     string   `json:"status"`
	Body       string   `json:"body,omitempty"`
	Acceptance []string `json:"acceptance,omitempty"`
	Sources    []Source `json:"sources,omitempty"`
	// Shard is the shard of requirements/ the requirement is written to
	// (the dir layout); empty in the file layout.
	Shard string `json:"shard,omitempty"`
	Pos   Pos    `json:"-"`
}

// Detach forgets the files p was loaded from, as if it had been built in
// memory: the next write may create files but conflicts rather than
// overwrite or remove any. Use it to write a loaded project to another
// directory.
func (p *Project) Detach() { p.loaded = nil }

// Pos is where an element was read from. Elements built in memory have a
// zero Pos; their location is the file they will be written to.
type Pos struct {
	File string
	Line int
}

// Kebab turns a name into the kebab-case used for directory and file names:
// OrderLine is order-line, HTTPServer is http-server, Order_Line is
// order-line. Only ASCII letters and digits are kept; anything else
// separates words, so a name with no ASCII letters or digits has no kebab
// form (and cannot be saved; see IsIdentifier).
func Kebab(name string) string {
	var b strings.Builder
	dash := func() {
		if b.Len() > 0 && !strings.HasSuffix(b.String(), "-") {
			b.WriteByte('-')
		}
	}
	for i := range len(name) {
		r := name[i]
		lower, upper, digit := r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9'
		if !lower && !upper && !digit {
			dash()
			continue
		}
		if upper && i > 0 {
			prev := name[i-1]
			prevLowerOrDigit := (prev >= 'a' && prev <= 'z') || (prev >= '0' && prev <= '9')
			prevUpper := prev >= 'A' && prev <= 'Z'
			nextLower := i+1 < len(name) && name[i+1] >= 'a' && name[i+1] <= 'z'
			if prevLowerOrDigit || (prevUpper && nextLower) {
				dash()
			}
		}
		if upper {
			r += 'a' - 'A'
		}
		b.WriteByte(r)
	}
	return strings.TrimSuffix(b.String(), "-")
}

// Limits on names (docs/project-format.md, Layout). A name becomes a file
// name (Kebab: at most 5/3 as long, ABcABc… giving a-bc-a-bc-…, plus .yaml
// and a temporary write's .name.<16 hex>.tmp), and file systems cap those
// at 255 bytes.
const (
	MaxNameLen    = 128     // bytes in a name, ID or glossary term
	MaxPatternLen = 4 << 10 // bytes in a field's pattern
)

// RefTooLong reports whether a reference (Name, Context.Name, a state)
// has a part between dots longer than MaxNameLen.
func RefTooLong(ref string) bool {
	for len(ref) > MaxNameLen {
		i := strings.IndexByte(ref, '.')
		if i < 0 || i > MaxNameLen {
			return true
		}
		ref = ref[i+1:]
	}
	return false
}

// Clip shortens a name for a message: an overlong one is cut to its first
// 32 bytes (at a rune boundary) and an ellipsis.
func Clip(s string) string {
	if len(s) <= MaxNameLen {
		return s
	}
	return ClipAt(s, 32)
}

// maxLocPart bounds each part of a problem's location (its file and its
// element); a valid model's never comes near.
const maxLocPart = 1024

// ClipAt cuts s to at most n bytes, at a rune boundary, with an ellipsis.
func ClipAt(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}

// IsIdentifier reports whether s can name a context, object or field: an
// ASCII letter followed by ASCII letters, digits or underscores. Such names
// can be written in a field type, become JSON property names unchanged, and
// give a file name.
func IsIdentifier(s string) bool {
	for i := range len(s) {
		c := s[i]
		switch {
		case (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z'):
		case i > 0 && (c == '_' || (c >= '0' && c <= '9')):
		default:
			return false
		}
	}
	return s != ""
}

// IsReservedObjectName reports whether an object name would be read as part
// of a field type: a primitive, ref or list.
func IsReservedObjectName(name string) bool {
	return name == "ref" || name == "list" || IsPrimitive(name)
}

// IsReservedContextName reports whether a context name would collide with
// the glossary or requirements URI segment.
func IsReservedContextName(name string) bool {
	k := Kebab(name)
	return k == ReservedGlossary || k == ReservedRequirements
}

// ContextDir is the directory a context is written to.
func ContextDir(c *Context) string { return "contexts/" + Kebab(c.Name) }

// ContextFile is the context.yaml path of a context.
func ContextFile(c *Context) string { return ContextDir(c) + "/context.yaml" }

// ObjectFile is the file an object of context c is written to.
func ObjectFile(c *Context, o *Object) string {
	return ContextDir(c) + "/objects/" + Kebab(o.Name) + ".yaml"
}

// Well-known project files.
const (
	ProjectFile      = "domainforge.yaml"
	GlossaryFile     = "glossary.yaml"
	RequirementsFile = "requirements.yaml"
	ContextsDir      = "contexts"
)

// IsRequirementID reports whether s has the REQ-nnn form (three or more
// digits).
func IsRequirementID(s string) bool {
	digits, ok := strings.CutPrefix(s, "REQ-")
	if !ok || len(digits) < 3 {
		return false
	}
	for _, r := range digits {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// Files lists the files the project was loaded from (or last written), in
// path order. It is empty for a project built in memory.
func (p *Project) Files() []string {
	out := make([]string, 0, len(p.loaded))
	for name := range p.loaded {
		out = append(out, name)
	}
	slices.Sort(out)
	return out
}
