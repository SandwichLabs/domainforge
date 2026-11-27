package gen

// The eval target's flows (docs/project-behaviour.md, Flows outside
// DomainForge): only what model.RunFlow reads, with every name the flow
// writes worked out here (model.FlowRunInstances, StepTargets,
// DeclaredTargets, HeldNames), so a runtime never resolves a flow's
// names; and examples, runs DomainForge made at generation, which the
// emitted tests replay.

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/model"
)

type evalFlow struct {
	Name          string              `json:"name"`
	Unsupported   string              `json:"unsupported,omitempty"`
	Instances     []evalFlowInstance  `json:"instances,omitempty"`
	Steps         []evalFlowStep      `json:"steps,omitempty"`
	Interruptions []evalInterruption  `json:"interruptions,omitempty"`
	Held          []string            `json:"held,omitempty"`
	Examples      []evalFlowExample   `json:"examples,omitempty"`
	src           *Source             `json:"-"`
	c             *model.Context      `json:"-"`
	f             *model.Flow         `json:"-"`
	insts         []model.RunInstance `json:"-"`
}

type evalFlowInstance struct {
	Name     string          `json:"name"`
	Object   string          `json:"object"`
	Implicit bool            `json:"implicit,omitempty"`
	Starts   []evalStart     `json:"starts,omitempty"`
	With     json.RawMessage `json:"with,omitempty"`
}

type evalStart struct {
	Machine string `json:"machine"`
	State   string `json:"state"`
}

// evalFlowStep is a step: its event as written, with the object it
// resolves to in the flow ("" for none), its targets and locks.
type evalFlowStep struct {
	Command  string            `json:"command"`
	Event    string            `json:"event,omitempty"`
	Target   string            `json:"target,omitempty"`
	Targets  []string          `json:"targets,omitempty"`
	Named    []string          `json:"named,omitempty"`
	Holds    []string          `json:"holds,omitempty"`
	Releases []string          `json:"releases,omitempty"`
	Failures []evalFlowFailure `json:"failures,omitempty"`
}

type evalFlowFailure struct {
	When    string   `json:"when"`
	Event   string   `json:"event,omitempty"`
	Target  string   `json:"target,omitempty"`
	Targets []string `json:"targets,omitempty"`
}

type evalInterruption struct {
	When    string   `json:"when"`
	Event   string   `json:"event,omitempty"`
	Target  string   `json:"target,omitempty"`
	Targets []string `json:"targets,omitempty"`
	// Every: it names no instance, so its event goes to every instance
	// of the run (not listed: a flow may have 1000).
	Every bool `json:"every,omitempty"`
}

// evalFlowExample is one run DomainForge made at generation: with no
// inputs, or with an interruption (by number) before the first step; its
// end and the step it ended at.
type evalFlowExample struct {
	Interrupt int    `json:"interrupt,omitempty"`
	Status    string `json:"status"`
	At        int    `json:"at,omitempty"`
}

// flows lists every flow of the model, in model order.
func (b *evalBuild) flows() []*evalFlow {
	var out []*evalFlow
	for _, c := range b.g.p.Contexts {
		for _, f := range c.Flows {
			out = append(out, b.flow(c, f))
		}
	}
	return out
}

// flowRefusal is why the evaluator cannot run f exactly (what validate
// reports as an error), or "".
func (b *evalBuild) flowRefusal(f *model.Flow, insts []model.RunInstance) string {
	r := b.g.r
	for _, ri := range insts {
		switch {
		case ri.Object == nil:
			return "the instance " + ri.Name + "'s aggregate does not resolve"
		case r.ImportOf(ri.Object) != nil || r.ContextOf(ri.Object) == nil:
			return "the instance " + ri.Name + "'s aggregate is imported"
		}
		for _, mm := range ri.Object.Machines {
			if st := model.InstanceStart(ri.Object, mm, ri.Decl); st != "" && model.StateNamed(mm, st) == nil {
				return "the instance " + ri.Name + " starts in a state its machine does not have"
			}
		}
		if ri.Decl != nil && ri.Decl.Start != "" {
			if mm, _ := model.StartState(ri.Object, ri.Decl.Start); mm == nil {
				return "the instance " + ri.Name + "'s start names no machine"
			}
		}
	}
	seen := map[string]bool{}
	for _, s := range f.Steps {
		if seen[s.Command] || s.Command == "" {
			return "two steps have the command " + s.Command
		}
		seen[s.Command] = true
	}
	return ""
}

// flowTarget is the local object a flow's event name resolves to, ""
// for none; ok is false for an imported one (an error validate reports).
func (b *evalBuild) flowTarget(f *model.Flow, name string) (string, bool) {
	if name == "" {
		return "", true
	}
	t := b.g.r.FlowObject(f, name)
	if t == nil {
		return "", true
	}
	if b.g.r.ImportOf(t) != nil || b.g.r.ContextOf(t) == nil {
		return "", false
	}
	return b.g.r.ExprName(t), true
}

func runNames(insts []model.RunInstance, idx []int) []string {
	var out []string
	for _, i := range idx {
		out = append(out, insts[i].Name)
	}
	return out
}

