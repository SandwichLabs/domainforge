package gen

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// The JSON Schema mapping, shared by the jsonschema target (one file per
// object) and the openapi target (components.schemas). The two differ only
// in how a schema names another (refTo) and in their settings.

// Finding codes (docs/contract.md; the TUI's lint tab lists them).
const (
	CodeRuleExtension    = "gen.rule_extension"     // info: a CEL rule or guard is carried as an x-domainforge extension only
	CodeRuleDocs         = "gen.rule_docs"          // info: a prose rule is only documentation
	CodeUnresolvedType   = "gen.unresolved_type"    // warning: a field type names no object; its schema accepts anything
	CodeNoIdentity       = "gen.no_identity"        // warning: an object held by ref, or exposed by path, has no identity field
	CodeConstraintLost   = "gen.constraint_dropped" // warning: a constraint the chosen mapping cannot express
	CodePatternDialect   = "gen.pattern_dialect"    // warning: an RE2 pattern construct JSON Schema's ECMA-262 patterns may not read the same
	CodeLifecycleUnbound = "gen.lifecycle_unbound"  // warning: a machine's status field is not a field of its object
	CodeUnknownEvent     = "gen.unknown_event"      // warning: a transition's event names no object; it gets no operation
)

// ULIDPattern is the schema pattern of a ULID (ids: ulid).
const ULIDPattern = "^[0-9A-HJKMNP-TV-Z]{26}$"

// DecimalPattern is the pattern of a decimal written as a string
// (decimal: string).
const DecimalPattern = `^-?(0|[1-9][0-9]*)(\.[0-9]+)?$`

// DurationPattern is the pattern of a duration: the text Go's
// time.ParseDuration reads, as every payload reader does (1h30m, -2.5s,
// 300ms, 0), and no other, but for a total past int64 nanoseconds
// (about 292 years), which it refuses and no pattern can see. It is
// ECMA-262 and RE2 alike; µs is U+00B5 and μs U+03BC, both written as
// themselves.
const DurationPattern = `^[-+]?(0|(([0-9]+(\.[0-9]*)?|\.[0-9]+)(ns|us|µs|μs|ms|s|m|h))+)$`

// schemaOpts is one target's mapping choices.
type schemaOpts struct {
	ids     string // model, uuid, ulid, opaque
	decimal string // number, string
	// sourceKeys are the keys of each source written (source_keys).
	sourceKeys map[string]bool
	refTo      func(o *model.Object) string
	// patchRefTo names the merge-patch schema of an embedded object
	// (OpenAPI only; nil elsewhere).
	patchRefTo func(o *model.Object) string
}

func optsOf(cfg *Config, refTo func(*model.Object) string) schemaOpts {
	return schemaOpts{ids: cfg.Get("ids"), decimal: cfg.Get("decimal"), sourceKeys: parseSourceKeys(cfg.Get("source_keys")), refTo: refTo}
}

// SchemaOrgIRI writes a schema: CURIE as the schema.org IRI.
func SchemaOrgIRI(curie string) string {
	if rest, ok := strings.CutPrefix(curie, "schema:"); ok {
		return "https://schema.org/" + rest
	}
	return curie
}

// Shapes of an object's schema.
type shapeKind uint8

const (
	// shapeRead is the object as it is: every field, with the extensions.
	// An aggregate root's identity and lifecycle fields are required, as
	// every stored one has them.
	shapeRead shapeKind = iota
	// shapeWrite is a request body: no identity field (the server
	// assigns it) and, when lifecycle fields change only through
	// operations, none of those either.
	shapeWrite
	// shapePatch is a JSON merge patch (RFC 7396) of the write shape:
	// nothing required, an optional field may be null (removing it), and
	// an embedded object is itself a patch.
	shapePatch
)

