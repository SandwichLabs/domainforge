package gen

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// The docs target (docs/generation.md, The docs target): Markdown pages
// with Mermaid diagrams, one per context, an index, the glossary and the
// requirements. Every model string goes through one escaper
// (docs_escape.go); every line records its element (the trace).

// Codes of the docs target.
const (
	CodeDocsDiagramOmitted = "gen.docs_diagram_omitted" // a diagram past the caps is left out (info)
	CodeDocsTooLarge       = "gen.docs_too_large"       // a page over the cap is a stub (warning)
)

// Caps of the docs target: a page's bytes, and what a diagram may hold
// (below Mermaid's defaults: maxTextSize 50,000 characters, maxEdges 500).
const (
	docsMaxPage         = 4 << 20
	docsMaxStates       = 100
	docsMaxEdges        = 200
	docsMaxParticipants = 50
	docsMaxMessages     = 400
	docsMaxDiagram      = 40000
)

func docsTarget() *Target {
	return &Target{
		Name:    TargetDocs,
		Summary: "Markdown docs: an index, a page per context, the glossary and the requirements, with Mermaid diagrams (off unless enabled)",
		Off:     true, DefaultOutput: "gen/docs", Dir: true, Exts: []string{".md"},
		Settings: []Setting{sourceKeysSetting},
		generate: genDocs,
	}
}

// docs is one run of the target: page names, anchors and links, decided
// before any page is written so pages can link to each other.
type docs struct {
	g      *generator
	cfg    *Config
	keys   map[string]bool
	pages  map[*model.Context]string // file names (ordering.md)
	anchor map[any]string            // element to anchor on its page
	page   map[any]string            // element to the page that holds it
	terms  map[*model.Term]string
	reqs   map[string]string // requirement ID to anchor
	linked map[string][]docsBacklink
	// seenLink keeps one backlink per requirement and element.
	seenLink map[docsLinkKey]bool
	cap      int
}

type docsLinkKey struct {
	id  string
	src *Source
}

type docsBacklink struct {
	text, target string
	src          *Source
}

// docsPage is a page being written. Past cap bytes (0: none) it writes
// nothing more and is over: the run writes a stub instead.
type docsPage struct {
	e    *emitter
	name string
	cap  int
	over bool
}

func (pg *docsPage) line(src *Source, text string) {
	if pg.over {
		return
	}
	if pg.cap > 0 && pg.e.buf.Len()+len(text)+1 > pg.cap {
		pg.over = true
		return
	}
	pg.e.line(src, "", text)
}

func (pg *docsPage) blank(src *Source) { pg.e.line(src, "", "") }

func (pg *docsPage) lines(src *Source, ls []string) {
	for _, l := range ls {
		pg.line(src, l)
	}
}

func genDocs(g *generator, cfg *Config) []*File {
	d := &docs{g: g, cfg: cfg, keys: parseSourceKeys(cfg.Get("source_keys")), pages: map[*model.Context]string{},
		anchor: map[any]string{}, page: map[any]string{}, terms: map[*model.Term]string{}, reqs: map[string]string{},
		linked: map[string][]docsBacklink{}, seenLink: map[docsLinkKey]bool{}, cap: docsMaxPage}
	if g.docsCap > 0 {
		d.cap = g.docsCap
	}
	d.plan()
	var out []*File
	emit := func(name string, src *Source, title string, pg *docsPage) {
		r := pg.e.done()
		if pg.over {
			msg := fmt.Sprintf("the docs page %s would pass the cap of %d bytes, so it is written as a stub", name, d.cap)
			g.find(CodeDocsTooLarge, contract.SeverityWarning, src, msg)
			stub := d.newPage(name)
			stub.cap = 0
			stub.line(src, "# "+mdText(clip(title)))
			stub.blank(src)
			stub.line(src, mdLink("Index", "README.md"))
			stub.blank(src)
			stub.line(src, mdText(fmt.Sprintf("This page would pass the cap of %d bytes, so it is not written: see the model.", d.cap)))
			r = stub.e.done()
		}
		out = append(out, g.file(cfg.Output+"/"+name, TargetDocs, r))
	}
	p := g.p
	emit("README.md", g.src.project, p.Name, d.index())
	for _, c := range p.Contexts {
		emit(d.pages[c], g.src.context(c), c.Name, d.contextPage(c))
	}
	if len(p.Glossary) > 0 {
		emit("glossary.md", g.src.project, "Glossary", d.glossaryPage())
	}
	if len(p.Requirements) > 0 {
		emit("requirements.md", g.src.project, "Requirements", d.requirementsPage())
	}
	return out
}

func (d *docs) newPage(name string) *docsPage {
	pg := &docsPage{e: newEmitter(), name: name, cap: d.cap}
	pg.line(d.g.src.project, "<!-- "+mdComment(header(d.g.p, TargetDocs))+" -->")
	pg.blank(d.g.src.project)
	return pg
}

// plan names the pages and allocates every anchor, in model order.
func (d *docs) plan() {
	p := d.g.p
	var pages []docsName
	for _, c := range p.Contexts {
		pages = append(pages, docsName{orName(slug(c.Name), "context"), c.Name})
	}
	for i, name := range resolveNames(pages, "readme", "glossary", "requirements") {
		d.pages[p.Contexts[i]] = name + ".md"
	}
	for _, c := range p.Contexts {
		d.planContext(c)
	}
	var terms []docsName
	for _, t := range p.Glossary {
		terms = append(terms, docsName{"df-term-" + orName(slug(t.Name), "x"), t.Name})
	}
	for i, a := range resolveNames(terms) {
		d.terms[p.Glossary[i]] = a
	}
	var reqs []docsName
	var ids []string
	seen := map[string]bool{}
	for _, q := range p.Requirements {
		if !seen[q.ID] {
			seen[q.ID] = true
			reqs = append(reqs, docsName{"df-" + orName(slug(q.ID), "req"), q.ID})
			ids = append(ids, q.ID)
		}
	}
	for i, a := range resolveNames(reqs) {
		d.reqs[ids[i]] = a
	}
	d.backlinks()
}

