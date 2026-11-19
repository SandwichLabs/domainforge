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
	// The query prefixes k: s: type: prop: sub:<Type> set these too.
	Scope   string `json:"scope,omitempty" flag:"scope" jsonschema:"type or property: only types (with enumerations and data types) or only properties; the type: and prop: query prefixes"`
	Sub     string `json:"sub,omitempty" flag:"sub" jsonschema:"only this type, its subtypes and the properties defined on them: schema:Intangible; the sub: query prefix"`
	Pending bool   `json:"pending,omitempty" flag:"pending" jsonschema:"include pending terms (proposals not yet in schema.org's core), which are left out by default"`
	Why     bool   `json:"why,omitempty" flag:"why" jsonschema:"pick each hit's closest description sentence by embedding similarity (one more embedding call) rather than by matched keywords"`
}

// Search scopes.
const (
	ScopeType     = "type"
	ScopeProperty = "property"
)

// SearchQuery is what the SchemaDB seam receives, already validated.
type SearchQuery struct {
	Text    string
	Limit   int
	Mode    string
	Scope   string // ScopeType, ScopeProperty or "" for both
	Sub     string // a CURIE: only that branch; "" for all
	Pending bool   // include pending terms
	Why     bool   // closest sentences by embedding similarity
}

// SchemaHit is one schema.org term matched by a search.
type SchemaHit struct {
	ID      string   `json:"id" jsonschema:"schema.org term, e.g. schema:Order"`
	Kind    string   `json:"kind" jsonschema:"type, property or enumeration"`
	Label   string   `json:"label" jsonschema:"human-readable label"`
	Parent  string   `json:"parent" jsonschema:"label of its first supertype (types) or of the first type it is defined on (properties); empty for schema:Thing"`
	Section string   `json:"section" jsonschema:"core, pending, or the extension that defines it"`
	Score   float64  `json:"score" jsonschema:"fused relevance, 0 to 1: 1 means ranked first by every search that ran"`
	Signals []string `json:"signals" jsonschema:"why it matched: exact (label equals the query), keyword, semantic"`
	// Each search's own rank, so a front end can show which one found it.
	KeywordRank  int `json:"keyword_rank" jsonschema:"rank in the keyword search, from 1; 0 when it did not find the term or did not run (an exact hit has a rank unless the mode is semantic)"`
	SemanticRank int `json:"semantic_rank" jsonschema:"rank in the semantic search, from 1; 0 when it did not find the term or did not run"`
	// Why it matched.
	MatchedTerms    []string `json:"matched_terms" jsonschema:"the words of its label and description the keyword query matched (stemmed: items matches item), lower case, in order; empty exactly when keyword_rank is 0"`
	ClosestSentence string   `json:"closest_sentence" jsonschema:"the sentence of its description closest to the query: by embedding similarity with why, else the one with the most matched words (the first when none matched)"`
}

// SearchResult is what the seam returns.
type SearchResult struct {
	Mode    string // the mode actually used; may be keyword when semantic is unavailable
	Hits    []SchemaHit
	Total   int    // distinct terms the searches returned before the limit
	Version string // the database's schema.org release
	// Problems are warnings, e.g. "semantic search disabled".
	Problems []contract.Problem
}

// SchemaSearchOut is the output of schema.search.
type SchemaSearchOut struct {
	Mode    string      `json:"mode" jsonschema:"the search mode actually used"`
	For     string      `json:"for,omitempty" jsonschema:"the object or field the search is for, as given"`
	Version string      `json:"schemaorg_version" jsonschema:"the schema.org release of the database searched"`
	Total   int         `json:"total" jsonschema:"distinct terms the searches found before the limit (each search looks at a bounded pool)"`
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
	return searchResult(ctx, d, q, target)
}

// SearchSeam runs a normalised query (SearchQuery.Validate) against
// d.Schema and returns what schema.search returns for it without --for. The
// playground's schema API answers with it, so the browser's seam and the
// CLI share one envelope; the query is never parsed for prefixes again.
func SearchSeam(ctx context.Context, d Deps, q SearchQuery) (Result[SchemaSearchOut], error) {
	if err := q.Validate(); err != nil {
		return Result[SchemaSearchOut]{}, err
	}
	return searchResult(ctx, d, q, nil)
}

func searchResult(ctx context.Context, d Deps, q SearchQuery, target *element) (Result[SchemaSearchOut], error) {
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
	for i := range hits {
		if hits[i].Signals == nil {
			hits[i].Signals = []string{}
		}
		if hits[i].MatchedTerms == nil {
			hits[i].MatchedTerms = []string{}
		}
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
		Data:     SchemaSearchOut{Mode: res.Mode, For: forRef, Version: res.Version, Total: max(res.Total, len(hits)), Results: hits},
		Problems: res.Problems,
		Next:     next,
	}, nil
}

