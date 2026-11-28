//go:build !js

package schemadb

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/embedding"
)

var _ core.PropertyMatcher = (*DB)(nil)

// MatchProperties implements core.PropertyMatcher: the type's properties,
// own then inherited (nearest ancestor first), and, when the embedding
// server passes the parity check, each text's cosine similarity to each
// property's stored vector. Texts are embedded as queries, as search does.
// Without a server the similarities are nil and a search.semantic_disabled
// warning says why; the properties still come back.
func (db *DB) MatchProperties(ctx context.Context, q core.PropertyQuery) (core.PropertyMatches, error) {
	ref, err := db.ref(ctx, q.Type)
	if err != nil {
		return core.PropertyMatches{}, err
	}
	out := core.PropertyMatches{Type: ref, Properties: []core.PropertyCandidate{}}
	seenProp := map[string]bool{}
	seenType := map[string]bool{q.Type: true}
	queue := []string{q.Type}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		props, err := db.describedProperties(ctx, cur)
		if err != nil {
			return out, err
		}
		for _, p := range props {
			if !seenProp[p.ID] {
				seenProp[p.ID] = true
				out.Properties = append(out.Properties, p)
			}
		}
		parents, err := db.refs(ctx, `SELECT parent FROM parents WHERE child = ?`, cur)
		if err != nil {
			return out, err
		}
		for _, p := range parents {
			if !seenType[p.ID] {
				seenType[p.ID] = true
				queue = append(queue, p.ID)
			}
		}
	}
	if len(q.Texts) == 0 || len(out.Properties) == 0 {
		return out, nil
	}
	sims, err := db.similarities(ctx, q.Texts, out.Properties)
	if err != nil {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		out.Problems = append(out.Problems, contract.Problem{
			Code: "search.semantic_disabled", Severity: contract.SeverityWarning,
			Message: "semantic matching is off, scoring by name only: " + problemText(err),
			Hint:    problemHint(err),
		})
		return out, nil
	}
	out.Similarity = sims
	return out, nil
}

// describedProperties are the current properties whose domain includes the
// type directly, with their descriptions.
func (db *DB) describedProperties(ctx context.Context, typeID string) ([]core.PropertyCandidate, error) {
	rows, err := db.sql.QueryContext(ctx, `
		SELECT p.id, p.label, p.comment, COALESCE(group_concat(r.type, ' '), '')
		FROM domains d
		JOIN terms p ON p.id = d.property AND p.superseded_by = ''
		LEFT JOIN ranges r ON r.property = p.id
		WHERE d.type = ?
		GROUP BY p.id ORDER BY p.label COLLATE NOCASE`, typeID)
	if err != nil {
		return nil, fmt.Errorf("read properties of %s: %w", typeID, err)
	}
	defer func() { _ = rows.Close() }()
	var out []core.PropertyCandidate
	for rows.Next() {
		p := core.PropertyCandidate{From: typeID}
		var ranges string
		if err := rows.Scan(&p.ID, &p.Label, &p.Description, &ranges); err != nil {
			return nil, fmt.Errorf("read properties of %s: %w", typeID, err)
		}
		p.Range = strings.Fields(ranges)
		slices.Sort(p.Range)
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read properties of %s: %w", typeID, err)
	}
	return out, nil
}

// similarities embeds texts through the parity-checked embedder and
// compares each with each property's stored vector. A property without a
// vector scores 0.
func (db *DB) similarities(ctx context.Context, texts []string, props []core.PropertyCandidate) ([][]float64, error) {
	want := db.Model()
	if want.Dims == 0 {
		return nil, contract.Fail(contract.ExitUnavailable, "embed.unavailable",
			"this database was built without vectors", "domainforge db pull")
	}
	emb, err := db.embedder(ctx, want)
	if err != nil {
		return nil, err
	}
	vecs, err := db.vectors(ctx)
	if err != nil {
		return nil, err
	}
	byID := make(map[string][]float32, len(props))
	for _, p := range props {
		byID[p.ID] = nil
	}
	for _, v := range vecs {
		if _, ok := byID[v.id]; ok {
			byID[v.id] = v.vec
		}
	}
	queries := make([]string, len(texts))
	for i, t := range texts {
		queries[i] = embedding.Query(t)
	}
	qv, err := emb.Embed(ctx, queries)
	if err != nil {
		db.dropEmbedder(emb)
		return nil, embedFailed(ctx, err)
	}
	if len(qv) != len(texts) {
		return nil, fmt.Errorf("embed texts: got %d vectors for %d texts", len(qv), len(texts))
	}
	out := make([][]float64, len(texts))
	for i, v := range qv {
		if len(v) != want.Dims {
			return nil, fmt.Errorf("embed texts: got a vector of the wrong size")
		}
		embedding.Normalize(v)
		out[i] = make([]float64, len(props))
		for j, p := range props {
			if pv := byID[p.ID]; pv != nil {
				out[i][j] = float64(embedding.Dot(v, pv))
			}
		}
	}
	return out, nil
}
