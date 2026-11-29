//go:build !js

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/cliform"
	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/model/modeltest"
	"github.com/SandwichLabs/domainforge/internal/store"
)

// The help screens (docs/contract.md, Help and usage errors): the
// Arguments block, the examples, booleans without [=true|false] and a
// patch boolean as [=false]; the golden catches a pflag bump.
func TestHelp_Golden(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"help_object_field_add.txt", []string{"object", "field", "add", "--help"}},
		{"help_object_field_edit.txt", []string{"object", "field", "edit", "--help"}},
		{"help_machine_simulate.txt", []string{"machine", "simulate", "--help"}},
		{"help_machine.txt", []string{"machine", "--help"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := run(t, nil, tc.args...)
			require.Equal(t, contract.ExitOK, r.code, r.stderr)
			assert.NotContains(t, r.stdout, "[=true|false]")
			golden(t, tc.name, r.stdout)
		})
	}
}

// A usage error names the failing command and what was probably meant, and
// its hint is that command's own --help (docs/contract.md, Help and usage
// errors).
func TestUsageErrors(t *testing.T) {
	for _, tc := range []struct {
		args      []string
		msg, hint string
	}{
		{[]string{"object", "shwo", "X"}, `unknown command "shwo" for "domainforge object" (did you mean show?)`, "domainforge object show --help"},
		{[]string{"object", "frob"}, `unknown command "frob" for "domainforge object"`, "domainforge object --help"},
		{[]string{"objects", "list"}, `unknown command "objects" for "domainforge" (did you mean object?)`, "domainforge object --help"},
		{[]string{"rule", "case", "add", "R-001", "--exp", "pass"}, "unknown flag: --exp (did you mean --expect?)", "domainforge rule case add --help"},
		{[]string{"rule", "case", "add", "R-001", "--expcet", "pass"}, "unknown flag: --expcet (did you mean --expect?)", "domainforge rule case add --help"},
		// A flag renamed without an alias says its new name, and still fails.
		{[]string{"flow", "simulate", "PlaceOrder", "--object", "order={}"}, "unknown flag: --object (did you mean --instance-payload?)", "domainforge flow simulate --help"},
		{[]string{"machine", "simulate", "Ordering.Order", "--instance-object", "order={}"},
			"unknown flag: --instance-object (did you mean flow simulate --instance-payload?)", "domainforge machine simulate --help"},
		{[]string{"machine", "simulate", "Ordering.Order", "--expect", "done"},
			"unknown flag: --expect (did you mean flow simulate --expect?)", "domainforge machine simulate --help"},
		{[]string{"object", "show"}, "object show takes <object>: got none", "domainforge object show --help"},
		{[]string{"object", "show", "a", "b"}, "object show takes <object>: got 2", "domainforge object show --help"},
		{[]string{"machine", "simulate", "--flow", "PlaceOrder"}, "machine simulate takes <machine>: got none", "domainforge machine simulate --help"},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			r := run(t, nil, append(tc.args, "--json")...)
			require.Equal(t, contract.ExitUsage, r.code, r.stdout)
			env := envelope(t, r)
			require.Len(t, env.Problems, 1)
			assert.Equal(t, "usage", env.Problems[0].Code)
			assert.Equal(t, tc.msg, env.Problems[0].Message)
			assert.Equal(t, tc.hint, env.Problems[0].Hint)
			// The hint runs: it is help, which needs no arguments.
			words, err := cliform.Split(strings.TrimPrefix(tc.hint, "domainforge "))
			require.NoError(t, err)
			assert.Equal(t, contract.ExitOK, run(t, nil, words...).code, tc.hint)
		})
	}
}

// Every renamed flag is gone from its command, and what it suggests
// exists.
func TestRenamedFlags_SuggestRealFlags(t *testing.T) {
	root := newRootCmd(newApp(Options{}, io.Discard, io.Discard))
	for path, flags := range renamedFlags() {
		cmd, _, err := root.Find(strings.Fields(path))
		require.NoError(t, err, path)
		for old, now := range flags {
			assert.Nil(t, cmd.Flags().Lookup(old), "%s --%s still exists", path, old)
			on, flag := path, strings.TrimPrefix(now, "--")
			if c, f, ok := strings.Cut(now, " --"); ok {
				on, flag = c, f
			}
			target, _, err := root.Find(strings.Fields(on))
			require.NoError(t, err, now)
			assert.NotNil(t, target.Flags().Lookup(flag), "%s --%s suggests %s, which does not exist", path, old, now)
		}
	}
}

// runIn runs a command line in dir, as a user in that directory would (the
// examples' -f model.yaml is relative to it), offline and with no input.
func runIn(t *testing.T, dir string, args ...string) result {
	t.Helper()
	isolate(t)
	t.Chdir(dir)
	var out, errb bytes.Buffer
	code := Run(context.Background(), append(args, "--offline", "--no-input"), &out, &errb, Options{
		Build: testBuild, IDs: seededIDs(7),
		OpenFiles: func(dir string) (core.Files, error) { return store.Open(dir) },
	})
	return result{code, out.String(), errb.String()}
}

// copyExampleWithModel is copyExample with model.yaml, which an example
// applies.
func copyExampleWithModel(t *testing.T) string {
	t.Helper()
	dir := copyExample(t)
	b, err := os.ReadFile(filepath.Join(exampleDir, "model.yaml"))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "model.yaml"), b, 0o644))
	return dir
}