func (b *evalBuild) flow(c *model.Context, f *model.Flow) *evalFlow {
	r := b.g.r
	ef := &evalFlow{Name: c.Name + "." + f.Name, src: b.g.src.flow(c, f), c: c, f: f}
	insts := model.FlowRunInstances(r, f)
	ef.insts = insts
	refuse := func(why string) *evalFlow {
		ef.Unsupported = why
		b.refused(ef.src, "the flow "+ef.Name, why)
		return ef
	}
	if len(f.Steps) > model.MaxSimEvents || len(f.Instances) > model.MaxSimEvents {
		return refuse("it has more than 1000 steps or instances")
	}
	if why := b.flowRefusal(f, insts); why != "" {
		return refuse(why)
	}
	for _, ri := range insts {
		fi := evalFlowInstance{Name: ri.Name, Object: r.ExprName(ri.Object), Implicit: ri.Implicit}
		starts := model.InstanceStarts(ri.Object, ri.Decl)
		for _, mm := range ri.Object.Machines {
			if st, ok := starts[mm.Name]; ok {
				fi.Starts = append(fi.Starts, evalStart{Machine: mm.Name, State: st})
			}
		}
		if ri.Decl != nil && len(ri.Decl.With) > 0 {
			fi.With = evalTyped(ri.Decl.With)
		}
		ef.Instances = append(ef.Instances, fi)
	}
	held := model.HeldNames(f)
	for _, in := range f.Instances {
		if held[in.Name] {
			ef.Held = append(ef.Held, in.Name)
		}
	}
	if why := b.flowSteps(ef, f, insts, held); why != "" {
		return refuse(why)
	}
	if why := b.flowInterruptions(ef, f, insts); why != "" {
		return refuse(why)
	}
	ef.Examples = b.flowExamples(c, f)
	return ef
}

// flowSteps lowers f's steps into ef: each one's targets, locks (held
// instances only) and failure paths; why one cannot be, or "".
func (b *evalBuild) flowSteps(ef *evalFlow, f *model.Flow, insts []model.RunInstance, held map[string]bool) string {
	r := b.g.r
	onlyHeld := func(names []string) []string {
		var out []string
		for _, n := range names {
			if held[n] && !slices.Contains(out, n) {
				out = append(out, n)
			}
		}
		return out
	}
	for _, s := range f.Steps {
		es := evalFlowStep{Command: s.Command, Event: s.Event, Named: onlyHeld(s.Named()), Holds: onlyHeld(s.Holds), Releases: onlyHeld(s.Releases)}
		var ok bool
		if es.Target, ok = b.flowTarget(f, s.Event); !ok {
			return "the step " + s.Command + "'s event is imported"
		}
		es.Targets = runNames(insts, model.RunTargetsOf(r, f, insts, s))
		for _, fp := range s.Failures {
			efp := evalFlowFailure{When: fp.When, Event: fp.Event}
			if efp.Target, ok = b.flowTarget(f, fp.Event); !ok {
				return "a failure path of " + s.Command + " names an imported event"
			}
			efp.Targets = es.Targets
			if names := fp.Targets(); len(names) > 0 {
				efp.Targets = nil
				if ts, ok := model.DeclaredTargets(r, f, names); ok {
					efp.Targets = runNames(insts, runIndexesOf(insts, ts))
				}
			}
			es.Failures = append(es.Failures, efp)
		}
		ef.Steps = append(ef.Steps, es)
	}
	return ""
}

// flowInterruptions lowers f's interruptions into ef, each with its
// targets (every instance when it names none); why one cannot be, or "".
func (b *evalBuild) flowInterruptions(ef *evalFlow, f *model.Flow, insts []model.RunInstance) string {
	for _, it := range f.Interruptions {
		ei := evalInterruption{When: it.When, Event: it.Event}
		var ok bool
		if ei.Target, ok = b.flowTarget(f, it.Event); !ok {
			return "an interruption names an imported event"
		}
		if names := it.Targets(); len(names) > 0 {
			if ts, ok := model.DeclaredTargets(b.g.r, f, names); ok {
				ei.Targets = runNames(insts, runIndexesOf(insts, ts))
			}
		} else {
			ei.Every = true
		}
		ef.Interruptions = append(ef.Interruptions, ei)
	}
	return ""
}

// runIndexesOf are the indexes in insts of the declared targets ts.
func runIndexesOf(insts []model.RunInstance, ts []model.StepTarget) []int {
	var out []int
	for _, t := range ts {
		for i, ri := range insts {
			if ri.Decl != nil && ri.Decl == t.In {
				out = append(out, i)
				break
			}
		}
	}
	return out
}

// flowExamples runs f with no inputs, and with each interruption before
// its first step: what model.RunFlow says, for the emitted tests.
func (b *evalBuild) flowExamples(c *model.Context, f *model.Flow) []evalFlowExample {
	if b.sc == nil {
		return nil
	}
	var out []evalFlowExample
	add := func(n int, in model.FlowRunInput) {
		res, err := model.RunFlow(context.Background(), b.g.p, b.sc, c, f, in)
		if err != nil || evalRunNotAuthoritative(res) {
			return
		}
		out = append(out, evalFlowExample{Interrupt: n, Status: res.End, At: res.At})
	}
	add(0, model.FlowRunInput{})
	if len(f.Steps) > 0 {
		for i := range min(len(f.Interruptions), evalMaxInterruptExamples) {
			add(i+1, model.FlowRunInput{Interrupt: &model.FlowRunInterrupt{Index: i}})
		}
	}
	return out
}

// evalMaxInterruptExamples caps a flow's interruption examples (each is a
// run of the whole flow's instances).
const evalMaxInterruptExamples = 8

// evalRunNotAuthoritative reports a run DomainForge decided past a cost
// or time limit somewhere.
func evalRunNotAuthoritative(res model.FlowRunOutput) bool {
	data, _ := json.Marshal(res)
	s := string(data)
	return strings.Contains(s, "too costly") || strings.Contains(s, "took too long")
}