// planContext allocates the anchors of a context's page.
func (d *docs) planContext(c *model.Context) {
	var ns []docsName
	var elems []any
	add := func(elem any, base, full string) {
		ns = append(ns, docsName{base, full})
		elems = append(elems, elem)
	}
	for _, o := range c.Objects {
		add(o, "df-object-"+orName(slug(o.Name), "x"), o.Name)
		for _, mc := range o.Machines {
			add(mc, "df-machine-"+orName(slug(o.Name), "x")+"-"+orName(slug(mc.Name), "x"), o.Name+"\x00"+mc.Name)
		}
		for _, r := range o.Rules {
			add(r, "df-rule-"+orName(slug(r.ID), "x"), r.ID)
		}
	}
	for _, f := range c.Flows {
		add(f, "df-flow-"+orName(slug(f.Name), "x"), f.Name)
	}
	for i, a := range resolveNames(ns) {
		d.anchor[elems[i]] = a
		d.page[elems[i]] = d.pages[c]
	}
}

// docsName is an element's wanted name (a slug) and its full name.
type docsName struct {
	base, full string
}

// resolveNames gives each element its base, or, when its base is taken by
// another (or reserved), its base and a short hash of its full name: the
// same whatever the order, so adding an element never moves another's
// anchor to it. Bases compare ignoring case (file names on macOS).
// Only elements with the same full name get a number, in model order.
func resolveNames(ns []docsName, reserved ...string) []string {
	count := map[string]int{}
	for _, r := range reserved {
		count[r]++
	}
	for _, n := range ns {
		count[strings.ToLower(n.base)]++
	}
	out := make([]string, len(ns))
	used := newDashNames(reserved...)
	for i, n := range ns {
		name := n.base
		if count[strings.ToLower(n.base)] > 1 {
			sum := sha256.Sum256([]byte(n.full))
			name += "-" + hex.EncodeToString(sum[:4])
		}
		out[i] = used.take(name)
	}
	return out
}

// backlinks records what links each requirement, for its section.
func (d *docs) backlinks() {
	p := d.g.p
	for _, c := range p.Contexts {
		for _, o := range c.Objects {
			for _, id := range o.Requirements {
				d.backlink(id, "object "+clip(c.Name+"."+o.Name), o, d.g.src.object(c, o))
			}
			for _, r := range o.Rules {
				for _, id := range r.Requirements {
					d.backlink(id, "rule "+clip(r.ID)+" ("+clip(c.Name+"."+o.Name)+")", r, d.g.src.rule(c, o, r))
				}
			}
		}
		for _, f := range c.Flows {
			for _, id := range f.Requirements {
				d.backlink(id, "flow "+clip(c.Name+"."+f.Name), f, d.g.src.flow(c, f))
			}
		}
	}
}

func (d *docs) backlink(id, text string, elem any, src *Source) {
	if _, ok := d.reqs[id]; !ok {
		return
	}
	key := docsLinkKey{id, src}
	if d.seenLink[key] {
		return
	}
	d.seenLink[key] = true
	d.linked[id] = append(d.linked[id], docsBacklink{text: text, target: d.link("requirements.md", elem), src: src})
}

func orName(s, alt string) string {
	if s == "" {
		return alt
	}
	return s
}

// dashNames is a used-set of names compared ignoring case, with the next
// number to try per base, so many names alike stay linear.
type dashNames struct {
	used map[string]bool
	next map[string]int
}

func newDashNames(seed ...string) *dashNames {
	n := &dashNames{used: map[string]bool{}, next: map[string]int{}}
	for _, s := range seed {
		n.used[strings.ToLower(s)] = true
	}
	return n
}

// take takes name, or name-2, name-3… when it is taken.
func (n *dashNames) take(name string) string {
	out, key := name, strings.ToLower(name)
	for i := max(n.next[key], 2); n.used[strings.ToLower(out)]; i++ {
		out = name + "-" + strconv.Itoa(i)
		n.next[key] = i + 1
	}
	n.used[strings.ToLower(out)] = true
	return out
}

// link is the target of a link from page from to elem's anchor.
func (d *docs) link(from string, elem any) string {
	a, ok := d.anchor[elem]
	if !ok {
		return ""
	}
	if pg := d.page[elem]; pg != from {
		return pg + "#" + a
	}
	return "#" + a
}

func (d *docs) reqLink(from, id string) string {
	a, ok := d.reqs[id]
	if !ok {
		return mdText(id)
	}
	target := "#" + a
	if from != "requirements.md" {
		target = "requirements.md#" + a
	}
	return mdLink(mdText(id), target)
}

// objLink is text linking to o (nil: the text alone).
func (d *docs) objLink(from string, o *model.Object, text string) string {
	if o == nil {
		return text
	}
	if t := d.link(from, o); t != "" {
		return mdLink(text, t)
	}
	return text
}

func anchorTag(a string) string { return `<a id="` + a + `"></a>` }

