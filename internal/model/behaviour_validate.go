package model

import (
	"fmt"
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
	"github.com/SandwichLabs/domainforge/internal/textsafe"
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
	CodeRuleNotRun         = "rule.not_run"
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
			b.text(rloc, "a case of rule "+r.ID, t.Name, t.Expect)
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
				v.add(CodeInvalid, contract.SeverityError, loc, "", "case %s of %s expects %q; a case expects pass or fail", testLabel(t, i), r.ID, t.Expect)
			}
			// A case is named by its name (rule case edit|rm): white space
			// around it does not survive the command line's trimming.
			if t.Name != strings.TrimFunc(t.Name, unicode.IsSpace) {
				v.add(CodeCaseNameSpace, contract.SeverityWarning, loc, "",
					"case %d of %s is named %q, with white space around it; remove it (in the object's file) so the case can be named", i+1, r.ID, t.Name)
			}
			if CaseNameIsNumber(t.Name) {
				// A warning, so a project written before the rule still loads:
				// the commands name a case by its number when it has no name.
				v.add(CodeInvalidName, contract.SeverityWarning, loc,
					"domainforge rule case edit "+r.ID+" "+textsafe.ShellQuote(strings.TrimSpace(t.Name))+" --name 'case "+strings.TrimSpace(t.Name)+"'",
					"case %d of %s is named %q: a number names a case by its position, so give it a name with a letter in it", i+1, r.ID, t.Name)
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
		v.checkEnumUnique(c, o, f, t, err == nil)
		if err != nil {
			continue // model.bad_type says so
		}
		if f.HasConstraints() {
			v.checkFieldConstraints(c, o, f, t)
		}
		v.checkEnumValues(c, o, f, t)
	}
}

// EnumValueFits reports whether an enum value (always text in the model)
// reads as a value of the primitive: a whole number for an integer, a
// number for number and decimal, true or false for a boolean, a payload's
// datetime for a datetime and one at a UTC midnight for a date; any text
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
	case "datetime":
		_, err := ParseTime(v)
		return err == nil
	case "date":
		// A date is a UTC midnight, as a payload's date is (checkDate).
		ts, err := ParseTime(v)
		return err == nil && checkDate(ts, "") == nil
	}
	return true
}

// enumKey is an enum value's identity for a duplicate check: the value the
// field's primitive reads it as (1.0 and 1.00 on a decimal, 7 and 07 on an
// integer), the text for a value that does not read or another type.
func enumKey(prim, e string) string {
	if prim != "" && EnumValueFits(prim, e) {
		switch prim {
		case "integer":
			n, _ := strconv.ParseInt(e, 10, 64)
			return "i" + strconv.FormatInt(n, 10)
		case "number":
			f, _ := strconv.ParseFloat(e, 64)
			if f == 0 {
				f = 0 // -0 and 0 are one value (integer and decimal read them so)
			}
			return "f" + strconv.FormatFloat(f, 'g', -1, 64)
		case "decimal":
			if d, err := decimal.Parse(e); err == nil {
				return "d" + d.String()
			}
		case "boolean":
			b, _ := strconv.ParseBool(e)
			return "b" + strconv.FormatBool(b)
		case "duration":
			if d, err := time.ParseDuration(e); err == nil {
				return "u" + strconv.FormatInt(int64(d), 10)
			}
		case "datetime", "date":
			if ts, err := ParseTime(e); err == nil {
				return "t" + strconv.FormatInt(ts.Unix(), 10) + "." + strconv.Itoa(ts.Nanosecond())
			}
		}
	}
	return "s" + e
}

