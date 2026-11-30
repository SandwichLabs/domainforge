package model

// The formats DomainForge checks at run time (docs/project-behaviour.md,
// Formats): ten of them, each one RE2 expression over the whole
// value and a length cap, in one table that both evaluators' bundles are
// written from. The expressions use explicit ASCII classes, no (?i), \d,
// \w or \p, and anchors without the m flag, so Go's regexp, the evaluators'
// Pike VM and a JavaScript RegExp agree.

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// FormatDef is one checked format.
type FormatDef struct {
	Name string
	// Expr is the RE2 expression, anchored at both ends.
	Expr string
	// Max is the most characters (code points) a valid value has: checked
	// before Expr runs, which bounds the work.
	Max int
	// Hint says what a valid value is, for a message.
	Hint string
}

const (
	formatUUIDExpr         = `^[0-9A-Fa-f]{8}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{12}$`
	formatEmailExpr        = "^[A-Za-z0-9.!#$%&'*+/=?^_`{|}~\\-]+@[A-Za-z0-9](?:[A-Za-z0-9\\-]{0,61}[A-Za-z0-9])?(?:\\.[A-Za-z0-9](?:[A-Za-z0-9\\-]{0,61}[A-Za-z0-9])?)*$"
	formatURIExpr          = `^[A-Za-z][A-Za-z0-9+.\-]*:(?://(?:(?:[A-Za-z0-9\-._~!$&'()*+,;=:]|%[0-9A-Fa-f]{2})*@)?(?:\[(?:(?:(?:[0-9A-Fa-f]{1,4}:){6}(?:[0-9A-Fa-f]{1,4}:[0-9A-Fa-f]{1,4}|(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])(?:\.(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])){3})|::(?:[0-9A-Fa-f]{1,4}:){5}(?:[0-9A-Fa-f]{1,4}:[0-9A-Fa-f]{1,4}|(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])(?:\.(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])){3})|(?:[0-9A-Fa-f]{1,4})?::(?:[0-9A-Fa-f]{1,4}:){4}(?:[0-9A-Fa-f]{1,4}:[0-9A-Fa-f]{1,4}|(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])(?:\.(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])){3})|(?:(?:[0-9A-Fa-f]{1,4}:){0,1}[0-9A-Fa-f]{1,4})?::(?:[0-9A-Fa-f]{1,4}:){3}(?:[0-9A-Fa-f]{1,4}:[0-9A-Fa-f]{1,4}|(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])(?:\.(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])){3})|(?:(?:[0-9A-Fa-f]{1,4}:){0,2}[0-9A-Fa-f]{1,4})?::(?:[0-9A-Fa-f]{1,4}:){2}(?:[0-9A-Fa-f]{1,4}:[0-9A-Fa-f]{1,4}|(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])(?:\.(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])){3})|(?:(?:[0-9A-Fa-f]{1,4}:){0,3}[0-9A-Fa-f]{1,4})?::[0-9A-Fa-f]{1,4}:(?:[0-9A-Fa-f]{1,4}:[0-9A-Fa-f]{1,4}|(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])(?:\.(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])){3})|(?:(?:[0-9A-Fa-f]{1,4}:){0,4}[0-9A-Fa-f]{1,4})?::(?:[0-9A-Fa-f]{1,4}:[0-9A-Fa-f]{1,4}|(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])(?:\.(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])){3})|(?:(?:[0-9A-Fa-f]{1,4}:){0,5}[0-9A-Fa-f]{1,4})?::[0-9A-Fa-f]{1,4}|(?:(?:[0-9A-Fa-f]{1,4}:){0,6}[0-9A-Fa-f]{1,4})?::)|[vV][0-9A-Fa-f]+\.[A-Za-z0-9\-._~!$&'()*+,;=:]+)\]|(?:[A-Za-z0-9\-._~!$&'()*+,;=]|%[0-9A-Fa-f]{2})*)(?::[0-9]*)?(?:/(?:[A-Za-z0-9\-._~!$&'()*+,;=:@]|%[0-9A-Fa-f]{2})*)*|(?:/(?:(?:[A-Za-z0-9\-._~!$&'()*+,;=:@]|%[0-9A-Fa-f]{2})+(?:/(?:[A-Za-z0-9\-._~!$&'()*+,;=:@]|%[0-9A-Fa-f]{2})*)*)?|(?:[A-Za-z0-9\-._~!$&'()*+,;=:@]|%[0-9A-Fa-f]{2})+(?:/(?:[A-Za-z0-9\-._~!$&'()*+,;=:@]|%[0-9A-Fa-f]{2})*)*)?)(?:\?(?:[A-Za-z0-9\-._~!$&'()*+,;=:@/?]|%[0-9A-Fa-f]{2})*)?(?:#(?:[A-Za-z0-9\-._~!$&'()*+,;=:@/?]|%[0-9A-Fa-f]{2})*)?$`
	formatDateExpr         = `^(?:(?:000[1-9]|00[1-9][0-9]|0[1-9][0-9]{2}|[1-9][0-9]{3})-(?:(?:0[13578]|1[02])-(?:0[1-9]|[12][0-9]|3[01])|(?:0[469]|11)-(?:0[1-9]|[12][0-9]|30)|02-(?:0[1-9]|1[0-9]|2[0-8]))|(?:[0-9]{2}(?:0[48]|[2468][048]|[13579][26])|(?:0[48]|[2468][048]|[13579][26])00)-02-29)$`
	formatDateTimeExpr     = `^(?:(?:000[1-9]|00[1-9][0-9]|0[1-9][0-9]{2}|[1-9][0-9]{3})-(?:(?:0[13578]|1[02])-(?:0[1-9]|[12][0-9]|3[01])|(?:0[469]|11)-(?:0[1-9]|[12][0-9]|30)|02-(?:0[1-9]|1[0-9]|2[0-8]))|(?:[0-9]{2}(?:0[48]|[2468][048]|[13579][26])|(?:0[48]|[2468][048]|[13579][26])00)-02-29)T(?:[01][0-9]|2[0-3]):[0-5][0-9]:[0-5][0-9](?:\.[0-9]+)?(?:Z|[+\-](?:[01][0-9]|2[0-3]):[0-5][0-9])$`
	formatTimeExpr         = `^(?:[01][0-9]|2[0-3]):[0-5][0-9]:[0-5][0-9](?:\.[0-9]+)?(?:Z|[+\-](?:[01][0-9]|2[0-3]):[0-5][0-9])$`
	formatIPv4Expr         = `^(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])(?:\.(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])){3}$`
	formatIPv6Expr         = `^(?:(?:[0-9A-Fa-f]{1,4}:){6}(?:[0-9A-Fa-f]{1,4}:[0-9A-Fa-f]{1,4}|(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])(?:\.(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])){3})|::(?:[0-9A-Fa-f]{1,4}:){5}(?:[0-9A-Fa-f]{1,4}:[0-9A-Fa-f]{1,4}|(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])(?:\.(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])){3})|(?:[0-9A-Fa-f]{1,4})?::(?:[0-9A-Fa-f]{1,4}:){4}(?:[0-9A-Fa-f]{1,4}:[0-9A-Fa-f]{1,4}|(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])(?:\.(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])){3})|(?:(?:[0-9A-Fa-f]{1,4}:){0,1}[0-9A-Fa-f]{1,4})?::(?:[0-9A-Fa-f]{1,4}:){3}(?:[0-9A-Fa-f]{1,4}:[0-9A-Fa-f]{1,4}|(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])(?:\.(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])){3})|(?:(?:[0-9A-Fa-f]{1,4}:){0,2}[0-9A-Fa-f]{1,4})?::(?:[0-9A-Fa-f]{1,4}:){2}(?:[0-9A-Fa-f]{1,4}:[0-9A-Fa-f]{1,4}|(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])(?:\.(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])){3})|(?:(?:[0-9A-Fa-f]{1,4}:){0,3}[0-9A-Fa-f]{1,4})?::[0-9A-Fa-f]{1,4}:(?:[0-9A-Fa-f]{1,4}:[0-9A-Fa-f]{1,4}|(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])(?:\.(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])){3})|(?:(?:[0-9A-Fa-f]{1,4}:){0,4}[0-9A-Fa-f]{1,4})?::(?:[0-9A-Fa-f]{1,4}:[0-9A-Fa-f]{1,4}|(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])(?:\.(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])){3})|(?:(?:[0-9A-Fa-f]{1,4}:){0,5}[0-9A-Fa-f]{1,4})?::[0-9A-Fa-f]{1,4}|(?:(?:[0-9A-Fa-f]{1,4}:){0,6}[0-9A-Fa-f]{1,4})?::)$`
	formatHostnameExpr     = `^[A-Za-z0-9](?:[A-Za-z0-9\-]{0,61}[A-Za-z0-9])?(?:\.[A-Za-z0-9](?:[A-Za-z0-9\-]{0,61}[A-Za-z0-9])?)*$`
	formatURIReferenceExpr = `^(?:(?:[A-Za-z][A-Za-z0-9+.\-]*:)?(?://(?:(?:[A-Za-z0-9\-._~!$&'()*+,;=:]|%[0-9A-Fa-f]{2})*@)?(?:\[(?:(?:(?:[0-9A-Fa-f]{1,4}:){6}(?:[0-9A-Fa-f]{1,4}:[0-9A-Fa-f]{1,4}|(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])(?:\.(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])){3})|::(?:[0-9A-Fa-f]{1,4}:){5}(?:[0-9A-Fa-f]{1,4}:[0-9A-Fa-f]{1,4}|(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])(?:\.(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])){3})|(?:[0-9A-Fa-f]{1,4})?::(?:[0-9A-Fa-f]{1,4}:){4}(?:[0-9A-Fa-f]{1,4}:[0-9A-Fa-f]{1,4}|(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])(?:\.(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])){3})|(?:(?:[0-9A-Fa-f]{1,4}:){0,1}[0-9A-Fa-f]{1,4})?::(?:[0-9A-Fa-f]{1,4}:){3}(?:[0-9A-Fa-f]{1,4}:[0-9A-Fa-f]{1,4}|(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])(?:\.(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])){3})|(?:(?:[0-9A-Fa-f]{1,4}:){0,2}[0-9A-Fa-f]{1,4})?::(?:[0-9A-Fa-f]{1,4}:){2}(?:[0-9A-Fa-f]{1,4}:[0-9A-Fa-f]{1,4}|(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])(?:\.(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])){3})|(?:(?:[0-9A-Fa-f]{1,4}:){0,3}[0-9A-Fa-f]{1,4})?::[0-9A-Fa-f]{1,4}:(?:[0-9A-Fa-f]{1,4}:[0-9A-Fa-f]{1,4}|(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])(?:\.(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])){3})|(?:(?:[0-9A-Fa-f]{1,4}:){0,4}[0-9A-Fa-f]{1,4})?::(?:[0-9A-Fa-f]{1,4}:[0-9A-Fa-f]{1,4}|(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])(?:\.(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9][0-9]|[0-9])){3})|(?:(?:[0-9A-Fa-f]{1,4}:){0,5}[0-9A-Fa-f]{1,4})?::[0-9A-Fa-f]{1,4}|(?:(?:[0-9A-Fa-f]{1,4}:){0,6}[0-9A-Fa-f]{1,4})?::)|[vV][0-9A-Fa-f]+\.[A-Za-z0-9\-._~!$&'()*+,;=:]+)\]|(?:[A-Za-z0-9\-._~!$&'()*+,;=]|%[0-9A-Fa-f]{2})*)(?::[0-9]*)?(?:/(?:[A-Za-z0-9\-._~!$&'()*+,;=:@]|%[0-9A-Fa-f]{2})*)*|/(?:(?:[A-Za-z0-9\-._~!$&'()*+,;=:@]|%[0-9A-Fa-f]{2})+(?:/(?:[A-Za-z0-9\-._~!$&'()*+,;=:@]|%[0-9A-Fa-f]{2})*)*)?|(?:[A-Za-z0-9\-._~!$&'()*+,;=@]|%[0-9A-Fa-f]{2})+(?:/(?:[A-Za-z0-9\-._~!$&'()*+,;=:@]|%[0-9A-Fa-f]{2})*)*)?|[A-Za-z][A-Za-z0-9+.\-]*:(?:[A-Za-z0-9\-._~!$&'()*+,;=:@]|%[0-9A-Fa-f]{2})+(?:/(?:[A-Za-z0-9\-._~!$&'()*+,;=:@]|%[0-9A-Fa-f]{2})*)*)(?:\?(?:[A-Za-z0-9\-._~!$&'()*+,;=:@/?]|%[0-9A-Fa-f]{2})*)?(?:#(?:[A-Za-z0-9\-._~!$&'()*+,;=:@/?]|%[0-9A-Fa-f]{2})*)?$`
)