// table writes a table: its header and rows (cells already escaped).
func (pg *docsPage) table(src *Source, head []string, rows [][]string, srcs []*Source) {
	pg.line(src, "| "+strings.Join(head, " | ")+" |")
	sep := make([]string, len(head))
	for i := range sep {
		sep[i] = "---"
	}
	pg.line(src, "|"+strings.Join(sep, "|")+"|")
	for i, r := range rows {
		s := src
		if srcs != nil && srcs[i] != nil {
			s = srcs[i]
		}
		pg.line(s, "| "+strings.Join(r, " | ")+" |")
	}
	pg.blank(src)
}

// prose writes a description as paragraphs.
func (pg *docsPage) prose(src *Source, s string) {
	if ls := mdBlock(s); len(ls) > 0 {
		pg.lines(src, ls)
		pg.blank(src)
	}
}

// sourceText is one source as the page writes it, keeping the chosen
// keys; "" when none is left.
func (d *docs) sourceText(s model.Source) string {
	var parts []string
	urlOK := d.keys["url"] && model.SourceURLOK(s.URL)
	usedURL := false
	if d.keys["ref"] && s.Ref != "" {
		if urlOK {
			parts = append(parts, mdLink(mdText(s.Ref), s.URL))
			usedURL = true
		} else {
			parts = append(parts, mdText(s.Ref))
		}
	}
	if d.keys["path"] && s.Path != "" {
		p := s.Path
		if d.keys["line"] && s.Line != nil {
			p += ":" + strconv.Itoa(*s.Line)
		}
		parts = append(parts, mdCode(p))
	}
	if d.keys["symbol"] && s.Symbol != "" {
		parts = append(parts, mdCode(s.Symbol))
	}
	if urlOK && !usedURL {
		parts = append(parts, mdLink(mdText(s.URL), s.URL))
	}
	if d.keys["note"] && s.Note != "" {
		parts = append(parts, mdText(s.Note))
	}
	return strings.Join(parts, " · ")
}

// sources writes an element's sources as a list, under a label.
func (d *docs) sources(pg *docsPage, src *Source, label string, srcs []model.Source) {
	var items []string
	for _, s := range srcs {
		if t := d.sourceText(s); t != "" {
			items = append(items, "- "+t)
		}
	}
	if len(items) == 0 {
		return
	}
	pg.line(src, label+":")
	pg.blank(src)
	pg.lines(src, items)
	pg.blank(src)
}

// namedSources writes the sources of several elements (fields,
// transitions, rules, steps) as one list, each item naming its element.
func (d *docs) namedSources(pg *docsPage, src *Source, label string, names []string, srcs [][]model.Source, elems []*Source) {
	type item struct {
		text string
		src  *Source
	}
	var items []item
	for i := range names {
		for _, s := range srcs[i] {
			if t := d.sourceText(s); t != "" {
				items = append(items, item{"- " + names[i] + ": " + t, elems[i]})
			}
		}
	}
	if len(items) == 0 {
		return
	}
	pg.line(src, label+":")
	pg.blank(src)
	for _, it := range items {
		pg.line(it.src, it.text)
	}
	pg.blank(src)
}

func (d *docs) index() *docsPage {
	p, src := d.g.p, d.g.src.project
	pg := d.newPage("README.md")
	pg.line(src, "# "+mdText(p.Name))
	pg.blank(src)
	meta := "Namespace " + mdCode(p.Namespace)
	if p.SchemaorgVersion != "" {
		meta += " · schema.org " + mdCode(p.SchemaorgVersion)
	}
	pg.line(src, meta)
	pg.blank(src)
	if len(p.Contexts) > 0 {
		pg.line(src, "## Contexts")
		pg.blank(src)
		var rows [][]string
		var srcs []*Source
		for _, c := range p.Contexts {
			machines, rules := 0, 0
			for _, o := range c.Objects {
				machines += len(o.Machines)
				rules += len(o.Rules)
			}
			rows = append(rows, []string{mdLink(mdText(c.Name), d.pages[c]), strconv.Itoa(len(c.Objects)), strconv.Itoa(machines),
				strconv.Itoa(rules), strconv.Itoa(len(c.Flows)), mdText(c.Description)})
			srcs = append(srcs, d.g.src.context(c))
		}
		pg.table(src, []string{"Context", "Objects", "Machines", "Rules", "Flows", "Description"}, rows, srcs)
	}
	if len(p.Glossary) > 0 || len(p.Requirements) > 0 {
		pg.line(src, "## Also")
		pg.blank(src)
		if len(p.Glossary) > 0 {
			pg.line(src, "- "+mdLink("Glossary", "glossary.md")+": "+countOf(len(p.Glossary), "term"))
		}
		if len(p.Requirements) > 0 {
			pg.line(src, "- "+mdLink("Requirements", "requirements.md")+": "+countOf(len(p.Requirements), "requirement"))
		}
		pg.blank(src)
	}
	return pg
}

func countOf(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return strconv.Itoa(n) + " " + what + "s"
}

