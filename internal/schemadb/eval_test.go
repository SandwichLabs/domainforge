//go:build !js

package schemadb

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/embedding"
	"github.com/SandwichLabs/domainforge/internal/embedding/openai"
)

// evalQueries are the queries of the retired phase 0 embedding spike, with
// the terms a modeller would accept as a right answer. A query scores when
// any of them is in the top 3.
// This is a smoke-level check, not the labelled set the plan calls for.
var evalQueries = []struct {
	q    string
	want []string
}{
	{"customer purchase with line items", []string{"schema:Order", "schema:OrderItem"}},
	{"book a table for dinner", []string{"schema:Reservation", "schema:FoodEstablishmentReservation"}},
	{"shipping destination for a parcel", []string{"schema:PostalAddress", "schema:shippingDestination", "schema:ParcelDelivery"}},
	{"how the customer pays", []string{"schema:PaymentMethod", "schema:paymentMethod"}},
	{"a bill sent to the customer", []string{"schema:Invoice"}},
	{"the company that sells the goods", []string{"schema:Organization", "schema:seller"}},
	// Exact names, where keyword search should help.
	{"billingAddress", []string{"schema:billingAddress"}},
	{"postal address", []string{"schema:PostalAddress"}},
	{"GeoCoordinates", []string{"schema:GeoCoordinates"}},
	{"ISBN", []string{"schema:isbn"}},
}

// TestEvalModes compares the three search modes on the real database.
//
// It needs an embeddings server running the database's model:
//
//	llama-server --embeddings -m …/embeddinggemma-2-Q8_0.gguf --port 8080 &
//	EVAL_DB=…/schemaorg-30.1.db EVAL_EMBED_URL=http://127.0.0.1:8080/v1 \
//	go test -run TestEvalModes -v ./internal/schemadb/
func TestEvalModes(t *testing.T) {
	dbPath, url := os.Getenv("EVAL_DB"), os.Getenv("EVAL_EMBED_URL")
	if dbPath == "" || url == "" {
		t.Skip("EVAL_DB and EVAL_EMBED_URL not set")
	}
	db, err := Open(dbPath, Options{Embedder: func(_ context.Context, want embedding.Model) (embedding.Embedder, error) {
		return openai.New(openai.Options{BaseURL: url, Model: want, RequestModel: os.Getenv("EVAL_EMBED_MODEL")})
	}})
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	sim, err := db.VerifyEmbedder(context.Background())
	require.NoError(t, err)
	t.Logf("parity similarity %.4f", sim)

	for _, mode := range []string{core.ModeHybrid, core.ModeSemantic, core.ModeKeyword} {
		hits := 0
		var lines []string
		for _, e := range evalQueries {
			res, err := db.Search(context.Background(), core.SearchQuery{Text: e.q, Limit: 3, Mode: mode})
			require.NoError(t, err)
			require.Equal(t, mode, res.Mode, "mode fell back: %v", res.Problems)
			var top []string
			found := false
			for _, h := range res.Hits {
				top = append(top, strings.TrimPrefix(h.ID, "schema:"))
				found = found || slices.Contains(e.want, h.ID)
			}
			if found {
				hits++
			}
			lines = append(lines, fmt.Sprintf("  %-5v %-34s %v", found, e.q, top))
		}
		t.Logf("%s: %d/%d queries with a right answer in the top 3\n%s", mode, hits, len(evalQueries), strings.Join(lines, "\n"))
	}
}
