package model

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"math"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/SandwichLabs/domainforge/internal/contract"
)

// rendered is one file as it should be. from is the file its element was
// loaded from, when that differs (a rename); verify parses data back,
// compares it with the model, and records the elements' new positions.
type rendered struct {
	path   string
	from   string
	data   []byte
	verify func(data []byte) string
}

func render(p *Project, fsys fs.FS) ([]rendered, error) {
	r := Resolve(p)
	var files []rendered
	add := func(file, from string, n *yaml.Node, verify func([]byte) string) error {
		data, err := encode(n)
		if err != nil {
			return &contract.Error{Exit: contract.ExitInternal, Err: err, Problems: []contract.Problem{{
				Code: CodeRenderMismatch, Severity: contract.SeverityError, Location: file,
				Message: fmt.Sprintf("render %s: %v", file, err),
			}}}
		}
		if from == file {
			from = ""
		}
		files = append(files, rendered{path: file, from: from, data: data, verify: verify})
		return nil
	}
	if p.GlossaryInDir() {
		if err := renderTermShards(p, add); err != nil {
			return nil, err
		}
	} else if err := add(GlossaryFile, "", renderGlossary(p), verifyGlossary(p)); err != nil {
		return nil, err
	}
	if p.RequirementsInDir() {
		if err := renderRequirementShards(p, add); err != nil {
			return nil, err
		}
	} else if err := add(RequirementsFile, "", renderRequirements(p), verifyRequirements(p)); err != nil {
		return nil, err
	}
	for _, c := range p.Contexts {
		from := c.Pos.File
		if err := add(ContextFile(c), from, renderContext(p, r, c), verifyContext(c)); err != nil {
			return nil, err
		}
		for _, o := range c.Objects {
			from := o.Pos.File
			if err := add(ObjectFile(c, o), from, renderObject(p, r, c, o), verifyObject(o)); err != nil {
				return nil, err
			}
		}
		for _, f := range c.Flows {
			from := f.Pos.File
			if err := add(FlowFile(c, f), from, renderFlow(p, r, c, f), verifyFlow(f)); err != nil {
				return nil, err
			}
		}
	}
	current, err := readOptional(fsys, ProjectFile)
	if err != nil {
		return nil, err
	}
	if current == nil {
		current = p.seed
	}
	pf, err := renderProjectFile(current, p)
	if err != nil {
		return nil, err
	}
	files = append(files, rendered{path: ProjectFile, data: pf, verify: verifyProject(p)})
	slices.SortFunc(files, func(a, b rendered) int { return strings.Compare(a.path, b.path) })
	return files, nil
}

// sameJSON compares two values as their JSON: what people write, with
// positions left out and nil and empty lists alike.
func sameJSON(a, b any) bool {
	x, errA := json.Marshal(a)
	y, errB := json.Marshal(b)
	return errA == nil && errB == nil && bytes.Equal(x, y)
}

// readBack parses one rendered file strictly, as Load would.
func readBack(data []byte) (*yaml.Node, decoder, func() string) {
	var probs []contract.Problem
	d := decoder{probs: &probs}
	root := d.parse(data)
	return root, d, func() string {
		if len(probs) > 0 {
			return probs[0].Message
		}
		return ""
	}
}

func verifyObject(o *Object) func([]byte) string {
	return func(data []byte) string {
		root, d, failed := readBack(data)
		got := decodeObject(d, root)
		if msg := failed(); msg != "" {
			return msg
		}
		if !sameJSON(got, o) {
			return "object " + o.Name + " reads back differently"
		}
		o.Pos.Line = got.Pos.Line
		for i, f := range o.Fields {
			f.Pos.Line = got.Fields[i].Pos.Line
		}
		for i, m := range o.Machines {
			gm := got.Machines[i]
			m.Pos.Line = gm.Pos.Line
			for j, st := range m.States {
				st.Pos.Line = gm.States[j].Pos.Line
			}
			for j, t := range m.Transitions {
				t.Pos.Line = gm.Transitions[j].Pos.Line
			}
		}
		for i, rl := range o.Rules {
			rl.Pos.Line = got.Rules[i].Pos.Line
			for j, t := range rl.Tests {
				t.Pos.Line = got.Rules[i].Tests[j].Pos.Line
			}
		}
		return ""
	}
}

