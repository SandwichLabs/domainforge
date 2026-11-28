// Package schemadb builds, installs and opens the schema.org database: a
// read-only SQLite file with an FTS5 keyword index and one embedding vector
// per term. The SQLite parts are native only (!js); the browser uses the
// hosted search API instead.
package schemadb

import (
	"context"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
)

// Unavailable is a core.SchemaDB that always reports the database as
// missing (exit 4) with a hint for how to fix it.
type Unavailable struct {
	Message string
	Hint    string
}

var _ core.SchemaDB = Unavailable{}

// Lookup implements core.SchemaDB.
func (u Unavailable) Lookup(context.Context, []string) (core.TermSet, error) {
	return core.TermSet{}, u.Err()
}

// NotInstalled is the error for a machine with no database yet; dbURL
// is the configured db.url, which decides the hint (core.DBPullHint).
func NotInstalled(dbURL string) Unavailable {
	return Unavailable{
		Message: "the schema.org database is not installed",
		Hint:    core.DBPullHint(dbURL),
	}
}

// Err is the error every method returns.
func (u Unavailable) Err() error {
	return contract.Fail(contract.ExitUnavailable, core.CodeDBUnavailable, u.Message, u.Hint)
}

// Search implements core.SchemaDB.
func (u Unavailable) Search(context.Context, core.SearchQuery) (core.SearchResult, error) {
	return core.SearchResult{}, u.Err()
}

// Show implements core.SchemaDB.
func (u Unavailable) Show(context.Context, string) (core.SchemaTerm, error) {
	return core.SchemaTerm{}, u.Err()
}

// Tree implements core.SchemaDB.
func (u Unavailable) Tree(context.Context, core.TreeQuery) (core.SchemaTreeOut, error) {
	return core.SchemaTreeOut{}, u.Err()
}

var _ core.PropertyMatcher = Unavailable{}

// MatchProperties implements core.PropertyMatcher.
func (u Unavailable) MatchProperties(context.Context, core.PropertyQuery) (core.PropertyMatches, error) {
	return core.PropertyMatches{}, u.Err()
}
