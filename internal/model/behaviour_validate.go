package model

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/decimal"
)

// Problem codes for machines, rules and flows (docs/project-format.md,
// validate).
const (
	CodeNoInitial          = "machine.no_initial"
	CodeMultipleInitial    = "machine.multiple_initial"
	CodeUnknownState       = "machine.unknown_state"
	CodeUnknownField       = "machine.unknown_field"
	CodeUnknownEvent       = "machine.unknown_event"
	CodeNotAnEvent         = "machine.not_an_event"
	CodeMachineWrongKind   = "machine.wrong_kind"
	CodeStateMismatch      = "machine.state_mismatch"
	CodeMachineFieldType   = "machine.field_type"
	CodeMachineSharedField = "machine.shared_field"
	CodeUnreachableState   = "machine.unreachable_state"
	CodeDeadEnd            = "machine.dead_end"
	CodeTerminalExit       = "machine.terminal_exit"
	CodeOverlappingGuards  = "machine.overlapping_guards"
	CodeBadCommand         = "machine.bad_command" // a transition's command is not an identifier, or names two events in one machine
	CodeRuleTypeError      = "rule.type_error"
	CodeNumberEquality     = "rule.number_equality"
	CodeRuleTestFailed     = "rule.test_failed"
	CodeRuleUnchecked      = "rule.unchecked"
	CodeRuleDuplicateID    = "rule.duplicate_id"
	CodeExists             = "model.exists" // an element (a rule ID) that is already there
	CodeBadConstraint      = "rule.bad_constraint"
	CodeFlowUnknownObject  = "flow.unknown_object"
	CodeFlowWrongKind      = "flow.wrong_kind"
	CodeFlowFailureSpace   = "flow.failure_space"
	CodeFlowUnknownInst    = "flow.unknown_instance"
	CodeFlowUnknownState   = "flow.unknown_state"
	CodeFlowBadStep        = "flow.bad_step"
	CodeFlowBadTarget      = "flow.bad_target"
	CodeFlowDupFailure     = "flow.duplicate_failure"
	CodeFlowFailureUnreach = "flow.failure_unreachable"
	CodeFlowBadLock        = "flow.bad_lock"
	CodeFlowLockUnshared   = "flow.lock_unshared"
	CodeFlowLockNotHeld    = "flow.lock_not_held"
	CodeFlowLockRedundant  = "flow.lock_redundant"
	CodeCaseNameSpace      = "rule.case_space"
)

// Locations of behaviour elements: file:line (Object#machine/State).

// MachineRef is how a machine is named: Order#lifecycle, qualified with
// its context on the command line (Ordering.Order#lifecycle).
func MachineRef(o *Object, m *Machine) string { return o.Name + "#" + m.Name }

func machineLoc(c *Context, o *Object, m *Machine) string {
	return location(orFile(m.Pos, ObjectFile(c, o)), MachineRef(o, m))
}

func stateLoc(c *Context, o *Object, m *Machine, s *State) string {
	return location(orFile(s.Pos, ObjectFile(c, o)), MachineRef(o, m)+"/"+s.Name)
}

func transitionLoc(c *Context, o *Object, m *Machine, t *Transition) string {
	return location(orFile(t.Pos, ObjectFile(c, o)), MachineRef(o, m)+"/"+t.Key())
}

func ruleLoc(c *Context, o *Object, r *Rule) string {
	return location(orFile(r.Pos, ObjectFile(c, o)), r.ID)
}

func flowLoc(c *Context, f *Flow) string { return location(orFile(f.Pos, FlowFile(c, f)), f.Name) }

func stepLoc(c *Context, f *Flow, s *Step) string {
	return location(orFile(s.Pos, FlowFile(c, f)), f.Name+"/"+s.Command)
}

// blockBehaviour adds the structural problems of an object's machines and
// rules: names that are not names, and two elements with one meta key.
func (b *blocker) behaviour(c *Context, o *Object) {
	machines := map[string]bool{}
	for _, m := range o.Machines {
		mloc := machineLoc(c, o, m)
		switch {
		case b.name(mloc, "a machine of "+o.Name, m.Name):
		case machines[m.Name]:
			b.dup(mloc, "%s has two machines named %s", o.Name, m.Name)
		}
		machines[m.Name] = true
		b.text(mloc, "machine "+MachineRef(o, m), m.Name, m.Field, m.Description)
		states := map[string]bool{}
		for _, s := range m.States {
			sloc := stateLoc(c, o, m, s)
			switch {
			case b.name(sloc, "a state of "+MachineRef(o, m), s.Name):
			case states[s.Name]:
				b.dup(sloc, "%s has two states named %s", MachineRef(o, m), s.Name)
			}
			states[s.Name] = true
			b.text(sloc, "state "+s.Name, s.Name, s.Description)
		}
		keys := map[string]bool{}
		for _, t := range m.Transitions {
			tloc := transitionLoc(c, o, m, t)
			if keys[t.Key()] {
				b.dup(tloc, "%s has two transitions from %s to %s on %s; keep one (join their guards with ||)", MachineRef(o, m), t.From, t.To, t.Event)
			}
			keys[t.Key()] = true
			b.long(tloc, "transition "+Clip(t.Key()), t.From, t.To, t.Event, t.Command)
			b.text(tloc, "transition "+t.Key(), append([]string{t.From, t.To, t.Event, t.Command, t.Guard, t.Description}, t.Actions...)...)
			if len(t.Effects) > MaxEffects {
				b.add(CodeInvalid, tloc, "transition %s has %d effects; a transition has at most %d", Clip(t.Key()), len(t.Effects), MaxEffects)
			}
			for _, f := range t.EffectFields() {
				if !IsIdentifier(f) && len(t.Effects) <= MaxEffects {
					b.add(CodeInvalid, tloc, "transition %s has an effect on %q, which is not a field name (an identifier)", Clip(t.Key()), Clip(f))
				}
				b.long(tloc, "an effect of transition "+Clip(t.Key()), f)
				b.text(tloc, "an effect of transition "+t.Key(), f, t.Effects[f])
			}
		}
	}
	for _, r := range o.Rules {
		rloc := ruleLoc(c, o, r)
		switch {
		case r.ID == "":
			b.add(CodeInvalidName, rloc, "a rule of %s has no id (R-001)", o.Name)
		case len(r.ID) > MaxNameLen:
			b.add(CodeInvalidName, rloc, "the rule ID %s is %d bytes long; an ID has at most %d", Clip(r.ID), len(r.ID), MaxNameLen)
		}
		b.text(rloc, "rule "+r.ID, append([]string{r.ID, r.Severity, r.Expression, r.Message}, r.Requirements...)...)
		for _, t := range r.Tests {
			b.text(rloc, "a test of rule "+r.ID, t.Name, t.Expect)
		}
	}
}