// FormatDefs lists the checked formats.
func FormatDefs() []FormatDef {
	return []FormatDef{
		{Name: "uuid", Expr: formatUUIDExpr, Max: 36, Hint: "8-4-4-4-12 hexadecimal digits, 36 characters"},
		{Name: "email", Expr: formatEmailExpr, Max: 254, Hint: "the HTML standard's grammar, at most 254 characters"},
		{Name: "uri", Expr: formatURIExpr, Max: 8192, Hint: "RFC 3986 with a scheme, at most 8192 characters"},
		{Name: "date", Expr: formatDateExpr, Max: 10, Hint: "YYYY-MM-DD, a real day of years 0001 to 9999"},
		{Name: "date-time", Expr: formatDateTimeExpr, Max: 64, Hint: "RFC 3339 with a T and an offset or Z, at most 64 characters"},
		{Name: "time", Expr: formatTimeExpr, Max: 53, Hint: "hh:mm:ss with an offset or Z, at most 53 characters"},
		{Name: "ipv4", Expr: formatIPv4Expr, Max: 15, Hint: "four numbers 0 to 255, no leading zeros, at most 15 characters"},
		{Name: "ipv6", Expr: formatIPv6Expr, Max: 45, Hint: "RFC 4291 text form, no zone, at most 45 characters"},
		{Name: "hostname", Expr: formatHostnameExpr, Max: 253, Hint: "RFC 1123 labels, at most 253 characters"},
		{Name: "uri-reference", Expr: formatURIReferenceExpr, Max: 8192, Hint: "RFC 3986 URI or relative reference, at most 8192 characters"},
	}
}