func (in SchemaSearchIn) normalize() (SearchQuery, error) {
	parsed := ParseSearchQuery(in.Query)
	q := SearchQuery{Text: strings.TrimSpace(parsed.Query), Limit: in.Limit, Pending: in.Pending || parsed.Pending, Why: in.Why}
	var err error
	if q.Mode, err = agree("mode", in.Mode, parsed.Mode); err != nil {
		return q, err
	}
	if q.Scope, err = agree("scope", in.Scope, parsed.Scope); err != nil {
		return q, err
	}
	if q.Sub, err = agree("sub", in.Sub, parsed.Sub); err != nil {
		return q, err
	}
	if q.Text == "" {
		return q, contract.Fail(contract.ExitUsage, "schema.search.empty_query",
			"a search query is required", `domainforge schema search "customer order"`)
	}
	if q.Limit == 0 {
		q.Limit = defaultSearchLimit
	}
	if q.Mode == "" {
		q.Mode = ModeHybrid
	}
	// Sub is checked last, as a TermID (which also turns Order into
	// schema:Order); Validate then wants the CURIE.
	sub := q.Sub
	q.Sub = ""
	if err := q.Validate(); err != nil {
		return q, err
	}
	if sub != "" {
		if q.Sub, err = TermID(sub); err != nil {
			return q, err
		}
	}
	return q, nil
}

// Validate checks a query as the SchemaDB seam receives it: text, a limit
// from 1 to 100, a known mode and scope, and sub as a CURIE.
func (q SearchQuery) Validate() error {
	if strings.TrimSpace(q.Text) == "" {
		return contract.Fail(contract.ExitUsage, "schema.search.empty_query",
			"a search query is required", `domainforge schema search "customer order"`)
	}
	if q.Limit < 1 || q.Limit > maxSearchLimit {
		return contract.Fail(contract.ExitUsage, "schema.search.bad_limit",
			fmt.Sprintf("limit must be between 1 and %d, got %d", maxSearchLimit, q.Limit), "")
	}
	switch q.Mode {
	case ModeHybrid, ModeKeyword, ModeSemantic:
	default:
		return contract.Fail(contract.ExitUsage, "schema.search.bad_mode",
			fmt.Sprintf("mode must be hybrid, keyword or semantic, got %q", q.Mode), "")
	}
	switch q.Scope {
	case "", ScopeType, ScopeProperty:
	default:
		return contract.Fail(contract.ExitUsage, "schema.search.bad_scope",
			fmt.Sprintf("scope must be type or property, got %q", q.Scope), "")
	}
	if q.Sub != "" {
		if id, err := TermID(q.Sub); err != nil {
			return err
		} else if id != q.Sub {
			return contract.Fail(contract.ExitUsage, "schema.search.bad_sub",
				fmt.Sprintf("sub must be a CURIE such as %s, got %q", id, q.Sub), "")
		}
	}
	return nil
}

// agree merges a flag and the query prefix that sets the same thing: either
// may be given, but not two different values.
func agree(name, flag, prefix string) (string, error) {
	switch {
	case prefix == "" || flag == prefix:
		return flag, nil
	case flag == "":
		return prefix, nil
	}
	return "", contract.Fail(contract.ExitUsage, "schema.search.conflict",
		fmt.Sprintf("the query asks for %s %s but the %s option says %s", name, prefix, name, flag), "")
}

// ParseSearchQuery reads the query prefixes out of a query line, as the
// TUI's query line and the CLI's query argument take them:
//
//	k:          keyword search only (mode keyword)
//	s:          semantic search only (mode semantic)
//	type:       types, enumerations and data types only (scope type)
//	prop:       properties only (scope property)
//	sub:<Type>  that type's branch only (sub)
//	p:          include pending terms
//
// Prefixes count only at the start of the line: the leading words, each a
// prefix of its own or the start of one ("type:order" scopes to types and
// starts the text with "order"; "sub: Intangible" takes the next word).
// The first word that is not a prefix starts the text, so "contact type:
// phone" searches those three words. Prefixes are not case-sensitive and
// the last one of a kind wins; the text's spacing is normalised.
func ParseSearchQuery(line string) SchemaSearchIn {
	var in SchemaSearchIn
	words := strings.Fields(line)
	i := 0
prefixes:
	for ; i < len(words); i++ {
		head, rest, ok := strings.Cut(words[i], ":")
		if !ok {
			break
		}
		switch strings.ToLower(head) {
		case "k":
			in.Mode = ModeKeyword
		case "s":
			in.Mode = ModeSemantic
		case "type":
			in.Scope = ScopeType
		case "prop":
			in.Scope = ScopeProperty
		case "p":
			in.Pending = true
		case "sub":
			if rest == "" && i+1 < len(words) {
				i++
				rest = words[i] // sub: Intangible
			}
			in.Sub, rest = rest, ""
		default:
			break prefixes
		}
		if rest != "" {
			// type:order: the prefix ends, its tail starts the text.
			words[i] = rest
			break
		}
	}
	in.Query = strings.Join(words[i:], " ")
	return in
}
