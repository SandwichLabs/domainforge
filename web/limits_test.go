package web_test

import (
	"encoding/json"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/bridge"
	"github.com/SandwichLabs/domainforge/internal/filesapi"
	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/store"
)

// The page's limits before the engine is ready (limits.js's defaults) are
// Go's (bridge.Limits, which the engine sends once ready), and opfs.js's
// caps, which the worker checks before the engine starts, are store's: a
// cap changed in Go fails here, not in a browser. (An external test: the
// bridge imports the server, which embeds this package.)
func TestLimits_DefaultsAreGos(t *testing.T) {
	src, err := os.ReadFile("limits.js")
	require.NoError(t, err)
	m := regexp.MustCompile(`(?s)/\* limits \*/(.*?)/\* end limits \*/`).FindSubmatch(src)
	require.NotNil(t, m, "limits.js has its defaults between the markers")
	var js map[string]any
	require.NoError(t, json.Unmarshal(m[1], &js), "the defaults are one JSON object")
	want, err := json.Marshal(bridge.Limits())
	require.NoError(t, err)
	var gos map[string]any
	require.NoError(t, json.Unmarshal(want, &gos))
	assert.Equal(t, gos, js)

	opfs, err := os.ReadFile("opfs.js")
	require.NoError(t, err)
	for name, v := range map[string]int{"MAX_ENTRIES": store.MaxBrowserEntries, "MAX_DEPTH": store.MaxBrowserDepth, "MAX_BYTES": store.MaxBrowserBytes} {
		m := regexp.MustCompile(`const ` + name + ` = ([0-9 *]+);`).FindSubmatch(opfs)
		require.NotNil(t, m, "opfs.js declares %s", name)
		n := 1
		for _, f := range strings.Split(string(m[1]), "*") {
			k, err := strconv.Atoi(strings.TrimSpace(f))
			require.NoError(t, err, name)
			n *= k
		}
		assert.Equal(t, v, n, "opfs.js's %s is store's", name)
	}

	// disk.js's caps on the worker's own files API calls are filesapi's.
	disk, err := os.ReadFile("disk.js")
	require.NoError(t, err)
	for name, v := range map[string]int{"MAX_RESPONSE": filesapi.MaxResponse, "MAX_ENTRIES": filesapi.MaxEntries, "MAX_IMPORTS": model.MaxImports} {
		m := regexp.MustCompile(`const ` + name + ` = ([0-9 *]+);`).FindSubmatch(disk)
		require.NotNil(t, m, "disk.js declares %s", name)
		n := 1
		for _, f := range strings.Split(string(m[1]), "*") {
			k, err := strconv.Atoi(strings.TrimSpace(f))
			require.NoError(t, err, name)
			n *= k
		}
		assert.Equal(t, v, n, "disk.js's %s is filesapi's", name)
	}
}
