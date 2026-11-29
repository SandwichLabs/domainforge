package core

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// Effects (docs/project-behaviour.md, Effects) and an instance's with:
// values, as the commands take them: FIELD=EXPR and FIELD=VALUE, split at
// the first =; FIELD= alone removes it.

// EffectView is one effect of a transition.
type EffectView struct {
	Field      string `json:"field" jsonschema:"the field it sets"`
	Expression string `json:"expression" jsonschema:"the CEL expression whose value it sets, evaluated on the object before the transition"`
}

// effectViews lists a transition's effects, by field.
func effectViews(t *model.Transition) []EffectView {
	out := []EffectView{}
	for _, f := range t.EffectFields() {
		out = append(out, EffectView{Field: f, Expression: t.Effects[f]})
	}
	return out
}

// effectArg is one --effect: the field, and the expression ("" removes).
type effectArg struct{ field, expr string }

// parseEffects reads --effect FIELD=EXPR arguments, refusing a malformed
// one, an expression over the size limit or more than model.MaxEffects.
func parseEffects(args []string) ([]effectArg, error) {
	if len(args) > model.MaxEffects {
		return nil, usage(model.CodeTooLarge, fmt.Sprintf("a transition has at most %d effects; %d were given", model.MaxEffects, len(args)), "")
	}
	var out []effectArg
	for _, a := range args {
		f, e, ok := strings.Cut(a, "=")
		f = strings.TrimSpace(f)
		if !ok || f == "" {
			return nil, usage(model.CodeBadValue, fmt.Sprintf("an effect is FIELD=EXPRESSION (FIELD= removes it), not %q", a), "")
		}
		if err := exprTooLarge("an effect", e); err != nil {
			return nil, err
		}
		out = append(out, effectArg{f, strings.TrimSpace(e)})
	}
	return out, nil
}

// applyEffects sets the effects on t (clear first when asked), refusing a
// target its object cannot have (machine.effect_unknown_field,
// machine.effect_status, machine.effect_identity: exit 1, nothing
// written) and more than model.MaxEffects in all. Type errors are
// semantic: validate reports them, and the write goes ahead.
func applyEffects(o *model.Object, t *model.Transition, args []effectArg, clear bool) error {
	effects := maps.Clone(t.Effects)
	if clear || effects == nil {
		effects = map[string]string{}
	}
	for _, a := range args {
		if a.expr == "" {
			delete(effects, a.field)
			continue
		}
		if code, msg := model.EffectTarget(o, a.field); code != "" {
			return refusal(code, msg, model.EffectProblemField(a.field))
		}
		effects[a.field] = a.expr
	}
	if len(effects) > model.MaxEffects {
		return usage(model.CodeTooLarge, fmt.Sprintf("a transition has at most %d effects; this one would have %d", model.MaxEffects, len(effects)), "")
	}
	t.Effects = nil
	if len(effects) > 0 {
		t.Effects = effects
	}
	return nil
}

// refusal is a target the command refuses (exit 1, nothing written),
// with the cell it is about in field.
func refusal(code, msg, field string) error {
	return contract.Problems(contract.ExitInvalid, []contract.Problem{{Code: code, Severity: contract.SeverityError, Message: msg, Field: field}})
}

// withArg is one --with: the field, and the value as text ("" removes).
type withArg struct {
	field string
	value any
	drop  bool
}

// parseWith reads --with FIELD=VALUE arguments, each VALUE a YAML or JSON
// value.
func parseWith(args []string) ([]withArg, error) {
	var out []withArg
	for _, a := range args {
		f, text, ok := strings.Cut(a, "=")
		f = strings.TrimSpace(f)
		if !ok || f == "" {
			return nil, usage(model.CodeBadValue, fmt.Sprintf("a with value is FIELD=VALUE (FIELD= removes it), not %q", a), "")
		}
		if strings.TrimSpace(text) == "" {
			out = append(out, withArg{field: f, drop: true})
			continue
		}
		v, err := model.ParsePayload(text, "the value of "+f)
		if err != nil {
			return nil, err
		}
		if v == nil {
			return nil, usage(model.CodeBadValue, "null is no value for "+f+"; give FIELD= to remove it", "")
		}
		out = append(out, withArg{field: f, value: v})
	}
	return out, nil
}

// applyWith sets an instance's with: values (clear first when asked),
// refusing a field its aggregate o does not have or a status field
// (exit 1); a value that does not fit is semantic (flow.with_value), and
// the write goes ahead.
func applyWith(o *model.Object, in *model.Instance, args []withArg, clear bool) error {
	with := maps.Clone(in.With)
	if clear || with == nil {
		with = map[string]any{}
	}
	for _, a := range args {
		if a.drop {
			delete(with, a.field)
			continue
		}
		switch {
		case o == nil:
			return usage(model.CodeBadValue, "the instance's aggregate does not resolve, so its fields are unknown", "")
		case model.FieldNamed(o, a.field) == nil:
			return refusal(model.CodeWithUnknownField, fmt.Sprintf("%s has no field %s", o.Name, a.field), "with/"+a.field)
		case slices.ContainsFunc(o.Machines, func(m *model.Machine) bool { return m.Field == a.field }):
			return refusal(model.CodeWithStatus, fmt.Sprintf("%s.%s is the status field of a machine: give the instance's start instead", o.Name, a.field), "with/"+a.field)
		}
		with[a.field] = a.value
	}
	in.With = nil
	if len(with) > 0 {
		in.With = with
	}
	if err := model.CheckPayload(in.With, "the instance's with: values"); err != nil {
		return usage(model.CodeTooLarge, err.Error(), "")
	}
	return nil
}
