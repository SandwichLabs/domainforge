package model

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/SandwichLabs/domainforge/internal/contract"
)

// Problem codes raised while reading a project.
const (
	CodeReservedName = "model.reserved_name"
	CodeIgnoredFile  = "model.ignored_file"
	CodeUnreadable   = "project.unreadable"
)

// Load reads a whole project from fsys, whose root is the project root.
//
// Problems that stop the project being read (a missing domainforge.yaml,
// YAML that does not parse, an unknown key, a reserved context name) come
// back together as one *contract.Error, and no project is returned, so a
// partly read model can never be saved over the files. A file that exists
// but cannot be read is a project.unreadable error (exit 4).
//
// The project remembers each file it read and its hash, so Plan can refuse
// to overwrite a file changed since, or remove one it never read.
func Load(fsys fs.FS) (*Project, error) {
	l := &loader{fsys: fsys, hashes: map[string]string{}}
	p, err := l.project()
	if err != nil {
		return nil, err
	}
	if p.GlossaryInDir() {
		p.Glossary, err = l.glossaryShards(p)
	} else {
		p.Glossary, err = l.glossary()
	}
	if err != nil {
		return nil, err
	}
	if p.RequirementsInDir() {
		p.Requirements, err = l.requirementShards(p)
	} else {
		p.Requirements, err = l.requirements()
	}
	if err != nil {
		return nil, err
	}
	if p.Contexts, err = l.contexts(); err != nil {
		return nil, err
	}
	if len(l.probs) > 0 {
		return nil, contract.Problems(contract.ExitInvalid, capProblems(l.probs))
	}
	p.loaded, p.notes = l.hashes, l.notes
	return p, nil
}

type loader struct {
	fsys   fs.FS
	probs  []contract.Problem
	notes  []contract.Problem
	hashes map[string]string
}

func (l *loader) dec(file string) decoder { return decoder{file: file, probs: &l.probs} }

// HashOf is data's SHA-256 in hex: a manifest's and a plan's file hash.
func HashOf(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// read returns a file's root node; found is false when it does not exist.
func (l *loader) read(file string) (root *yaml.Node, found bool, err error) {
	data, err := readOptional(l.fsys, file)
	if err != nil || data == nil {
		return nil, false, err
	}
	l.hashes[file] = HashOf(data)
	return l.dec(file).parse(data), true, nil
}

func unreadable(what string, err error) *contract.Error {
	return &contract.Error{Exit: contract.ExitUnavailable, Err: err, Problems: []contract.Problem{{
		Code: CodeUnreadable, Severity: contract.SeverityError,
		Message: fmt.Sprintf("cannot read %s: %v", what, err), Location: what,
	}}}
}

// readOptional returns a file's bytes, or nil when it does not exist. Any
// other failure is a project.unreadable *contract.Error.
func readOptional(fsys fs.FS, name string) ([]byte, error) {
	data, err := fs.ReadFile(fsys, name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, unreadable(name, err)
	}
	if data == nil {
		data = []byte{}
	}
	return data, nil
}

func (l *loader) project() (*Project, error) {
	root, found, err := l.read(ProjectFile)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, notAProject("there is no " + ProjectFile + " here")
	}
	d := l.dec(ProjectFile)
	top := d.mapping(root, ProjectFile) // other keys are tool config
	if len(l.probs) > 0 {
		return nil, contract.Problems(contract.ExitInvalid, l.probs)
	}
	if top["project"] == nil {
		return nil, notAProject(ProjectFile + " has no project: section")
	}
	return decodeProject(d, top), nil
}

func decodeProject(d decoder, top map[string]*yaml.Node) *Project {
	pn := top["project"]
	pv := d.mapping(pn, "project", "name", "namespace", "schemaorg_version")
	mv := d.mapping(top["meta"], "meta", "uri")
	p := &Project{
		Name:             d.str(pv["name"], "project.name"),
		Namespace:        d.str(pv["namespace"], "project.namespace"),
		SchemaorgVersion: d.str(pv["schemaorg_version"], "project.schemaorg_version"),
		URI:              d.str(mv["uri"], "meta.uri"),
		Pos:              Pos{File: d.file, Line: lineOf(pn)},
	}
	p.ID = idOf(p.URI)
	p.Gen = decodeGen(d, top["gen"])
	p.Layout = decodeLayout(d, top["layout"])
	p.SourceBase = decodeSourcesSection(d, top["sources"])
	p.Imports = decodeImports(d, top["imports"])
	return p
}

