//go:build !js

package schemadb

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/embedding"
	"github.com/SandwichLabs/domainforge/internal/schemaorg"
)

// filter is what a search may return: current terms, minus pending ones
// unless asked, of one scope, in one branch.
type filter struct {
	pending bool
	scope   string
	sub     string          // a type's id, or ""
	branch  map[string]bool // with sub: the ids the semantic scan may keep
}

// filterFor builds a query's filter; a sub that is not in the database is
// schema.not_found (exit 3).
func (db *DB) filterFor(ctx context.Context, q core.SearchQuery) (filter, error) {
	f := filter{pending: q.Pending, scope: q.Scope, sub: q.Sub}
	if f.sub == "" {
		return f, nil
	}
	if _, err := db.ref(ctx, f.sub); err != nil {
		return f, err
	}
	cond, args := f.sql()
	rows, err := db.sql.QueryContext(ctx, `SELECT t.id FROM terms t WHERE `+cond, args...)
	if err != nil {
		return f, fmt.Errorf("read the branch of %s: %w", f.sub, err)
	}
	ids, err := scanIDs(rows)
	if err != nil {
		return f, err
	}
	f.branch = make(map[string]bool, len(ids))
	for _, id := range ids {
		f.branch[id] = true
	}
	return f, nil
}

// branchSQL selects a type, its subtypes (and an enumeration's members)
// and the properties defined on any of them.
const branchSQL = `(t.id IN (WITH RECURSIVE b(id) AS (SELECT ? UNION SELECT p.child FROM parents p JOIN b ON p.parent = b.id)
	SELECT id FROM b UNION SELECT d.property FROM domains d WHERE d.type IN (SELECT id FROM b)))`

// sql is the filter as a condition on terms t, with its arguments.
func (f filter) sql() (string, []any) {
	conds := []string{"t.superseded_by = ''"}
	var args []any
	if !f.pending {
		conds = append(conds, "t.section <> 'pending'")
	}
	switch f.scope {
	case core.ScopeType:
		conds = append(conds, "t.kind IN ('type', 'enumeration', 'datatype')")
	case core.ScopeProperty:
		conds = append(conds, "t.kind = 'property'")
	}
	if f.sub != "" {
		conds = append(conds, branchSQL)
		args = append(args, f.sub)
	}
	return strings.Join(conds, " AND "), args
}

// allows applies the filter to a stored vector's term.
func (f filter) allows(v idVec) bool {
	switch {
	case !f.pending && v.section == "pending":
		return false
	case f.scope == core.ScopeType && v.kind != schemaorg.KindType && v.kind != schemaorg.KindEnumeration && v.kind != schemaorg.KindDataType:
		return false
	case f.scope == core.ScopeProperty && v.kind != schemaorg.KindProperty:
		return false
	case f.branch != nil && !f.branch[v.id]:
		return false
	}
	return true
}

// Markers FTS5's highlight() puts around matched tokens.
const (
	markOpen  = "\x02"
	markClose = "\x03"
)

// explain fills in each hit's label, kind, parent and section, and why it
// matched: the words the keyword query matched (FTS5's own stemming says
// which) and the description sentence closest to the query.
func (db *DB) explain(ctx context.Context, q core.SearchQuery, hits []core.SchemaHit, query *queryVec) error {
	marked, err := db.highlights(ctx, q.Text, hits)
	if err != nil {
		return err
	}
	var picks []sentencePick
	for i := range hits {
		ss, err := db.describe(ctx, &hits[i], marked)
		if err != nil {
			return err
		}
		if len(ss) > 1 {
			picks = append(picks, sentencePick{i, ss})
		}
	}
	if q.Why && query != nil && len(picks) > 0 {
		closestByEmbedding(ctx, hits, picks, query)
	}
	return nil
}

// sentencePick is a hit whose closest sentence the embedder may choose.
type sentencePick struct {
	hit       int
	sentences []string
}

// describe fills in one hit and returns its description's sentences.
func (db *DB) describe(ctx context.Context, h *core.SchemaHit, marked map[string][3]string) ([]string, error) {
	var comment string
	err := db.sql.QueryRowContext(ctx, `SELECT kind, label, section, comment FROM terms WHERE id = ?`, h.ID).
		Scan(&h.Kind, &h.Label, &h.Section, &comment)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, core.TermNotFound(h.ID)
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", h.ID, err)
	}
	if h.Parent, err = db.parentLabel(ctx, h.ID, h.Kind); err != nil {
		return nil, err
	}
	h.MatchedTerms = []string{}
	m, ok := marked[h.ID]
	if !ok || h.KeywordRank == 0 {
		// Matched words are the keyword search's: none when it did not
		// rank the term (or did not run).
		// The first sentence is the definition.
		ss := sentences(comment)
		if len(ss) > 0 {
			h.ClosestSentence = ss[0]
		}
		return ss, nil
	}
	for _, col := range m {
		for _, w := range markedWords(col) {
			if !slices.Contains(h.MatchedTerms, w) {
				h.MatchedTerms = append(h.MatchedTerms, w)
			}
		}
	}
	bestN := -1
	var plain []string
	unmark := strings.NewReplacer(markOpen, "", markClose, "")
	for _, s := range sentences(m[2]) {
		p := unmark.Replace(s)
		plain = append(plain, p)
		if n := strings.Count(s, markOpen); n > bestN {
			h.ClosestSentence, bestN = p, n
		}
	}
	return plain, nil
}