func (d *docs) contextPage(c *model.Context) *docsPage {
	g, name := d.g, d.pages[c]
	src := g.src.context(c)
	pg := d.newPage(name)
	pg.line(src, "# "+mdText(c.Name))
	pg.blank(src)
	pg.line(src, "A bounded context of "+mdLink(mdText(g.p.Name), "README.md")+".")
	pg.blank(src)
	pg.prose(src, c.Description)
	d.sources(pg, src, "Sources", c.Sources)
	if len(c.Relations) > 0 {
		pg.line(src, "## Relations")
		pg.blank(src)
		var rows [][]string
		for _, rel := range c.Relations {
			to := mdText(rel.To)
			if tc := g.r.Context(c, rel.To); tc != nil && d.pages[tc] != "" {
				to = mdLink(to, d.pages[tc])
			}
			rows = append(rows, []string{to, mdText(rel.Kind), mdText(rel.Role), mdText(rel.Note)})
		}
		pg.table(src, []string{"Context", "Kind", "Role", "Note"}, rows, nil)
	}
	if len(c.Objects) > 0 {
		pg.line(src, "## Objects")
		pg.blank(src)
		var rows [][]string
		var srcs []*Source
		for _, o := range c.Objects {
			rows = append(rows, []string{d.objLink(name, o, mdText(o.Name)), mdText(o.Kind), mdText(o.Description)})
			srcs = append(srcs, g.src.object(c, o))
		}
		pg.table(src, []string{"Object", "Kind", "Description"}, rows, srcs)
		for _, o := range c.Objects {
			d.object(pg, c, o)
		}
	}
	if len(c.Flows) > 0 {
		pg.line(src, "## Flows")
		pg.blank(src)
		for _, f := range c.Flows {
			d.flow(pg, c, f)
		}
	}
	return pg
}

// schemaOrg is a schema: mapping as a link to schema.org, else code.
func schemaOrg(s string) string {
	if s == "" {
		return ""
	}
	if term, ok := strings.CutPrefix(s, "schema:"); ok && model.IsIdentifier(term) {
		return mdLink(mdText(s), "https://schema.org/"+term)
	}
	return mdCode(s)
}

func (d *docs) object(pg *docsPage, c *model.Context, o *model.Object) {
	g, name := d.g, pg.name
	src := g.src.object(c, o)
	pg.line(src, "### "+anchorTag(d.anchor[o])+mdText(o.Name))
	pg.blank(src)
	meta := []string{mdText(o.Kind)}
	if o.Aggregate != "" {
		meta[0] += " of " + d.objLink(name, g.r.Object(o, o.Aggregate), mdText(o.Aggregate))
	}
	if o.Schema != "" {
		meta = append(meta, "schema.org "+schemaOrg(o.Schema))
	}
	if len(o.Requirements) > 0 {
		var rs []string
		for _, id := range o.Requirements {
			rs = append(rs, d.reqLink(name, id))
		}
		meta = append(meta, "requirements "+strings.Join(rs, ", "))
	}
	pg.line(src, strings.Join(meta, " · "))
	pg.blank(src)
	pg.prose(src, o.Description)
	d.sources(pg, src, "Sources", o.Sources)
	if len(o.Fields) > 0 {
		var rows [][]string
		var srcs []*Source
		var names []string
		var fsrcs [][]model.Source
		for _, f := range o.Fields {
			req := ""
			switch {
			case f.Identity:
				req = "identity"
			case f.Required:
				req = "yes"
			}
			rows = append(rows, []string{mdCode(f.Name), d.fieldType(name, o, f), req, constraints(f), schemaOrg(f.Schema), mdText(f.Description)})
			fs := g.src.field(c, o, f)
			srcs = append(srcs, fs)
			names = append(names, mdCode(clip(f.Name)))
			fsrcs = append(fsrcs, f.Sources)
		}
		pg.table(src, []string{"Field", "Type", "Required", "Constraints", "schema.org", "Description"}, rows, srcs)
		d.namedSources(pg, src, "Field sources", names, fsrcs, srcs)
	}
	for _, mc := range o.Machines {
		d.machine(pg, c, o, mc)
	}
	if len(o.Rules) > 0 {
		d.rules(pg, c, o)
	}
}

func (d *docs) fieldType(from string, o *model.Object, f *model.Field) string {
	ft, err := model.ParseType(f.Type)
	if err != nil || ft.Primitive != "" {
		return mdCode(f.Type)
	}
	return d.objLink(from, d.g.r.Object(o, ft.Target()), mdCode(f.Type))
}

