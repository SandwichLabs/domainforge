package model

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/contract/contracttest"
	"github.com/SandwichLabs/domainforge/internal/model/modeltest"
)

func findObject(p *Project, ctx, name string) *Object {
	for _, c := range p.Contexts {
		if c.Name != ctx {
			continue
		}
		for _, o := range c.Objects {
			if o.Name == name {
				return o
			}
		}
	}
	return nil
}

// A person renames Customer to Client in customer.yaml by hand. Order still
// says ref Customer, but its meta.refs fragment is Client's ULID, so the
// reference resolves to Client, with a stale-name warning.
func TestResolve_HandRenameStillResolves(t *testing.T) {
	_, tree := loadExample(t)
	const path = "contexts/ordering/objects/customer.yaml"
	tree[path] = strings.Replace(tree[path], "name: Customer\n", "name: Client\n", 1)
	fsys := modeltest.NewMemFS(tree)
	p, err := Load(fsys)
	require.NoError(t, err)

	r := Resolve(p)
	order := findObject(p, "Ordering", "Order")
	assert.Same(t, findObject(p, "Ordering", "Client"), r.Object(order, "Customer"))

	probs := validateNoCEL(p)
	assert.False(t, HasErrors(probs), "%+v", probs)
	assert.Equal(t, []string{CodeMissingTerm, CodeSchemaUnchecked, CodeStaleName, CodeStaleName}, contracttest.CodesOf(probs))
	assert.Equal(t, "contexts/ordering/objects/customer.yaml:1 (Client)", probs[2].Location)
	assert.Contains(t, probs[3].Message, "now named Client")
	assert.Equal(t, "contexts/ordering/objects/order.yaml:10 (Order.customer)", probs[3].Location)
	assert.Equal(t, "domainforge fmt", probs[3].Hint)

	// fmt: rewrite the stale name, save; the file moves and the warnings go.
	assert.Equal(t, 1, RewriteStaleNames(p))
	ch, err := Save(p, fsys, testIDs())
	require.NoError(t, err)
	assert.Equal(t, []string{"move contexts/ordering/objects/client.yaml <- " + path, "update contexts/ordering/objects/order.yaml"}, ops(ch))
	assert.Contains(t, string(fsys.Files["contexts/ordering/objects/order.yaml"]), "type: ref Client\n")
	assert.Contains(t, string(fsys.Files["contexts/ordering/objects/client.yaml"]), "uri: df://com.example.checkout/ordering/Client#01M7N59SS61J86K35R45YFVYD2\n")

	p, err = Load(fsys)
	require.NoError(t, err)
	assert.Equal(t, []string{CodeMissingTerm, CodeSchemaUnchecked}, contracttest.CodesOf(validateNoCEL(p)))
}

// Renaming through the model (what object rename will do) is a name change
// plus RewriteStaleNames: references in other files follow, across contexts.
func TestRename_MovesTheFileAndRewritesReferences(t *testing.T) {
	p, tree := loadExample(t)
	fsys := modeltest.NewMemFS(tree)
	order := findObject(p, "Ordering", "Order")
	id := order.ID
	order.Name = "Purchase"
	// OrderLine.aggregate, OrderPlaced.orderId, PaymentReceived.orderId,
	// the PlaceOrder flow's order instance, Payment.orderId
	assert.Equal(t, 5, RewriteStaleNames(p))

	ch, err := Save(p, fsys, testIDs())
	require.NoError(t, err)
	assert.Contains(t, ops(ch), "move contexts/ordering/objects/purchase.yaml <- contexts/ordering/objects/order.yaml")
	assert.Contains(t, string(fsys.Files["contexts/ordering/objects/purchase.yaml"]), "uri: df://com.example.checkout/ordering/Purchase#"+id)
	assert.Contains(t, string(fsys.Files["contexts/payments/objects/payment.yaml"]), "type: ref Ordering.Purchase\n")
	assert.Contains(t, string(fsys.Files["contexts/ordering/objects/order-line.yaml"]), "aggregate: Purchase\n")
}