// closestByEmbedding picks each hit's sentence nearest the query vector,
// in one embedding call. Failing it keeps the keyword choice: why is an
// explanation, never a reason to fail a search.
func closestByEmbedding(ctx context.Context, hits []core.SchemaHit, picks []sentencePick, query *queryVec) {
	var texts []string
	for _, p := range picks {
		for _, s := range p.sentences {
			texts = append(texts, DocumentText(hits[p.hit].Label, s))
		}
	}
	vecs, err := query.emb.Embed(ctx, texts)
	if err != nil || len(vecs) != len(texts) {
		return
	}
	k := 0
	for _, p := range picks {
		best, bestSim := "", float32(-2)
		for _, s := range p.sentences {
			embedding.Normalize(vecs[k])
			if sim := embedding.Dot(query.vec, vecs[k]); sim > bestSim {
				best, bestSim = s, sim
			}
			k++
		}
		hits[p.hit].ClosestSentence = best
	}
}

// highlights runs the keyword query over the hits once more, with FTS5's
// highlight() marking the tokens it matched in the label, words and
// description columns.
func (db *DB) highlights(ctx context.Context, text string, hits []core.SchemaHit) (map[string][3]string, error) {
	out := map[string][3]string{}
	match := ftsQuery(text)
	if match == "" || len(hits) == 0 {
		return out, nil
	}
	args := []any{match}
	marks := make([]string, len(hits))
	for i, h := range hits {
		marks[i] = "?"
		args = append(args, h.ID)
	}
	hl := func(col int) string {
		return fmt.Sprintf("highlight(terms_fts, %d, char(2), char(3))", col)
	}
	rows, err := db.sql.QueryContext(ctx, `SELECT id, `+hl(1)+`, `+hl(2)+`, `+hl(3)+` FROM terms_fts
		WHERE terms_fts MATCH ? AND id IN (`+strings.Join(marks, ",")+`)`, args...)
	if err != nil {
		return nil, fmt.Errorf("matched words: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id string
		var cols [3]string
		if err := rows.Scan(&id, &cols[0], &cols[1], &cols[2]); err != nil {
			return nil, fmt.Errorf("matched words: %w", err)
		}
		out[id] = cols
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("matched words: %w", err)
	}
	return out, nil
}

// markedWords are the highlighted tokens of a column, lower case.
func markedWords(s string) []string {
	var out []string
	for {
		i := strings.Index(s, markOpen)
		if i < 0 {
			return out
		}
		s = s[i+len(markOpen):]
		j := strings.Index(s, markClose)
		if j < 0 {
			return out
		}
		for _, w := range strings.FieldsFunc(s[:j], func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
			out = append(out, strings.ToLower(w))
		}
		s = s[j+len(markClose):]
	}
}

// sentences splits a description into sentences: after . ! or ? followed
// by a space and a capital letter, digit or quote, and at blank lines.
// Spacing inside a sentence is normalised.
func sentences(s string) []string {
	var out []string
	flush := func(part string) {
		if p := strings.Join(strings.Fields(part), " "); strings.Trim(p, markOpen+markClose) != "" {
			out = append(out, p)
		}
	}
	start := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\n':
			if i+1 < len(s) && s[i+1] == '\n' {
				flush(s[start:i])
				start = i + 1
			}
		case '.', '!', '?':
			j := i + 1
			for j < len(s) && s[j] == markClose[0] {
				j++
			}
			if j >= len(s) || (s[j] != ' ' && s[j] != '\n') {
				continue
			}
			k := j
			for k < len(s) && (s[k] == ' ' || s[k] == '\n' || s[k] == markOpen[0]) {
				k++
			}
			if k >= len(s) {
				continue
			}
			r, _ := utf8.DecodeRuneInString(s[k:])
			if unicode.IsUpper(r) || unicode.IsDigit(r) || r == '"' || r == '\'' || r == '[' {
				flush(s[start:j])
				start = j
			}
		}
	}
	flush(s[start:])
	return out
}

// parentLabel is a type's first supertype or a property's first domain
// type, by label.
func (db *DB) parentLabel(ctx context.Context, id, kind string) (string, error) {
	q := `SELECT t.label FROM parents p JOIN terms t ON t.id = p.parent WHERE p.child = ?
		ORDER BY t.label COLLATE NOCASE, t.id LIMIT 1`
	if kind == schemaorg.KindProperty {
		q = `SELECT t.label FROM domains d JOIN terms t ON t.id = d.type WHERE d.property = ?
			ORDER BY t.label COLLATE NOCASE, t.id LIMIT 1`
	}
	var label string
	err := db.sql.QueryRowContext(ctx, q, id).Scan(&label)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read the parent of %s: %w", id, err)
	}
	return label, nil
}