// flows adds the structural problems of a context's flows.
func (b *blocker) flows(c *Context) {
	files := map[string]string{}
	for _, f := range c.Flows {
		floc := flowLoc(c, f)
		switch k := Kebab(f.Name); {
		case b.name(floc, "a flow of "+c.Name, f.Name):
		case files[k] != "":
			b.dup(floc, "flows %s and %s in %s share the file %s", files[k], f.Name, c.Name, FlowFile(c, f))
		default:
			files[k] = f.Name
		}
		b.text(floc, "flow "+f.Name, append([]string{f.Name, f.Description}, f.Requirements...)...)
		insts := map[string]bool{}
		for i, in := range f.Instances {
			what := fmt.Sprintf("instance %d of %s", i+1, f.Name)
			switch {
			case b.name(floc, what, in.Name):
			case insts[in.Name]:
				b.dup(floc, "%s has two instances named %s; an instance is named by its name", f.Name, in.Name)
			}
			insts[in.Name] = true
			b.long(floc, what, in.Aggregate)
			if startTooLong(in.Start) {
				b.add(CodeInvalidName, floc, "%s starts in %s, %d bytes long; a name has at most %d", what, Clip(in.Start), len(in.Start), MaxNameLen)
			}
			b.text(floc, what, in.Name, in.Aggregate, in.Start)
		}
		for i, it := range f.Interruptions {
			what := fmt.Sprintf("interruption %d of %s", i+1, f.Name)
			b.long(floc, what, it.Event)
			b.text(floc, what, append([]string{it.When, it.Event, it.Compensation, it.Instance}, it.Instances...)...)
			b.instanceNames(floc, what, it.Instance, it.Instances)
		}
		cmds := map[string]bool{}
		for _, s := range f.Steps {
			sloc := stepLoc(c, f, s)
			switch {
			case b.name(sloc, "a step of "+f.Name+" (its command)", s.Command):
			case cmds[s.Command]:
				b.dup(sloc, "%s has two steps with the command %s; a step is named by its command", f.Name, s.Command)
			}
			cmds[s.Command] = true
			vals := append(append(append([]string{s.Command, s.Actor, s.Aggregate, s.Instance, s.Event, s.Policy}, s.Instances...), s.Holds...), s.Releases...)
			refs := []string{s.Aggregate, s.Event}
			b.instanceNames(sloc, "step "+Clip(s.Command), s.Instance, s.Instances)
			b.instanceNames(sloc, "step "+Clip(s.Command)+"'s holds", "", s.Holds)
			b.instanceNames(sloc, "step "+Clip(s.Command)+"'s releases", "", s.Releases)
			for i, fl := range s.Failures {
				vals = append(append(vals, fl.When, fl.Event, fl.Compensation, fl.Instance), fl.Instances...)
				refs = append(refs, fl.Event)
				b.instanceNames(sloc, fmt.Sprintf("step %s's failure %d", Clip(s.Command), i+1), fl.Instance, fl.Instances)
			}
			b.long(sloc, "step "+Clip(s.Command), refs...)
			b.text(sloc, "step "+s.Command, vals...)
		}
	}
}

// instanceNames refuses an instance name a step, failure path or
// interruption names that is over MaxNameLen, and an instances list
// longer than MaxTargets.
func (b *blocker) instanceNames(loc, what, one string, several []string) {
	if len(several) > MaxTargets {
		b.add(CodeInvalidName, loc, "%s names %d instances; at most %d", what, len(several), MaxTargets)
		return
	}
	for _, name := range append([]string{one}, several...) {
		if len(name) > MaxNameLen {
			b.add(CodeInvalidName, loc, "%s names the instance %s, %d bytes long; a name has at most %d", what, Clip(name), len(name), MaxNameLen)
			return
		}
	}
}

// MaxTargets is the most instances one step, failure path or
// interruption may name.
const MaxTargets = 64

// ruleIDs reports a rule ID used twice in one object: meta.rules is keyed
// by it. The same ID on two objects (a copied file) is semantic; see
// checkRuleIDs.
func (b *blocker) ruleIDs(p *Project) {
	for _, c := range p.Contexts {
		for _, o := range c.Objects {
			seen := map[string]bool{}
			for _, r := range o.Rules {
				if r.ID != "" && seen[r.ID] {
					b.dup(ruleLoc(c, o, r), "%s has two rules with the ID %s; give one a new ID", o.Name, r.ID)
				}
				seen[r.ID] = true
			}
		}
	}
}

// checkRuleIDs reports a rule ID two objects use: people quote rule IDs,
// so each names one rule. The first rule with an identity of its own keeps
// it (a copy's rule has the original's identity too, and loses it; a rule
// added by hand has none yet), else the first in directory order; the
// others get the error, with the next free ID as their fix.
func (v *validator) checkRuleIDs() {
	byID := map[string][]ruleAt{}
	var ids []string
	for _, c := range v.p.Contexts {
		for _, o := range c.Objects {
			for _, r := range o.Rules {
				if r.ID == "" {
					continue
				}
				if byID[r.ID] == nil {
					ids = append(ids, r.ID)
				}
				byID[r.ID] = append(byID[r.ID], ruleAt{c, o, r})
			}
		}
	}
	lost := losers(claims(v.p))
	next := NextRuleID(v.p)
	for _, id := range ids {
		next = v.duplicateRuleIDs(id, byID[id], lost, next)
	}
}

type ruleAt struct {
	c *Context
	o *Object
	r *Rule
}

// duplicateRuleIDs reports the rules of group (one ID, several objects)
// that should give it up: every one but the keeper, which is the first
// whose own meta URI names it with that ID in its object (the oldest of
// them), else the first with an identity of its own, else the first. Each gets its own next free
// ID as its fix; it returns the ID after the last one handed out.
func (v *validator) duplicateRuleIDs(id string, group []ruleAt, lost map[*string]claim, next string) string {
	keep := -1
	for i, g := range group {
		// Of the rules whose meta URI names them, the oldest (ULIDs sort by
		// the time they were minted) keeps the ID: a copy is minted later.
		if IsULID(g.r.UID) && !lostID(lost, &g.r.UID) && uriPath(g.r.URI) == Kebab(g.c.Name)+"/"+g.o.Name+"/rule:"+id &&
			(keep < 0 || g.r.UID < group[keep].r.UID) {
			keep = i
		}
	}
	for i, g := range group {
		if keep < 0 && IsULID(g.r.UID) && !lostID(lost, &g.r.UID) {
			keep = i
		}
	}
	k := group[max(keep, 0)]
	for _, g := range group {
		if g.o == k.o {
			continue // within one object: structural, see blocker.ruleIDs
		}
		// A copy's rule shares the original's identity until fmt gives it
		// its own; then it can be renamed by its URI.
		hint := "domainforge fmt, then domainforge validate (its hint names the rename)"
		if IsULID(g.r.UID) && !lostID(lost, &g.r.UID) {
			hint = "domainforge rename " + RuleURI(v.p, g.c, g.o, g.r) + " " + next
			next = bumpRuleID(next)
		}
		v.add(CodeRuleDuplicateID, contract.SeverityError, ruleLoc(g.c, g.o, g.r), hint,
			"%s and %s both have a rule %s (a copied file?); give the one in %s another ID",
			k.c.Name+"."+k.o.Name, g.c.Name+"."+g.o.Name, id, g.c.Name+"."+g.o.Name)
	}
	return next
}

