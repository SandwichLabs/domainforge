#!/bin/sh
# Phase 2 exit check: build examples/checkout from an empty directory with
# the CRUD commands only (no apply), then check that
#   - validate reports no errors (no database needed: mappings are then
#     unchecked, a warning);
#   - applying examples/checkout/model.yaml would change nothing: the
#     project is the example, identities aside;
#   - export | apply is a no-op.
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
df object field add Ordering.Order total Money --custom
df object field add Ordering.Order placedAt datetime --schema schema:orderDate
df object field add Ordering.Order status string --enum draft,placed,paid,shipped,cancelled --schema schema:orderStatus
df object field mv Ordering.Order.status --before placedAt
df object add Ordering.OrderLine --kind entity --aggregate Order --schema schema:OrderItem
df object field add Ordering.OrderLine id uuid --identity
df object field add Ordering.OrderLine sku string --required --custom
df object field add Ordering.OrderLine quantity integer --required --schema schema:orderQuantity
df object field add Ordering.OrderLine price Money --required
df object add Ordering.Money --kind value_object --schema schema:MonetaryAmount
df object field add Ordering.Money amount decimal --required --schema schema:value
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

echo "checkout: built examples/checkout with CRUD commands; validate, apply and export agree"