func TestRename_ContextMovesItsDirectory(t *testing.T) {
	p, tree := loadExample(t)
	fsys := modeltest.NewMemFS(tree)
	p.Contexts[1].Name = "Billing"           // Payments
	assert.Equal(t, 4, RewriteStaleNames(p)) // the relation, the payment instance's Payments.Payment, CapturePayment's failure event and Order's transition on Payments.PaymentDeclined
	ch, err := Save(p, fsys, testIDs())
	require.NoError(t, err)
	assert.Equal(t, []string{
		"move contexts/billing/context.yaml <- contexts/payments/context.yaml",
		"move contexts/billing/objects/payment-declined.yaml <- contexts/payments/objects/payment-declined.yaml",
		"move contexts/billing/objects/payment.yaml <- contexts/payments/objects/payment.yaml",
		"update contexts/ordering/context.yaml",
		"update contexts/ordering/flows/place-order.yaml",
		"update contexts/ordering/objects/order.yaml",
	}, ops(ch))
	assert.False(t, fsys.Dirs["contexts/payments"], "the emptied directory is removed")
	assert.Contains(t, string(fsys.Files["contexts/ordering/context.yaml"]), "  - to: Billing\n")
	assert.Contains(t, string(fsys.Files["contexts/billing/objects/payment.yaml"]), "uri: df://com.example.checkout/billing/Payment#")

	p, err = Load(fsys)
	require.NoError(t, err)
	assert.Equal(t, []string{CodeSchemaUnchecked}, contracttest.CodesOf(validateNoCEL(p)))
}

// A fragment that no longer exists is a warning; the name resolves instead.
func TestResolve_DanglingFragmentFallsBackToTheName(t *testing.T) {
	p, _ := loadExample(t)
	order := findObject(p, "Ordering", "Order")
	order.Refs["Money"] = "df://com.example.checkout/ordering/Money#01M7N59SS6000000000000GONE"
	r := Resolve(p)
	assert.Same(t, findObject(p, "Ordering", "Money"), r.Object(order, "Money"))
	require.Len(t, r.Problems(), 1)
	assert.Equal(t, CodeDangling, r.Problems()[0].Code)
	assert.Equal(t, contract.SeverityWarning, r.Problems()[0].Severity)

	p.Contexts[0].Refs["Payments"] = "df://com.example.checkout/payments#01M7N59SS6000000000000GONE"
	assert.Equal(t, []string{CodeDangling, CodeDangling}, contracttest.CodesOf(Resolve(p).Problems()))
}

// A copied object file keeps its source's identity until the next write,
// which gives the copy a new one.
func TestResolve_CopiedFileGetsANewIdentity(t *testing.T) {
	_, tree := loadExample(t)
	tree["contexts/ordering/objects/refund.yaml"] = strings.Replace(
		tree["contexts/ordering/objects/order-placed.yaml"], "name: OrderPlaced\n", "name: Refund\n", 1)
	fsys := modeltest.NewMemFS(tree)
	p, err := Load(fsys)
	require.NoError(t, err)
	probs := Resolve(p).Problems()
	// The object and its two fields; refund.yaml sorts after order-placed.yaml.
	assert.Equal(t, []string{CodeDuplicateID, CodeDuplicateID, CodeDuplicateID, CodeStaleName}, contracttest.CodesOf(probs))
	assert.Equal(t, "contexts/ordering/objects/refund.yaml:1 (Refund)", probs[0].Location)
	assert.Equal(t, "contexts/ordering/objects/refund.yaml:5 (Refund.orderId)", probs[1].Location)

	refund := findObject(p, "Ordering", "Refund")
	placedID := findObject(p, "Ordering", "OrderPlaced").ID
	_, err = Save(p, fsys, testIDs())
	require.NoError(t, err)
	assert.NotEqual(t, placedID, refund.ID)
	assert.Equal(t, placedID, findObject(p, "Ordering", "OrderPlaced").ID)
	assert.Empty(t, Resolve(p).Problems())
}

func TestPlan_RefusesFilesThatWouldCollide(t *testing.T) {
	cases := []struct {
		name string
		mut  func(p *Project)
		code string
	}{
		{"objects sharing a file", func(p *Project) { findObject(p, "Ordering", "Money").Name = "Order_Line" }, CodeDuplicateName},
		{"duplicate context", func(p *Project) { p.Contexts[1].Name = "Ordering" }, CodeDuplicateName},
		{"duplicate field", func(p *Project) {
			o := findObject(p, "Ordering", "Money")
			o.Fields[1].Name = o.Fields[0].Name
		}, CodeDuplicateName},
		{"duplicate term", func(p *Project) { p.Glossary[1].Name = "Order" }, CodeDuplicateName},
		{"empty object name", func(p *Project) { findObject(p, "Ordering", "Money").Name = "" }, CodeInvalidName},
		{"reserved context", func(p *Project) { p.Contexts[1].Name = "Requirements" }, CodeReservedName},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p, tree := loadExample(t)
			c.mut(p)
			_, err := Plan(p, modeltest.NewMemFS(tree))
			require.Error(t, err)
			assert.Equal(t, contract.ExitInvalid, contract.ExitCode(err))
			assert.Equal(t, c.code, contract.ProblemsOf(err)[0].Code)
		})
	}
}

