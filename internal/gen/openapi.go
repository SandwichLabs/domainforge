package gen

import (
	"fmt"
	"path"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// genOpenAPI writes one OpenAPI 3.1 document: every object's schema under
// components.schemas (the JSON Schema mapping, refs as
// #/components/schemas/Name), and paths for every aggregate root: its
// collection (list, create), its item (get, replace, patch, delete) and its
// lifecycle transitions (settings: transitions). Errors are RFC 9457
// problem details. Events get schemas, not paths (AsyncAPI, later).
func genOpenAPI(g *generator, cfg *Config) []*File {
	o := &openapi{g: g, cfg: cfg, used: map[string]bool{}}
	o.opt = optsOf(cfg, func(ob *model.Object) string { return "#/components/schemas/" + g.names[ob] })
	for _, x := range g.objects {
		o.used[g.names[x.o]] = true
	}
	o.problem = o.helper("Problem")
	ps := g.src.project
	doc := obj(ps).set("openapi", str(cfg.Get("version")))
	asJSON := path.Ext(cfg.Output) == ".json"
	if asJSON {
		doc.set("x-generated-by", str(header(g.p, cfg.Target.Name)))
	}
	doc.set("info", obj(nil).
		set("title", str(g.p.Name)).
		set("version", str(cfg.Get("api_version"))).
		set("description", str("The "+g.p.Name+" API, generated from its DomainForge model ("+model.URIScheme+g.p.Namespace+").")))
	doc.set("servers", list(nil, obj(nil).set("url", str(cfg.Get("server")))))
	o.roots()
	tags := list(nil)
	paths := obj(nil)
	tagged := map[*model.Context]bool{}
	for _, r := range o.aggs {
		if !tagged[r.c] {
			tagged[r.c] = true
			t := obj(g.src.context(r.c)).set("name", str(r.c.Name))
			if r.c.Description != "" {
				t.set("description", str(r.c.Description))
			}
			tags.add(t)
		}
		o.paths(paths, r)
	}
	if !tags.empty() {
		doc.set("tags", tags)
	}
	doc.set("paths", paths)
	doc.set("components", o.components())
	r := renderYAML(doc, ps)
	if asJSON {
		r = renderJSON(doc, ps)
	} else {
		r = withComment(r, ps, header(g.p, cfg.Target.Name))
	}
	return []*File{g.file(cfg.Output, cfg.Target.Name, r)}
}

type openapi struct {
	g       *generator
	cfg     *Config
	opt     schemaOpts
	used    map[string]bool // schema names taken
	problem string          // the Problem schema's name
	aggs    []*root
}

// root is an aggregate root and the names its paths and operations use.
type root struct {
	c      *model.Context
	o      *model.Object
	name   string // schema name: Order
	plural string // Orders
	path   string // /orders
	page   string // OrderPage
	patch  string // OrderPatch
}

// helper reserves a schema name for a generated helper schema, avoiding
// the objects' names.
func (o *openapi) helper(base string) string {
	name := base
	for i := 2; o.used[name]; i++ {
		name = fmt.Sprintf("%s%d", base, i)
	}
	o.used[name] = true
	return name
}

// roots names every aggregate root's paths. Collections are the plural of
// the name in the path style; when two contexts would share one, both get
// their context as a first segment.
func (o *openapi) roots() {
	count := map[string]int{}
	for _, x := range o.g.objects {
		if x.o.Kind != model.KindAggregate {
			continue
		}
		name := o.g.names[x.o]
		r := &root{c: x.c, o: x.o, name: name, plural: plural(name), path: "/" + o.segment(plural(x.o.Name))}
		o.aggs = append(o.aggs, r)
		count[r.path]++
	}
	for _, r := range o.aggs {
		if count[r.path] > 1 {
			r.path = "/" + o.segment(r.c.Name) + r.path
		}
		r.page = o.helper(r.name + "Page")
		r.patch = o.helper(r.name + "Patch")
	}
}

// segment writes a name as a path segment: OrderLines is order-lines
// (kebab) or order_lines (snake).
func (o *openapi) segment(name string) string {
	k := model.Kebab(name)
	if o.cfg.Get("path_style") == "snake" {
		return strings.ReplaceAll(k, "-", "_")
	}
	return k
}

func ref(target string) *Node { return obj(nil).set("$ref", str(target)) }

func (o *openapi) schemaRef(name string) *Node { return ref("#/components/schemas/" + name) }

func (o *openapi) jsonBody(name string) *Node {
	return obj(nil).set("application/json", obj(nil).set("schema", o.schemaRef(name)))
}

func (o *openapi) response(desc, schema string) *Node {
	r := obj(nil).set("description", str(desc))
	if schema != "" {
		r.set("content", o.jsonBody(schema))
	}
	return r
}

func errRef(name string) *Node { return ref("#/components/responses/" + name) }

// paths adds r's collection, item and transition paths.
func (o *openapi) paths(paths *Node, r *root) {
	g := o.g
	osrc := g.src.object(r.c, r.o)
	tags := strs(r.c.Name)
	lower := lowerFirst(r.name)
	article := articleFor(r.o.Name)
	actions := o.cfg.Get("transitions") == "actions"
	trs := o.transitions(r)

	listParams := list(nil)
	if o.cfg.Get("pagination") == "offset" {
		listParams.add(ref("#/components/parameters/Offset"))
	} else {
		listParams.add(ref("#/components/parameters/Cursor"))
	}
	listParams.add(ref("#/components/parameters/Limit"))
	coll := obj(osrc).
		set("get", obj(nil).
			set("operationId", str("list"+r.plural)).
			set("summary", str("List "+lowerWords(r.plural))).
			set("tags", tags).
			set("parameters", listParams).
			set("responses", obj(nil).
				set("200", o.response("A page of "+lowerWords(r.plural)+".", r.page)).
				set("400", errRef("BadRequest")))).
		set("post", obj(nil).
			set("operationId", str("create"+r.name)).
			set("summary", str("Create "+article+" "+lowerWords(r.name))).
			set("tags", tags).
			set("requestBody", obj(nil).set("required", boolean(true)).set("content", o.jsonBody(r.name))).
			set("responses", obj(nil).
				set("201", o.response("The new "+lowerWords(r.name)+".", r.name)).
				set("400", errRef("BadRequest")).
				set("409", errRef("Conflict"))))
	paths.set(r.path, coll)

	idParam := list(nil, o.idParameter(r))
	lifecycleNote := ""
	if actions && len(trs) > 0 {
		lifecycleNote = " The lifecycle field changes only through its event operations (POST " + r.path + "/{id}/…)."
	}
	patch := obj(nil).
		set("operationId", str("update"+r.name)).
		set("summary", str("Change some fields of "+article+" "+lowerWords(r.name))).
		set("tags", tags)
	if lifecycleNote != "" {
		patch.set("description", str(strings.TrimSpace(lifecycleNote)))
	}
	if !actions && len(trs) > 0 {
		patch.set("description", str("Changing the lifecycle field fires a transition; any other change of it is a 409. Allowed: "+transitionList(r, trs)+"."))
		patch.set("x-domainforge-transitions", o.transitionsExtension(r, flatten(trs)))
	}
	patch.set("requestBody", obj(nil).set("required", boolean(true)).
		set("content", obj(nil).set("application/merge-patch+json", obj(nil).set("schema", o.schemaRef(r.patch)))))
	patchResp := obj(nil).
		set("200", o.response("The "+lowerWords(r.name)+", changed.", r.name)).
		set("400", errRef("BadRequest")).
		set("404", errRef("NotFound"))
	if !actions && len(trs) > 0 {
		patchResp.set("409", errRef("Conflict"))
	}
	patch.set("responses", patchResp)
	replace := obj(nil).
		set("operationId", str("replace"+r.name)).
		set("summary", str("Replace "+article+" "+lowerWords(r.name))).
		set("tags", tags)
	if lifecycleNote != "" {
		replace.set("description", str(strings.TrimSpace(lifecycleNote)))
	}
	replace.set("requestBody", obj(nil).set("required", boolean(true)).set("content", o.jsonBody(r.name))).
		set("responses", obj(nil).
			set("200", o.response("The "+lowerWords(r.name)+", replaced.", r.name)).
			set("400", errRef("BadRequest")).
			set("404", errRef("NotFound")))
	item := obj(osrc).
		set("parameters", idParam).
		set("get", obj(nil).
			set("operationId", str("get"+r.name)).
			set("summary", str("Get "+article+" "+lowerWords(r.name))).
			set("tags", tags).
			set("responses", obj(nil).
				set("200", o.response("The "+lowerWords(r.name)+".", r.name)).
				set("404", errRef("NotFound")))).
		set("put", replace).
		set("patch", patch).
		set("delete", obj(nil).
			set("operationId", str("delete"+r.name)).
			set("summary", str("Delete "+article+" "+lowerWords(r.name))).
			set("tags", tags).
			set("responses", obj(nil).
				set("204", obj(nil).set("description", str("Deleted."))).
				set("404", errRef("NotFound"))))
	paths.set(r.path+"/{id}", item)

	if !actions {
		return
	}
	for _, ev := range trs {
		desc := "Records the event " + ev.label + " on " + article + " " + lowerWords(r.name) + ", which fires its lifecycle: " +
			transitionList(r, []*eventTransitions{ev}) + ". From any other state, or when no guard holds, it is a 409."
		required := false
		for _, f := range ev.o.Fields {
			required = required || f.Required
		}
		op := obj(nil).
			set("operationId", str(lower+ev.action)).
			set("summary", str(ev.label+" ("+lowerWords(r.name)+")")).
			set("description", str(desc)).
			set("tags", tags).
			set("requestBody", obj(nil).set("required", boolean(required)).set("content", o.jsonBody(g.names[ev.o]))).
			set("responses", obj(nil).
				set("200", o.response("The "+lowerWords(r.name)+", in its new state.", r.name)).
				set("400", errRef("BadRequest")).
				set("404", errRef("NotFound")).
				set("409", errRef("Conflict"))).
			set("x-domainforge-transitions", o.transitionsExtension(r, ev.ts))
		// The operation exists because of the lifecycle: it traces to the
		// machine, and each transition it fires to that transition.
		paths.set(r.path+"/{id}/"+o.segment(ev.action), obj(g.src.machine(r.c, r.o, ev.ts[0].m)).
			set("parameters", list(nil, o.idParameter(r))).
			set("post", op))
	}
}

// idParameter is the {id} path parameter of r's item paths.
func (o *openapi) idParameter(r *root) *Node {
	src := o.g.src.object(r.c, r.o)
	if f := identityField(r.o); f != nil {
		src = o.g.src.field(r.c, r.o, f)
	}
	schema := obj(nil)
	o.g.identity(schema, r.c, r.o, o.opt, src)
	return obj(src).
		set("name", str("id")).
		set("in", str("path")).
		set("required", boolean(true)).
		set("description", str("The "+lowerWords(r.o.Name)+"'s identity.")).
		set("schema", schema)
}

// eventTransitions are the transitions of r's machines one event fires,
// with the operation name the event gets.
type eventTransitions struct {
	c      *model.Context
	o      *model.Object // the event object
	label  string        // as written in the transitions
	action string        // OrderCancelled on Order is Cancelled
	ts     []machineTransition
}

type machineTransition struct {
	m *model.Machine
	t *model.Transition
}

// transitions groups r's transitions by event, in the order events first
// appear. A transition whose event names no object gets no operation.
func (o *openapi) transitions(r *root) []*eventTransitions {
	g := o.g
	var out []*eventTransitions
	byEvent := map[*model.Object]*eventTransitions{}
	for _, m := range r.o.Machines {
		for _, t := range m.Transitions {
			ev := g.r.Object(r.o, t.Event)
			if ev == nil || g.names[ev] == "" {
				g.find(CodeUnknownEvent, contract.SeverityWarning, g.src.transition(r.c, r.o, m, t),
					fmt.Sprintf("the transition %s names the event %q, which is no object; it gets no operation", t.Key(), t.Event))
				continue
			}
			et := byEvent[ev]
			if et == nil {
				et = &eventTransitions{c: g.r.ContextOf(ev), o: ev, label: t.Event}
				byEvent[ev] = et
				out = append(out, et)
			}
			et.ts = append(et.ts, machineTransition{m, t})
		}
	}
	// The operation is named by the event, less the object's own name
	// when it starts with it (OrderCancelled on Order: cancelled), unless
	// that leaves nothing or two events one name.
	seen := map[string]int{}
	for _, et := range out {
		et.action = strings.TrimPrefix(et.o.Name, r.o.Name)
		if et.action == "" || !(et.action[0] >= 'A' && et.action[0] <= 'Z') {
			et.action = et.o.Name
		}
		seen[et.action]++
	}
	for _, et := range out {
		if seen[et.action] > 1 {
			et.action = et.o.Name
		}
	}
	return out
}

func flatten(ets []*eventTransitions) []machineTransition {
	var out []machineTransition
	for _, et := range ets {
		out = append(out, et.ts...)
	}
	return out
}

// transitionList writes transitions for people: Placed → Paid on
// PaymentReceived (when event.amount == total).
func transitionList(r *root, ets []*eventTransitions) string {
	var parts []string
	for _, et := range ets {
		for _, mt := range et.ts {
			s := mt.t.From + " → " + mt.t.To
			if len(ets) > 1 {
				s += " on " + mt.t.Event
			}
			if mt.t.Guard != "" {
				s += " when " + mt.t.Guard
			}
			if len(r.o.Machines) > 1 {
				s = mt.m.Name + ": " + s
			}
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, "; ")
}

// transitionsExtension is x-domainforge-transitions: what an operation can
// fire, as status field values.
func (o *openapi) transitionsExtension(r *root, ts []machineTransition) *Node {
	out := list(nil)
	for _, mt := range ts {
		f := model.FieldNamed(r.o, mt.m.Field)
		n := obj(o.g.src.transition(r.c, r.o, mt.m, mt.t)).
			set("machine", str(mt.m.Name)).
			set("field", str(mt.m.Field)).
			set("from", str(StateValue(f, mt.t.From))).
			set("to", str(StateValue(f, mt.t.To))).
			set("event", str(mt.t.Event))
		if mt.t.Guard != "" {
			n.set("guard", str(mt.t.Guard))
		}
		out.add(n)
	}
	return out
}

// components are the schemas (objects first, in model order, then each
// root's page and patch, then Problem), the list parameters and the error
// responses.
func (o *openapi) components() *Node {
	g := o.g
	ps := g.src.project
	schemas := obj(nil)
	for _, x := range g.objects {
		schemas.set(g.names[x.o], g.objectSchema(x.c, x.o, o.opt, false))
	}
	offset := o.cfg.Get("pagination") == "offset"
	for _, r := range o.aggs {
		osrc := g.src.object(r.c, r.o)
		props := obj(nil).set("items", obj(nil).set("type", str("array")).set("items", o.schemaRef(r.name)))
		required := []string{"items"}
		if offset {
			props.set("total", obj(nil).set("description", str("How many there are in all.")).set("type", str("integer")).set("minimum", integer(0)))
			props.set("offset", obj(nil).set("description", str("Where this page starts.")).set("type", str("integer")).set("minimum", integer(0)))
			props.set("limit", obj(nil).set("description", str("The page size asked for.")).set("type", str("integer")).set("minimum", integer(1)))
			required = append(required, "total")
		} else {
			props.set("next_cursor", obj(nil).
				set("description", str("Pass it as cursor for the next page; absent on the last page.")).
				set("type", str("string")))
		}
		schemas.set(r.page, obj(osrc).
			set("title", str(r.page)).
			set("description", str("A page of "+lowerWords(r.plural)+".")).
			set("type", str("object")).
			set("properties", props).
			set("required", strs(required...)).
			set("additionalProperties", boolean(false)))
		schemas.set(r.patch, g.objectSchema(r.c, r.o, o.opt, true).set("title", str(r.patch)))
	}
	schemas.set(o.problem, obj(ps).
		set("title", str(o.problem)).
		set("description", str("Problem details (RFC 9457). Members beyond these may carry more about the problem.")).
		set("type", str("object")).
		set("properties", obj(nil).
			set("type", obj(nil).set("description", str("A URI reference that identifies the problem type.")).
				set("type", str("string")).set("format", str("uri-reference")).set("default", str("about:blank"))).
			set("title", obj(nil).set("description", str("A short summary of the problem type.")).set("type", str("string"))).
			set("status", obj(nil).set("description", str("The HTTP status code.")).
				set("type", str("integer")).set("minimum", integer(100)).set("maximum", integer(599))).
			set("detail", obj(nil).set("description", str("What happened, for this occurrence.")).set("type", str("string"))).
			set("instance", obj(nil).set("description", str("A URI reference that identifies this occurrence.")).
				set("type", str("string")).set("format", str("uri-reference")))))

	params := obj(ps)
	if offset {
		params.set("Offset", obj(nil).set("name", str("offset")).set("in", str("query")).
			set("description", str("How many items to skip.")).
			set("schema", obj(nil).set("type", str("integer")).set("minimum", integer(0)).set("default", integer(0))))
	} else {
		params.set("Cursor", obj(nil).set("name", str("cursor")).set("in", str("query")).
			set("description", str("Where to continue: the next_cursor of the page before; absent for the first page.")).
			set("schema", obj(nil).set("type", str("string"))))
	}
	params.set("Limit", obj(nil).set("name", str("limit")).set("in", str("query")).
		set("description", str("The most items to return.")).
		set("schema", obj(nil).set("type", str("integer")).set("minimum", integer(1)).set("maximum", integer(100)).set("default", integer(20))))

	problem := func(desc string) *Node {
		return obj(nil).set("description", str(desc)).set("content", obj(nil).
			set("application/problem+json", obj(nil).set("schema", o.schemaRef(o.problem))))
	}
	responses := obj(ps).
		set("BadRequest", problem("The request is not valid: a field is missing, of the wrong type, or breaks a rule.")).
		set("NotFound", problem("There is no such resource.")).
		set("Conflict", problem("The request conflicts with the resource's state: a lifecycle transition its state does not allow, or one whose guard does not hold."))
	return obj(ps).set("schemas", schemas).set("parameters", params).set("responses", responses)
}

// plural is a name's English plural, by the regular rules: Order is
// Orders, Category Categories, Address Addresses.
func plural(name string) string {
	lower := strings.ToLower(name)
	switch {
	case strings.HasSuffix(lower, "s") || strings.HasSuffix(lower, "x") || strings.HasSuffix(lower, "z") ||
		strings.HasSuffix(lower, "ch") || strings.HasSuffix(lower, "sh"):
		return name + "es"
	case len(lower) > 1 && strings.HasSuffix(lower, "y") && !strings.ContainsRune("aeiou", rune(lower[len(lower)-2])):
		return name[:len(name)-1] + "ies"
	}
	return name + "s"
}

func lowerFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToLower(s[:1]) + s[1:]
}

// lowerWords writes a name as lower-case words: OrderLines is order lines.
func lowerWords(name string) string { return strings.ReplaceAll(model.Kebab(name), "-", " ") }

func articleFor(name string) string {
	if name != "" && strings.ContainsRune("AEIOUaeiou", rune(name[0])) {
		return "an"
	}
	return "a"
}
