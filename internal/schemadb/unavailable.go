// Package schemadb downloads, verifies, caches and opens the schema.org
// database (phase 1). Until then it provides only Unavailable, the
// SchemaSearcher used when no database is installed.
package schemadb

import (
	"context"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
)

// Unavailable is a core.SchemaSearcher that always reports the database as
// missing (exit 4) with a hint for how to fix it.
type Unavailable struct {
	Message string
	Hint    string
}

var _ core.SchemaSearcher = Unavailable{}

// NotInstalled is the native default until the database loader lands.
func NotInstalled() Unavailable {
	return Unavailable{
		Message: "the schema.org database is not installed",
		Hint:    "domainforge db pull",
	}
}

// Search implements core.SchemaSearcher.
func (u Unavailable) Search(context.Context, core.SearchQuery) (core.SearchResult, error) {
	return core.SearchResult{}, contract.Fail(contract.ExitUnavailable, "db.unavailable", u.Message, u.Hint)
}