func num(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

// constraints are a field's native rules, as one cell.
func constraints(f *model.Field) string {
	var parts []string
	if len(f.Enum) > 0 {
		var vs []string
		for _, v := range f.Enum {
			vs = append(vs, mdCode(v))
		}
		parts = append(parts, "one of "+strings.Join(vs, ", "))
	}
	if f.Min != nil {
		parts = append(parts, "min "+num(*f.Min))
	}
	if f.Max != nil {
		parts = append(parts, "max "+num(*f.Max))
	}
	if f.MinLength != nil {
		parts = append(parts, "min length "+strconv.Itoa(*f.MinLength))
	}
	if f.MaxLength != nil {
		parts = append(parts, "max length "+strconv.Itoa(*f.MaxLength))
	}
	if f.Pattern != "" {
		parts = append(parts, "pattern "+mdCode(f.Pattern))
	}
	if f.Format != "" {
		parts = append(parts, "format "+mdCode(f.Format))
	}
	return strings.Join(parts, "; ")
}

func yes(b bool) string {
	if b {
		return "yes"
	}
	return ""
}

func (d *docs) machine(pg *docsPage, c *model.Context, o *model.Object, mc *model.Machine) {
	g, name := d.g, pg.name
	src := g.src.machine(c, o, mc)
	pg.line(src, "#### "+anchorTag(d.anchor[mc])+"Machine "+mdText(mc.Name))
	pg.blank(src)
	if mc.Field != "" {
		pg.line(src, "Status field "+mdCode(mc.Field)+".")
		pg.blank(src)
	}
	pg.prose(src, mc.Description)
	d.sources(pg, src, "Sources", mc.Sources)
	d.stateDiagram(pg, c, o, mc, src)
	if len(mc.States) > 0 {
		var rows [][]string
		var srcs []*Source
		for _, st := range mc.States {
			rows = append(rows, []string{mdText(st.Name), yes(st.Initial), yes(st.Terminal), mdText(st.Description)})
			srcs = append(srcs, g.src.state(c, o, mc, st))
		}
		pg.table(src, []string{"State", "Initial", "Terminal", "Description"}, rows, srcs)
	}
	if len(mc.Transitions) > 0 {
		var rows [][]string
		var srcs []*Source
		var names []string
		var tsrcs [][]model.Source
		for _, t := range mc.Transitions {
			var effects, actions []string
			for _, f := range t.EffectFields() {
				effects = append(effects, mdCode(f+" = "+t.Effects[f]))
			}
			for _, a := range t.Actions {
				actions = append(actions, mdText(a))
			}
			guard := ""
			if t.Guard != "" {
				guard = mdCode(t.Guard)
			}
			cmd := ""
			if t.Command != "" {
				cmd = mdCode(t.Command)
			}
			rows = append(rows, []string{mdText(t.From), mdText(t.To), d.objLink(name, g.r.Object(o, t.Event), mdText(t.Event)), cmd, guard,
				strings.Join(effects, ", "), strings.Join(actions, "; "), mdText(t.Description)})
			ts := g.src.transition(c, o, mc, t)
			srcs = append(srcs, ts)
			names = append(names, mdText(clip(t.From)+" → "+clip(t.To)))
			tsrcs = append(tsrcs, t.Sources)
		}
		pg.table(src, []string{"From", "To", "Event", "Command", "Guard", "Effects", "Actions", "Description"}, rows, srcs)
		d.namedSources(pg, src, "Transition sources", names, tsrcs, srcs)
	}
}

// docsLine is a diagram line with its element.
type docsLine struct {
	src  *Source
	text string
}

// diagram writes a Mermaid block, or a note in its place when it is past
// the caps (why is "").
func (d *docs) diagram(pg *docsPage, src *Source, ls []docsLine, why string) {
	size := 0
	for _, l := range ls {
		size += len(l.text) + 1
	}
	if why == "" && size > docsMaxDiagram {
		why = fmt.Sprintf("it would be %d bytes, more than the %d Mermaid draws by default", size, docsMaxDiagram)
	}
	if why != "" {
		d.g.find(CodeDocsDiagramOmitted, contract.SeverityInfo, src, "the docs diagram of "+oneLineText(src.Label)+" is left out: "+why)
		pg.line(src, mdText("The diagram is left out: "+why+". The tables are complete."))
		pg.blank(src)
		return
	}
	pg.line(src, "```mermaid")
	for _, l := range ls {
		pg.line(l.src, l.text)
	}
	pg.line(src, "```")
	pg.blank(src)
}

func (d *docs) stateDiagram(pg *docsPage, c *model.Context, o *model.Object, mc *model.Machine, src *Source) {
	if len(mc.States) == 0 && len(mc.Transitions) == 0 {
		return
	}
	if n, e := len(mc.States), len(mc.Transitions); n > docsMaxStates || e > docsMaxEdges {
		// Not built at all: past the caps it would only be dropped.
		d.diagram(pg, src, nil, fmt.Sprintf("%d states and %d transitions are more than the %d states or %d edges Mermaid draws by default", n, e, docsMaxStates, docsMaxEdges))
		return
	}
	g := d.g
	ids := map[string]string{}
	ls := []docsLine{{src, "stateDiagram-v2"}}
	declare := func(name string, s *Source) string {
		if id, ok := ids[name]; ok {
			return id
		}
		id := "s" + strconv.Itoa(len(ids)+1)
		ids[name] = id
		ls = append(ls, docsLine{s, `  state "` + label(name) + `" as ` + id})
		return id
	}
	for _, st := range mc.States {
		declare(st.Name, g.src.state(c, o, mc, st))
	}
	for _, t := range mc.Transitions {
		ts := g.src.transition(c, o, mc, t)
		declare(t.From, ts)
		declare(t.To, ts)
	}
	for _, st := range mc.States {
		if st.Initial {
			ls = append(ls, docsLine{g.src.state(c, o, mc, st), "  [*] --> " + ids[st.Name]})
		}
	}
	for _, t := range mc.Transitions {
		label := t.Event
		if label == "" {
			label = t.Command
		}
		if t.Guard != "" {
			label += " [" + t.Guard + "]"
		}
		if fs := t.EffectFields(); len(fs) > 0 {
			var es []string
			for _, f := range fs {
				es = append(es, f+" = "+t.Effects[f])
			}
			label += " / " + strings.Join(es, ", ")
		}
		edge := "  " + ids[t.From] + " --> " + ids[t.To]
		if l := mmdText(label); l != "" {
			edge += " : " + l
		}
		ls = append(ls, docsLine{g.src.transition(c, o, mc, t), edge})
	}
	for _, st := range mc.States {
		if st.Terminal {
			ls = append(ls, docsLine{g.src.state(c, o, mc, st), "  " + ids[st.Name] + " --> [*]"})
		}
	}
	why := ""
	if n, e := len(ids), len(mc.Transitions); n > docsMaxStates || e > docsMaxEdges {
		why = fmt.Sprintf("%d states and %d transitions are more than the %d states or %d edges Mermaid draws by default", n, e, docsMaxStates, docsMaxEdges)
	}
	d.diagram(pg, src, ls, why)
}

func cases(r *model.Rule) string {
	if len(r.Tests) == 0 {
		return ""
	}
	pass, fail := 0, 0
	for _, t := range r.Tests {
		if t.Expect == "fail" {
			fail++
		} else {
			pass++
		}
	}
	return fmt.Sprintf("%d: %d pass, %d fail", len(r.Tests), pass, fail)
}

func (d *docs) rules(pg *docsPage, c *model.Context, o *model.Object) {
	g, name := d.g, pg.name
	src := g.src.object(c, o)
	pg.line(src, "#### Rules")
	pg.blank(src)
	var rows [][]string
	var srcs []*Source
	var names []string
	var rsrcs [][]model.Source
	for _, r := range o.Rules {
		sev := r.Severity
		if sev == "" {
			sev = "error"
		}
		expr := ""
		if r.Expression != "" {
			expr = mdCode(r.Expression)
		}
		var rs []string
		for _, id := range r.Requirements {
			rs = append(rs, d.reqLink(name, id))
		}
		rows = append(rows, []string{anchorTag(d.anchor[r]) + mdText(r.ID), mdText(sev), model.ObjectRuleEnforcement(r.Expression), expr,
			mdText(r.Message), strings.Join(rs, ", "), cases(r)})
		rsrc := g.src.rule(c, o, r)
		srcs = append(srcs, rsrc)
		names = append(names, mdText(clip(r.ID)))
		rsrcs = append(rsrcs, r.Sources)
	}
	pg.table(src, []string{"Rule", "Severity", "Enforcement", "Expression", "Message", "Requirements", "Cases"}, rows, srcs)
	d.namedSources(pg, src, "Rule sources", names, rsrcs, srcs)
}

func codes(names []string) string {
	var out []string
	for _, n := range names {
		out = append(out, mdCode(n))
	}
	return strings.Join(out, ", ")
}

func (d *docs) flow(pg *docsPage, c *model.Context, f *model.Flow) {
	g, name := d.g, pg.name
	src := g.src.flow(c, f)
	pg.line(src, "### "+anchorTag(d.anchor[f])+"Flow "+mdText(f.Name))
	pg.blank(src)
	if len(f.Requirements) > 0 {
		var rs []string
		for _, id := range f.Requirements {
			rs = append(rs, d.reqLink(name, id))
		}
		pg.line(src, "Requirements "+strings.Join(rs, ", "))
		pg.blank(src)
	}
	pg.prose(src, f.Description)
	d.sources(pg, src, "Sources", f.Sources)
	d.instances(pg, f, src)
	d.sequence(pg, c, f, src)
	d.steps(pg, c, f, src)
	d.interruptions(pg, f, src)
}

func (d *docs) instances(pg *docsPage, f *model.Flow, src *Source) {
	if len(f.Instances) == 0 {
		return
	}
	var rows [][]string
	for _, in := range f.Instances {
		with := ""
		if len(in.With) > 0 {
			with = withJSON(in.With)
		}
		rows = append(rows, []string{mdCode(in.Name), d.objLink(pg.name, d.g.r.FlowObject(f, in.Aggregate), mdText(in.Aggregate)),
			mdText(in.Start), with, yes(in.Shared)})
	}
	pg.table(src, []string{"Instance", "Aggregate", "Start", "With", "Shared"}, rows, nil)
}

// withJSON is an instance's with: as compact JSON (keys sorted, <, > and
// & as they are), or a note saying it is not JSON.
func withJSON(v map[string]any) string {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return mdText("(not shown: " + err.Error() + ")")
	}
	return mdCode(strings.TrimSuffix(b.String(), "\n"))
}

