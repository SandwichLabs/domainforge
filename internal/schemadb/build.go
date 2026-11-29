//go:build !js

package schemadb

import (
	"context"
	"database/sql"
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite" // registers the pure-Go "sqlite" driver

	"github.com/SandwichLabs/domainforge/internal/embedding"
	"github.com/SandwichLabs/domainforge/internal/schemaorg"
)

// FormatVersion is the database schema version. A breaking change to the
// tables bumps it and publishes under a new bucket prefix (v2/), so older
// CLIs keep working.
const FormatVersion = 1

// Meta keys.
const (
	MetaFormat         = "format_version"
	MetaSchemaOrg      = "schemaorg_version"
	MetaModelID        = "model_id"
	MetaModelSHA256    = "model_sha256"
	MetaModelURL       = "model_url"
	MetaModelBytes     = "model_bytes"
	MetaDims           = "dims"
	MetaQueryFormat    = "query_format"
	MetaDocumentFormat = "document_format"
	MetaBuiltAt        = "built_at"
	MetaLicence        = "licence"
	MetaAttribution    = "attribution"
	MetaTerms          = "terms"
)

const schemaSQL = `
CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL);
CREATE TABLE terms (
	id            TEXT PRIMARY KEY,
	kind          TEXT NOT NULL,
	label         TEXT NOT NULL,
	comment       TEXT NOT NULL,
	section       TEXT NOT NULL,
	superseded_by TEXT NOT NULL,
	vector        BLOB
);
CREATE TABLE parents (child TEXT NOT NULL, parent TEXT NOT NULL, PRIMARY KEY (child, parent));
CREATE INDEX parents_by_parent ON parents (parent);
CREATE TABLE domains (property TEXT NOT NULL, type TEXT NOT NULL, PRIMARY KEY (property, type));
CREATE INDEX domains_by_type ON domains (type);
CREATE TABLE ranges (property TEXT NOT NULL, type TEXT NOT NULL, PRIMARY KEY (property, type));
CREATE VIRTUAL TABLE terms_fts USING fts5 (id UNINDEXED, label, words, comment, tokenize = 'porter unicode61');
`

// BuildInfo is what the builder records in the meta table besides the terms.
type BuildInfo struct {
	SchemaOrgVersion string
	ModelURL         string // where clients download the model; empty when Embedder is nil
	ModelBytes       int64
	BuiltAt          time.Time
	// Progress, if set, is called after each embedding batch.
	Progress func(done, total int)
}

// embedBatch is how many terms are embedded per call.
const embedBatch = 32

// maxEmbedComment caps the description embedded per term; the full text is
// still stored and keyword-indexed.
const maxEmbedComment = 1200

