//go:build !js

package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/assets"
	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/contract/contracttest"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/embedding"
	"github.com/SandwichLabs/domainforge/internal/embedding/embeddingtest"
	"github.com/SandwichLabs/domainforge/internal/schemadb"
	"github.com/SandwichLabs/domainforge/internal/schemadb/schemadbtest"
	"github.com/SandwichLabs/domainforge/internal/schemaorg"
	"github.com/SandwichLabs/domainforge/internal/store"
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
	require.NoError(t, schemadb.Build(context.Background(), path, v, embeddingtest.Fake{}, schemadb.BuildInfo{
		SchemaOrgVersion: "0.test", BuiltAt: time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC),
	}))
	return path
}

// fixtureDB opens the mini database with the fake embedder, so hybrid
// search runs without a model.
func fixtureDB(t *testing.T) core.SchemaDB {
	t.Helper()
	db, err := schemadb.Open(buildFixtureDB(t), schemadb.Options{
		Embedder: func(context.Context, embedding.Model) (embedding.Embedder, error) { return embeddingtest.Fake{}, nil },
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
		{"db_schema_search_prefixes.json", []string{"schema", "search", "k: prop: sub:Order order status", "-n", "3", "--json"}, contract.ExitOK},
		{"db_schema_search_pending.json", []string{"schema", "search", "payment due date", "--pending", "--why", "-n", "2", "--json"}, contract.ExitOK},
		{"db_schema_search_pending_hidden.json", []string{"schema", "search", "payment due date", "--scope", "property", "-n", "2", "--json"}, contract.ExitOK},
		{"db_schema_search_mid_prefix.json", []string{"schema", "search", "contact type: phone", "--mode", "keyword", "-n", "2", "--json"}, contract.ExitOK},
		{"db_schema_search_conflict.json", []string{"schema", "search", "s: order", "--mode", "keyword", "--json"}, contract.ExitUsage},
		{"db_schema_search_bad_scope.json", []string{"schema", "search", "order", "--scope", "thing", "--json"}, contract.ExitUsage},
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
		{"suggest_no_db.json", func(*testing.T) core.SchemaDB { return schemadb.NotInstalled("") }, []string{"schema", "suggest", "Ordering.Order", "--json"}, contract.ExitUnavailable},
		{"suggest_bad_type.json", fixtureDB, []string{"schema", "suggest", "Ordering.Order", "--type", "customer", "--json"}, contract.ExitUsage},
		{"suggest_batch.json", fixtureDB, []string{"schema", "suggest", "--all", "-n", "2", "--json"}, contract.ExitOK},
		{"suggest_batch_context.txt", fixtureDB, []string{"schema", "suggest", "--context", "Payments", "-n", "2"}, contract.ExitOK},
		{"suggest_batch_and_object.json", fixtureDB, []string{"schema", "suggest", "Ordering.Order", "--all", "--json"}, contract.ExitUsage},
		{"suggest_nothing.json", fixtureDB, []string{"schema", "suggest", "--json"}, contract.ExitUsage},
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
			assert.Equal(t, []string{tc.code}, contracttest.CodesOf(envelope(t, r).Problems))
		}
	}
}

// checkoutVocabDB builds a database from a small subset of the real
// schema.org 30.1 vocabulary (the terms the checkout example touches),
// with the fake embedder or none.
func checkoutVocabDB(t *testing.T, emb embedding.Embedder) core.SchemaDB {
	t.Helper()
	path := filepath.Join(t.TempDir(), "checkout.db")
	require.NoError(t, schemadbtest.BuildCheckout(path, emb))
	opts := schemadb.Options{}
	if emb != nil {
		opts.Embedder = func(context.Context, embedding.Model) (embedding.Embedder, error) { return emb, nil }
	}
	db, err := schemadb.Open(path, opts)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return unclosable{db, db}
}

// unclosable hides a database's Close from cli.Run, so one database serves
// several commands of a test.
type unclosable struct {
	core.SchemaDB
	core.PropertyMatcher
}

// Suggestions for the checkout example against real schema.org terms, with
// and without embeddings.
func TestSchemaSuggest_RealVocabulary(t *testing.T) {
	// The fake embedder with 64 dimensions collides words enough to rank
	// noise; 1024 keeps its bag of words honest.
	for name, emb := range map[string]embedding.Embedder{"keyword": nil, "hybrid": embeddingtest.Fake{Dims: 1024}} {
		t.Run(name, func(t *testing.T) {
			suggest := func(object string) map[string][]string {
				p := newProject(t, copyExample(t))
				p.schema = checkoutVocabDB(t, emb)
				r := p.run("schema", "suggest", object, "-n", "5", "--json")
				require.Equal(t, contract.ExitOK, r.code, r.stdout)
				var out core.SchemaSuggestOut
				require.NoError(t, json.Unmarshal(envelope(t, r).Data, &out))
				got := map[string][]string{}
				for _, f := range out.Fields {
					got[f.Field] = []string{}
					for _, c := range f.Candidates {
						got[f.Field] = append(got[f.Field], c.ID)
					}
				}
				return got
			}
			order := suggest("Ordering.Order")
			for field, want := range map[string]string{"lines": "schema:orderedItem", "placedAt": "schema:orderDate", "customer": "schema:customer"} {
				require.NotEmpty(t, order[field], field)
				assert.Equal(t, want, order[field][0], "%s: %v", field, order[field])
			}
			for _, bad := range []string{"schema:taxID", "schema:vatID", "schema:paymentMethodId"} {
				assert.NotContains(t, order["id"], bad)
			}
			customer := suggest("Ordering.Customer") // a Person: taxID and vatID are its properties
			for _, bad := range []string{"schema:taxID", "schema:vatID"} {
				assert.NotContains(t, customer["id"], bad)
			}
			assert.Equal(t, "schema:email", customer["email"][0])
			payment := suggest("Payments.Payment")
			assert.NotContains(t, payment["amount"], "schema:agent")
			assert.NotContains(t, payment["id"], "schema:paymentMethodId")
		})
	}
}

