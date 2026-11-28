package goldentest

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMaskLines(t *testing.T) {
	cases := []struct{ in, want string }{
		{"contexts/ordering/objects/order.yaml:54: bad", "contexts/ordering/objects/order.yaml:<n>: bad"},
		{"order.yaml:30:5", "order.yaml:<n>:5"},
		{`"file": "gen/openapi.yaml:301"`, `"file": "gen/openapi.yaml:<n>"`},
		{`    "line": 301,`, `    "line": <n>,`},
		{"@@ -30,5 +31,6 @@ x", "@@ -<n>,5 +<n>,6 @@ x"},
		{"@@ -1 +1 @@", "@@ -<n> +<n> @@"},
		{`"diff": "--- a/x.yaml\n+++ b/x.yaml\n@@ -26,62 +26,6 @@\n"`, `"diff": "--- a/x.yaml\n+++ b/x.yaml\n@@ -<n>,62 +<n>,6 @@\n"`},
		// Kept: CEL positions, ports, counts, a column alone.
		{"undefined field (line 1, column 7)", "undefined field (line 1, column 7)"},
		{"http://127.0.0.1:8765/", "http://127.0.0.1:8765/"},
		{`"column": 13`, `"column": 13`},
		{"3 lines", "3 lines"},
	}
	for _, c := range cases {
		assert.Equal(t, c.want, MaskLines(c.in), c.in)
		assert.Equal(t, c.want, MaskLines(MaskLines(c.in)), "idempotent: %s", c.in)
	}
}

// Orphans lists the files under the dirs that no File call read: here a
// planted one, beside one that was read and one in a nested directory.
func TestOrphans(t *testing.T) {
	dir := t.TempDir()
	for _, p := range []string{"a.golden", "orphan.golden", "sub/b.golden"} {
		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(dir, p)), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, p), []byte("x"), 0o644))
	}
	read := []string{filepath.Join(dir, "a.golden"), filepath.Join(dir, "sub", "..", "sub", "b.golden")}
	got, err := Orphans(read, dir, filepath.Join(dir, "missing"))
	require.NoError(t, err)
	assert.Equal(t, []string{filepath.ToSlash(filepath.Join(dir, "orphan.golden"))}, got)

	got, err = Orphans(append(read, filepath.Join(dir, "orphan.golden")), dir)
	require.NoError(t, err)
	assert.Empty(t, got)
}

// File records what it compared, as Orphans counts it.
func TestFile_RecordsTheRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.golden")
	require.NoError(t, os.WriteFile(path, []byte("same"), 0o644))
	File(t, path, "same", "")
	assert.Contains(t, compared.sorted(), filepath.ToSlash(path))
}

// Skipping only the property tests (test-noprop, CI's check) still runs
// the orphan check; any other skip does not. A property test's name is
// what File refuses.
func TestPropertyOnly(t *testing.T) {
	for skip, want := range map[string]bool{"^TestProperty_": true, "TestProperty_": true, "TestProperty_|TestX": false, "TestX": false, "^TestProperty_Fuzz": false} {
		assert.Equal(t, want, propertyOnly(skip), skip)
	}
	for name, want := range map[string]bool{"TestProperty_Links": true, "TestX/TestProperty_y": true, "TestX/case": false, "TestPropertyX": false} {
		assert.Equal(t, want, inProperty(name), name)
	}
}
