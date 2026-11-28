//go:build !js

package tui

import (
	"context"
	"os"
	"sync/atomic"
	"testing"

	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/goldentest"
	"github.com/SandwichLabs/domainforge/internal/schemadb"
	"github.com/SandwichLabs/domainforge/internal/schemadb/schemadbtest"
)

// Schema fixtures: the checkout subset of the real schema.org 30.1
// vocabulary, built with the fake embedder at 1024 dimensions (at 64 its
// word collisions rank noise), as CLAUDE.md asks.

// countingDB is the fixture database, counting searches.
type countingDB struct {
	*schemadb.DB
	searches atomic.Int32
	reads    atomic.Int32  // show, tree and property matches
	gate     chan struct{} // when set, Search waits for it: a slow embeddings server
}

func (c *countingDB) MatchProperties(ctx context.Context, q core.PropertyQuery) (core.PropertyMatches, error) {
	c.reads.Add(1)
	return c.DB.MatchProperties(ctx, q)
}

func (c *countingDB) Show(ctx context.Context, id string) (core.SchemaTerm, error) {
	c.reads.Add(1)
	return c.DB.Show(ctx, id)
}

func (c *countingDB) Tree(ctx context.Context, q core.TreeQuery) (core.SchemaTreeOut, error) {
	c.reads.Add(1)
	return c.DB.Tree(ctx, q)
}

func (c *countingDB) Search(ctx context.Context, q core.SearchQuery) (core.SearchResult, error) {
	c.searches.Add(1)
	if c.gate != nil {
		<-c.gate
	}
	return c.DB.Search(ctx, q)
}

// Fixture kinds.
const (
	dbNone    = iota // knownTerms, as the Domain tests use
	dbHybrid         // fixture database with the fake embedder
	dbKeyword        // fixture database with no embedder: semantic off
	dbAbsent         // db status reports no database installed
)

// checkout is the fixture database, built once per test binary (it is
// read-only, so every test opens the same file); TestMain removes it.
var checkout schemadbtest.Checkout

// tempDirs are other directories built once per test binary (the smoke
// test's binary); TestMain removes them too.
var tempDirs []string

func TestMain(m *testing.M) {
	// testdata/smoke is the smoke test's (tag smoke): not File's.
	code := goldentest.Main(m, "testdata/golden")
	checkout.Remove()
	for _, d := range tempDirs {
		_ = os.RemoveAll(d)
	}
	os.Exit(code)
}

func fixtureDB(t *testing.T, semantic bool) *countingDB {
	t.Helper()
	return &countingDB{DB: checkout.Open(t, semantic)}
}

// fakeAssets reports the installed database, or none.
type fakeAssets struct {
	active string
	check  string
}

func (a fakeAssets) DBStatus(context.Context) (core.DBInfo, error) {
	return core.DBInfo{Active: a.active, Installed: []core.DBInstall{}}, nil
}
func (a fakeAssets) DBPull(context.Context, core.DBPullQuery) (core.DBInfo, error) {
	panic("the TUI never pulls a database")
}
func (a fakeAssets) ModelStatus(context.Context) (core.ModelInfo, error) {
	return core.ModelInfo{Check: a.check}, nil
}
func (a fakeAssets) ModelPull(context.Context) (core.ModelInfo, error) {
	panic("the TUI never pulls a model")
}

// withDB sets the schema seams for a fixture kind; it returns the database
// (nil for dbNone and dbAbsent's counting stand-in is returned too).
func withDB(t *testing.T, kind int) (opt, *countingDB) {
	switch kind {
	case dbHybrid, dbKeyword:
		db := fixtureDB(t, kind == dbHybrid)
		check := "ok"
		if kind == dbKeyword {
			check = "off: embed.url is not set"
		}
		return func(o *Options) { o.Deps.Schema, o.Deps.Assets = db, fakeAssets{active: "30.1", check: check} }, db
	case dbAbsent:
		db := fixtureDB(t, true)
		return func(o *Options) { o.Deps.Schema, o.Deps.Assets = db, fakeAssets{} }, db
	}
	return func(*Options) {}, nil
}
