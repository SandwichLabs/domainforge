//go:build !js

// Package schemadbtest builds the fixture databases tests share. Only tests
// import it.
package schemadbtest

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/SandwichLabs/domainforge/internal/embed"
	"github.com/SandwichLabs/domainforge/internal/schemadb"
	"github.com/SandwichLabs/domainforge/internal/schemaorg"
)

// CheckoutVersion is the schema.org release of the checkout fixture.
const CheckoutVersion = "30.1"

// BuildCheckout builds the checkout subset of schema.org 30.1
// (internal/schemaorg/testdata/checkout-30.1.jsonld) at path, with the
// embedder emb (embed.Fake{Dims: 1024}, CLAUDE.md) or none. The build date
// is fixed, so two builds are the same database.
func BuildCheckout(path string, emb embed.Embedder) error {
	_, self, _, ok := runtime.Caller(0)
	if !ok {
		return fmt.Errorf("locate the checkout fixture: no caller information")
	}
	f, err := os.Open(filepath.Join(filepath.Dir(self), "..", "..", "schemaorg", "testdata", "checkout-30.1.jsonld"))
	if err != nil {
		return fmt.Errorf("open the checkout fixture: %w", err)
	}
	defer func() { _ = f.Close() }()
	v, err := schemaorg.Parse(f)
	if err != nil {
		return fmt.Errorf("parse the checkout fixture: %w", err)
	}
	return schemadb.Build(context.Background(), path, v, emb, schemadb.BuildInfo{
		SchemaOrgVersion: CheckoutVersion, BuiltAt: time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC),
	})
}
