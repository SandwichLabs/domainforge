package model

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// Behaviour: state machines, rules and flows (docs/project-format.md,
// Machines, Rules and Flows). Machines and rules are part of their object
// and written in its file; flows are a context's, one file each.

// DefaultMachineName is the name a machine gets when none is given.
const DefaultMachineName = "lifecycle"

// Machine is the lifecycle of one object, usually an aggregate: its states,
// bound to one of its fields (the status), and the transitions between
// them, each fired by a domain event.
type Machine struct {
	ID          string        `json:"id,omitempty"`
	URI         string        `json:"uri,omitempty"`
	Name        string        `json:"name"`
	Field       string        `json:"field,omitempty"` // the object's status field
	Description string        `json:"description,omitempty"`
	Sources     []Source      `json:"sources,omitempty"`
	States      []*State      `json:"states,omitempty"`
	Transitions []*Transition `json:"transitions,omitempty"`
	Pos         Pos           `json:"-"`
}

// State is one state of a machine. A machine has exactly one initial state;
// terminal states have no way out.
type State struct {
	ID          string `json:"id,omitempty"`
	URI         string `json:"uri,omitempty"`
	Name        string `json:"name"`
	Initial     bool   `json:"initial,omitempty"`
	Terminal    bool   `json:"terminal,omitempty"`
	Description string `json:"description,omitempty"`
	Pos         Pos    `json:"-"`
}

// Transition moves a machine from one state to another when an event
// happens and its guard (a CEL expression, optional) holds. Actions name
// what the system does as it fires.
type Transition struct {
	ID    string `json:"id,omitempty"`
	URI   string `json:"uri,omitempty"`
	From  string `json:"from"`
	To    string `json:"to"`
	Event string `json:"event,omitempty"` // an event object: Name or Context.Name
	// Command is the verb that asks for the transition (cancel, pay): it
	// names the generated action operation. Optional; transitions with one
	// command fire one event.
	Command string `json:"command,omitempty"`
	Guard   string `json:"guard,omitempty"`
	// Effects set fields of the object as the transition fires: field
	// name to a CEL expression over the guard's variables, all evaluated
	// on the object before the transition (docs/project-format.md,
	// Effects). A value of the transition, like Actions.
	Effects     map[string]string `json:"effects,omitempty"`
	Actions     []string          `json:"actions,omitempty"`
	Description string            `json:"description,omitempty"`
	Sources     []Source          `json:"sources,omitempty"`
	Pos         Pos               `json:"-"`
}

// MaxEffects is the most effects one transition may have.
const MaxEffects = 64

// EffectFields lists the fields a transition's effects set, sorted.
func (t *Transition) EffectFields() []string {
	out := make([]string, 0, len(t.Effects))
	for f := range t.Effects {
		out = append(out, f)
	}
	slices.Sort(out)
	return out
}

// Key is the transition's name in meta and in references: From:Event:To.
// No two transitions of a machine share one.
func (t *Transition) Key() string { return t.From + ":" + t.Event + ":" + t.To }

// Rule is a business rule of an object: a CEL expression that holds for
// every valid instance (a cross-field rule or an aggregate invariant), or
// prose when it has no expression. Its ID (R-001) is how people quote it;
// its identity is a ULID in meta.rules, like a field's.
type Rule struct {
	ID           string      `json:"id"`
	UID          string      `json:"uid,omitempty"` // the ULID: meta.rules fragment
	URI          string      `json:"uri,omitempty"`
	Severity     string      `json:"severity,omitempty"` // error (the default), warning or info
	Expression   string      `json:"expression,omitempty"`
	Message      string      `json:"message,omitempty"`
	Requirements []string    `json:"requirements,omitempty"`
	Sources      []Source    `json:"sources,omitempty"`
	Tests        []*RuleTest `json:"tests,omitempty"`
	Pos          Pos         `json:"-"`
}

// RuleTest is a sample payload and whether the rule should pass on it.
type RuleTest struct {
	Name    string         `json:"name,omitempty"`
	Expect  string         `json:"expect"`
	Payload map[string]any `json:"payload,omitempty"`
	Pos     Pos            `json:"-"`
}