func verifyFlow(f *Flow) func([]byte) string {
	return func(data []byte) string {
		root, d, failed := readBack(data)
		got := decodeFlow(d, root)
		if msg := failed(); msg != "" {
			return msg
		}
		if !sameJSON(got, f) {
			return "flow " + f.Name + " reads back differently"
		}
		f.Pos.Line = got.Pos.Line
		for i, s := range f.Steps {
			s.Pos.Line = got.Steps[i].Pos.Line
		}
		return ""
	}
}

func verifyContext(c *Context) func([]byte) string {
	return func(data []byte) string {
		root, d, failed := readBack(data)
		got, _ := decodeContext(d, root)
		if msg := failed(); msg != "" {
			return msg
		}
		want := *c
		want.Objects, want.Flows = nil, nil
		if !sameJSON(got, &want) {
			return "context " + c.Name + " reads back differently"
		}
		c.Pos.Line = got.Pos.Line
		for i, r := range c.Relations {
			r.Pos.Line = got.Relations[i].Pos.Line
		}
		return ""
	}
}

func verifyGlossary(p *Project) func([]byte) string { return verifyTerms(p.Glossary, "") }

// verifyTerms checks one glossary file or shard (shard: its name, set on
// what reads back before comparing).
func verifyTerms(terms []*Term, shard string) func([]byte) string {
	return func(data []byte) string {
		root, d, failed := readBack(data)
		got := decodeGlossary(d, root)
		if msg := failed(); msg != "" {
			return msg
		}
		for _, t := range got {
			t.Shard = shard
		}
		if !sameJSON(got, terms) && (len(got) > 0 || len(terms) > 0) {
			return "the glossary reads back differently"
		}
		for i, t := range terms {
			t.Pos.Line = got[i].Pos.Line
		}
		return ""
	}
}

func verifyRequirements(p *Project) func([]byte) string { return verifyReqs(p.Requirements, "") }

func verifyReqs(reqs []*Requirement, shard string) func([]byte) string {
	return func(data []byte) string {
		root, d, failed := readBack(data)
		got := decodeRequirements(d, root)
		if msg := failed(); msg != "" {
			return msg
		}
		for _, q := range got {
			q.Shard = shard
		}
		if !sameJSON(got, reqs) && (len(got) > 0 || len(reqs) > 0) {
			return "the requirements read back differently"
		}
		for i, q := range reqs {
			q.Pos.Line = got[i].Pos.Line
		}
		return ""
	}
}

func verifyProject(p *Project) func([]byte) string {
	return func(data []byte) string {
		root, d, failed := readBack(data)
		top := d.mapping(root, ProjectFile)
		if msg := failed(); msg != "" {
			return msg
		}
		got := decodeProject(d, top)
		if msg := failed(); msg != "" {
			return msg
		}
		if got.Name != p.Name || got.Namespace != p.Namespace || got.SchemaorgVersion != p.SchemaorgVersion || got.URI != p.URI {
			return "project: or meta: reads back differently"
		}
		for _, t := range p.Gen {
			var g *GenTarget
			if i := slices.IndexFunc(got.Gen, func(g *GenTarget) bool { return g.Name == t.Name }); i >= 0 {
				g = got.Gen[i]
			}
			if !genTargetEqual(t, g) {
				return "gen." + t.Name + " reads back differently"
			}
		}
		p.Pos.Line = got.Pos.Line
		return ""
	}
}

func renderGlossary(p *Project) *yaml.Node { return renderTerms(p, p.Glossary, GlossaryFile) }

// renderTerms renders a glossary file or one shard of it.
func renderTerms(p *Project, list []*Term, file string) *yaml.Node {
	root := mapNode()
	terms := seqNode(len(list) == 0)
	uris := &orderedMap{}
	for _, t := range list {
		m := mapNode()
		putStr(m, "name", t.Name)
		putStr(m, "definition", t.Definition)
		putStrs(m, "synonyms", t.Synonyms, true)
		putStrs(m, "forbidden", t.Forbidden, true)
		putSources(m, t.Sources)
		terms.Content = append(terms.Content, m)
		t.URI = TermURI(p, t)
		t.Pos = Pos{File: file}
		uris.set(t.Name, t.URI)
	}
	put(root, "terms", terms)
	if len(uris.keys) > 0 {
		meta := mapNode()
		put(meta, "terms", uris.node())
		putMeta(root, meta)
	}
	return root
}

func renderRequirements(p *Project) *yaml.Node { return renderReqs(p.Requirements, RequirementsFile) }

