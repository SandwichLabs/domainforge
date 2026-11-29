package core

// The noun rm commands that are the generic rm with the kind fixed
// (docs/project-format.md, One spelling per action): CLI only, each with
// its own input so its argument has the noun's name in --help.

import (
	"context"
)

// MachineRmIn removes a state machine.
type MachineRmIn struct {
	Machine string `json:"machine" arg:"machine" jsonschema:"the machine: Context.Object#machine (Ordering.Order#lifecycle)"`
	Yes     bool   `json:"yes,omitempty" flag:"yes" jsonschema:"confirm the removal"`
	DryRun  bool   `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes and the problems they would leave, without writing (needs no {{yes}})"`
}

// MachineStateRmIn removes a state of a machine.
type MachineStateRmIn struct {
	State  string `json:"state" arg:"state" jsonschema:"the state: Context.Object#machine/State"`
	Yes    bool   `json:"yes,omitempty" flag:"yes" jsonschema:"confirm the removal"`
	DryRun bool   `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes and the problems they would leave, without writing (needs no {{yes}})"`
}

// MachineTransitionRmIn removes a transition of a machine.
type MachineTransitionRmIn struct {
	Transition string `json:"transition" arg:"transition" jsonschema:"the transition: Context.Object#machine/From:Event:To"`
	Yes        bool   `json:"yes,omitempty" flag:"yes" jsonschema:"confirm the removal"`
	DryRun     bool   `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes and the problems they would leave, without writing (needs no {{yes}})"`
}

// RuleRmIn removes a rule.
type RuleRmIn struct {
	Rule   string `json:"rule" arg:"rule" jsonschema:"the rule: R-nnn, or its meta URI when two objects share the ID"`
	Yes    bool   `json:"yes,omitempty" flag:"yes" jsonschema:"confirm the removal"`
	DryRun bool   `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes and the problems they would leave, without writing (needs no {{yes}})"`
}

// FlowRmIn removes a flow.
type FlowRmIn struct {
	Flow   string `json:"flow" arg:"flow" jsonschema:"the flow: Context.Flow"`
	Yes    bool   `json:"yes,omitempty" flag:"yes" jsonschema:"confirm the removal"`
	DryRun bool   `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes and the problems they would leave, without writing (needs no {{yes}})"`
}

// FlowStepRmIn removes a step of a flow.
type FlowStepRmIn struct {
	Step   string `json:"step" arg:"step" jsonschema:"the step: Context.Flow/Command"`
	Yes    bool   `json:"yes,omitempty" flag:"yes" jsonschema:"confirm the removal"`
	DryRun bool   `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes and the problems they would leave, without writing (needs no {{yes}})"`
}

// nounRm is the generic rm of one kind as the command path's operation.
func nounRm[In any](name string, path []string, summary, kind string, ref func(In) (string, bool, bool)) Op[In, EditOut] {
	verb := ""
	for i, p := range path {
		if i > 0 {
			verb += " "
		}
		verb += p
	}
	return Op[In, EditOut]{
		Meta: Meta{Name: name, Destructive: true, Path: path, Summary: summary},
		Run: func(ctx context.Context, d Deps, in In) (Result[EditOut], error) {
			r, yes, dry := ref(in)
			return remove(ctx, d, RmIn{Ref: r, Kind: kind, Yes: yes, DryRun: dry}, verb)
		},
	}
}

// MachineRm removes a state machine; what names its states is reported.
func MachineRm() Op[MachineRmIn, EditOut] {
	op := nounRm("machine.rm", []string{"machine", "rm"}, "Remove a state machine with its states and transitions; references to it are reported, not rewritten", KindMachine,
		func(in MachineRmIn) (string, bool, bool) { return in.Machine, in.Yes, in.DryRun })
	op.Examples = []Example{{Args: `machine rm 'Payments.Payment#lifecycle' --dry-run`, Comment: "what removing a machine takes with it"}}
	return op
}

// MachineStateRm removes a state; its transitions are reported broken.
func MachineStateRm() Op[MachineStateRmIn, EditOut] {
	return nounRm("machine.state.rm", []string{"machine", "state", "rm"}, "Remove a state from a state machine; the transitions and flows that name it are reported, not rewritten", KindState,
		func(in MachineStateRmIn) (string, bool, bool) { return in.State, in.Yes, in.DryRun })
}

// MachineTransitionRm removes a transition.
func MachineTransitionRm() Op[MachineTransitionRmIn, EditOut] {
	return nounRm("machine.transition.rm", []string{"machine", "transition", "rm"}, "Remove a transition from a state machine", KindTransition,
		func(in MachineTransitionRmIn) (string, bool, bool) { return in.Transition, in.Yes, in.DryRun })
}

// RuleRm removes a rule.
func RuleRm() Op[RuleRmIn, EditOut] {
	return nounRm("rule.rm", []string{"rule", "rm"}, "Remove a rule with its test cases", KindRule,
		func(in RuleRmIn) (string, bool, bool) { return in.Rule, in.Yes, in.DryRun })
}

// FlowRm removes a flow.
func FlowRm() Op[FlowRmIn, EditOut] {
	return nounRm("flow.rm", []string{"flow", "rm"}, "Remove a flow with its steps, instances and interruptions", KindFlow,
		func(in FlowRmIn) (string, bool, bool) { return in.Flow, in.Yes, in.DryRun })
}

// FlowStepRm removes a step of a flow.
func FlowStepRm() Op[FlowStepRmIn, EditOut] {
	return nounRm("flow.step.rm", []string{"flow", "step", "rm"}, "Remove a step from a flow with its failure paths", KindStep,
		func(in FlowStepRmIn) (string, bool, bool) { return in.Step, in.Yes, in.DryRun })
}