// bumpRuleID is the rule ID after id (R-007 after R-006).
func bumpRuleID(id string) string {
	n, _ := strconv.Atoi(strings.TrimPrefix(id, "R-"))
	return fmt.Sprintf("R-%03d", n+1)
}

// checkBehaviourValues checks the closed vocabularies of rules: ID form,
// severity and test expectations.
func (v *validator) checkBehaviourValues(c *Context, o *Object) {
	for _, r := range o.Rules {
		loc := ruleLoc(c, o, r)
		if r.ID != "" && !IsRuleID(r.ID) {
			v.add(CodeInvalid, contract.SeverityError, loc, "", "rule ID %q must have the form R-001", r.ID)
		}
		if r.Severity != "" && !slices.Contains(RuleSeverities(), r.Severity) {
			v.add(CodeInvalid, contract.SeverityError, loc, "", "rule severity %q is not one of %s", r.Severity, strings.Join(RuleSeverities(), ", "))
		}
		for i, t := range r.Tests {
			if !slices.Contains(RuleExpectations(), t.Expect) {
				v.add(CodeInvalid, contract.SeverityError, loc, "", "test %s of %s expects %q; a test expects pass or fail", testLabel(t, i), r.ID, t.Expect)
			}
			// A case is named by its name (rule case edit|rm): white space
			// around it does not survive the command line's trimming.
			if t.Name != strings.TrimFunc(t.Name, unicode.IsSpace) {
				v.add(CodeCaseNameSpace, contract.SeverityWarning, loc, "",
					"test %d of %s is named %q, with white space around it; remove it (in the object's file) so the case can be named", i+1, r.ID, t.Name)
			}
			if CaseNameIsNumber(t.Name) {
				// A warning, so a project written before the rule still loads:
				// the commands name a case by its number when it has no name.
				v.add(CodeInvalidName, contract.SeverityWarning, loc,
					"domainforge rule case edit "+r.ID+" "+shellQuote(strings.TrimSpace(t.Name))+" --name 'case "+strings.TrimSpace(t.Name)+"'",
					"test %d of %s is named %q: a number names a case by its position, so give it a name with a letter in it", i+1, r.ID, t.Name)
			}
		}
	}
}

func testLabel(t *RuleTest, i int) string {
	if t.Name != "" {
		return fmt.Sprintf("%d (%s)", i+1, t.Name)
	}
	return fmt.Sprint(i + 1)
}

// JSON Schema's formats (draft 2020-12): a field's format is one of them.
func Formats() []string {
	return []string{"date", "date-time", "time", "duration", "email", "idn-email", "hostname", "idn-hostname",
		"ipv4", "ipv6", "uri", "uri-reference", "iri", "iri-reference", "uuid", "uri-template",
		"json-pointer", "relative-json-pointer", "regex"}
}

// numericPrimitives and textPrimitives are the primitives bounds and
// lengths, patterns and formats apply to.
func numericPrimitive(p string) bool { return p == "integer" || p == "number" || p == "decimal" }
func textPrimitive(p string) bool {
	return p == "string" || p == "text" || p == "uuid" || p == "uri" || p == "email"
}

// checkConstraints checks each field's constraints against its type.
func (v *validator) checkConstraints(c *Context, o *Object) {
	for _, f := range o.Fields {
		t, err := ParseType(f.Type)
		if err != nil {
			continue // model.invalid_type says so
		}
		if f.HasConstraints() {
			v.checkFieldConstraints(c, o, f, t)
		}
		v.checkEnumValues(c, o, f, t)
	}
}

// EnumValueFits reports whether an enum value (always text in the model)
// reads as a value of the primitive: a whole number for an integer, a
// number for number and decimal, true or false for a boolean; any text
// for the others. Generators write a value that does not fit as a string.
func EnumValueFits(prim, v string) bool {
	switch prim {
	case "integer":
		_, err := strconv.ParseInt(v, 10, 64)
		return err == nil
	case "number", "decimal":
		f, err := strconv.ParseFloat(v, 64)
		return err == nil && !math.IsNaN(f) && !math.IsInf(f, 0)
	case "boolean":
		_, err := strconv.ParseBool(v)
		return err == nil
	}
	return true
}

// checkEnumValues warns about enum values that are not values of the
// field's type (an integer field's enum of words): the generated schema
// would list them as strings, which no valid instance can be.
func (v *validator) checkEnumValues(c *Context, o *Object, f *Field, t FieldType) {
	if len(f.Enum) == 0 || t.Primitive == "" {
		return
	}
	var bad []string
	n := 0
	for _, e := range f.Enum {
		if !EnumValueFits(t.Primitive, e) {
			if n++; n <= 5 {
				bad = append(bad, strconv.Quote(Clip(e)))
			}
		}
	}
	if n == 0 {
		return
	}
	if n > len(bad) {
		bad = append(bad, fmt.Sprintf("and %d more", n-len(bad)))
	}
	v.add(CodeBadConstraint, contract.SeverityWarning, fieldLoc(c, o, f),
		"domainforge object field edit "+shellQuote(c.Name+"."+o.Name+"."+f.Name)+" --enum <values>",
		"%s.%s is %s, but its enum has %s, which %s not %s",
		o.Name, f.Name, aType(f.Type), strings.Join(bad, ", "), plural(n, "is", "are"), aType(t.Primitive+" value"))
}

// checkScale reports a scale on anything but a decimal, past MaxScale, or
// below the places of the field's bounds or enum values.
func checkScale(o *Object, f *Field, t FieldType, bad func(flag, format string, args ...any)) {
	switch {
	case t.Primitive != "decimal":
		bad("scale", "%s.%s is %s: scale gives a decimal's places", o.Name, f.Name, aType(f.Type))
		return
	case *f.Scale > MaxScale:
		bad("scale", "%s.%s: scale %d is past %d places", o.Name, f.Name, *f.Scale, MaxScale)
		return
	}
	for i, v := range []*float64{f.Min, f.Max} {
		key := []string{"min", "max"}[i]
		if v == nil {
			continue
		}
		if d, err := decimal.FromFloat(*v); err == nil && d.Places() > *f.Scale {
			bad(key, "%s.%s: %s %s has more places than its scale %d", o.Name, f.Name, key, d, *f.Scale)
		}
	}
	for _, e := range f.Enum {
		if d, err := decimal.Parse(e); err == nil && d.Places() > *f.Scale {
			bad("scale", "%s.%s: the enum value %s has more places than its scale %d", o.Name, f.Name, e, *f.Scale)
		}
	}
}

