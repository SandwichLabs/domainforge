//go:build !js

// Package schemadbtest builds the fixture databases tests share. Only tests
// import it.
package schemadbtest

import (
	"bytes"
	"context"
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/SandwichLabs/domainforge/internal/embedding"
	"github.com/SandwichLabs/domainforge/internal/embedding/embeddingtest"
	"github.com/SandwichLabs/domainforge/internal/schemadb"
	"github.com/SandwichLabs/domainforge/internal/schemaorg"
)

// checkoutJSONLD is a subset of the real schema.org 30.1 vocabulary: the
// terms the checkout example touches, comments cut to 160 characters,
// extracted from a built database. Embedded, so no build or test flag
// (-trimpath) can lose its path.
//
//go:embed testdata/checkout-30.1.jsonld
var checkoutJSONLD []byte

// CheckoutVersion is the schema.org release of the checkout fixture.
const CheckoutVersion = "30.1"

// BuildCheckout builds the checkout subset of schema.org 30.1
// (testdata/checkout-30.1.jsonld, embedded) at path, with the
// embedder emb (embeddingtest.Fake{Dims: 1024}, CLAUDE.md) or none. The build date
// is fixed, so two builds are the same database.
func BuildCheckout(path string, emb embedding.Embedder) error {
	v, err := schemaorg.Parse(bytes.NewReader(checkoutJSONLD))
	if err != nil {
		return fmt.Errorf("parse the checkout fixture: %w", err)
	}
	return schemadb.Build(context.Background(), path, v, emb, schemadb.BuildInfo{
		SchemaOrgVersion: CheckoutVersion, BuiltAt: time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC),
	})
}

// Checkout is the checkout fixture database (BuildCheckout with
// embeddingtest.Fake{Dims: 1024}), built once per test binary on the first Open, in
// a temporary directory; the package's TestMain calls Remove after m.Run.
// A package declares one (var checkout schemadbtest.Checkout).
type Checkout struct {
	once sync.Once
	dir  string
	path string
	err  error
}

// Open opens the fixture for one test (closed when it ends): semantic, with
// the fake embedder at 1024 dimensions, or keyword only.
func (c *Checkout) Open(t testing.TB, semantic bool) *schemadb.DB {
	t.Helper()
	c.once.Do(func() {
		if c.dir, c.err = os.MkdirTemp("", "domainforge-checkout-*"); c.err != nil {
			return
		}
		c.path = filepath.Join(c.dir, "checkout.db")
		c.err = BuildCheckout(c.path, embeddingtest.Fake{Dims: 1024})
	})
	if c.err != nil {
		t.Fatalf("build the checkout fixture: %v", c.err)
	}
	opts := schemadb.Options{}
	if semantic {
		emb := embeddingtest.Fake{Dims: 1024}
		opts.Embedder = func(context.Context, embedding.Model) (embedding.Embedder, error) { return emb, nil }
	}
	db, err := schemadb.Open(c.path, opts)
	if err != nil {
		t.Fatalf("open the checkout fixture: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// Remove deletes the built fixture, if one was built.
func (c *Checkout) Remove() {
	if c.dir != "" {
		_ = os.RemoveAll(c.dir)
	}
}
