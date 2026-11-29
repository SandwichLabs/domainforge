package model

import (
	"bytes"
	"fmt"

	"go.yaml.in/yaml/v3"

	"github.com/SandwichLabs/domainforge/internal/contract"
)

// EncodeDocument writes doc as YAML in the project files' style: keys in
// the files' order, meta: last in each element, short string lists inline.
// The output is a valid apply document.
func EncodeDocument(doc *Document) ([]byte, error) {
	root := mapNode()
	if pr := doc.Project; pr != nil {
		m := mapNode()
		putOpt(m, "name", pr.Name)
		putOpt(m, "namespace", pr.Namespace)
		putOpt(m, "schemaorg_version", pr.SchemaorgVersion)
		put(root, "project", m)
	}
	putDocMeta(root, doc.Meta)
	if len(doc.Imports) > 0 {
		s := seqNode(false)
		for _, i := range doc.Imports {
			m := mapNode()
			putStr(m, "name", i.Name)
			putOpt(m, "path", i.Path)
			putOpt(m, "namespace", i.Namespace)
			putOpt(m, "pin", i.Pin)
			s.Content = append(s.Content, m)
		}
		put(root, "imports", s)
	}
	if doc.Glossary != nil {
		s := seqNode(len(doc.Glossary) == 0)
		for _, t := range doc.Glossary {
			m := mapNode()
			putStr(m, "name", t.Name)
			putOpt(m, "definition", t.Definition)
			putList(m, "synonyms", t.Synonyms, true)
			putList(m, "forbidden", t.Forbidden, true)
			putDocSources(m, t.Sources)
			putOpt(m, "shard", t.Shard)
			putDocMeta(m, t.Meta)
			s.Content = append(s.Content, m)
		}
		put(root, "glossary", s)
	}
	if doc.Requirements != nil {
		s := seqNode(len(doc.Requirements) == 0)
		for _, q := range doc.Requirements {
			m := mapNode()
			putStr(m, "id", q.ID)
			putOpt(m, "external_id", q.ExternalID)
			putOpt(m, "title", q.Title)
			putOpt(m, "status", q.Status)
			putOpt(m, "body", q.Body)
			putList(m, "acceptance", q.Acceptance, false)
			putDocSources(m, q.Sources)
			putOpt(m, "shard", q.Shard)
			s.Content = append(s.Content, m)
		}
		put(root, "requirements", s)
	}
	if doc.Contexts != nil {
		s := seqNode(len(doc.Contexts) == 0)
		for _, c := range doc.Contexts {
			s.Content = append(s.Content, encodeDocContext(c))
		}
		put(root, "contexts", s)
	}
	putOpt(root, "shard", doc.Shard)
	if sh := doc.Shards; sh != nil {
		m := mapNode()
		putList(m, "glossary", sh.Glossary, true)
		putList(m, "requirements", sh.Requirements, true)
		put(root, "shards", m)
	}
	return encode(root)
}

func encodeDocContext(c *DocContext) *yaml.Node {
	m := mapNode()
	putStr(m, "name", c.Name)
	putOpt(m, "description", c.Description)
	putDocSources(m, c.Sources)
	if c.Relations != nil {
		rels := seqNode(len(c.Relations) == 0)
		for _, r := range c.Relations {
			rm := mapNode()
			putStr(rm, "to", r.To)
			putOpt(rm, "kind", r.Kind)
			putOpt(rm, "role", r.Role)
			putOpt(rm, "note", r.Note)
			rels.Content = append(rels.Content, rm)
		}
		put(m, "relations", rels)
	}
	if c.Objects != nil {
		objs := seqNode(len(c.Objects) == 0)
		for _, o := range c.Objects {
			objs.Content = append(objs.Content, encodeDocObject(o))
		}
		put(m, "objects", objs)
	}
	encodeDocFlows(m, c.Flows)
	putDocMeta(m, c.Meta)
	return m
}