type shape struct {
	kind  shapeKind
	title string
	// open leaves additionalProperties out (a response a server may add
	// to); otherwise it is false.
	open bool
	// dropStatus leaves out the machines' status fields (write, patch).
	dropStatus bool
	// dropFields leaves out these fields (an event request's reference to
	// the aggregate its path names).
	dropFields map[string]bool
	desc       string
}

// statusFields are the fields o's machines are bound to.
func statusFields(o *model.Object) map[string]bool {
	out := map[string]bool{}
	for _, m := range o.Machines {
		out[m.Field] = true
	}
	return out
}

// keeps reports whether field f is in the shape.
func (sh shape) keeps(o *model.Object, f *model.Field) bool {
	switch {
	case sh.dropFields[f.Name]:
		return false
	case sh.kind == shapeRead:
		return true
	case f.Identity:
		return false
	case sh.dropStatus && statusFields(o)[f.Name]:
		return false
	}
	return true
}

// objectSchema is o's schema in a shape (shapeRead is the domain shape,
// what the jsonschema target writes).
func (g *generator) objectSchema(c *model.Context, o *model.Object, opt schemaOpts, sh shape) *Node {
	src := g.src.object(c, o)
	n := obj(src)
	title, desc := o.Name, o.Description
	if sh.title != "" {
		title = sh.title
	}
	if sh.desc != "" {
		desc = sh.desc
	}
	n.set("title", str(title))
	if sh.kind == shapeRead {
		desc = g.withDocRules(c, o, desc)
	}
	if desc != "" {
		n.set("description", str(desc))
	}
	n.set("type", str("object"))
	if o.Schema != "" && sh.kind == shapeRead {
		n.set("x-schema-org", str(SchemaOrgIRI(o.Schema)))
	}
	props := obj(nil)
	required := list()
	root := o.Kind == model.KindAggregate
	status := statusFields(o)
	for _, f := range o.Fields {
		if !sh.keeps(o, f) {
			continue
		}
		fs := g.fieldSchema(c, o, f, opt)
		if sh.kind == shapePatch {
			fs = g.patchField(o, f, fs, opt)
		}
		if sh.kind == shapeRead {
			setCitations(fs, "x-domainforge-sources", f.Sources, opt.sourceKeys, g.src.field(c, o, f))
		}
		props.set(f.Name, fs)
		need := f.Required || (sh.kind == shapeRead && root && (f.Identity || status[f.Name]))
		if need && sh.kind != shapePatch {
			required.add(str(f.Name).from(g.src.field(c, o, f)))
		}
	}
	n.set("properties", props)
	if !required.empty() {
		n.set("required", required)
	}
	if !sh.open {
		n.set("additionalProperties", boolean(false))
	}
	if sh.kind != shapeRead {
		return n
	}
	if rules := g.rulesExtension(c, o, opt); rules != nil {
		n.set("x-domainforge-rules", rules)
	}
	if lc := g.lifecycleExtension(c, o, opt); lc != nil {
		n.set("x-domainforge-lifecycle", lc)
	}
	if imp := g.r.ImportOf(o); imp != nil {
		n.set("x-domainforge-import", obj(src).set("name", str(imp.Name)).set("namespace", str(imp.Namespace)).
			set("object", str(g.r.ContextOf(o).Name+"."+o.Name)).set("fingerprint", str(imp.Fingerprint)))
	}
	setCitations(n, "x-domainforge-sources", o.Sources, opt.sourceKeys, src)
	if reqs := g.requirementsExtension(o, opt.sourceKeys); reqs != nil {
		n.set("x-domainforge-requirements", reqs)
	}
	return n
}

// withDocRules appends o's prose rules to its description.
func (g *generator) withDocRules(c *model.Context, o *model.Object, desc string) string {
	var docs []string
	for _, r := range o.Rules {
		if r.Expression == "" && r.Message != "" {
			docs = append(docs, r.ID+": "+r.Message)
			g.find(CodeRuleDocs, contract.SeverityInfo, g.src.rule(c, o, r),
				fmt.Sprintf("rule %s has no expression: the schemas carry its message as documentation, and code must enforce it", r.ID))
		}
	}
	if len(docs) == 0 {
		return desc
	}
	if desc != "" {
		desc += "\n\n"
	}
	return desc + "Rules (documentation only):\n- " + strings.Join(docs, "\n- ")
}