// checkEnumUnique reports an empty enum value and a duplicate one (compared
// by enumKey): model.invalid, structural, so a write refuses them while a
// project that holds one still loads and can be repaired.
func (v *validator) checkEnumUnique(c *Context, o *Object, f *Field, t FieldType, typed bool) {
	if len(f.Enum) == 0 {
		return
	}
	prim := ""
	if typed {
		prim = t.Primitive
	}
	loc := fieldLoc(c, o, f)
	hint := "domainforge object field edit " + textsafe.ShellQuote(c.Name+"."+o.Name+"."+f.Name) + " --enum <values>"
	same := func(e, first string) string {
		if e == first {
			return ""
		}
		return " (as " + strconv.Quote(Clip(first)) + ")"
	}
	seen := make(map[string]string, len(f.Enum))
	empty, dups := false, 0
	for _, e := range f.Enum {
		if e == "" {
			if !empty {
				v.add(CodeInvalid, contract.SeverityError, loc, hint, "%s.%s has an empty enum value; a value is at least one character", o.Name, f.Name)
			}
			empty = true
			continue
		}
		k := enumKey(prim, e)
		if first, dup := seen[k]; dup {
			if dups++; dups <= 5 {
				v.add(CodeInvalid, contract.SeverityError, loc, hint, "%s.%s lists the enum value %s twice%s", o.Name, f.Name, strconv.Quote(Clip(e)), same(e, first))
			}
			continue
		}
		seen[k] = e
	}
}