func encodeDocObject(o *DocObject) *yaml.Node {
	m := mapNode()
	putStr(m, "name", o.Name)
	putOpt(m, "kind", o.Kind)
	putOpt(m, "aggregate", o.Aggregate)
	putOpt(m, "description", o.Description)
	putOpt(m, "schema", o.Schema)
	putList(m, "requirements", o.Requirements, true)
	putDocSources(m, o.Sources)
	if o.Fields != nil {
		fields := seqNode(len(o.Fields) == 0)
		for _, f := range o.Fields {
			fm := mapNode()
			putStr(fm, "name", f.Name)
			putOpt(fm, "type", f.Type)
			putOptBool(fm, "required", f.Required)
			putOptBool(fm, "identity", f.Identity)
			putOpt(fm, "description", f.Description)
			putOpt(fm, "schema", f.Schema)
			putOptBool(fm, "custom", f.Custom)
			putList(fm, "enum", f.Enum, true)
			putNumber(fm, "min", f.Min)
			putNumber(fm, "max", f.Max)
			putCount(fm, "scale", f.Scale)
			putCount(fm, "min_length", f.MinLength)
			putCount(fm, "max_length", f.MaxLength)
			putOpt(fm, "pattern", f.Pattern)
			putOpt(fm, "format", f.Format)
			putDocSources(fm, f.Sources)
			putDocMeta(fm, f.Meta)
			fields.Content = append(fields.Content, fm)
		}
		put(m, "fields", fields)
	}
	encodeDocMachines(m, o.Machines)
	encodeDocRules(m, o.Rules)
	putDocMeta(m, o.Meta)
	return m
}

func putOpt(m *yaml.Node, key string, v *string) {
	if v != nil {
		put(m, key, strNode(*v))
	}
}

// putDocStrMap writes a present mapping of strings, keys sorted (an
// empty one too: it clears).
func putDocStrMap(m *yaml.Node, key string, vs map[string]string) {
	if vs == nil {
		return
	}
	if len(vs) == 0 {
		n := mapNode()
		n.Style = yaml.FlowStyle
		put(m, key, n)
		return
	}
	putStrMap(m, key, vs)
}

func putOptBool(m *yaml.Node, key string, v *bool) {
	if v != nil {
		put(m, key, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: fmt.Sprint(*v)})
	}
}

// putList writes a present list, empty or not.
func putList(m *yaml.Node, key string, vs []string, flow bool) {
	if vs == nil {
		return
	}
	s := seqNode(flow || len(vs) == 0)
	for _, v := range vs {
		s.Content = append(s.Content, strNode(v))
	}
	put(m, key, s)
}

func putDocMeta(m *yaml.Node, meta *DocMeta) {
	if meta == nil {
		return
	}
	mm := mapNode()
	put(mm, "uri", strNode(meta.URI))
	put(m, "meta", mm)
}