func (v *validator) checkFieldConstraints(c *Context, o *Object, f *Field, t FieldType) {
	loc := fieldLoc(c, o, f)
	ref := shellQuote(c.Name + "." + o.Name + "." + f.Name)
	bad := func(flag, format string, args ...any) {
		v.add(CodeBadConstraint, contract.SeverityError, loc, "domainforge object field edit "+ref+" --"+flag+" ''", format, args...)
	}
	either := func(first *float64, a, b string) string {
		if first == nil {
			return b
		}
		return a
	}
	text := !t.List && textPrimitive(t.Primitive)
	if (f.Min != nil || f.Max != nil) && (t.List || !numericPrimitive(t.Primitive)) {
		bad(either(f.Min, "min", "max"), "%s.%s is %s: min and max bound numbers (integer, number, decimal)", o.Name, f.Name, aType(f.Type))
	}
	if t.Primitive == "integer" && !t.List && ((f.Min != nil && *f.Min != math.Trunc(*f.Min)) || (f.Max != nil && *f.Max != math.Trunc(*f.Max))) {
		bad(either(f.Min, "min", "max"), "%s.%s is an integer: its bounds must be whole numbers", o.Name, f.Name)
	}
	if f.Min != nil && f.Max != nil && *f.Min > *f.Max {
		bad("min", "%s.%s: min %v is greater than max %v", o.Name, f.Name, *f.Min, *f.Max)
	}
	if f.Scale != nil {
		checkScale(o, f, t, bad)
	}
	if (f.MinLength != nil || f.MaxLength != nil) && !text && !t.List {
		flag := "min-length"
		if f.MinLength == nil {
			flag = "max-length"
		}
		bad(flag, "%s.%s is %s: min_length and max_length bound text and lists", o.Name, f.Name, aType(f.Type))
	}
	if f.MinLength != nil && f.MaxLength != nil && *f.MinLength > *f.MaxLength {
		bad("min-length", "%s.%s: min_length %d is greater than max_length %d", o.Name, f.Name, *f.MinLength, *f.MaxLength)
	}
	switch {
	case f.Pattern == "", len(f.Pattern) > MaxPatternLen, !utf8.ValidString(f.Pattern): // model.invalid says so
	case !text:
		bad("pattern", "%s.%s is %s: a pattern applies to text", o.Name, f.Name, aType(f.Type))
	default:
		if _, err := regexp.Compile(f.Pattern); err != nil {
			bad("pattern", "%s.%s: the pattern %q is not a regular expression: %v", o.Name, f.Name, f.Pattern, err)
		}
	}
	switch {
	case f.Format == "":
	case !text:
		bad("format", "%s.%s is %s: a format applies to text", o.Name, f.Name, aType(f.Type))
	case !slices.Contains(Formats(), f.Format):
		v.add(CodeBadConstraint, contract.SeverityWarning, loc, "", "%s.%s: %q is not a JSON Schema format (%s); validators may ignore it",
			o.Name, f.Name, f.Format, strings.Join(Formats(), ", "))
	}
}

