//go:build !js

package cli

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/embed"
	"github.com/SandwichLabs/domainforge/internal/schemadb"
	"github.com/SandwichLabs/domainforge/internal/schemaorg"
)

// miniJSONLD is resolved at package init, before any test changes directory.
var miniJSONLD = func() string {
	p, err := filepath.Abs(filepath.Join("..", "schemaorg", "testdata", "mini.jsonld"))
	if err != nil {
		panic(err)
	}
	return p
}()

// buildFixtureDB builds the mini schema.org database with the fake embedder.
func buildFixtureDB(t *testing.T) string {
	t.Helper()
	f, err := os.Open(miniJSONLD)
	require.NoError(t, err)
	defer func() { _ = f.Close() }()
	v, err := schemaorg.Parse(f)
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), "mini.db")
	require.NoError(t, schemadb.Build(context.Background(), path, v, embed.Fake{}, schemadb.BuildInfo{
		SchemaOrgVersion: "0.test", BuiltAt: time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC),
	}))
	return path
}

// fixtureDB opens the mini database with the fake embedder, so hybrid
// search runs without a model.
func fixtureDB(t *testing.T) core.SchemaDB {
	t.Helper()
	db, err := schemadb.Open(buildFixtureDB(t), schemadb.Options{
		Embedder: func(context.Context, embed.Model) (embed.Embedder, error) { return embed.Fake{}, nil },
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestRun_GoldenWithDatabase(t *testing.T) {
	cases := []struct {
		name     string
		args     []string
		wantCode int
	}{
		{"db_schema_search.json", []string{"schema", "search", "order status", "-n", "3", "--json"}, contract.ExitOK},
		{"db_schema_search_keyword.txt", []string{"schema", "search", "billing address", "--mode", "keyword", "-n", "3"}, contract.ExitOK},
		{"db_schema_show_type.json", []string{"schema", "show", "Order", "--json"}, contract.ExitOK},
		{"db_schema_show_type.txt", []string{"schema", "show", "schema:Order"}, contract.ExitOK},
		{"db_schema_show_enum.txt", []string{"schema", "show", "OrderStatus"}, contract.ExitOK},
		{"db_schema_show_property.txt", []string{"schema", "show", "https://schema.org/paymentDue"}, contract.ExitOK},
		{"db_schema_show_not_found.json", []string{"schema", "show", "Nope", "--json"}, contract.ExitNotFound},
		{"db_schema_tree.json", []string{"schema", "tree", "OrderStatus", "--json"}, contract.ExitOK},
		{"db_schema_tree.txt", []string{"schema", "tree", "Intangible", "-d", "3"}, contract.ExitOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := run(t, fixtureDB(t), tc.args...)
			assert.Equal(t, tc.wantCode, r.code, "stderr: %s", r.stderr)
			golden(t, tc.name, r.stdout)
		})
	}
}