// patchField turns a field's schema into its merge-patch form: an
// embedded object refers to its own patch schema, and an optional field
// may also be null, which removes it. A list is replaced whole.
func (g *generator) patchField(o *model.Object, f *model.Field, fs *Node, opt schemaOpts) *Node {
	t, err := model.ParseType(f.Type)
	if err == nil && !t.List && !t.Ref && t.Primitive == "" && opt.patchRefTo != nil {
		if target := g.r.Object(o, t.Target()); target != nil && g.names[target] != "" {
			fs.replace("$ref", str(opt.patchRefTo(target)))
		}
	}
	if f.Required {
		return fs
	}
	if ref := fs.take("$ref"); ref != nil {
		// anyOf around the reference; the field's other keywords stay.
		fs.set("anyOf", list(obj(nil).set("$ref", ref), obj(nil).set("type", str("null"))))
		return fs
	}
	if typ := fs.take("type"); typ != nil {
		fs.insertAfter("description", "type", list(typ, str("null")))
	}
	if enum := fs.get("enum"); enum != nil {
		enum.add(&Node{kind: kindNull})
	}
	return fs
}

// fieldSchema is a field's schema. A list is an array whose items carry
// the element's type, format and value constraints; its lengths are the
// array's minItems and maxItems.
func (g *generator) fieldSchema(c *model.Context, o *model.Object, f *model.Field, opt schemaOpts) *Node {
	src := g.src.field(c, o, f)
	n := obj(src)
	t, err := model.ParseType(f.Type)
	if err != nil {
		if f.Description != "" {
			n.set("description", str(f.Description))
		}
		g.find(CodeUnresolvedType, contract.SeverityWarning, src,
			fmt.Sprintf("%s.%s has the type %q, which does not parse; its schema accepts any value", o.Name, f.Name, f.Type))
		return n
	}
	if t.List {
		if f.Description != "" {
			n.set("description", str(f.Description))
		}
		n.set("type", str("array"))
		item := obj(nil)
		t.List = false
		g.valueSchema(item, c, o, f, t, opt, false)
		n.set("items", item)
		if f.MinLength != nil {
			n.set("minItems", integer(int64(*f.MinLength)))
		}
		if f.MaxLength != nil {
			n.set("maxItems", integer(int64(*f.MaxLength)))
		}
	} else {
		if f.Description != "" {
			n.set("description", str(f.Description))
		}
		g.valueSchema(n, c, o, f, t, opt, true)
	}
	if f.Schema != "" {
		n.set("x-schema-org", str(SchemaOrgIRI(f.Schema)))
	}
	return n
}

