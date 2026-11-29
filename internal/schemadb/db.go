//go:build !js

package schemadb

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/embedding"
)

// EmbedderFunc builds the query embedder for a database's model. It is
// called on the first semantic search, and again after the embedder fails.
// Return a *contract.Error (exit 4) when no embedder is available.
type EmbedderFunc func(ctx context.Context, want embedding.Model) (embedding.Embedder, error)

// Options configure Open.
type Options struct {
	// Embedder builds the query embedder; nil means keyword-only.
	Embedder EmbedderFunc
}

// DB is an open, read-only schema.org database. It implements core.SchemaDB.
type DB struct {
	sql  *sql.DB
	meta map[string]string
	opts Options

	vecMu sync.Mutex
	vecs  []idVec // nil until loaded

	embMu    sync.Mutex
	emb      embedding.Embedder
	parity   float32
	embErr   error     // the last failure to load the embedder
	embErrAt time.Time // when; reused for failureTTL
}

type idVec struct {
	id, kind, section string
	vec               []float32
}

var _ core.SchemaDB = (*DB)(nil)

// Open opens a database file read-only and checks its format version.
func Open(path string, opts Options) (*DB, error) {
	dsn := "file:" + (&url.URL{Path: path}).EscapedPath() + "?mode=ro&immutable=1"
	sdb, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	db := &DB{sql: sdb, opts: opts, meta: map[string]string{}}
	rows, err := sdb.Query(`SELECT key, value FROM meta`)
	if err != nil {
		_ = sdb.Close()
		return nil, fmt.Errorf("open %s: read meta: %w", path, err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			_ = sdb.Close()
			return nil, fmt.Errorf("open %s: read meta: %w", path, err)
		}
		db.meta[k] = v
	}
	if err := rows.Err(); err != nil {
		_ = sdb.Close()
		return nil, fmt.Errorf("open %s: read meta: %w", path, err)
	}
	if got := db.meta[MetaFormat]; got != strconv.Itoa(FormatVersion) {
		_ = sdb.Close()
		return nil, fmt.Errorf("open %s: database format %q, this build reads %d", path, got, FormatVersion)
	}
	return db, nil
}

// Meta returns a meta table value.
func (db *DB) Meta(key string) string { return db.meta[key] }

// Model is the embedding model the database's vectors were built with; Dims
// is 0 for a keyword-only database.
func (db *DB) Model() embedding.Model {
	dims, _ := strconv.Atoi(db.meta[MetaDims])
	return embedding.Model{ID: db.meta[MetaModelID], SHA256: db.meta[MetaModelSHA256], Dims: dims}
}

// Close closes the database and unloads the query embedder, if loaded.
func (db *DB) Close() error {
	db.embMu.Lock()
	defer db.embMu.Unlock()
	var errs []error
	if db.emb != nil {
		errs = append(errs, db.emb.Close())
	}
	errs = append(errs, db.sql.Close())
	return errors.Join(errs...)
}

// rrfK is the reciprocal rank fusion constant from Cormack et al. (2009).
const rrfK = 60

// CodeEmbedUnavailable is semantic search with no embedding server to
// reach (exit 4); assets emits it too.
const CodeEmbedUnavailable = "embed.unavailable"