// Build writes a new database at path from a parsed vocabulary. With a nil
// Embedder the database is keyword-only (dims 0). path must not exist.
func Build(ctx context.Context, path string, v *schemaorg.Vocab, emb embedding.Embedder, info BuildInfo) error {
	if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("build %s: file exists", path)
	}
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		return fmt.Errorf("create %s: %w", path, err)
	}
	defer func() { _ = db.Close() }()
	db.SetMaxOpenConns(1)

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, schemaSQL); err != nil {
		return fmt.Errorf("create tables: %w", err)
	}
	if err := insertTerms(ctx, tx, v); err != nil {
		return err
	}
	meta := map[string]string{
		MetaFormat:         strconv.Itoa(FormatVersion),
		MetaSchemaOrg:      info.SchemaOrgVersion,
		MetaQueryFormat:    embedding.QueryFormat,
		MetaDocumentFormat: embedding.DocumentFormat,
		MetaBuiltAt:        info.BuiltAt.UTC().Format(time.RFC3339),
		MetaLicence:        schemaorg.Licence,
		MetaAttribution:    schemaorg.Attribution,
		MetaTerms:          strconv.Itoa(len(v.Terms)),
		MetaDims:           "0",
	}
	if emb != nil {
		if err := embedTerms(ctx, tx, v, emb, info.Progress); err != nil {
			return err
		}
		m := emb.Model()
		meta[MetaModelID], meta[MetaModelSHA256], meta[MetaDims] = m.ID, m.SHA256, strconv.Itoa(m.Dims)
		meta[MetaModelURL], meta[MetaModelBytes] = info.ModelURL, strconv.FormatInt(info.ModelBytes, 10)
	}
	for k, val := range meta {
		if _, err := tx.ExecContext(ctx, `INSERT INTO meta (key, value) VALUES (?, ?)`, k, val); err != nil {
			return fmt.Errorf("write meta: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO terms_fts (terms_fts) VALUES ('optimize'); VACUUM;`); err != nil {
		return fmt.Errorf("optimize: %w", err)
	}
	return nil
}

func insertTerms(ctx context.Context, tx *sql.Tx, v *schemaorg.Vocab) error {
	for _, t := range v.Terms {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO terms (id, kind, label, comment, section, superseded_by) VALUES (?, ?, ?, ?, ?, ?)`,
			t.ID, t.Kind, t.Label, t.Comment, t.Section, t.SupersededBy); err != nil {
			return fmt.Errorf("insert %s: %w", t.ID, err)
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO terms_fts (id, label, words, comment) VALUES (?, ?, ?, ?)`,
			t.ID, t.Label, SplitWords(t.Label), t.Comment); err != nil {
			return fmt.Errorf("index %s: %w", t.ID, err)
		}
		for table, ids := range map[string][]string{"parents": t.Parents, "domains": t.Domain, "ranges": t.Range} {
			for _, id := range ids {
				q := map[string]string{
					"parents": `INSERT INTO parents (child, parent) VALUES (?, ?)`,
					"domains": `INSERT INTO domains (property, type) VALUES (?, ?)`,
					"ranges":  `INSERT INTO ranges (property, type) VALUES (?, ?)`,
				}[table]
				if _, err := tx.ExecContext(ctx, q, t.ID, id); err != nil {
					return fmt.Errorf("insert %s %s: %w", table, t.ID, err)
				}
			}
		}
	}
	return nil
}

func embedTerms(ctx context.Context, tx *sql.Tx, v *schemaorg.Vocab, emb embedding.Embedder, progress func(int, int)) error {
	dims := emb.Model().Dims
	for start := 0; start < len(v.Terms); start += embedBatch {
		batch := v.Terms[start:min(start+embedBatch, len(v.Terms))]
		texts := make([]string, len(batch))
		for i, t := range batch {
			texts[i] = DocumentText(t.Label, t.Comment)
		}
		vecs, err := emb.Embed(ctx, texts)
		if err != nil {
			return fmt.Errorf("embed terms %d-%d: %w", start, start+len(batch), err)
		}
		for i, vec := range vecs {
			if len(vec) != dims {
				return fmt.Errorf("embed %s: got %d dimensions, want %d", batch[i].ID, len(vec), dims)
			}
			embedding.Normalize(vec)
			if _, err := tx.ExecContext(ctx, `UPDATE terms SET vector = ? WHERE id = ?`, encodeVector(vec), batch[i].ID); err != nil {
				return fmt.Errorf("store vector %s: %w", batch[i].ID, err)
			}
		}
		if progress != nil {
			progress(start+len(batch), len(v.Terms))
		}
	}
	return nil
}

// DocumentText is the text embedded for a term: the label split into words
// as the title, and the description truncated to maxEmbedComment runes.
func DocumentText(label, comment string) string {
	if r := []rune(comment); len(r) > maxEmbedComment {
		comment = string(r[:maxEmbedComment])
	}
	return embedding.Document(SplitWords(label), comment)
}

var camel = regexp.MustCompile(`([a-z0-9])([A-Z])|([A-Z])([A-Z][a-z])`)

// SplitWords turns a camel-case label into words: "orderedItem" becomes
// "ordered Item", "GeoJSONShape" becomes "Geo JSON Shape".
func SplitWords(label string) string {
	return strings.TrimSpace(camel.ReplaceAllString(label, "$1$3 $2$4"))
}

func encodeVector(v []float32) []byte {
	b := make([]byte, 4*len(v))
	for i, x := range v {
		binary.LittleEndian.PutUint32(b[4*i:], math.Float32bits(x))
	}
	return b
}

func decodeVector(b []byte) []float32 {
	v := make([]float32, len(b)/4)
	for i := range v {
		v[i] = math.Float32frombits(binary.LittleEndian.Uint32(b[4*i:]))
	}
	return v
}