// renderReqs renders a requirements file or one shard of it.
func renderReqs(list []*Requirement, file string) *yaml.Node {
	root := mapNode()
	reqs := seqNode(len(list) == 0)
	for _, q := range list {
		m := mapNode()
		putStr(m, "id", q.ID)
		putStr(m, "external_id", q.ExternalID)
		putStr(m, "title", q.Title)
		putStr(m, "status", q.Status)
		putStr(m, "body", q.Body)
		putStrs(m, "acceptance", q.Acceptance, false)
		putSources(m, q.Sources)
		reqs.Content = append(reqs.Content, m)
		q.Pos = Pos{File: file}
	}
	put(root, "requirements", reqs)
	return root
}

func renderContext(p *Project, r *Resolution, c *Context) *yaml.Node {
	root := mapNode()
	putStr(root, "name", c.Name)
	putStr(root, "description", c.Description)
	putSources(root, c.Sources)
	refs := &orderedMap{}
	if len(c.Relations) > 0 {
		rels := seqNode(false)
		for _, rel := range c.Relations {
			m := mapNode()
			putStr(m, "to", rel.To)
			putStr(m, "kind", rel.Kind)
			putStr(m, "role", rel.Role)
			putStr(m, "note", rel.Note)
			rels.Content = append(rels.Content, m)
			rel.Pos = Pos{File: ContextFile(c)}
			if t := r.Context(c, rel.To); t != nil {
				refs.set(rel.To, ContextURI(p, t))
			}
		}
		put(root, "relations", rels)
	}
	c.URI = ContextURI(p, c)
	c.Refs = refs.asMap()
	c.Pos = Pos{File: ContextFile(c)}
	meta := mapNode()
	putStr(meta, "uri", c.URI)
	if len(refs.keys) > 0 {
		put(meta, "refs", refs.node())
	}
	putMeta(root, meta)
	return root
}

func renderObject(p *Project, r *Resolution, c *Context, o *Object) *yaml.Node {
	file := ObjectFile(c, o)
	root := mapNode()
	putStr(root, "name", o.Name)
	putStr(root, "kind", o.Kind)
	putStr(root, "aggregate", o.Aggregate)
	putStr(root, "description", o.Description)
	putStr(root, "schema", o.Schema)
	putStrs(root, "requirements", o.Requirements, true)
	putSources(root, o.Sources)
	fieldURIs := &orderedMap{}
	if len(o.Fields) > 0 {
		fields := seqNode(false)
		for _, f := range o.Fields {
			fields.Content = append(fields.Content, renderField(f))
			f.URI = FieldURI(p, c, o, f)
			f.Pos = Pos{File: file}
			fieldURIs.set(f.Name, f.URI)
		}
		put(root, "fields", fields)
	}
	machineMeta := renderMachines(p, c, o, root)
	ruleURIs := renderRules(p, c, o, root)
	refs := &orderedMap{}
	for _, n := range objectNames(o) {
		if t := r.Object(o, n.name); t != nil {
			refs.set(n.name, r.ObjectURIOf(t))
		} else if old, ok := o.Refs[n.name]; ok && r.unloadedImport(n.name) {
			refs.set(n.name, old) // its import is not loaded here: keep it
		}
	}
	for _, id := range objectRequirements(o) {
		if uri := r.RequirementURIOf(id); uri != "" {
			refs.set(id, uri)
		} else if old, ok := o.Refs[id]; ok && r.unloadedImport(id) {
			refs.set(id, old)
		}
	}
	o.URI = ObjectURI(p, c, o)
	o.Refs = refs.asMap()
	o.Pos = Pos{File: file}
	meta := mapNode()
	putStr(meta, "uri", o.URI)
	if len(fieldURIs.keys) > 0 {
		put(meta, "fields", fieldURIs.node())
	}
	if len(machineMeta.Content) > 0 {
		put(meta, "machines", machineMeta)
	}
	if len(ruleURIs.keys) > 0 {
		put(meta, "rules", ruleURIs.node())
	}
	if len(refs.keys) > 0 {
		put(meta, "refs", refs.node())
	}
	putMeta(root, meta)
	return root
}

