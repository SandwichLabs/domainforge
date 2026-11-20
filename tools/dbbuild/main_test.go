//go:build !js

package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/schemadb"
)

func build(t *testing.T, o options) schemadb.Manifest {
	t.Helper()
	o.source = "../../internal/schemaorg/testdata/mini.jsonld"
	o.keywordOnly = true
	require.NoError(t, run(context.Background(), o))
	b, err := os.ReadFile(filepath.Join(o.out, "v1", schemadb.ManifestName))
	require.NoError(t, err)
	var man schemadb.Manifest
	require.NoError(t, json.Unmarshal(b, &man))
	return man
}

func TestBuildNamesDownloadByHash(t *testing.T) {
	out := t.TempDir()
	man := build(t, options{version: "30.1", out: out})
	require.Len(t, man.Databases, 1)
	rel := man.Databases[0]
	assert.Equal(t, schemadb.ReleaseName("30.1", rel.SHA256), rel.Path)
	assert.FileExists(t, filepath.Join(out, "v1", rel.Path))
	assert.NoFileExists(t, filepath.Join(out, "v1", rel.Path+".tmp"))
	assert.Equal(t, "30.1", man.Latest)
}

// A publish from a clean checkout keeps the releases already published.
func TestBuildMergesPublishedManifest(t *testing.T) {
	published := filepath.Join(t.TempDir(), "manifest.json")
	b, err := json.Marshal(schemadb.Manifest{Format: 1, Latest: "31.0", Databases: []schemadb.Release{
		{SchemaOrgVersion: "31.0", Path: "schemaorg-31.0-aaaaaaaaaaaa.db.zst", SHA256: "aa"},
		{SchemaOrgVersion: "30.1", Path: "schemaorg-30.1-bbbbbbbbbbbb.db.zst", SHA256: "bb"},
		{SchemaOrgVersion: "29.0", Path: "schemaorg-29.0-cccccccccccc.db.zst", SHA256: "cc"},
	}})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(published, b, 0o644))

	man := build(t, options{version: "30.1", out: t.TempDir(), baseManifest: published})
	assert.Equal(t, "31.0", man.Latest, "an older rebuild does not become latest")
	require.Len(t, man.Databases, 3)
	assert.Equal(t, []string{"31.0", "30.1", "29.0"}, []string{
		man.Databases[0].SchemaOrgVersion, man.Databases[1].SchemaOrgVersion, man.Databases[2].SchemaOrgVersion,
	})
	assert.NotEqual(t, "bb", man.Databases[1].SHA256, "the rebuilt 30.1 replaces the old entry")
}

func TestBuildWithNothingPublishedYet(t *testing.T) {
	man := build(t, options{version: "30.1", out: t.TempDir(), baseManifest: filepath.Join(t.TempDir(), "missing.json")})
	assert.Len(t, man.Databases, 1)
}

func TestCheckServerModel(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/models", r.URL.Path)
		_, _ = w.Write([]byte(`{"data":[{"id":"/models/embeddinggemma-2-Q8_0.gguf"}]}`))
	}))
	t.Cleanup(s.Close)
	require.NoError(t, checkServerModel(context.Background(), s.URL+"/v1", "", "/elsewhere/embeddinggemma-2-Q8_0.gguf"))
	err := checkServerModel(context.Background(), s.URL+"/v1", "", "other.gguf")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not other.gguf")
}

// The build uses the same embedding settings as the CLI's queries; flags win.
func TestResolveEmbedFromConfig(t *testing.T) {
	cases := []struct {
		name               string
		file, env, flagURL string
		want               string
	}{
		{name: "default", want: defaultEmbedURL},
		{name: "user config", file: "http://127.0.0.1:1/v1", want: "http://127.0.0.1:1/v1"},
		{name: "env over file", file: "http://127.0.0.1:1/v1", env: "http://127.0.0.1:2/v1", want: "http://127.0.0.1:2/v1"},
		{name: "flag over env", env: "http://127.0.0.1:2/v1", flagURL: "http://127.0.0.1:3/v1", want: "http://127.0.0.1:3/v1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("XDG_CONFIG_HOME", dir)
			t.Setenv("DOMAINFORGE_CONFIG", "")
			t.Setenv("DOMAINFORGE_EMBED_URL", tc.env)
			t.Setenv("DOMAINFORGE_EMBED_MODEL", "")
			t.Setenv("DOMAINFORGE_EMBED_API_KEY_ENV", "")
			if tc.file != "" {
				require.NoError(t, os.MkdirAll(filepath.Join(dir, "domainforge"), 0o755))
				require.NoError(t, os.WriteFile(filepath.Join(dir, "domainforge", "config.yaml"),
					[]byte("embed:\n  url: "+tc.file+"\n  model: from-file\n  api_key_env: BUILD_KEY\n"), 0o600))
			}
			o := options{embedURL: tc.flagURL}
			env := map[string]string{"BUILD_KEY": "k1", "DOMAINFORGE_EMBED_API_KEY": "k0"}
			require.NoError(t, resolveEmbed(&o, viper.New(), func(k string) string { return env[k] }))
			assert.Equal(t, tc.want, o.embedURL)
			if tc.file != "" {
				assert.Equal(t, "from-file", o.embedModel)
				assert.Equal(t, "k1", o.apiKey, "the key comes from the variable embed.api_key_env names")
			} else {
				assert.Equal(t, "k0", o.apiKey)
			}
		})
	}
}