// valueSchema fills n with the schema of one value of f's type t (not a
// list). lengths says whether f's min_length and max_length apply to it
// (they apply to the array instead for a list).
func (g *generator) valueSchema(n *Node, c *model.Context, o *model.Object, f *model.Field, t model.FieldType, opt schemaOpts, lengths bool) {
	src := g.src.field(c, o, f)
	switch {
	case t.Ref:
		target := g.r.Object(o, t.Target())
		if target == nil {
			n.set("type", str("string"))
			g.find(CodeUnresolvedType, contract.SeverityWarning, src,
				fmt.Sprintf("%s.%s holds ref %s, which names no object; its schema is a plain string", o.Name, f.Name, t.Target()))
			return
		}
		g.refSchema(n, target, opt)
		return
	case t.Primitive == "":
		target := g.r.Object(o, t.Target())
		if target == nil || g.names[target] == "" {
			g.find(CodeUnresolvedType, contract.SeverityWarning, src,
				fmt.Sprintf("%s.%s has the type %s, which names no object with a schema; its schema accepts any value", o.Name, f.Name, t.Target()))
			return
		}
		n.set("$ref", str(opt.refTo(target)))
		return
	}
	if f.Identity && opt.ids != "model" {
		g.identity(n, c, o, opt)
	} else {
		g.primitive(n, t.Primitive, opt)
		if t.Primitive == "decimal" && f.Scale != nil {
			scaleSchema(n, *f.Scale, opt)
		}
	}
	if f.Format != "" && !model.FormatImplies(t.Primitive, f.Format) {
		n.replace("format", str(f.Format))
	}
	enum := f.Enum
	if len(enum) == 0 {
		enum = statusValues(o, f)
	}
	if len(enum) > 0 {
		vals := list()
		for _, v := range enum {
			vals.add(enumValue(t.Primitive, v))
		}
		n.set("enum", vals)
	}
	numeric := t.Primitive == "integer" || t.Primitive == "number" || (t.Primitive == "decimal" && opt.decimal == "number")
	bound := func(key, name string, v *float64) {
		switch {
		case v == nil:
		case numeric && t.Primitive == "integer" && *v == float64(int64(*v)):
			n.set(key, integer(int64(*v)))
		case numeric:
			n.set(key, number(*v))
		default:
			g.find(CodeConstraintLost, contract.SeverityWarning, src,
				fmt.Sprintf("%s.%s is a decimal written as a string (decimal: string), so its %s cannot be a JSON Schema keyword; it is not enforced",
					o.Name, f.Name, name))
		}
	}
	bound("minimum", "min", f.Min)
	bound("maximum", "max", f.Max)
	if lengths {
		if f.MinLength != nil {
			n.set("minLength", integer(int64(*f.MinLength)))
		}
		if f.MaxLength != nil {
			n.set("maxLength", integer(int64(*f.MaxLength)))
		}
	}
	if f.Pattern != "" {
		n.replace("pattern", str(f.Pattern))
		if re2Only(f.Pattern) {
			g.find(CodePatternDialect, contract.SeverityWarning, src,
				fmt.Sprintf("%s.%s's pattern uses RE2 syntax ((?flags), \\A, \\z, \\Q, [[:class:]]) that JSON Schema's ECMA-262 patterns may read differently", o.Name, f.Name))
		}
	}
}

// primitive fills n with a primitive's type and format.
func (g *generator) primitive(n *Node, prim string, opt schemaOpts) {
	typ, format := "string", ""
	switch prim {
	case "integer":
		typ = "integer"
	case "number":
		typ = "number"
	case "decimal":
		// As a string, no format: code generators read format: decimal as
		// a float even on a string.
		if opt.decimal == "number" {
			typ, format = "number", "decimal"
		}
	case "boolean":
		typ = "boolean"
	case "date":
		format = "date"
	case "datetime":
		format = "date-time"
	case "duration":
		// No format: JSON Schema's duration is ISO 8601 (PT1H30M), which
		// no payload reader takes; a pattern of Go's syntax instead.
	case "uuid":
		format = "uuid"
	case "uri":
		format = "uri"
	case "email":
		format = "email"
	}
	n.set("type", str(typ))
	if format != "" {
		n.set("format", str(format))
	}
	if prim == "decimal" && opt.decimal == "string" {
		n.set("pattern", str(DecimalPattern))
		n.set("x-domainforge-decimal", boolean(true))
	}
	if prim == "duration" {
		n.set("pattern", str(DurationPattern))
	}
}

// DecimalScalePattern is the pattern of a decimal with at most places
// digits after the point, written as a string.
func DecimalScalePattern(places int) string {
	if places == 0 {
		return `^-?(0|[1-9][0-9]*)$`
	}
	return fmt.Sprintf(`^-?(0|[1-9][0-9]*)(\.[0-9]{1,%d})?$`, places)
}

