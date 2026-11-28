// Package contracttest holds the tests' contract helpers: test-only, so they
// stay out of contract's API.
package contracttest

import "github.com/SandwichLabs/domainforge/internal/contract"

// CodesOf is the codes of ps, in order: never nil.
func CodesOf(ps []contract.Problem) []string {
	out := make([]string, 0, len(ps))
	for _, p := range ps {
		out = append(out, p.Code)
	}
	return out
}
