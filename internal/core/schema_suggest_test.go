package core

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/SandwichLabs/domainforge/internal/model"
)

var orderProps = []PropertyCandidate{
	{ID: "schema:orderDate", Label: "orderDate", Description: "Date order was placed.", Range: []string{"schema:Date", "schema:DateTime"}, From: "schema:Order"},
	{ID: "schema:orderStatus", Label: "orderStatus", Description: "The current status of the order.", Range: []string{"schema:OrderStatus"}, From: "schema:Order"},
	{ID: "schema:customer", Label: "customer", Description: "Party placing the order or paying the invoice.", Range: []string{"schema:Person"}, From: "schema:Order"},
	{ID: "schema:orderedItem", Label: "orderedItem", Description: "The item ordered.", Range: []string{"schema:OrderItem"}, From: "schema:Order"},
	{ID: "schema:name", Label: "name", Description: "The name of the item.", Range: []string{"schema:Text"}, From: "schema:Thing"},
}

func top(s []PropertySuggestion) string {
	if len(s) == 0 {
		return ""
	}
	return s[0].ID
}

// Keyword-only scoring still ranks the obvious property first.
func TestRankProperties_KeywordOnly(t *testing.T) {
	cases := []struct {
		field  model.Field
		target string
		want   string
	}{
		{model.Field{Name: "customer", Type: "ref Customer"}, "schema:Person", "schema:customer"},
		{model.Field{Name: "status", Type: "string"}, "", "schema:orderStatus"},
		{model.Field{Name: "orderDate", Type: "datetime"}, "", "schema:orderDate"},
		{model.Field{Name: "placedAt", Type: "datetime", Description: "when the order was placed"}, "", "schema:orderDate"},
		{model.Field{Name: "items", Type: "list OrderLine"}, "schema:OrderItem", "schema:orderedItem"},
		{model.Field{Name: "name", Type: "string"}, "", "schema:name"},
	}
	for _, tc := range cases {
		t.Run(tc.field.Name, func(t *testing.T) {
			got := rankProperties(&tc.field, tc.target, orderProps, nil, 3)
			assert.Equal(t, tc.want, top(got), "%+v", got)
			assert.LessOrEqual(t, len(got), 3)
			for _, s := range got {
				assert.True(t, s.Score > 0 && s.Score <= 1, "%v", s.Score)
				assert.Zero(t, s.Semantic)
			}
		})
	}
	exact := rankProperties(&model.Field{Name: "customer", Type: "string"}, "", orderProps, nil, 1)
	assert.Equal(t, 0.85, exact[0].Score, "an exact name with no description overlap and no range match")
}

// With embeddings the semantic part can lift a property whose name shares
// nothing with the field.
func TestRankProperties_Semantic(t *testing.T) {
	f := &model.Field{Name: "boughtBy", Type: "string"}
	sims := []float64{0.2, 0.2, 0.9, 0.3, 0.25}
	got := rankProperties(f, "", orderProps, sims, 2)
	assert.Equal(t, "schema:customer", top(got))
	assert.Equal(t, 1.0, got[0].Semantic, "cosines of 0.75 and over count fully")
	keyword := rankProperties(f, "", orderProps, nil, 1)
	assert.NotEqual(t, "schema:customer", top(keyword))
}

func TestNameTokens(t *testing.T) {
	assert.Equal(t, []string{"placed", "at"}, nameTokens("placedAt"))
	assert.Equal(t, []string{"order", "item"}, nameTokens("orderItems"))
	assert.Equal(t, []string{"http", "server"}, nameTokens("HTTPServer"))
	assert.Equal(t, []string{"address"}, nameTokens("address"))
	assert.Equal(t, 0, levenshtein("abc", "abc"))
	assert.Equal(t, 3, levenshtein("", "abc"))
	assert.Equal(t, 1, levenshtein("color", "colour"))
}