// renderMachines adds o's machines to root and returns their meta.
func renderMachines(p *Project, c *Context, o *Object, root *yaml.Node) *yaml.Node {
	file := ObjectFile(c, o)
	meta := mapNode()
	if len(o.Machines) == 0 {
		return meta
	}
	machines := seqNode(false)
	for _, m := range o.Machines {
		machines.Content = append(machines.Content, renderMachine(m))
		m.URI = MachineURI(p, c, o, m)
		m.Pos = Pos{File: file}
		states, trans := &orderedMap{}, &orderedMap{}
		for _, st := range m.States {
			st.URI = StateURI(p, c, o, m, st)
			st.Pos = Pos{File: file}
			states.set(st.Name, st.URI)
		}
		for _, t := range m.Transitions {
			t.URI = TransitionURI(p, c, o, m, t)
			t.Pos = Pos{File: file}
			trans.set(t.Key(), t.URI)
		}
		mm := mapNode()
		putStr(mm, "uri", m.URI)
		if len(states.keys) > 0 {
			put(mm, "states", states.node())
		}
		if len(trans.keys) > 0 {
			put(mm, "transitions", trans.node())
		}
		put(meta, m.Name, mm)
	}
	put(root, "machines", machines)
	return meta
}

// renderRules adds o's rules to root and returns their meta URIs.
func renderRules(p *Project, c *Context, o *Object, root *yaml.Node) *orderedMap {
	file := ObjectFile(c, o)
	uris := &orderedMap{}
	if len(o.Rules) == 0 {
		return uris
	}
	rules := seqNode(false)
	for _, rl := range o.Rules {
		rules.Content = append(rules.Content, renderRule(rl))
		rl.URI = RuleURI(p, c, o, rl)
		rl.Pos = Pos{File: file}
		for _, t := range rl.Tests {
			t.Pos = Pos{File: file}
		}
		uris.set(rl.ID, rl.URI)
	}
	put(root, "rules", rules)
	return uris
}

// objectRequirements lists the requirement IDs an object file links: the
// object's own, then its rules', each once.
func objectRequirements(o *Object) []string {
	var out []string
	seen := map[string]bool{}
	add := func(ids []string) {
		for _, id := range ids {
			if !seen[id] {
				seen[id] = true
				out = append(out, id)
			}
		}
	}
	add(o.Requirements)
	for _, r := range o.Rules {
		add(r.Requirements)
	}
	return out
}

func renderField(f *Field) *yaml.Node {
	m := mapNode()
	putStr(m, "name", f.Name)
	putStr(m, "type", f.Type)
	putTrue(m, "required", f.Required)
	putTrue(m, "identity", f.Identity)
	putStr(m, "description", f.Description)
	putStr(m, "schema", f.Schema)
	putTrue(m, "custom", f.Custom)
	putStrs(m, "enum", f.Enum, true)
	putNumber(m, "min", f.Min)
	putNumber(m, "max", f.Max)
	putCount(m, "scale", f.Scale)
	putCount(m, "min_length", f.MinLength)
	putCount(m, "max_length", f.MaxLength)
	putStr(m, "pattern", f.Pattern)
	putStr(m, "format", f.Format)
	putSources(m, f.Sources)
	return m
}

// putNumber writes a bound: integers without a decimal point.
func putNumber(m *yaml.Node, key string, v *float64) {
	if v != nil {
		put(m, key, numberNode(*v))
	}
}

func numberNode(v float64) *yaml.Node {
	if v == math.Trunc(v) && math.Abs(v) < 1e15 {
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: strconv.FormatInt(int64(v), 10)}
	}
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!float", Value: formatFloat(v)}
}

func putCount(m *yaml.Node, key string, v *int) {
	if v != nil {
		put(m, key, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: strconv.Itoa(*v)})
	}
}

func renderMachine(m *Machine) *yaml.Node {
	n := mapNode()
	putStr(n, "name", m.Name)
	putStr(n, "field", m.Field)
	putStr(n, "description", m.Description)
	putSources(n, m.Sources)
	if len(m.States) > 0 {
		states := seqNode(false)
		for _, s := range m.States {
			sn := mapNode()
			putStr(sn, "name", s.Name)
			putTrue(sn, "initial", s.Initial)
			putTrue(sn, "terminal", s.Terminal)
			putStr(sn, "description", s.Description)
			states.Content = append(states.Content, sn)
		}
		put(n, "states", states)
	}
	if len(m.Transitions) > 0 {
		trans := seqNode(false)
		for _, t := range m.Transitions {
			tn := mapNode()
			putStr(tn, "from", t.From)
			putStr(tn, "to", t.To)
			putStr(tn, "event", t.Event)
			putStr(tn, "command", t.Command)
			putStr(tn, "guard", t.Guard)
			putStrMap(tn, "effects", t.Effects)
			putStrs(tn, "actions", t.Actions, false)
			putStr(tn, "description", t.Description)
			putSources(tn, t.Sources)
			trans.Content = append(trans.Content, tn)
		}
		put(n, "transitions", trans)
	}
	return n
}