func (d *docs) steps(pg *docsPage, c *model.Context, f *model.Flow, src *Source) {
	if len(f.Steps) == 0 {
		return
	}
	g, name := d.g, pg.name
	var rows [][]string
	var srcs []*Source
	var names []string
	var ssrcs [][]model.Source
	for _, s := range f.Steps {
		by := ""
		if ts := s.Targets(); len(ts) > 0 {
			by = codes(ts)
		} else if s.Aggregate != "" {
			by = d.objLink(name, g.r.FlowObject(f, s.Aggregate), mdText(s.Aggregate))
		}
		var locks []string
		if len(s.Holds) > 0 {
			locks = append(locks, "holds "+codes(s.Holds))
		}
		if len(s.Releases) > 0 {
			locks = append(locks, "releases "+codes(s.Releases))
		}
		if len(locks) > 0 {
			by = strings.TrimSpace(by + " (" + strings.Join(locks, "; ") + ")")
		}
		rows = append(rows, []string{mdCode(s.Command), mdText(s.Actor), by, d.objLink(name, g.r.FlowObject(f, s.Event), mdText(s.Event)), mdText(s.Policy)})
		srcs = append(srcs, g.src.step(c, f, s))
		names = append(names, mdCode(clip(s.Command)))
		ssrcs = append(ssrcs, s.Sources)
	}
	pg.table(src, []string{"Step", "Actor", "Handled by", "Event", "Policy"}, rows, srcs)
	if slices.ContainsFunc(f.Steps, func(s *model.Step) bool { return len(s.Failures) > 0 }) {
		pg.line(src, "Failure paths:")
		pg.blank(src)
		for i, s := range f.Steps {
			for _, fl := range s.Failures {
				pg.line(srcs[i], d.failureItem(name, f, s, fl))
			}
		}
		pg.blank(src)
	}
	d.namedSources(pg, src, "Step sources", names, ssrcs, srcs)
}

