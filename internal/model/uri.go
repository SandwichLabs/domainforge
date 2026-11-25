package model

import (
	"net/url"
	"strings"
)

// URIScheme prefixes every meta URI.
const URIScheme = "df://"

// URIs (docs/project-format.md, System metadata):
//
//	df://<namespace>#<ULID>                              the project
//	df://<namespace>/<context-dir>#<ULID>                a context
//	df://<namespace>/<context-dir>/<Object>#<ULID>       an object
//	df://<namespace>/<context-dir>/<Object>/<field>#<ULID>
//	df://<namespace>/glossary/<Term>#<ULID>
//	df://<namespace>/requirements/REQ-001
//
// The context segment is the kebab-case directory name (ordering for
// Ordering); object, field and term segments are names as written, path
// escaped. Only the fragment is identity; the rest is a readable label.

// buildURI joins a namespace, path segments and a fragment.
func buildURI(ns string, segments []string, fragment string) string {
	var b strings.Builder
	b.WriteString(URIScheme)
	b.WriteString(ns)
	for _, s := range segments {
		b.WriteByte('/')
		b.WriteString(url.PathEscape(s))
	}
	if fragment != "" {
		b.WriteByte('#')
		b.WriteString(fragment)
	}
	return b.String()
}

// ProjectURI is the project's meta URI.
func ProjectURI(p *Project) string { return buildURI(p.Namespace, nil, p.ID) }

// ContextURI is a context's meta URI.
func ContextURI(p *Project, c *Context) string {
	return buildURI(p.Namespace, []string{Kebab(c.Name)}, c.ID)
}

// ObjectURI is an object's meta URI.
func ObjectURI(p *Project, c *Context, o *Object) string {
	return buildURI(p.Namespace, []string{Kebab(c.Name), o.Name}, o.ID)
}

// FieldURI is a field's meta URI.
func FieldURI(p *Project, c *Context, o *Object, f *Field) string {
	return buildURI(p.Namespace, []string{Kebab(c.Name), o.Name, f.Name}, f.ID)
}

// TermURI is a glossary term's meta URI.
func TermURI(p *Project, t *Term) string {
	return buildURI(p.Namespace, []string{ReservedGlossary, t.Name}, t.ID)
}

// RequirementURI is a requirement's meta URI. It has no fragment: the
// REQ-nnn ID is the identity.
func RequirementURI(p *Project, r *Requirement) string {
	return buildURI(p.Namespace, []string{ReservedRequirements, r.ID}, "")
}

// Fragment returns the identity part of a meta URI: the text after the last
// '#', or "" when there is none.
func Fragment(uri string) string {
	if i := strings.LastIndexByte(uri, '#'); i >= 0 {
		return uri[i+1:]
	}
	return ""
}

// uriPath returns the label part of a meta URI: the unescaped path after the
// authority, without the fragment.
func uriPath(uri string) string {
	s := strings.TrimPrefix(uri, URIScheme)
	if i := strings.LastIndexByte(s, '#'); i >= 0 {
		s = s[:i]
	}
	_, path, _ := strings.Cut(s, "/")
	if p, err := url.PathUnescape(path); err == nil {
		return p
	}
	return path
}

// uriAuthority is a meta URI's namespace.
func uriAuthority(uri string) string {
	s := strings.TrimPrefix(uri, URIScheme)
	if i := strings.IndexAny(s, "/#"); i >= 0 {
		s = s[:i]
	}
	return s
}
