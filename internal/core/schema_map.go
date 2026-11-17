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
	// unchecked is set when there was no database to check it against.
	unchecked bool
}

// checkMapping normalizes a schema.org term and checks it against the
// installed database through Lookup, which never downloads one. An object
// maps to a type (or enumeration or data type), a field to a property.
//   - Unknown to a database of the pinned release: schema.not_found (exit 3).
//   - Unknown to a database of another release: allowed; validation warns.
//   - No database: allowed, marked unchecked (model.schema_unchecked).
func checkMapping(ctx context.Context, d Deps, p *model.Project, term string, forField bool) (mapping, error) {
	id, err := TermID(term)
	if err != nil {
		return mapping{}, err
	}
	if d.Schema == nil {
		return mapping{id: id, unchecked: true}, nil
	}
	set, err := d.Schema.Lookup(ctx, []string{id})
	if err != nil {
		if contract.ExitCode(err) == contract.ExitUnavailable {
			return mapping{id: id, unchecked: true}, nil
		}
		return mapping{}, err
	}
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
	if !m.unchecked || slices.ContainsFunc(probs, func(p contract.Problem) bool { return p.Code == model.CodeSchemaUnchecked }) {
		return probs
	}
	return append(probs, contract.Problem{
		Code: model.CodeSchemaUnchecked, Severity: contract.SeverityWarning,
		Message: m.id + " was not checked: no schema.org database is installed",
		Hint:    "domainforge db pull",
	})
}

// SchemaMapIn maps an object or field to schema.org.
type SchemaMapIn struct {
	Target string `json:"target" arg:"target" jsonschema:"the object (Context.Object) or field (Context.Object.field) to map"`
	Term   string `json:"term" arg:"term" jsonschema:"the schema.org term: a type for an object (schema:Order), a property for a field (schema:orderDate)"`
	DryRun bool   `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing"`
}

// SchemaMap maps an object to a schema.org type or a field to a property.
func SchemaMap() Op[SchemaMapIn, EditOut] {
	return Op[SchemaMapIn, EditOut]{
		Meta: Meta{Name: "schema.map", Path: []string{"schema", "map"}, Tool: "schema_map",
			Summary: "Map an object to a schema.org type, or a field to a schema.org property"},
		Run: func(ctx context.Context, d Deps, in SchemaMapIn) (Result[EditOut], error) {
			var el element
			var m mapping
			e, err := edit(ctx, d, editOpts{dryRun: in.DryRun}, func(p *model.Project) error {
				var err error
				if el, err = resolveMappable(p, in.Target); err != nil {
					return err
				}
				if m, err = checkMapping(ctx, d, p, in.Term, el.kind == KindField); err != nil {
					return err
				}
				if el.kind == KindField {
					el.fld.Schema, el.fld.Custom = m.id, false
				} else {
					el.obj.Schema = m.id
				}
				return nil
			})
			if err != nil {
				return Result[EditOut]{}, err
			}
			next := []string{"domainforge schema suggest " + quote(objRef(el.ctx, el.obj))}
			res := e.result(in.DryRun, ActionUpdated, el.label(), el.uri(e.p), nil, next)
			res.Problems = uncheckedWarning(m, res.Problems)
			return res, nil
		},
	}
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
	DryRun bool   `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing"`
}

// SchemaUnmap removes an object's or field's schema.org mapping.
func SchemaUnmap() Op[SchemaUnmapIn, EditOut] {
	return Op[SchemaUnmapIn, EditOut]{
		Meta: Meta{Name: "schema.unmap", Path: []string{"schema", "unmap"}, Tool: "schema_unmap",
			Summary: "Remove an object's or field's schema.org mapping; --custom marks a field deliberately unmapped"},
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
			return e.result(in.DryRun, ActionUpdated, el.label(), el.uri(e.p), nil, next), nil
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