// Search implements core.SchemaDB.
func (db *DB) Search(ctx context.Context, q core.SearchQuery) (core.SearchResult, error) {
	pool := max(q.Limit*3, 50)
	res := core.SearchResult{Mode: q.Mode, Version: db.meta[MetaSchemaOrg]}
	f, err := db.filterFor(ctx, q)
	if err != nil {
		return res, err
	}
	lists := map[string][]string{}
	wide := map[string][]string{} // the same searches with pending terms kept

	var query *queryVec
	if q.Mode != core.ModeKeyword {
		ids, all, qv, err := db.semantic(ctx, q.Text, pool, f)
		switch {
		case err == nil:
			lists[signalSemantic], wide[signalSemantic], query = ids, all, qv
		case q.Mode == core.ModeSemantic:
			return res, err
		default:
			res.Mode = core.ModeKeyword
			res.Problems = append(res.Problems, contract.Problem{
				Code: core.CodeSemanticDisabled, Severity: contract.SeverityWarning,
				Message: "semantic search is off, showing keyword results: " + problemText(err),
				Hint:    problemHint(err),
			})
		}
	}
	if q.Mode != core.ModeSemantic {
		ids, err := db.keyword(ctx, q.Text, pool, f)
		if err != nil {
			return res, err
		}
		lists[signalKeyword], wide[signalKeyword] = ids, ids
		if !f.pending {
			wf := f
			wf.pending = true
			if wide[signalKeyword], err = db.keyword(ctx, q.Text, pool, wf); err != nil {
				return res, err
			}
		}
	}

	hits, total := fuse(lists, q.Limit)
	hits, total, err = db.pinExact(ctx, q, f, hits, total)
	if err != nil {
		return res, err
	}
	if !f.pending {
		p, err := db.pendingHidden(ctx, q, f, wide)
		if err != nil {
			return res, err
		}
		res.Problems = append(res.Problems, p...)
	}
	if err := db.explain(ctx, q, hits, query); err != nil {
		return res, err
	}
	res.Hits, res.Total = hits, total
	return res, nil
}

// pendingHidden counts the pending terms the filter took out of the top
// results: those the same searches, pending terms kept, put in the first
// limit, and an exact pending label.
func (db *DB) pendingHidden(ctx context.Context, q core.SearchQuery, f filter, wide map[string][]string) ([]contract.Problem, error) {
	wf := f
	wf.pending = true
	top, _ := fuse(wide, q.Limit)
	ids := make([]string, 0, len(top)+1)
	for _, h := range top {
		ids = append(ids, h.ID)
	}
	exact, err := db.exact(ctx, strings.ToLower(strings.Join(strings.Fields(q.Text), "")), wf)
	if err != nil {
		return nil, err
	}
	for _, id := range exact {
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	args := make([]any, len(ids))
	marks := make([]string, len(ids))
	for i, id := range ids {
		args[i], marks[i] = id, "?"
	}
	rows, err := db.sql.QueryContext(ctx, `SELECT id FROM terms WHERE section = 'pending' AND id IN (`+strings.Join(marks, ",")+`) ORDER BY id`, args...)
	if err != nil {
		return nil, fmt.Errorf("count pending terms: %w", err)
	}
	hidden, err := scanIDs(rows)
	if err != nil || len(hidden) == 0 {
		return nil, err
	}
	msg := fmt.Sprintf("%d pending term%s (proposals not yet in schema.org's core) would rank here but are left out", len(hidden), map[bool]string{true: "", false: "s"}[len(hidden) == 1])
	if len(hidden) <= 3 {
		msg += ": " + strings.Join(hidden, ", ")
	}
	return []contract.Problem{{
		Code: core.CodePendingHidden, Severity: contract.SeverityInfo, Message: msg,
		Hint: "domainforge schema search " + strconv.Quote(q.Text) + " --pending",
	}}, nil
}

// pinExact puts a term whose label is the query (ignoring case and spaces:
// "postal address" is PostalAddress) first, with score 1 and signal exact.
func (db *DB) pinExact(ctx context.Context, q core.SearchQuery, f filter, hits []core.SchemaHit, total int) ([]core.SchemaHit, int, error) {
	key := strings.ToLower(strings.Join(strings.Fields(q.Text), ""))
	exact, err := db.exact(ctx, key, f)
	if err != nil {
		return nil, 0, err
	}
	if len(exact) == 0 {
		return hits, total, nil
	}
	out := make([]core.SchemaHit, 0, q.Limit)
	for _, id := range exact {
		h := core.SchemaHit{ID: id, Score: 1, Signals: []string{signalExact}}
		if i := slices.IndexFunc(hits, func(x core.SchemaHit) bool { return x.ID == id }); i >= 0 {
			h.Signals = append(h.Signals, hits[i].Signals...)
			h.KeywordRank, h.SemanticRank = hits[i].KeywordRank, hits[i].SemanticRank
		} else {
			total++
		}
		out = append(out, h)
	}
	for _, h := range hits {
		if !slices.Contains(exact, h.ID) {
			out = append(out, h)
		}
	}
	return out[:min(q.Limit, len(out))], total, nil
}

func (db *DB) exact(ctx context.Context, key string, f filter) ([]string, error) {
	cond, args := f.sql()
	rows, err := db.sql.QueryContext(ctx,
		`SELECT t.id FROM terms t WHERE lower(t.label) = ? AND `+cond+` ORDER BY t.id`, append([]any{key}, args...)...)
	if err != nil {
		return nil, fmt.Errorf("exact match: %w", err)
	}
	return scanIDs(rows)
}

const (
	signalExact    = "exact"
	signalKeyword  = "keyword"
	signalSemantic = "semantic"
)

// fusionWeight weights each signal in rank fusion. On the ten queries in
// eval_test.go, semantic alone scored 8/10, an even fusion 6/10, and this
// weighting 8/10 (9/10 with the exact-label rule): keyword search mostly
// breaks ties. Retune with the plan's labelled test set.
var fusionWeight = map[string]float64{signalKeyword: 0.1, signalSemantic: 1}

func (db *DB) keyword(ctx context.Context, text string, limit int, f filter) ([]string, error) {
	match := ftsQuery(text)
	if match == "" {
		return nil, nil
	}
	cond, args := f.sql()
	args = append(append([]any{match}, args...), limit)
	rows, err := db.sql.QueryContext(ctx, `
		SELECT f.id FROM terms_fts f JOIN terms t ON t.id = f.id
		WHERE terms_fts MATCH ? AND `+cond+`
		ORDER BY bm25(terms_fts, 0.0, 10.0, 5.0, 1.0) LIMIT ?`, args...)
	if err != nil {
		return nil, fmt.Errorf("keyword search: %w", err)
	}
	return scanIDs(rows)
}

// ftsQuery ORs the query's words, minus stopwords, each quoted so FTS5
// syntax in user input is inert.
func ftsQuery(text string) string {
	var terms []string
	for _, w := range strings.FieldsFunc(text, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		if !stopwords[strings.ToLower(w)] {
			terms = append(terms, `"`+w+`"`)
		}
	}
	return strings.Join(terms, " OR ")
}

// stopwords are dropped from keyword queries: matching "the" or "for" in a
// description says nothing about relevance.
var stopwords = func() map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(`a an and are as at be by can do does for from has have how i in into
		is it its of on or our that the their them they this to us was we what when where which who why will with you your`) {
		m[w] = true
	}
	return m
}()

