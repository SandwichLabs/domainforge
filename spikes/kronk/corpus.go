package main

// A tiny stand-in corpus: a few schema.org types with short paraphrased
// descriptions. It exists only so the spike can show rankings are sensible,
// not to measure quality; phase 1's shared test queries replace it.
var docs = []struct{ id, text string }{
	{"schema:Order", "Order: a confirmation of a transaction, a receipt, which can contain multiple line items"},
	{"schema:OrderItem", "OrderItem: a single line item in an order, with the product and quantity ordered"},
	{"schema:Invoice", "Invoice: a statement of the money due for goods or services; a bill"},
	{"schema:Person", "Person: a person, alive, dead, undead or fictional"},
	{"schema:Organization", "Organization: an organization such as a school, NGO or corporation"},
	{"schema:Offer", "Offer: an offer to transfer some rights to an item or to provide a service, with a price"},
	{"schema:Product", "Product: any offered product or service, such as a pair of shoes or a haircut"},
	{"schema:Reservation", "Reservation: a booking for an event, travel, restaurant table or lodging"},
	{"schema:PostalAddress", "PostalAddress: a mailing address with street, locality, region and postal code"},
	{"schema:PaymentMethod", "PaymentMethod: a way to pay, such as a credit card, bank transfer or cash"},
}

// queries are phrased the way a user describes their own domain objects.
var queries = []string{
	"customer purchase with line items",
	"book a table for dinner",
	"shipping destination for a parcel",
	"how the customer pays",
	"a bill sent to the customer",
	"the company that sells the goods",
}
