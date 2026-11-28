//go:build !js

package assets

import (
	"context"
	"errors"
	"sync"

	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/schemadb"
)

// SchemaDB returns the active database as a core.SchemaDB that opens on
// first use. With db.auto_pull and a db.url it installs the latest database
// first; otherwise a missing database is exit 4 with the db pull hint.
func (m *Manager) SchemaDB() core.SchemaDB { return &lazyDB{m: m} }

type lazyDB struct {
	m   *Manager
	mu  sync.Mutex
	db  *schemadb.DB
	gen uint64 // m.pulls when db was opened
}

// get opens the database on first use. Only success is cached: in an MCP
// session an agent that hits db.unavailable can run db_pull and retry. A
// pull after the open makes the handle stale, so the next call reopens the
// newest database.
func (l *lazyDB) get(ctx context.Context) (*schemadb.DB, error) { return l.getOr(ctx, true) }

// getOr is get; with pull false a missing database is exit 4 at once,
// whatever db.auto_pull says.
func (l *lazyDB) getOr(ctx context.Context, pull bool) (*schemadb.DB, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	gen := l.m.pulls.Load()
	if l.db != nil {
		if l.gen == gen {
			return l.db, nil
		}
		_ = l.db.Close()
		l.db = nil
	}
	db, err := l.open(ctx, pull)
	if err != nil {
		return nil, err
	}
	l.db, l.gen = db, gen
	return db, nil
}

func (l *lazyDB) open(ctx context.Context, pull bool) (*schemadb.DB, error) {
	inst, err := l.m.installed()
	if err != nil {
		return nil, err
	}
	if len(inst) == 0 {
		cfg := l.m.cfg
		if !pull || !cfg.DB.AutoPull || cfg.DB.URL == "" || cfg.Offline {
			return nil, schemadb.NotInstalled(cfg.DB.URL).Err()
		}
		if _, err := l.m.DBPull(ctx, core.DBPullQuery{}); err != nil {
			return nil, err
		}
		if inst, err = l.m.installed(); err != nil {
			return nil, err
		}
		if len(inst) == 0 {
			return nil, errors.New("database pull reported success but installed nothing")
		}
	}
	opts := schemadb.Options{}
	if l.m.cfg.Embed.Provider != "none" {
		opts.Embedder = l.m.embedder
	}
	return schemadb.Open(inst[0].Path, opts)
}

func (l *lazyDB) Search(ctx context.Context, q core.SearchQuery) (core.SearchResult, error) {
	db, err := l.get(ctx)
	if err != nil {
		return core.SearchResult{}, err
	}
	return db.Search(ctx, q)
}

func (l *lazyDB) Show(ctx context.Context, id string) (core.SchemaTerm, error) {
	db, err := l.get(ctx)
	if err != nil {
		return core.SchemaTerm{}, err
	}
	return db.Show(ctx, id)
}

// Lookup implements core.SchemaDB. It never pulls a database: schema
// checks in validate and apply must not reach the network.
func (l *lazyDB) Lookup(ctx context.Context, ids []string) (core.TermSet, error) {
	db, err := l.getOr(ctx, false)
	if err != nil {
		return core.TermSet{}, err
	}
	return db.Lookup(ctx, ids)
}

func (l *lazyDB) Tree(ctx context.Context, q core.TreeQuery) (core.SchemaTreeOut, error) {
	db, err := l.get(ctx)
	if err != nil {
		return core.SchemaTreeOut{}, err
	}
	return db.Tree(ctx, q)
}

// MatchProperties implements core.PropertyMatcher. Like Search it may
// install the database first (db.auto_pull).
func (l *lazyDB) MatchProperties(ctx context.Context, q core.PropertyQuery) (core.PropertyMatches, error) {
	db, err := l.get(ctx)
	if err != nil {
		return core.PropertyMatches{}, err
	}
	return db.MatchProperties(ctx, q)
}

// Close closes the database and unloads the model, if they were opened.
func (l *lazyDB) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.db == nil {
		return nil
	}
	err := l.db.Close()
	l.db = nil
	return err
}