// scaleSchema writes a decimal field's scale: its places in the string's
// pattern (decimal: string), or multipleOf (decimal: number).
func scaleSchema(n *Node, places int, opt schemaOpts) {
	if opt.decimal == "number" {
		f, _ := strconv.ParseFloat("1e-"+strconv.Itoa(places), 64)
		n.set("multipleOf", number(f))
		return
	}
	n.replace("pattern", str(DecimalScalePattern(places)))
}

// identity fills n with the schema of o's identity: its identity field's
// type (ids: model), or the strategy the target sets.
func (g *generator) identity(n *Node, c *model.Context, o *model.Object, opt schemaOpts) {
	switch opt.ids {
	case "uuid":
		n.set("type", str("string")).set("format", str("uuid"))
		return
	case "ulid":
		n.set("type", str("string")).set("pattern", str(ULIDPattern))
		return
	case "opaque":
		n.set("type", str("string"))
		return
	}
	id := identityField(o)
	if id == nil {
		n.set("type", str("string"))
		g.find(CodeNoIdentity, contract.SeverityWarning, g.src.object(c, o),
			fmt.Sprintf("%s has no identity field, so its identity (in refs and {id} parameters) is a plain string", o.Name))
		return
	}
	t, err := model.ParseType(id.Type)
	if err != nil || t.Primitive == "" || t.List {
		n.set("type", str("string"))
		return
	}
	g.primitive(n, t.Primitive, opt)
	if id.Format != "" && !model.FormatImplies(t.Primitive, id.Format) {
		n.replace("format", str(id.Format))
	}
}

func identityField(o *model.Object) *model.Field {
	for _, f := range o.Fields {
		if f.Identity {
			return f
		}
	}
	return nil
}

// statusValues are the values of a machine's status field without an enum:
// its states' names.
func statusValues(o *model.Object, f *model.Field) []string {
	for _, m := range o.Machines {
		if m.Field == f.Name {
			var out []string
			for _, s := range m.States {
				out = append(out, s.Name)
			}
			return out
		}
	}
	return nil
}

func enumValue(prim, v string) *Node {
	switch prim {
	case "integer":
		if i, err := strconv.ParseInt(v, 10, 64); err == nil {
			return integer(i)
		}
	case "number", "decimal":
		// NaN and the infinities read but are no JSON number (and match
		// nothing, as EnumValueFits says): written as the text.
		if f, err := strconv.ParseFloat(v, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
			return number(f)
		}
	case "boolean":
		if b, err := strconv.ParseBool(v); err == nil {
			return boolean(b)
		}
	}
	return str(v)
}

// re2Only spots RE2 constructs ECMA-262 does not share.
func re2Only(p string) bool {
	for _, s := range []string{"(?i", "(?m", "(?s", "(?U", "(?P<", `\A`, `\z`, `\Q`, "[[:"} {
		if strings.Contains(p, s) {
			return true
		}
	}
	return false
}

// rulesExtension is x-domainforge-rules: o's rules with an expression,
// which JSON Schema cannot express; only aware tools honour them.
func (g *generator) rulesExtension(c *model.Context, o *model.Object, opt schemaOpts) *Node {
	var out *Node
	for _, r := range o.Rules {
		if r.Expression == "" {
			continue
		}
		src := g.src.rule(c, o, r)
		sev := r.Severity
		if sev == "" {
			sev = "error"
		}
		e := obj(src).set("id", str(r.ID)).set("severity", str(sev)).set("expression", str(r.Expression))
		if r.Message != "" {
			e.set("message", str(r.Message))
		}
		if len(r.Requirements) > 0 {
			ids := r.Requirements
			if imp := g.r.ImportOf(o); imp != nil {
				ids = make([]string, len(r.Requirements))
				for i, id := range r.Requirements {
					ids[i] = imp.Name + ":" + id // its own project's, as this one names them
				}
			}
			e.set("requirements", strs(ids...))
		}
		setCitations(e, "sources", r.Sources, opt.sourceKeys, src)
		if out == nil {
			out = list()
		}
		out.add(e)
		g.find(CodeRuleExtension, contract.SeverityInfo, src,
			fmt.Sprintf("rule %s is a CEL expression: the schemas carry it as x-domainforge-rules, which JSON Schema validators ignore; only aware tools enforce it", r.ID))
	}
	return out
}

