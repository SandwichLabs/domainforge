//go:build !js

package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/contract/contracttest"
	"github.com/SandwichLabs/domainforge/internal/core"
)

func editOut(t *testing.T, r result) core.EditOut {
	t.Helper()
	var out core.EditOut
	require.NoError(t, json.Unmarshal(envelope(t, r).Data, &out), r.stdout)
	return out
}

func paths(files []core.FileChange) []string {
	out := []string{}
	for _, f := range files {
		out = append(out, f.Op+" "+f.Path)
	}
	return out
}

// An edit writes only the files its own change touches. Pending
// normalisation elsewhere (a hand comment, a field with no identity, a hand
// rename) is left for fmt, and reported once as model.pending_fmt.
func TestEdit_WritesOnlyItsOwnFiles(t *testing.T) {
	dir := copyExample(t)
	edit := func(rel, old, new string) {
		path := filepath.Join(dir, rel)
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		require.Contains(t, string(data), old)
		writeFile(t, path, strings.Replace(string(data), old, new, 1))
	}
	edit("contexts/ordering/objects/money.yaml", "name: Money\n", "# kept until fmt\nname: Money\n")
	edit("contexts/ordering/objects/order-placed.yaml", "fields:\n", "fields:\n  - {name: note, type: text}\n")
	// A hand rename that renamed the file too: only references are stale.
	edit("contexts/ordering/objects/customer.yaml", "name: Customer\n", "name: Client\n")
	require.NoError(t, os.Rename(filepath.Join(dir, "contexts/ordering/objects/customer.yaml"), filepath.Join(dir, "contexts/ordering/objects/client.yaml")))
	before := readDir(t, dir)
	p := newProject(t, dir)

	r := p.run("context", "add", "Ordering", "--if-not-exists", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	out := editOut(t, r)
	assert.Equal(t, core.ActionUnchanged, out.Action)
	assert.Empty(t, out.Files)
	assert.Equal(t, []string{"model.pending_fmt"}, contracttest.CodesOf(envelope(t, r).Problems))
	assert.Equal(t, before, readDir(t, dir), "nothing written")

	r = p.run("context", "add", "Shipping", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	assert.Equal(t, core.ActionCreated, editOut(t, r).Action)
	assert.Equal(t, []string{"create contexts/shipping/context.yaml"}, paths(editOut(t, r).Files))

	r = p.run("term", "add", "Zed", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	assert.Equal(t, []string{"update glossary.yaml"}, paths(editOut(t, r).Files))

	after := readDir(t, dir)
	for _, rel := range []string{"/contexts/ordering/objects/money.yaml", "/contexts/ordering/objects/order-placed.yaml",
		"/contexts/ordering/objects/client.yaml", "/contexts/ordering/objects/order.yaml"} {
		assert.Equal(t, before[rel], after[rel], rel)
	}

	r = p.run("fmt", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	data, err := os.ReadFile(filepath.Join(dir, "contexts", "ordering", "objects", "money.yaml"))
	require.NoError(t, err)
	assert.NotContains(t, string(data), "# kept until fmt")
}

// Problems an edit reports are keyed after identities are assigned, so a
// project written by hand (no meta: at all) does not report its old
// problems as new.
func TestEdit_ProblemsOnAProjectWithoutIdentities(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "domainforge.yaml"), "project: {name: Shop, namespace: com.example.shop}\n")
	writeFile(t, filepath.Join(dir, "contexts", "sales", "context.yaml"), "name: Sales\n")
	writeFile(t, filepath.Join(dir, "contexts", "sales", "objects", "order.yaml"),
		"name: Order\nkind: aggregate\nfields:\n  - {name: total, type: Monee}\n")
	p := newProject(t, dir)
	r := p.run("object", "add", "Sales.Refund", "--kind", "value_object", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	assert.NotContains(t, contracttest.CodesOf(envelope(t, r).Problems), "model.unknown_type", "it was there before")

	// A reference written now to an object whose identity was only minted
	// in memory must not leave a dangling meta.refs entry.
	r = p.run("object", "field", "add", "Sales.Refund", "order", "ref Order", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	r = p.run("validate", "--json")
	assert.NotContains(t, contracttest.CodesOf(envelope(t, r).Problems), "meta.dangling")
	assert.NotContains(t, contracttest.CodesOf(envelope(t, r).Problems), "meta.stale_name")
}

// A rename that lands on a forbidden word is reported even though the field
// had the same problem under its old name.
func TestRename_ReportsNameProblems(t *testing.T) {
	p := example(t)
	r := p.run("term", "edit", "Order", "--forbidden", "Basket", "--forbidden", "Cart", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	r = p.run("object", "field", "add", "Ordering.Order", "Basket", "string", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	assert.Contains(t, contracttest.CodesOf(envelope(t, r).Problems), "glossary.forbidden_synonym")
	r = p.run("object", "field", "rename", "Ordering.Order.Basket", "Cart", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	assert.Equal(t, []string{"glossary.forbidden_synonym"}, contracttest.CodesOf(envelope(t, r).Problems))
	r = p.run("object", "field", "rename", "Ordering.Order.Cart", "Trolley", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	assert.Empty(t, envelope(t, r).Problems)
}

// Object rm, rename and mv list the references they break or rewrite in
// also; every edit carries totals and structured refs.
func TestEdit_AlsoAndTotals(t *testing.T) {
	p := example(t)
	r := p.run("object", "rename", "Ordering.Money", "Amount", "--dry-run", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	out := editOut(t, r)
	assert.Equal(t, []string{"field Ordering.OrderLine.price", "field Ordering.OrderPlaced.total", "field Ordering.Order.total",
		"field Ordering.PaymentReceived.amount", "field Payments.Payment.amount"}, out.Also)
	assert.Equal(t, "field", out.AlsoRefs[0].Kind)
	assert.Equal(t, []string{"contexts/ordering/objects/order-line.yaml"}, out.AlsoRefs[0].Paths)
	assert.Equal(t, core.ElementRef{Kind: "object", Label: "object Ordering.Amount", URI: out.URI,
		Paths: []string{"contexts/ordering/objects/amount.yaml"}}, out.ElementRef)

	r = p.run("object", "rm", "Ordering.Customer", "--yes", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	out = editOut(t, r)
	assert.Equal(t, []string{"field Ordering.Order.customer"}, out.Also)
	assert.Equal(t, core.Totals{Errors: 1, Warnings: 1, Info: 0}, out.Totals, "unknown type and the unchecked mappings")

	// With nothing pending for fmt, totals are what validate reports.
	var got core.Totals
	for _, pr := range envelope(t, p.run("validate", "--json")).Problems {
		switch pr.Severity {
		case contract.SeverityError:
			got.Errors++
		case contract.SeverityWarning:
			got.Warnings++
		default:
			got.Info++
		}
	}
	assert.Equal(t, got, out.Totals)
}

func TestRm_Relation_NeedsNoYes(t *testing.T) {
	p := example(t)
	r := p.run("rm", "Payments -> Ordering", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	assert.Equal(t, core.ActionRemoved, editOut(t, r).Action)
}

// A term may hold "->": with --kind term it is not read as a relation.
func TestReferences_TermsWithArrows(t *testing.T) {
	p := example(t)
	require.Equal(t, contract.ExitOK, p.run("term", "add", "Order -> Payment", "--json").code)
	r := p.run("term", "show", "Order -> Payment", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	r = p.run("rm", "Order -> Payment", "--kind", "term", "--yes", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	assert.Equal(t, "term Order -> Payment", editOut(t, r).Element)
}

// Meta URI references must be of this project and have the shape of the
// element they name.
func TestReferences_URIs(t *testing.T) {
	p := example(t)
	const frag = "#01M7N59SS6PXABNAHN5PTK0NJ3" // Ordering.Order
	for uri, want := range map[string]int{
		"df://com.example.checkout/ordering/Order" + frag: contract.ExitOK,
		"df://com.example.other/ordering/Order" + frag:    contract.ExitNotFound,
		"df://com.example.checkout/ordering" + frag:       contract.ExitNotFound,
		"df://com.example.checkout/glossary/Order" + frag: contract.ExitNotFound,
	} {
		r := p.run("object", "show", uri, "--json")
		assert.Equal(t, want, r.code, "%s: %s", uri, r.stdout)
	}
}

// Adding an element whose name differs only in case or underscores is
// adding it again.
func TestAdd_CaseVariant(t *testing.T) {
	p := example(t)
	r := p.run("object", "add", "Ordering.Order_Line", "--kind", "entity", "--json")
	assert.Equal(t, contract.ExitConflict, r.code)
	assert.Equal(t, []string{"model.exists"}, contracttest.CodesOf(envelope(t, r).Problems))
	r = p.run("context", "add", "ordering", "--if-not-exists", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	assert.Equal(t, core.ActionUnchanged, editOut(t, r).Action)
}

// schema search --for resolves its target, and the map step picks a hit of
// the kind the target maps to.
func TestSchemaSearch_For(t *testing.T) {
	p := newProject(t, copyExample(t))
	p.schema = checkoutVocabDB(t, nil)
	r := p.run("schema", "search", "order date", "--for", "Ordering.Order.placedAt", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	env := envelope(t, r)
	assert.Contains(t, string(env.Data), `"for": "Ordering.Order.placedAt"`)
	assert.Contains(t, env.Next, "domainforge schema map Ordering.Order.placedAt schema:orderDate")
	r = p.run("schema", "search", "order", "--for", "Ordering.Order", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	assert.Contains(t, envelope(t, r).Next, "domainforge schema map Ordering.Order schema:Order")
	// A data type (schema:Date) is never proposed for an object.
	r = p.run("schema", "search", "date", "--for", "Ordering.Order", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	assert.Contains(t, string(envelope(t, r).Data), `"id": "schema:Date"`)
	for _, n := range envelope(t, r).Next {
		assert.NotContains(t, n, "schema map Ordering.Order schema:Date")
	}
	r = p.run("schema", "search", "order", "--for", "Ordering.Nope", "--json")
	assert.Equal(t, contract.ExitNotFound, r.code)
}

// field mv takes the other field qualified too, but only of the same object.
func TestFieldMv_QualifiedTarget(t *testing.T) {
	p := example(t)
	r := p.run("object", "field", "reorder", "Ordering.Order.placedAt", "--after", "Ordering.Order.id", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	r = p.run("object", "field", "reorder", "Ordering.Order.placedAt", "--after", "Ordering.Money.amount", "--json")
	assert.Equal(t, contract.ExitUsage, r.code)
}

// handEdited copies the example and applies hand edits: replacements in
// files, then file renames.
func handEdited(t *testing.T, edits [][3]string, renames ...[2]string) *project {
	t.Helper()
	dir := copyExample(t)
	for _, e := range edits {
		path := filepath.Join(dir, e[0])
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		require.Contains(t, string(data), e[1])
		writeFile(t, path, strings.Replace(string(data), e[1], e[2], 1))
	}
	for _, r := range renames {
		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(dir, r[1])), 0o755))
		require.NoError(t, os.Rename(filepath.Join(dir, r[0]), filepath.Join(dir, r[1])))
	}
	return newProject(t, dir)
}

// cleanAfter checks a project has no duplicate names or identities and
// no dangling references, and that fmt (which rewrites stale names, the one
// normalisation edits never do) leaves it fully clean.
func cleanAfter(t *testing.T, p *project) {
	t.Helper()
	bad := []string{"meta.duplicate_id", "meta.dangling", "model.duplicate_name"}
	for _, code := range contracttest.CodesOf(envelope(t, p.run("validate", "--json")).Problems) {
		assert.NotContains(t, bad, code)
	}
	r := p.run("fmt", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	for _, code := range contracttest.CodesOf(envelope(t, p.run("validate", "--json")).Problems) {
		assert.NotContains(t, append(bad, "meta.stale_name"), code)
	}
	r = p.run("fmt", "--json")
	assert.Empty(t, editFiles(t, r), "fmt is stable")
}

func editFiles(t *testing.T, r result) []any {
	var out struct{ Files []any }
	require.NoError(t, json.Unmarshal(envelope(t, r).Data, &out))
	return out.Files
}

// With a hand rename pending (a file to move), an edit writes the whole
// normalisation, as fmt would, and says so (model.normalised): nothing is
// lost, duplicated or left behind.
func TestEdit_PendingHandRenames(t *testing.T) {
	const money, customer = "contexts/ordering/objects/money.yaml", "contexts/ordering/objects/customer.yaml"
	t.Run("object reuses the old name", func(t *testing.T) {
		p := handEdited(t, [][3]string{{money, "name: Money\n", "name: Cash\n"}})
		r := p.run("object", "add", "Ordering.Money", "--kind", "value_object", "--json")
		require.Equal(t, contract.ExitOK, r.code, r.stdout)
		assert.Contains(t, contracttest.CodesOf(envelope(t, r).Problems), "model.normalised")
		show := p.run("object", "show", "Ordering.Cash", "--json")
		require.Equal(t, contract.ExitOK, show.code, show.stdout)
		var cash core.ObjectShowOut
		require.NoError(t, json.Unmarshal(envelope(t, show).Data, &cash))
		assert.Equal(t, "df://com.example.checkout/ordering/Cash#01M7N59SS620QHFB5GH7HC54W6", cash.URI, "same identity")
		assert.Len(t, cash.Fields, 2)
		assert.Len(t, cash.ReferencedBy, 5, "its referrers follow it")
		require.Equal(t, contract.ExitOK, p.run("object", "show", "Ordering.Money", "--json").code)
		cleanAfter(t, p)
	})
	t.Run("context reuses the old name", func(t *testing.T) {
		p := handEdited(t, [][3]string{{"contexts/payments/context.yaml", "name: Payments\n", "name: Billing\n"}})
		r := p.run("context", "add", "Payments", "--json")
		require.Equal(t, contract.ExitOK, r.code, r.stdout)
		show := p.run("context", "show", "Billing", "--json")
		require.Equal(t, contract.ExitOK, show.code, show.stdout)
		var billing core.ContextShowOut
		require.NoError(t, json.Unmarshal(envelope(t, show).Data, &billing))
		assert.Equal(t, "Charging customers and recording the result.", billing.Description)
		assert.Equal(t, "df://com.example.checkout/billing#01M7N59SS6FH7BVE5QFTJFVX4N", billing.URI)
		require.Len(t, billing.Relations, 1)
		require.Len(t, billing.Objects, 2)
		assert.Equal(t, []string{"PaymentDeclined", "Payment"}, []string{billing.Objects[0].Name, billing.Objects[1].Name})
		cleanAfter(t, p)
	})
	t.Run("chain", func(t *testing.T) {
		p := handEdited(t, [][3]string{{customer, "name: Customer\n", "name: Client\n"}, {money, "name: Money\n", "name: Customer\n"}})
		r := p.run("object", "field", "add", "Ordering.Client", "nick", "string", "--json")
		require.Equal(t, contract.ExitOK, r.code, r.stdout)
		assert.Contains(t, contracttest.CodesOf(envelope(t, r).Problems), "model.normalised")
		cleanAfter(t, p)
		var client core.ObjectShowOut
		require.NoError(t, json.Unmarshal(envelope(t, p.run("object", "show", "Ordering.Client", "--json")).Data, &client))
		assert.Len(t, client.Fields, 4)
	})
	t.Run("swap", func(t *testing.T) {
		p := handEdited(t, [][3]string{{customer, "name: Customer\n", "name: Money\n"}, {money, "name: Money\n", "name: Customer\n"}})
		r := p.run("term", "add", "Zed", "--json")
		require.Equal(t, contract.ExitOK, r.code, r.stdout)
		cleanAfter(t, p)
	})
	t.Run("rm the renamed element", func(t *testing.T) {
		p := handEdited(t, [][3]string{{"contexts/ordering/objects/order-placed.yaml", "name: OrderPlaced\n", "name: Placed\n"}})
		r := p.run("object", "rm", "Ordering.Placed", "--yes", "--json")
		require.Equal(t, contract.ExitOK, r.code, r.stdout)
		for _, f := range []string{"order-placed.yaml", "placed.yaml"} {
			_, err := os.Stat(filepath.Join(p.dir, "contexts", "ordering", "objects", f))
			assert.True(t, os.IsNotExist(err), f)
		}
		assert.Equal(t, contract.ExitNotFound, p.run("object", "show", "Ordering.Placed", "--json").code)
		cleanAfter(t, p)
	})
	t.Run("context and object renamed by hand", func(t *testing.T) {
		p := handEdited(t, [][3]string{
			{"contexts/payments/context.yaml", "name: Payments\n", "name: Billing\n"},
			{"contexts/payments/objects/payment.yaml", "name: Payment\n", "name: Charge\n"},
		})
		r := p.run("term", "add", "Zed", "--json")
		require.Equal(t, contract.ExitOK, r.code, r.stdout)
		require.Equal(t, contract.ExitOK, p.run("object", "show", "Billing.Charge", "--json").code)
		cleanAfter(t, p)
	})
}

// On the clean example nothing is pending: no edit reports normalisation
// or is refused by the safety net.
func TestEdit_NoFalsePositives(t *testing.T) {
	for _, args := range [][]string{
		{"object", "rm", "Ordering.Customer", "--yes"},
		{"object", "mv", "Ordering.Money", "Payments"},
		{"context", "rename", "Payments", "Billing"},
		{"context", "rm", "Payments", "--yes"},
		{"object", "field", "rm", "Ordering.Order.total", "--yes"},
		{"object", "field", "reorder", "Ordering.Order.placedAt", "--before", "id"},
		{"req", "rm", "REQ-002", "--yes"},
		{"term", "rm", "Payment", "--yes"},
		{"rename", "Ordering.Order", "Purchase", "--kind", "object"},
		{"rename", "Ordering.Money", "Payments.Amount"},
		{"object", "field", "rename", "Ordering.Order.placedAt", "orderedAt"},
	} {
		p := example(t)
		r := p.run(append(args, "--json")...)
		require.Equal(t, contract.ExitOK, r.code, "%v: %s", args, r.stdout)
		codes := contracttest.CodesOf(envelope(t, r).Problems)
		assert.NotContains(t, codes, "model.normalised", "%v", args)
		assert.NotContains(t, codes, "model.pending_fmt", "%v", args)
		cleanAfter(t, p)
	}
}

// A project with a structural problem written by hand can be repaired by
// the edit that fixes it; the full plan is written, gated on the result.
func TestEdit_RepairsStructuralProblems(t *testing.T) {
	const money = "contexts/ordering/objects/money.yaml"
	cases := []struct {
		name  string
		edits [][3]string
		files map[string]string
		args  []string
		gone  string
	}{
		{"reserved name, rename", [][3]string{{money, "name: Money\n", "name: string\n"}}, nil,
			[]string{"object", "rename", "Ordering.string", "Cash"}, ""},
		{"reserved name, rm", [][3]string{{money, "name: Money\n", "name: string\n"}}, nil,
			[]string{"object", "rm", "Ordering.string", "--yes"}, "string"},
		{"invalid name, rename by URI", [][3]string{{money, "name: Money\n", "name: \"bad name\"\n"}}, nil,
			[]string{"object", "rename", "df://com.example.checkout/ordering/Money#01M7N59SS620QHFB5GH7HC54W6", "Cash"}, ""},
		{"two files for one name", nil, map[string]string{"contexts/ordering/objects/order_line.yaml": "name: Order_Line\nkind: value_object\n"},
			[]string{"object", "rename", "Ordering.Order_Line", "Thing"}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := handEdited(t, tc.edits)
			for rel, content := range tc.files {
				writeFile(t, filepath.Join(p.dir, rel), content)
			}
			r := p.run("validate", "--json")
			require.Equal(t, contract.ExitInvalid, r.code, "broken first: %s", r.stdout)
			r = p.run(append(tc.args, "--json")...)
			require.Equal(t, contract.ExitOK, r.code, r.stdout)
			r = p.run("validate", "--json")
			for _, code := range contracttest.CodesOf(envelope(t, r).Problems) {
				assert.NotContains(t, []string{"model.reserved_name", "model.bad_name", "model.duplicate_name", "meta.duplicate_id"}, code)
			}
		})
	}
}

// Swapped names and a copied file move identities between files: an edit
// writes the full plan (model.normalised) instead of narrowing, and fmt
// and apply keep every element too.
func TestEdit_IdentityChangesAreNotNarrowed(t *testing.T) {
	const money, customer = "contexts/ordering/objects/money.yaml", "contexts/ordering/objects/customer.yaml"
	swap := func(t *testing.T) *project {
		return handEdited(t, [][3]string{{customer, "name: Customer\n", "name: Money\n"}, {money, "name: Money\n", "name: Customer\n"}})
	}
	copied := func(t *testing.T) *project {
		p := example(t)
		data, err := os.ReadFile(filepath.Join(p.dir, money))
		require.NoError(t, err)
		writeFile(t, filepath.Join(p.dir, "contexts/ordering/objects/cash.yaml"), strings.Replace(string(data), "name: Money\n", "name: Cash\n", 1))
		return p
	}
	chain := func(t *testing.T) *project {
		return handEdited(t, [][3]string{{customer, "name: Customer\n", "name: Client\n"}, {money, "name: Money\n", "name: Customer\n"}})
	}
	for name, setup := range map[string]func(*testing.T) *project{"swap": swap, "copy": copied, "chain": chain} {
		t.Run(name+" edit", func(t *testing.T) {
			p := setup(t)
			r := p.run("term", "add", "Zed", "--json")
			require.Equal(t, contract.ExitOK, r.code, r.stdout)
			assert.Contains(t, contracttest.CodesOf(envelope(t, r).Problems), "model.normalised")
			cleanAfter(t, p)
		})
		t.Run(name+" fmt", func(t *testing.T) {
			p := setup(t)
			r := p.run("fmt", "--json")
			require.Equal(t, contract.ExitOK, r.code, r.stdout)
			cleanAfter(t, p)
		})
		t.Run(name+" export then apply", func(t *testing.T) {
			p := setup(t)
			if name == "copy" {
				// An export of an unfixed copy carries one fragment twice,
				// which apply refuses (as since S2): fmt first, as validate's
				// meta.duplicate_id hint says.
				require.Equal(t, contract.ExitOK, p.run("fmt").code)
			}
			doc := p.run("export")
			require.Equal(t, contract.ExitOK, doc.code, doc.stderr)
			p.stdin = doc.stdout
			r := p.run("apply", "-f", "-", "--json")
			require.Equal(t, contract.ExitOK, r.code, r.stdout)
		})
	}
}

// A copy of order.yaml (Invoice) while the original is renamed by hand
// (PurchaseOrder): neither meta URI path names its element, so the file
// decides. order.yaml is the file …/Order names, so PurchaseOrder keeps
// Order's identities and references; validate and fmt agree that
// invoice.yaml is the copy.
func TestCopyAndHandRename_FileNameDecidesWhichIsTheCopy(t *testing.T) {
	const orderFile = "contexts/ordering/objects/order.yaml"
	const orderID = "01M7N59SS6PXABNAHN5PTK0NJ3"
	p := example(t)
	data, err := os.ReadFile(filepath.Join(p.dir, orderFile))
	require.NoError(t, err)
	writeFile(t, filepath.Join(p.dir, "contexts/ordering/objects/invoice.yaml"), strings.Replace(string(data), "name: Order\n", "name: Invoice\n", 1))
	writeFile(t, filepath.Join(p.dir, orderFile), strings.Replace(string(data), "name: Order\n", "name: PurchaseOrder\n", 1))

	r := p.run("validate", "--json")
	var dups int
	for _, pr := range envelope(t, r).Problems {
		if pr.Code == "meta.duplicate_id" {
			dups++
			assert.Contains(t, pr.Location, "invoice.yaml", pr.Message)
			assert.Contains(t, pr.Message, "("+orderFile+") keeps", pr.Message)
		}
	}
	assert.Positive(t, dups)

	r = p.run("fmt", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	cleanAfter(t, p)
	read := func(rel string) string {
		b, err := os.ReadFile(filepath.Join(p.dir, rel))
		require.NoError(t, err)
		return string(b)
	}
	po := read("contexts/ordering/objects/purchase-order.yaml")
	assert.Contains(t, po, "ordering/PurchaseOrder#"+orderID)
	assert.Contains(t, po, "rule:R-001#01M7NQ08S4RNXJPKS0VYP8EZSA")
	assert.NotContains(t, read("contexts/ordering/objects/invoice.yaml"), orderID)
	assert.Contains(t, read("contexts/ordering/objects/order-line.yaml"), "aggregate: PurchaseOrder\n")
	assert.Contains(t, read("contexts/payments/objects/payment.yaml"), "type: ref Ordering.PurchaseOrder\n")
}

// A flow file added by hand is pending normalisation, like an object file.
func TestEdit_HandAddedFlowIsPending(t *testing.T) {
	p := example(t)
	require.NoError(t, os.WriteFile(filepath.Join(p.dir, "contexts/ordering/flows/refund.yaml"), []byte("name: Refund\n"), 0o644))
	env := p.ok(t, "object", "edit", "Ordering.Money", "--description", "An amount in a currency.")
	assert.Equal(t, []string{"model.pending_fmt"}, contracttest.CodesOf(env.Problems))
}