func (d *docs) failureItem(from string, f *model.Flow, s *model.Step, fl *model.Failure) string {
	item := "- " + mdCode(clip(s.Command)) + ": " + mdText(fl.When)
	if fl.Event != "" {
		item += " — " + d.objLink(from, d.g.r.FlowObject(f, fl.Event), mdText(fl.Event))
		if ts := fl.Targets(); len(ts) > 0 {
			item += " to " + codes(ts)
		}
	}
	if fl.Compensation != "" {
		item += "; compensation: " + mdText(fl.Compensation)
	}
	return item
}

func (d *docs) interruptions(pg *docsPage, f *model.Flow, src *Source) {
	if len(f.Interruptions) == 0 {
		return
	}
	var rows [][]string
	for _, it := range f.Interruptions {
		to := "every instance"
		if ts := it.Targets(); len(ts) > 0 {
			to = codes(ts)
		}
		rows = append(rows, []string{mdText(it.When), d.objLink(pg.name, d.g.r.FlowObject(f, it.Event), mdText(it.Event)), to, mdText(it.Compensation)})
	}
	pg.line(src, "Interruptions, at any step:")
	pg.blank(src)
	pg.table(src, []string{"When", "Event", "Delivered to", "Compensation"}, rows, nil)
}

// seqDiagram is a flow's sequence diagram being built: participants by
// key (actor, the flow, an instance, an aggregate), the lines, and how
// many are messages. It stops as soon as either passes its cap (over):
// nothing after that is built, so a flow whose failures or interruptions
// reach every instance costs at most the caps, not their product.
type seqDiagram struct {
	ids      map[string]string
	ls       []docsLine
	messages int
	over     bool
}

func (q *seqDiagram) part(key, label string, s *Source) string {
	if id, ok := q.ids[key]; ok {
		return id
	}
	if q.over || len(q.ids) >= docsMaxParticipants {
		q.over = true
		return "p1"
	}
	id := "p" + strconv.Itoa(len(q.ids)+1)
	q.ids[key] = id
	q.ls = append(q.ls, docsLine{s, "  participant " + id + " as " + orName(mmdText(label), "?")})
	return id
}

func (q *seqDiagram) instance(name string, s *Source) string { return q.part("inst\x00"+name, name, s) }

func (q *seqDiagram) add(s *Source, text string) {
	if q.over || q.messages >= docsMaxMessages {
		q.over = true
		return
	}
	q.ls = append(q.ls, docsLine{s, text})
	q.messages++
}

// label is model text as a Mermaid label, never empty.
func label(s string) string { return orName(mmdText(s), "?") }

// targets are the participants a step names: its instances, else its
// aggregate.
func (q *seqDiagram) targets(s *model.Step, ss *Source) []string {
	var out []string
	for _, n := range s.Targets() {
		if q.over {
			return out
		}
		out = append(out, q.instance(n, ss))
	}
	if len(out) == 0 && s.Aggregate != "" {
		out = append(out, q.part("agg\x00"+s.Aggregate, s.Aggregate, ss))
	}
	return out
}

// declare names every participant before the first message: actors in
// step order (the flow itself for a step with none), the instances, then
// aggregates and instances no declaration names.
func (q *seqDiagram) declare(g *generator, c *model.Context, f *model.Flow, src *Source) {
	for _, s := range f.Steps {
		if s.Actor != "" {
			q.part("actor\x00"+s.Actor, s.Actor, g.src.step(c, f, s))
		} else {
			q.part("flow", f.Name, src)
		}
	}
	for _, in := range f.Instances {
		if q.over {
			return
		}
		q.part("inst\x00"+in.Name, in.Name+": "+in.Aggregate, src)
	}
	for _, s := range f.Steps {
		ss := g.src.step(c, f, s)
		q.targets(s, ss)
		for _, fl := range s.Failures {
			for _, n := range fl.Targets() {
				if q.over {
					return
				}
				q.instance(n, ss)
			}
		}
	}
	for _, it := range f.Interruptions {
		for _, n := range it.Targets() {
			if q.over {
				return
			}
			q.instance(n, src)
		}
	}
}

func (q *seqDiagram) step(s *model.Step, ss *Source, from string) {
	ts := q.targets(s, ss)
	if len(ts) == 0 {
		q.add(ss, "  Note over "+from+": "+label(s.Command))
	}
	for _, t := range ts {
		if q.over {
			return
		}
		q.add(ss, "  "+from+"->>"+t+": "+label(s.Command))
	}
	switch {
	case s.Event == "" || len(ts) == 0:
	case len(ts) == 1:
		q.add(ss, "  "+ts[0]+"-->>"+from+": "+label(s.Event))
	default:
		q.add(ss, "  Note over "+ts[0]+","+ts[len(ts)-1]+": "+label(s.Event)+" #40;together#41;")
	}
	for _, fl := range s.Failures {
		if q.over {
			return
		}
		q.failure(fl, ts, ss, from)
	}
}

