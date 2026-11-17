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

// keywordOnlyDB opens the mini database built without vectors.
func keywordOnlyDB(t *testing.T) core.SchemaDB {
	t.Helper()
	f, err := os.Open(miniJSONLD)
	require.NoError(t, err)
	defer func() { _ = f.Close() }()
	v, err := schemaorg.Parse(f)
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), "mini-keyword.db")
	require.NoError(t, schemadb.Build(context.Background(), path, v, nil, schemadb.BuildInfo{
		SchemaOrgVersion: "0.test", BuiltAt: time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC),
	}))
	db, err := schemadb.Open(path, schemadb.Options{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// schema suggest against the fixture database: hybrid (fake embedder) and
// keyword-only (no vectors), as types for an unmapped object and as
// properties for a mapped one.
func TestSchemaSuggest_Golden(t *testing.T) {
	cases := []struct {
		name     string
		schema   func(*testing.T) core.SchemaDB
		args     []string
		wantCode int
	}{
		{"suggest_fields.json", fixtureDB, []string{"schema", "suggest", "Ordering.Order", "--json"}, contract.ExitOK},
		{"suggest_fields.txt", fixtureDB, []string{"schema", "suggest", "Ordering.Order", "-n", "2"}, contract.ExitOK},
		{"suggest_fields_keyword.txt", keywordOnlyDB, []string{"schema", "suggest", "Ordering.Order", "-n", "2"}, contract.ExitOK},
		{"suggest_types.json", fixtureDB, []string{"schema", "suggest", "Ordering.OrderPlaced", "-n", "3", "--json"}, contract.ExitOK},
		{"suggest_types_keyword.txt", keywordOnlyDB, []string{"schema", "suggest", "Ordering.OrderPlaced", "-n", "3"}, contract.ExitOK},
		{"suggest_no_db.json", func(*testing.T) core.SchemaDB { return schemadb.NotInstalled() }, []string{"schema", "suggest", "Ordering.Order", "--json"}, contract.ExitUnavailable},
		{"suggest_bad_type.json", fixtureDB, []string{"schema", "suggest", "Ordering.Order", "--type", "customer", "--json"}, contract.ExitUsage},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := newProject(t, copyExample(t))
			p.schema = tc.schema(t)
			r := p.run(tc.args...)
			assert.Equal(t, tc.wantCode, r.code, "stdout: %s\nstderr: %s", r.stdout, r.stderr)
			golden(t, "db_schema_"+tc.name, r.stdout)
		})
	}
}

// With a database, schema map checks that the term exists and is the right
// kind: a type for an object, a property for a field.
func TestSchemaMap_ChecksKinds(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want int
		code string
	}{
		{[]string{"schema", "map", "Ordering.OrderPlaced", "schema:customer"}, contract.ExitUsage, "schema.wrong_kind"},
		{[]string{"schema", "map", "Ordering.OrderLine.price", "schema:Order"}, contract.ExitUsage, "schema.wrong_kind"},
		{[]string{"schema", "map", "Ordering.OrderLine.price", "schema:paymentDue"}, contract.ExitOK, ""},
		{[]string{"schema", "map", "Ordering.OrderPlaced", "Invoice"}, contract.ExitOK, ""},
	} {
		p := newProject(t, copyExample(t))
		p.schema = fixtureDB(t)
		r := p.run(append(tc.args, "--json")...)
		assert.Equal(t, tc.want, r.code, "%v: %s", tc.args, r.stdout)
		if tc.code != "" {
			assert.Equal(t, []string{tc.code}, problemCodes(envelope(t, r).Problems))
		}
	}
}