// ParseDocument reads an apply document, YAML or JSON. A document whose
// first character is '{' is read as JSON (encoding/json, so every JSON
// escape works); anything else as YAML. A null value is the same as an
// absent key. It is as strict as Load: an unknown key, a repeated key or a value
// of the wrong shape is a model.parse_error at document:line, and all of
// them come back together as one *contract.Error (exit 1).
func ParseDocument(data []byte) (*Document, error) {
	var probs []contract.Problem
	d := decoder{file: DocumentName, probs: &probs}
	var root *yaml.Node
	if t := bytes.TrimLeft(data, " \t\r\n\ufeff"); len(t) > 0 && t[0] == '{' {
		// JSON first; a YAML flow mapping ({contexts: [...]}) also starts
		// with '{', so a document that is not valid JSON is read as YAML.
		var jsonProbs []contract.Problem
		root = decoder{file: DocumentName, probs: &jsonProbs}.parseJSON(data)
		if len(jsonProbs) > 0 {
			var yamlProbs []contract.Problem
			root = decoder{file: DocumentName, probs: &yamlProbs}.parse(data)
			if len(yamlProbs) > 0 { // neither: report it as the JSON it looks like
				probs = append(probs, jsonProbs...)
			}
		}
	} else {
		root = d.parse(data)
	}
	doc := &Document{}
	if root != nil {
		top := d.docMapping(root, "the document", "project", "meta", "imports", "glossary", "requirements", "contexts", "shard", "shards")
		doc.Shard = d.optStr(top["shard"], "shard")
		if n := top["shards"]; n != nil {
			doc.Shards, doc.shardsFault = readDocShards(n)
		}
		if n := top["project"]; n != nil {
			v := d.docMapping(n, "project", "name", "namespace", "schemaorg_version")
			doc.Project = &DocProject{
				Name:             d.optStr(v["name"], "project.name"),
				Namespace:        d.optStr(v["namespace"], "project.namespace"),
				SchemaorgVersion: d.optStr(v["schemaorg_version"], "project.schemaorg_version"),
			}
		}
		doc.Meta = d.docMeta(top["meta"])
		doc.Imports = d.docImports(top["imports"])
		if n := top["glossary"]; n != nil {
			doc.Glossary = []*DocTerm{}
			for _, tn := range d.seq(n, "glossary") {
				v := d.docMapping(tn, "a term", "name", "definition", "synonyms", "forbidden", "sources", "shard", "meta")
				doc.Glossary = append(doc.Glossary, &DocTerm{
					Name: d.str(v["name"], "term name"), Definition: d.optStr(v["definition"], "definition"),
					Synonyms: d.optStrs(v["synonyms"], "synonyms"), Forbidden: d.optStrs(v["forbidden"], "forbidden"),
					Sources: d.docSources(v["sources"]), Shard: d.optStr(v["shard"], "shard"),
					Meta: d.docMeta(v["meta"]), line: tn.Line,
				})
			}
		}
		if n := top["requirements"]; n != nil {
			doc.Requirements = []*DocRequirement{}
			for _, qn := range d.seq(n, "requirements") {
				v := d.docMapping(qn, "a requirement", "id", "external_id", "title", "status", "body", "acceptance", "sources", "shard")
				doc.Requirements = append(doc.Requirements, &DocRequirement{
					ID: d.str(v["id"], "id"), ExternalID: d.optStr(v["external_id"], "external_id"), Title: d.optStr(v["title"], "title"),
					Status: d.optStr(v["status"], "status"), Body: d.optStr(v["body"], "body"),
					Acceptance: d.optStrs(v["acceptance"], "acceptance"), Sources: d.docSources(v["sources"]),
					Shard: d.optStr(v["shard"], "shard"), line: qn.Line,
				})
			}
		}
		if n := top["contexts"]; n != nil {
			doc.Contexts = []*DocContext{}
			for _, cn := range d.seq(n, "contexts") {
				doc.Contexts = append(doc.Contexts, d.docContext(cn))
			}
		}
	}
	if len(probs) > 0 {
		return nil, contract.Problems(contract.ExitInvalid, capProblems(probs))
	}
	return doc, nil
}

func (d decoder) docContext(n *yaml.Node) *DocContext {
	v := d.docMapping(n, "a context", "name", "description", "sources", "relations", "objects", "flows", "meta")
	c := &DocContext{
		Name: d.str(v["name"], "context name"), Description: d.optStr(v["description"], "description"),
		Sources: d.docSources(v["sources"]),
		Meta:    d.docMeta(v["meta"]), line: n.Line,
	}
	if rn := v["relations"]; rn != nil {
		c.Relations = []*DocRelation{}
		for _, r := range d.seq(rn, "relations") {
			rv := d.docMapping(r, "a relation", "to", "kind", "role", "note")
			c.Relations = append(c.Relations, &DocRelation{
				To: d.str(rv["to"], "to"), Kind: d.optStr(rv["kind"], "kind"),
				Role: d.optStr(rv["role"], "role"), Note: d.optStr(rv["note"], "note"), line: r.Line,
			})
		}
	}
	if on := v["objects"]; on != nil {
		c.Objects = []*DocObject{}
		for _, o := range d.seq(on, "objects") {
			c.Objects = append(c.Objects, d.docObject(o))
		}
	}
	c.Flows = d.docFlows(v["flows"])
	return c
}