func (q *seqDiagram) failure(fl *model.Failure, ts []string, ss *Source, from string) {
	q.add(ss, "  opt Failure: "+label(fl.When))
	fts := ts
	if n := fl.Targets(); len(n) > 0 {
		fts = nil
		for _, x := range n {
			if q.over {
				return
			}
			fts = append(fts, q.instance(x, ss))
		}
	}
	if fl.Event != "" {
		for _, t := range fts {
			if q.over {
				return
			}
			q.add(ss, "  "+from+"--x"+t+": "+label(fl.Event))
		}
	}
	at := from
	if len(fts) > 0 {
		at = fts[0]
	}
	q.add(ss, "  Note over "+at+": "+label(orName(fl.Compensation, "No compensation")))
	q.add(ss, "  end")
}

func (q *seqDiagram) interruption(f *model.Flow, it *model.Interruption, src *Source) {
	q.add(src, "  opt Interruption #40;any step#41;: "+label(it.When))
	first := "p1"
	note := func(t string) bool {
		if first == "p1" {
			first = t
		}
		if it.Event != "" {
			q.add(src, "  Note over "+t+": "+label(it.Event))
		}
		return !q.over
	}
	if ts := it.Targets(); len(ts) > 0 {
		for _, n := range ts {
			if !note(q.instance(n, src)) {
				return
			}
		}
	} else {
		for _, in := range f.Instances {
			if !note(q.ids["inst\x00"+in.Name]) {
				return
			}
		}
	}
	q.add(src, "  Note over "+first+": "+label(orName(it.Compensation, "No compensation")))
	q.add(src, "  end")
}

func (d *docs) sequence(pg *docsPage, c *model.Context, f *model.Flow, src *Source) {
	if len(f.Steps) == 0 {
		return
	}
	q := d.buildSequence(c, f, src)
	why := ""
	if q.over {
		why = fmt.Sprintf("it has more than the %d participants or %d messages it draws", docsMaxParticipants, docsMaxMessages)
	}
	d.diagram(pg, src, q.ls, why)
}

// buildSequence builds a flow's diagram, stopping at the caps.
func (d *docs) buildSequence(c *model.Context, f *model.Flow, src *Source) *seqDiagram {
	g := d.g
	q := &seqDiagram{ids: map[string]string{}, ls: []docsLine{{src, "sequenceDiagram"}}}
	q.declare(g, c, f, src)
	for _, s := range f.Steps {
		if q.over {
			break
		}
		from := q.ids["flow"]
		if s.Actor != "" {
			from = q.ids["actor\x00"+s.Actor]
		}
		q.step(s, g.src.step(c, f, s), from)
	}
	for _, it := range f.Interruptions {
		if q.over {
			break
		}
		q.interruption(f, it, src)
	}
	return q
}

func (d *docs) glossaryPage() *docsPage {
	g, src := d.g, d.g.src.project
	pg := d.newPage("glossary.md")
	pg.line(src, "# Glossary")
	pg.blank(src)
	pg.line(src, "The terms of "+mdLink(mdText(g.p.Name), "README.md")+".")
	pg.blank(src)
	for _, t := range g.p.Glossary {
		ts := g.src.term(t)
		pg.line(ts, "## "+anchorTag(d.terms[t])+mdText(t.Name))
		pg.blank(ts)
		pg.prose(ts, t.Definition)
		list := func(label string, ws []string) {
			if len(ws) == 0 {
				return
			}
			var out []string
			for _, w := range ws {
				out = append(out, mdText(w))
			}
			pg.line(ts, label+": "+strings.Join(out, ", "))
			pg.blank(ts)
		}
		list("Synonyms", t.Synonyms)
		list("Avoid", t.Forbidden)
		d.sources(pg, ts, "Sources", t.Sources)
	}
	return pg
}

func (d *docs) requirementsPage() *docsPage {
	g, src := d.g, d.g.src.project
	pg := d.newPage("requirements.md")
	pg.line(src, "# Requirements")
	pg.blank(src)
	pg.line(src, "The requirements of "+mdLink(mdText(g.p.Name), "README.md")+".")
	pg.blank(src)
	var rows [][]string
	var srcs []*Source
	for _, q := range g.p.Requirements {
		ext := ""
		if q.ExternalID != "" {
			ext = mdCode(q.ExternalID)
		}
		rows = append(rows, []string{d.reqLink("requirements.md", q.ID), mdText(q.Title), mdText(q.Status), ext})
		srcs = append(srcs, g.src.requirement(q))
	}
	pg.table(src, []string{"ID", "Title", "Status", "External ID"}, rows, srcs)
	seen := map[string]bool{}
	for _, q := range g.p.Requirements {
		qs := g.src.requirement(q)
		a := d.reqs[q.ID]
		tag := ""
		if !seen[q.ID] {
			tag = anchorTag(a)
			seen[q.ID] = true
		}
		pg.line(qs, "## "+tag+mdText(q.ID)+" "+mdText(q.Title))
		pg.blank(qs)
		meta := "Status " + mdText(q.Status)
		if q.ExternalID != "" {
			meta += " · external ID " + mdCode(q.ExternalID)
		}
		pg.line(qs, meta)
		pg.blank(qs)
		pg.prose(qs, q.Body)
		if len(q.Acceptance) > 0 {
			pg.line(qs, "Acceptance:")
			pg.blank(qs)
			for _, a := range q.Acceptance {
				pg.line(qs, "- "+mdText(a))
			}
			pg.blank(qs)
		}
		d.sources(pg, qs, "Sources", q.Sources)
		if bl := d.linked[q.ID]; len(bl) > 0 && tag != "" {
			pg.line(qs, "Linked from:")
			pg.blank(qs)
			for _, b := range bl {
				pg.line(b.src, "- "+mdLink(mdText(b.text), b.target))
			}
			pg.blank(qs)
		}
	}
	return pg
}
