package bridge

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/store/storetest"
)

// sharded makes /projects/x's glossary and requirements directories of
// shards (the move the format describes: the file into the directory,
// then layout: dir), through the backend as a hand edit would.
func sharded(t *testing.T) (*Bridge, *storetest.MemBackend, func() map[string][]byte) {
	t.Helper()
	b, mem := project(t)
	files := func() map[string][]byte {
		f, _, err := mem.Load("/projects/x")
		require.NoError(t, err)
		return f
	}
	f := files()
	require.NoError(t, mem.Write("/projects/x", "domainforge.yaml", append(f["domainforge.yaml"], []byte("layout:\n  glossary: dir\n  requirements: dir\n")...)))
	for _, kind := range []string{"glossary", "requirements"} {
		require.NoError(t, mem.Write("/projects/x", kind+"/main.yaml", f[kind+".yaml"]))
		require.NoError(t, mem.Remove("/projects/x", kind+".yaml"))
	}
	res := b.Run(Request{Args: []string{"validate", "--json"}, Project: "/projects/x", Writable: true})
	require.Equal(t, 0, res["exit"], res["stdout"])
	return b, mem, files
}

// The playground's writes reach shard files through the browser store:
// a new shard, a move, sources and an external ID; a positional source
// write guarded by a stale stamp is refused with nothing written; the zip
// carries every shard and imports to a project that exports the same.
func TestShards_ThroughTheBridge(t *testing.T) {
	b, mem, files := sharded(t)
	at := Request{Project: "/projects/x", Writable: true, InProc: true}
	ok := func(words ...string) Reply {
		t.Helper()
		res := b.Run(with(at, append(words, "--json")...))
		require.Equal(t, 0, res["exit"], "%v: %s", words, res["stdout"])
		return res
	}
	res := ok("term", "add", "Shelf", "--shard", "ch-13-72")
	assert.Contains(t, res["inproc"], "glossary/ch-13-72.yaml", "the undo bytes name the new shard")
	ok("req", "add", "--title", "Shelve it", "--external-id", "JIRA-12", "--shard", "ops")
	ok("term", "edit", "Shelf", "--shard", "main")
	ok("source", "add", "Shelf", "--kind", "term", "--source", `{"ref":"MCC § 13-72-065(A)","url":"https://example.org/mcc"}`, "--source", `{"path":"app/shelf.go","line":3}`)
	f := files()
	assert.Contains(t, f, "glossary/ch-13-72.yaml", "a shard left with no elements stays")
	assert.Equal(t, "terms: []\n", string(f["glossary/ch-13-72.yaml"]))
	assert.Contains(t, string(f["glossary/main.yaml"]), "MCC § 13-72-065(A)")
	assert.Contains(t, string(f["requirements/ops.yaml"]), "external_id: JIRA-12")

	// A stamp, then a change: a positional write guarded by what was shown
	// is refused, nothing written.
	r := with(at, "export", "--json")
	r.Stamp = true
	stamp, _ := b.Run(r)["stamp"].(string)
	require.NotEmpty(t, stamp)
	ok("source", "add", "Shelf", "--kind", "term", "--source", `{"ref":"other"}`)
	before := files()
	r = with(at, "source", "set", "Shelf", "--kind", "term", "--source", `{"ref":"edited"}`, "--json")
	r.Guard, r.GuardShown = stamp, true
	res = b.Run(r)
	assert.Equal(t, contract.ExitConflict, res["exit"])
	assert.Equal(t, CodeChangedSinceShown, envelope(t, res).Problems[0].Code)
	assert.Equal(t, false, res["wrote"])
	assert.Equal(t, before, files())
	r = with(at, "source", "clear", "Shelf", "--kind", "term", "--json")
	r.Guard, r.GuardShown = stamp, true
	assert.Equal(t, contract.ExitConflict, b.Run(r)["exit"])
	assert.Equal(t, before, files())

	// The zip: every shard, imported unchanged.
	data := exported(t, b)
	chk := b.ImportZip(args(data), false)
	require.Equal(t, true, chk["ok"], chk)
	assert.Equal(t, []any{}, chk["skipped"])
	mem.Mkdir("/projects/y")
	imp := b.ImportZip(args(data, map[string]any{"project": "/projects/y"}), true)
	require.Equal(t, true, imp["ok"], imp)
	exp := func(p string) map[string]any {
		res := b.Run(Request{Args: []string{"export", "--json"}, Project: p, Writable: true})
		require.Equal(t, 0, res["exit"], res["stdout"])
		var env map[string]any
		out, _ := res["stdout"].(string)
		require.NoError(t, json.Unmarshal([]byte(out), &env))
		return env
	}
	assert.Equal(t, exp("/projects/x"), exp("/projects/y"))
	shards, _ := exp("/projects/y")["data"].(map[string]any)["shards"].(map[string]any)
	assert.Equal(t, []any{"ch-13-72", "main"}, shards["glossary"])
	assert.Equal(t, []any{"main", "ops"}, shards["requirements"])
}
