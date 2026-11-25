package model

import (
	"maps"
	"slices"
)

// DocumentName is the file name problems in an apply document are reported
// against (document:12).
const DocumentName = "document"

// Document is a model, whole or in part, as one YAML or JSON document: what
// export writes and apply reads. Its shapes are the project files' shapes,
// nested (contexts[].objects[]), with each element's meta URI in a meta:
// beside it so identity round-trips.
//
// Absent and present are different things. A nil list or pointer means the
// document does not mention it, and apply keeps what the project has; a
// present one, even empty ("description: ”", "enum: []", "required:
// false"), sets it. Export sets only what is non-empty, like the files.
type Document struct {
	Project *DocProject `json:"project,omitempty" jsonschema:"project settings; their presence marks the document as a whole model"`
	Meta    *DocMeta    `json:"meta,omitempty" jsonschema:"the project's meta URI"`
	// Imports is domainforge.yaml's imports: (absent keeps them; a present
	// list adds and updates by name, and keeps those it leaves out).
	Imports []*DocImport `json:"imports,omitempty" jsonschema:"the projects this one imports, read-only (name, path, namespace, pin)"`
	// The lists are written even when empty (export always sets them), so
	// a whole-model document says "no terms" rather than nothing.
	Glossary     []*DocTerm        `json:"glossary" jsonschema:"glossary terms"`
	Requirements []*DocRequirement `json:"requirements" jsonschema:"requirements"`
	Contexts     []*DocContext     `json:"contexts" jsonschema:"bounded contexts, each with its objects"`
	// Shard is the default shard for the document's new terms and
	// requirements (dir layout); Shards lists every shard of each dir
	// kind, as export writes it (apply reads and ignores it).
	Shard  *string    `json:"shard,omitempty" jsonschema:"the shard new terms and requirements go to (dir layout)"`
	Shards *DocShards `json:"shards,omitempty" jsonschema:"every shard of each dir-layout kind (informational)"`
	// shardsFault says what is wrong with a malformed shards: (apply
	// refuses it as model.bad_value rather than as a parse error: it is
	// informational, but must not hide a mistake).
	shardsFault string
}

// DocImport is one import of the project.
type DocImport struct {
	Name      string  `json:"name" jsonschema:"the qualifier: an identifier"`
	Path      *string `json:"path,omitempty" jsonschema:"the imported project's directory, relative to this one"`
	Namespace *string `json:"namespace,omitempty" jsonschema:"the imported project's namespace"`
	Pin       *string `json:"pin,omitempty" jsonschema:"the imported model's fingerprint (sha256:...); empty removes it"`
	line      int
}

// DocShards lists the shards of the dir-layout kinds.
type DocShards struct {
	Glossary     []string `json:"glossary,omitempty"`
	Requirements []string `json:"requirements,omitempty"`
}

// DocMeta is an element's identity in a document.
type DocMeta struct {
	URI string `json:"uri" jsonschema:"the element's meta URI; its fragment is the identity"`
}

// DocProject is the project: section.
type DocProject struct {
	Name             *string `json:"name,omitempty"`
	Namespace        *string `json:"namespace,omitempty"`
	SchemaorgVersion *string `json:"schemaorg_version,omitempty"`
}

// DocContext is a bounded context and its objects.
type DocContext struct {
	Name        string         `json:"name,omitempty"`
	Description *string        `json:"description,omitempty"`
	Sources     []Source       `json:"sources,omitempty"`
	Relations   []*DocRelation `json:"relations,omitempty"`
	Objects     []*DocObject   `json:"objects,omitempty"`
	Flows       []*DocFlow     `json:"flows,omitempty"`
	Meta        *DocMeta       `json:"meta,omitempty"`
	line        int
}

// DocRelation is one relation of a context. Relations have no identity;
// apply matches them by to:.
type DocRelation struct {
	To   string  `json:"to"`
	Kind *string `json:"kind,omitempty"`
	Role *string `json:"role,omitempty"`
	Note *string `json:"note,omitempty"`
	line int
}

// DocObject is an object and its fields.
type DocObject struct {
	Name         string        `json:"name,omitempty"`
	Kind         *string       `json:"kind,omitempty"`
	Aggregate    *string       `json:"aggregate,omitempty"`
	Description  *string       `json:"description,omitempty"`
	Schema       *string       `json:"schema,omitempty"`
	Requirements []string      `json:"requirements,omitempty"`
	Sources      []Source      `json:"sources,omitempty"`
	Fields       []*DocField   `json:"fields,omitempty"`
	Machines     []*DocMachine `json:"machines,omitempty"`
	Rules        []*DocRule    `json:"rules,omitempty"`
	Meta         *DocMeta      `json:"meta,omitempty"`
	line         int
}

// DocField is one field of an object.
type DocField struct {
	Name        string   `json:"name,omitempty"`
	Type        *string  `json:"type,omitempty"`
	Required    *bool    `json:"required,omitempty"`
	Identity    *bool    `json:"identity,omitempty"`
	Description *string  `json:"description,omitempty"`
	Schema      *string  `json:"schema,omitempty"`
	Custom      *bool    `json:"custom,omitempty"`
	Enum        []string `json:"enum,omitempty"`
	Min         *float64 `json:"min,omitempty"`
	Max         *float64 `json:"max,omitempty"`
	Scale       *int     `json:"scale,omitempty"`
	MinLength   *int     `json:"min_length,omitempty"`
	MaxLength   *int     `json:"max_length,omitempty"`
	Pattern     *string  `json:"pattern,omitempty"`
	Format      *string  `json:"format,omitempty"`
	Sources     []Source `json:"sources,omitempty"`
	Meta        *DocMeta `json:"meta,omitempty"`
	line        int
}

