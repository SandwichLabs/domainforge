package gen

import (
	"maps"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/model"
)

// JSONSchemaDialect is the dialect every generated schema declares.
const JSONSchemaDialect = "https://json-schema.org/draft/2020-12/schema"

// genJSONSchema writes one JSON Schema 2020-12 file per object (services
// aside): <output>/<Name>.json, whose $id is base_uri followed by that file
// name, so a reference to another object is its file name.
func genJSONSchema(g *generator, cfg *Config) []*File {
	// An imported object is inlined in each file that embeds it, under
	// $defs (its closure too), with this project's settings.
	var defs []*model.Object
	inDefs := map[*model.Object]bool{}
	opt := optsOf(cfg, func(o *model.Object) string {
		if g.r.ImportOf(o) != nil {
			if !inDefs[o] {
				inDefs[o] = true
				defs = append(defs, o)
			}
			return "#/$defs/" + g.names[o]
		}
		return g.names[o] + ".json"
	})
	base := cfg.Get("base_uri")
	var out []*File
	for _, x := range g.objects {
		name := g.names[x.o] + ".json"
		defs, inDefs = nil, map[*model.Object]bool{}
		body := g.objectSchema(x.c, x.o, opt, shape{kind: shapeRead})
		var defsNode *Node
		for i := 0; i < len(defs); i++ {
			if defsNode == nil {
				defsNode = obj(nil)
			}
			o := defs[i]
			defsNode.set(g.names[o], g.objectSchema(g.r.ContextOf(o), o, opt, shape{kind: shapeRead}))
		}
		root := obj(body.src).
			set("$schema", str(JSONSchemaDialect).from(g.src.project)).
			set("$id", str(base+name)).
			set("$comment", str(header(g.p, cfg.Target.Name)).from(g.src.project))
		for i, k := range body.keys {
			root.set(k, body.vals[i])
		}
		if defsNode != nil {
			root.set("$defs", defsNode)
		}
		out = append(out, g.file(cfg.Output+"/"+name, cfg.Target.Name, renderJSON(root, g.src.project)))
	}
	return out
}

// defaultConfig is target t's configuration with every setting at its
// default for p (the eval target's schemas.json: the jsonschema target's
// defaults whatever gen.jsonschema sets).
func defaultConfig(t *Target, p *model.Project) *Config {
	cfg := &Config{Target: t, Output: t.DefaultOutput, values: map[string]string{}}
	for _, s := range t.Settings {
		cfg.values[s.Key] = s.Default(p)
	}
	return cfg
}

// jsonSchemas is the eval target's ts/schemas.json (json_schema: true;
// docs/generation.md, Standard Schema): one JSON Schema 2020-12 document
// whose $defs hold, keyed by the bundle's object names, the schema the
// jsonschema target writes for every object it writes one for and every
// imported object they embed, with that target's default settings;
// another object is referred to as #/$defs/<name>, so the document is
// whole. Each object is written once, so the size is linear in the
// model's. The jsonschema target's findings are its own: this adds none.
func (b *evalBuild) jsonSchemas() *File {
	g := b.g
	findings, seen := len(g.findings), maps.Clone(g.seen)
	defer func() { g.findings, g.seen = g.findings[:findings], seen }()
	var queue []*model.Object
	queued := map[*model.Object]bool{}
	add := func(o *model.Object) {
		if !queued[o] {
			queued[o] = true
			queue = append(queue, o)
		}
	}
	key := func(o *model.Object) string { return g.r.ExprName(o) }
	opt := optsOf(defaultConfig(TargetNamed(TargetJSONSchema), g.p), func(o *model.Object) string {
		add(o)
		return "#/$defs/" + jsonPointerEscape(key(o))
	})
	for _, x := range g.objects {
		add(x.o)
	}
	for _, o := range g.imported {
		add(o)
	}
	// Appended, not set: set's duplicate check is a scan, and written
	// keeps the keys unique (a model that does not validate: the first
	// object of a name wins).
	defs := obj(nil)
	written := map[string]bool{}
	for i := 0; i < len(queue); i++ { // a reference may queue an object, written after
		o := queue[i]
		if k := key(o); !written[k] {
			written[k] = true
			defs.keys = append(defs.keys, k)
			defs.vals = append(defs.vals, g.objectSchema(g.r.ContextOf(o), o, opt, shape{kind: shapeRead}))
		}
	}
	root := obj(g.src.project).
		set("$schema", str(JSONSchemaDialect)).
		set("$comment", str(header(g.p, TargetEval))).
		set("$defs", defs)
	return g.file(b.cfg.Output+"/ts/schemas.json", TargetEval, renderJSON(root, g.src.project))
}

// jsonPointerEscape is s as one JSON Pointer token (RFC 6901: ~ is ~0, / is ~1).
func jsonPointerEscape(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "~", "~0"), "/", "~1")
}
