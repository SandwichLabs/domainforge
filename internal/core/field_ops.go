package core

import (
	"context"
	"fmt"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/model"
)

// FieldAddIn adds a field.
type FieldAddIn struct {
	Object      string   `json:"object" arg:"object" jsonschema:"the object: Context.Object"`
	Name        string   `json:"name" arg:"name" jsonschema:"the field's name, an identifier: placedAt"`
	Type        string   `json:"type" arg:"type" jsonschema:"a primitive (string, text, integer, number, decimal, boolean, date, datetime, duration, uuid, uri, email); an object's name, which embeds it (a value object, or the aggregate's own entity); ref X, which holds X's identity; or list T of any of these. Names resolve in the field's own context; Context.Name names another context's object (cross-context references are allowed, usually ref Context.Aggregate). An object not created yet is reported and resolves once it exists"`
	Required    bool     `json:"required,omitempty" flag:"required" jsonschema:"the field is required"`
	Identity    bool     `json:"identity,omitempty" flag:"identity" jsonschema:"the field is the object's identity"`
	Description string   `json:"description,omitempty" flag:"description" jsonschema:"what the field holds"`
	Schema      string   `json:"schema,omitempty" flag:"schema" jsonschema:"its schema.org property, e.g. schema:orderDate"`
	Custom      bool     `json:"custom,omitempty" flag:"custom" jsonschema:"deliberately unmapped to schema.org"`
	Enum        []string `json:"enum,omitempty" flag:"enum" split:"," jsonschema:"allowed values, comma-separated: draft,placed"`
	IfNotExists bool     `json:"if_not_exists,omitempty" flag:"if-not-exists" jsonschema:"succeed without changes when the object already has the field"`
	DryRun      bool     `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing"`
}

// ObjectFieldAdd appends a field to an object.
func ObjectFieldAdd() Op[FieldAddIn, EditOut] {
	return Op[FieldAddIn, EditOut]{
		Meta: Meta{Name: "object.field.add", Path: []string{"object", "field", "add"}, Summary: "Add a field to an object"},
		Run: func(ctx context.Context, d Deps, in FieldAddIn) (Result[EditOut], error) {
			typ, err := checkType(in.Type)
			if err != nil {
				return Result[EditOut]{}, err
			}
			if in.Custom && in.Schema != "" {
				return Result[EditOut]{}, usage(CodeBadValue, "a field is either mapped (schema) or custom, not both", "")
			}
			name := strings.TrimSpace(in.Name)
			var c *model.Context
			var o *model.Object
			var f *model.Field
			var m mapping
			e, err := edit(ctx, d, editOpts{dryRun: in.DryRun}, func(p *model.Project) error {
				var err error
				if c, o, err = findObject(p, in.Object); err != nil {
					return err
				}
				if f = model.FieldNamed(o, name); f != nil {
					if in.IfNotExists {
						return nil
					}
					return exists(fieldLabel(c, o, f), "domainforge object show "+quote(objRef(c, o)))
				}
				f = &model.Field{
					Name: name, Type: typ, Required: in.Required, Identity: in.Identity,
					Description: strings.TrimSpace(in.Description), Custom: in.Custom, Enum: cleanList(in.Enum),
				}
				if f.Schema, m, err = normalizeSchemaFlag(ctx, d, p, in.Schema, true); err != nil {
					return err
				}
				o.Fields = append(o.Fields, f)
				return nil
			})
			if err != nil {
				return Result[EditOut]{}, err
			}
			next := []string{"domainforge object show " + quote(objRef(c, o))}
			if f.Schema == "" && !f.Custom {
				next = append(next, "domainforge schema suggest "+quote(objRef(c, o)))
			}
			res := e.result(in.DryRun, ActionCreated, fieldEl(c, o, f).ref(e.p), nil, next)
			res.Problems = uncheckedWarning(m, res.Problems)
			return res, nil
		},
	}
}

// checkType parses a field type, so a malformed one is a usage error
// before anything is loaded.
func checkType(s string) (string, error) {
	t, err := model.ParseType(s)
	if err != nil {
		return "", usage(model.CodeInvalidType, err.Error(),
			"types: "+strings.Join(model.Primitives(), ", ")+", an object name, ref X, list T")
	}
	return t.String(), nil
}

