//go:build !js

package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/contract/contracttest"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/store"
)

// example returns a project in a copy of examples/checkout.
func example(t *testing.T) *project { return newProject(t, copyExample(t)) }

// with runs setup commands, which must succeed, before the case's.
func with(setup ...[]string) func(t *testing.T) *project {
	return func(t *testing.T) *project {
		p := example(t)
		for _, args := range setup {
			r := p.run(args...)
			require.Equal(t, contract.ExitOK, r.code, "%v: %s%s", args, r.stdout, r.stderr)
		}
		return p
	}
}

func TestCRUD_Golden(t *testing.T) {
	withDB := func(schema core.SchemaDB) func(t *testing.T) *project {
		return func(t *testing.T) *project {
			p := example(t)
			p.schema = schema
			return p
		}
	}
	twoMoneys := with([]string{"object", "add", "Payments.Money", "--kind", "value_object"})
	cases := []struct {
		name     string
		setup    func(t *testing.T) *project
		args     []string
		wantCode int
	}{
		// context
		{"context_add.json", example, []string{"context", "add", "Shipping", "--description", "Getting orders to customers.", "--json"}, contract.ExitOK},
		{"context_rename_taken.json", example, []string{"context", "rename", "Payments", "Ordering", "--json"}, contract.ExitConflict},
		{"context_add_exists.json", example, []string{"context", "add", "Ordering", "--json"}, contract.ExitConflict},
		{"context_add_if_not_exists.json", example, []string{"context", "add", "Ordering", "--if-not-exists", "--json"}, contract.ExitOK},
		{"context_list.txt", example, []string{"context", "list"}, contract.ExitOK},
		{"context_show.json", example, []string{"context", "show", "Payments", "--json"}, contract.ExitOK},
		{"context_show_not_found.json", example, []string{"context", "show", "Shipping", "--json"}, contract.ExitNotFound},
		{"context_rename.json", example, []string{"context", "rename", "Payments", "Billing", "--json"}, contract.ExitOK},
		{"context_edit.json", example, []string{"context", "edit", "Payments", "--description", "Charging for orders.", "--json"}, contract.ExitOK},
		{"context_edit_nothing.json", example, []string{"context", "edit", "Payments", "--json"}, contract.ExitUsage},
		{"context_edit_clear.txt", example, []string{"context", "edit", "Payments", "--description", ""}, contract.ExitOK},
		{"object_show_source.json", example, []string{"object", "show", "Payments.Payment", "--source", "--json"}, contract.ExitOK},
		{"term_list_usage.json", example, []string{"term", "list", "--usage", "--json"}, contract.ExitOK},
		{"context_rm_needs_yes.json", example, []string{"context", "rm", "Ordering", "--json"}, contract.ExitUsage},
		{"context_rm.txt", example, []string{"context", "rm", "Payments", "--yes"}, contract.ExitOK},
		{"context_relate.json", example, []string{"context", "relate", "Payments", "Ordering", "--kind", "conformist", "--note", "", "--json"}, contract.ExitOK},
		{"context_relate_bad_kind.json", example, []string{"context", "relate", "Payments", "Ordering", "--kind", "friends", "--json"}, contract.ExitUsage},
		{"context_unrelate_dry_run.txt", example, []string{"context", "unrelate", "Ordering", "Payments", "--dry-run"}, contract.ExitOK},
		// object
		{"object_add.json", example, []string{"object", "add", "Ordering.Refund", "--kind", "value_object", "--description", "Money given back.", "--json"}, contract.ExitOK},
		{"object_add_no_context.json", example, []string{"object", "add", "Shipping.Parcel", "--kind", "entity", "--json"}, contract.ExitNotFound},
		{"object_add_exists.json", example, []string{"object", "add", "Ordering.Order", "--kind", "aggregate", "--json"}, contract.ExitConflict},
		{"object_add_no_kind.json", example, []string{"object", "add", "Ordering.Refund", "--json"}, contract.ExitUsage},
		{"object_list.txt", example, []string{"object", "list"}, contract.ExitOK},
		{"object_list_context.json", example, []string{"object", "list", "--context", "Payments", "--json"}, contract.ExitOK},
		{"object_show.json", example, []string{"object", "show", "Customer", "--json"}, contract.ExitOK},
		{"object_show_ambiguous.json", twoMoneys, []string{"object", "show", "Money", "--json"}, contract.ExitUsage},
		{"object_show_not_found.json", example, []string{"object", "show", "Ordering.Basket", "--json"}, contract.ExitNotFound},
		{"object_edit.json", example, []string{"object", "edit", "Ordering.OrderPlaced", "--description", "An order was placed.", "--json"}, contract.ExitOK},
		{"object_edit_nothing.json", example, []string{"object", "edit", "Ordering.Order", "--json"}, contract.ExitUsage},
		{"object_rename.json", example, []string{"object", "rename", "Ordering.Customer", "Client", "--json"}, contract.ExitOK},
		{"object_rename_taken.json", example, []string{"object", "rename", "Ordering.Customer", "Money", "--json"}, contract.ExitConflict},
		{"object_mv_dry_run.txt", example, []string{"object", "mv", "Ordering.Money", "Payments", "--dry-run"}, contract.ExitOK},
		{"object_rm_needs_yes.json", example, []string{"object", "rm", "Ordering.Money", "--json"}, contract.ExitUsage},
		{"object_rm.json", example, []string{"object", "rm", "Ordering.Customer", "--yes", "--json"}, contract.ExitOK},
		// field
		{"field_add.json", example, []string{"object", "field", "add", "Ordering.Customer", "phone", "string", "--description", "A number to call.", "--json"}, contract.ExitOK},
		{"field_add_bad_type.json", example, []string{"object", "field", "add", "Ordering.Customer", "phone", "ref string", "--json"}, contract.ExitUsage},
		{"field_add_exists.json", example, []string{"object", "field", "add", "Ordering.Customer", "name", "string", "--json"}, contract.ExitConflict},
		{"field_edit.json", example, []string{"object", "field", "edit", "Ordering.Order.status", "--enum", "draft,placed", "--required", "--schema", "", "--json"}, contract.ExitOK},
		{"field_rename.json", example, []string{"object", "field", "rename", "Ordering.Order.placedAt", "orderedAt", "--json"}, contract.ExitOK},
		{"field_mv.txt", example, []string{"object", "field", "mv", "Ordering.Order.placedAt", "--after", "id"}, contract.ExitOK},
		{"field_not_found.json", example, []string{"object", "field", "edit", "Ordering.Order.price", "--required", "--json"}, contract.ExitNotFound},
		{"field_ambiguous.json", with([]string{"object", "add", "Payments.Money", "--kind", "value_object"},
			[]string{"object", "field", "add", "Payments.Money", "amount", "decimal"}), []string{"object", "field", "rename", "Money.amount", "value", "--json"}, contract.ExitUsage},
		{"field_rm_needs_yes.json", example, []string{"object", "field", "rm", "Ordering.Order.total", "--json"}, contract.ExitUsage},
		{"field_rm.json", example, []string{"object", "field", "rm", "Order.total", "-y", "--json"}, contract.ExitOK},
		// term
		{"term_add.json", example, []string{"term", "add", "Line Item", "--definition", "One product, in some quantity, on an order.", "--synonym", "Order line", "--synonym", "Line, item", "--json"}, contract.ExitOK},
		{"term_list.txt", example, []string{"term", "list"}, contract.ExitOK},
		{"term_show.json", example, []string{"term", "show", "Order", "--json"}, contract.ExitOK},
		{"term_edit.json", example, []string{"term", "edit", "Order", "--forbidden", "", "--json"}, contract.ExitOK},
		{"term_rm_needs_yes.json", example, []string{"term", "rm", "Payment", "--json"}, contract.ExitUsage},
		{"term_show_not_found.json", example, []string{"term", "show", "Basket", "--json"}, contract.ExitNotFound},
		{"term_add_exists.json", example, []string{"term", "add", "Order", "--json"}, contract.ExitConflict},
		// req
		{"req_add.json", example, []string{"req", "add", "--title", "Refund an order", "--acceptance", "The refund is at most the total.", "--json"}, contract.ExitOK},
		{"req_add_bad_status.json", example, []string{"req", "add", "--title", "Refund", "--status", "maybe", "--json"}, contract.ExitUsage},
		{"req_list.txt", example, []string{"req", "list"}, contract.ExitOK},
		{"req_show.json", example, []string{"req", "show", "REQ-002", "--json"}, contract.ExitOK},
		{"req_link.json", example, []string{"req", "link", "REQ-001", "Ordering.OrderLine", "--json"}, contract.ExitOK},
		{"req_unlink.json", example, []string{"req", "unlink", "REQ-002", "Payments.Payment", "--json"}, contract.ExitOK},
		{"req_rm.json", example, []string{"req", "rm", "REQ-002", "--yes", "--json"}, contract.ExitOK},
		{"req_rm_needs_yes.json", example, []string{"req", "rm", "REQ-001", "--json"}, contract.ExitUsage},
		{"req_show_not_found.json", example, []string{"req", "show", "REQ-009", "--json"}, contract.ExitNotFound},
		{"req_add_exists.json", example, []string{"req", "add", "--title", "Place an order", "--json"}, contract.ExitConflict},
		// schema mappings
		{"schema_map.json", withDB(knownTerms{}), []string{"schema", "map", "Ordering.OrderPlaced", "schema:Order", "--json"}, contract.ExitOK},
		{"schema_map_unchecked.json", example, []string{"schema", "map", "Ordering.OrderLine.price", "price", "--json"}, contract.ExitOK},
		{"schema_map_not_found.json", withDB(fixtureSearcher{}), []string{"schema", "map", "Ordering.OrderPlaced", "schema:Nope", "--json"}, contract.ExitNotFound},
		{"schema_map_fields.json", withDB(knownTerms{}), []string{"schema", "map", "Ordering.Order", "schema:Order", "--field", "id=schema:orderNumber", "--field", "total=schema:totalPaymentDue", "--json"}, contract.ExitOK},
		{"schema_map_fields_missing.json", withDB(knownTerms{}), []string{"schema", "map", "Ordering.Order", "schema:Order", "--field", "status=schema:orderStatus", "--field", "nope=schema:orderDate", "--json"}, contract.ExitNotFound},
		{"schema_map_fields_bad.json", example, []string{"schema", "map", "Ordering.Order", "schema:Order", "--field", "status", "--json"}, contract.ExitUsage},
		{"schema_map_fields_twice.json", example, []string{"schema", "map", "Ordering.Order", "schema:Order", "--field", "status=a", "--field", "status=b", "--json"}, contract.ExitUsage},
		{"schema_map_fields_on_field.json", example, []string{"schema", "map", "Ordering.Order.status", "orderStatus", "--field", "x=y", "--json"}, contract.ExitUsage},
		{"schema_unmap.json", example, []string{"schema", "unmap", "Ordering.Order.status", "--custom", "--json"}, contract.ExitOK},
		// any element
		{"rm_ambiguous.json", example, []string{"rm", "Order", "--json"}, contract.ExitUsage},
		{"rm_relation.json", example, []string{"rm", "Payments -> Ordering", "--yes", "--json"}, contract.ExitOK},
		{"rename_term.json", example, []string{"rename", "Order", "Purchase", "--kind", "term", "--json"}, contract.ExitOK},
		{"rename_move.json", example, []string{"rename", "Ordering.Money", "Payments.Amount", "--json"}, contract.ExitOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := tc.setup(t).run(tc.args...)
			assert.Equal(t, tc.wantCode, r.code, "stdout: %s\nstderr: %s", r.stdout, r.stderr)
			golden(t, "crud_"+tc.name, r.stdout)
		})
	}
}

