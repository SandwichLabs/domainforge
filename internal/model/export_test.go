package model

import (
	"slices"

	"github.com/SandwichLabs/domainforge/internal/contract"
)

// HasErrors reports whether any problem is an error.
func HasErrors(probs []contract.Problem) bool {
	return slices.ContainsFunc(probs, func(p contract.Problem) bool { return p.Severity == contract.SeverityError })
}

// Empty reports whether there is nothing to do.
func (c *Changes) Empty() bool { return len(c.Files) == 0 }