// checkMachine checks one machine's structure, without its guards (see
// checkExpressions): its field, initial state, the states and events its
// transitions name, which states can be reached, which cannot be left, and
// transitions that can both fire.
func (v *validator) checkMachine(c *Context, o *Object, m *Machine) {
	mref := c.Name + "." + MachineRef(o, m)
	loc := machineLoc(c, o, m)
	if o.Kind != KindAggregate && o.Kind != KindEntity && slices.Contains(Kinds(), o.Kind) {
		v.add(CodeMachineWrongKind, contract.SeverityWarning, loc, "",
			"%s has a state machine but is %s; lifecycles belong to aggregates (and their entities)", o.Name, aType(o.Kind))
	}
	v.checkMachineField(c, o, m, loc, mref)
	var initial []string
	for _, s := range m.States {
		if s.Initial {
			initial = append(initial, s.Name)
		}
	}
	switch {
	case len(initial) == 0:
		first := "<State>"
		if len(m.States) > 0 {
			first = m.States[0].Name
		}
		v.add(CodeNoInitial, contract.SeverityError, loc, "domainforge machine state edit "+shellQuote(mref+"/"+first)+" --initial",
			"%s has no initial state: mark the state a new %s starts in", MachineRef(o, m), o.Name)
	case len(initial) > 1:
		v.add(CodeMultipleInitial, contract.SeverityError, loc, "domainforge machine state edit "+shellQuote(mref+"/"+initial[1])+" --initial=false",
			"%s has %d initial states (%s); a machine starts in one", MachineRef(o, m), len(initial), strings.Join(initial, ", "))
	}
	outgoing := map[string]int{}
	commandEvent := map[string]string{} // a command names one event
	for _, t := range m.Transitions {
		tloc := transitionLoc(c, o, m, t)
		switch ev, seen := commandEvent[t.Command]; {
		case t.Command == "":
		case !IsIdentifier(t.Command):
			v.add(CodeBadCommand, contract.SeverityError, tloc, "domainforge machine transition edit "+shellQuote(mref+"/"+t.Key())+" --command <verb>",
				"%s: the command %q is not an identifier (a verb such as cancel)", t.Key(), t.Command)
		case seen && ev != t.Event:
			v.add(CodeBadCommand, contract.SeverityError, tloc, "domainforge machine transition edit "+shellQuote(mref+"/"+t.Key())+" --command <verb>",
				"%s: the command %s already names the event %s in %s; one command fires one event", t.Key(), t.Command, ev, MachineRef(o, m))
		default:
			commandEvent[t.Command] = t.Event
		}
		for _, end := range []struct{ which, name string }{{"from", t.From}, {"to", t.To}} {
			switch {
			case end.name == "":
				v.add(CodeUnknownState, contract.SeverityError, tloc, "", "a transition of %s has no %s state", MachineRef(o, m), end.which)
			case StateNamed(m, end.name) == nil:
				v.add(CodeUnknownState, contract.SeverityError, tloc, "domainforge machine state add "+shellQuote(mref)+" "+shellQuote(end.name),
					"%s: the %s state %s is not a state of %s", t.Key(), end.which, end.name, MachineRef(o, m))
			}
		}
		if t.From != t.To { // a self-loop is not a way out
			outgoing[t.From]++
		}
		v.checkEvent(c, o, m, t, tloc)
		v.checkEffects(c, o, m, t, tloc)
	}
	v.checkSameTransitions(c, o, m)
	v.checkReachability(c, o, m, mref)
	for _, s := range m.States {
		sloc := stateLoc(c, o, m, s)
		sref := shellQuote(mref + "/" + s.Name)
		switch {
		case !s.Terminal && outgoing[s.Name] == 0:
			v.add(CodeDeadEnd, contract.SeverityWarning, sloc, "domainforge machine state edit "+sref+" --terminal, or domainforge machine transition add "+shellQuote(mref)+" "+shellQuote(s.Name)+" <To> --event <Event>",
				"%s/%s has no way out but is not terminal: mark it terminal, or add a transition from it", MachineRef(o, m), s.Name)
		case s.Terminal && outgoing[s.Name] > 0:
			v.add(CodeTerminalExit, contract.SeverityWarning, sloc, "domainforge machine state edit "+sref+" --terminal=false",
				"%s/%s is terminal but has %d %s out of it", MachineRef(o, m), s.Name, outgoing[s.Name], plural(outgoing[s.Name], "transition", "transitions"))
		}
	}
	v.checkOverlaps(c, o, m, mref)
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func (v *validator) checkMachineField(c *Context, o *Object, m *Machine, loc, mref string) {
	if m.Field == "" {
		v.add(CodeUnknownField, contract.SeverityError, loc, "domainforge machine edit "+shellQuote(mref)+" --field status",
			"%s is bound to no field: name the field of %s that holds its state", MachineRef(o, m), o.Name)
		return
	}
	f := FieldNamed(o, m.Field)
	if f == nil {
		v.add(CodeUnknownField, contract.SeverityError, loc,
			"domainforge object field add "+shellQuote(c.Name+"."+o.Name)+" "+shellQuote(m.Field)+" string",
			"%s is bound to the field %s, which %s does not have", MachineRef(o, m), m.Field, o.Name)
		return
	}
	v.checkFieldType(c, o, m, f, loc)
	if len(f.Enum) == 0 {
		return
	}
	v.checkSameValue(c, o, m, f, loc)
	var missing, extra []string
	for _, s := range m.States {
		if !slices.ContainsFunc(f.Enum, func(e string) bool { return sameValue(e, s.Name) }) {
			missing = append(missing, s.Name)
		}
	}
	for _, e := range f.Enum {
		if !slices.ContainsFunc(m.States, func(s *State) bool { return sameValue(e, s.Name) }) {
			extra = append(extra, e)
		}
	}
	if len(missing) == 0 && len(extra) == 0 {
		return
	}
	var parts []string
	if len(missing) > 0 {
		parts = append(parts, "states not in its enum: "+strings.Join(missing, ", "))
	}
	if len(extra) > 0 {
		parts = append(parts, "enum values that are not states: "+strings.Join(extra, ", "))
	}
	v.add(CodeStateMismatch, contract.SeverityWarning, loc,
		"domainforge object field edit "+shellQuote(c.Name+"."+o.Name+"."+f.Name)+" --enum "+shellQuote(stateEnum(m, f)),
		"%s.%s holds the state of %s, but they differ (%s)", o.Name, f.Name, MachineRef(o, m), strings.Join(parts, "; "))
}

// sameValue compares an enum value with a state name ignoring case,
// underscores and hyphens: the enum value placed is the state Placed.
func sameValue(a, b string) bool {
	norm := func(s string) string { return strings.ToLower(strings.NewReplacer("_", "", "-", "").Replace(s)) }
	return norm(a) == norm(b)
}

// stateEnum is the enum a status field needs: each state's value as the
// field spells it now, else the state's name in lower case.
func stateEnum(m *Machine, f *Field) string {
	names := make([]string, len(m.States))
	for i, s := range m.States {
		names[i] = strings.ToLower(s.Name)
		for _, e := range f.Enum {
			if sameValue(e, s.Name) {
				names[i] = e
				break
			}
		}
	}
	return strings.Join(names, ",")
}

// checkFieldType warns when a status field cannot hold state names: it
// must be text (string or text).
func (v *validator) checkFieldType(c *Context, o *Object, m *Machine, f *Field, loc string) {
	if f.Type == "string" || f.Type == "text" {
		return
	}
	v.add(CodeMachineFieldType, contract.SeverityWarning, loc,
		"domainforge object field edit "+shellQuote(c.Name+"."+o.Name+"."+f.Name)+" --type string",
		"%s is bound to %s.%s, which is %s; a status field holds state names, so it is a string (with an enum of the states)", MachineRef(o, m), o.Name, f.Name, aType(f.Type))
}

// checkSameValue warns when two states are the same enum value
// (OnHold and On_Hold are both onhold): the field cannot tell them apart.
func (v *validator) checkSameValue(c *Context, o *Object, m *Machine, f *Field, loc string) {
	for i, a := range m.States {
		for _, b := range m.States[i+1:] {
			if sameValue(a.Name, b.Name) {
				v.add(CodeStateMismatch, contract.SeverityWarning, loc, "domainforge rename "+shellQuote(c.Name+"."+MachineRef(o, m)+"/"+b.Name)+" <Name>",
					"%s: the states %s and %s are the same value of %s.%s; the field cannot tell them apart", MachineRef(o, m), a.Name, b.Name, o.Name, f.Name)
			}
		}
	}
}

// checkSharedFields warns when two machines of one object hold their state
// in the same field: each would overwrite the other's.
func (v *validator) checkSharedFields(c *Context, o *Object) {
	seen := map[string]string{}
	for _, m := range o.Machines {
		if m.Field == "" {
			continue
		}
		if other, dup := seen[m.Field]; dup {
			v.add(CodeMachineSharedField, contract.SeverityWarning, machineLoc(c, o, m),
				"domainforge machine edit "+shellQuote(c.Name+"."+MachineRef(o, m))+" --field <another field>",
				"%s and %s are both bound to %s.%s; each machine needs a field of its own", other, MachineRef(o, m), o.Name, m.Field)
		}
		seen[m.Field] = MachineRef(o, m)
	}
}

// StateValue is the value a machine's field takes in state s: the field's
// enum value that names it (placed for Placed), else the state's name.
func StateValue(o *Object, m *Machine, s string) string {
	if f := FieldNamed(o, m.Field); f != nil {
		for _, e := range f.Enum {
			if sameValue(e, s) {
				return e
			}
		}
	}
	return s
}

func (v *validator) checkEvent(c *Context, o *Object, m *Machine, t *Transition, tloc string) {
	if t.Event == "" {
		v.add(CodeUnknownEvent, contract.SeverityError, tloc, "domainforge machine transition edit "+shellQuote(c.Name+"."+MachineRef(o, m)+"/"+t.Key())+" --event <Event>",
			"the transition %s of %s has no event: name the domain event that fires it", t.Key(), MachineRef(o, m))
		return
	}
	e := v.r.Object(o, t.Event)
	switch {
	case e == nil:
		home, name, qualified := cutQualified(t.Event)
		if !qualified {
			home = c.Name
		}
		v.add(CodeUnknownEvent, contract.SeverityError, tloc, "domainforge object add "+shellQuote(home+"."+name)+" --kind event",
			"the transition %s of %s is fired by %s, which is not an object in %s", t.Key(), MachineRef(o, m), t.Event, home)
	case e.Kind != KindEvent:
		v.add(CodeNotAnEvent, contract.SeverityWarning, tloc, "",
			"the transition %s of %s is fired by %s, which is %s, not an event", t.Key(), MachineRef(o, m), t.Event, aType(e.Kind))
	}
}

// checkSameTransitions reports two transitions with the same states whose
// events, spelt differently (PaymentReceived and
// Ordering.PaymentReceived), are one object: one transition, twice.
func (v *validator) checkSameTransitions(c *Context, o *Object, m *Machine) {
	seen := map[string]string{}
	for _, t := range m.Transitions {
		e := v.r.Object(o, t.Event)
		if e == nil || t.Event == "" {
			continue
		}
		key := t.From + "\x00" + t.To + "\x00" + ObjectURI(v.p, v.r.ContextOf(e), e)
		if other, dup := seen[key]; dup && other != t.Key() {
			v.add(CodeDuplicateName, contract.SeverityError, transitionLoc(c, o, m, t), fmtHint,
				"%s has the transition %s twice (also as %s): both name the event %s", MachineRef(o, m), t.Key(), other, e.Name)
		}
		seen[key] = t.Key()
	}
}

func (v *validator) checkReachability(c *Context, o *Object, m *Machine, mref string) {
	reached := map[string]bool{}
	var queue []string
	for _, s := range m.States {
		if s.Initial {
			reached[s.Name] = true
			queue = append(queue, s.Name)
		}
	}
	if len(queue) == 0 {
		return // machine.no_initial says so
	}
	for len(queue) > 0 {
		from := queue[0]
		queue = queue[1:]
		for _, t := range m.Transitions {
			if t.From == from && !reached[t.To] && StateNamed(m, t.To) != nil {
				reached[t.To] = true
				queue = append(queue, t.To)
			}
		}
	}
	for _, s := range m.States {
		if !reached[s.Name] {
			v.add(CodeUnreachableState, contract.SeverityWarning, stateLoc(c, o, m, s),
				"domainforge machine transition add "+shellQuote(mref)+" <From> "+shellQuote(s.Name)+" --event <Event>",
				"%s/%s cannot be reached from the initial state: no chain of transitions leads to it", MachineRef(o, m), s.Name)
		}
	}
}

// checkOverlaps reports pairs of transitions from one state on one event
// that can both fire: provably, because one has no guard or both have the
// same guard. Guards that merely might overlap are not reported.
func (v *validator) checkOverlaps(c *Context, o *Object, m *Machine, mref string) {
	// Only surrounding space is ignored: inside string literals space is
	// meaningful ('a b' is not 'ab'), and guards are short.
	norm := strings.TrimSpace
	event := func(t *Transition) string {
		if e := v.r.Object(o, t.Event); e != nil {
			return ObjectURI(v.p, v.r.ContextOf(e), e)
		}
		return t.Event
	}
	for i, a := range m.Transitions {
		for _, b := range m.Transitions[i+1:] {
			if a.From != b.From || event(a) != event(b) || a.Event == "" {
				continue
			}
			var why string
			switch {
			case a.Guard == "" && b.Guard == "":
				why = "neither has a guard"
			case a.Guard == "" || b.Guard == "":
				why = "one has no guard, so it fires whenever the other could"
			case norm(a.Guard) == norm(b.Guard):
				why = "they have the same guard"
			default:
				continue
			}
			v.add(CodeOverlappingGuards, contract.SeverityWarning, transitionLoc(c, o, m, b),
				"domainforge machine transition edit "+shellQuote(mref+"/"+b.Key())+" --guard '<a condition the other excludes>'",
				"%s: %s and %s both leave %s on %s and can fire together (%s); the first listed wins",
				MachineRef(o, m), a.Key(), b.Key(), a.From, a.Event, why)
		}
	}
}

// duplicateFailures warns of two failure paths of a step with one when
// (trimmed): their text names neither, so the commands and the editors
// name them by number.
func (v *validator) duplicateFailures(c *Context, f *Flow, s *Step, sloc string) {
	first := map[string]int{}
	for i, fl := range s.Failures {
		w := strings.TrimFunc(fl.When, unicode.IsSpace)
		j, dup := first[w]
		if !dup {
			first[w] = i
			continue
		}
		v.add(CodeFlowDupFailure, contract.SeverityWarning, sloc, "domainforge flow failure edit "+shellQuote(c.Name+"."+f.Name+"/"+s.Command)+" "+strconv.Itoa(i+1)+" --when <another>",
			"step %s of %s: failures %d and %d have one when, %q; the commands name them by number", s.Command, f.Name, j+1, i+1, Clip(w))
		v.probs[len(v.probs)-1].Field = "failures/" + strconv.Itoa(i) + "/when"
	}
}

// checkFlow checks the objects a flow's steps name and its requirement
// links.
func (v *validator) checkFlow(c *Context, f *Flow) {
	floc := flowLoc(c, f)
	for _, id := range f.Requirements {
		if v.importLink(floc, "flow "+f.Name, id) {
			continue
		}
		if v.r.Requirement(id) == nil {
			v.add(CodeReqUnknown, contract.SeverityError, floc, "", "flow %s links %s, which is not in %s", f.Name, id, RequirementsWhere(v.p))
		}
	}
	for _, s := range f.Steps {
		sloc := stepLoc(c, f, s)
		// A failure is named by its when text (flow failure rm): white space
		// around it does not survive the command line's trimming.
		v.duplicateFailures(c, f, s, sloc)
		for i, fl := range s.Failures {
			if fl.When != strings.TrimFunc(fl.When, unicode.IsSpace) {
				v.add(CodeFlowFailureSpace, contract.SeverityWarning, sloc, "",
					"step %s of %s: failure %d's when %q has white space around it; remove it (in the flow's file) so the failure can be named", s.Command, f.Name, i+1, fl.When)
				v.probs[len(v.probs)-1].Field = "failures/" + strconv.Itoa(i) + "/when"
			}
		}
		check := func(field, what, name string, kinds ...string) {
			if name == "" {
				return
			}
			// field tells a front end which cell of the step it is about:
			// the step's event and a failure's are both events.
			defer func(n int) {
				for i := n; i < len(v.probs); i++ {
					v.probs[i].Field = field
				}
			}(len(v.probs))
			t := v.r.FlowObject(f, name)
			if t == nil {
				home, obj, qualified := cutQualified(name)
				if !qualified {
					home = c.Name
				}
				v.add(CodeFlowUnknownObject, contract.SeverityError, sloc, "domainforge object add "+shellQuote(home+"."+obj)+" --kind "+kinds[0],
					"step %s of %s: the %s %s is not an object in %s", s.Command, f.Name, what, name, home)
				return
			}
			if !slices.Contains(kinds, t.Kind) {
				v.add(CodeFlowWrongKind, contract.SeverityWarning, sloc, "",
					"step %s of %s: the %s %s is %s, not %s", s.Command, f.Name, what, name, aType(t.Kind), strings.Join(kinds, " or "))
			}
		}
		check("aggregate", "aggregate", s.Aggregate, KindAggregate, KindEntity)
		check("event", "event", s.Event, KindEvent)
		for i, fl := range s.Failures {
			check("failures/"+strconv.Itoa(i)+"/event", "failure event", fl.Event, KindEvent)
		}
		v.checkStepTarget(c, f, s, sloc)
	}
	v.checkInstances(c, f)
	v.checkLocks(c, f)
	v.checkUnreachableFailures(c, f)
}

// checkRuleLinks checks the requirements an object's rules link.
func (v *validator) checkRuleLinks(c *Context, o *Object) {
	for _, r := range o.Rules {
		for _, id := range r.Requirements {
			if v.importLink(ruleLoc(c, o, r), "rule "+r.ID, id) {
				continue
			}
			if v.r.Requirement(id) == nil {
				v.add(CodeReqUnknown, contract.SeverityError, ruleLoc(c, o, r), "", "rule %s links %s, which is not in %s", r.ID, id, RequirementsWhere(v.p))
			}
		}
	}
}

// checkExpressions type-checks every rule and guard and runs every rule's
// tests, or warns once that they could not be checked.
func (v *validator) checkExpressions(ctx context.Context, opts Options) {
	exprs := opts.Expressions
	if !hasExpressions(v.p) {
		return
	}
	if exprs == nil {
		v.add(CodeRuleUnchecked, contract.SeverityWarning, "", "", "rule and guard expressions were not checked: no expression checker was given")
		return
	}
	sc, err := NewScope(exprs, v.p, v.r)
	if err != nil {
		v.add(CodeRuleUnchecked, contract.SeverityWarning, "", "", "rule and guard expressions were not checked: %v", err)
		return
	}
	// One budget over every rule's cases, on top of each evaluation's
	// own limit. Cases it does not reach are not run (and not failed).
	budget := opts.RuleBudget
	if budget <= 0 {
		budget = ValidateTimeout
	}
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	// Without a memo to share, one for this validation still runs each
	// distinct case once.
	rc := &caseRun{memo: opts.Cases}
	if rc.memo == nil {
		rc.memo = NewCaseMemo()
	}
	for _, c := range v.p.Contexts {
		for _, o := range c.Objects {
			for _, r := range o.Rules {
				v.checkRule(ctx, sc, rc, c, o, r)
			}
			for _, m := range o.Machines {
				for _, t := range m.Transitions {
					v.checkEffectTypes(sc, c, o, m, t)
					if t.Guard == "" {
						continue
					}
					v.checkGuard(sc, c, o, m, t)
				}
			}
		}
	}
	if rc.unrun > 0 {
		why := BudgetRanOut
		if parent.Err() != nil {
			why = "the validation was cancelled" // by its caller, not the budget
		}
		v.add(CodeRuleUnchecked, contract.SeverityWarning, "", "domainforge rule test <rule-id>",
			"%d rule %s not run: %s", rc.unrun, plural(rc.unrun, "case", "cases"), why)
	}
}

// ValidateTimeout bounds evaluating every rule's cases in one validation.
const ValidateTimeout = 30 * time.Second

// BudgetRanOut ends the rule.unchecked warning that counts the rule cases
// a validation did not run.
const BudgetRanOut = "the validation time budget ran out"

// CaseMemo remembers rule case outcomes across validations (Options.Cases):
// keyed by the case's payload (type-tagged: 2 is not 2.0), its rule's
// expression and the types the expression sees, so a case that did not
// change gives the same outcome without being run again. Only outcomes of
// cases that ran are kept: a case one validation's budget did not reach
// runs in the next, within that one's budget. It is not safe for
// concurrent use.
type CaseMemo struct {
	outcomes map[[sha256.Size]byte]caseOutcome
}

// NewCaseMemo returns an empty memo.
func NewCaseMemo() *CaseMemo { return &CaseMemo{outcomes: map[[sha256.Size]byte]caseOutcome{}} }

type caseOutcome struct {
	res, error string
}

// caseRun runs one validation's rule cases, each distinct one once.
type caseRun struct {
	memo  *CaseMemo
	unrun int
}

// run runs case t of a rule (expression src, its variables' types
// types), or returns ran false when the validation's budget (ctx) ran out
// before or while it ran. A case that exceeds its own limit still fails.
func (rc *caseRun) run(ctx context.Context, e *Check, t *RuleTest, types, src string) (TestResult, bool) {
	h := sha256.New()
	h.Write([]byte(types + "\x00" + src + "\x00"))
	memo := writeTagged(h, t.Payload)
	var key [sha256.Size]byte
	h.Sum(key[:0])
	if o, ok := rc.memo.outcomes[key]; ok && memo {
		return TestResult{Name: t.Name, Expect: t.Expect, Result: o.res, Error: o.error, OK: o.res == t.Expect}, true
	}
	if ctx.Err() != nil {
		return TestResult{}, false
	}
	res := RunTest(ctx, e, t)
	if res.Result == ResultError && ctx.Err() != nil {
		return TestResult{}, false // cut short by the budget, not by its own limit
	}
	if memo {
		rc.memo.outcomes[key] = caseOutcome{res: res.Result, error: res.Error}
	}
	return res, true
}

// writeTagged writes a payload value to w with its type: 2 and 2.0 differ
// (an int and a double evaluate differently), as do "2" and 2. It returns
// false for a value of no payload type, which is then not remembered.
func writeTagged(w io.Writer, v any) bool {
	switch x := v.(type) {
	case nil:
		_, _ = io.WriteString(w, "n;")
	case bool:
		_, _ = fmt.Fprintf(w, "b%t;", x)
	case string:
		_, _ = fmt.Fprintf(w, "s%d:%s;", len(x), x)
	case int:
		_, _ = fmt.Fprintf(w, "i%d;", x)
	case int64:
		_, _ = fmt.Fprintf(w, "i%d;", x)
	case float64:
		_, _ = fmt.Fprintf(w, "f%x;", math.Float64bits(x))
	case decimal.Decimal:
		_, _ = fmt.Fprintf(w, "d%s;", x)
	case []any:
		_, _ = fmt.Fprintf(w, "l%d[", len(x))
		for _, e := range x {
			if !writeTagged(w, e) {
				return false
			}
		}
		_, _ = io.WriteString(w, "]")
	case map[string]any:
		keys := slices.Sorted(maps.Keys(x))
		_, _ = fmt.Fprintf(w, "m%d{", len(x))
		for _, k := range keys {
			_, _ = fmt.Fprintf(w, "%d:%s=", len(k), k)
			if !writeTagged(w, x[k]) {
				return false
			}
		}
		_, _ = io.WriteString(w, "}")
	default:
		return false
	}
	return true
}

// hasExpressions reports whether any rule or guard has an expression.
func hasExpressions(p *Project) bool {
	for _, c := range p.Contexts {
		for _, o := range c.Objects {
			if slices.ContainsFunc(o.Rules, func(r *Rule) bool { return r.Expression != "" }) {
				return true
			}
			for _, m := range o.Machines {
				if slices.ContainsFunc(m.Transitions, func(t *Transition) bool { return t.Guard != "" || len(t.Effects) > 0 }) {
					return true
				}
			}
		}
	}
	return false
}

// checkRule type-checks a rule and runs its tests.
func (v *validator) checkRule(ctx context.Context, sc *Scope, rc *caseRun, c *Context, o *Object, r *Rule) {
	if r.Expression == "" {
		return
	}
	vars := RuleVars(v.r, c, o)
	e, issues := sc.Compile(vars, r.Expression)
	if v.typeErrors(ruleLoc(c, o, r), "rule "+r.ID, issues, "domainforge rule edit "+r.ID+" --expression '…'") {
		return
	}
	if e.DoubleEquality() {
		v.numberEquality(ruleLoc(c, o, r), "rule "+r.ID)
	}
	self := ExprType{Kind: ExprObject, Object: c.Name + "." + o.Name}
	types := sc.typesKey(vars)
	for i, t := range r.Tests {
		res, ran := rc.run(ctx, e, t, types, r.Expression)
		if !ran {
			rc.unrun++
		} else if !res.OK {
			v.add(CodeRuleTestFailed, contract.SeverityError, ruleLoc(c, o, r), "domainforge rule test "+r.ID,
				"rule %s: test %s expects %s but %s", r.ID, testLabel(t, i), t.Expect, res.Describe())
		}
		if keys := sc.UnknownKeys(self, payloadOrEmpty(t.Payload), "payload"); len(keys) > 0 {
			v.add(CodeUnknownPayloadKey, contract.SeverityWarning, ruleLoc(c, o, r), "domainforge object show "+shellQuote(c.Name+"."+o.Name),
				"rule %s: test %s sets %s, which %s does not declare (a typo, or a renamed field?)", r.ID, testLabel(t, i), strings.Join(keys, ", "), o.Name)
		}
	}
}

// checkGuard type-checks a transition's guard.
func (v *validator) checkGuard(sc *Scope, c *Context, o *Object, m *Machine, t *Transition) {
	what := "the guard of " + MachineRef(o, m) + "/" + t.Key()
	ge, issues := sc.Compile(GuardVars(v.r, c, o, t), t.Guard)
	if !v.typeErrors(transitionLoc(c, o, m, t), what, issues,
		"domainforge machine transition edit "+shellQuote(c.Name+"."+MachineRef(o, m)+"/"+t.Key())+" --guard '…'") && ge.DoubleEquality() {
		v.numberEquality(transitionLoc(c, o, m, t), what)
	}
}

// numberEquality suggests a decimal field where an expression compares a
// number (a binary double) with == or !=.
func (v *validator) numberEquality(loc, what string) {
	v.add(CodeNumberEquality, contract.SeverityInfo, loc, "domainforge object field edit CONTEXT.OBJECT.FIELD --type decimal",
		"%s compares a number with == or !=: a number is a binary double, which rarely equals what its text says (0.1 + 0.2 is not 0.3); a decimal field compares exactly", what)
}

func (v *validator) typeErrors(loc, what string, issues []ExprIssue, hint string) bool {
	for _, is := range issues {
		at := ""
		if is.Line > 0 {
			at = fmt.Sprintf(" (line %d, column %d)", is.Line, is.Column)
		}
		v.add(CodeRuleTypeError, contract.SeverityError, loc, hint, "%s does not type-check%s: %s", what, at, is.Message)
	}
	return len(issues) > 0
}

// Test results.
const (
	ResultPass  = "pass"
	ResultFail  = "fail"
	ResultError = "error"
)

// TestResult is the outcome of evaluating a rule on one payload.
type TestResult struct {
	Name   string `json:"name,omitempty" jsonschema:"the test's name, if it has one"`
	Expect string `json:"expect,omitempty" jsonschema:"what the test expects: pass or fail (empty for an ad-hoc payload)"`
	Result string `json:"result" jsonschema:"pass (the rule holds), fail (it does not) or error (it could not be evaluated)"`
	OK     bool   `json:"ok" jsonschema:"the result is what the test expects (without an expectation: it could be evaluated)"`
	Error  string `json:"error,omitempty" jsonschema:"why it could not be evaluated"`
}

// Describe says what happened, for a failed test's message.
func (t TestResult) Describe() string {
	switch t.Result {
	case ResultPass:
		return "the rule holds"
	case ResultFail:
		return "the rule does not hold"
	}
	return "it could not be evaluated: " + t.Error
}

// RunTest evaluates e on a test's payload.
func RunTest(ctx context.Context, e *Check, t *RuleTest) TestResult {
	res := Evaluate(ctx, e, ObjectVars(t.Payload))
	res.Name, res.Expect = t.Name, t.Expect
	res.OK = res.Result == t.Expect
	return res
}

// Evaluate evaluates e on vars, as a test result with no expectation.
func Evaluate(ctx context.Context, e *Check, vars map[string]any) TestResult {
	ok, err := e.Eval(ctx, vars)
	switch {
	case err != nil:
		// An evaluation that fails is never what anyone expected.
		return TestResult{Result: ResultError, Error: err.Error()}
	case ok:
		return TestResult{Result: ResultPass, OK: true}
	}
	return TestResult{Result: ResultFail, OK: true}
}

// aType is a kind or type with its article: an aggregate, a value_object,
// a list OrderLine.
func aType(s string) string {
	if s != "" && strings.ContainsRune("aeiou", rune(s[0])) {
		return "an " + s
	}
	return "a " + s
}
