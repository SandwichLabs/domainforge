package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// object check --check (docs/project-behaviour.md, Checking an instance):
// exit 1 exactly when ok is false, a field issue per object.bad_field at
// its top-level field (Problem.Field is that field, a path in the object's
// definition), then each failing error-severity rule; the report is the
// CheckFailure's. Without --check the same state exits 0.
func TestObjectCheck_Gate(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, d := checkoutDeps(t, nil)
	bad := `{"total": {"amount": 1, "currency": "EUR"}, "lines": [{"quantity": 0, "price": {"amount": 1, "currency": "EUR"}}]}`

	plain, err := ObjectCheck().Run(ctx, d, ObjectCheckIn{Object: "Ordering.Order", Payload: bad})
	require.NoError(t, err, "a report without the check")
	require.False(t, plain.Data.OK)

	_, err = ObjectCheck().Run(ctx, d, ObjectCheckIn{Object: "Ordering.Order", Payload: bad, Check: true})
	require.Error(t, err)
	assert.Equal(t, contract.ExitInvalid, contract.ExitCode(err))
	var cf *CheckFailure
	require.True(t, errors.As(err, &cf))
	assert.Equal(t, plain.Data, cf.Report, "the report is the plain run's")
	probs := contract.ProblemsOf(err)
	var fields, rules int
	for _, p := range probs {
		switch p.Code {
		case CodeObjectBadField:
			fields++
			assert.Equal(t, contract.SeverityError, p.Severity)
			assert.NotContains(t, p.Field, "[", "Field is the top-level field, not the payload path")
			assert.NotContains(t, p.Field, ".")
			assert.Contains(t, p.Location, "Order."+p.Field)
		case CodeObjectRuleFailed:
			rules++
			assert.Equal(t, "rule R-001 fails on the state", p.Message)
			assert.Contains(t, p.Location, "(R-001)")
		}
	}
	assert.Equal(t, len(plain.Data.Fields), fields)
	assert.Equal(t, 1, rules, "R-001 (error) fails; R-002 is a warning and is not a finding")
	assert.Equal(t, CodeObjectBadField, probs[0].Code, "the field issues first")
	var nested *contract.Problem
	for i, p := range probs {
		if strings.HasPrefix(p.Message, "lines[0].quantity") {
			nested = &probs[i]
		}
	}
	require.NotNil(t, nested, "the payload path is in the message")
	assert.Equal(t, "lines", nested.Field)

	// A valid state passes, and so does one whose rules are unchecked.
	good := `{"id": "8a6e0804-2bd0-4672-b79d-d97027f9071a", "customer": "8a6e0804-2bd0-4672-b79d-d97027f9071b", "status": "draft", "total": {"amount": 0.2, "currency": "EUR"}, "lines": [{"id": "8a6e0804-2bd0-4672-b79d-d97027f9071c", "sku": "A", "quantity": 2, "price": {"amount": 0.1, "currency": "EUR"}}]}`
	res, err := ObjectCheck().Run(ctx, d, ObjectCheckIn{Object: "Ordering.Order", Payload: good, Check: true})
	require.NoError(t, err)
	assert.True(t, res.Data.OK)
}

// machine analyze --check fails on an error finding, its errors first;
// a machine with warnings alone passes, as it reports without the check.
func TestMachineAnalyze_Gate(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir, d := checkoutDeps(t, nil)
	res, err := MachineAnalyze().Run(ctx, d, MachineAnalyzeIn{Machine: "Ordering.Order#lifecycle", Check: true})
	require.NoError(t, err, "the example's machine has no error")
	assert.Zero(t, res.Data.Errors)

	f := filepath.Join(dir, "contexts", "ordering", "objects", "order.yaml")
	data, err := os.ReadFile(f)
	require.NoError(t, err)
	broken := strings.Replace(string(data), "guard: size(lines) > 0", "guard: size(lines) > 'x'", 1)
	require.NotEqual(t, string(data), broken)
	require.NoError(t, os.WriteFile(f, []byte(broken), 0o644))

	plain, err := MachineAnalyze().Run(ctx, d, MachineAnalyzeIn{Machine: "Ordering.Order#lifecycle"})
	require.NoError(t, err, "a report exits 0")
	require.Positive(t, plain.Data.Errors)

	_, err = MachineAnalyze().Run(ctx, d, MachineAnalyzeIn{Machine: "Ordering.Order#lifecycle", Check: true})
	require.Error(t, err)
	assert.Equal(t, contract.ExitInvalid, contract.ExitCode(err))
	probs := contract.ProblemsOf(err)
	assert.Equal(t, contract.SeverityError, probs[0].Severity)
	errs := 0
	for i, p := range probs {
		if p.Severity == contract.SeverityError {
			errs++
			assert.Equal(t, i, errs-1, "every error before any warning")
		}
	}
	assert.Equal(t, plain.Data.Errors, errs)
	var cf *CheckFailure
	require.True(t, errors.As(err, &cf))
	assert.Equal(t, plain.Data, cf.Report)
}

