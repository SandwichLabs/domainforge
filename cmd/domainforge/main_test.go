//go:build !js

package main

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/buildinfo"
	"github.com/SandwichLabs/domainforge/internal/cli"
	"github.com/SandwichLabs/domainforge/internal/config"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/embedding/embeddingtest"
	"github.com/SandwichLabs/domainforge/internal/schemadb"
	"github.com/SandwichLabs/domainforge/internal/schemaorg"
)

func miniDB(t *testing.T, version string) string {
	t.Helper()
	f, err := os.Open("../../internal/schemaorg/testdata/mini.jsonld")
	require.NoError(t, err)
	defer func() { _ = f.Close() }()
	v, err := schemaorg.Parse(f)
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), "schemaorg-"+version+".db")
	require.NoError(t, schemadb.Build(context.Background(), path, v, embeddingtest.Fake{}, schemadb.BuildInfo{
		SchemaOrgVersion: version, BuiltAt: time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC),
		ModelURL: "file:///nonexistent/model.gguf", ModelBytes: 1,
	}))
	return path
}

// The schema seam and the install seam of one environment share one
// manager: a pull through Assets (an MCP session's db_pull) reaches the
// Schema seam opened before it, without a restart.
func TestSeams_PullReachesTheOpenSchema(t *testing.T) {
	cfg := config.Config{}
	cfg.DB.Dir = filepath.Join(t.TempDir(), "db")
	cfg.Embed.Provider = "none"
	env := cli.Env{Config: cfg, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Progress: func(string, ...any) {}}
	opts := options(buildinfo.Info{Version: "test"})
	require.NotNil(t, opts.Seams)
	db, as := opts.Seams(env)
	require.NotNil(t, as)
	t.Cleanup(func() {
		if c, ok := db.(io.Closer); ok {
			_ = c.Close()
		}
	})
	ctx := context.Background()
	_, err := as.DBPull(ctx, core.DBPullQuery{From: miniDB(t, "9.0")})
	require.NoError(t, err)
	ts, err := db.Lookup(ctx, []string{"schema:Order"})
	require.NoError(t, err)
	require.Equal(t, "9.0", ts.Version)

	_, err = as.DBPull(ctx, core.DBPullQuery{From: miniDB(t, "30.1")})
	require.NoError(t, err)
	ts, err = db.Lookup(ctx, []string{"schema:Order"})
	require.NoError(t, err)
	assert.Equal(t, "30.1", ts.Version, "the open Schema seam reopened the newer database")
}
