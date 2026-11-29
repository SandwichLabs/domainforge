package core

// Gone MCP inputs: names a tool took before S6 that a small model still
// sends (dry_run is every other write's). They are in the tool's input
// schema only so that a call sending one gets an envelope saying what to
// use instead (model.bad_value), not the SDK's bare refusal of an unknown
// property. They are never aliases: a call that sends one never runs
// (docs/contract.md, Gone inputs).

import (
	"encoding/json"

	"github.com/google/jsonschema-go/jsonschema"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// GoneInput is an input a tool no longer takes: Name the old one, Use the
// input that replaced it, Why what the tool does now.
type GoneInput struct {
	Name, Use, Why, Hint string
}

// GoneInputs are tool's gone inputs, by name.
func GoneInputs(tool string) []GoneInput {
	switch tool {
	case "generate":
		return []GoneInput{{Name: "dry_run", Use: "write",
			Why: "generate is a dry run unless write: true", Hint: "domainforge gen run --write"}}
	case "validate":
		return []GoneInput{{Name: "check", Use: "report",
			Why: "validate is a gate (it fails on any error, a stale import pin included) unless report: true", Hint: "domainforge validate --report"}}
	}
	return nil
}

// AddGoneInputs adds tool's gone inputs to its input schema s, each as a
// property of any type (a typed one would let the SDK refuse a wrong
// value before the envelope can) whose description names its
// replacement.
func AddGoneInputs(s *jsonschema.Schema, tool string) {
	for _, g := range GoneInputs(tool) {
		if s.Properties == nil {
			s.Properties = map[string]*jsonschema.Schema{}
		}
		s.Properties[g.Name] = &jsonschema.Schema{Description: "gone: use " + g.Use + " (" + g.Why + "); a call with " + g.Name + " is refused"}
	}
}

// GoneInputError is the refusal of a call to tool whose arguments hold a
// gone input, whatever its value (dry_run: false too): model.bad_value
// (exit 2) naming the replacement; nil when they hold none.
func GoneInputError(tool string, args json.RawMessage) error {
	gone := GoneInputs(tool)
	if len(gone) == 0 || len(args) == 0 {
		return nil
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(args, &m) != nil {
		return nil // the SDK has refused what is not an object
	}
	var probs []contract.Problem
	for _, g := range gone {
		if _, ok := m[g.Name]; ok {
			probs = append(probs, contract.Problem{Code: model.CodeBadValue, Severity: contract.SeverityError,
				Message: tool + " takes no " + g.Name + ": use " + g.Use + " (" + g.Why + ")", Hint: g.Hint})
		}
	}
	if len(probs) == 0 {
		return nil
	}
	return contract.Problems(contract.ExitUsage, probs)
}