func renderRule(r *Rule) *yaml.Node {
	n := mapNode()
	putStr(n, "id", r.ID)
	putStr(n, "severity", r.Severity)
	putStr(n, "expression", r.Expression)
	putStr(n, "message", r.Message)
	putStrs(n, "requirements", r.Requirements, true)
	putSources(n, r.Sources)
	if len(r.Tests) > 0 {
		tests := seqNode(false)
		for _, t := range r.Tests {
			tn := mapNode()
			putStr(tn, "name", t.Name)
			putStr(tn, "expect", t.Expect)
			if t.Payload != nil {
				put(tn, "payload", payloadNode(t.Payload))
			}
			tests.Content = append(tests.Content, tn)
		}
		put(n, "tests", tests)
	}
	return n
}

func renderFlow(p *Project, r *Resolution, c *Context, f *Flow) *yaml.Node {
	file := FlowFile(c, f)
	root := mapNode()
	putStr(root, "name", f.Name)
	putStr(root, "description", f.Description)
	putStrs(root, "requirements", f.Requirements, true)
	putSources(root, f.Sources)
	if len(f.Instances) > 0 {
		ins := seqNode(false)
		for _, in := range f.Instances {
			n := mapNode()
			putStr(n, "name", in.Name)
			putStr(n, "aggregate", in.Aggregate)
			putStr(n, "start", in.Start)
			if len(in.With) > 0 {
				put(n, "with", payloadNode(in.With))
			}
			putTrue(n, "shared", in.Shared)
			ins.Content = append(ins.Content, n)
		}
		put(root, "instances", ins)
	}
	stepURIs := &orderedMap{}
	if len(f.Steps) > 0 {
		steps := seqNode(false)
		for _, s := range f.Steps {
			sn := mapNode()
			putStr(sn, "command", s.Command)
			putStr(sn, "actor", s.Actor)
			putStr(sn, "aggregate", s.Aggregate)
			putStr(sn, "instance", s.Instance)
			putStrs(sn, "instances", s.Instances, true)
			putStrs(sn, "holds", s.Holds, true)
			putStrs(sn, "releases", s.Releases, true)
			putStr(sn, "event", s.Event)
			putStr(sn, "policy", s.Policy)
			putSources(sn, s.Sources)
			if len(s.Failures) > 0 {
				fails := seqNode(false)
				for _, fl := range s.Failures {
					fn := mapNode()
					putStr(fn, "when", fl.When)
					putStr(fn, "event", fl.Event)
					putStr(fn, "instance", fl.Instance)
					putStrs(fn, "instances", fl.Instances, true)
					putStr(fn, "compensation", fl.Compensation)
					fails.Content = append(fails.Content, fn)
				}
				put(sn, "failures", fails)
			}
			steps.Content = append(steps.Content, sn)
			s.URI = StepURI(p, c, f, s)
			s.Pos = Pos{File: file}
			stepURIs.set(s.Command, s.URI)
		}
		put(root, "steps", steps)
	}
	if len(f.Interruptions) > 0 {
		ints := seqNode(false)
		for _, it := range f.Interruptions {
			n := mapNode()
			putStr(n, "when", it.When)
			putStr(n, "event", it.Event)
			putStr(n, "instance", it.Instance)
			putStrs(n, "instances", it.Instances, true)
			putStr(n, "compensation", it.Compensation)
			ints.Content = append(ints.Content, n)
		}
		put(root, "interruptions", ints)
	}
	refs := &orderedMap{}
	for _, n := range flowNames(f) {
		if t := r.FlowObject(f, n.name); t != nil {
			refs.set(n.name, r.ObjectURIOf(t))
		}
	}
	for _, id := range f.Requirements {
		if uri := r.RequirementURIOf(id); uri != "" {
			refs.set(id, uri)
		} else if old, ok := f.Refs[id]; ok && r.unloadedImport(id) {
			refs.set(id, old)
		}
	}
	f.URI = FlowURI(p, c, f)
	f.Refs = refs.asMap()
	f.Pos = Pos{File: file}
	meta := mapNode()
	putStr(meta, "uri", f.URI)
	if len(stepURIs.keys) > 0 {
		put(meta, "steps", stepURIs.node())
	}
	if len(refs.keys) > 0 {
		put(meta, "refs", refs.node())
	}
	putMeta(root, meta)
	return root
}
