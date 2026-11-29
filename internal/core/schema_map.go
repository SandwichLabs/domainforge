package core

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// mapping is a schema.org term checked for use as a mapping.
type mapping struct {
	id string
	// unchecked is set when there was no database to check it against;
	// hint is then the seam's fix (DBPullHint).
	unchecked bool
	hint      string
}

// checkMapping normalizes a schema.org term and checks it against the
// installed database through Lookup, which never downloads one. An object
// maps to a type (or enumeration or data type), a field to a property.
//   - Unknown to a database of the pinned release: schema.not_found (exit 3).
//   - Unknown to a database of another release: allowed; validation warns.
//   - No database: allowed, marked unchecked (model.schema_unchecked).
func checkMapping(ctx context.Context, d Deps, p *model.Project, term string, forField bool) (mapping, error) {
	ms, err := checkMappings(ctx, d, p, []string{term}, []bool{forField})
	if err != nil {
		return mapping{}, err
	}
	return ms[0], nil
}

// checkMappings checks several terms with one Lookup (schema map
// --field's pairs), in order; forField says which must be properties.
func checkMappings(ctx context.Context, d Deps, p *model.Project, terms []string, forField []bool) ([]mapping, error) {
	ids := make([]string, len(terms))
	for i, t := range terms {
		id, err := TermID(t)
		if err != nil {
			return nil, err
		}
		ids[i] = id
	}
	out := make([]mapping, len(ids))
	if d.Schema == nil {
		for i, id := range ids {
			out[i] = mapping{id: id, unchecked: true}
		}
		return out, nil
	}
	set, err := d.Schema.Lookup(ctx, ids)
	if err != nil {
		if contract.ExitCode(err) == contract.ExitUnavailable {
			for i, id := range ids {
				out[i] = mapping{id: id, unchecked: true, hint: seamHint(err)}
			}
			return out, nil
		}
		return nil, err
	}
	for i, id := range ids {
		if out[i], err = checkTerm(set, p, id, forField[i]); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// checkTerm checks one id against a Lookup's set.
func checkTerm(set TermSet, p *model.Project, id string, forField bool) (mapping, error) {
	if !set.Found[id] {
		if set.Version != "" && p.SchemaorgVersion != "" && set.Version != p.SchemaorgVersion {
			return mapping{id: id}, nil
		}
		return mapping{}, TermNotFound(id)
	}
	kind := set.Kinds[id]
	switch {
	case kind == "":
	case forField && kind != "property":
		return mapping{}, usage(CodeWrongKind,
			fmt.Sprintf("%s is a schema.org %s; a field maps to a property", id, kind),
			"domainforge schema show "+id)
	case !forField && (kind == "property" || kind == "member"):
		return mapping{}, usage(CodeWrongKind,
			fmt.Sprintf("%s is a schema.org %s; an object maps to a type", id, kind),
			"domainforge schema show "+id)
	}
	return mapping{id: id}, nil
}

// uncheckedWarning is the model.schema_unchecked warning a mapping made
// without a database carries, unless validation already reported one.
func uncheckedWarning(m mapping, probs []contract.Problem) []contract.Problem {
	return uncheckedWarnings([]mapping{m}, probs)
}

// uncheckedWarnings is one model.schema_unchecked warning naming every
// term of ms that was not checked (schema map --field: the object's and
// the fields'), unless validation already reported one.
func uncheckedWarnings(ms []mapping, probs []contract.Problem) []contract.Problem {
	var ids []string
	hint := DBPullHint("set")
	for _, m := range ms {
		if m.unchecked && !slices.Contains(ids, m.id) {
			ids = append(ids, m.id)
			if m.hint != "" {
				hint = m.hint
			}
		}
	}
	if len(ids) == 0 || slices.ContainsFunc(probs, func(p contract.Problem) bool { return p.Code == model.CodeSchemaUnchecked }) {
		return probs
	}
	verb := " was"
	if len(ids) > 1 {
		verb = " were"
	}
	return append(probs, contract.Problem{
		Code: model.CodeSchemaUnchecked, Severity: contract.SeverityWarning,
		Message: strings.Join(ids, ", ") + verb + " not checked: no schema.org database is installed",
		Hint:    hint,
	})
}

// DBPullHint is the fix for a missing schema database (docs/project-format.md,
// Hints): db pull when db.url is set, else setting it to the published
// source first. Only the seam knows db.url; core copies the hint from the
// seam's exit-4 error (seamHint).
func DBPullHint(dbURL string) string {
	if dbURL == "" {
		return "domainforge config set db.url " + PublishedDBSource + ", then domainforge db pull"
	}
	return "domainforge db pull"
}

// PublishedDBSource is where the schema database is published
// (docs/schema-db.md, From a GitHub release).
const PublishedDBSource = "github://SandwichLabs/domainforge"

// seamHint is the hint of the Schema seam's exit-4 error, else db pull's.
func seamHint(err error) string {
	if ps := contract.ProblemsOf(err); len(ps) > 0 && ps[0].Hint != "" {
		return ps[0].Hint
	}
	return DBPullHint("set")
}

// SchemaMapIn maps an object or field to schema.org.
type SchemaMapIn struct {
	Target string `json:"target" arg:"target" jsonschema:"the object (Context.Object) or field (Context.Object.field) to map"`
	Term   string `json:"term" arg:"term" jsonschema:"the schema.org term: a type for an object (schema:Order), a property for a field (schema:orderDate)"`
	// Field maps the object's fields too, in the same write: all or none
	// (the playground's Map N to Object is one write, one undo step).
	Field  []string `json:"field,omitempty" flag:"field" jsonschema:"also map fields of the object in the same write, one FIELD=PROPERTY each (lines=schema:orderedItem); only with an object target; all or none"`
	DryRun bool     `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing; without it the mapping is written"`
}

// MaxMapFields caps schema map's --field pairs (an object rarely has
// more fields; over is schema.map.too_large, exit 2).
const MaxMapFields = 256

// CodeMapTooLarge and CodeMapBadField are schema map --field's problems.
const (
	CodeMapTooLarge = "schema.map.too_large" // more than MaxMapFields --field pairs (exit 2)
	CodeMapBadField = "schema.map.bad_field" // a --field that is not FIELD=PROPERTY, names a field twice, or with a field target (exit 2)
)

// fieldPair is one --field FIELD=PROPERTY, split.
type fieldPair struct{ field, term string }

// fieldPairs splits and checks --field's pairs (before anything loads).
func fieldPairs(in []string) ([]fieldPair, error) {
	if len(in) > MaxMapFields {
		return nil, usage(CodeMapTooLarge, fmt.Sprintf("%d fields to map; at most %d in one schema map", len(in), MaxMapFields), "map the rest with another schema map")
	}
	out := make([]fieldPair, 0, len(in))
	seen := map[string]bool{}
	for _, v := range in {
		f, t, ok := strings.Cut(v, "=")
		f, t = strings.TrimSpace(f), strings.TrimSpace(t)
		if !ok || f == "" || t == "" {
			return nil, usage(CodeMapBadField, fmt.Sprintf("%q is not FIELD=PROPERTY", v), "domainforge schema map Ordering.Order schema:Order --field lines=schema:orderedItem")
		}
		if seen[f] {
			return nil, usage(CodeMapBadField, "the field "+f+" is named twice", "")
		}
		seen[f] = true
		out = append(out, fieldPair{f, t})
	}
	return out, nil
}

// objectField is the object's one field of that name (a hand-written
// copy makes it ambiguous, never a guess).
func objectField(el element, name string) (*model.Field, error) {
	var found *model.Field
	for _, f := range el.obj.Fields {
		if f.Name != name {
			continue
		}
		if found != nil {
			return nil, usage(CodeAmbiguous, "the field "+name+" of "+objRef(el.ctx, el.obj)+" is there twice", "rename one of them by hand")
		}
		found = f
	}
	if found == nil {
		return nil, notFound("field "+objRef(el.ctx, el.obj)+"."+name, "domainforge object show "+quote(objRef(el.ctx, el.obj)))
	}
	return found, nil
}

// SchemaMap maps an object to a schema.org type or a field to a property.
func SchemaMap() Op[SchemaMapIn, EditOut] {
	return Op[SchemaMapIn, EditOut]{
		Meta: Meta{Name: "schema.map", Examples: []Example{{Args: `schema map Ordering.Order schema:Order --field placedAt=schema:orderDate --dry-run`, Comment: "map an object and a field in one write"}}, Path: []string{"schema", "map"}, Tool: "schema_map",
			Summary: "Map an object to a schema.org type, or a field to a schema.org property"},
		Run: func(ctx context.Context, d Deps, in SchemaMapIn) (Result[EditOut], error) {
			pairs, err := fieldPairs(in.Field)
			if err != nil {
				return Result[EditOut]{}, err
			}
			var el element
			var ms []mapping
			e, err := edit(ctx, d, editOpts{dryRun: in.DryRun}, func(p *model.Project) error {
				var err error
				el, ms, err = applyMapping(ctx, d, p, in, pairs)
				return err
			})
			if err != nil {
				return Result[EditOut]{}, err
			}
			next := []string{"domainforge schema suggest " + quote(objRef(el.ctx, el.obj))}
			res := e.result(in.DryRun, ActionUpdated, el.ref(e.p), nil, next)
			res.Problems = uncheckedWarnings(ms, res.Problems)
			return res, nil
		},
	}
}

// applyMapping maps the target to its term and the object's named fields
// to theirs, every reference and term checked (one Lookup) before any
// change: all or none. The mappings come back target first.
func applyMapping(ctx context.Context, d Deps, p *model.Project, in SchemaMapIn, pairs []fieldPair) (element, []mapping, error) {
	el, err := resolveMappable(p, in.Target)
	if err != nil {
		return el, nil, err
	}
	if len(pairs) > 0 && el.kind != KindObject {
		return el, nil, usage(CodeMapBadField, "fields to map with it need an object; "+el.label()+" is not one", "")
	}
	terms := []string{in.Term}
	forField := []bool{el.kind == KindField}
	flds := make([]*model.Field, len(pairs))
	for i, fp := range pairs {
		if flds[i], err = objectField(el, fp.field); err != nil {
			return el, nil, err
		}
		terms = append(terms, fp.term)
		forField = append(forField, true)
	}
	ms, err := checkMappings(ctx, d, p, terms, forField)
	if err != nil {
		return el, nil, err
	}
	if el.kind == KindField {
		el.fld.Schema, el.fld.Custom = ms[0].id, false
	} else {
		el.obj.Schema = ms[0].id
	}
	for i, f := range flds {
		f.Schema, f.Custom = ms[i+1].id, false
	}
	return el, ms, nil
}

// resolveMappable resolves an object or field reference.
func resolveMappable(p *model.Project, ref string) (element, error) {
	el, err := resolve(p, ref, "")
	if err == nil && el.kind != KindObject && el.kind != KindField {
		return element{}, usage(CodeBadReference,
			fmt.Sprintf("%s cannot be mapped; give an object (Context.Object) or a field (Context.Object.field)", el.label()), "")
	}
	if err != nil && isProblem(err, CodeAmbiguous) {
		// A term or context of the same name is not a candidate.
		var cands []element
		for _, k := range []string{KindObject, KindField} {
			if e, kerr := resolve(p, ref, k); kerr == nil {
				cands = append(cands, e)
			} else if isProblem(kerr, CodeAmbiguous) {
				return element{}, kerr
			}
		}
		if len(cands) == 1 {
			return cands[0], nil
		}
	}
	return el, err
}

// SchemaUnmapIn removes a mapping.
type SchemaUnmapIn struct {
	Target string `json:"target" arg:"target" jsonschema:"the object (Context.Object) or field (Context.Object.field) to unmap"`
	Custom bool   `json:"custom,omitempty" flag:"custom" jsonschema:"fields: also mark the field custom, deliberately unmapped"`
	DryRun bool   `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing; without it the change is written"`
}

// SchemaUnmap removes an object's or field's schema.org mapping.
func SchemaUnmap() Op[SchemaUnmapIn, EditOut] {
	return Op[SchemaUnmapIn, EditOut]{
		Meta: Meta{Name: "schema.unmap", Path: []string{"schema", "unmap"}, Tool: "schema_unmap",
			Summary: "Remove an object's or field's schema.org mapping, optionally marking a field custom (deliberately unmapped)"},
		Run: func(ctx context.Context, d Deps, in SchemaUnmapIn) (Result[EditOut], error) {
			var el element
			e, err := edit(ctx, d, editOpts{dryRun: in.DryRun}, func(p *model.Project) error {
				var err error
				if el, err = resolveMappable(p, in.Target); err != nil {
					return err
				}
				if el.kind == KindObject {
					if in.Custom {
						return usage(CodeBadReference, "only fields can be marked custom", "")
					}
					el.obj.Schema = ""
					return nil
				}
				el.fld.Schema = ""
				if in.Custom {
					el.fld.Custom = true
				}
				return nil
			})
			if err != nil {
				return Result[EditOut]{}, err
			}
			next := []string{"domainforge schema suggest " + quote(objRef(el.ctx, el.obj))}
			return e.result(in.DryRun, ActionUpdated, el.ref(e.p), nil, next), nil
		},
	}
}

// normalizeSchemaFlag checks a --schema value; empty means none.
func normalizeSchemaFlag(ctx context.Context, d Deps, p *model.Project, v string, forField bool) (string, mapping, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return "", mapping{}, nil
	}
	m, err := checkMapping(ctx, d, p, v, forField)
	return m.id, m, err
}