// FormatDefOf is the definition of the format named name, if it is checked.
func FormatDefOf(name string) (FormatDef, bool) {
	for _, d := range FormatDefs() {
		if d.Name == name {
			return d, true
		}
	}
	return FormatDef{}, false
}

var formatRegexps = map[string]*regexp.Regexp{
	"uuid":          regexp.MustCompile(formatUUIDExpr),
	"email":         regexp.MustCompile(formatEmailExpr),
	"uri":           regexp.MustCompile(formatURIExpr),
	"date":          regexp.MustCompile(formatDateExpr),
	"date-time":     regexp.MustCompile(formatDateTimeExpr),
	"time":          regexp.MustCompile(formatTimeExpr),
	"ipv4":          regexp.MustCompile(formatIPv4Expr),
	"ipv6":          regexp.MustCompile(formatIPv6Expr),
	"hostname":      regexp.MustCompile(formatHostnameExpr),
	"uri-reference": regexp.MustCompile(formatURIReferenceExpr),
}

// Valid reports whether s is a valid value of the format: within its cap,
// then matching its expression.
func (d FormatDef) Valid(s string) bool {
	if len(s) > 4*d.Max || utf8.RuneCountInString(s) > d.Max {
		return false
	}
	return formatRegexps[d.Name].MatchString(s)
}

