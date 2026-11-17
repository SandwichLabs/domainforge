package schemaorg

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func parseMini(t *testing.T) map[string]Term {
	t.Helper()
	f, err := os.Open("testdata/mini.jsonld")
	require.NoError(t, err)
	t.Cleanup(func() { _ = f.Close() })
	v, err := Parse(f)
	require.NoError(t, err)
	out := map[string]Term{}
	for _, term := range v.Terms {
		out[term.ID] = term
	}
	return out
}

func TestParseKinds(t *testing.T) {
	terms := parseMini(t)
	cases := map[string]string{
		"schema:Order":             KindType,
		"schema:Enumeration":       KindType,
		"schema:StatusEnumeration": KindEnumeration,
		"schema:OrderStatus":       KindEnumeration,
		"schema:OrderDelivered":    KindMember,
		"schema:Text":              KindDataType,
		"schema:orderedItem":       KindProperty,
	}
	for id, kind := range cases {
		assert.Equal(t, kind, terms[id].Kind, id)
	}
	assert.NotContains(t, terms, "bibo:Issue", "non-schema: nodes are dropped")
}

func TestParseRelations(t *testing.T) {
	terms := parseMini(t)
	assert.Equal(t, []string{"schema:Intangible"}, terms["schema:Order"].Parents,
		"external superclasses are dropped")
	assert.Equal(t, []string{"schema:OrderStatus"}, terms["schema:OrderDelivered"].Parents)
	assert.Equal(t, []string{"schema:Order", "schema:OrderItem"}, terms["schema:orderedItem"].Domain)
	assert.Equal(t, []string{"schema:Offer", "schema:OrderItem"}, terms["schema:orderedItem"].Range)
	assert.Equal(t, "schema:paymentDueDate", terms["schema:paymentDue"].SupersededBy)
	assert.Equal(t, "pending", terms["schema:paymentDueDate"].Section)
	assert.Equal(t, "core", terms["schema:Order"].Section)
	assert.Equal(t, "Person", terms["schema:Person"].Label, "language-tagged labels decode")
}

func TestCleanComment(t *testing.T) {
	cases := map[string]string{
		"an [[Offer]] accepted":                     "an Offer accepted",
		`for a <a href="/price">price</a>.`:         "for a price.",
		"see [Wikipedia](https://en.wikipedia.org)": "see Wikipedia",
		`line one\n\n\nline two`:                    "line one\n\nline two",
		"a <br /><br /> b &amp; c":                  "a\n\nb & c",
		"  padded   text  ":                         "padded text",
	}
	for in, want := range cases {
		assert.Equal(t, want, CleanComment(in), in)
	}
}

func TestParseRejectsEmptyGraph(t *testing.T) {
	_, err := Parse(strings.NewReader(`{"@graph": []}`))
	require.Error(t, err)
}

// TestParseRelease parses a real release when one is given, e.g.
// SCHEMAORG_JSONLD=schemaorg-current-https.jsonld go test ./internal/schemaorg/
func TestParseRelease(t *testing.T) {
	path := os.Getenv("SCHEMAORG_JSONLD")
	if path == "" {
		t.Skip("SCHEMAORG_JSONLD not set")
	}
	f, err := os.Open(path)
	require.NoError(t, err)
	defer func() { _ = f.Close() }()
	v, err := Parse(f)
	require.NoError(t, err)
	kinds := map[string]int{}
	for _, term := range v.Terms {
		kinds[term.Kind]++
		assert.NotContains(t, term.Comment, "[[", term.ID)
	}
	t.Logf("%d terms: %v", len(v.Terms), kinds)
	assert.Greater(t, kinds[KindType], 500)
	assert.Greater(t, kinds[KindProperty], 1000)
}