func (d decoder) docObject(n *yaml.Node) *DocObject {
	v := d.docMapping(n, "an object", "name", "kind", "aggregate", "description", "schema", "requirements", "sources", "fields", "machines", "rules", "meta")
	o := &DocObject{
		Sources: d.docSources(v["sources"]),
		Name:    d.str(v["name"], "object name"), Kind: d.optStr(v["kind"], "kind"),
		Aggregate: d.optStr(v["aggregate"], "aggregate"), Description: d.optStr(v["description"], "description"),
		Schema: d.optStr(v["schema"], "schema"), Requirements: d.optStrs(v["requirements"], "requirements"),
		Meta: d.docMeta(v["meta"]), line: n.Line,
	}
	if fn := v["fields"]; fn != nil {
		o.Fields = []*DocField{}
		for _, f := range d.seq(fn, "fields") {
			fv := d.docMapping(f, "a field", append(fieldKeys(), "meta")...)
			o.Fields = append(o.Fields, &DocField{
				Name: d.str(fv["name"], "field name"), Type: d.optStr(fv["type"], "type"),
				Required: d.optBool(fv["required"], "required"), Identity: d.optBool(fv["identity"], "identity"),
				Description: d.optStr(fv["description"], "description"), Schema: d.optStr(fv["schema"], "schema"),
				Custom: d.optBool(fv["custom"], "custom"), Enum: d.optEnum(fv["enum"], d.str(fv["name"], "field name")),
				Min: d.optNumber(fv["min"], "min"), Max: d.optNumber(fv["max"], "max"),
				Scale:     d.optCount(fv["scale"], "scale"),
				MinLength: d.optCount(fv["min_length"], "min_length"), MaxLength: d.optCount(fv["max_length"], "max_length"),
				Pattern: d.optStr(fv["pattern"], "pattern"), Format: d.optStr(fv["format"], "format"),
				Sources: d.docSources(fv["sources"]), Meta: d.docMeta(fv["meta"]), line: f.Line,
			})
		}
	}
	o.Machines = d.docMachines(v["machines"])
	o.Rules = d.docRules(v["rules"])
	return o
}

// docMapping is mapping for apply documents: a null value is the same as
// an absent key, so "description:" or "fields: null" leaves the project's
// value alone.
func (d decoder) docMapping(n *yaml.Node, what string, allowed ...string) map[string]*yaml.Node {
	m := d.mapping(n, what, allowed...)
	for k, v := range m {
		if isNull(deref(v)) {
			delete(m, k)
		}
	}
	return m
}

func (d decoder) optStr(n *yaml.Node, what string) *string {
	if n == nil {
		return nil
	}
	s := d.str(n, what)
	return &s
}

func (d decoder) optBool(n *yaml.Node, what string) *bool {
	if n == nil {
		return nil
	}
	b := d.boolean(n, what)
	return &b
}

// optStrMap reads a mapping of strings (effects): nil when the key is
// absent or null, non-nil (perhaps empty) when present; a null value is a
// key left out.
func (d decoder) optStrMap(n *yaml.Node, what string) map[string]string {
	if n == nil {
		return nil
	}
	vals := d.docMapping(n, what)
	out := make(map[string]string, len(vals))
	for k, v := range vals {
		out[k] = d.str(v, what+"."+k)
	}
	return out
}

// optPayloadMap reads a payload mapping (with): nil when absent or null,
// non-nil when present; a null value at the top is a key left out.
func (d decoder) optPayloadMap(n *yaml.Node, what string) map[string]any {
	if n == nil || isNull(deref(n)) {
		return nil
	}
	m := d.payloadMap(n, what)
	if m == nil {
		return map[string]any{}
	}
	for k, v := range m {
		if v == nil {
			delete(m, k)
		}
	}
	return m
}

// optStrs is nil when the key is absent and non-nil (perhaps empty) when it
// is present.
func (d decoder) optStrs(n *yaml.Node, what string) []string {
	if n == nil {
		return nil
	}
	out := []string{}
	for i, c := range d.seq(n, what) {
		out = append(out, d.item(c, what, i, false))
	}
	return out
}

// optEnum is optStrs for a field's enum (a bool is refused too).
func (d decoder) optEnum(n *yaml.Node, field string) []string {
	if n == nil {
		return nil
	}
	what := "the enum of " + field
	out := []string{}
	for i, c := range d.seq(n, what) {
		out = append(out, d.item(c, what, i, true))
	}
	return out
}

func (d decoder) docMeta(n *yaml.Node) *DocMeta {
	if n == nil {
		return nil
	}
	v := d.docMapping(n, "meta", "uri")
	return &DocMeta{URI: d.str(v["uri"], "meta.uri")}
}

// docImports reads a document's imports:.
func (d decoder) docImports(n *yaml.Node) []*DocImport {
	var out []*DocImport
	for _, in := range d.seq(n, "imports") {
		v := d.docMapping(in, "an import", "name", "path", "namespace", "pin")
		out = append(out, &DocImport{
			Name: d.str(v["name"], "import name"), Path: d.optStr(v["path"], "import path"),
			Namespace: d.optStr(v["namespace"], "import namespace"), Pin: d.optStr(v["pin"], "import pin"), line: in.Line,
		})
	}
	return out
}