// Message says why a value is not valid, without the path or the value
// (which may be long): of names the object whose identity's format a ref
// holds, or "".
func (d FormatDef) Message(of string) string {
	who := ""
	if of != "" {
		who = ", the format of " + of + "'s identity"
	}
	return "it is not a valid " + d.Name + who + " (" + d.Hint + ")"
}

// CEL writes the check as CEL over the variable v: the cap, then the match.
func (d FormatDef) CEL(v string) string {
	return "size(" + v + ") <= " + strconv.Itoa(d.Max) + " && " + v + ".matches(" + strconv.Quote(d.Expr) + ")"
}

// FieldFormat is a format a field's values must be valid in.
type FieldFormat struct {
	FormatDef
	// Of is the object whose identity gives the format, for a ref.
	Of string
}

// formatWider lists, per type whose own format is checked (uuid, uri; an
// email is in no wider format), the checked formats that contain every
// value of it (docs/project-behaviour.md, Which fields): a type's own check
// implies a wider format named beside it, so only the type's runs, validate
// does not warn and the JSON Schema target keeps the type's format. Other
// narrower formats (date, ipv4, hostname) have no row: no type has them.
// TestFormats_WiderHoldsEveryNarrowerValue holds it.
var formatWider = map[string][]string{
	"uri":  {"uri-reference"},
	"uuid": {"hostname", "uri-reference"},
}