// lifecycleExtension is x-domainforge-lifecycle: o's machines, with states
// as the status field's values (its enum's spellings when it has one) and
// transitions with their events and guards.
func (g *generator) lifecycleExtension(c *model.Context, o *model.Object, opt schemaOpts) *Node {
	if len(o.Machines) == 0 {
		return nil
	}
	out := list()
	for _, m := range o.Machines {
		msrc := g.src.machine(c, o, m)
		f := model.FieldNamed(o, m.Field)
		if f == nil {
			g.find(CodeLifecycleUnbound, contract.SeverityWarning, msrc,
				fmt.Sprintf("machine %s is bound to %q, which is not a field of %s; the lifecycle is described but no field carries it", m.Name, m.Field, o.Name))
		}
		wire := func(state string) string { return StateValue(f, state) }
		mn := obj(msrc).set("name", str(m.Name)).set("field", str(m.Field))
		if m.Description != "" {
			mn.set("description", str(m.Description))
		}
		states := list()
		for _, s := range m.States {
			sn := obj(g.src.state(c, o, m, s)).set("name", str(s.Name)).set("value", str(wire(s.Name)))
			if s.Initial {
				sn.set("initial", boolean(true))
			}
			if s.Terminal {
				sn.set("terminal", boolean(true))
			}
			states.add(sn)
		}
		mn.set("states", states)
		trs := list()
		for _, t := range m.Transitions {
			tsrc := g.src.transition(c, o, m, t)
			tn := obj(tsrc).set("from", str(wire(t.From))).set("to", str(wire(t.To))).set("event", str(t.Event))
			if t.Guard != "" {
				tn.set("guard", str(t.Guard))
				g.find(CodeRuleExtension, contract.SeverityInfo, tsrc,
					fmt.Sprintf("the guard of %s is a CEL expression: it is carried in x-domainforge-lifecycle, which only aware tools enforce", t.Key()))
			}
			if len(t.Effects) > 0 {
				eff := obj(tsrc)
				for _, f := range t.EffectFields() {
					eff.set(f, str(t.Effects[f]))
				}
				tn.set("effects", eff)
			}
			setCitations(tn, "sources", t.Sources, opt.sourceKeys, tsrc)
			trs.add(tn)
		}
		mn.set("transitions", trs)
		setCitations(mn, "sources", m.Sources, opt.sourceKeys, msrc)
		out.add(mn)
	}
	return out
}

// StateValue is how a state is written in its status field: the field's
// enum value that names it (ignoring case, _ and -), else its name.
func StateValue(f *model.Field, state string) string {
	if f != nil {
		norm := func(s string) string { return strings.ToLower(strings.NewReplacer("_", "", "-", "").Replace(s)) }
		for _, v := range f.Enum {
			if norm(v) == norm(state) {
				return v
			}
		}
	}
	return state
}

// refSchema is a ref's schema: the target's identity with
// x-domainforge-ref. An imported target's identity is its identity
// field's own type (ids: model), never this project's ids format.
func (g *generator) refSchema(n *Node, target *model.Object, opt schemaOpts) {
	tc := g.r.ContextOf(target)
	if g.r.ImportOf(target) != nil {
		own := opt
		own.ids = "model"
		g.identity(n, tc, target, own)
		n.set("x-domainforge-ref", str(g.r.ExprName(target)))
		return
	}
	g.identity(n, tc, target, opt)
	n.set("x-domainforge-ref", str(tc.Name+"."+target.Name))
}
