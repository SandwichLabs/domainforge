// Package schemaapi is the playground's schema.org API: Handler serves a
// core.SchemaDB over HTTP (domainforge serve) and Client is a
// core.SchemaDB that calls it (the browser build's seam). Every response
// is a contract envelope with the CLI's field names; the exit code rides
// in the ExitHeader. Both halves are plain Go, so the parity tests run
// natively against httptest. docs/contract.md describes the API.
package schemaapi

import "github.com/SandwichLabs/domainforge/internal/core"

// Paths under the API's base (/api/schema).
const (
	PathSearch = "/search"
	PathShow   = "/show"
	PathTree   = "/tree"
	PathLookup = "/lookup"
	PathMatch  = "/match"
	PathStatus = "/status"
)

// ExitHeader carries the operation's exit code, so a client can rebuild a
// failure as the *contract.Error the CLI would have returned.
const ExitHeader = "X-Domainforge-Exit"

// Caps. Over one is api.too_large (exit 2).
const (
	MaxQuery      = 200     // bytes of a search text or a term id
	MaxBody       = 1 << 20 // bytes of a POST body
	MaxIDs        = 10000   // ids in one lookup
	MaxTexts      = 1024    // texts in one match
	MaxText       = 16 << 10
	MaxResponse   = 8 << 20 // bytes a client reads of one response
	MaxConcurrent = 16      // requests in flight; more is 503 api.busy
)

// LookupRequest is the body of POST /lookup.
type LookupRequest struct {
	IDs []string `json:"ids"`
}

// TermSetWire is core.TermSet as JSON. A nil map stays null, so "the
// implementation left it out" survives the trip (core skips those checks).
type TermSetWire struct {
	Version   string              `json:"schemaorg_version"`
	Found     map[string]bool     `json:"found"`
	Kinds     map[string]string   `json:"kinds"`
	Domains   map[string][]string `json:"domains"`
	Ancestors map[string][]string `json:"ancestors"`
}

func termSetWire(s core.TermSet) TermSetWire {
	return TermSetWire{Version: s.Version, Found: s.Found, Kinds: s.Kinds, Domains: s.Domains, Ancestors: s.Ancestors}
}

func (w TermSetWire) termSet() core.TermSet {
	return core.TermSet{Version: w.Version, Found: w.Found, Kinds: w.Kinds, Domains: w.Domains, Ancestors: w.Ancestors}
}

// MatchRequest is the body of POST /match.
type MatchRequest struct {
	Type  string   `json:"type"`
	Texts []string `json:"texts"`
}

// CandidateWire is core.PropertyCandidate as JSON.
type CandidateWire struct {
	ID          string   `json:"id"`
	Label       string   `json:"label"`
	Description string   `json:"description"`
	Range       []string `json:"range"`
	From        string   `json:"from"`
}

// MatchWire is core.PropertyMatches as JSON; its problems are the
// envelope's.
type MatchWire struct {
	Type       core.TermRef    `json:"type"`
	Properties []CandidateWire `json:"properties"`
	Similarity [][]float64     `json:"similarity"`
}

func matchWire(m core.PropertyMatches) MatchWire {
	w := MatchWire{Type: m.Type, Similarity: m.Similarity, Properties: make([]CandidateWire, len(m.Properties))}
	for i, p := range m.Properties {
		w.Properties[i] = CandidateWire(p)
	}
	return w
}

func (w MatchWire) matches() core.PropertyMatches {
	m := core.PropertyMatches{Type: w.Type, Similarity: w.Similarity}
	if w.Properties != nil {
		m.Properties = make([]core.PropertyCandidate, len(w.Properties))
		for i, p := range w.Properties {
			m.Properties[i] = core.PropertyCandidate(p)
		}
	}
	return m
}
