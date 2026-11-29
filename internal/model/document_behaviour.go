package model

import (
	"maps"
	"slices"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/textsafe"
	"go.yaml.in/yaml/v3"
)

// The apply document's machines, rules and flows (docs/project-format.md,
// apply and export). They follow the same rules as the rest: absent keeps,
// present sets, null is absent, elements match by meta fragment and then
// by name (a transition by From:Event:To, a rule by ID, a step by
// command), and elements the document leaves out are reported, never
// removed. A rule's tests, a step's failures, a flow's instances and
// interruptions and a transition's actions are values, not elements: a
// present list replaces the whole list.

// DocMachine is a state machine of an object.
type DocMachine struct {
	Name        string           `json:"name,omitempty"`
	Field       *string          `json:"field,omitempty"`
	Description *string          `json:"description,omitempty"`
	Sources     []Source         `json:"sources,omitempty"`
	States      []*DocState      `json:"states,omitempty"`
	Transitions []*DocTransition `json:"transitions,omitempty"`
	Meta        *DocMeta         `json:"meta,omitempty"`
	line        int
}

// DocState is one state of a machine.
type DocState struct {
	Name        string   `json:"name,omitempty"`
	Initial     *bool    `json:"initial,omitempty"`
	Terminal    *bool    `json:"terminal,omitempty"`
	Description *string  `json:"description,omitempty"`
	Meta        *DocMeta `json:"meta,omitempty"`
	line        int
}

// DocTransition is one transition. From, to and on are its name.
type DocTransition struct {
	From    string  `json:"from"`
	To      string  `json:"to"`
	Event   string  `json:"event,omitempty"`
	Command *string `json:"command,omitempty"`
	Guard   *string `json:"guard,omitempty"`
	// Effects is a value: a present mapping replaces the transition's
	// (empty clears), nil keeps it.
	Effects     map[string]string `json:"effects,omitempty"`
	Actions     []string          `json:"actions,omitempty"`
	Description *string           `json:"description,omitempty"`
	Sources     []Source          `json:"sources,omitempty"`
	Meta        *DocMeta          `json:"meta,omitempty"`
	line        int
}

// DocRule is a rule of an object.
type DocRule struct {
	ID           string         `json:"id"`
	Severity     *string        `json:"severity,omitempty"`
	Expression   *string        `json:"expression,omitempty"`
	Message      *string        `json:"message,omitempty"`
	Requirements []string       `json:"requirements,omitempty"`
	Sources      []Source       `json:"sources,omitempty"`
	Tests        []*DocRuleTest `json:"tests,omitempty"`
	Meta         *DocMeta       `json:"meta,omitempty"`
	line         int
}

// DocRuleTest is a sample payload and what the rule should make of it.
type DocRuleTest struct {
	Name    string         `json:"name,omitempty"`
	Expect  string         `json:"expect"`
	Payload map[string]any `json:"payload,omitempty"`
}

// DocFlow is a flow of a context.
type DocFlow struct {
	Name         string         `json:"name,omitempty"`
	Description  *string        `json:"description,omitempty"`
	Requirements []string       `json:"requirements,omitempty"`
	Sources      []Source       `json:"sources,omitempty"`
	Instances    []*DocInstance `json:"instances,omitempty"`
	Steps        []*DocStep     `json:"steps,omitempty"`
	// Interruptions are values like Instances: a present list replaces the
	// flow's.
	Interruptions []*DocFailure `json:"interruptions,omitempty"`
	Meta          *DocMeta      `json:"meta,omitempty"`
	line          int
}

// DocInstance is an instance a flow declares.
type DocInstance struct {
	Name      string         `json:"name"`
	Aggregate string         `json:"aggregate,omitempty"`
	Start     string         `json:"start,omitempty"`
	With      map[string]any `json:"with,omitempty"`
	Shared    bool           `json:"shared,omitempty"`
}

// DocStep is one step of a flow.
type DocStep struct {
	Command   string  `json:"command,omitempty"`
	Actor     *string `json:"actor,omitempty"`
	Aggregate *string `json:"aggregate,omitempty"`
	Instance  *string `json:"instance,omitempty"`
	// Instances is like Instance: nil (absent) keeps the step's, empty
	// (null or []) clears them, a list replaces them.
	Instances []string `json:"instances,omitempty"`
	// Holds and Releases are like Instances.
	Holds    []string      `json:"holds,omitempty"`
	Releases []string      `json:"releases,omitempty"`
	Event    *string       `json:"event,omitempty"`
	Policy   *string       `json:"policy,omitempty"`
	Sources  []Source      `json:"sources,omitempty"`
	Failures []*DocFailure `json:"failures,omitempty"`
	Meta     *DocMeta      `json:"meta,omitempty"`
	line     int
}

// DocFailure is what can go wrong at a step.
type DocFailure struct {
	When         string   `json:"when"`
	Event        string   `json:"event,omitempty"`
	Instance     string   `json:"instance,omitempty"`
	Instances    []string `json:"instances,omitempty"`
	Compensation string   `json:"compensation,omitempty"`
}

