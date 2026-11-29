package core

import (
	"context"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// FieldView is one field of an object.
type FieldView struct {
	Name        string   `json:"name" jsonschema:"the field's name"`
	Type        string   `json:"type" jsonschema:"its type: a primitive, an object name, ref X or list T"`
	Required    bool     `json:"required" jsonschema:"whether it is required"`
	Identity    bool     `json:"identity" jsonschema:"whether it is the object's identity"`
	Description string   `json:"description" jsonschema:"what it holds"`
	Schema      string   `json:"schema" jsonschema:"its schema.org property, if mapped"`
	Custom      bool     `json:"custom" jsonschema:"deliberately unmapped"`
	Enum        []string `json:"enum" jsonschema:"allowed values, if any"`
	Min         *float64 `json:"min,omitempty" jsonschema:"numbers: the smallest value allowed"`
	Max         *float64 `json:"max,omitempty" jsonschema:"numbers: the largest value allowed"`
	Scale       *int     `json:"scale,omitempty" jsonschema:"decimals: the most digits after the point"`
	MinLength   *int     `json:"min_length,omitempty" jsonschema:"text and lists: the fewest characters or items"`
	MaxLength   *int     `json:"max_length,omitempty" jsonschema:"text and lists: the most characters or items"`
	Pattern     string   `json:"pattern,omitempty" jsonschema:"text: a regular expression it must match"`
	Format      string   `json:"format,omitempty" jsonschema:"text: its JSON Schema format"`
	URI         string   `json:"uri" jsonschema:"its meta URI"`
}

// ObjectShowOut describes one object.
type ObjectShowOut struct {
	Import       string            `json:"import,omitempty" jsonschema:"the import it belongs to (read-only here); empty for this project's own"`
	Context      string            `json:"context" jsonschema:"the context it belongs to"`
	Name         string            `json:"name" jsonschema:"the object's name"`
	Kind         string            `json:"kind" jsonschema:"aggregate, entity, value_object, event or service"`
	Aggregate    string            `json:"aggregate" jsonschema:"entities: the aggregate they belong to"`
	Description  string            `json:"description" jsonschema:"what it is"`
	Schema       string            `json:"schema" jsonschema:"its schema.org type, if mapped"`
	Requirements []string          `json:"requirements" jsonschema:"requirements it links"`
	Fields       []FieldView       `json:"fields" jsonschema:"its fields, in order"`
	Machines     []string          `json:"machines" jsonschema:"its state machines: Ordering.Order#lifecycle"`
	Rules        []string          `json:"rules" jsonschema:"its rules' IDs: R-001"`
	References   []model.Reference `json:"references" jsonschema:"objects it refers to (aggregate, field types, transition events)"`
	ReferencedBy []model.Reference `json:"referenced_by" jsonschema:"fields and objects that refer to it"`
	URI          string            `json:"uri" jsonschema:"its meta URI"`
	File         string            `json:"file" jsonschema:"its file"`
	Source       string            `json:"source,omitempty" jsonschema:"with source: the object's file as it is on disk"`
}

// ObjectListOut lists objects.
type ObjectListOut struct {
	Objects []ObjectSummary `json:"objects" jsonschema:"objects, by context in directory order"`
}

// ObjectAddIn adds an object.
type ObjectAddIn struct {
	Object      string `json:"object" arg:"object" jsonschema:"the new object as Context.Name: Ordering.Order"`
	Kind        string `json:"kind" flag:"kind" jsonschema:"aggregate, entity, value_object, event or service"`
	Aggregate   string `json:"aggregate,omitempty" flag:"aggregate" jsonschema:"entities: the aggregate in the same context they belong to"`
	Description string `json:"description,omitempty" flag:"description" jsonschema:"what the object is"`
	Schema      string `json:"schema,omitempty" flag:"schema" jsonschema:"its schema.org type, e.g. schema:Order"`
	IfNotExists bool   `json:"if_not_exists,omitempty" flag:"if-not-exists" jsonschema:"succeed without changes when the object already exists"`
	DryRun      bool   `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing"`
}

// objectNeedsKind is object add with no kind: its hint is the command as
// given, every flag kept, with --kind aggregate added.
func objectNeedsKind(d Deps, in ObjectAddIn) error {
	fixed := in
	fixed.Kind = model.KindAggregate
	return usage(model.CodeBadValue, "an object needs a kind: one of "+strings.Join(model.Kinds(), ", "),
		commandFor(d, "object.add", fixed, "domainforge object add "+quote(in.Object)+" --kind aggregate"))
}

// kindIfGiven checks a kind given; none is checked after the context.
func kindIfGiven(kind string) error {
	if kind == "" {
		return nil
	}
	return oneOf("kind", kind, model.Kinds())
}

// ObjectAdd adds an object to a context.
func ObjectAdd() Op[ObjectAddIn, EditOut] {
	return Op[ObjectAddIn, EditOut]{
		Meta: Meta{Name: "object.add", Examples: []Example{{Args: `object add Ordering.Coupon --kind value_object --description 'A discount code.'`, Comment: "a value object in the Ordering context"}}, Path: []string{"object", "add"}, Summary: "Add an aggregate, entity, value object, event or service to a context"},
		Run: func(ctx context.Context, d Deps, in ObjectAddIn) (Result[EditOut], error) {
			ctxName, name, err := splitNew(in.Object, "new object", "Context.Name, e.g. Ordering.Order")
			if err != nil {
				return Result[EditOut]{}, err
			}
			if err := kindIfGiven(in.Kind); err != nil {
				return Result[EditOut]{}, err
			}
			var c *model.Context
			var o *model.Object
			var m mapping
			e, err := edit(ctx, d, editOpts{dryRun: in.DryRun}, func(p *model.Project) error {
				var err error
				// The context first: a kind hint would fail on it next
				// (docs/project-format.md, Hints: A hint is the next step
				// that works).
				if c, err = findContext(p, ctxName); err != nil {
					if contract.ExitCode(err) == contract.ExitNotFound {
						return notFound("context "+ctxName, "domainforge context add "+quote(ctxName))
					}
					return err
				}
				if in.Kind == "" {
					return objectNeedsKind(d, in)
				}
				if o = objectLike(c, name); o != nil {
					if in.IfNotExists {
						return nil
					}
					return exists(objLabel(c, o), "domainforge object show "+quote(objRef(c, o)))
				}
				o = &model.Object{Name: name, Kind: in.Kind, Aggregate: strings.TrimSpace(in.Aggregate), Description: strings.TrimSpace(in.Description)}
				if o.Schema, m, err = normalizeSchemaFlag(ctx, d, p, in.Schema, false); err != nil {
					return err
				}
				c.Objects = append(c.Objects, o)
				return nil
			})
			if err != nil {
				return Result[EditOut]{}, err
			}
			ref := objRef(c, o)
			next := []string{
				"domainforge object field add " + quote(ref) + " <name> <type>",
				"domainforge schema suggest " + quote(ref),
			}
			if o.Schema == "" {
				next = append(next, "domainforge schema search "+quote(searchText(o))+" --for "+quote(ref))
			}
			res := e.result(in.DryRun, ActionCreated, objEl(c, o).ref(e.p), nil, next)
			res.Problems = uncheckedWarning(m, res.Problems)
			return res, nil
		},
	}
}

// searchText is what to search schema.org for to map an object.
func searchText(o *model.Object) string {
	if o.Description != "" {
		return o.Name + " " + o.Description
	}
	return splitWords(o.Name)
}

// ObjectListIn filters the object list.
type ObjectListIn struct {
	Context string `json:"context,omitempty" flag:"context" jsonschema:"only this context's objects"`
	Kind    string `json:"kind,omitempty" flag:"kind" jsonschema:"only objects of this kind"`
}

// ObjectList lists objects.
func ObjectList() Op[ObjectListIn, ObjectListOut] {
	return Op[ObjectListIn, ObjectListOut]{
		Meta: Meta{Name: "object.list", Path: []string{"object", "list"}, Summary: "List objects, optionally of one context or kind", ReadOnly: true},
		Run: func(_ context.Context, d Deps, in ObjectListIn) (Result[ObjectListOut], error) {
			if err := oneOf("kind", in.Kind, model.Kinds()); err != nil {
				return Result[ObjectListOut]{}, err
			}
			p, _, err := loadProject(d)
			if err != nil {
				return Result[ObjectListOut]{}, err
			}
			ctxs := p.Contexts
			if in.Context != "" {
				c, err := findContext(p, in.Context)
				if err != nil {
					return Result[ObjectListOut]{}, err
				}
				ctxs = []*model.Context{c}
			}
			out := ObjectListOut{Objects: []ObjectSummary{}}
			for _, c := range ctxs {
				for _, s := range objectSummaries(p, c) {
					if in.Kind == "" || s.Kind == in.Kind {
						out.Objects = append(out.Objects, s)
					}
				}
			}
			next := []string{}
			if len(out.Objects) > 0 {
				next = append(next, "domainforge object show "+quote(out.Objects[0].Context+"."+out.Objects[0].Name))
			}
			return Result[ObjectListOut]{Data: out, Next: next}, nil
		},
	}
}

// ObjectShowIn names an object.
type ObjectShowIn struct {
	Object string `json:"object" arg:"object" jsonschema:"the object: Context.Object, a bare name unique across contexts, or a meta URI"`
	Source bool   `json:"source,omitempty" flag:"source" jsonschema:"also return the object's file as it is on disk (source)"`
}

// ObjectShow describes an object: fields, mapping, requirements, references
// both ways and the problems validate finds in it.
func ObjectShow() Op[ObjectShowIn, ObjectShowOut] {
	return Op[ObjectShowIn, ObjectShowOut]{
		Meta: Meta{Name: "object.show", Path: []string{"object", "show"}, Summary: "Show an object: fields, mapping, requirements and references", ReadOnly: true},
		Run: func(ctx context.Context, d Deps, in ObjectShowIn) (Result[ObjectShowOut], error) {
			p, files, err := loadProject(d)
			if err != nil {
				return Result[ObjectShowOut]{}, err
			}
			e, imp, err := resolveRead(d, p, in.Object, KindObject)
			if err != nil {
				return Result[ObjectShowOut]{}, err
			}
			c, o := e.ctx, e.obj
			if imp != nil {
				return importedObjectShow(p, imp, c, o), nil
			}
			out := ObjectShowOut{
				Context: c.Name, Name: o.Name, Kind: o.Kind, Aggregate: o.Aggregate, Description: o.Description,
				Schema: o.Schema, Requirements: nonNilStrings(o.Requirements), Fields: []FieldView{},
				References: model.ReferencesFrom(p, o), ReferencedBy: model.ReferencesTo(p, o),
				URI: model.ObjectURI(p, c, o), File: model.ObjectFile(c, o),
			}
			for _, f := range o.Fields {
				out.Fields = append(out.Fields, fieldView(p, c, o, f))
			}
			out.Machines, out.Rules = []string{}, []string{}
			for _, m := range o.Machines {
				out.Machines = append(out.Machines, machineRef(c, o, m))
			}
			for _, r := range o.Rules {
				out.Rules = append(out.Rules, r.ID)
			}
			file := model.ObjectFile(c, o)
			if in.Source {
				// The file Load just read; a project saved before it has one.
				src, err := files.ReadFile(file)
				if err != nil {
					return Result[ObjectShowOut]{}, &contract.Error{Exit: contract.ExitUnavailable, Err: err, Problems: []contract.Problem{{
						Code: CodeFileUnreadable, Severity: contract.SeverityError,
						Message: "cannot read " + file + ": " + err.Error(), Location: file,
					}}}
				}
				out.Source = string(src)
			}
			uris := uriSet(p, c, o)
			probs := []contract.Problem{}
			for _, pr := range validateProject(ctx, d, p) {
				inFile := pr.Location == file || strings.HasPrefix(pr.Location, file+":") || strings.HasPrefix(pr.Location, file+" ")
				if uris[pr.URI] || (pr.URI == "" && inFile) {
					probs = append(probs, pr)
				}
			}
			ref := objRef(c, o)
			next := []string{"domainforge schema suggest " + quote(ref), "domainforge object field add " + quote(ref) + " <name> <type>"}
			return Result[ObjectShowOut]{Data: out, Problems: probs, Next: next}, nil
		},
	}
}

func fieldView(p *model.Project, c *model.Context, o *model.Object, f *model.Field) FieldView {
	return FieldView{
		Name: f.Name, Type: f.Type, Required: f.Required, Identity: f.Identity, Description: f.Description,
		Schema: f.Schema, Custom: f.Custom, Enum: nonNilStrings(f.Enum), Min: f.Min, Max: f.Max, Scale: f.Scale,
		MinLength: f.MinLength, MaxLength: f.MaxLength, Pattern: f.Pattern, Format: f.Format, URI: model.FieldURI(p, c, o, f),
	}
}

func nonNilStrings(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// ObjectEditIn changes an object's attributes. Each option is applied only
// when given; an empty value clears it.
type ObjectEditIn struct {
	Object      string  `json:"object" arg:"object" jsonschema:"the object: Context.Object"`
	Kind        *string `json:"kind,omitempty" flag:"kind" jsonschema:"aggregate, entity, value_object, event or service"`
	Aggregate   *string `json:"aggregate,omitempty" flag:"aggregate" jsonschema:"entities: the aggregate they belong to; empty clears"`
	Description *string `json:"description,omitempty" flag:"description" jsonschema:"what the object is; empty clears"`
	Schema      *string `json:"schema,omitempty" flag:"schema" jsonschema:"its schema.org type; empty clears"`
	DryRun      bool    `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing"`
}

// ObjectEdit changes an object's kind, aggregate, description or mapping.
func ObjectEdit() Op[ObjectEditIn, EditOut] {
	return Op[ObjectEditIn, EditOut]{
		Meta: Meta{Name: "object.edit", Path: []string{"object", "edit"}, Summary: "Change an object's kind, aggregate, description or schema.org type"},
		Run: func(ctx context.Context, d Deps, in ObjectEditIn) (Result[EditOut], error) {
			if in.Kind == nil && in.Aggregate == nil && in.Description == nil && in.Schema == nil {
				return Result[EditOut]{}, usage(CodeNothingToChange, "give at least one of kind, aggregate, description, schema", "")
			}
			if in.Kind != nil {
				if *in.Kind == "" {
					return Result[EditOut]{}, usage(model.CodeBadValue, "an object's kind cannot be empty", "")
				}
				if err := oneOf("kind", *in.Kind, model.Kinds()); err != nil {
					return Result[EditOut]{}, err
				}
			}
			var c *model.Context
			var o *model.Object
			var m mapping
			e, err := edit(ctx, d, editOpts{dryRun: in.DryRun}, func(p *model.Project) error {
				var err error
				if c, o, err = findObject(p, in.Object); err != nil {
					return err
				}
				setPtr(&o.Kind, in.Kind)
				setPtr(&o.Aggregate, in.Aggregate)
				setPtr(&o.Description, in.Description)
				if in.Schema != nil {
					if o.Schema, m, err = normalizeSchemaFlag(ctx, d, p, *in.Schema, false); err != nil {
						return err
					}
				}
				return nil
			})
			if err != nil {
				return Result[EditOut]{}, err
			}
			res := e.result(in.DryRun, ActionUpdated, objEl(c, o).ref(e.p), nil,
				[]string{"domainforge object show " + quote(objRef(c, o))})
			res.Problems = uncheckedWarning(m, res.Problems)
			return res, nil
		},
	}
}

// setPtr sets *dst to the trimmed *v when v is given.
func setPtr(dst *string, v *string) {
	if v != nil {
		*dst = strings.TrimSpace(*v)
	}
}

// ObjectRenameIn renames an object.
type ObjectRenameIn struct {
	Object  string `json:"object" arg:"object" jsonschema:"the object: Context.Object"`
	NewName string `json:"new_name" arg:"new-name" jsonschema:"its new name (to move it to another context, use object mv)"`
	DryRun  bool   `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing"`
}

// ObjectRename renames an object; its file moves and references follow.
func ObjectRename() Op[ObjectRenameIn, EditOut] {
	return Op[ObjectRenameIn, EditOut]{
		Meta: Meta{Name: "object.rename", Path: []string{"object", "rename"}, Summary: "Rename an object, moving its file and rewriting references to it"},
		Run: func(ctx context.Context, d Deps, in ObjectRenameIn) (Result[EditOut], error) {
			if strings.Contains(in.NewName, ".") {
				return Result[EditOut]{}, usage(CodeBadReference, "the new name is a bare name; to move an object to another context use object mv", "domainforge object mv "+quote(in.Object)+" <Context>")
			}
			return renameAs(ctx, d, RenameIn{Ref: in.Object, NewName: in.NewName, Kind: KindObject, DryRun: in.DryRun}, "object rename")
		},
	}
}

// ObjectMvIn moves an object to another context.
type ObjectMvIn struct {
	Object  string `json:"object" arg:"object" jsonschema:"the object: Context.Object"`
	Context string `json:"context" arg:"context" jsonschema:"the context to move it to"`
	DryRun  bool   `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing"`
}

// ObjectMv moves an object to another context, keeping its identity. Its
// file moves, and references to it and from it are rewritten: bare within
// a context, qualified across contexts.
func ObjectMv() Op[ObjectMvIn, EditOut] {
	return Op[ObjectMvIn, EditOut]{
		Meta: Meta{Name: "object.mv", Path: []string{"object", "mv"}, Summary: "Move an object to another context, rewriting references to and from it"},
		Run: func(ctx context.Context, d Deps, in ObjectMvIn) (Result[EditOut], error) {
			return renameAs(ctx, d, RenameIn{Ref: in.Object, Kind: KindObject, DryRun: in.DryRun, moveTo: in.Context}, "object mv")
		},
	}
}

// ObjectRmIn removes an object.
type ObjectRmIn struct {
	Object string `json:"object" arg:"object" jsonschema:"the object: Context.Object"`
	Yes    bool   `json:"yes,omitempty" flag:"yes" jsonschema:"confirm the removal"`
	DryRun bool   `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes and the problems they would leave, without writing"`
}

// ObjectRm removes an object; references to it are reported, not rewritten.
func ObjectRm() Op[ObjectRmIn, EditOut] {
	return Op[ObjectRmIn, EditOut]{
		Meta: Meta{Name: "object.rm", Destructive: true, Path: []string{"object", "rm"}, Summary: "Remove an object; references to it are reported, not rewritten"},
		Run: func(ctx context.Context, d Deps, in ObjectRmIn) (Result[EditOut], error) {
			return remove(ctx, d, RmIn{Ref: in.Object, Kind: KindObject, Yes: in.Yes, DryRun: in.DryRun}, "object rm")
		},
	}
}

// splitWords splits a camelCase or snake_case name into lower-case words:
// placedAt is "placed at".
func splitWords(name string) string { return strings.ReplaceAll(model.Kebab(name), "-", " ") }

// importedObjectShow is object show of an imported object: read from its
// own project, marked with its import, without problems (its project's
// own validate reports them) or source.
func importedObjectShow(p *model.Project, imp *model.Import, c *model.Context, o *model.Object) Result[ObjectShowOut] {
	ip := imp.Project
	out := ObjectShowOut{
		Import: imp.Name, Context: c.Name, Name: o.Name, Kind: o.Kind, Aggregate: o.Aggregate, Description: o.Description,
		Schema: o.Schema, Requirements: nonNilStrings(o.Requirements), Fields: []FieldView{},
		References: model.ReferencesFrom(ip, o), ReferencedBy: model.ReferencesTo(p, o),
		URI: model.ObjectURI(ip, c, o), File: model.ObjectFile(c, o), Machines: []string{}, Rules: []string{},
	}
	for _, f := range o.Fields {
		out.Fields = append(out.Fields, fieldView(ip, c, o, f))
	}
	for _, m := range o.Machines {
		out.Machines = append(out.Machines, machineRef(c, o, m))
	}
	for _, r := range o.Rules {
		out.Rules = append(out.Rules, r.ID)
	}
	return Result[ObjectShowOut]{Data: out, Problems: []contract.Problem{}, Next: []string{"domainforge export --import " + imp.Name}}
}
