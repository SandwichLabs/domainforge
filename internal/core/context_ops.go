package core

import (
	"context"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// RelationView is one relationship between two contexts, from the side of
// From.
type RelationView struct {
	From string `json:"from" jsonschema:"the context that declares the relation"`
	To   string `json:"to" jsonschema:"the context it relates to, as written"`
	Kind string `json:"kind" jsonschema:"customer_supplier, conformist, anticorruption_layer, shared_kernel, open_host, published_language, partnership or separate_ways"`
	Role string `json:"role" jsonschema:"From's side: upstream, downstream or empty"`
	Note string `json:"note" jsonschema:"free text"`
}

// ContextSummary is one context in a list.
type ContextSummary struct {
	Name        string `json:"name" jsonschema:"the context's name"`
	Description string `json:"description" jsonschema:"what it is for"`
	URI         string `json:"uri" jsonschema:"its meta URI"`
	Objects     int    `json:"objects" jsonschema:"how many objects it has"`
	Relations   int    `json:"relations" jsonschema:"how many relations it declares"`
}

// ContextListOut lists the contexts.
type ContextListOut struct {
	Contexts []ContextSummary `json:"contexts" jsonschema:"every context, in directory order"`
}

// ObjectSummary is one object in a list.
type ObjectSummary struct {
	Context   string `json:"context" jsonschema:"the context it belongs to"`
	Name      string `json:"name" jsonschema:"the object's name"`
	Kind      string `json:"kind" jsonschema:"aggregate, entity, value_object, event or service"`
	Aggregate string `json:"aggregate" jsonschema:"entities: the aggregate they belong to"`
	Schema    string `json:"schema" jsonschema:"its schema.org mapping, if any"`
	Fields    int    `json:"fields" jsonschema:"how many fields it has"`
	URI       string `json:"uri" jsonschema:"its meta URI"`
}

// ContextShowOut describes one context.
type ContextShowOut struct {
	Import      string          `json:"import,omitempty" jsonschema:"the import it belongs to (read-only here); empty for this project's own"`
	Name        string          `json:"name" jsonschema:"the context's name"`
	Description string          `json:"description" jsonschema:"what it is for"`
	URI         string          `json:"uri" jsonschema:"its meta URI"`
	File        string          `json:"file" jsonschema:"its context.yaml"`
	Relations   []RelationView  `json:"relations" jsonschema:"relations it declares"`
	RelatedBy   []RelationView  `json:"related_by" jsonschema:"relations other contexts declare to it"`
	Objects     []ObjectSummary `json:"objects" jsonschema:"its objects"`
}

// ContextAddIn is the input to context add.
type ContextAddIn struct {
	Name        string `json:"name" arg:"name" jsonschema:"the context's name, an identifier: Ordering"`
	Description string `json:"description,omitempty" flag:"description" jsonschema:"what the context is for"`
	IfNotExists bool   `json:"if_not_exists,omitempty" flag:"if-not-exists" jsonschema:"succeed without changes when the context already exists"`
	DryRun      bool   `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing"`
}

// ContextAdd adds a bounded context.
func ContextAdd() Op[ContextAddIn, EditOut] {
	return Op[ContextAddIn, EditOut]{
		Meta: Meta{Name: "context.add", Path: []string{"context", "add"}, Summary: "Add a bounded context"},
		Run: func(ctx context.Context, d Deps, in ContextAddIn) (Result[EditOut], error) {
			name := strings.TrimSpace(in.Name)
			var c *model.Context
			e, err := edit(ctx, d, editOpts{dryRun: in.DryRun}, func(p *model.Project) error {
				if c = contextLike(p, name); c != nil {
					if in.IfNotExists {
						return nil
					}
					return exists("context "+name, "domainforge context show "+quote(name))
				}
				c = &model.Context{Name: name, Description: strings.TrimSpace(in.Description)}
				p.Contexts = append(p.Contexts, c)
				return nil
			})
			if err != nil {
				return Result[EditOut]{}, err
			}
			next := []string{"domainforge object add " + quote(name+".Name") + " --kind aggregate", "domainforge context relate " + quote(name) + " <other> --kind customer_supplier"}
			return e.result(in.DryRun, ActionCreated, ctxEl(c).ref(e.p), nil, next), nil
		},
	}
}

// ContextList lists the contexts.
func ContextList() Op[EmptyIn, ContextListOut] {
	return Op[EmptyIn, ContextListOut]{
		Meta: Meta{Name: "context.list", Path: []string{"context", "list"}, Summary: "List the bounded contexts", ReadOnly: true},
		Run: func(_ context.Context, d Deps, _ EmptyIn) (Result[ContextListOut], error) {
			p, _, err := loadProject(d)
			if err != nil {
				return Result[ContextListOut]{}, err
			}
			out := ContextListOut{Contexts: []ContextSummary{}}
			for _, c := range p.Contexts {
				out.Contexts = append(out.Contexts, ContextSummary{
					Name: c.Name, Description: c.Description, URI: model.ContextURI(p, c),
					Objects: len(c.Objects), Relations: len(c.Relations),
				})
			}
			next := []string{"domainforge context add <Name>"}
			if len(p.Contexts) > 0 {
				next = []string{"domainforge context show " + quote(p.Contexts[0].Name)}
			}
			return Result[ContextListOut]{Data: out, Next: next}, nil
		},
	}
}

// ContextShowIn names a context.
type ContextShowIn struct {
	Context string `json:"context" arg:"context" jsonschema:"the context's name or meta URI"`
}

// ContextShow describes a context: its relations both ways, its objects and
// the problems validate finds in it.
func ContextShow() Op[ContextShowIn, ContextShowOut] {
	return Op[ContextShowIn, ContextShowOut]{
		Meta: Meta{Name: "context.show", Path: []string{"context", "show"}, Summary: "Show a bounded context, its relations and objects", ReadOnly: true},
		Run: func(ctx context.Context, d Deps, in ContextShowIn) (Result[ContextShowOut], error) {
			p, _, err := loadProject(d)
			if err != nil {
				return Result[ContextShowOut]{}, err
			}
			e, imp, err := resolveRead(d, p, in.Context, KindContext)
			if err != nil {
				return Result[ContextShowOut]{}, err
			}
			c := e.ctx
			if imp != nil {
				ip := imp.Project
				out := ContextShowOut{Import: imp.Name, Name: c.Name, Description: c.Description, URI: model.ContextURI(ip, c), File: model.ContextFile(c),
					Relations: []RelationView{}, RelatedBy: []RelationView{}, Objects: objectSummaries(ip, c)}
				for _, r := range c.Relations {
					out.Relations = append(out.Relations, RelationView{From: c.Name, To: r.To, Kind: r.Kind, Role: r.Role, Note: r.Note})
				}
				return Result[ContextShowOut]{Data: out, Problems: []contract.Problem{}, Next: []string{"domainforge export --import " + imp.Name}}, nil
			}
			out := ContextShowOut{
				Name: c.Name, Description: c.Description, URI: model.ContextURI(p, c), File: model.ContextFile(c),
				Relations: []RelationView{}, RelatedBy: []RelationView{}, Objects: objectSummaries(p, c),
			}
			for _, r := range c.Relations {
				out.Relations = append(out.Relations, RelationView{From: c.Name, To: r.To, Kind: r.Kind, Role: r.Role, Note: r.Note})
			}
			for _, other := range p.Contexts {
				if other == c {
					continue
				}
				for _, r := range other.Relations {
					if r.To == c.Name {
						out.RelatedBy = append(out.RelatedBy, RelationView{From: other.Name, To: r.To, Kind: r.Kind, Role: r.Role, Note: r.Note})
					}
				}
			}
			probs := problemsUnder(validateProject(ctx, d, p), model.ContextDir(c)+"/", uriSet(p, c, nil))
			next := []string{"domainforge object add " + quote(c.Name+".Name") + " --kind aggregate"}
			if len(c.Objects) > 0 {
				next = []string{"domainforge object show " + quote(objRef(c, c.Objects[0]))}
			}
			return Result[ContextShowOut]{Data: out, Problems: probs, Next: next}, nil
		},
	}
}

func objectSummaries(p *model.Project, c *model.Context) []ObjectSummary {
	out := []ObjectSummary{}
	for _, o := range c.Objects {
		out = append(out, ObjectSummary{
			Context: c.Name, Name: o.Name, Kind: o.Kind, Aggregate: o.Aggregate, Schema: o.Schema,
			Fields: len(o.Fields), URI: model.ObjectURI(p, c, o),
		})
	}
	return out
}

// uriSet is the meta URIs of a context's (or one object's) elements.
func uriSet(p *model.Project, c *model.Context, only *model.Object) map[string]bool {
	out := map[string]bool{}
	if only == nil {
		out[model.ContextURI(p, c)] = true
	}
	for _, o := range c.Objects {
		if only != nil && o != only {
			continue
		}
		out[model.ObjectURI(p, c, o)] = true
		for _, f := range o.Fields {
			out[model.FieldURI(p, c, o, f)] = true
		}
		for _, m := range o.Machines {
			out[model.MachineURI(p, c, o, m)] = true
			for _, s := range m.States {
				out[model.StateURI(p, c, o, m, s)] = true
			}
			for _, t := range m.Transitions {
				out[model.TransitionURI(p, c, o, m, t)] = true
			}
		}
		for _, r := range o.Rules {
			out[model.RuleURI(p, c, o, r)] = true
		}
	}
	if only == nil {
		for _, f := range c.Flows {
			out[model.FlowURI(p, c, f)] = true
			for _, s := range f.Steps {
				out[model.StepURI(p, c, f, s)] = true
			}
		}
	}
	return out
}

// problemsUnder keeps the problems about an element in uris, or located in
// a file whose path starts with prefix.
func problemsUnder(ps []contract.Problem, prefix string, uris map[string]bool) []contract.Problem {
	out := []contract.Problem{}
	for _, p := range ps {
		if (p.URI != "" && uris[p.URI]) || (prefix != "" && strings.HasPrefix(p.Location, prefix)) {
			out = append(out, p)
		}
	}
	return out
}

// ContextEditIn changes a context. Each option is applied only when given.
type ContextEditIn struct {
	Context     string  `json:"context" arg:"context" jsonschema:"the context's name or meta URI"`
	Description *string `json:"description,omitempty" flag:"description" jsonschema:"what the context is for; empty clears"`
	DryRun      bool    `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing"`
}

// ContextEdit changes a context's description.
func ContextEdit() Op[ContextEditIn, EditOut] {
	return Op[ContextEditIn, EditOut]{
		Meta: Meta{Name: "context.edit", Path: []string{"context", "edit"}, Summary: "Change a bounded context's description"},
		Run: func(ctx context.Context, d Deps, in ContextEditIn) (Result[EditOut], error) {
			if in.Description == nil {
				return Result[EditOut]{}, usage(CodeNothingToChange, "give at least one of description", "")
			}
			var c *model.Context
			e, err := edit(ctx, d, editOpts{dryRun: in.DryRun}, func(p *model.Project) error {
				var err error
				if c, err = findContext(p, in.Context); err != nil {
					return err
				}
				setPtr(&c.Description, in.Description)
				return nil
			})
			if err != nil {
				return Result[EditOut]{}, err
			}
			return e.result(in.DryRun, ActionUpdated, ctxEl(c).ref(e.p), nil,
				[]string{"domainforge context show " + quote(c.Name)}), nil
		},
	}
}

// ContextRenameIn renames a context.
type ContextRenameIn struct {
	Context string `json:"context" arg:"context" jsonschema:"the context to rename"`
	NewName string `json:"new_name" arg:"new-name" jsonschema:"its new name"`
	DryRun  bool   `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing"`
}

// ContextRename renames a context; qualified references and relations follow.
func ContextRename() Op[ContextRenameIn, EditOut] {
	return Op[ContextRenameIn, EditOut]{
		Meta: Meta{Name: "context.rename", Path: []string{"context", "rename"},
			Summary: "Rename a bounded context, moving its directory and rewriting references to it"},
		Run: func(ctx context.Context, d Deps, in ContextRenameIn) (Result[EditOut], error) {
			return renameAs(ctx, d, RenameIn{Ref: in.Context, NewName: in.NewName, Kind: KindContext, DryRun: in.DryRun}, "context rename")
		},
	}
}

// ContextRmIn removes a context.
type ContextRmIn struct {
	Context string `json:"context" arg:"context" jsonschema:"the context to remove, with all its objects"`
	Yes     bool   `json:"yes,omitempty" flag:"yes" short:"y" jsonschema:"confirm the removal"`
	DryRun  bool   `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes and the problems they would leave, without writing"`
}

// ContextRm removes a context and its objects.
func ContextRm() Op[ContextRmIn, EditOut] {
	return Op[ContextRmIn, EditOut]{
		Meta: Meta{Name: "context.rm", Destructive: true, Path: []string{"context", "rm"},
			Summary: "Remove a bounded context and its objects; references to them are reported, not rewritten"},
		Run: func(ctx context.Context, d Deps, in ContextRmIn) (Result[EditOut], error) {
			return remove(ctx, d, RmIn{Ref: in.Context, Kind: KindContext, Yes: in.Yes, DryRun: in.DryRun}, "context rm")
		},
	}
}

// ContextRelateIn relates two contexts.
type ContextRelateIn struct {
	From   string  `json:"from" arg:"from" jsonschema:"the context that declares the relation"`
	To     string  `json:"to" arg:"to" jsonschema:"the context it relates to"`
	Kind   string  `json:"kind,omitempty" flag:"kind" jsonschema:"customer_supplier, conformist, anticorruption_layer, shared_kernel, open_host, published_language, partnership or separate_ways (required for a new relation)"`
	Role   *string `json:"role,omitempty" flag:"role" jsonschema:"this (From) context's side: upstream or downstream; in customer_supplier the downstream side is the customer, the upstream side the supplier; empty for none (symmetric kinds: shared_kernel, partnership, separate_ways)"`
	Note   *string `json:"note,omitempty" flag:"note" jsonschema:"free text about the relationship"`
	DryRun bool    `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing"`
}

// ContextRelate adds a relation from one context to another, or updates it.
func ContextRelate() Op[ContextRelateIn, EditOut] {
	return Op[ContextRelateIn, EditOut]{
		Meta: Meta{Name: "context.relate", Path: []string{"context", "relate"},
			Summary: "Relate one bounded context to another (or update the relation); the other side's declaration is optional, and must agree if made"},
		Run: func(ctx context.Context, d Deps, in ContextRelateIn) (Result[EditOut], error) {
			if err := oneOf("kind", in.Kind, model.RelationKinds()); err != nil {
				return Result[EditOut]{}, err
			}
			if err := oneOfPtr("role", in.Role, model.RelationRoles()); err != nil {
				return Result[EditOut]{}, err
			}
			var c *model.Context
			var to string
			action := ActionUpdated
			e, err := edit(ctx, d, editOpts{dryRun: in.DryRun}, func(p *model.Project) error {
				var err error
				if c, err = findContext(p, in.From); err != nil {
					return err
				}
				target, err := findContext(p, in.To)
				if err != nil {
					return err
				}
				to = target.Name
				if model.RelationTo(c, to) == nil {
					action = ActionCreated
				}
				return in.apply(c, to)
			})
			if err != nil {
				return Result[EditOut]{}, err
			}
			return e.result(in.DryRun, action, relRef(c, to), nil, []string{"domainforge context show " + quote(c.Name)}), nil
		},
	}
}

// apply adds or updates c's relation to the context named to.
func (in ContextRelateIn) apply(c *model.Context, to string) error {
	r := model.RelationTo(c, to)
	if r == nil {
		if in.Kind == "" {
			return usage(model.CodeBadValue, "a new relation needs a kind: one of "+strings.Join(model.RelationKinds(), ", "), "")
		}
		r = &model.Relation{To: to}
		c.Relations = append(c.Relations, r)
	}
	if in.Kind != "" {
		r.Kind = in.Kind
	}
	if in.Role != nil {
		r.Role = *in.Role
	}
	if in.Note != nil {
		r.Note = strings.TrimSpace(*in.Note)
	}
	return nil
}

// oneOfPtr is oneOf for an optional value.
func oneOfPtr(what string, v *string, allowed []string) error {
	if v == nil {
		return nil
	}
	return oneOf(what, *v, allowed)
}

// ContextUnrelateIn removes a relation.
type ContextUnrelateIn struct {
	From   string `json:"from" arg:"from" jsonschema:"the context that declares the relation"`
	To     string `json:"to" arg:"to" jsonschema:"the context it relates to, as written"`
	DryRun bool   `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing"`
}

// ContextUnrelate removes a relation. Nothing refers to a relation, so it
// needs no --yes.
func ContextUnrelate() Op[ContextUnrelateIn, EditOut] {
	return Op[ContextUnrelateIn, EditOut]{
		Meta: Meta{Name: "context.unrelate", Path: []string{"context", "unrelate"}, Summary: "Remove a relation from one bounded context to another"},
		Run: func(ctx context.Context, d Deps, in ContextUnrelateIn) (Result[EditOut], error) {
			var c *model.Context
			to := strings.TrimSpace(in.To)
			e, err := edit(ctx, d, editOpts{dryRun: in.DryRun}, func(p *model.Project) error {
				var err error
				if c, err = findContext(p, in.From); err != nil {
					return err
				}
				r := model.RelationTo(c, to)
				if r == nil {
					return notFound(relLabel(c, to), "domainforge context show "+quote(c.Name))
				}
				return model.RemoveRelation(c, r)
			})
			if err != nil {
				return Result[EditOut]{}, err
			}
			return e.result(in.DryRun, ActionRemoved, relRef(c, to), nil, []string{"domainforge context show " + quote(c.Name)}), nil
		},
	}
}

// contextLike is the context named name, or one whose name maps to the same
// directory (Order_Line and OrderLine): adding either is adding it again.
func contextLike(p *model.Project, name string) *model.Context {
	for _, c := range p.Contexts {
		if c.Name == name || (model.Kebab(name) != "" && model.Kebab(c.Name) == model.Kebab(name)) {
			return c
		}
	}
	return nil
}

// objectLike is contextLike for an object of c.
func objectLike(c *model.Context, name string) *model.Object {
	for _, o := range c.Objects {
		if o.Name == name || (model.Kebab(name) != "" && model.Kebab(o.Name) == model.Kebab(name)) {
			return o
		}
	}
	return nil
}