// Export.

func exportMachines(p *Project, c *Context, o *Object) []*DocMachine {
	var out []*DocMachine
	for _, m := range o.Machines {
		dm := &DocMachine{Name: m.Name, Field: opt(m.Field), Description: opt(m.Description), Sources: optSources(m.Sources), Meta: docMeta(m.ID, MachineURI(p, c, o, m))}
		for _, s := range m.States {
			dm.States = append(dm.States, &DocState{Name: s.Name, Initial: optTrue(s.Initial), Terminal: optTrue(s.Terminal),
				Description: opt(s.Description), Meta: docMeta(s.ID, StateURI(p, c, o, m, s))})
		}
		for _, t := range m.Transitions {
			dm.Transitions = append(dm.Transitions, &DocTransition{From: t.From, To: t.To, Event: t.Event, Command: opt(t.Command), Guard: opt(t.Guard),
				Effects: optStrMap(t.Effects), Actions: optList(t.Actions), Description: opt(t.Description), Sources: optSources(t.Sources), Meta: docMeta(t.ID, TransitionURI(p, c, o, m, t))})
		}
		out = append(out, dm)
	}
	return out
}

func exportRules(p *Project, c *Context, o *Object) []*DocRule {
	var out []*DocRule
	for _, r := range o.Rules {
		dr := &DocRule{ID: r.ID, Severity: opt(r.Severity), Expression: opt(r.Expression), Message: opt(r.Message),
			Requirements: optList(r.Requirements), Sources: optSources(r.Sources), Meta: docMeta(r.UID, RuleURI(p, c, o, r))}
		for _, t := range r.Tests {
			dr.Tests = append(dr.Tests, &DocRuleTest{Name: t.Name, Expect: t.Expect, Payload: clonePayloadMap(t.Payload)})
		}
		out = append(out, dr)
	}
	return out
}

func exportFlows(p *Project, c *Context) []*DocFlow {
	var out []*DocFlow
	for _, f := range c.Flows {
		df := &DocFlow{Name: f.Name, Description: opt(f.Description), Requirements: optList(f.Requirements), Sources: optSources(f.Sources), Meta: docMeta(f.ID, FlowURI(p, c, f))}
		for _, in := range f.Instances {
			df.Instances = append(df.Instances, &DocInstance{Name: in.Name, Aggregate: in.Aggregate, Start: in.Start, With: optPayload(in.With), Shared: in.Shared})
		}
		for _, it := range f.Interruptions {
			df.Interruptions = append(df.Interruptions, &DocFailure{When: it.When, Event: it.Event, Instance: it.Instance, Instances: slices.Clone(it.Instances), Compensation: it.Compensation})
		}
		for _, s := range f.Steps {
			ds := &DocStep{Command: s.Command, Actor: opt(s.Actor), Aggregate: opt(s.Aggregate), Instance: opt(s.Instance), Instances: optList(s.Instances), Holds: optList(s.Holds), Releases: optList(s.Releases), Event: opt(s.Event),
				Policy: opt(s.Policy), Sources: optSources(s.Sources), Meta: docMeta(s.ID, StepURI(p, c, f, s))}
			for _, fl := range s.Failures {
				ds.Failures = append(ds.Failures, &DocFailure{When: fl.When, Event: fl.Event, Instance: fl.Instance, Instances: slices.Clone(fl.Instances), Compensation: fl.Compensation})
			}
			df.Steps = append(df.Steps, ds)
		}
		out = append(out, df)
	}
	return out
}

func optCopy[T any](v *T) *T { return clonePtr(v) }

// Encoding, in the files' style.

func encodeDocMachines(m *yaml.Node, ms []*DocMachine) {
	if ms == nil {
		return
	}
	s := seqNode(len(ms) == 0)
	for _, dm := range ms {
		n := mapNode()
		putStr(n, "name", dm.Name)
		putOpt(n, "field", dm.Field)
		putOpt(n, "description", dm.Description)
		putDocSources(n, dm.Sources)
		if dm.States != nil {
			states := seqNode(len(dm.States) == 0)
			for _, ds := range dm.States {
				sn := mapNode()
				putStr(sn, "name", ds.Name)
				putOptBool(sn, "initial", ds.Initial)
				putOptBool(sn, "terminal", ds.Terminal)
				putOpt(sn, "description", ds.Description)
				putDocMeta(sn, ds.Meta)
				states.Content = append(states.Content, sn)
			}
			put(n, "states", states)
		}
		if dm.Transitions != nil {
			trans := seqNode(len(dm.Transitions) == 0)
			for _, dt := range dm.Transitions {
				tn := mapNode()
				putStr(tn, "from", dt.From)
				putStr(tn, "to", dt.To)
				putStr(tn, "event", dt.Event)
				putOpt(tn, "command", dt.Command)
				putOpt(tn, "guard", dt.Guard)
				putDocStrMap(tn, "effects", dt.Effects)
				putList(tn, "actions", dt.Actions, false)
				putOpt(tn, "description", dt.Description)
				putDocSources(tn, dt.Sources)
				putDocMeta(tn, dt.Meta)
				trans.Content = append(trans.Content, tn)
			}
			put(n, "transitions", trans)
		}
		putDocMeta(n, dm.Meta)
		s.Content = append(s.Content, n)
	}
	put(m, "machines", s)
}

