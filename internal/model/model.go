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
	"strings"
	"unicode"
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
	Pos              Pos            `json:"-"`
}

// Context is a bounded context.
type Context struct {
	ID          string      `json:"id,omitempty"`
	URI         string      `json:"uri,omitempty"` // meta.uri as last written
	Name        string      `json:"name"`
	Description string      `json:"description,omitempty"`
	Relations   []*Relation `json:"relations,omitempty"`
	Objects     []*Object   `json:"objects"`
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
	Fields       []*Field `json:"fields,omitempty"`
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
	Pos         Pos      `json:"-"`
}

// Term is a glossary entry.
type Term struct {
	ID         string   `json:"id,omitempty"`
	URI        string   `json:"uri,omitempty"`
	Name       string   `json:"name"`
	Definition string   `json:"definition,omitempty"`
	Synonyms   []string `json:"synonyms,omitempty"`
	Forbidden  []string `json:"forbidden,omitempty"`
	Pos        Pos      `json:"-"`
}

// Requirement is a numbered requirement. Its ID (REQ-001) is its identity.
type Requirement struct {
	ID         string   `json:"id"`
	Title      string   `json:"title"`
	Status     string   `json:"status"`
	Body       string   `json:"body,omitempty"`
	Acceptance []string `json:"acceptance,omitempty"`
	Pos        Pos      `json:"-"`
}

// Pos is where an element was read from. Elements built in memory have a
// zero Pos; their location is the file they will be written to.
type Pos struct {
	File string
	Line int
}

// Kebab turns a name into the kebab-case used for directory and file names:
// OrderLine is order-line, HTTPServer is http-server, Order_Line is
// order-line.
func Kebab(name string) string {
	rs := []rune(name)
	var b strings.Builder
	dash := func() {
		if s := b.String(); s != "" && !strings.HasSuffix(s, "-") {
			b.WriteByte('-')
		}
	}
	for i, r := range rs {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			dash()
			continue
		}
		if unicode.IsUpper(r) && i > 0 {
			prev := rs[i-1]
			nextLower := i+1 < len(rs) && unicode.IsLower(rs[i+1])
			if unicode.IsLower(prev) || unicode.IsDigit(prev) || (unicode.IsUpper(prev) && nextLower) {
				dash()
			}
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return strings.TrimSuffix(b.String(), "-")
}

// IsIdentifier reports whether s can name a context, object or field: a
// letter followed by letters, digits or underscores. Such names can be
// written in a field type and become JSON property names unchanged.
func IsIdentifier(s string) bool {
	for i, r := range s {
		switch {
		case r < unicode.MaxASCII && unicode.IsLetter(r):
		case i > 0 && (r == '_' || (r < unicode.MaxASCII && unicode.IsDigit(r))):
		default:
			return false
		}
	}
	return s != ""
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