// decodeGen reads domainforge.yaml's gen: section: one mapping per target,
// keyed by its name, with enabled, output and settings. The model checks
// only the shape; internal/gen knows the targets and their settings.
func decodeGen(d decoder, n *yaml.Node) []*GenTarget {
	var out []*GenTarget
	targets := d.mapping(n, "gen")
	if len(targets) == 0 {
		return nil
	}
	// In the file's order, so problems are too; then sorted by name.
	n = deref(n)
	for i := 0; i+1 < len(n.Content); i += 2 {
		k := n.Content[i]
		name := k.Value
		v, ok := targets[name]
		if !ok || v != n.Content[i+1] {
			continue // a repeated key, reported by mapping
		}
		what := "gen." + name
		tv := d.mapping(v, what, "enabled", "output", "settings")
		t := &GenTarget{Name: name, Output: d.str(tv["output"], what+".output"), Pos: Pos{File: d.file, Line: k.Line}}
		if e := tv["enabled"]; e != nil && !isNull(deref(e)) {
			b := d.boolean(e, what+".enabled")
			t.Enabled = &b
		}
		if sn := deref(tv["settings"]); sn != nil {
			sv := d.mapping(sn, what+".settings")
			for j := 0; j+1 < len(sn.Content); j += 2 {
				key := sn.Content[j].Value
				if val, ok := sv[key]; ok && val == sn.Content[j+1] {
					if t.Settings == nil {
						t.Settings = map[string]string{}
					}
					t.Settings[key] = d.str(val, what+".settings."+key)
				}
			}
		}
		out = append(out, t)
	}
	slices.SortFunc(out, func(a, b *GenTarget) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// idOf is a URI's fragment when it is a ULID. Any other fragment counts as
// no identity (Resolve warns meta.bad_id), so the next write mints one.
func idOf(uri string) string {
	if f := Fragment(uri); IsULID(f) {
		return f
	}
	return ""
}

func notAProject(why string) *contract.Error {
	return contract.Fail(contract.ExitNotFound, CodeProjectNotFound,
		"not a DomainForge project: "+why, "domainforge init <name>")
}

func (l *loader) glossary() ([]*Term, error) {
	root, found, err := l.read(GlossaryFile)
	if err != nil || !found {
		return nil, err
	}
	return decodeGlossary(l.dec(GlossaryFile), root), nil
}

// cmpOr is a when set, else b.
func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func decodeGlossary(d decoder, root *yaml.Node) []*Term {
	terms, _ := decodeGlossaryFile(d, root)
	return terms
}

// decodeGlossaryFile reads a glossary file (or a shard): its terms, each
// with its meta.terms URI, and meta.terms itself.
func decodeGlossaryFile(d decoder, root *yaml.Node) ([]*Term, map[string]string) {
	top := d.mapping(root, cmpOr(d.file, GlossaryFile), "terms", "meta")
	uris := d.strMap(d.mapping(top["meta"], "meta", "terms")["terms"], "meta.terms")
	var terms []*Term
	for _, n := range d.seq(top["terms"], "terms") {
		v := d.mapping(n, "a term", "name", "definition", "synonyms", "forbidden", "sources")
		t := &Term{
			Name:       d.str(v["name"], "term name"),
			Definition: d.str(v["definition"], "definition"),
			Synonyms:   d.strs(v["synonyms"], "synonyms"),
			Forbidden:  d.strs(v["forbidden"], "forbidden"),
			Sources:    d.sources(v["sources"]),
			Pos:        Pos{File: d.file, Line: n.Line},
		}
		t.URI = uris[t.Name]
		t.ID = idOf(t.URI)
		terms = append(terms, t)
	}
	return terms, uris
}

func (l *loader) requirements() ([]*Requirement, error) {
	root, found, err := l.read(RequirementsFile)
	if err != nil || !found {
		return nil, err
	}
	return decodeRequirements(l.dec(RequirementsFile), root), nil
}

func decodeRequirements(d decoder, root *yaml.Node) []*Requirement {
	top := d.mapping(root, cmpOr(d.file, RequirementsFile), "requirements")
	var reqs []*Requirement
	for _, n := range d.seq(top["requirements"], "requirements") {
		v := d.mapping(n, "a requirement", "id", "external_id", "title", "status", "body", "acceptance", "sources")
		reqs = append(reqs, &Requirement{
			ID:         d.str(v["id"], "id"),
			ExternalID: d.str(v["external_id"], "external_id"),
			Sources:    d.sources(v["sources"]),
			Title:      d.str(v["title"], "title"),
			Status:     d.str(v["status"], "status"),
			Body:       d.str(v["body"], "body"),
			Acceptance: d.strs(v["acceptance"], "acceptance"),
			Pos:        Pos{File: d.file, Line: n.Line},
		})
	}
	return reqs
}

// contexts reads contexts/*/context.yaml and contexts/*/objects/*.yaml, in
// directory order. A directory with no context.yaml and no objects (what a
// context rename can leave behind) is skipped.
func (l *loader) contexts() ([]*Context, error) {
	entries, err := fs.ReadDir(l.fsys, ContextsDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, unreadable(ContextsDir, err)
	}
	var out []*Context
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		c, err := l.context(path.Join(ContextsDir, e.Name()))
		if err != nil {
			return nil, err
		}
		if c != nil {
			out = append(out, c)
		}
	}
	return out, nil
}

func (l *loader) context(dir string) (*Context, error) {
	objFiles, err := l.yamlFiles(dir+"/objects", "objects")
	if err != nil {
		return nil, err
	}
	file := dir + "/context.yaml"
	root, found, err := l.read(file)
	if err != nil {
		return nil, err
	}
	if !found {
		if flows, _ := fs.ReadDir(l.fsys, dir+"/flows"); len(objFiles) > 0 || len(flows) > 0 {
			l.dec(dir).fail(nil, "has objects or flows but no context.yaml")
		}
		return nil, nil
	}
	d := l.dec(file)
	c, top := decodeContext(d, root)
	if dirName := path.Base(dir); IsReservedContextName(dirName) {
		l.probs = append(l.probs, contract.Problem{
			Code: CodeReservedName, Severity: contract.SeverityError,
			Message:  fmt.Sprintf("the directory %s is reserved: %q and %q are URI segments, not context names; rename the directory and the context", dir, ReservedGlossary, ReservedRequirements),
			Location: dir,
		})
	} else if IsReservedContextName(c.Name) {
		l.probs = append(l.probs, reservedProblem(c.Name, Pos{File: file, Line: lineOf(top["name"])}))
	}
	for _, f := range objFiles {
		root, _, err := l.read(f)
		if err != nil {
			return nil, err
		}
		c.Objects = append(c.Objects, decodeObject(l.dec(f), root))
	}
	flowFiles, err := l.yamlFiles(dir+"/flows", "flows")
	if err != nil {
		return nil, err
	}
	for _, f := range flowFiles {
		root, _, err := l.read(f)
		if err != nil {
			return nil, err
		}
		c.Flows = append(c.Flows, decodeFlow(l.dec(f), root))
	}
	return c, nil
}

func decodeContext(d decoder, root *yaml.Node) (*Context, map[string]*yaml.Node) {
	top := d.mapping(root, "context.yaml", "name", "description", "sources", "relations", "meta")
	mv := d.mapping(top["meta"], "meta", "uri", "refs")
	c := &Context{
		Name:        d.str(top["name"], "name"),
		Description: d.str(top["description"], "description"),
		Sources:     d.sources(top["sources"]),
		URI:         d.str(mv["uri"], "meta.uri"),
		Refs:        d.strMap(mv["refs"], "meta.refs"),
		Pos:         Pos{File: d.file, Line: lineOf(root)},
	}
	c.ID = idOf(c.URI)
	for _, n := range d.seq(top["relations"], "relations") {
		v := d.mapping(n, "a relation", "to", "kind", "role", "note")
		c.Relations = append(c.Relations, &Relation{
			To:   d.str(v["to"], "to"),
			Kind: d.str(v["kind"], "kind"),
			Role: d.str(v["role"], "role"),
			Note: d.str(v["note"], "note"),
			Pos:  Pos{File: d.file, Line: n.Line},
		})
	}
	return c, top
}

func reservedProblem(name string, pos Pos) contract.Problem {
	return contract.Problem{
		Code: CodeReservedName, Severity: contract.SeverityError,
		Message:  fmt.Sprintf("context %q is reserved: %q and %q are URI segments, not context names", name, ReservedGlossary, ReservedRequirements),
		Location: location(pos, name),
	}
}

func lineOf(n *yaml.Node) int {
	if n == nil {
		return 0
	}
	return n.Line
}

// yamlFiles lists the .yaml files of a context's objects/ or flows/
// directory. A .yml file or a directory there is never read, which is
// worth knowing: it is noted.
func (l *loader) yamlFiles(dir, what string) ([]string, error) {
	singular := strings.TrimSuffix(what, "s")
	entries, err := fs.ReadDir(l.fsys, dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, unreadable(dir, err)
	}
	var out []string
	for _, e := range entries {
		name := dir + "/" + e.Name()
		switch {
		case e.IsDir():
			l.ignored(name, "is a directory; "+what+" are the .yaml files directly in "+dir)
		case strings.HasSuffix(e.Name(), ".yaml"):
			out = append(out, name)
		case strings.HasSuffix(e.Name(), ".yml"):
			l.ignored(name, "is not read: "+singular+" files end in .yaml")
		}
	}
	return out, nil
}

func (l *loader) ignored(name, why string) {
	l.notes = append(l.notes, contract.Problem{
		Code: CodeIgnoredFile, Severity: contract.SeverityInfo, Message: name + " " + why, Location: name,
	})
}

func decodeObject(d decoder, root *yaml.Node) *Object {
	top := d.mapping(root, "an object", "name", "kind", "aggregate", "description", "schema", "requirements", "sources", "fields", "machines", "rules", "meta")
	mv := d.mapping(top["meta"], "meta", "uri", "fields", "machines", "rules", "refs")
	fieldURIs := d.strMap(mv["fields"], "meta.fields")
	o := &Object{
		Name:         d.str(top["name"], "name"),
		Kind:         d.str(top["kind"], "kind"),
		Aggregate:    d.str(top["aggregate"], "aggregate"),
		Description:  d.str(top["description"], "description"),
		Schema:       d.str(top["schema"], "schema"),
		Requirements: d.strs(top["requirements"], "requirements"),
		Sources:      d.sources(top["sources"]),
		URI:          d.str(mv["uri"], "meta.uri"),
		Refs:         d.strMap(mv["refs"], "meta.refs"),
		Pos:          Pos{File: d.file, Line: lineOf(root)},
	}
	o.ID = idOf(o.URI)
	for _, n := range d.seq(top["fields"], "fields") {
		v := d.mapping(n, "a field", fieldKeys()...)
		f := &Field{
			Name:        d.str(v["name"], "field name"),
			Type:        d.str(v["type"], "type"),
			Required:    d.boolean(v["required"], "required"),
			Identity:    d.boolean(v["identity"], "identity"),
			Description: d.str(v["description"], "description"),
			Schema:      d.str(v["schema"], "schema"),
			Custom:      d.boolean(v["custom"], "custom"),
			Enum:        d.enumStrs(v["enum"], d.str(v["name"], "field name")),
			Min:         d.number(v["min"], "min"),
			Max:         d.number(v["max"], "max"),
			Scale:       d.count(v["scale"], "scale"),
			MinLength:   d.count(v["min_length"], "min_length"),
			MaxLength:   d.count(v["max_length"], "max_length"),
			Pattern:     d.str(v["pattern"], "pattern"),
			Format:      d.str(v["format"], "format"),
			Sources:     d.sources(v["sources"]),
			Pos:         Pos{File: d.file, Line: n.Line},
		}
		f.URI = fieldURIs[f.Name]
		f.ID = idOf(f.URI)
		o.Fields = append(o.Fields, f)
	}
	machineMeta := d.mapping(mv["machines"], "meta.machines")
	for _, n := range d.seq(top["machines"], "machines") {
		m := decodeMachine(d, n)
		mm := d.mapping(machineMeta[m.Name], "meta.machines."+m.Name, "uri", "states", "transitions")
		m.URI = d.str(mm["uri"], "meta.machines."+m.Name+".uri")
		m.ID = idOf(m.URI)
		stateURIs := d.strMap(mm["states"], "meta.machines."+m.Name+".states")
		for _, s := range m.States {
			s.URI = stateURIs[s.Name]
			s.ID = idOf(s.URI)
		}
		transURIs := d.strMap(mm["transitions"], "meta.machines."+m.Name+".transitions")
		for _, t := range m.Transitions {
			t.URI = transURIs[t.Key()]
			t.ID = idOf(t.URI)
		}
		o.Machines = append(o.Machines, m)
	}
	ruleURIs := d.strMap(mv["rules"], "meta.rules")
	for _, n := range d.seq(top["rules"], "rules") {
		r := decodeRule(d, n)
		r.URI = ruleURIs[r.ID]
		r.UID = idOf(r.URI)
		o.Rules = append(o.Rules, r)
	}
	return o
}

// fieldKeys are a field's keys, in the order they are written.
func fieldKeys() []string {
	return []string{"name", "type", "required", "identity", "description", "schema", "custom", "enum",
		"min", "max", "scale", "min_length", "max_length", "pattern", "format", "sources"}
}

func decodeMachine(d decoder, n *yaml.Node) *Machine {
	v := d.mapping(n, "a machine", "name", "field", "description", "sources", "states", "transitions")
	m := &Machine{
		Name:        d.str(v["name"], "machine name"),
		Field:       d.str(v["field"], "field"),
		Description: d.str(v["description"], "description"),
		Sources:     d.sources(v["sources"]),
		Pos:         Pos{File: d.file, Line: n.Line},
	}
	for _, sn := range d.seq(v["states"], "states") {
		sv := d.mapping(sn, "a state", "name", "initial", "terminal", "description")
		m.States = append(m.States, &State{
			Name:        d.str(sv["name"], "state name"),
			Initial:     d.boolean(sv["initial"], "initial"),
			Terminal:    d.boolean(sv["terminal"], "terminal"),
			Description: d.str(sv["description"], "description"),
			Pos:         Pos{File: d.file, Line: sn.Line},
		})
	}
	for _, tn := range d.seq(v["transitions"], "transitions") {
		tv := d.mapping(tn, "a transition", "from", "to", "event", "command", "guard", "effects", "actions", "description", "sources")
		m.Transitions = append(m.Transitions, &Transition{
			From:        d.str(tv["from"], "from"),
			To:          d.str(tv["to"], "to"),
			Event:       d.str(tv["event"], "event"),
			Command:     d.str(tv["command"], "command"),
			Guard:       d.str(tv["guard"], "guard"),
			Effects:     d.effectsMap(tv["effects"]),
			Actions:     d.strs(tv["actions"], "actions"),
			Description: d.str(tv["description"], "description"),
			Sources:     d.sources(tv["sources"]),
			Pos:         Pos{File: d.file, Line: tn.Line},
		})
	}
	return m
}

func decodeRule(d decoder, n *yaml.Node) *Rule {
	v := d.mapping(n, "a rule", "id", "severity", "expression", "message", "requirements", "sources", "tests")
	r := &Rule{
		ID:           d.str(v["id"], "rule id"),
		Severity:     d.str(v["severity"], "severity"),
		Expression:   d.str(v["expression"], "expression"),
		Message:      d.str(v["message"], "message"),
		Requirements: d.strs(v["requirements"], "requirements"),
		Sources:      d.sources(v["sources"]),
		Pos:          Pos{File: d.file, Line: n.Line},
	}
	for _, tn := range d.seq(v["tests"], "tests") {
		tv := d.mapping(tn, "a rule test", "name", "expect", "payload")
		r.Tests = append(r.Tests, &RuleTest{
			Name:    d.str(tv["name"], "case name"),
			Expect:  d.str(tv["expect"], "expect"),
			Payload: d.payloadMap(tv["payload"], "payload"),
			Pos:     Pos{File: d.file, Line: tn.Line},
		})
	}
	return r
}

// decodeFlow reads a flow file.
func decodeFlow(d decoder, root *yaml.Node) *Flow {
	top := d.mapping(root, "a flow", "name", "description", "requirements", "sources", "instances", "steps", "interruptions", "meta")
	mv := d.mapping(top["meta"], "meta", "uri", "steps", "refs")
	stepURIs := d.strMap(mv["steps"], "meta.steps")
	f := &Flow{
		Name:         d.str(top["name"], "name"),
		Description:  d.str(top["description"], "description"),
		Requirements: d.strs(top["requirements"], "requirements"),
		Sources:      d.sources(top["sources"]),
		URI:          d.str(mv["uri"], "meta.uri"),
		Refs:         d.strMap(mv["refs"], "meta.refs"),
		Pos:          Pos{File: d.file, Line: lineOf(root)},
	}
	f.ID = idOf(f.URI)
	for _, n := range d.seq(top["instances"], "instances") {
		v := d.mapping(n, "an instance", "name", "aggregate", "start", "with", "shared")
		f.Instances = append(f.Instances, &Instance{
			Name:      d.str(v["name"], "instance name"),
			Aggregate: d.str(v["aggregate"], "aggregate"),
			Start:     d.str(v["start"], "start"),
			With:      d.payloadMap(v["with"], "with"),
			Shared:    d.boolean(v["shared"], "shared"),
		})
	}
	for _, n := range d.seq(top["interruptions"], "interruptions") {
		v := d.mapping(n, "an interruption", "when", "event", "instance", "instances", "compensation")
		f.Interruptions = append(f.Interruptions, &Interruption{
			When:         d.str(v["when"], "when"),
			Event:        d.str(v["event"], "event"),
			Instance:     d.str(v["instance"], "instance"),
			Instances:    d.strs(v["instances"], "instances"),
			Compensation: d.str(v["compensation"], "compensation"),
		})
	}
	for _, n := range d.seq(top["steps"], "steps") {
		v := d.mapping(n, "a step", "command", "actor", "aggregate", "instance", "instances", "holds", "releases", "event", "policy", "sources", "failures")
		s := &Step{
			Command:   d.str(v["command"], "command"),
			Actor:     d.str(v["actor"], "actor"),
			Aggregate: d.str(v["aggregate"], "aggregate"),
			Instance:  d.str(v["instance"], "instance"),
			Instances: d.strs(v["instances"], "instances"),
			Holds:     d.strs(v["holds"], "holds"),
			Releases:  d.strs(v["releases"], "releases"),
			Event:     d.str(v["event"], "event"),
			Policy:    d.str(v["policy"], "policy"),
			Sources:   d.sources(v["sources"]),
			Pos:       Pos{File: d.file, Line: n.Line},
		}
		for _, fn := range d.seq(v["failures"], "failures") {
			fv := d.mapping(fn, "a failure", "when", "event", "instance", "instances", "compensation")
			s.Failures = append(s.Failures, &Failure{
				When:         d.str(fv["when"], "when"),
				Event:        d.str(fv["event"], "event"),
				Instance:     d.str(fv["instance"], "instance"),
				Instances:    d.strs(fv["instances"], "instances"),
				Compensation: d.str(fv["compensation"], "compensation"),
			})
		}
		s.URI = stepURIs[s.Command]
		s.ID = idOf(s.URI)
		f.Steps = append(f.Steps, s)
	}
	return f
}