// FieldEditIn changes a field. Each option is applied only when given.
type FieldEditIn struct {
	Field       string    `json:"field" arg:"field" jsonschema:"the field: Context.Object.field"`
	Type        *string   `json:"type,omitempty" flag:"type" jsonschema:"its new type: a primitive (string, text, integer, number, decimal, boolean, date, datetime, duration, uuid, uri, email), an object's name (embeds it), ref X (holds X's identity) or list T; Context.Name for another context's object"`
	Required    *bool     `json:"required,omitempty" flag:"required" jsonschema:"whether it is required (false clears)"`
	Identity    *bool     `json:"identity,omitempty" flag:"identity" jsonschema:"whether it is the object's identity (false clears)"`
	Description *string   `json:"description,omitempty" flag:"description" jsonschema:"what it holds; empty clears"`
	Schema      *string   `json:"schema,omitempty" flag:"schema" jsonschema:"its schema.org property; empty clears"`
	Custom      *bool     `json:"custom,omitempty" flag:"custom" jsonschema:"deliberately unmapped (true also clears the mapping)"`
	Enum        *[]string `json:"enum,omitempty" flag:"enum" split:"," jsonschema:"allowed values, comma-separated; empty clears"`
	DryRun      bool      `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing"`
}

// ObjectFieldEdit changes a field's type or options.
func ObjectFieldEdit() Op[FieldEditIn, EditOut] {
	return Op[FieldEditIn, EditOut]{
		Meta: Meta{Name: "object.field.edit", Path: []string{"object", "field", "edit"}, Summary: "Change a field's type or options"},
		Run: func(ctx context.Context, d Deps, in FieldEditIn) (Result[EditOut], error) {
			typ, err := in.check()
			if err != nil {
				return Result[EditOut]{}, err
			}
			var c *model.Context
			var o *model.Object
			var f *model.Field
			var m mapping
			e, err := edit(ctx, d, editOpts{dryRun: in.DryRun}, func(p *model.Project) error {
				var err error
				if c, o, f, err = findField(p, in.Field); err != nil {
					return err
				}
				m, err = in.apply(ctx, d, p, f, typ)
				return err
			})
			if err != nil {
				return Result[EditOut]{}, err
			}
			res := e.result(in.DryRun, ActionUpdated, fieldEl(c, o, f).ref(e.p), nil,
				[]string{"domainforge object show " + quote(objRef(c, o))})
			res.Problems = uncheckedWarning(m, res.Problems)
			return res, nil
		},
	}
}

// check validates the options before anything is loaded, and returns the
// type in canonical form.
func (in FieldEditIn) check() (string, error) {
	if in.Type == nil && in.Required == nil && in.Identity == nil && in.Description == nil && in.Schema == nil && in.Custom == nil && in.Enum == nil {
		return "", usage(CodeNothingToChange, "give at least one of type, required, identity, description, schema, custom, enum", "")
	}
	if in.Custom != nil && *in.Custom && in.Schema != nil && strings.TrimSpace(*in.Schema) != "" {
		return "", usage(CodeBadValue, "a field is either mapped (schema) or custom, not both", "")
	}
	if in.Type == nil {
		return "", nil
	}
	return checkType(*in.Type)
}

// apply sets the given options on f. Mapping a field un-marks it custom;
// marking it custom drops its mapping.
func (in FieldEditIn) apply(ctx context.Context, d Deps, p *model.Project, f *model.Field, typ string) (mapping, error) {
	var m mapping
	if in.Type != nil {
		f.Type = typ
	}
	setBoolPtr(&f.Required, in.Required)
	setBoolPtr(&f.Identity, in.Identity)
	setPtr(&f.Description, in.Description)
	if in.Enum != nil {
		f.Enum = cleanList(*in.Enum)
	}
	if in.Schema != nil {
		var err error
		if f.Schema, m, err = normalizeSchemaFlag(ctx, d, p, *in.Schema, true); err != nil {
			return m, err
		}
		if f.Schema != "" {
			f.Custom = false
		}
	}
	if in.Custom != nil {
		f.Custom = *in.Custom
		if f.Custom {
			f.Schema = ""
		}
	}
	return m, nil
}

func setBoolPtr(dst *bool, v *bool) {
	if v != nil {
		*dst = *v
	}
}

