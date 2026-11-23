package modeltest

import _ "embed"

// PlaceOrderG2 is the checkout example's PlaceOrder flow as it was before
// REQ-039 G3 (one instance per step: CapturePayment on Payments.Payment,
// MarkPaid on Order), for the tests of flow semantics written against
// it: copy it over contexts/ordering/flows/place-order.yaml.
//
//go:embed place-order-g2.yaml
var PlaceOrderG2 string

// PlaceOrderFile is the PlaceOrder flow's file in the checkout example.
const PlaceOrderFile = "contexts/ordering/flows/place-order.yaml"
