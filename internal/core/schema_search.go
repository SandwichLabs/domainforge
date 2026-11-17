package core

import (
	"context"
	"fmt"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
)

// Search modes.
const (
	ModeHybrid   = "hybrid"
	ModeKeyword  = "keyword"
	ModeSemantic = "semantic"
)

const (
	defaultSearchLimit = 10
	maxSearchLimit     = 100
)

// SchemaSearchIn is the input to schema.search.
//
// Struct tags drive both generated front ends:
//   - json: the MCP argument name; no omitempty means required.
//   - jsonschema: the description, reused as the CLI flag usage.
//   - arg: bind a positional CLI argument (strings only), by name for help.
//   - flag / short: bind a CLI flag.
//
// Defaults live in core (normalize), not in tags, so CLI and MCP agree. Zero
// means "unset"; a future field whose zero value is meaningful (a default-true
// bool, a limit of 0) must be a pointer instead.
type SchemaSearchIn struct {
	Query string `json:"query" arg:"query" jsonschema:"free-text description of the concept to find"`
	Limit int    `json:"limit,omitempty" flag:"limit" short:"n" jsonschema:"maximum number of results (default 10, max 100)"`
	Mode  string `json:"mode,omitempty" flag:"mode" jsonschema:"hybrid, keyword or semantic (default hybrid)"`
	For   string `json:"for,omitempty" flag:"for" jsonschema:"the object (Context.Object) or field the search is for; recorded in the result, and the next step maps it"`
}

// SearchQuery is what the SchemaDB seam receives, already validated.
type SearchQuery struct {
	Text  string
	Limit int
	Mode  string
}

// SchemaHit is one schema.org term matched by a search.
type SchemaHit struct {
	ID      string   `json:"id" jsonschema:"schema.org term, e.g. schema:Order"`
	Kind    string   `json:"kind" jsonschema:"type, property or enumeration"`
	Label   string   `json:"label" jsonschema:"human-readable label"`
	Score   float64  `json:"score" jsonschema:"fused relevance, 0 to 1: 1 means ranked first by every search that ran"`
	Signals []string `json:"signals" jsonschema:"why it matched: exact (label equals the query), keyword, semantic"`
}

// SearchResult is what the seam returns.
type SearchResult struct {
	Mode string // the mode actually used; may be keyword when semantic is unavailable
	Hits []SchemaHit
	// Problems are warnings, e.g. "semantic search disabled".
	Problems []contract.Problem
}

// SchemaSearchOut is the output of schema.search.
type SchemaSearchOut struct {
	Mode    string      `json:"mode" jsonschema:"the search mode actually used"`
	For     string      `json:"for,omitempty" jsonschema:"the object or field the search is for, as given"`
	Results []SchemaHit `json:"results" jsonschema:"matches, best first"`
}

// SchemaSearch runs a hybrid keyword and semantic search over schema.org.
func SchemaSearch() Op[SchemaSearchIn, SchemaSearchOut] {
	return Op[SchemaSearchIn, SchemaSearchOut]{
		Meta: Meta{
			Name:     "schema.search",
			Path:     []string{"schema", "search"},
			Tool:     "schema_search",
			Summary:  "Search schema.org types and properties",
			ReadOnly: true,
		},
		Run: runSchemaSearch,
	}
}

func runSchemaSearch(ctx context.Context, d Deps, in SchemaSearchIn) (Result[SchemaSearchOut], error) {
	q, err := in.normalize()
	if err != nil {
		return Result[SchemaSearchOut]{}, err
	}
	// --for names the object or field the search is for: it must exist.
	var target *element
	if strings.TrimSpace(in.For) != "" {
		p, _, err := loadProject(d)
		if err != nil {
			return Result[SchemaSearchOut]{}, err
		}
		el, err := resolveMappable(p, in.For)
		if err != nil {
			return Result[SchemaSearchOut]{}, err
		}
		target = &el
	}
	if d.Schema == nil {
		return Result[SchemaSearchOut]{}, fmt.Errorf("schema.search: no SchemaDB in Deps")
	}
	res, err := d.Schema.Search(ctx, q)
	if err != nil {
		return Result[SchemaSearchOut]{}, fmt.Errorf("schema.search: %w", err)
	}
	hits := res.Hits
	if hits == nil {
		hits = []SchemaHit{}
	}
	next := []string{}
	forRef := ""
	if len(hits) > 0 {
		next = append(next, "domainforge schema show "+hits[0].ID)
	}
	if target != nil {
		forRef = strings.TrimPrefix(target.label(), target.kind+" ")
		// The first hit of the kind the target maps to: a property for a
		// field, a type or enumeration (not a data type) for an object.
		for _, h := range hits {
			suits := h.Kind == "type" || h.Kind == "enumeration"
			if target.kind == KindField {
				suits = h.Kind == "property"
			}
			if suits {
				next = append(next, "domainforge schema map "+quote(forRef)+" "+h.ID)
				break
			}
		}
	}
	return Result[SchemaSearchOut]{
		Data:     SchemaSearchOut{Mode: res.Mode, For: forRef, Results: hits},
		Problems: res.Problems,
		Next:     next,
	}, nil
}

func (in SchemaSearchIn) normalize() (SearchQuery, error) {
	q := SearchQuery{Text: strings.TrimSpace(in.Query), Limit: in.Limit, Mode: in.Mode}
	if q.Text == "" {
		return q, contract.Fail(contract.ExitUsage, "schema.search.empty_query",
			"a search query is required", `domainforge schema search "customer order"`)
	}
	if q.Limit == 0 {
		q.Limit = defaultSearchLimit
	}
	if q.Limit < 0 || q.Limit > maxSearchLimit {
		return q, contract.Fail(contract.ExitUsage, "schema.search.bad_limit",
			fmt.Sprintf("limit must be between 1 and %d, got %d", maxSearchLimit, q.Limit), "")
	}
	if q.Mode == "" {
		q.Mode = ModeHybrid
	}
	switch q.Mode {
	case ModeHybrid, ModeKeyword, ModeSemantic:
	default:
		return q, contract.Fail(contract.ExitUsage, "schema.search.bad_mode",
			fmt.Sprintf("mode must be hybrid, keyword or semantic, got %q", q.Mode), "")
	}
	return q, nil
}
