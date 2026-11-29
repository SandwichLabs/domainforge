#!/bin/sh
# Phase 2, 4 and 5 exit check: build examples/checkout (its model, then its
# lifecycle, rules and flow) from an empty directory with the CRUD commands
# only (no apply), generate its OpenAPI and JSON Schemas, then check that
#   - validate reports no errors (no database needed: mappings are then
#     unchecked, a warning), so the machine has no unreachable states or
#     dead ends and every rule's cases pass;
#   - applying examples/checkout/model.yaml would change nothing: the
#     project is the example, identities aside;
#   - export | apply is a no-op;
#   - gen all wrote examples/checkout/gen byte for byte (generated output
#     carries no identities or timestamps), and running it again changes
#     nothing.
#
# Usage: scripts/checkout.sh [path/to/domainforge]   (default dist/domainforge)
# Needs jq. `task example` builds the binary and runs this.
#
# internal/cli/crud_test.go (TestCheckoutScript_BuildsTheExample) runs the
# `df` lines between the markers
# in-process and compares the result with the example file by file, so keep
# each command on one line, with plain '…' or "…" quoting.
set -eu

BIN=${1:-dist/domainforge}
ROOT=$(cd "$(dirname "$0")/.." && pwd)
WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT
DIR=$WORK/checkout
mkdir "$DIR"
# Keep the user's config and installed database out of it: mappings are then
# unchecked (a warning), the same everywhere.
export XDG_CONFIG_HOME="$WORK/config" XDG_DATA_HOME="$WORK/data"
for v in $(env | sed -n 's/^\(DOMAINFORGE_[A-Z_]*\)=.*/\1/p'); do unset "$v"; done

# Each step must succeed; its warnings (and the semantic errors of a model
# built up one step at a time, like a ref to an object not added yet) are
# shown only when it fails.
df() {
	"$BIN" --project "$DIR" "$@" >"$WORK/step.out" 2>&1 || {
		echo "checkout: failed: domainforge $*" >&2
		cat "$WORK/step.out" >&2
		exit 1
	}
}