// checkEnumValues warns about enum values that are not values of the
// field's type (an integer field's enum of words): the generated schema
// would list them as strings, which no valid instance can be.
func (v *validator) checkEnumValues(c *Context, o *Object, f *Field, t FieldType) {
	if len(f.Enum) == 0 || t.Primitive == "" {
		return
	}
	v.checkEnumFormats(c, o, f)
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
		"domainforge object field edit "+textsafe.ShellQuote(c.Name+"."+o.Name+"."+f.Name)+" --enum <values>",
		"%s.%s is %s, but its enum has %s, which %s not %s",
		o.Name, f.Name, aType(f.Type), strings.Join(bad, ", "), textsafe.Plural(n, "is", "are"), aType(t.Primitive+" value"))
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
	ref := textsafe.ShellQuote(c.Name + "." + o.Name + "." + f.Name)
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
	default:
		if _, ok := FormatDefOf(f.Format); !ok {
			v.add(CodeFormatUnchecked, contract.SeverityInfo, loc, "", "%s.%s: the format %s is not checked: DomainForge checks %s only, so its values are not tested against it",
				o.Name, f.Name, f.Format, formatNames())
		}
	}
	if own := OwnFormats(f); len(own) > 1 {
		v.add(CodeBadConstraint, contract.SeverityWarning, loc, "", "%s.%s is %s, but its format is %s: a value must be valid in both",
			o.Name, f.Name, aType(f.Type), f.Format)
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
		v.add(CodeNoInitial, contract.SeverityError, loc, noInitialHint(o, m, mref),
			"%s has no initial state: mark the state a new %s starts in", MachineRef(o, m), o.Name)
	case len(initial) > 1:
		v.add(CodeMultipleInitial, contract.SeverityError, loc, "domainforge machine state edit "+textsafe.ShellQuote(mref+"/"+initial[1])+" --initial=false",
			"%s has %d initial states (%s); a machine starts in one", MachineRef(o, m), len(initial), strings.Join(initial, ", "))
	}
	outgoing := map[string]int{}
	commandEvent := map[string]string{} // a command names one event
	for _, t := range m.Transitions {
		tloc := transitionLoc(c, o, m, t)
		switch ev, seen := commandEvent[t.Command]; {
		case t.Command == "":
		case !IsIdentifier(t.Command):
			v.add(CodeBadCommand, contract.SeverityError, tloc, "domainforge machine transition edit "+textsafe.ShellQuote(mref+"/"+t.Key())+" --command <verb>",
				"%s: the command %q is not an identifier (a verb such as cancel)", t.Key(), t.Command)
		case seen && ev != t.Event:
			v.add(CodeBadCommand, contract.SeverityError, tloc, "domainforge machine transition edit "+textsafe.ShellQuote(mref+"/"+t.Key())+" --command <verb>",
				"%s: the command %s already names the event %s in %s; one command fires one event", t.Key(), t.Command, ev, MachineRef(o, m))
		default:
			commandEvent[t.Command] = t.Event
		}
		for _, end := range []struct{ which, name string }{{"from", t.From}, {"to", t.To}} {
			switch {
			case end.name == "":
				v.add(CodeUnknownState, contract.SeverityError, tloc, "", "a transition of %s has no %s state", MachineRef(o, m), end.which)
			case StateNamed(m, end.name) == nil:
				v.add(CodeUnknownState, contract.SeverityError, tloc, "domainforge machine state add "+textsafe.ShellQuote(mref)+" "+textsafe.ShellQuote(end.name),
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
		sref := textsafe.ShellQuote(mref + "/" + s.Name)
		switch {
		case !s.Terminal && outgoing[s.Name] == 0:
			v.add(CodeDeadEnd, contract.SeverityWarning, sloc, "domainforge machine state edit "+sref+" --terminal, or domainforge machine transition add "+textsafe.ShellQuote(mref)+" "+textsafe.ShellQuote(s.Name)+" <To> --event <Event>",
				"%s/%s has no way out but is not terminal: mark it terminal, or add a transition from it", MachineRef(o, m), s.Name)
		case s.Terminal && outgoing[s.Name] > 0:
			v.add(CodeTerminalExit, contract.SeverityWarning, sloc, "domainforge machine state edit "+sref+" --terminal=false",
				"%s/%s is terminal but has %d %s out of it", MachineRef(o, m), s.Name, outgoing[s.Name], textsafe.Plural(outgoing[s.Name], "transition", "transitions"))
		}
	}
	v.checkOverlaps(c, o, m, mref)
}

func (v *validator) checkMachineField(c *Context, o *Object, m *Machine, loc, mref string) {
	if m.Field == "" {
		v.add(CodeUnknownField, contract.SeverityError, loc, "domainforge machine edit "+textsafe.ShellQuote(mref)+" --field status",
			"%s is bound to no field: name the field of %s that holds its state", MachineRef(o, m), o.Name)
		return
	}
	f := FieldNamed(o, m.Field)
	if f == nil {
		v.add(CodeUnknownField, contract.SeverityError, loc,
			"domainforge object field add "+textsafe.ShellQuote(c.Name+"."+o.Name)+" "+textsafe.ShellQuote(m.Field)+" string",
			"%s is bound to the field %s, which %s does not have", MachineRef(o, m), m.Field, o.Name)
		return
	}
	v.checkFieldType(c, o, m, f, loc)
	if len(f.Enum) == 0 {
		return
	}
	v.checkSameValue(c, o, m, f, loc)
	if len(m.States) == 0 {
		return // nothing to compare yet: machine.no_initial says what to add
	}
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
	// One hint that never removes what was written (docs/project-format.md,
	// Hints): enum values with no state yet add the next state; states
	// missing from the enum add them to it; both, the states' values.
	field := textsafe.ShellQuote(c.Name + "." + o.Name + "." + f.Name)
	hint := "domainforge object field edit " + field + " --enum " + textsafe.ShellQuote(stateEnum(m, f))
	switch {
	case len(missing) == 0:
		if s := stateFromValue(extra[0]); s != "" {
			hint = "domainforge machine state add " + textsafe.ShellQuote(c.Name+"."+MachineRef(o, m)) + " " + textsafe.ShellQuote(s)
		}
	case len(extra) == 0:
		union := slices.Clone(f.Enum)
		for _, s := range missing {
			union = append(union, strings.ToLower(s))
		}
		hint = "domainforge object field edit " + field + " --enum " + textsafe.ShellQuote(strings.Join(union, ","))
	}
	v.add(CodeStateMismatch, contract.SeverityWarning, loc, hint,
		"%s.%s holds the state of %s, but they differ (%s)", o.Name, f.Name, MachineRef(o, m), strings.Join(parts, "; "))
}

// noInitialHint is machine.no_initial's fix: mark the first state
// initial, or, with no states yet and a status field with an enum, add its
// first value as the initial state (docs/project-format.md, Hints).
func noInitialHint(o *Object, m *Machine, mref string) string {
	first := "<State>"
	if len(m.States) > 0 {
		first = m.States[0].Name
	} else if f := FieldNamed(o, m.Field); f != nil && len(f.Enum) > 0 {
		if s := stateFromValue(f.Enum[0]); s != "" {
			return "domainforge machine state add " + textsafe.ShellQuote(mref) + " " + textsafe.ShellQuote(s) + " --initial"
		}
	}
	return "domainforge machine state edit " + textsafe.ShellQuote(mref+"/"+first) + " --initial"
}

// stateFromValue is the state an enum value names: requested is
// Requested, in_progress InProgress; "" when that is no identifier.
func stateFromValue(v string) string {
	var b strings.Builder
	upper := true
	for _, r := range v {
		if r == '_' || r == '-' || r == ' ' {
			upper = true
			continue
		}
		if upper {
			b.WriteString(strings.ToUpper(string(r)))
			upper = false
		} else {
			b.WriteRune(r)
		}
	}
	if s := b.String(); IsIdentifier(s) {
		return s
	}
	return ""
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
		"domainforge object field edit "+textsafe.ShellQuote(c.Name+"."+o.Name+"."+f.Name)+" --type string",
		"%s is bound to %s.%s, which is %s; a status field holds state names, so it is a string (with an enum of the states)", MachineRef(o, m), o.Name, f.Name, aType(f.Type))
}

// checkSameValue warns when two states are the same enum value
// (OnHold and On_Hold are both onhold): the field cannot tell them apart.
func (v *validator) checkSameValue(c *Context, o *Object, m *Machine, f *Field, loc string) {
	for i, a := range m.States {
		for _, b := range m.States[i+1:] {
			if sameValue(a.Name, b.Name) {
				v.add(CodeStateMismatch, contract.SeverityWarning, loc, "domainforge rename "+textsafe.ShellQuote(c.Name+"."+MachineRef(o, m)+"/"+b.Name)+" <Name>",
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
				"domainforge machine edit "+textsafe.ShellQuote(c.Name+"."+MachineRef(o, m))+" --field <another field>",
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
		v.add(CodeUnknownEvent, contract.SeverityError, tloc, "domainforge machine transition edit "+textsafe.ShellQuote(c.Name+"."+MachineRef(o, m)+"/"+t.Key())+" --event <Event>",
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
		v.add(CodeUnknownEvent, contract.SeverityError, tloc, "domainforge object add "+textsafe.ShellQuote(home+"."+name)+" --kind event",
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
				"domainforge machine transition add "+textsafe.ShellQuote(mref)+" <From> "+textsafe.ShellQuote(s.Name)+" --event <Event>",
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
				"domainforge machine transition edit "+textsafe.ShellQuote(mref+"/"+b.Key())+" --guard '<a condition the other excludes>'",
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
		v.add(CodeFlowDupFailure, contract.SeverityWarning, sloc, "domainforge flow failure edit "+textsafe.ShellQuote(c.Name+"."+f.Name+"/"+s.Command)+" "+strconv.Itoa(i+1)+" --when <another>",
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
				v.add(CodeFlowUnknownObject, contract.SeverityError, sloc, "domainforge object add "+textsafe.ShellQuote(home+"."+obj)+" --kind "+kinds[0],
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

// checkEnumFormats warns of enum values that are not valid in the field's
// format (not-a-uuid on a uuid field): no instance can hold one.
func (v *validator) checkEnumFormats(c *Context, o *Object, f *Field) {
	for _, d := range OwnFormats(f) {
		var bad []string
		n := 0
		for _, e := range f.Enum {
			if !d.Valid(e) {
				if n++; n <= 5 {
					bad = append(bad, strconv.Quote(Clip(e)))
				}
			}
		}
		if n == 0 {
			continue
		}
		if n > len(bad) {
			bad = append(bad, fmt.Sprintf("and %d more", n-len(bad)))
		}
		v.add(CodeBadConstraint, contract.SeverityWarning, fieldLoc(c, o, f),
			"domainforge object field edit "+textsafe.ShellQuote(c.Name+"."+o.Name+"."+f.Name)+" --enum <values>",
			"%s.%s has the format %s, but its enum has %s, which %s not valid in it",
			o.Name, f.Name, d.Name, strings.Join(bad, ", "), textsafe.Plural(n, "is", "are"))
	}
}