// gen.sources_left_out: once per run, the run's last problem, counting the
// objects' sources no running target's source_keys reach (each once); a
// note-only source never counts, a model without sources says nothing.
func TestGen_SourcesLeftOut(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir, d := checkoutDeps(t, nil)
	res, err := GenDiff().Run(ctx, d, GenerateIn{})
	require.NoError(t, err)
	for _, p := range res.Problems {
		assert.NotEqual(t, CodeSourcesLeftOut, p.Code, "the example's sources have a ref or url")
	}

	_, err = SourceAdd().Run(ctx, d, SourceAddIn{Ref: "Ordering.Order.total", Source: []string{`{path: src/order.go, line: 12}`, `{ref: "Spec 1", path: src/total.go}`}})
	require.NoError(t, err)
	_, err = SourceAdd().Run(ctx, d, SourceAddIn{Ref: "Ordering.Order#lifecycle", Source: []string{`{path: src/machine.go, symbol: OrderMachine}`}})
	require.NoError(t, err)
	res, err = GenDiff().Run(ctx, d, GenerateIn{})
	require.NoError(t, err)
	var left []contract.Problem
	for _, p := range res.Problems {
		if p.Code == CodeSourcesLeftOut {
			left = append(left, p)
		}
	}
	require.Len(t, left, 1, "once per run, whatever targets left them out")
	assert.Equal(t, CodeSourcesLeftOut, res.Problems[len(res.Problems)-1].Code, "the run's last problem")
	assert.Equal(t, "2 sources are left out of openapi and jsonschema by default (published documents carry ref and url only)", left[0].Message)
	assert.Equal(t, contract.SeverityInfo, left[0].Severity)
	assert.Empty(t, left[0].Hint)
	assert.Equal(t, model.ProjectFile, left[0].Location)

	// A source_keys the file sets: the message names the keys.
	_, err = GenSet().Run(ctx, d, GenSetIn{Target: "openapi", Key: "source_keys", Value: "ref,path"})
	require.NoError(t, err)
	res, err = GenDiff().Run(ctx, d, GenerateIn{})
	require.NoError(t, err)
	last := res.Problems[len(res.Problems)-1]
	require.Equal(t, CodeSourcesLeftOut, last.Code)
	assert.Equal(t, "2 sources are left out of jsonschema by default (published documents carry ref and url only)", last.Message,
		"openapi now writes the paths; jsonschema still leaves them out")
	_, err = GenSet().Run(ctx, d, GenSetIn{Target: "jsonschema", Key: "source_keys", Value: "ref"})
	require.NoError(t, err)
	res, err = GenDiff().Run(ctx, d, GenerateIn{})
	require.NoError(t, err)
	last = res.Problems[len(res.Problems)-1]
	assert.Equal(t, "2 sources are left out of jsonschema: they have none of the keys source_keys chooses (jsonschema: ref)", last.Message)
	_ = dir
}

// gen enable|disable|set|unset prune an entry left with only an enabled
// equal to the target's default (docs/generation.md, Output and settings).
func TestGen_PrunesADefaultEntry(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir, d := checkoutDeps(t, nil)
	path := filepath.Join(dir, model.ProjectFile)
	orig, err := os.ReadFile(path)
	require.NoError(t, err)
	_, err = GenEnable().Run(ctx, d, GenToggleIn{Target: "tla"})
	require.NoError(t, err)
	_, err = GenSet().Run(ctx, d, GenSetIn{Target: "tla", Key: "int_max", Value: "5"})
	require.NoError(t, err)
	_, err = GenDisable().Run(ctx, d, GenToggleIn{Target: "tla"})
	require.NoError(t, err)
	got, _ := os.ReadFile(path)
	assert.Contains(t, string(got), "enabled: false", "a setting is still there: the entry stays")
	_, err = GenUnset().Run(ctx, d, GenUnsetIn{Target: "tla", Key: "int_max"})
	require.NoError(t, err)
	got, _ = os.ReadFile(path)
	assert.Equal(t, string(orig), string(got), "no tla: {enabled: false} is left behind")

	// An enabled that differs from the default stays.
	_, err = GenDisable().Run(ctx, d, GenToggleIn{Target: "openapi"})
	require.NoError(t, err)
	got, _ = os.ReadFile(path)
	assert.Contains(t, string(got), "openapi:\n    enabled: false")
	// A second run changes nothing.
	again, err := GenDisable().Run(ctx, d, GenToggleIn{Target: "openapi"})
	require.NoError(t, err)
	assert.Equal(t, ActionUnchanged, again.Data.Action)
}

// gen targets: files is what it generates, on_disk what of its plan is
// there; a target enabled and never run generates files with none on disk.
func TestGenTargets_OnDisk(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, d := checkoutDeps(t, nil)
	_, err := GenEnable().Run(ctx, d, GenToggleIn{Target: "tla"})
	require.NoError(t, err)
	res, err := GenTargets().Run(ctx, d, EmptyIn{})
	require.NoError(t, err)
	for _, tg := range res.Data.Targets {
		switch tg.Name {
		case "openapi":
			assert.Equal(t, 1, tg.Files)
			assert.Equal(t, 1, tg.OnDisk)
		case "tla":
			assert.Positive(t, tg.Files)
			assert.Zero(t, tg.OnDisk)
			assert.Equal(t, StateNever, tg.State)
		}
	}
}

// A payload starting with @ (after white space) is a file reference only
// a payload flag reads: core refuses it, saying so, over any front end,
// and so for a value that is no payload flag's (--with).
func TestPayload_AtIsRefused(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, d := checkoutDeps(t, nil)
	for _, v := range []string{"@order.json", "  @x", "\ufeff@x"} {
		_, err := ObjectCheck().Run(ctx, d, ObjectCheckIn{Object: "Ordering.Order", Payload: v})
		require.Error(t, err, v)
		assert.Equal(t, contract.ExitUsage, contract.ExitCode(err))
		assert.Equal(t, model.CodePayload, contract.ProblemsOf(err)[0].Code)
		assert.Contains(t, contract.ProblemsOf(err)[0].Message, "starts with @: a payload flag reads @FILE")
	}
	_, err := parseWith([]string{"note=@x"})
	require.Error(t, err)
	assert.Equal(t, model.CodePayload, contract.ProblemsOf(err)[0].Code)
	assert.Equal(t, "the value of note starts with @: a payload flag reads @FILE; give the payload's JSON or YAML itself", contract.ProblemsOf(err)[0].Message)
}