// FieldRenameIn renames a field.
type FieldRenameIn struct {
	Field   string `json:"field" arg:"field" jsonschema:"the field: Context.Object.field"`
	NewName string `json:"new_name" arg:"new-name" jsonschema:"its new name"`
	DryRun  bool   `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing"`
}

// ObjectFieldRename renames a field, keeping its identity.
func ObjectFieldRename() Op[FieldRenameIn, EditOut] {
	return Op[FieldRenameIn, EditOut]{
		Meta: Meta{Name: "object.field.rename", Path: []string{"object", "field", "rename"}, Summary: "Rename a field, keeping its identity"},
		Run: func(ctx context.Context, d Deps, in FieldRenameIn) (Result[EditOut], error) {
			return renameAs(ctx, d, RenameIn{Ref: in.Field, NewName: in.NewName, Kind: KindField, DryRun: in.DryRun}, "object field rename")
		},
	}
}

// FieldRmIn removes a field.
type FieldRmIn struct {
	Field  string `json:"field" arg:"field" jsonschema:"the field: Context.Object.field"`
	Yes    bool   `json:"yes,omitempty" flag:"yes" short:"y" jsonschema:"confirm the removal"`
	DryRun bool   `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing"`
}

// ObjectFieldRm removes a field.
func ObjectFieldRm() Op[FieldRmIn, EditOut] {
	return Op[FieldRmIn, EditOut]{
		Meta: Meta{Name: "object.field.rm", Destructive: true, Path: []string{"object", "field", "rm"}, Summary: "Remove a field from an object"},
		Run: func(ctx context.Context, d Deps, in FieldRmIn) (Result[EditOut], error) {
			return remove(ctx, d, RmIn{Ref: in.Field, Kind: KindField, Yes: in.Yes, DryRun: in.DryRun}, "object field rm")
		},
	}
}

// FieldMvIn reorders a field.
type FieldMvIn struct {
	Field  string `json:"field" arg:"field" jsonschema:"the field to move: Context.Object.field"`
	Before string `json:"before,omitempty" flag:"before" jsonschema:"put it just before this field of the same object (its name, or Context.Object.field)"`
	After  string `json:"after,omitempty" flag:"after" jsonschema:"put it just after this field of the same object (its name, or Context.Object.field)"`
	DryRun bool   `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing"`
}

// ObjectFieldMv moves a field before or after another field of its object.
func ObjectFieldMv() Op[FieldMvIn, EditOut] {
	return Op[FieldMvIn, EditOut]{
		Meta: Meta{Name: "object.field.mv", Path: []string{"object", "field", "mv"}, Summary: "Reorder a field: put it before or after another field of the same object"},
		Run: func(ctx context.Context, d Deps, in FieldMvIn) (Result[EditOut], error) {
			if (in.Before == "") == (in.After == "") {
				return Result[EditOut]{}, usage(CodeBadValue, "give exactly one of before and after", "")
			}
			var c *model.Context
			var o *model.Object
			var f *model.Field
			e, err := edit(ctx, d, editOpts{dryRun: in.DryRun}, func(p *model.Project) error {
				var err error
				if c, o, f, err = findField(p, in.Field); err != nil {
					return err
				}
				name := strings.TrimSpace(in.Before + in.After)
				other := model.FieldNamed(o, name)
				if strings.Contains(name, ".") || strings.HasPrefix(name, model.URIScheme) {
					// A qualified field (Ctx.Obj.field): it must be o's.
					oc, oo, of, err := findField(p, name)
					if err != nil {
						return err
					}
					if oo != o {
						return usage(CodeBadReference, fmt.Sprintf("%s is not a field of %s; fields move within their object", fieldLabel(oc, oo, of), objLabel(c, o)), "")
					}
					other = of
				}
				if other == nil {
					return notFound(fmt.Sprintf("field %s.%s.%s", c.Name, o.Name, name), "domainforge object show "+quote(objRef(c, o)))
				}
				return model.MoveField(o, f, other, in.After != "")
			})
			if err != nil {
				return Result[EditOut]{}, err
			}
			return e.result(in.DryRun, ActionMoved, fieldEl(c, o, f).ref(e.p), nil,
				[]string{"domainforge object show " + quote(objRef(c, o))}), nil
		},
	}
}