# --- commands ---
df init Checkout --namespace com.example.checkout --schemaorg-version 30.1
df term add Order --definition "A customer's request to buy one or more products." --synonym Purchase --forbidden Basket
df term add Customer --definition "A person or organization that places orders."
df term add Payment --definition "Money moved from a customer to settle an order."
df req add --title "Place an order" --status accepted --body "When a customer checks out, the system shall create an order with one line per product." --acceptance "The order total equals the sum of its lines."
df req add --title "Pay for an order" --body "When an order is placed, the system shall request payment for its total."
df context add Ordering --description "Taking and tracking customer orders."
df context add Payments --description "Charging customers and recording the result."
df context relate Ordering Payments --kind customer_supplier --role downstream --note "Ordering asks Payments to charge an order."
df context relate Payments Ordering --kind customer_supplier --role upstream --note "Payments charges the orders Ordering places."
df object add Ordering.Order --kind aggregate --description "A customer's purchase of one or more products."
df schema map Ordering.Order schema:Order
df req link REQ-001 Ordering.Order
df object field add Ordering.Order id uuid --identity
df object field add Ordering.Order customer "ref Customer" --required --schema schema:customer
df object field add Ordering.Order lines "list OrderLine" --required
df schema map Ordering.Order.lines schema:orderedItem
df object field add Ordering.Order total Money --required --custom
df object field add Ordering.Order placedAt datetime --schema schema:orderDate
df object field add Ordering.Order status string --enum draft,placed,paid,shipped,cancelled --schema schema:orderStatus
df object field reorder Ordering.Order.status --before placedAt
df object add Ordering.OrderLine --kind entity --aggregate Order --schema schema:OrderItem
df object field add Ordering.OrderLine id uuid --identity
df object field add Ordering.OrderLine sku string --required --custom
df object field add Ordering.OrderLine quantity integer --required --schema schema:orderQuantity
df object field add Ordering.OrderLine price Money --required
df object add Ordering.Money --kind value_object --schema schema:MonetaryAmount
df object field add Ordering.Money amount decimal --required --schema schema:value --scale 2
df object field add Ordering.Money currency string --required --schema schema:currency
df object add Ordering.Customer --kind aggregate --schema schema:Person
df object field add Ordering.Customer id uuid --identity
df object field add Ordering.Customer name string --required --schema schema:name
df object field add Ordering.Customer email email --required --schema schema:email
df object add Ordering.OrderPlaced --kind event
df req link REQ-002 Ordering.OrderPlaced
df object field add Ordering.OrderPlaced orderId "ref Order" --required
df object field add Ordering.OrderPlaced total Money --required
df object add Payments.Payment --kind aggregate --schema schema:PayAction
df req link REQ-002 Payments.Payment
df object field add Payments.Payment id uuid --identity
df object field add Payments.Payment orderId "ref Ordering.Order" --required
df object field add Payments.Payment amount Ordering.Money --required
df object field add Payments.Payment method string --enum card,bank_transfer
df schema unmap Payments.Payment.method --custom
df object field add Payments.Payment status string --enum pending,captured,declined --required
df schema unmap Payments.Payment.status --custom
# Phase 4: the order's lifecycle, its rules and the place-an-order flow.
df object field edit Ordering.Order.status --enum draft,placed,paid,shipped,delivered,cancelled,refunded
df object field edit Ordering.OrderLine.quantity --min 1 --max 99
df machine add Ordering.Order#lifecycle --field status --description "An order from checkout to delivery."
df machine state add Ordering.Order#lifecycle Draft --initial --description "Being filled in; not yet placed."
df machine state add Ordering.Order#lifecycle Placed
df machine state add Ordering.Order#lifecycle Paid
df machine state add Ordering.Order#lifecycle Shipped
df machine state add Ordering.Order#lifecycle Delivered --terminal
df machine state add Ordering.Order#lifecycle Cancelled --terminal
df machine state add Ordering.Order#lifecycle Refunded --terminal
df machine transition add Ordering.Order#lifecycle Draft Placed --event OrderPlaced --command place --action "Request payment" --guard "size(lines) > 0"
df machine transition add Ordering.Order#lifecycle Placed Paid --event PaymentReceived --command pay --guard "event.amount == total"
df object field add Ordering.PaymentReceived orderId "ref Order" --required
df object field add Ordering.PaymentReceived amount Money --required
df machine transition add Ordering.Order#lifecycle Paid Shipped --event OrderShipped --command ship
df machine transition add Ordering.Order#lifecycle Shipped Delivered --event OrderDelivered --command deliver
df machine transition add Ordering.Order#lifecycle Draft Cancelled --event OrderCancelled --command cancel
df machine transition add Ordering.Order#lifecycle Placed Cancelled --event OrderCancelled --command cancel
df machine transition add Ordering.Order#lifecycle Paid Refunded --event OrderRefunded --command refund --action "Refund the payment"
df machine add Payments.Payment#lifecycle --field status --description "A payment from request to capture."
df machine state add Payments.Payment#lifecycle Pending --initial --description "Requested; not yet captured."
df machine state add Payments.Payment#lifecycle Captured --terminal
df machine state add Payments.Payment#lifecycle Declined --terminal
df machine transition add Payments.Payment#lifecycle Pending Captured --event Ordering.PaymentReceived --command capture --guard "event.amount == amount"
df machine transition add Payments.Payment#lifecycle Pending Declined --event PaymentDeclined --command decline
df machine transition add Ordering.Order#lifecycle Placed Cancelled --event Payments.PaymentDeclined --description "A payment declined for it cancels the order."
df rule add Ordering.Order --expression "total.amount == lines.map(l, l.price.amount * double(l.quantity)).sum()" --message "The order total equals the sum of its lines." --requirement REQ-001
df rule case add R-001 --name "lines add up" --expect pass --payload '{"total": {"amount": 25.0, "currency": "EUR"}, "lines": [{"quantity": 2, "price": {"amount": 10.0, "currency": "EUR"}}, {"quantity": 1, "price": {"amount": 5.0, "currency": "EUR"}}]}'
df rule case add R-001 --name "total too low" --expect fail --payload '{"total": {"amount": 20.0, "currency": "EUR"}, "lines": [{"quantity": 2, "price": {"amount": 10.5, "currency": "EUR"}}]}'
df rule add Ordering.Order --expression "lines.all(l, l.price.currency == total.currency)" --message "Every line is priced in the order's currency." --severity warning
df rule case add R-002 --name "one currency" --expect pass --payload '{"total": {"amount": 10.0, "currency": "EUR"}, "lines": [{"quantity": 1, "price": {"amount": 10.0, "currency": "EUR"}}]}'
df rule case add R-002 --name "mixed currencies" --expect fail --payload '{"total": {"amount": 10.0, "currency": "EUR"}, "lines": [{"quantity": 1, "price": {"amount": 10.0, "currency": "USD"}}]}'
df flow add Ordering.PlaceOrder --description "A customer checks out and pays for the order." --requirement REQ-001 --requirement REQ-002
df flow instance add Ordering.PlaceOrder order --aggregate Order
df flow instance add Ordering.PlaceOrder payment --aggregate Payments.Payment
df flow step add Ordering.PlaceOrder PlaceOrder --actor Customer --instance order --event OrderPlaced --policy "When an order is placed, request payment for its total."
df flow failure add Ordering.PlaceOrder/PlaceOrder --when "The order has no lines" --compensation "Keep the order in Draft"
df flow step add Ordering.PlaceOrder CapturePayment --actor Payments --instances payment,order --event PaymentReceived --policy "One payment, seen by both: the payment is captured and the order paid together, when the amount received is the payment's amount and the order's total."
df flow failure add Ordering.PlaceOrder/CapturePayment --when "The amount received is not the payment's amount or the order's total" --event Payments.PaymentDeclined --instances order,payment --compensation "Decline the payment and cancel the order"
# Phase 5: generate OpenAPI and JSON Schema into gen/.
df gen all
# --- end ---