// DocTerm is a glossary term.
type DocTerm struct {
	Name       string   `json:"name,omitempty"`
	Definition *string  `json:"definition,omitempty"`
	Synonyms   []string `json:"synonyms,omitempty"`
	Forbidden  []string `json:"forbidden,omitempty"`
	Sources    []Source `json:"sources,omitempty"`
	Shard      *string  `json:"shard,omitempty"`
	Meta       *DocMeta `json:"meta,omitempty"`
	line       int
}

// DocRequirement is a requirement; its ID is its identity.
type DocRequirement struct {
	ID         string   `json:"id"`
	ExternalID *string  `json:"external_id,omitempty"`
	Title      *string  `json:"title,omitempty"`
	Status     *string  `json:"status,omitempty"`
	Body       *string  `json:"body,omitempty"`
	Acceptance []string `json:"acceptance,omitempty"`
	Sources    []Source `json:"sources,omitempty"`
	Shard      *string  `json:"shard,omitempty"`
	line       int
}

// Export returns the whole project as one document, with each element's
// current meta URI (elements without an identity yet have no meta:).
func Export(p *Project) *Document {
	doc := &Document{
		Project: &DocProject{
			Name:             opt(p.Name),
			Namespace:        opt(p.Namespace),
			SchemaorgVersion: opt(p.SchemaorgVersion),
		},
		Meta:         docMeta(p.ID, ProjectURI(p)),
		Imports:      exportImports(p),
		Glossary:     []*DocTerm{},
		Requirements: []*DocRequirement{},
		Contexts:     []*DocContext{},
	}
	for _, t := range p.Glossary {
		doc.Glossary = append(doc.Glossary, &DocTerm{
			Name: t.Name, Definition: opt(t.Definition),
			Synonyms: optList(t.Synonyms), Forbidden: optList(t.Forbidden), Sources: optSources(t.Sources),
			Meta: docMeta(t.ID, TermURI(p, t)),
		})
		if p.GlossaryInDir() {
			doc.Glossary[len(doc.Glossary)-1].Shard = opt(termShard(p, t))
		}
	}
	for _, q := range p.Requirements {
		doc.Requirements = append(doc.Requirements, &DocRequirement{
			ID: q.ID, ExternalID: opt(q.ExternalID), Title: opt(q.Title), Status: opt(q.Status), Body: opt(q.Body),
			Acceptance: optList(q.Acceptance), Sources: optSources(q.Sources),
		})
		if p.RequirementsInDir() {
			doc.Requirements[len(doc.Requirements)-1].Shard = opt(reqShard(p, q))
		}
	}
	if p.GlossaryInDir() || p.RequirementsInDir() {
		doc.Shards = &DocShards{}
		if p.GlossaryInDir() {
			doc.Shards.Glossary = ProjectShards(p, GlossaryDir)
		}
		if p.RequirementsInDir() {
			doc.Shards.Requirements = ProjectShards(p, RequirementsDir)
		}
	}
	for _, c := range p.Contexts {
		dc := &DocContext{Name: c.Name, Description: opt(c.Description), Sources: optSources(c.Sources), Meta: docMeta(c.ID, ContextURI(p, c))}
		for _, r := range c.Relations {
			dc.Relations = append(dc.Relations, &DocRelation{To: r.To, Kind: opt(r.Kind), Role: opt(r.Role), Note: opt(r.Note)})
		}
		for _, o := range c.Objects {
			do := &DocObject{
				Name: o.Name, Kind: opt(o.Kind), Aggregate: opt(o.Aggregate),
				Description: opt(o.Description), Schema: opt(o.Schema),
				Requirements: optList(o.Requirements), Sources: optSources(o.Sources), Meta: docMeta(o.ID, ObjectURI(p, c, o)),
			}
			for _, f := range o.Fields {
				do.Fields = append(do.Fields, &DocField{
					Name: f.Name, Type: opt(f.Type), Required: optTrue(f.Required), Identity: optTrue(f.Identity),
					Description: opt(f.Description), Schema: opt(f.Schema), Custom: optTrue(f.Custom),
					Enum: optList(f.Enum), Min: optCopy(f.Min), Max: optCopy(f.Max), Scale: optCopy(f.Scale), MinLength: optCopy(f.MinLength),
					MaxLength: optCopy(f.MaxLength), Pattern: opt(f.Pattern), Format: opt(f.Format),
					Sources: optSources(f.Sources), Meta: docMeta(f.ID, FieldURI(p, c, o, f)),
				})
			}
			do.Machines = exportMachines(p, c, o)
			do.Rules = exportRules(p, c, o)
			dc.Objects = append(dc.Objects, do)
		}
		dc.Flows = exportFlows(p, c)
		doc.Contexts = append(doc.Contexts, dc)
	}
	return doc
}

func opt(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func optTrue(b bool) *bool {
	if !b {
		return nil
	}
	return &b
}

func optStrMap(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}
	return maps.Clone(m)
}

func optPayload(m map[string]any) map[string]any {
	if len(m) == 0 {
		return nil
	}
	return clonePayloadMap(m)
}

func optList(s []string) []string {
	if len(s) == 0 {
		return nil
	}
	return slices.Clone(s)
}

func docMeta(id, uri string) *DocMeta {
	if !IsULID(id) {
		return nil
	}
	return &DocMeta{URI: uri}
}

func exportImports(p *Project) []*DocImport {
	var out []*DocImport
	for _, i := range p.Imports {
		out = append(out, &DocImport{Name: i.Name, Path: opt(i.Path), Namespace: opt(i.Namespace), Pin: opt(i.Pin)})
	}
	return out
}
