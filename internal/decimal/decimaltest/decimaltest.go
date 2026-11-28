// Package decimaltest holds the tests' decimal helpers: test-only, so they
// stay out of decimal's API.
package decimaltest

import "github.com/SandwichLabs/domainforge/internal/decimal"

// MustParse is decimal.Parse for a test's constants; it panics on bad text.
func MustParse(text string) decimal.Decimal {
	d, err := decimal.Parse(text)
	if err != nil {
		panic(err)
	}
	return d
}