// A copy that sorts before its source (invoice.yaml before order.yaml) still
// does not take the source's identity: the element whose URI still names it
// keeps the fragment.
func TestResolve_CopyNeverTakesTheOriginalsIdentity(t *testing.T) {
	_, tree := loadExample(t)
	tree["contexts/ordering/objects/invoice.yaml"] = strings.Replace(
		tree["contexts/ordering/objects/order.yaml"], "name: Order\n", "name: Invoice\n", 1)
	fsys := modeltest.NewMemFS(tree)
	p, err := Load(fsys)
	require.NoError(t, err)
	order, invoice := findObject(p, "Ordering", "Order"), findObject(p, "Ordering", "Invoice")
	orderID := order.ID

	r := Resolve(p)
	assert.Same(t, order, r.Object(findObject(p, "Payments", "Payment"), "Ordering.Order"))
	for _, pr := range r.Problems() {
		if pr.Code == CodeDuplicateID {
			assert.Contains(t, pr.Location, "invoice.yaml")
		}
	}
	assert.Zero(t, RewriteStaleNames(p))

	_, err = Save(p, fsys, testIDs())
	require.NoError(t, err)
	assert.Equal(t, orderID, order.ID)
	assert.NotEqual(t, orderID, invoice.ID)
	assert.Empty(t, Resolve(p).Problems())
}

// Two objects renamed to each other's names by hand: every reference
// follows its own object.
func TestRewriteStaleNames_HandlesSwappedNames(t *testing.T) {
	p, _ := loadExample(t)
	customer, money := findObject(p, "Ordering", "Customer"), findObject(p, "Ordering", "Money")
	customer.Name, money.Name = "Money", "Customer"
	require.Same(t, money, findObject(p, "Ordering", "Customer"))

	// Order.customer, Order.total, OrderLine.price, OrderPlaced.total,
	// PaymentReceived.amount, Payment.amount
	assert.Equal(t, 6, RewriteStaleNames(p))
	o := findObject(p, "Ordering", "Order")
	assert.Equal(t, "ref Money", o.Fields[1].Type)
	assert.Equal(t, "Customer", o.Fields[3].Type)
	assert.Equal(t, "Ordering.Customer", findObject(p, "Payments", "Payment").Fields[2].Type)
	assert.Equal(t, 0, RewriteStaleNames(p))
}

// On a case-insensitive disk, contexts/Ordering/context.yaml is the file
// contexts/ordering/context.yaml names. Save must not delete it after
// writing it.
func TestSave_CaseInsensitiveDiskKeepsFilesWhoseNameOnlyChangesCase(t *testing.T) {
	_, tree := loadExample(t)
	moved := map[string]string{}
	for k, v := range tree {
		moved[strings.Replace(k, "contexts/ordering/", "contexts/Ordering/", 1)] = v
	}
	for _, caseless := range []bool{false, true} {
		fsys := modeltest.NewMemFS(moved)
		fsys.Caseless = caseless
		p, err := Load(fsys)
		require.NoError(t, err)
		ch, err := Save(p, fsys, testIDs())
		require.NoError(t, err)
		if caseless {
			// contexts/ordering/… is contexts/Ordering/…: written in place
			// (here, not at all: the bytes are equal), never removed.
			assert.True(t, ch.Empty(), "%v", ops(ch))
			assert.Contains(t, fsys.Paths(), "contexts/Ordering/objects/order.yaml")
		} else {
			assert.Contains(t, ops(ch), "move contexts/ordering/objects/order.yaml <- contexts/Ordering/objects/order.yaml")
			assert.Contains(t, fsys.Paths(), "contexts/ordering/objects/order.yaml")
			assert.False(t, fsys.Dirs["contexts/Ordering"])
		}
		again, err := Load(fsys)
		require.NoError(t, err, "caseless=%v", caseless)
		require.Len(t, again.Contexts, 2)
		assert.Len(t, again.Contexts[0].Objects, 10, "caseless=%v", caseless)
		assert.Len(t, fsys.Files, len(tree), "caseless=%v: %v", caseless, fsys.Paths())

		// A change inside the capitalised directory updates it in place.
		again.Contexts[0].Description = "Orders."
		ch, err = Save(again, fsys, testIDs())
		require.NoError(t, err)
		want := "update contexts/ordering/context.yaml"
		if caseless {
			want = "update contexts/Ordering/context.yaml"
		}
		assert.Equal(t, []string{want}, ops(ch))
	}
}