// FormatImplies reports whether every valid value of the format narrow is
// valid in wide (they may be the same).
func FormatImplies(narrow, wide string) bool {
	return narrow == wide || slices.Contains(formatWider[narrow], wide)
}

// OwnFormats are the formats a field's own type and format name, the
// type's first, without a ref's: the types uuid, uri and email, and the
// format of a text field. A format that is not defined (iri) is not one,
// and one the type's own implies (uri-reference on a uri) is dropped. A
// list of uuid is a field of it (each element is checked).
func OwnFormats(f *Field) []FormatDef {
	t, err := ParseType(f.Type)
	if err != nil || t.Ref || !textPrimitive(t.Primitive) {
		return nil
	}
	var out []FormatDef
	if d, ok := FormatDefOf(t.Primitive); ok {
		out = append(out, d)
	}
	if d, ok := FormatDefOf(f.Format); ok && !t.List && !FormatImplies(t.Primitive, d.Name) {
		out = append(out, d)
	}
	return out
}

// FieldFormats are the formats the values of field f of o must be valid
// in: its own, or for a ref (a list of refs too) those of the first
// identity field of the object it names, as the JSON Schema target finds
// it. Nothing when the ref does not resolve, its object has no identity
// field, or its identity has no checked format.
func FieldFormats(r *Resolution, o *Object, f *Field) []FieldFormat {
	t, err := ParseType(f.Type)
	if err != nil {
		return nil
	}
	if !t.Ref {
		var out []FieldFormat
		for _, d := range OwnFormats(f) {
			out = append(out, FieldFormat{FormatDef: d})
		}
		return out
	}
	if r == nil {
		return nil
	}
	target := r.Object(o, t.Target())
	if target == nil {
		return nil
	}
	id := FirstIdentity(target)
	if id == nil {
		return nil
	}
	var out []FieldFormat
	for _, d := range OwnFormats(id) {
		out = append(out, FieldFormat{FormatDef: d, Of: target.Name})
	}
	return out
}

// FirstIdentity is o's first identity field, the one a ref holds, or nil.
func FirstIdentity(o *Object) *Field {
	for _, f := range o.Fields {
		if f.Identity {
			return f
		}
	}
	return nil
}

// FormatConstraintCEL writes the check of f's formats as CEL, joined with
// &&, over f's variable: on a list, each element must be valid.
func FormatConstraintCEL(r *Resolution, o *Object, f *Field) []string {
	t, _ := ParseType(f.Type)
	var out []string
	for _, ff := range FieldFormats(r, o, f) {
		if t.List {
			out = append(out, f.Name+".all(item, "+ff.CEL("item")+")")
		} else {
			out = append(out, ff.CEL(f.Name))
		}
	}
	return out
}

// formatNames lists the defined formats' names, for a message.
func formatNames() string {
	var n []string
	for _, d := range FormatDefs() {
		n = append(n, d.Name)
	}
	return strings.Join(n, ", ")
}