fail() { echo "checkout: $*" >&2; exit 1; }

"$BIN" --project "$DIR" validate --json >"$WORK/validate.json" || fail "validate failed: $(cat "$WORK/validate.json")"
jq -e '.ok and .data.errors == 0' "$WORK/validate.json" >/dev/null || fail "validate: $(cat "$WORK/validate.json")"

"$BIN" --project "$DIR" apply -f "$ROOT/examples/checkout/model.yaml" --dry-run --json >"$WORK/apply.json" || fail "apply of model.yaml failed: $(cat "$WORK/apply.json")"
jq -e '.ok and (.data.created | length) == 0 and (.data.updated | length) == 0 and (.data.files | length) == 0
	and ([.problems[] | select(.code == "apply.not_in_document")] | length) == 0' "$WORK/apply.json" >/dev/null ||
	fail "the project differs from examples/checkout/model.yaml: $(cat "$WORK/apply.json")"

"$BIN" --project "$DIR" export >"$WORK/export.yaml"
"$BIN" --project "$DIR" apply -f "$WORK/export.yaml" --json >"$WORK/roundtrip.json" || fail "export | apply failed: $(cat "$WORK/roundtrip.json")"
jq -e '.ok and (.data.files | length) == 0 and (.data.created | length) == 0 and (.data.updated | length) == 0' "$WORK/roundtrip.json" >/dev/null ||
	fail "export | apply changed something: $(cat "$WORK/roundtrip.json")"

diff -r "$ROOT/examples/checkout/gen" "$DIR/gen" >"$WORK/gen.diff" || fail "gen all differs from examples/checkout/gen: $(cat "$WORK/gen.diff")"
"$BIN" --project "$DIR" gen all --json >"$WORK/gen.json" || fail "gen all failed: $(cat "$WORK/gen.json")"
jq -e '.ok and .data.totals.new == 0 and .data.totals.changed == 0 and .data.totals.removed == 0' "$WORK/gen.json" >/dev/null ||
	fail "a second gen all changed something: $(cat "$WORK/gen.json")"

# flow simulate: PlaceOrder's happy path and each failure path, as checks
# (--expect: exit 1 when the run ends otherwise). CapturePayment delivers
# one payment to the payment and the order: a payment of the wrong amount,
# or an order of another total, fails it, and its compensation declines
# the payment and cancels the order.
O='order={"lines": [{"quantity": 1, "price": {"amount": 10, "currency": "EUR"}}], "total": {"amount": 10, "currency": "EUR"}}'
P='payment={"amount": {"amount": 10, "currency": "EUR"}}'
P9='payment={"amount": {"amount": 9, "currency": "EUR"}}'
TEN='{"amount": {"amount": 10, "currency": "EUR"}}'
NINE='{"amount": {"amount": 9, "currency": "EUR"}}'
run() {
	"$BIN" --project "$DIR" flow simulate PlaceOrder "$@" >"$WORK/run.out" 2>&1 || fail "flow simulate $*: $(cat "$WORK/run.out")"
}
run --instance-payload "$O" --instance-payload "$P" --payload "CapturePayment=$TEN" --expect done
run --instance-payload 'order={"lines": []}' --expect failed@PlaceOrder
run --instance-payload "$O" --instance-payload "$P" --payload "CapturePayment=$NINE" --expect failed@CapturePayment
run --instance-payload "$O" --instance-payload "$P9" --payload "CapturePayment=$TEN" --expect failed@CapturePayment
if "$BIN" --project "$DIR" flow simulate PlaceOrder --expect done >"$WORK/run.out" 2>&1; then
	fail "flow simulate --expect done passed a run that fails at its first step"
fi

echo "checkout: built examples/checkout with CRUD commands; validate, apply, export, gen and flow simulate agree"