// A copy and its original both renamed and moved by hand: nothing says
// which is the copy, so the first in directory order keeps the identity,
// and the warning names both files and how to choose the other.
func TestResolve_UndecidedCopyNamesBothFiles(t *testing.T) {
	_, tree := loadExample(t)
	const orderFile = "contexts/ordering/objects/order.yaml"
	src := tree[orderFile]
	delete(tree, orderFile)
	tree["contexts/ordering/objects/invoice.yaml"] = strings.Replace(src, "name: Order\n", "name: Invoice\n", 1)
	tree["contexts/ordering/objects/purchase-order.yaml"] = strings.Replace(src, "name: Order\n", "name: PurchaseOrder\n", 1)
	p, err := Load(modeltest.NewMemFS(tree))
	require.NoError(t, err)
	var found bool
	for _, pr := range Resolve(p).Problems() {
		if pr.Code == CodeDuplicateID && strings.HasPrefix(pr.Message, "object PurchaseOrder ") {
			found = true
			assert.Contains(t, pr.Message, "which object Invoice (contexts/ordering/objects/invoice.yaml) keeps")
			assert.Equal(t, "domainforge fmt; if object PurchaseOrder is the original, first remove the meta: block from contexts/ordering/objects/invoice.yaml, the copy", pr.Hint)
		}
	}
	assert.True(t, found)
}

// When the files guess wrong which is the copy, the warning on the loser
// still says how to choose it: the escape is offered whenever the two are
// in different files, and order.yaml matches …/Order whatever its case.
func TestResolve_DuplicateIDHintOffersTheOtherChoice(t *testing.T) {
	const dir = "contexts/ordering/objects/"
	cases := []struct {
		name          string
		files         map[string]string // file -> name: Order becomes
		loser, keeper string            // the loser's object name, the keeper's file
	}{
		// The original moved and renamed by hand; the copy stayed in order.yaml.
		{"original moved", map[string]string{"order.yaml": "Invoice", "purchase-order.yaml": "PurchaseOrder"}, "PurchaseOrder", "order.yaml"},
		// The original renamed in place; a backup still named Order.
		{"backup named Order", map[string]string{"order.yaml": "PurchaseOrder", "order-backup.yaml": "Order"}, "PurchaseOrder", "order-backup.yaml"},
		// Order.yaml is the file …/Order names on a caseless disk (Invoice.yaml
		// sorts first, so directory order alone would keep the copy).
		{"file name case", map[string]string{"Order.yaml": "PurchaseOrder", "Invoice.yaml": "Invoice"}, "Invoice", "Order.yaml"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, tree := loadExample(t)
			src := tree[dir+"order.yaml"]
			delete(tree, dir+"order.yaml")
			for f, name := range tc.files {
				tree[dir+f] = strings.Replace(src, "name: Order\n", "name: "+name+"\n", 1)
			}
			p, err := Load(modeltest.NewMemFS(tree))
			require.NoError(t, err)
			var found bool
			for _, pr := range Resolve(p).Problems() {
				if pr.Code != CodeDuplicateID {
					continue
				}
				assert.True(t, strings.HasPrefix(pr.Message, "object "+tc.loser+" ") || !strings.HasPrefix(pr.Message, "object "), pr.Message)
				if strings.HasPrefix(pr.Message, "object "+tc.loser+" ") {
					found = true
					assert.Contains(t, pr.Message, "("+dir+tc.keeper+") keeps")
					assert.Equal(t, "domainforge fmt; if object "+tc.loser+" is the original, first remove the meta: block from "+dir+tc.keeper+", the copy", pr.Hint)
				}
			}
			assert.True(t, found)
		})
	}
}