// A write reports the problems it introduces, and nothing validate would
// not report right after it.
func TestCRUD_ProblemsAreWhatValidateSees(t *testing.T) {
	p := example(t)
	steps := []struct {
		args []string
		want []string // codes of the problems it introduces
	}{
		{[]string{"object", "add", "Ordering.Refund", "--kind", "entity"}, []string{"ddd.entity_without_aggregate"}},
		{[]string{"object", "field", "add", "Ordering.Refund", "amount", "Monee"}, []string{"model.unknown_type"}},
		{[]string{"object", "field", "edit", "Ordering.Refund.amount", "--type", "Mony"}, []string{"model.unknown_type"}}, // another unknown type
		{[]string{"object", "edit", "Ordering.Refund", "--aggregate", "Nope"}, []string{"ddd.entity_without_aggregate"}},
		// Five fields lose their type, and Refund.amount's Mony no longer
		// suggests Money (its message changes); R-001's case, which
		// multiplies a price that is no longer a Money of decimals, cannot
		// be evaluated.
		{[]string{"object", "rm", "Ordering.Money", "--yes"}, []string{"model.unknown_type", "model.unknown_type", "model.unknown_type",
			"model.unknown_type", "model.unknown_type", "model.unknown_type", "rule.test_failed"}},
		{[]string{"context", "relate", "Ordering", "Payments", "--note", "Changed."}, []string{}},
		{[]string{"rename", "Ordering.Order", "Purchase", "--kind", "object"}, []string{}}, // Purchase is a synonym, and the old problems keep their identity
		{[]string{"schema", "map", "Ordering.Refund", "schema:MonetaryAmount"}, []string{"model.schema_unchecked"}},
	}
	key := func(pr contract.Problem) string { return pr.Code + " " + pr.URI + " " + pr.Message }
	for _, step := range steps {
		r := p.run(append(step.args, "--json")...)
		require.Equal(t, contract.ExitOK, r.code, "%v: %s", step.args, r.stdout)
		got := envelope(t, r).Problems
		assert.Equal(t, step.want, contracttest.CodesOf(got), "%v", step.args)
		v := envelope(t, p.run("validate", "--json"))
		all := map[string]bool{}
		for _, pr := range v.Problems {
			all[key(pr)] = true
		}
		for _, pr := range got {
			if pr.Code == "model.schema_unchecked" {
				continue // validate reports it once, in its own words
			}
			assert.True(t, all[key(pr)], "%v reported %s, which validate does not", step.args, key(pr))
		}
	}
}

