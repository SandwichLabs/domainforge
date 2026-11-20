//go:build !js

// Package schemadbtest builds the fixture databases tests share. Only tests
// import it.
package schemadbtest

import (
	"bytes"
	"context"
	_ "embed"
	"fmt"
	"time"

	"github.com/SandwichLabs/domainforge/internal/embed"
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
// embedder emb (embed.Fake{Dims: 1024}, CLAUDE.md) or none. The build date
// is fixed, so two builds are the same database.
func BuildCheckout(path string, emb embed.Embedder) error {
	v, err := schemaorg.Parse(bytes.NewReader(checkoutJSONLD))
	if err != nil {
		return fmt.Errorf("parse the checkout fixture: %w", err)
	}
	return schemadb.Build(context.Background(), path, v, emb, schemadb.BuildInfo{
		SchemaOrgVersion: CheckoutVersion, BuiltAt: time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC),
	})
}
