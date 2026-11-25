package gen

import (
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