func encodeDocRules(m *yaml.Node, rs []*DocRule) {
	if rs == nil {
		return
	}
	s := seqNode(len(rs) == 0)
	for _, dr := range rs {
		n := mapNode()
		putStr(n, "id", dr.ID)
		putOpt(n, "severity", dr.Severity)
		putOpt(n, "expression", dr.Expression)
		putOpt(n, "message", dr.Message)
		putList(n, "requirements", dr.Requirements, true)
		putDocSources(n, dr.Sources)
		if dr.Tests != nil {
			tests := seqNode(len(dr.Tests) == 0)
			for _, t := range dr.Tests {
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
		putDocMeta(n, dr.Meta)
		s.Content = append(s.Content, n)
	}
	put(m, "rules", s)
}

func encodeDocFlows(m *yaml.Node, fs []*DocFlow) {
	if fs == nil {
		return
	}
	s := seqNode(len(fs) == 0)
	for _, df := range fs {
		n := mapNode()
		putStr(n, "name", df.Name)
		putOpt(n, "description", df.Description)
		putList(n, "requirements", df.Requirements, true)
		putDocSources(n, df.Sources)
		if df.Instances != nil {
			ins := seqNode(len(df.Instances) == 0)
			for _, in := range df.Instances {
				in2 := mapNode()
				putStr(in2, "name", in.Name)
				putStr(in2, "aggregate", in.Aggregate)
				putStr(in2, "start", in.Start)
				if in.With != nil {
					put(in2, "with", payloadNode(in.With))
				}
				putTrue(in2, "shared", in.Shared)
				ins.Content = append(ins.Content, in2)
			}
			put(n, "instances", ins)
		}
		if df.Steps != nil {
			steps := seqNode(len(df.Steps) == 0)
			for _, ds := range df.Steps {
				sn := mapNode()
				putStr(sn, "command", ds.Command)
				putOpt(sn, "actor", ds.Actor)
				putOpt(sn, "aggregate", ds.Aggregate)
				putOpt(sn, "instance", ds.Instance)
				putList(sn, "instances", ds.Instances, true)
				putList(sn, "holds", ds.Holds, true)
				putList(sn, "releases", ds.Releases, true)
				putOpt(sn, "event", ds.Event)
				putOpt(sn, "policy", ds.Policy)
				putDocSources(sn, ds.Sources)
				if ds.Failures != nil {
					fails := seqNode(len(ds.Failures) == 0)
					for _, fl := range ds.Failures {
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
				putDocMeta(sn, ds.Meta)
				steps.Content = append(steps.Content, sn)
			}
			put(n, "steps", steps)
		}
		if df.Interruptions != nil {
			ints := seqNode(len(df.Interruptions) == 0)
			for _, it := range df.Interruptions {
				fn := mapNode()
				putStr(fn, "when", it.When)
				putStr(fn, "event", it.Event)
				putStr(fn, "instance", it.Instance)
				putStrs(fn, "instances", it.Instances, true)
				putStr(fn, "compensation", it.Compensation)
				ints.Content = append(ints.Content, fn)
			}
			put(n, "interruptions", ints)
		}
		putDocMeta(n, df.Meta)
		s.Content = append(s.Content, n)
	}
	put(m, "flows", s)
}

// Parsing.

func (d decoder) docMachines(n *yaml.Node) []*DocMachine {
	if n == nil {
		return nil
	}
	out := []*DocMachine{}
	for _, mn := range d.seq(n, "machines") {
		v := d.docMapping(mn, "a machine", "name", "field", "description", "sources", "states", "transitions", "meta")
		dm := &DocMachine{Name: d.str(v["name"], "machine name"), Field: d.optStr(v["field"], "field"), Sources: d.docSources(v["sources"]),
			Description: d.optStr(v["description"], "description"), Meta: d.docMeta(v["meta"]), line: mn.Line}
		if sn := v["states"]; sn != nil {
			dm.States = []*DocState{}
			for _, s := range d.seq(sn, "states") {
				sv := d.docMapping(s, "a state", "name", "initial", "terminal", "description", "meta")
				dm.States = append(dm.States, &DocState{Name: d.str(sv["name"], "state name"), Initial: d.optBool(sv["initial"], "initial"),
					Terminal: d.optBool(sv["terminal"], "terminal"), Description: d.optStr(sv["description"], "description"),
					Meta: d.docMeta(sv["meta"]), line: s.Line})
			}
		}
		if tn := v["transitions"]; tn != nil {
			dm.Transitions = []*DocTransition{}
			for _, t := range d.seq(tn, "transitions") {
				tv := d.docMapping(t, "a transition", "from", "to", "event", "command", "guard", "effects", "actions", "description", "sources", "meta")
				dm.Transitions = append(dm.Transitions, &DocTransition{From: d.str(tv["from"], "from"), To: d.str(tv["to"], "to"), Sources: d.docSources(tv["sources"]),
					Event: d.str(tv["event"], "event"), Command: d.optStr(tv["command"], "command"), Guard: d.optStr(tv["guard"], "guard"),
					Effects: d.optStrMap(tv["effects"], "effects"), Actions: d.optStrs(tv["actions"], "actions"),
					Description: d.optStr(tv["description"], "description"), Meta: d.docMeta(tv["meta"]), line: t.Line})
			}
		}
		out = append(out, dm)
	}
	return out
}

func (d decoder) docRules(n *yaml.Node) []*DocRule {
	if n == nil {
		return nil
	}
	out := []*DocRule{}
	for _, rn := range d.seq(n, "rules") {
		v := d.docMapping(rn, "a rule", "id", "severity", "expression", "message", "requirements", "sources", "tests", "meta")
		dr := &DocRule{ID: d.str(v["id"], "rule id"), Severity: d.optStr(v["severity"], "severity"), Sources: d.docSources(v["sources"]),
			Expression: d.optStr(v["expression"], "expression"), Message: d.optStr(v["message"], "message"),
			Requirements: d.optStrs(v["requirements"], "requirements"), Meta: d.docMeta(v["meta"]), line: rn.Line}
		if tn := v["tests"]; tn != nil {
			dr.Tests = []*DocRuleTest{}
			for _, t := range d.seq(tn, "tests") {
				tv := d.docMapping(t, "a rule test", "name", "expect", "payload")
				dr.Tests = append(dr.Tests, &DocRuleTest{Name: d.str(tv["name"], "case name"), Expect: d.str(tv["expect"], "expect"),
					Payload: d.payloadMap(tv["payload"], "payload")})
			}
		}
		out = append(out, dr)
	}
	return out
}

func (d decoder) docFlows(n *yaml.Node) []*DocFlow {
	if n == nil {
		return nil
	}
	out := []*DocFlow{}
	for _, fn := range d.seq(n, "flows") {
		v := d.docMapping(fn, "a flow", "name", "description", "requirements", "sources", "instances", "steps", "interruptions", "meta")
		df := &DocFlow{Name: d.str(v["name"], "flow name"), Description: d.optStr(v["description"], "description"), Sources: d.docSources(v["sources"]),
			Requirements: d.optStrs(v["requirements"], "requirements"), Meta: d.docMeta(v["meta"]), line: fn.Line}
		if in := v["instances"]; in != nil {
			df.Instances = []*DocInstance{}
			for _, x := range d.seq(in, "instances") {
				xv := d.docMapping(x, "an instance", "name", "aggregate", "start", "with", "shared")
				df.Instances = append(df.Instances, &DocInstance{Name: d.str(xv["name"], "instance name"), Aggregate: d.str(xv["aggregate"], "aggregate"),
					Start: d.str(xv["start"], "start"), With: d.optPayloadMap(xv["with"], "with"), Shared: d.boolean(xv["shared"], "shared")})
			}
		}
		if it := v["interruptions"]; it != nil {
			df.Interruptions = []*DocFailure{}
			for _, x := range d.seq(it, "interruptions") {
				xv := d.docMapping(x, "an interruption", "when", "event", "instance", "instances", "compensation")
				df.Interruptions = append(df.Interruptions, &DocFailure{When: d.str(xv["when"], "when"), Event: d.str(xv["event"], "event"),
					Instance: d.str(xv["instance"], "instance"), Instances: d.strs(xv["instances"], "instances"), Compensation: d.str(xv["compensation"], "compensation")})
			}
		}
		if sn := v["steps"]; sn != nil {
			df.Steps = []*DocStep{}
			for _, s := range d.seq(sn, "steps") {
				sv := d.docMapping(s, "a step", "command", "actor", "aggregate", "instance", "instances", "holds", "releases", "event", "policy", "sources", "failures", "meta")
				ds := &DocStep{Command: d.str(sv["command"], "command"), Actor: d.optStr(sv["actor"], "actor"), Sources: d.docSources(sv["sources"]),
					Aggregate: d.optStr(sv["aggregate"], "aggregate"), Instance: d.optStr(sv["instance"], "instance"),
					Instances: d.optStrs(sv["instances"], "instances"), Holds: d.optStrs(sv["holds"], "holds"),
					Releases: d.optStrs(sv["releases"], "releases"), Event: d.optStr(sv["event"], "event"),
					Policy: d.optStr(sv["policy"], "policy"), Meta: d.docMeta(sv["meta"]), line: s.Line}
				if fl := sv["failures"]; fl != nil {
					ds.Failures = []*DocFailure{}
					for _, f := range d.seq(fl, "failures") {
						fv := d.docMapping(f, "a failure", "when", "event", "instance", "instances", "compensation")
						ds.Failures = append(ds.Failures, &DocFailure{When: d.str(fv["when"], "when"), Event: d.str(fv["event"], "event"),
							Instance: d.str(fv["instance"], "instance"), Instances: d.strs(fv["instances"], "instances"), Compensation: d.str(fv["compensation"], "compensation")})
					}
				}
				df.Steps = append(df.Steps, ds)
			}
		}
		out = append(out, df)
	}
	return out
}

// optNumber and optCount read document numbers; nil when absent.
func (d decoder) optNumber(n *yaml.Node, what string) *float64 {
	if n == nil {
		return nil
	}
	return d.number(n, what)
}

func (d decoder) optCount(n *yaml.Node, what string) *int {
	if n == nil {
		return nil
	}
	return d.count(n, what)
}

// Apply.

func machineID(m *Machine) string       { return m.ID }
func stateID(s *State) string           { return s.ID }
func transitionID(t *Transition) string { return t.ID }
func ruleUID(r *Rule) string            { return r.UID }
func flowID(f *Flow) string             { return f.ID }
func stepID(s *Step) string             { return s.ID }

// renameMachines lists the renames the document asks for o's machines and
// their states, and records the states' old names for transitions.
func (a *applier) renameMachines(o *Object, do *DocObject) []rename {
	var plan []rename
	for _, dm := range do.Machines {
		m := byFragment(o.Machines, dm.Meta, machineID)
		switch {
		case m != nil:
			if dm.Name != "" && dm.Name != m.Name {
				alias := a.machAlias[o]
				if alias == nil {
					alias = map[string]*Machine{}
					a.machAlias[o] = alias
				}
				alias[m.Name] = m
				alias[strings.TrimPrefix(lastSegment(dm.Meta.URI), "machine:")] = m
				plan = append(plan, rename{dm.Name, dm.line, func(n string) error { return RenameMachine(a.p, o, m, n) }})
			}
		case dm.Name != "":
			m = MachineNamed(o, dm.Name)
		}
		if m == nil {
			continue
		}
		for _, ds := range dm.States {
			s := byFragment(m.States, ds.Meta, stateID)
			if s == nil || ds.Name == "" || ds.Name == s.Name {
				continue
			}
			alias := a.stateAlias[m]
			if alias == nil {
				alias = map[string]*State{}
				a.stateAlias[m] = alias
			}
			alias[s.Name] = s
			alias[lastSegment(ds.Meta.URI)] = s
			plan = append(plan, rename{ds.Name, ds.line, func(n string) error { return RenameState(a.p, o, m, s, n) }})
		}
	}
	return plan
}

// renameFlow lists the renames the document asks for a flow of c and its
// steps.
func (a *applier) renameFlow(c *Context, df *DocFlow) []rename {
	var plan []rename
	f := byFragment(c.Flows, df.Meta, flowID)
	switch {
	case f != nil:
		if df.Name != "" && df.Name != f.Name {
			plan = append(plan, rename{df.Name, df.line, func(n string) error { return RenameFlow(a.p, f, n) }})
		}
	case df.Name != "":
		f = FlowNamed(c, df.Name)
	}
	if f == nil {
		return plan
	}
	for _, ds := range df.Steps {
		if s := byFragment(f.Steps, ds.Meta, stepID); s != nil && ds.Command != "" && ds.Command != s.Command {
			plan = append(plan, rename{ds.Command, ds.line, func(n string) error { return RenameStep(a.p, f, s, n) }})
		}
	}
	return plan
}

// stateRef is a state name the document writes in m, after the renames.
func (a *applier) stateRef(m *Machine, name string) string {
	if StateNamed(m, name) != nil {
		return name
	}
	if s := a.stateAlias[m][name]; s != nil {
		return s.Name
	}
	return name
}

func (a *applier) machines(c *Context, o *Object, do *DocObject) {
	seen := map[*Machine]bool{}
	for _, dm := range do.Machines {
		label := "machine " + c.Name + "." + o.Name + "#" + dm.Name
		m, frag := find(a, o.Machines, dm.Meta, dm.Name, machineID, func(m *Machine) string { return m.Name }, dm.line, label)
		switch {
		case m != nil:
			if !a.matched(m, func() string { return "machine " + c.Name + "." + MachineRef(o, m) }, dm.line, o.Name+"#"+m.Name) {
				continue
			}
		case dm.Name == "":
			a.fail(CodeInvalidName, dm.line, o.Name, "a machine of %s in the document has no name", o.Name)
			continue
		default:
			m = &Machine{Name: dm.Name, ID: frag}
			o.Machines = append(o.Machines, m)
			a.made[m] = true
			a.created = append(a.created, label)
		}
		seen[m] = true
		setStr(&m.Field, dm.Field)
		setStr(&m.Description, dm.Description)
		a.setSources(&m.Sources, dm.Sources, dm.line, o.Name+"#"+m.Name)
		a.states(c, o, m, dm)
		a.transitions(c, o, m, dm)
	}
	if do.Machines == nil && !a.whole {
		return
	}
	for _, m := range o.Machines {
		if !seen[m] {
			ref := c.Name + "." + MachineRef(o, m)
			a.missing(machineLoc(c, o, m), "machine "+ref, MachineURI(a.p, c, o, m), "domainforge rm "+textsafe.ShellQuote(ref))
		}
	}
}

func (a *applier) states(c *Context, o *Object, m *Machine, dm *DocMachine) {
	seen := map[*State]bool{}
	mref := c.Name + "." + MachineRef(o, m)
	for _, ds := range dm.States {
		label := "state " + mref + "/" + ds.Name
		s, frag := find(a, m.States, ds.Meta, ds.Name, stateID, func(s *State) string { return s.Name }, ds.line, label)
		switch {
		case s != nil:
			if !a.matched(s, func() string { return "state " + c.Name + "." + MachineRef(o, m) + "/" + s.Name }, ds.line, MachineRef(o, m)+"/"+s.Name) {
				continue
			}
		case ds.Name == "":
			a.fail(CodeInvalidName, ds.line, MachineRef(o, m), "a state of %s in the document has no name", MachineRef(o, m))
			continue
		default:
			s = &State{Name: ds.Name, ID: frag}
			m.States = append(m.States, s)
			a.made[s] = true
			a.created = append(a.created, label)
		}
		seen[s] = true
		setBool(&s.Initial, ds.Initial)
		setBool(&s.Terminal, ds.Terminal)
		setStr(&s.Description, ds.Description)
	}
	if dm.States == nil && !a.whole {
		return
	}
	for _, s := range m.States {
		if !seen[s] {
			ref := mref + "/" + s.Name
			a.missing(stateLoc(c, o, m, s), "state "+ref, StateURI(a.p, c, o, m, s), "domainforge rm "+textsafe.ShellQuote(ref))
		}
	}
}

func (a *applier) transitions(c *Context, o *Object, m *Machine, dm *DocMachine) {
	seen := map[*Transition]bool{}
	mref := c.Name + "." + MachineRef(o, m)
	for _, dt := range dm.Transitions {
		from, to, on := a.stateRef(m, dt.From), a.stateRef(m, dt.To), dt.Event
		if on != "" {
			on = CanonicalEvent(c, a.objectRef(c, on))
		}
		key := from + ":" + on + ":" + to
		label := "transition " + mref + "/" + key
		t, frag := find(a, m.Transitions, dt.Meta, key, transitionID, func(t *Transition) string { return t.Key() }, dt.line, label)
		if t != nil {
			if !a.matched(t, func() string { return "transition " + c.Name + "." + MachineRef(o, m) + "/" + t.Key() }, dt.line, MachineRef(o, m)+"/"+key) {
				continue
			}
		} else {
			t = &Transition{ID: frag}
			m.Transitions = append(m.Transitions, t)
			a.made[t] = true
			a.created = append(a.created, label)
		}
		seen[t] = true
		if on != "" && (a.made[t] || t.Event != on) {
			a.events = append(a.events, EventUse{Event: on,
				Location: a.docLoc(dt.line, MachineRef(o, m)+"/"+key)})
		}
		t.From, t.To, t.Event = from, to, on
		setStr(&t.Command, dt.Command)
		setStr(&t.Guard, dt.Guard)
		if dt.Effects != nil {
			t.Effects = nil
			if len(dt.Effects) > 0 {
				t.Effects = maps.Clone(dt.Effects)
			}
		}
		setList(&t.Actions, dt.Actions)
		setStr(&t.Description, dt.Description)
		a.setSources(&t.Sources, dt.Sources, dt.line, MachineRef(o, m)+"/"+key)
	}
	if dm.Transitions == nil && !a.whole {
		return
	}
	for _, t := range m.Transitions {
		if !seen[t] {
			ref := mref + "/" + t.Key()
			a.missing(transitionLoc(c, o, m, t), "transition "+ref, TransitionURI(a.p, c, o, m, t), "domainforge rm "+textsafe.ShellQuote(ref))
		}
	}
}

func (a *applier) rules(c *Context, o *Object, do *DocObject) {
	seen := map[*Rule]bool{}
	for _, dr := range do.Rules {
		if dr.ID == "" {
			a.fail(CodeInvalidName, dr.line, o.Name, "a rule of %s in the document has no id (R-001)", o.Name)
			continue
		}
		label := "rule " + dr.ID
		r, frag := find(a, o.Rules, dr.Meta, dr.ID, ruleUID, func(r *Rule) string { return r.ID }, dr.line, label)
		if (r == nil || r.ID != dr.ID) && a.ruleIDTaken(o, dr.ID) {
			// Rule IDs are project-wide: people quote them.
			a.fail(CodeExists, dr.line, o.Name, "the rule ID %s is already used by %s; give this rule another ID", dr.ID, a.ruleOwner(dr.ID))
			continue
		}
		if r != nil {
			if !a.matched(r, func() string { return "rule " + r.ID }, dr.line, dr.ID) {
				continue
			}
			r.ID = dr.ID // a fragment match may give it a new ID
		} else {
			r = &Rule{ID: dr.ID, UID: frag}
			o.Rules = append(o.Rules, r)
			a.made[r] = true
			a.created = append(a.created, label)
		}
		seen[r] = true
		setStr(&r.Severity, dr.Severity)
		setStr(&r.Expression, dr.Expression)
		setStr(&r.Message, dr.Message)
		setList(&r.Requirements, dr.Requirements)
		a.setSources(&r.Sources, dr.Sources, dr.line, dr.ID)
		if dr.Tests != nil {
			r.Tests = nil
			for _, t := range dr.Tests {
				r.Tests = append(r.Tests, &RuleTest{Name: t.Name, Expect: t.Expect, Payload: clonePayloadMap(t.Payload)})
			}
		}
	}
	if do.Rules == nil && !a.whole {
		return
	}
	for _, r := range o.Rules {
		if !seen[r] {
			a.missing(ruleLoc(c, o, r), "rule "+r.ID, RuleURI(a.p, c, o, r), "domainforge rm "+textsafe.ShellQuote(r.ID))
		}
	}
}

func (a *applier) flows(c *Context, dc *DocContext) {
	seen := map[*Flow]bool{}
	for _, df := range dc.Flows {
		label := "flow " + c.Name + "." + df.Name
		f, frag := find(a, c.Flows, df.Meta, df.Name, flowID, func(f *Flow) string { return f.Name }, df.line, label)
		switch {
		case f != nil:
			if !a.matched(f, func() string { return "flow " + c.Name + "." + f.Name }, df.line, f.Name) {
				continue
			}
		case df.Name == "":
			a.fail(CodeInvalidName, df.line, c.Name, "a flow of %s in the document has no name", c.Name)
			continue
		default:
			f = &Flow{Name: df.Name, ID: frag}
			c.Flows = append(c.Flows, f)
			a.made[f] = true
			a.created = append(a.created, label)
		}
		seen[f] = true
		setStr(&f.Description, df.Description)
		setList(&f.Requirements, df.Requirements)
		a.setSources(&f.Sources, df.Sources, df.line, f.Name)
		a.flowValues(c, f, df)
		a.steps(c, f, df)
	}
	if dc.Flows == nil && !a.whole {
		return
	}
	for _, f := range c.Flows {
		if !seen[f] {
			ref := c.Name + "." + f.Name
			a.missing(flowLoc(c, f), "flow "+ref, FlowURI(a.p, c, f), "domainforge rm "+textsafe.ShellQuote("flow:"+ref))
		}
	}
}

func (a *applier) steps(c *Context, f *Flow, df *DocFlow) {
	seen := map[*Step]bool{}
	fref := c.Name + "." + f.Name
	for _, ds := range df.Steps {
		label := "step " + fref + "/" + ds.Command
		s, frag := find(a, f.Steps, ds.Meta, ds.Command, stepID, func(s *Step) string { return s.Command }, ds.line, label)
		switch {
		case s != nil:
			if !a.matched(s, func() string { return "step " + c.Name + "." + f.Name + "/" + s.Command }, ds.line, f.Name+"/"+s.Command) {
				continue
			}
		case ds.Command == "":
			a.fail(CodeInvalidName, ds.line, f.Name, "a step of %s in the document has no command", f.Name)
			continue
		default:
			s = &Step{Command: ds.Command, ID: frag}
			f.Steps = append(f.Steps, s)
			a.made[s] = true
			a.created = append(a.created, label)
		}
		seen[s] = true
		setStr(&s.Actor, ds.Actor)
		setStr(&s.Instance, ds.Instance)
		setList(&s.Instances, ds.Instances)
		setList(&s.Holds, ds.Holds)
		setList(&s.Releases, ds.Releases)
		setStr(&s.Policy, ds.Policy)
		a.setSources(&s.Sources, ds.Sources, ds.line, f.Name+"/"+s.Command)
		a.stepRefs(c, f, s, ds)
	}
	if df.Steps == nil && !a.whole {
		return
	}
	for _, s := range f.Steps {
		if !seen[s] {
			ref := fref + "/" + s.Command
			a.missing(stepLoc(c, f, s), "step "+ref, StepURI(a.p, c, f, s), "domainforge rm "+textsafe.ShellQuote("flow:"+ref))
		}
	}
}

// stepRefs sets the references a document step writes (aggregate, event,
// failures), resolved after every element exists, and records the events
// it wrote or changed for the caller's check (ApplyResult.Events).
func (a *applier) stepRefs(c *Context, f *Flow, s *Step, ds *DocStep) {
	ref := func(dst *string, v *string) {
		if v != nil {
			name := *v
			a.pending = append(a.pending, func() {
				*dst = name
				if name != "" {
					*dst = a.objectRef(c, name)
				}
			})
		}
	}
	ref(&s.Aggregate, ds.Aggregate)
	ref(&s.Event, ds.Event)
	elem := f.Name + "/" + ds.Command
	if ds.Event != nil && *ds.Event != "" {
		old, line := s.Event, ds.line
		a.pending = append(a.pending, func() {
			if s.Event != old || a.made[s] {
				a.flowEvents = append(a.flowEvents, EventUse{Event: s.Event, Location: a.docLoc(line, elem)})
			}
		})
	}
	if ds.Failures != nil {
		had := map[[2]string]bool{}
		for _, fl := range s.Failures {
			had[[2]string{fl.When, fl.Event}] = true
		}
		s.Failures = nil
		for _, dfl := range ds.Failures {
			fl := &Failure{When: dfl.When, Event: dfl.Event, Instance: dfl.Instance, Instances: slices.Clone(dfl.Instances), Compensation: dfl.Compensation}
			s.Failures = append(s.Failures, fl)
			if fl.Event != "" {
				line := ds.line
				a.pending = append(a.pending, func() {
					fl.Event = a.objectRef(c, fl.Event)
					if !had[[2]string{fl.When, fl.Event}] {
						a.flowEvents = append(a.flowEvents, EventUse{Event: fl.Event, Location: a.docLoc(line, elem)})
					}
				})
			}
		}
	}
}

// flowValues sets a flow's instances and interruptions from the document:
// a present list replaces the flow's. Aggregates and events are resolved
// after every element exists; a start after the document's state renames
// (an old state name still names the state); interruption events are
// recorded for the caller's check, as failures' are.
func (a *applier) flowValues(c *Context, f *Flow, df *DocFlow) {
	if df.Instances != nil {
		f.Instances = nil
		for _, di := range df.Instances {
			in := &Instance{Name: di.Name, Aggregate: di.Aggregate, Start: di.Start, With: optPayload(di.With), Shared: di.Shared}
			f.Instances = append(f.Instances, in)
			if in.Aggregate == "" {
				continue
			}
			a.pending = append(a.pending, func() { a.resolveInstance(c, in) })
		}
	}
	if df.Interruptions != nil {
		had := map[[2]string]bool{}
		for _, it := range f.Interruptions {
			had[[2]string{it.When, it.Event}] = true
		}
		f.Interruptions = nil
		for _, dit := range df.Interruptions {
			it := &Interruption{When: dit.When, Event: dit.Event, Instance: dit.Instance, Instances: slices.Clone(dit.Instances), Compensation: dit.Compensation}
			f.Interruptions = append(f.Interruptions, it)
			if it.Event != "" {
				line := df.line
				a.pending = append(a.pending, func() {
					it.Event = a.objectRef(c, it.Event)
					if !had[[2]string{it.When, it.Event}] {
						a.flowEvents = append(a.flowEvents, EventUse{Event: it.Event, Location: a.docLoc(line, f.Name)})
					}
				})
			}
		}
	}
}

// resolveInstance resolves an instance's aggregate, and its start after
// the document's state renames.
func (a *applier) resolveInstance(c *Context, in *Instance) {
	in.Aggregate = a.objectRef(c, in.Aggregate)
	if in.Start == "" {
		return
	}
	o := a.flowTarget(c, in.Aggregate)
	if o == nil {
		return
	}
	m, st := StartState(o, in.Start)
	mn, _, qualified := strings.Cut(in.Start, "/")
	if m == nil && qualified {
		m = a.machAlias[o][mn] // a machine the document renamed
	}
	if m == nil {
		return
	}
	now := a.stateRef(m, st)
	switch {
	case qualified && (now != st || mn != m.Name):
		in.Start = m.Name + "/" + now
	case !qualified && now != st:
		in.Start = now
	}
}

// flowTarget is the object a flow of c names by name (bare in c, else
// Context.Name), by name only: meta.refs are refreshed by the next write.
func (a *applier) flowTarget(c *Context, name string) *Object {
	ctxName, objName, qualified := cutQualified(name)
	home := c
	if qualified {
		home = ContextNamed(a.p, ctxName)
	}
	if home == nil {
		return nil
	}
	return ObjectNamed(home, objName)
}

// ruleIDTaken reports whether an object other than o has a rule id.
func (a *applier) ruleIDTaken(o *Object, id string) bool {
	for _, c := range a.p.Contexts {
		for _, x := range c.Objects {
			if x != o && slices.ContainsFunc(x.Rules, func(r *Rule) bool { return r.ID == id }) {
				return true
			}
		}
	}
	return false
}

func (a *applier) ruleOwner(id string) string {
	if c, o, _ := RuleWithID(a.p, id); o != nil {
		return c.Name + "." + o.Name
	}
	return "another object"
}