// queryVec is a semantic search's query vector and the embedder that made
// it, for scoring description sentences against the query.
type queryVec struct {
	emb embedding.Embedder
	vec []float32
}

// semantic ranks the stored vectors against the query: the filter's top
// limit, and the top limit with pending terms kept (for pendingHidden).
func (db *DB) semantic(ctx context.Context, text string, limit int, f filter) ([]string, []string, *queryVec, error) {
	want := db.Model()
	if want.Dims == 0 {
		return nil, nil, nil, contract.Fail(contract.ExitUnavailable, CodeEmbedUnavailable,
			"this database was built without vectors", "domainforge db pull")
	}
	emb, err := db.embedder(ctx, want)
	if err != nil {
		return nil, nil, nil, err
	}
	vecs, err := db.vectors(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	qv, err := emb.Embed(ctx, []string{embedding.Query(text)})
	if err != nil {
		// The server may have restarted with another model: drop it, so the
		// next search runs the parity check again.
		db.dropEmbedder(emb)
		return nil, nil, nil, embedFailed(ctx, err)
	}
	if len(qv) != 1 || len(qv[0]) != want.Dims {
		return nil, nil, nil, fmt.Errorf("embed query: got a vector of the wrong size")
	}
	embedding.Normalize(qv[0])
	type scored struct {
		id    string
		score float32
	}
	wf := f
	wf.pending = true
	all := make([]scored, 0, len(vecs))
	pending := map[string]bool{}
	for _, v := range vecs {
		if wf.allows(v) {
			all = append(all, scored{v.id, embedding.Dot(qv[0], v.vec)})
			pending[v.id] = v.section == "pending"
		}
	}
	slices.SortFunc(all, func(a, b scored) int {
		return cmp.Or(cmp.Compare(b.score, a.score), strings.Compare(a.id, b.id))
	})
	ids, wide := make([]string, 0, limit), make([]string, 0, limit)
	for _, s := range all {
		if len(wide) < limit {
			wide = append(wide, s.id)
		}
		if len(ids) < limit && (f.pending || !pending[s.id]) {
			ids = append(ids, s.id)
		}
		if len(ids) == limit && len(wide) == limit {
			break
		}
	}
	return ids, wide, &queryVec{emb: emb, vec: qv[0]}, nil
}

// failureTTL is how long a failure to load the embedder is reused, so a
// down or hung server costs one timeout per window, not one per search.
const failureTTL = 30 * time.Second

// dropEmbedder forgets emb if it is still the cached embedder.
func (db *DB) dropEmbedder(emb embedding.Embedder) {
	db.embMu.Lock()
	defer db.embMu.Unlock()
	if db.emb == emb {
		_ = db.emb.Close()
		db.emb, db.parity = nil, 0
	}
}

// ParityMin is the cosine similarity an embedder's vector for a stored term
// must reach before its query vectors are trusted. The same model at another
// quantization scores above 0.98; a different model scores far lower.
const ParityMin = 0.95

// embedder builds the query embedder on first use and checks it matches the
// database: same prompts, same model ID and dimensions, and vectors that
// agree with a stored one. Only success is cached, so a server started or a
// model pulled mid-session is picked up on the next search.
func (db *DB) embedder(ctx context.Context, want embedding.Model) (embedding.Embedder, error) {
	db.embMu.Lock()
	defer db.embMu.Unlock()
	if db.emb != nil {
		return db.emb, nil
	}
	if db.embErr != nil && time.Since(db.embErrAt) < failureTTL {
		return nil, db.embErr
	}
	emb, err := db.loadEmbedder(ctx, want)
	if err != nil {
		return nil, err
	}
	db.embErr = nil
	return emb, nil
}

func (db *DB) loadEmbedder(ctx context.Context, want embedding.Model) (embedding.Embedder, error) {
	if db.opts.Embedder == nil {
		return nil, contract.Fail(contract.ExitUnavailable, CodeEmbedUnavailable,
			"no embedding provider is configured (embed.provider is none)", "")
	}
	if q, d := db.meta[MetaQueryFormat], db.meta[MetaDocumentFormat]; q != embedding.QueryFormat || d != embedding.DocumentFormat {
		return nil, contract.Fail(contract.ExitUnavailable, "embed.model_mismatch",
			fmt.Sprintf("the database was embedded with prompts %q / %q, this build uses %q / %q",
				q, d, embedding.QueryFormat, embedding.DocumentFormat),
			"domainforge db pull")
	}
	emb, err := db.opts.Embedder(ctx, want)
	if err != nil {
		return nil, err
	}
	got := emb.Model()
	if got.ID != want.ID || got.Dims != want.Dims || (got.SHA256 != "" && want.SHA256 != "" && got.SHA256 != want.SHA256) {
		_ = emb.Close()
		return nil, contract.Fail(contract.ExitUnavailable, "embed.model_mismatch",
			fmt.Sprintf("the database was built with %s (%d dimensions) but the embedder is %s (%d dimensions)",
				want.ID, want.Dims, got.ID, got.Dims),
			"")
	}
	sim, err := db.checkParity(ctx, emb)
	if err != nil {
		_ = emb.Close()
		// Only the server check is remembered: it is the step that can
		// cost a timeout. Failures before it are cheap and retried.
		if ctx.Err() == nil {
			db.embErr, db.embErrAt = err, time.Now()
		}
		return nil, err
	}
	db.emb, db.parity = emb, sim
	return emb, nil
}

// checkParity embeds a few stored terms' document texts (the first by ID,
// the longest description, and one from the middle) and compares them with
// the stored vectors. A server running another model, pooling or truncation
// fails here instead of returning plausible but wrong rankings. It returns
// the lowest similarity.
func (db *DB) checkParity(ctx context.Context, emb embedding.Embedder) (float32, error) {
	rows, err := db.sql.QueryContext(ctx, `
		SELECT id, label, comment, vector FROM terms WHERE id IN (
			SELECT id FROM (SELECT id FROM terms WHERE vector IS NOT NULL ORDER BY id LIMIT 1)
			UNION SELECT id FROM (SELECT id FROM terms WHERE vector IS NOT NULL ORDER BY length(comment) DESC, id LIMIT 1)
			UNION SELECT id FROM (SELECT id FROM terms WHERE vector IS NOT NULL ORDER BY id
				LIMIT 1 OFFSET (SELECT count(*) / 2 FROM terms WHERE vector IS NOT NULL)))
		ORDER BY id`)
	if err != nil {
		return 0, fmt.Errorf("read stored vectors: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var ids, texts []string
	var stored [][]float32
	for rows.Next() {
		var id, label, comment string
		var b []byte
		if err := rows.Scan(&id, &label, &comment, &b); err != nil {
			return 0, fmt.Errorf("read stored vectors: %w", err)
		}
		ids, texts, stored = append(ids, id), append(texts, DocumentText(label, comment)), append(stored, decodeVector(b))
	}
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("read stored vectors: %w", err)
	}
	if len(texts) == 0 {
		return 0, fmt.Errorf("the database has no stored vectors")
	}
	vecs, err := emb.Embed(ctx, texts)
	if err != nil {
		return 0, embedFailed(ctx, err)
	}
	if len(vecs) != len(texts) {
		return 0, fmt.Errorf("parity check: got %d vectors for %d texts", len(vecs), len(texts))
	}
	low, lowID := float32(2), ""
	for i, v := range vecs {
		embedding.Normalize(v)
		if sim := embedding.Dot(v, stored[i]); sim < low {
			low, lowID = sim, ids[i]
		}
	}
	if low < ParityMin {
		return low, contract.Fail(contract.ExitUnavailable, "embed.model_mismatch",
			fmt.Sprintf("the embedding server's vectors do not match this database (similarity %.2f for %s, want %.2f or more); it must serve %s",
				low, lowID, ParityMin, db.Model().ID),
			"point embed.url at a server running the model the database was built with")
	}
	return low, nil
}

// VerifyEmbedder loads the query embedder, running the parity check if it
// has not passed yet, and returns the similarity it measured.
func (db *DB) VerifyEmbedder(ctx context.Context) (float32, error) {
	want := db.Model()
	if want.Dims == 0 {
		return 0, contract.Fail(contract.ExitUnavailable, CodeEmbedUnavailable,
			"this database was built without vectors", "")
	}
	if _, err := db.embedder(ctx, want); err != nil {
		return 0, err
	}
	db.embMu.Lock()
	defer db.embMu.Unlock()
	return db.parity, nil
}

// embedFailed turns an embedder error into exit 4, so hybrid search falls
// back to keyword results instead of failing. Cancellation passes through.
func embedFailed(ctx context.Context, err error) error {
	if ctx.Err() != nil || contract.ExitCode(err) != contract.ExitInternal {
		return err
	}
	return contract.Fail(contract.ExitUnavailable, CodeEmbedUnavailable,
		"the embedding server failed: "+err.Error(),
		"start the embedding server, or check embed.url (domainforge embed status)")
}

func (db *DB) vectors(ctx context.Context) ([]idVec, error) {
	db.vecMu.Lock()
	defer db.vecMu.Unlock()
	if db.vecs != nil {
		return db.vecs, nil
	}
	// Only success is cached: a cancelled first load must not poison the
	// session.
	rows, err := db.sql.QueryContext(ctx,
		`SELECT id, kind, section, vector FROM terms WHERE vector IS NOT NULL AND superseded_by = '' ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("load vectors: %w", err)
	}
	defer func() { _ = rows.Close() }()
	vecs := []idVec{}
	for rows.Next() {
		var v idVec
		var b []byte
		if err := rows.Scan(&v.id, &v.kind, &v.section, &b); err != nil {
			return nil, fmt.Errorf("load vectors: %w", err)
		}
		v.vec = decodeVector(b)
		vecs = append(vecs, v)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("load vectors: %w", err)
	}
	db.vecs = vecs
	return vecs, nil
}

// fuse merges ranked lists with reciprocal rank fusion, keeping each
// list's rank. Scores are in (0, 1], rounded to three places; total is the
// number of distinct terms the lists hold.
func fuse(lists map[string][]string, limit int) ([]core.SchemaHit, int) {
	scores := map[string]float64{}
	signals := map[string][]string{}
	ranks := map[string][2]int{}
	// Scale so 1.0 means ranked first by every search that ran.
	var best float64
	for signal := range lists {
		best += fusionWeight[signal] / (rrfK + 1)
	}
	for li, signal := range []string{signalKeyword, signalSemantic} {
		for rank, id := range lists[signal] {
			scores[id] += fusionWeight[signal] / float64(rrfK+rank+1) / best
			signals[id] = append(signals[id], signal)
			r := ranks[id]
			r[li] = rank + 1
			ranks[id] = r
		}
	}
	ids := make([]string, 0, len(scores))
	for id := range scores {
		ids = append(ids, id)
	}
	slices.SortFunc(ids, func(a, b string) int {
		return cmp.Or(cmp.Compare(scores[b], scores[a]), strings.Compare(a, b))
	})
	total := len(ids)
	ids = ids[:min(limit, len(ids))]
	hits := make([]core.SchemaHit, 0, len(ids))
	for _, id := range ids {
		hits = append(hits, core.SchemaHit{
			ID:          id,
			Score:       math.Round(scores[id]*1e3) / 1e3,
			Signals:     signals[id],
			KeywordRank: ranks[id][0], SemanticRank: ranks[id][1],
		})
	}
	return hits, total
}

func (db *DB) ref(ctx context.Context, id string) (core.TermRef, error) {
	r := core.TermRef{ID: id}
	err := db.sql.QueryRowContext(ctx, `SELECT kind, label FROM terms WHERE id = ?`, id).Scan(&r.Kind, &r.Label)
	if errors.Is(err, sql.ErrNoRows) {
		return r, core.TermNotFound(id)
	}
	if err != nil {
		return r, fmt.Errorf("read %s: %w", id, err)
	}
	return r, nil
}

// refs reads the terms a query returns as (id) rows, sorted by label.
func (db *DB) refs(ctx context.Context, query string, args ...any) ([]core.TermRef, error) {
	rows, err := db.sql.QueryContext(ctx, `
		SELECT t.id, t.kind, t.label FROM terms t WHERE t.id IN (`+query+`)
		ORDER BY t.label COLLATE NOCASE, t.id`, args...)
	if err != nil {
		return nil, fmt.Errorf("read terms: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := []core.TermRef{}
	for rows.Next() {
		var r core.TermRef
		if err := rows.Scan(&r.ID, &r.Kind, &r.Label); err != nil {
			return nil, fmt.Errorf("read terms: %w", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read terms: %w", err)
	}
	return out, nil
}

func scanIDs(rows *sql.Rows) ([]string, error) {
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("read ids: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read ids: %w", err)
	}
	return ids, nil
}

func problemText(err error) string {
	if ps := contract.ProblemsOf(err); len(ps) > 0 {
		return ps[0].Message
	}
	return err.Error()
}

func problemHint(err error) string {
	if ps := contract.ProblemsOf(err); len(ps) > 0 {
		return ps[0].Hint
	}
	return ""
}