// Every row of a batch is what single suggest gives its object: an
// unmapped object's types, a field's candidates against its object's
// mapping. Two objects share a type (PaymentReceived mapped as Payment is),
// so their fields go in one call and each must read its own similarities.
func TestSchemaSuggest_BatchMatchesSingle(t *testing.T) {
	for name, emb := range map[string]embedding.Embedder{"keyword": nil, "hybrid": embeddingtest.Fake{Dims: 1024}} {
		t.Run(name, func(t *testing.T) {
			p := newProject(t, copyExample(t))
			p.schema = checkoutVocabDB(t, emb)
			require.Equal(t, contract.ExitOK, p.run("schema", "map", "Ordering.PaymentReceived", "schema:PayAction").code)
			r := p.run("schema", "suggest", "--all", "-n", "4", "--json")
			require.Equal(t, contract.ExitOK, r.code, r.stdout)
			var batch core.SchemaSuggestOut
			require.NoError(t, json.Unmarshal(envelope(t, r).Data, &batch))
			require.True(t, batch.Batch)
			seen := map[string]bool{}
			single := map[string]core.SchemaSuggestOut{}
			for _, row := range batch.Targets {
				seen[row.Object] = true
				one, ok := single[row.Object]
				if !ok {
					r := p.run("schema", "suggest", row.Object, "-n", "4", "--json")
					require.Equal(t, contract.ExitOK, r.code, r.stdout)
					require.NoError(t, json.Unmarshal(envelope(t, r).Data, &one))
					single[row.Object] = one
				}
				assert.Equal(t, one.Mode, row.Mode, row.Target)
				if row.Kind == "object" {
					assert.Equal(t, one.Types, row.Types, row.Target)
					continue
				}
				assert.Equal(t, one.Type, row.Type, row.Target)
				found := false
				for _, f := range one.Fields {
					if row.Object+"."+f.Field == row.Target {
						found = true
						assert.Empty(t, f.Schema, "only unmapped fields are rows")
						assert.False(t, f.Custom)
						assert.Equal(t, f.Candidates, row.Candidates, row.Target)
					}
				}
				assert.True(t, found, row.Target)
			}
			assert.True(t, seen["Ordering.PaymentReceived"] && seen["Payments.Payment"], "both PayActions have rows")
			assert.True(t, seen["Ordering.OrderPlaced"], "an unmapped object is a row")
		})
	}
}

// A field mapped to a property its object's type does not have is a
// schema.out_of_domain warning, in validate and from schema map; the
// checkout example has none.
func TestSchema_OutOfDomain(t *testing.T) {
	p := newProject(t, copyExample(t))
	p.schema = checkoutVocabDB(t, nil)
	r := p.run("validate", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	assert.Empty(t, envelope(t, r).Problems)

	r = p.run("schema", "map", "Ordering.Order.total", "schema:totalPaymentDue", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	assert.Equal(t, []string{"schema.out_of_domain"}, contracttest.CodesOf(envelope(t, r).Problems))
	r = p.run("validate", "--json")
	assert.Equal(t, []string{"schema.out_of_domain"}, contracttest.CodesOf(envelope(t, r).Problems))

	// Mapping the object to a type that has the property clears it (and
	// warns about the fields Invoice does not have).
	r = p.run("schema", "map", "Ordering.Order", "schema:Invoice", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	r = p.run("validate", "--json")
	for _, pr := range envelope(t, r).Problems {
		assert.NotContains(t, pr.Location, "(Order.total)")
	}
	assert.Contains(t, contracttest.CodesOf(envelope(t, r).Problems), "schema.out_of_domain")
}

// The reviewer's repro: no database installed, auto_pull on and a db.url
// that is a missing local path. A batch whose objects are all mapped
// fails as single suggest does (it once folded the failed pull into a
// warning per type and exited 0 with no rows).
func TestSchemaSuggest_BatchFailedPullFailsLikeSingle(t *testing.T) {
	base := t.TempDir()
	cfg := writeFile(t, filepath.Join(base, "config.yaml"),
		"db:\n  dir: "+filepath.Join(base, "db")+"\n  url: "+filepath.Join(base, "missing")+"\n  auto_pull: true\n")
	dir := copyExample(t)
	opts := func() Options {
		return Options{
			Seams: SchemaOnly(func(env Env) core.SchemaDB {
				return assets.New(env.Config, env.Log, assets.Options{Version: "test"}).SchemaDB()
			}),
			OpenFiles: func(dir string) (core.Files, error) { return store.Open(dir) },
			IDs:       seededIDs(9),
		}
	}
	r := runWith(t, opts(), "schema", "map", "Payments.PaymentDeclined", "schema:PayAction", "--project", dir, "--config", cfg, "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	single := runWith(t, opts(), "schema", "suggest", "Payments.Payment", "--project", dir, "--config", cfg, "--json")
	require.NotEqual(t, contract.ExitOK, single.code, single.stdout)
	batch := runWith(t, opts(), "schema", "suggest", "--context", "Payments", "--project", dir, "--config", cfg, "--json")
	assert.Equal(t, single.code, batch.code, "batch: %s\nsingle: %s", batch.stdout, single.stdout)
	assert.Equal(t, contracttest.CodesOf(envelope(t, single).Problems), contracttest.CodesOf(envelope(t, batch).Problems))
}
