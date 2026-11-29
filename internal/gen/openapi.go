package gen

import (
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// Finding codes of the openapi target.
const (
	CodeRenamedOperation = "gen.renamed_operation" // warning: two operations would share an operationId or a path; one gets a longer name
	CodePatchTransition  = "gen.patch_transition"  // warning: transitions: patch cannot carry a guard's check or an event's payload
)

// genOpenAPI writes one OpenAPI 3.1 document: every object's schema under
// components.schemas (the JSON Schema mapping, refs as
// #/components/schemas/Name), and paths for every aggregate root: its
// collection (list, create), its item (get, replace, patch, delete) and its
// lifecycle transitions (settings: transitions). An aggregate root has a
// read schema (its name: responses), a write schema (NameInput: create and
// replace) and a merge-patch schema (NamePatch). Errors are RFC 9457
// problem details. Events get schemas, not paths (AsyncAPI, later).
func genOpenAPI(g *generator, cfg *Config) []*File {
	o := &openapi{g: g, cfg: cfg, used: map[string]bool{}, opIDs: map[string]bool{}, pathsUsed: map[string]bool{},
		patches: map[*model.Object]string{}, requests: map[string]string{}, bodies: map[*model.Object]bool{}}
	o.opt = optsOf(cfg, func(ob *model.Object) string { return "#/components/schemas/" + g.names[ob] })
	o.opt.patchRefTo = func(ob *model.Object) string { return "#/components/schemas/" + o.patchOf(ob) }
	o.actions = cfg.Get("transitions") == "actions"
	for _, x := range g.objects {
		o.used[strings.ToLower(g.names[x.o])] = true
	}
	for _, ob := range g.imported {
		o.used[strings.ToLower(g.names[ob])] = true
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
	doc.set("servers", list(obj(nil).set("url", str(cfg.Get("server")))))
	o.roots()
	tags := list()
	paths := obj(nil)
	tagged := map[*model.Context]bool{}
	for _, r := range o.aggs {
		if !tagged[r.c] {
			tagged[r.c] = true
			t := obj(g.src.context(r.c)).set("name", str(r.c.Name))
			if r.c.Description != "" {
				t.set("description", str(r.c.Description))
			}
			setCitations(t, "x-domainforge-sources", r.c.Sources, o.opt.sourceKeys, g.src.context(r.c))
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
	actions bool            // transitions: actions
	used    map[string]bool // schema names taken, lower case
	opIDs   map[string]bool // operationIds taken, lower case
	// pathsUsed are the paths taken.
	pathsUsed map[string]bool
	problem   string // the Problem schema's name
	aggs      []*root
	// patches names each embedded object's merge-patch schema, made on
	// demand; patchQueue is the order they were asked for.
	patches    map[*model.Object]string
	patchQueue []*model.Object
	// requests names each event request schema (an event less its
	// reference to the aggregate the path names), keyed by event and root.
	requests     map[string]string
	requestQueue []request
	// bodies are the events an operation takes as they are: only those
	// events get a component (every event has its JSON Schema file).
	bodies map[*model.Object]bool
}

type request struct {
	name string
	ev   *model.Object
	c    *model.Context
	drop map[string]bool
	root *model.Object
}

// root is an aggregate root and the names its paths and operations use.
type root struct {
	c      *model.Context
	o      *model.Object
	name   string // read schema name: Order
	plural string // Orders
	path   string // /orders
	page   string // OrderPage
	input  string // OrderInput
	patch  string // OrderPatch
}

// helper reserves a schema name for a generated helper schema, avoiding
// every name taken (ignoring case).
func (o *openapi) helper(base string) string { return allocate(o.used, base) }

// opID reserves an operationId: want, else fallback, else fallback2…,
// with a finding when it is not want.
func (o *openapi) opID(want, fallback string, src *Source) string {
	if !o.opIDs[strings.ToLower(want)] {
		o.opIDs[strings.ToLower(want)] = true
		return want
	}
	got := allocate(o.opIDs, fallback)
	o.g.find(CodeRenamedOperation, contract.SeverityWarning, src,
		fmt.Sprintf("two operations would both be %s; this one is %s", want, got))
	return got
}

// path reserves a path: want, else want-2…, with a finding.
func (o *openapi) path(want string, src *Source) string {
	got := want
	for i := 2; o.pathsUsed[strings.ToLower(got)]; i++ {
		got = fmt.Sprintf("%s-%d", want, i)
	}
	o.pathsUsed[strings.ToLower(got)] = true
	if got != want {
		o.g.find(CodeRenamedOperation, contract.SeverityWarning, src,
			fmt.Sprintf("two operations would both be at %s; this one is at %s", want, got))
	}
	return got
}

// patchOf names an embedded object's merge-patch schema, queueing it.
func (o *openapi) patchOf(ob *model.Object) string {
	if n, ok := o.patches[ob]; ok {
		return n
	}
	n := o.helper(o.g.names[ob] + "Patch")
	o.patches[ob] = n
	o.patchQueue = append(o.patchQueue, ob)
	return n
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
		r := &root{c: x.c, o: x.o, name: name, plural: pluralNoun(name), path: "/" + o.segment(pluralNoun(x.o.Name))}
		o.aggs = append(o.aggs, r)
		count[r.path]++
	}
	for _, r := range o.aggs {
		if count[r.path] > 1 {
			r.path = "/" + o.segment(r.c.Name) + r.path
		}
		r.path = o.path(r.path, o.g.src.object(r.c, r.o))
		o.pathsUsed[strings.ToLower(r.path+"/{id}")] = true
		r.page = o.helper(r.name + "Page")
		r.input = o.helper(r.name + "Input")
		r.patch = o.helper(r.name + "Patch")
		o.patches[r.o] = r.patch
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

// responses ends an operation's responses with the default problem.
func responses(pairs ...any) *Node {
	n := obj(nil)
	for i := 0; i+1 < len(pairs); i += 2 {
		code, _ := pairs[i].(string)
		v, _ := pairs[i+1].(*Node)
		n.set(code, v)
	}
	return n.set("default", errRef("Error"))
}

// paths adds r's collection, item and transition paths.
func (o *openapi) paths(paths *Node, r *root) {
	g := o.g
	osrc := g.src.object(r.c, r.o)
	tags := strs(r.c.Name)
	article := articleFor(r.o.Name)
	words := lowerWords(r.name)
	groups := o.transitions(r)
	lifecycle := len(r.o.Machines) > 0

	listParams := list()
	if o.cfg.Get("pagination") == "offset" {
		listParams.add(ref("#/components/parameters/Offset"))
	} else {
		listParams.add(ref("#/components/parameters/Cursor"))
	}
	listParams.add(ref("#/components/parameters/Limit"))
	created := o.response("The new "+words+".", r.name)
	created.insertAfter("description", "headers", obj(nil).set("Location", obj(nil).
		set("description", str("Where the new "+words+" is.")).
		set("schema", obj(nil).set("type", str("string")).set("format", str("uri-reference")))))
	coll := obj(osrc).
		set("get", obj(nil).
			set("operationId", str(o.opID("list"+r.plural, "list"+r.c.Name+r.plural, osrc))).
			set("summary", str("List "+lowerWords(r.plural))).
			set("tags", tags).
			set("parameters", listParams).
			set("responses", responses(
				"200", o.response("A page of "+lowerWords(r.plural)+".", r.page),
				"400", errRef("BadRequest")))).
		set("post", obj(nil).
			set("operationId", str(o.opID("create"+r.name, "create"+r.c.Name+r.name, osrc))).
			set("summary", str("Create "+article+" "+words)).
			set("tags", tags).
			set("requestBody", obj(nil).set("required", boolean(true)).set("content", o.jsonBody(r.input))).
			set("responses", responses(
				"201", created,
				"400", errRef("BadRequest"),
				"409", errRef("Conflict"))))
	paths.set(r.path, coll)

	lifecycleNote := ""
	if o.actions && len(groups) > 0 {
		lifecycleNote = "The lifecycle field is not in the body: it changes only through its operations (POST " + r.path + "/{id}/…)."
	}
	patch := obj(nil).
		set("operationId", str(o.opID("update"+r.name, "update"+r.c.Name+r.name, osrc))).
		set("summary", str("Change some fields of "+article+" "+words)).
		set("tags", tags)
	switch {
	case lifecycleNote != "":
		patch.set("description", str(lifecycleNote))
	case !o.actions && len(groups) > 0:
		patch.set("description", str("Changing the lifecycle field fires a transition; any other change of it is a 409. Allowed: "+transitionList(r, groups)+"."))
		patch.set("x-domainforge-transitions", o.transitionsExtension(r, flatten(groups)))
		o.patchFindings(r, groups)
	}
	patch.set("requestBody", obj(nil).set("required", boolean(true)).
		set("content", obj(nil).set("application/merge-patch+json", obj(nil).set("schema", o.schemaRef(r.patch)))))
	patchResp := []any{
		"200", o.response("The "+words+", changed.", r.name),
		"400", errRef("BadRequest"),
		"404", errRef("NotFound"),
	}
	if !o.actions && len(groups) > 0 {
		patchResp = append(patchResp, "409", errRef("Conflict"))
	}
	patch.set("responses", responses(patchResp...))
	replace := obj(nil).
		set("operationId", str(o.opID("replace"+r.name, "replace"+r.c.Name+r.name, osrc))).
		set("summary", str("Replace "+article+" "+words)).
		set("tags", tags)
	if lifecycleNote != "" {
		replace.set("description", str(lifecycleNote))
	}
	replace.set("requestBody", obj(nil).set("required", boolean(true)).set("content", o.jsonBody(r.input))).
		set("responses", responses(
			"200", o.response("The "+words+", replaced.", r.name),
			"400", errRef("BadRequest"),
			"404", errRef("NotFound")))
	del := []any{"204", obj(nil).set("description", str("Deleted.")), "404", errRef("NotFound")}
	if lifecycle {
		del = append(del, "409", errRef("Conflict"))
	}
	item := obj(osrc).
		set("parameters", list(o.idParameter(r))).
		set("get", obj(nil).
			set("operationId", str(o.opID("get"+r.name, "get"+r.c.Name+r.name, osrc))).
			set("summary", str("Get "+article+" "+words)).
			set("tags", tags).
			set("responses", responses(
				"200", o.response("The "+words+".", r.name),
				"404", errRef("NotFound")))).
		set("put", replace).
		set("patch", patch)
	delOp := obj(nil).
		set("operationId", str(o.opID("delete"+r.name, "delete"+r.c.Name+r.name, osrc))).
		set("summary", str("Delete "+article+" "+words)).
		set("tags", tags)
	if lifecycle {
		delOp.set("description", str("A 409 when its lifecycle state does not allow it to go."))
	}
	item.set("delete", delOp.set("responses", responses(del...)))
	paths.set(r.path+"/{id}", item)

	if !o.actions {
		return
	}
	for _, ev := range groups {
		msrc := g.src.machine(r.c, r.o, ev.ts[0].m)
		desc := "Records the event " + ev.label + " on " + article + " " + words + ", which fires its lifecycle: " +
			transitionList(r, []*eventTransitions{ev}) + ". From any other state, or when no guard holds, it is a 409. " +
			"The path's id names the " + words + "."
		body, required := o.eventRequest(r, ev)
		// Taken: the whole event name instead of the shortened one, then a
		// number.
		want, fallback := lowerFirst(r.name)+ev.action, lowerFirst(r.name)+ev.o.Name
		if ev.command != "" {
			want, fallback = ev.command+r.name, lowerFirst(r.name)+ev.o.Name
		}
		op := obj(nil).
			set("operationId", str(o.opID(want, fallback, msrc))).
			set("summary", str(ev.summary(words))).
			set("description", str(desc)).
			set("tags", tags).
			set("requestBody", obj(nil).set("required", boolean(required)).set("content", o.jsonBody(body))).
			set("responses", responses(
				"200", o.response("The "+words+", in its new state.", r.name),
				"400", errRef("BadRequest"),
				"404", errRef("NotFound"),
				"409", errRef("Conflict"))).
			set("x-domainforge-transitions", o.transitionsExtension(r, ev.ts))
		// The operation exists because of the lifecycle: it traces to the
		// machine, and each transition it fires to that transition.
		paths.set(o.path(r.path+"/{id}/"+o.segment(ev.action), msrc), obj(msrc).
			set("parameters", list(o.idParameter(r))).
			set("post", op))
	}
}

// eventRequest is the schema an event operation takes: the event's, or,
// when the event refers to the aggregate the path already names (an
// orderId: ref Order), a NameRequest schema without that field. required
// reports whether a body is required (a required field is left).
func (o *openapi) eventRequest(r *root, ev *eventTransitions) (name string, required bool) {
	drop := map[string]bool{}
	for _, f := range ev.o.Fields {
		if t, err := model.ParseType(f.Type); err == nil && t.Ref && !t.List && o.g.r.Object(ev.o, t.Target()) == r.o {
			drop[f.Name] = true
		}
	}
	for _, f := range ev.o.Fields {
		required = required || (f.Required && !drop[f.Name])
	}
	if len(drop) == 0 {
		o.bodies[ev.o] = true
		return o.g.names[ev.o], required
	}
	key := o.g.names[ev.o] + "\x00" + r.name
	if n, ok := o.requests[key]; ok {
		return n, required
	}
	n := o.helper(o.g.names[ev.o] + "Request")
	o.requests[key] = n
	o.requestQueue = append(o.requestQueue, request{name: n, ev: ev.o, c: ev.c, drop: drop, root: r.o})
	return n, required
}

// patchFindings warns, in patch mode, about what a PATCH of the status
// field cannot carry: a guard's check (the server must evaluate it with no
// event payload) and an event's required payload.
func (o *openapi) patchFindings(r *root, groups []*eventTransitions) {
	for _, ev := range groups {
		for _, mt := range ev.ts {
			if mt.t.Guard != "" {
				o.g.find(CodePatchTransition, contract.SeverityWarning, o.g.src.transition(r.c, r.o, mt.m, mt.t),
					fmt.Sprintf("with transitions: patch, the guard of %s (%s) has no event payload to read; the server must decide it alone", mt.t.Key(), mt.t.Guard))
			}
		}
		for _, f := range ev.o.Fields {
			if f.Required {
				o.g.find(CodePatchTransition, contract.SeverityWarning, o.g.src.object(ev.c, ev.o),
					fmt.Sprintf("with transitions: patch, the event %s's payload (%s is required) cannot be sent; use transitions: actions", ev.o.Name, f.Name))
				break
			}
		}
	}
}

// idParameter is the {id} path parameter of r's item paths.
func (o *openapi) idParameter(r *root) *Node {
	src := o.g.src.object(r.c, r.o)
	if f := identityField(r.o); f != nil {
		src = o.g.src.field(r.c, r.o, f)
	}
	schema := obj(nil)
	o.g.identity(schema, r.c, r.o, o.opt)
	return obj(src).
		set("name", str("id")).
		set("in", str("path")).
		set("required", boolean(true)).
		set("description", str("The "+lowerWords(r.o.Name)+"'s identity.")).
		set("schema", schema)
}

// eventTransitions are the transitions of r's machines that one action
// fires: one command, or (without commands) one event.
type eventTransitions struct {
	c       *model.Context
	o       *model.Object // the event object
	label   string        // the event as written in the transitions
	command string        // the transitions' command, when they have one
	action  string        // the path segment's name: cancel, or Cancelled for OrderCancelled on Order
	ts      []machineTransition
}

func (et *eventTransitions) summary(words string) string {
	if et.command != "" {
		return commandWords(et.command) + " " + articleFor(words) + " " + words + " (" + et.label + ")"
	}
	return et.label + " (" + words + ")"
}

type machineTransition struct {
	m *model.Machine
	t *model.Transition
}

// transitions groups r's transitions into actions, in the order they first
// appear: by command when a transition has one, else by event. A
// transition whose event names no object gets no operation.
func (o *openapi) transitions(r *root) []*eventTransitions {
	g := o.g
	var out []*eventTransitions
	byKey := map[string]*eventTransitions{}
	for _, m := range r.o.Machines {
		for _, t := range m.Transitions {
			ev := g.r.Object(r.o, t.Event)
			if ev == nil || g.names[ev] == "" {
				g.find(CodeUnknownEvent, contract.SeverityWarning, g.src.transition(r.c, r.o, m, t),
					fmt.Sprintf("the transition %s names the event %q, which is no object; it gets no operation", t.Key(), t.Event))
				continue
			}
			key := "event\x00" + g.names[ev]
			if t.Command != "" {
				key = "command\x00" + t.Command
			}
			et := byKey[key]
			if et == nil {
				et = &eventTransitions{c: g.r.ContextOf(ev), o: ev, label: t.Event, command: t.Command}
				byKey[key] = et
				out = append(out, et)
			}
			et.ts = append(et.ts, machineTransition{m, t})
		}
	}
	// A command names its action. Otherwise the event does, less the
	// object's own name when it starts with it (OrderCancelled on Order:
	// Cancelled), unless that leaves nothing; two actions one name take
	// the whole event name, then a number.
	used := map[string]bool{}
	for _, et := range out {
		switch {
		case et.command != "":
			et.action = et.command
		default:
			et.action = strings.TrimPrefix(et.o.Name, r.o.Name)
			if et.action == "" || !(et.action[0] >= 'A' && et.action[0] <= 'Z') {
				et.action = et.o.Name
			}
		}
	}
	for _, et := range out {
		name := et.action
		if used[strings.ToLower(model.Kebab(name))] && et.command == "" {
			name = et.o.Name
		}
		for i := 2; used[strings.ToLower(model.Kebab(name))]; i++ {
			name = fmt.Sprintf("%s%d", et.action, i)
		}
		used[strings.ToLower(model.Kebab(name))] = true
		et.action = name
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
	out := list()
	for _, mt := range ts {
		f := model.FieldNamed(r.o, mt.m.Field)
		n := obj(o.g.src.transition(r.c, r.o, mt.m, mt.t)).
			set("machine", str(mt.m.Name)).
			set("field", str(mt.m.Field)).
			set("from", str(StateValue(f, mt.t.From))).
			set("to", str(StateValue(f, mt.t.To))).
			set("event", str(mt.t.Event))
		if mt.t.Command != "" {
			n.set("command", str(mt.t.Command))
		}
		if mt.t.Guard != "" {
			n.set("guard", str(mt.t.Guard))
		}
		if len(mt.t.Effects) > 0 {
			// The fields the server sets as it fires, each from its CEL
			// expression over the object before the transition.
			eff := obj(o.g.src.transition(r.c, r.o, mt.m, mt.t))
			for _, f := range mt.t.EffectFields() {
				eff.set(f, str(mt.t.Effects[f]))
			}
			n.set("effects", eff)
		}
		setCitations(n, "sources", mt.t.Sources, o.opt.sourceKeys, o.g.src.transition(r.c, r.o, mt.m, mt.t))
		out.add(n)
	}
	return out
}

// components are the schemas (objects first, in model order, as read
// schemas; then each root's page, input and patch; then the nested patch
// and event request schemas they need; then Problem), the list parameters
// and the error responses.
func (o *openapi) components() *Node {
	g := o.g
	ps := g.src.project
	schemas := obj(nil)
	strict := o.cfg.Get("strict_responses") == "true"
	roots := map[*model.Object]*root{}
	for _, r := range o.aggs {
		roots[r.o] = r
	}
	for _, x := range g.objects {
		if x.o.Kind == model.KindEvent && !o.bodies[x.o] {
			continue // no operation takes it as it is: no unused component
		}
		// A read schema is (part of) a response: open unless
		// strict_responses, so a server may add members (links).
		// Event bodies are requests: closed.
		schemas.set(g.names[x.o], g.objectSchema(x.c, x.o, o.opt, shape{kind: shapeRead, open: x.o.Kind != model.KindEvent && !strict}))
	}
	// The imported value objects this project embeds, inlined after its
	// own (OpenAPI tools need one self-contained document).
	for _, ob := range g.imported {
		schemas.set(g.names[ob], g.objectSchema(g.r.ContextOf(ob), ob, o.opt, shape{kind: shapeRead, open: !strict}))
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
			props.set("nextCursor", obj(nil).
				set("description", str("Pass it as cursor for the next page; absent on the last page.")).
				set("type", str("string")))
		}
		page := obj(osrc).
			set("title", str(r.page)).
			set("description", str("A page of "+lowerWords(r.plural)+".")).
			set("type", str("object")).
			set("properties", props).
			set("required", strs(required...))
		if strict {
			page.set("additionalProperties", boolean(false))
		}
		schemas.set(r.page, page)
		writeDesc := "The fields of " + articleFor(r.o.Name) + " " + lowerWords(r.o.Name) + " a client sends: no identity (the server assigns it)"
		if o.actions && len(r.o.Machines) > 0 {
			writeDesc += " and no lifecycle field (its operations change it)"
		}
		schemas.set(r.input, g.objectSchema(r.c, r.o, o.opt, shape{kind: shapeWrite, title: r.input, dropStatus: o.actions, desc: writeDesc + "."}))
		schemas.set(r.patch, g.objectSchema(r.c, r.o, o.opt, shape{kind: shapePatch, title: r.patch, dropStatus: o.actions,
			desc: "A JSON merge patch (RFC 7396) of " + r.input + ": the fields to change. null removes an optional field; an embedded object is itself a patch; a list is replaced whole."}))
	}
	// Nested patch schemas (and their own nested ones) and event requests.
	for i := 0; i < len(o.patchQueue); i++ {
		ob := o.patchQueue[i]
		if roots[ob] != nil {
			continue // a root embedded by value: its patch is above
		}
		c := g.r.ContextOf(ob)
		name := o.patches[ob]
		schemas.set(name, g.objectSchema(c, ob, o.opt, shape{kind: shapePatch, title: name,
			desc: "A JSON merge patch (RFC 7396) of " + ob.Name + ", as part of a larger one."}))
	}
	for _, rq := range o.requestQueue {
		var dropped []string
		for k := range rq.drop {
			dropped = append(dropped, k)
		}
		schemas.set(rq.name, g.objectSchema(rq.c, rq.ev, o.opt, shape{kind: shapeRead, title: rq.name, dropFields: rq.drop,
			desc: "The event " + rq.ev.Name + " as a request: without " + strings.Join(slices.Sorted(slices.Values(dropped)), ", ") + ", which the path's id gives."}))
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
			set("description", str("Where to continue: the nextCursor of the page before; absent for the first page.")).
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
		set("Conflict", problem("The request conflicts with the resource's state: a lifecycle transition its state does not allow, or one whose guard does not hold.")).
		set("Error", problem("Any other error, as problem details."))
	return obj(ps).set("schemas", schemas).set("parameters", params).set("responses", responses)
}

// plural is a name's English plural, by the regular rules: Order is
// Orders, Category Categories, Address Addresses.
func pluralNoun(name string) string {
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

// commandWords is a command in words for a summary: its words as Kebab
// splits it, lower case, the first one capitalised (handOut, HandOut and
// hand_out are "Hand out"). A command is an ASCII identifier.
func commandWords(command string) string {
	w := lowerWords(command)
	if w == "" {
		return w
	}
	return strings.ToUpper(w[:1]) + w[1:]
}

func articleFor(name string) string {
	if name != "" && strings.ContainsRune("AEIOUaeiou", rune(name[0])) {
		return "an"
	}
	return "a"
}