// CaseNameIsNumber reports whether a case name is all digits (ignoring
// surrounding space): such a name reads as a case's position (rule case
// edit R-001 3), so the commands refuse it and validate warns about one
// written by hand.
func CaseNameIsNumber(name string) bool {
	name = strings.TrimSpace(name)
	if name == "" {
		return false
	}
	for _, r := range name {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// Rule test expectations.
const (
	ExpectPass = "pass"
	ExpectFail = "fail"
)

// RuleExpectations lists what a rule test can expect.
func RuleExpectations() []string { return []string{ExpectPass, ExpectFail} }

// RuleSeverities lists rule severities; empty means error.
func RuleSeverities() []string { return []string{"error", "warning", "info"} }

// IsRuleID reports whether s has the R-nnn form (three or more digits).
func IsRuleID(s string) bool {
	digits, ok := strings.CutPrefix(s, "R-")
	if !ok || len(digits) < 3 {
		return false
	}
	_, err := strconv.ParseUint(digits, 10, 64)
	return err == nil && strings.Trim(digits, "0123456789") == ""
}

// NextRuleID is the ID rule add gives a new rule: one more than the
// highest in the project, at least three digits (R-001).
func NextRuleID(p *Project) string {
	n := 0
	for _, c := range p.Contexts {
		for _, o := range c.Objects {
			for _, r := range o.Rules {
				if digits, ok := strings.CutPrefix(r.ID, "R-"); ok {
					if v, err := strconv.Atoi(digits); err == nil && v > n {
						n = v
					}
				}
			}
		}
	}
	return fmt.Sprintf("R-%03d", n+1)
}

// Flow is a use case in event-storming terms: ordered steps, each a command
// an actor sends to an aggregate and the event that results, with what can
// go wrong. It belongs to a context; it may reach other contexts' objects
// with Context.Name.
type Flow struct {
	ID           string   `json:"id,omitempty"`
	URI          string   `json:"uri,omitempty"`
	Name         string   `json:"name"`
	Description  string   `json:"description,omitempty"`
	Requirements []string `json:"requirements,omitempty"`
	Sources      []Source `json:"sources,omitempty"`
	// Instances are the flow's declared instances (docs/project-format.md,
	// Instances and interruptions): values, named by Name.
	Instances []*Instance `json:"instances,omitempty"`
	Steps     []*Step     `json:"steps,omitempty"`
	// Interruptions may happen at any step; values, named by When.
	Interruptions []*Interruption `json:"interruptions,omitempty"`
	// Refs is meta.refs; see Context.Refs.
	Refs map[string]string `json:"refs,omitempty"`
	Pos  Pos               `json:"-"`
}

// Step is one step of a flow. Its command names it within the flow.
type Step struct {
	ID        string `json:"id,omitempty"`
	URI       string `json:"uri,omitempty"`
	Command   string `json:"command"`
	Actor     string `json:"actor,omitempty"`
	Aggregate string `json:"aggregate,omitempty"` // the object that handles the command
	Instance  string `json:"instance,omitempty"`  // or the flow's instance that does
	// Instances, instead, are several of the flow's instances that take
	// its one event together (all or none).
	Instances []string `json:"instances,omitempty"`
	// Holds and Releases name shared instances whose lock the step takes
	// for its run, or lets go of, when it succeeds (docs/project-format.md,
	// Locks).
	Holds    []string   `json:"holds,omitempty"`
	Releases []string   `json:"releases,omitempty"`
	Event    string     `json:"event,omitempty"`  // the event that results
	Policy   string     `json:"policy,omitempty"` // what happens next, as prose
	Sources  []Source   `json:"sources,omitempty"`
	Failures []*Failure `json:"failures,omitempty"`
	Pos      Pos        `json:"-"`
}

// Failure is what can go wrong at a step and how it is compensated.
type Failure struct {
	When         string `json:"when"`
	Event        string `json:"event,omitempty"` // an event raised on failure
	Compensation string `json:"compensation,omitempty"`
	// Instance or Instances name where its event goes (default: the
	// step's instances).
	Instance  string   `json:"instance,omitempty"`
	Instances []string `json:"instances,omitempty"`
}

// Instance is one instance a flow drives: an object, by name, and the
// state its machine starts in (empty: the initial state). With several
// machines, Start is Machine/State.
type Instance struct {
	Name      string `json:"name"`
	Aggregate string `json:"aggregate,omitempty"`
	Start     string `json:"start,omitempty"`
	// With is the field values the instance starts with (a payload of
	// its aggregate's fields); the others may hold any value.
	With map[string]any `json:"with,omitempty"`
	// Shared: one aggregate every run of the flow drives, when several
	// runs are checked together (the tla target's runs).
	Shared bool `json:"shared,omitempty"`
}

// Interruption is what may cut a flow short at any step, with the event
// delivered as compensation.
type Interruption struct {
	When         string `json:"when"`
	Event        string `json:"event,omitempty"`
	Compensation string `json:"compensation,omitempty"`
	// Instance or Instances name where its event goes (default: every
	// instance).
	Instance  string   `json:"instance,omitempty"`
	Instances []string `json:"instances,omitempty"`
}

// Targets are the declared instances a step names: its instances, else
// its instance; nil when it names neither (it may name an aggregate).
func (s *Step) Targets() []string { return targets(s.Instance, s.Instances) }

// Targets are the instances a failure path names for its event; nil:
// its step's.
func (fl *Failure) Targets() []string { return targets(fl.Instance, fl.Instances) }

// Targets are the instances an interruption names for its event; nil:
// every instance.
func (it *Interruption) Targets() []string { return targets(it.Instance, it.Instances) }

func targets(one string, several []string) []string {
	if len(several) > 0 {
		return several
	}
	if one != "" {
		return []string{one}
	}
	return nil
}

// Locks are the instances a step names in holds and releases, in that
// order, each once.
func (s *Step) Locks() []string {
	var out []string
	for _, n := range append(slices.Clone(s.Holds), s.Releases...) {
		if !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

// Named are the declared instances a step names anywhere: its targets,
// then its locks, each once.
func (s *Step) Named() []string {
	out := slices.Clone(s.Targets())
	for _, n := range s.Locks() {
		if !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

// Held are f's held instances (docs/project-behaviour.md, Locks): the shared
// declared instances some step holds, in declaration order. Only these
// have a lock.
func Held(f *Flow) []*Instance {
	holds := map[string]bool{}
	for _, s := range f.Steps {
		for _, n := range s.Holds {
			holds[n] = true
		}
	}
	var out []*Instance
	for _, in := range f.Instances {
		if in.Shared && holds[in.Name] {
			out = append(out, in)
		}
	}
	return out
}

// IsHeld says whether f's instance called name is held (has a lock).
func IsHeld(f *Flow, name string) bool { return HeldNames(f)[name] }

// HeldNames are f's held instances by name, worked out once (Held).
func HeldNames(f *Flow) map[string]bool {
	out := map[string]bool{}
	for _, in := range Held(f) {
		out[in.Name] = true
	}
	return out
}

// InstanceNamed returns f's instance called name, or nil.
func InstanceNamed(f *Flow, name string) *Instance {
	for _, in := range f.Instances {
		if in.Name == name {
			return in
		}
	}
	return nil
}

// StartState splits an instance's start into its machine and state name
// for object o: Machine/State names that machine; a bare state names the
// machine when o has exactly one. The machine is nil when it names none
// (or a bare start on an object with several machines).
func StartState(o *Object, start string) (*Machine, string) {
	if mn, st, ok := strings.Cut(start, "/"); ok {
		return MachineNamed(o, mn), st
	}
	if len(o.Machines) == 1 {
		return o.Machines[0], start
	}
	return nil, start
}

// FlowFile is the file a flow of context c is written to.
func FlowFile(c *Context, f *Flow) string {
	return ContextDir(c) + "/flows/" + Kebab(f.Name) + ".yaml"
}

// URIs of behaviour elements. The kind marker (machine:, rule:, flow:)
// keeps each kind's path apart from fields and objects, whose names are
// identifiers and cannot hold a colon.

// MachineURI is a machine's meta URI.
func MachineURI(p *Project, c *Context, o *Object, m *Machine) string {
	return buildURI(p.Namespace, []string{Kebab(c.Name), o.Name, "machine:" + m.Name}, m.ID)
}

// StateURI is a state's meta URI.
func StateURI(p *Project, c *Context, o *Object, m *Machine, s *State) string {
	return buildURI(p.Namespace, []string{Kebab(c.Name), o.Name, "machine:" + m.Name, s.Name}, s.ID)
}

// TransitionURI is a transition's meta URI.
func TransitionURI(p *Project, c *Context, o *Object, m *Machine, t *Transition) string {
	return buildURI(p.Namespace, []string{Kebab(c.Name), o.Name, "machine:" + m.Name, t.Key()}, t.ID)
}

// RuleURI is a rule's meta URI.
func RuleURI(p *Project, c *Context, o *Object, r *Rule) string {
	return buildURI(p.Namespace, []string{Kebab(c.Name), o.Name, "rule:" + r.ID}, r.UID)
}

// FlowURI is a flow's meta URI.
func FlowURI(p *Project, c *Context, f *Flow) string {
	return buildURI(p.Namespace, []string{Kebab(c.Name), "flow:" + f.Name}, f.ID)
}

// StepURI is a flow step's meta URI.
func StepURI(p *Project, c *Context, f *Flow, s *Step) string {
	return buildURI(p.Namespace, []string{Kebab(c.Name), "flow:" + f.Name, s.Command}, s.ID)
}

// Lookups by name.

// MachineNamed returns o's machine called name, or nil.
func MachineNamed(o *Object, name string) *Machine {
	for _, m := range o.Machines {
		if m.Name == name {
			return m
		}
	}
	return nil
}

// StateNamed returns m's state called name, or nil.
func StateNamed(m *Machine, name string) *State {
	for _, s := range m.States {
		if s.Name == name {
			return s
		}
	}
	return nil
}

// InitialState returns m's first initial state, or nil.
func InitialState(m *Machine) *State {
	for _, s := range m.States {
		if s.Initial {
			return s
		}
	}
	return nil
}

// TransitionKeyed returns m's transition with the given From:Event:To key.
func TransitionKeyed(m *Machine, key string) *Transition {
	for _, t := range m.Transitions {
		if t.Key() == key {
			return t
		}
	}
	return nil
}

// FlowNamed returns c's flow called name, or nil.
func FlowNamed(c *Context, name string) *Flow {
	for _, f := range c.Flows {
		if f.Name == name {
			return f
		}
	}
	return nil
}

// StepNamed returns f's step whose command is cmd, or nil.
func StepNamed(f *Flow, cmd string) *Step {
	for _, s := range f.Steps {
		if s.Command == cmd {
			return s
		}
	}
	return nil
}

// RuleWithID returns the rule with the given ID (R-001), with its object
// and context, or nils.
func RuleWithID(p *Project, id string) (*Context, *Object, *Rule) {
	for _, c := range p.Contexts {
		for _, o := range c.Objects {
			for _, r := range o.Rules {
				if r.ID == id {
					return c, o, r
				}
			}
		}
	}
	return nil, nil, nil
}

// FlowOf returns the context f belongs to, or nil.
func FlowOf(p *Project, f *Flow) *Context {
	for _, c := range p.Contexts {
		if containsPtr(c.Flows, f) {
			return c
		}
	}
	return nil
}

// CanonicalEvent is how a transition of an object of c writes the event
// named ev: Ordering.PaymentReceived is PaymentReceived in Ordering, so
// one transition has one name.
func CanonicalEvent(c *Context, ev string) string {
	if rest, ok := strings.CutPrefix(ev, c.Name+"."); ok && IsIdentifier(rest) {
		return rest
	}
	return ev
}

// CanonicalEvents rewrites every transition's own-context qualified event
// to its bare name (fmt and apply do), and returns how many it changed.
func CanonicalEvents(p *Project) int {
	n := 0
	for _, c := range p.Contexts {
		for _, o := range c.Objects {
			for _, m := range o.Machines {
				for _, t := range m.Transitions {
					if ev := CanonicalEvent(c, t.Event); ev != t.Event {
						t.Event = ev
						n++
					}
				}
			}
		}
	}
	return n
}
