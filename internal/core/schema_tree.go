package core

import (
	"context"
	"fmt"

	"github.com/SandwichLabs/domainforge/internal/contract"
)

const (
	defaultTreeDepth = 1
	maxTreeDepth     = 5
)

// SchemaTreeIn is the input to schema.tree.
type SchemaTreeIn struct {
	ID    string `json:"id" arg:"id" jsonschema:"schema.org term: schema:Order, Order or https://schema.org/Order"`
	Depth int    `json:"depth,omitempty" flag:"depth" short:"d" jsonschema:"levels of descendants to include (default 1, max 5)"`
}

// TreeQuery is what the SchemaDB seam receives, already validated.
type TreeQuery struct {
	ID    string
	Depth int
}

// Descendant is one term below the asked-about term. The list is flat, not
// nested, because MCP tool schemas cannot describe recursive types.
type Descendant struct {
	TermRef
	Parent string `json:"parent" jsonschema:"the term this one is directly under"`
	Depth  int    `json:"depth" jsonschema:"1 for direct children, 2 for grandchildren, and so on"`
}

// SchemaTreeOut places a term in the schema.org hierarchy.
type SchemaTreeOut struct {
	Term TermRef `json:"term" jsonschema:"the term asked about"`
	// Ancestors holds one path per route to the root, root first, ending
	// with the term's parent. schema.org allows several parents.
	Ancestors   [][]TermRef  `json:"ancestors" jsonschema:"each path from the root (schema:Thing) down to the term's parent"`
	Descendants []Descendant `json:"descendants" jsonschema:"subtypes, subproperties or members to the requested depth, depth first, each level sorted by label"`
}

// SchemaTree shows where a term sits in the schema.org hierarchy.
func SchemaTree() Op[SchemaTreeIn, SchemaTreeOut] {
	return Op[SchemaTreeIn, SchemaTreeOut]{
		Meta: Meta{
			Name:     "schema.tree",
			Path:     []string{"schema", "tree"},
			Tool:     "schema_tree",
			Summary:  "Show a schema.org term's ancestors and descendants",
			ReadOnly: true,
		},
		Run: runSchemaTree,
	}
}

func runSchemaTree(ctx context.Context, d Deps, in SchemaTreeIn) (Result[SchemaTreeOut], error) {
	id, err := TermID(in.ID)
	if err != nil {
		return Result[SchemaTreeOut]{}, err
	}
	depth := in.Depth
	if depth == 0 {
		depth = defaultTreeDepth
	}
	if depth < 0 || depth > maxTreeDepth {
		return Result[SchemaTreeOut]{}, contract.Fail(contract.ExitUsage, "schema.tree.bad_depth",
			fmt.Sprintf("depth must be between 1 and %d, got %d", maxTreeDepth, in.Depth), "")
	}
	if d.Schema == nil {
		return Result[SchemaTreeOut]{}, fmt.Errorf("schema.tree: no SchemaDB in Deps")
	}
	tree, err := d.Schema.Tree(ctx, TreeQuery{ID: id, Depth: depth})
	if err != nil {
		return Result[SchemaTreeOut]{}, fmt.Errorf("schema.tree: %w", err)
	}
	return Result[SchemaTreeOut]{Data: tree, Next: []string{"domainforge schema show " + tree.Term.ID}}, nil
}