// Every example --help shows runs on the checkout example as written, with
// exit 0 and no error problem (docs/model-internals.md, What opgen renders).
func TestExamples_Run(t *testing.T) {
	n := 0
	for _, d := range core.Operations() {
		m := d.Describe().Meta
		for _, e := range m.Examples {
			n++
			t.Run(e.Args, func(t *testing.T) {
				words, err := cliform.Split(e.Args)
				require.NoError(t, err)
				r := runIn(t, copyExampleWithModel(t), append(words, "--json")...)
				require.Equal(t, contract.ExitOK, r.code, "%s\n%s", r.stdout, r.stderr)
				for _, p := range envelope(t, r).Problems {
					assert.NotEqual(t, contract.SeverityError, p.Severity, "%s: %s", p.Code, p.Message)
				}
			})
		}
	}
	assert.GreaterOrEqual(t, n, 13, "the commonly used commands have examples")
}

// Following a hint as printed never ends in a usage error or a not-found
// (docs/project-format.md, Hints: A hint is the next step that works).
// Each case runs in a fresh copy; a <Placeholder> is the case's value.
func TestHints_Followed(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		code string
		fill map[string]string
	}{
		{"object add into a missing context", []string{"object", "add", "Sales.Order", "--description", "An order."}, "model.not_found", nil},
		{"object add with no kind", []string{"object", "add", "Ordering.Coupon", "--description", "A discount."}, "model.bad_value", nil},
		{"a field that is not there", []string{"rename", "Ordering.Order.totl", "sum"}, "model.not_found", nil},
		{"an object that is not there", []string{"rename", "Ordering.User", "Buyer"}, "model.not_found", nil},
		{"a context that is not there", []string{"rename", "Sales.Order", "Buyer"}, "model.not_found", nil},
		{"a state that is not there", []string{"rm", "Ordering.Order#lifecycle/Payd", "--dry-run"}, "model.not_found", nil},
		{"a machine that is not there", []string{"machine", "show", "Ordering.Customer#lifecycle"}, "model.not_found", nil},
		{"a step that is not there", []string{"rm", "Ordering.PlaceOrder/Settl", "--dry-run"}, "model.not_found", nil},
		{"a rule that is not there", []string{"rule", "show", "R-099"}, "model.not_found", nil},
		{"a meta URI that is not there", []string{"rm", "df://com.example.checkout/ordering/Nope#01ZZZZZZZZZZZZZZZZZZZZZZZZ", "--dry-run"}, "model.not_found", nil},
		{"init where a project is", []string{"init", "Checkout"}, "project.exists", nil},
		{"rule typecheck with nothing", []string{"rule", "typecheck"}, "model.bad_value", nil},
		{"rule typecheck with no expression", []string{"rule", "typecheck", "--object", "Ordering.Order"}, "model.bad_value", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := copyExample(t)
			r := runIn(t, dir, append(tc.args, "--json")...)
			require.NotEqual(t, contract.ExitOK, r.code, r.stdout)
			env := envelope(t, r)
			require.NotEmpty(t, env.Problems)
			p := env.Problems[0]
			require.Equal(t, tc.code, p.Code, p.Message)
			require.NotEmpty(t, p.Hint, p.Message)
			hint := p.Hint
			for k, v := range tc.fill {
				hint = strings.ReplaceAll(hint, "<"+k+">", v)
			}
			require.NotContains(t, hint, "<", "a placeholder left: %s", hint)
			words, err := cliform.Split(strings.TrimPrefix(hint, "domainforge "))
			require.NoError(t, err, hint)
			fresh := copyExample(t)
			modeltest.CopyProject(t, dir, fresh) // the same state the error left
			h := runIn(t, fresh, append(words, "--json")...)
			assert.NotContains(t, []int{contract.ExitUsage, contract.ExitNotFound}, h.code, "%s\n%s", hint, h.stdout)
		})
	}
}

// A noun's rm is rm with the kind fixed: every kind but a relation (whose
// is context unrelate) has one, and it removes an element of that kind
// (docs/project-format.md, One spelling per action).
func TestNounRm_EveryKind(t *testing.T) {
	cmds := map[string][]string{
		core.KindContext:     {"context", "rm", "Payments"},
		core.KindObject:      {"object", "rm", "Ordering.Money"},
		core.KindField:       {"object", "field", "rm", "Ordering.Order.placedAt"},
		core.KindTerm:        {"term", "rm", "Order"},
		core.KindRequirement: {"req", "rm", "REQ-002"},
		core.KindMachine:     {"machine", "rm", "Payments.Payment#lifecycle"},
		core.KindState:       {"machine", "state", "rm", "Payments.Payment#lifecycle/Declined"},
		core.KindTransition:  {"machine", "transition", "rm", "Ordering.Order#lifecycle/Paid:OrderShipped:Shipped"},
		core.KindRule:        {"rule", "rm", "R-002"},
		core.KindFlow:        {"flow", "rm", "Ordering.PlaceOrder"},
		core.KindStep:        {"flow", "step", "rm", "Ordering.PlaceOrder/CapturePayment"},
	}
	for _, kind := range core.ElementKinds() {
		if kind == core.KindRelation {
			continue
		}
		args, ok := cmds[kind]
		require.True(t, ok, "no noun rm for %s", kind)
		t.Run(kind, func(t *testing.T) {
			r := newProject(t, copyExample(t)).run(append(args, "--dry-run", "--json")...)
			require.Equal(t, contract.ExitOK, r.code, r.stdout)
			var data struct {
				Element struct{ Kind string } `json:"element_ref"`
			}
			require.NoError(t, json.Unmarshal(envelope(t, r).Data, &data))
			assert.Equal(t, kind, data.Element.Kind)
		})
	}
}