// Writes that need confirmation write nothing without it, and dry runs
// need none.
func TestCRUD_ConfirmAndDryRunWriteNothing(t *testing.T) {
	p := example(t)
	before := readDir(t, p.dir)
	for _, args := range [][]string{
		{"object", "rm", "Ordering.Money"},
		{"rm", "Ordering", "--kind", "context"},
		{"object", "rm", "Ordering.Money", "--dry-run"},
		{"object", "mv", "Ordering.Money", "Payments", "--dry-run"},
		{"term", "add", "Refund", "--dry-run"},
	} {
		r := p.run(args...)
		assert.NotEqual(t, contract.ExitInternal, r.code, "%v", args)
	}
	assert.Equal(t, before, readDir(t, p.dir))
}

func readDir(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	require.NoError(t, filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		out[strings.TrimPrefix(path, dir)] = string(data)
		return err
	}))
	return out
}

// Moving an object to another context and back, and renaming a context,
// leave a project that validates as before, with every reference intact.
func TestCRUD_MoveAndRenameKeepReferences(t *testing.T) {
	p := example(t)
	p.schema = knownTerms{}
	for _, args := range [][]string{
		{"object", "mv", "Ordering.Money", "Payments"},
		{"context", "rename", "Payments", "Billing"},
		{"object", "rename", "Billing.Money", "Amount"},
	} {
		r := p.run(append(args, "--json")...)
		require.Equal(t, contract.ExitOK, r.code, "%v: %s", args, r.stdout)
	}
	r := p.run("validate", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	assert.NotContains(t, contracttest.CodesOf(envelope(t, r).Problems), "meta.stale_name")
	assert.NotContains(t, contracttest.CodesOf(envelope(t, r).Problems), "meta.dangling")
	order, err := os.ReadFile(filepath.Join(p.dir, "contexts", "ordering", "objects", "order.yaml"))
	require.NoError(t, err)
	assert.Contains(t, string(order), "type: Billing.Amount\n")
	payment, err := os.ReadFile(filepath.Join(p.dir, "contexts", "billing", "objects", "payment.yaml"))
	require.NoError(t, err)
	assert.Contains(t, string(payment), "type: Amount\n")
	assert.Contains(t, string(payment), "type: ref Ordering.Order\n")
}

// An add with --if-not-exists, run twice, changes nothing the second time.
func TestCRUD_AddsAreIdempotent(t *testing.T) {
	p := example(t)
	for _, args := range [][]string{
		{"context", "add", "Shipping", "--if-not-exists"},
		{"object", "add", "Shipping.Parcel", "--kind", "aggregate", "--if-not-exists"},
		{"object", "field", "add", "Shipping.Parcel", "weight", "decimal", "--if-not-exists"},
		{"term", "add", "Parcel", "--if-not-exists"},
		{"req", "add", "--title", "Ship an order", "--if-not-exists"},
		{"req", "link", "REQ-003", "Shipping.Parcel"},
	} {
		for i := range 2 {
			r := p.run(append(args, "--json")...)
			require.Equal(t, contract.ExitOK, r.code, "%v: %s", args, r.stdout)
			var out core.EditOut
			require.NoError(t, json.Unmarshal(envelope(t, r).Data, &out))
			if i == 1 {
				assert.Equal(t, core.ActionUnchanged, out.Action, "%v", args)
				assert.Empty(t, out.Files, "%v", args)
			}
		}
	}
}

// The phase 2 exit test: scripts/checkout.sh's commands, run in-process
// from an empty directory, build examples/checkout (identities aside),
// which validates without errors, and export | apply changes nothing.
func TestCheckoutScript_BuildsTheExample(t *testing.T) {
	script, err := os.Open(filepath.Join(exampleDir, "..", "..", "scripts", "checkout.sh"))
	require.NoError(t, err)
	defer func() { _ = script.Close() }()
	p := newProject(t, t.TempDir())
	in, n := false, 0
	sc := bufio.NewScanner(script)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		switch {
		case line == "# --- commands ---":
			in = true
		case line == "# --- end ---":
			in = false
		case in && strings.HasPrefix(line, "df "):
			args := shellWords(t, strings.TrimPrefix(line, "df "))
			r := p.run(append(args, "--json")...)
			require.Equal(t, contract.ExitOK, r.code, "%s: %s", line, r.stdout)
			n++
		}
	}
	require.NoError(t, sc.Err())
	require.Greater(t, n, 30)

	r := p.run("validate", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	assert.Equal(t, exportWithoutMeta(t, exampleDir), exportWithoutMeta(t, p.dir))
	// gen all, in the script, wrote the example's gen/ byte for byte.
	assert.Equal(t, readDir(t, filepath.Join(exampleDir, "gen")), readDir(t, filepath.Join(p.dir, "gen")))

	text := p.run("export")
	require.Equal(t, contract.ExitOK, text.code)
	p.stdin = text.stdout
	r = p.run("apply", "-f", "-", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	assert.JSONEq(t, `{"dry_run": false, "created": [], "updated": [], "files": []}`, string(envelope(t, r).Data))
}

// shellWords splits a command line the way sh does for the script's plain
// quoting: '…' and "…" with no escapes inside.
func shellWords(t *testing.T, line string) []string {
	t.Helper()
	var out []string
	var cur strings.Builder
	inWord := false
	for i := 0; i < len(line); i++ {
		switch c := line[i]; c {
		case ' ', '\t':
			if inWord {
				out = append(out, cur.String())
				cur.Reset()
				inWord = false
			}
		case '\'', '"':
			j := strings.IndexByte(line[i+1:], c)
			require.GreaterOrEqual(t, j, 0, "unterminated quote in %q", line)
			cur.WriteString(line[i+1 : i+1+j])
			i += j + 1
			inWord = true
		default:
			require.NotEqual(t, byte('\\'), c, "no escapes in the script's df lines: %q", line)
			cur.WriteByte(c)
			inWord = true
		}
	}
	if inWord {
		out = append(out, cur.String())
	}
	return out
}

// On a terminal, without --no-input, a removal asks first; the answer
// decides. Without a terminal it is the confirm.required error.
func TestCRUD_ConfirmsOnATerminal(t *testing.T) {
	for _, tc := range []struct {
		answer      string
		interactive bool
		want        int
		removed     bool
	}{
		{"y\n", true, contract.ExitOK, true},
		{"n\n", true, contract.ExitUsage, false},
		{"y\n", false, contract.ExitUsage, false},
	} {
		dir := copyExample(t)
		r := runWith(t, Options{
			OpenFiles:      func(dir string) (core.Files, error) { return store.Open(dir) },
			IDs:            seededIDs(4),
			Interactive:    tc.interactive,
			StderrTerminal: true,
			Stdin:          strings.NewReader(tc.answer),
		}, "object", "rm", "Ordering.Money", "--project", dir)
		assert.Equal(t, tc.want, r.code, "%+v: %s", tc, r.stderr)
		_, err := os.Stat(filepath.Join(dir, "contexts", "ordering", "objects", "money.yaml"))
		assert.Equal(t, tc.removed, os.IsNotExist(err), "%+v", tc)
		if tc.interactive {
			assert.Contains(t, r.stderr, "removing object Ordering.Money needs confirmation")
			assert.Contains(t, r.stderr, "\nGo ahead? [y/N] ")
			assert.Equal(t, 1, strings.Count(r.stderr, "OrderLine.price: type Money"), "what would break is shown once")
		}
	}
}

// Every command group has help of its own.
func TestGroupsHaveSummaries(t *testing.T) {
	t.Parallel()
	root := newRootCmd(newApp(Options{}, io.Discard, io.Discard))
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		for _, sub := range c.Commands() {
			if sub.HasSubCommands() {
				assert.NotEmpty(t, sub.Short, sub.CommandPath())
				walk(sub)
			}
		}
	}
	walk(root)
}

// schema map with --field is one write, all or none: a field that is
// missing writes nothing (the object's mapping neither), and a second run
// of the same mapping changes nothing.
func TestCRUD_SchemaMapFieldsAllOrNone(t *testing.T) {
	p := example(t)
	p.schema = knownTerms{}
	before := readDir(t, p.dir)
	r := p.run("schema", "map", "Ordering.Order", "schema:Thing", "--field", "id=schema:orderNumber", "--field", "nope=schema:x", "--json")
	require.Equal(t, contract.ExitNotFound, r.code, r.stdout)
	assert.Equal(t, before, readDir(t, p.dir), "nothing written")
	args := []string{"schema", "map", "Ordering.Order", "schema:Order", "--field", "id=schema:orderNumber", "--field", "total=schema:totalPaymentDue", "--json"}
	r = p.run(args...)
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	order, err := os.ReadFile(filepath.Join(p.dir, "contexts", "ordering", "objects", "order.yaml"))
	require.NoError(t, err)
	assert.Contains(t, string(order), "schema: schema:orderNumber")
	assert.Contains(t, string(order), "schema: schema:totalPaymentDue")
	assert.NotContains(t, string(order), "custom: true", "a mapped field is no longer custom")
	again := readDir(t, p.dir)
	r = p.run(args...)
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	assert.Contains(t, string(envelope(t, r).Data), `"action": "unchanged"`)
	assert.Equal(t, again, readDir(t, p.dir))
}

// countingTerms is knownTerms that counts its Lookups.
type countingTerms struct {
	knownTerms
	n *int
}

func (c countingTerms) Lookup(ctx context.Context, ids []string) (core.TermSet, error) {
	*c.n++
	return c.knownTerms.Lookup(ctx, ids)
}

// schema map --field checks every term with one Lookup, and more than
// core.MaxMapFields pairs fail fast (schema.map.too_large) before the
// project loads.
func TestCRUD_SchemaMapFieldsOneLookupAndCap(t *testing.T) {
	p := example(t)
	n := 0
	p.schema = countingTerms{n: &n}
	r := p.run("schema", "map", "Ordering.Order", "schema:Order", "--dry-run", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	alone := n
	n = 0
	r = p.run("schema", "map", "Ordering.Order", "schema:Order", "--field", "id=schema:orderNumber", "--field", "total=schema:totalPaymentDue", "--dry-run", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	assert.Equal(t, alone, n, "the fields' terms share the object's one Lookup (the rest are validation's)")
	args := []string{"schema", "map", "Ordering.Order", "schema:Order"}
	for i := 0; i <= core.MaxMapFields; i++ {
		args = append(args, "--field", fmt.Sprintf("f%d=schema:x", i))
	}
	before := readDir(t, p.dir)
	n = 0
	r = p.run(append(args, "--json")...)
	require.Equal(t, contract.ExitUsage, r.code, r.stdout)
	assert.Equal(t, []string{"schema.map.too_large"}, contracttest.CodesOf(envelope(t, r).Problems))
	assert.Equal(t, 0, n, "refused before any Lookup")
	assert.Equal(t, before, readDir(t, p.dir))
}

// With no database, schema map --field warns once, naming every term it
// could not check (the object's and each field's).
func TestCRUD_SchemaMapFieldsUnchecked(t *testing.T) {
	p := example(t)
	r := p.run("schema", "map", "Ordering.Order", "schema:Order", "--field", "id=schema:orderNumber", "--field", "total=schema:totalPaymentDue", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	var msgs []string
	for _, pr := range envelope(t, r).Problems {
		if pr.Code == "model.schema_unchecked" {
			msgs = append(msgs, pr.Message)
		}
	}
	require.Len(t, msgs, 1, r.stdout)
	for _, id := range []string{"schema:Order", "schema:orderNumber", "schema:totalPaymentDue"} {
		assert.Contains(t, msgs[0], id)
	}
}

// A field mapped by schema map --field is an ordinary mapping: a rename
// keeps it, export then apply changes nothing, and rm removes the field
// with its mapping.
func TestCRUD_SchemaMapFieldsFollowEdits(t *testing.T) {
	p := example(t)
	p.schema = knownTerms{}
	r := p.run("schema", "map", "Ordering.Order", "schema:Order", "--field", "total=schema:totalPaymentDue", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	r = p.run("object", "field", "rename", "Ordering.Order.total", "grandTotal", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	order, err := os.ReadFile(filepath.Join(p.dir, "contexts", "ordering", "objects", "order.yaml"))
	require.NoError(t, err)
	assert.Contains(t, string(order), "- name: grandTotal\n    type: Money\n    required: true\n    schema: schema:totalPaymentDue")
	// Round trip: the export applied again changes nothing.
	ex := p.run("export")
	require.Equal(t, contract.ExitOK, ex.code, ex.stderr)
	before := readDir(t, p.dir)
	p.stdin = ex.stdout
	r = p.run("apply", "-f", "-", "--check-unchanged", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	assert.Equal(t, before, readDir(t, p.dir))
	// rm: the field goes, and its mapping with it; the model validates.
	p.stdin = ""
	r = p.run("rm", "Ordering.Order.grandTotal", "--yes", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	order, err = os.ReadFile(filepath.Join(p.dir, "contexts", "ordering", "objects", "order.yaml"))
	require.NoError(t, err)
	assert.NotContains(t, string(order), "grandTotal")
	assert.NotContains(t, string(order), "schema:totalPaymentDue")
}
