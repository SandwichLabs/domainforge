//go:build !js

package bridge

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/filesapi"
	"github.com/SandwichLabs/domainforge/internal/store"
	"github.com/SandwichLabs/domainforge/internal/store/storetest"
)

// serverStamp is GET /{id}/stamp's stamp, as the page's worker asks it.
func (d *diskFixture) serverStamp(t *testing.T) string {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, d.api+"/"+d.id+"/stamp", nil)
	require.NoError(t, err)
	req.Header.Set(filesapi.TokenHeader, d.token)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	var env struct {
		Data filesapi.StampOut `json:"data"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&env))
	require.NotEmpty(t, env.Data.Stamp)
	return env.Data.Stamp
}

// A run asked for its stamp on a disk project also carries diskStamp, the
// files API's stamp of the tree it read: equal to GET stamp while nothing
// changed (a 304 included), different after an outside write, and after
// the page's own write the next load's equals it again (the page's stamp
// check compares the two: docs/playground.md, Changes on disk).
func TestDisk_RunCarriesTheTreesStamp(t *testing.T) {
	d := newDisk(t)
	b := diskBridge()
	load := func() string {
		r := d.req("export", "--json")
		r.Stamp = true
		res := b.Run(r)
		require.Equal(t, 0, res["exit"], res["stdout"], res["stderr"])
		s, _ := res["diskStamp"].(string)
		require.NotEmpty(t, s)
		return s
	}
	first := load()
	assert.Equal(t, d.serverStamp(t), first)
	assert.Equal(t, first, load(), "a 304 keeps the stamp")
	p := filepath.Join(d.dir, "contexts/ordering/context.yaml")
	data, err := os.ReadFile(p)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(p, []byte(strings.Replace(string(data), "Taking and tracking customer orders.", "Edited outside", 1)), 0o644))
	assert.NotEqual(t, first, d.serverStamp(t), "the outside write is seen by GET stamp")
	assert.Equal(t, d.serverStamp(t), load(), "the next load reads it")
	res := b.Run(d.wreq("", "context", "edit", "Ordering", "--description", "From the page", "--json"))
	require.Equal(t, 0, res["exit"], res["stdout"], res["stderr"])
	_, has := res["diskStamp"]
	assert.False(t, has, "only a run that asks for its stamp")
	assert.Equal(t, d.serverStamp(t), load(), "after its own write, the reload's stamp is the disk's")
	// An OPFS project's run has none.
	ob := &Bridge{Backend: func() store.Backend { return storetest.NewMemBackend() }}
	ores := ob.Run(Request{Args: []string{"version", "--json"}, Stamp: true})
	_, has = ores["diskStamp"]
	assert.False(t, has)
}
