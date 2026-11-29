//go:build !js

package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
)

// polarityInputs are an operation's check and report inputs, an MCP-only
// one left out (machine.simulate's check is flow simulate's on the CLI).
func polarityInputs(d core.Descriptor) (check, report bool) {
	for i := range d.In.NumField() {
		f := d.In.Field(i)
		if f.Tag.Get("mcp") == "only" {
			continue
		}
		switch name, _, _ := strings.Cut(f.Tag.Get("json"), ","); name {
		case "check":
			check = true
		case "report":
			report = true
		}
	}
	return check, report
}

// gateWord is the polarity rule's test (docs/contract.md, Checks): a
// command whose last word is test, check or validate is a gate.
func gateWord(d core.Descriptor) bool {
	return slices.Contains([]string{"test", "check", "validate"}, d.Meta.Path[len(d.Meta.Path)-1])
}

// The polarity rule over the whole catalog (docs/contract.md, Checks):
// every command whose last word is test, check or validate gates and takes
// report, never check; every other command that reports a verdict takes
// check, never report; and the commands that take check are exactly the
// reports the contract lists. Then each one runs, on a model where it
// finds something: a gate exits 1 and its report 0 with the findings as
// problems, errors included; a report exits 0 and its check 1.
func TestPolarity_Catalog(t *testing.T) {
	t.Parallel()
	var gates, reports []string
	for _, op := range core.Operations() {
		d := op.Describe()
		check, report := polarityInputs(d)
		if gateWord(d) {
			gates = append(gates, d.Meta.Name)
			assert.True(t, report, "%s is a gate: it takes report", d.Meta.Name)
			assert.False(t, check, "%s is a gate: it takes no check", d.Meta.Name)
			continue
		}
		assert.False(t, report, "%s is not a gate: it takes no report", d.Meta.Name)
		if check {
			reports = append(reports, d.Meta.Name)
		}
	}
	assert.ElementsMatch(t, []string{"validate", "object.check", "rule.test", "gen.check"}, gates)
	assert.ElementsMatch(t, []string{"apply", "machine.analyze", "flow.simulate", "rule.typecheck", "gen.run"}, reports,
		"the reports with a verdict, and only they, take check")
}

// brokenGuard is the example with a guard that does not type-check: an
// error finding of machine analyze.
func brokenGuard(t *testing.T) *project {
	p := example(t)
	f := filepath.Join(p.dir, "contexts", "ordering", "objects", "order.yaml")
	data, err := os.ReadFile(f)
	require.NoError(t, err)
	broken := strings.Replace(string(data), "guard: size(lines) > 0", "guard: size(lines) > 'x'", 1)
	require.NotEqual(t, string(data), broken)
	require.NoError(t, os.WriteFile(f, []byte(broken), 0o644))
	return p
}

// Each gate and each report run on a model where they find something.
// gen check is left out: a violated TLA+ check needs the tla target and
// a model checker (TestGenCheck_* in internal/core run it).
func TestPolarity_Runs(t *testing.T) {
	const badState = `{"lines": [{"quantity": 100}], "total": {"amount": 10, "currency": "EUR"}}`
	cases := []struct {
		op    string
		setup func(*testing.T) *project
		args  []string
		gate  bool
	}{
		{"validate", badRef, []string{"validate"}, true},
		{"rule.test", failingRule, []string{"rule", "test"}, true},
		{"rule.test", failingRule, []string{"rule", "test", "R-001"}, true},
		{"object.check", example, []string{"object", "check", "Ordering.Order", "--payload", badState}, true},
		{"apply", withStdin(example, refundYAML), []string{"apply", "-f", "-", "--dry-run"}, false},
		{"machine.analyze", brokenGuard, []string{"machine", "analyze", "Ordering.Order#lifecycle"}, false},
		{"flow.simulate", example, []string{"flow", "simulate", "PlaceOrder"}, false},
		{"rule.typecheck", example, []string{"rule", "typecheck", "--object", "Ordering.Order", "--expression", "nope > 1"}, false},
		{"gen.run", stale, []string{"gen", "run"}, false},
	}
	ran := map[string]bool{}
	for _, tc := range cases {
		ran[tc.op] = true
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			p := tc.setup(t)
			plain := p.run(append(tc.args, "--json")...)
			flag := "--check"
			if tc.gate {
				flag = "--report"
			}
			flipped := p.run(append(tc.args, flag, "--json")...)
			gate, report := plain, flipped
			if !tc.gate {
				gate, report = flipped, plain
			}
			require.Equal(t, contract.ExitInvalid, gate.code, "the gate fails: %s", gate.stdout)
			genv := envelope(t, gate)
			assert.False(t, genv.OK)
			assert.Equal(t, "null", string(genv.Data))
			require.NotEmpty(t, genv.Problems)
			assert.Equal(t, contract.SeverityError, genv.Problems[0].Severity, "the verdict first")

			require.Equal(t, contract.ExitOK, report.code, "the report exits 0: %s", report.stdout)
			renv := envelope(t, report)
			assert.True(t, renv.OK)
			if !slices.Contains([]string{"flow.simulate", "apply", "gen.run"}, tc.op) {
				// A report's problems are its findings, errors included
				// (flow simulate's end, apply's changes and gen run's
				// files are their data: the check turns them into
				// problems).
				assert.True(t, slices.ContainsFunc(renv.Problems, func(p contract.Problem) bool { return p.Severity == contract.SeverityError }),
					"the report's findings are its problems: %s", report.stdout)
			}
		})
	}
	for _, op := range core.Operations() {
		d := op.Describe()
		check, _ := polarityInputs(d)
		if (gateWord(d) || check) && d.Meta.Name != "gen.check" {
			assert.True(t, ran[d.Meta.Name], "%s has a run here", d.Meta.Name)
		}
	}
}
