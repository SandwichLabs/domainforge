package gen

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/model/modeltest"
)

// The manifest's imports (docs/generation.md, Imports): read when there,
// absent (and the manifest as before) without imports; more than 64 make
// it unreadable, as any hostile manifest.
func TestManifest_Imports(t *testing.T) {
	t.Parallel()
	entry := `{"path": "gen/openapi.yaml", "target": "openapi", "sha256": "` + strings.Repeat("a", 64) + `"}`
	imp := `{"name": "RLTO", "namespace": "gov.rlto", "fingerprint": "sha256:` + strings.Repeat("b", 64) + `"}`
	read := func(body string) *Manifest {
		m, _, err := readManifest(modeltest.NewMemFS(map[string]string{ManifestFile: body}))
		require.NoError(t, err)
		return m
	}
	old := read(`{"generated_by": "domainforge", "model": "df://x.y", "files": [` + entry + `]}`)
	require.NotNil(t, old, "a manifest written before imports reads")
	assert.Empty(t, old.Imports)
	m := read(`{"generated_by": "domainforge", "model": "df://x.y", "files": [` + entry + `], "imports": [` + imp + `]}`)
	require.NotNil(t, m)
	require.Len(t, m.Imports, 1)
	assert.Equal(t, "RLTO", m.Imports[0].Name)
	many := strings.TrimSuffix(strings.Repeat(imp+",", 65), ",")
	assert.Nil(t, read(`{"generated_by": "domainforge", "model": "df://x.y", "files": [], "imports": [`+many+`]}`))
}
