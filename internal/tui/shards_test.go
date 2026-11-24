//go:build !js

package tui

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// shardedHarness is the checkout example with its glossary and
// requirements moved into shard directories (glossary/core.yaml,
// requirements/core.yaml) and the dir layout declared.
func shardedHarness(t *testing.T, w, h int) *harness {
	t.Helper()
	hs := newHarness(t, "checkout", w, h)
	for _, kind := range []string{"glossary", "requirements"} {
		require.NoError(t, os.MkdirAll(filepath.Join(hs.dir, kind), 0o755))
		require.NoError(t, os.Rename(filepath.Join(hs.dir, kind+".yaml"), filepath.Join(hs.dir, kind, "core.yaml")))
	}
	cfg := filepath.Join(hs.dir, "domainforge.yaml")
	b, err := os.ReadFile(cfg)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(cfg, append([]byte("layout:\n  glossary: dir\n  requirements: dir\n"), b...), 0o644))
	hs.press("R")
	require.Equal(t, stateReady, hs.m.snap.state, "%v", hs.m.snap.problems)
	return hs
}

func TestShards_TermFormPicksOrCreatesAShard(t *testing.T) {
	h := shardedHarness(t, 120, 36)
	h.press("3")
	assert.Contains(t, h.frame(), "glossary/core.yaml", "the definition names the term's shard file")

	h.press("n")
	require.Len(t, h.m.form.fields, 3)
	assert.Equal(t, "Shard", h.m.form.fields[2].label)
	h.typ("Parcel")
	h.press("tab", "tab")
	h.typ("billing") // no such shard: only the create row creates it
	h.press("down", "enter")
	assert.Equal(t, "domainforge term add Parcel --shard billing", h.lastLog())
	assert.Contains(t, h.read("glossary/billing.yaml"), "Parcel")
	// u takes the new shard's term back (and redo brings it again).
	h.press("u")
	assert.NotContains(t, h.m.names(pTerms), "Parcel", h.lastLog())
	h.press("ctrl+r")
	assert.Contains(t, h.m.names(pTerms), "Parcel", h.lastLog())

	// A name that is not a shard's is refused in the form, nothing sent.
	h.press("n")
	h.typ("Box")
	h.press("tab", "tab")
	h.typ("Bad Name")
	h.press("down", "enter")
	require.NotNil(t, h.m.form)
	assert.Contains(t, h.m.form.err, "is not a shard name")
	assert.False(t, h.exists("glossary/bad name.yaml"))
	// A Windows device name is refused the same way (core's rule).
	for _, dev := range []string{"con", "nul", "com1", "lpt9"} {
		h.press("ctrl+u")
		h.typ(dev)
		h.press("down", "enter")
		require.NotNil(t, h.m.form)
		assert.Contains(t, h.m.form.err, "is not a shard name", dev)
		assert.False(t, h.exists("glossary/"+dev+".yaml"))
	}
	h.press("esc")

	// Moving a term is term edit --shard, only when it changed.
	h.m.lists[pTerms].sel = selection{name: "Parcel"}
	h.m.restoreSelection()
	require.Equal(t, "Parcel", h.m.selTerm().Name)
	h.press("e", "tab", "tab", "tab")
	h.press("ctrl+u")
	h.typ("core")
	h.press("enter")
	assert.Equal(t, "domainforge term edit Parcel --shard core", h.lastLog())
	assert.Contains(t, h.read("glossary/core.yaml"), "Parcel")
	h.press("u")
	assert.Contains(t, h.read("glossary/billing.yaml"), "Parcel", "u moves it back")
	assert.NotContains(t, h.read("glossary/core.yaml"), "Parcel")
}

func TestShards_RequirementExternalIDAndShard(t *testing.T) {
	h := shardedHarness(t, 120, 36)
	h.press("4", "n")
	h.typ("Track a parcel")
	h.press("tab", "tab", "tab")
	h.typ("JIRA-77")
	h.press("enter", "enter") // the shard: core, the first
	assert.Equal(t, "domainforge req add --title 'Track a parcel' --status draft --external-id JIRA-77 --shard core", h.lastLog())
	assert.Contains(t, h.read("requirements/core.yaml"), "external_id: JIRA-77")
	f := h.frame()
	assert.Contains(t, f, "JIRA-77", "the list and the body show it")
	assert.Contains(t, f, "External ID")

	// Edit: the external ID, nothing else.
	h.press("e", "tab", "tab")
	h.press("ctrl+u")
	h.typ("JIRA-78")
	h.press("enter", "enter")
	assert.Equal(t, "domainforge req edit REQ-003 --external-id JIRA-78", h.lastLog())

	// The filter finds a requirement by its external ID.
	h.press("/")
	h.typ("jira-78")
	h.press("enter")
	assert.Equal(t, []string{"REQ-003"}, h.m.names(pReqs))
}

func TestShards_FileLayoutHasNoShardField(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.press("3", "n")
	assert.Len(t, h.m.form.fields, 2)
	h.press("esc", "4", "n")
	for _, f := range h.m.form.fields {
		assert.NotEqual(t, "Shard", f.label)
	}
}

// TestShards_AHandEditOfAShardIsAChangeOnDisk: the poll fingerprints the
// shard files, so a shard edited, added or removed by hand reloads.
func TestShards_AHandEditOfAShardIsAChangeOnDisk(t *testing.T) {
	h := shardedHarness(t, 120, 36)
	path := filepath.Join(h.dir, "glossary", "core.yaml")
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, []byte(strings.Replace(string(b), "terms:\n", "terms:\n  - name: Basket\n", 1)), 0o644))
	h.send(pollTickMsg{})
	assert.Contains(t, h.m.names(pTerms), "Basket")

	require.NoError(t, os.WriteFile(filepath.Join(h.dir, "glossary", "extra.yaml"), []byte("terms:\n  - name: Crate\n"), 0o644))
	h.send(pollTickMsg{})
	assert.Contains(t, h.m.names(pTerms), "Crate", "a hand-added shard")

	// A link in the directory is recorded, never followed.
	_, files := fingerprint(h.m.o.Deps)
	require.NoError(t, os.Symlink(filepath.Join(h.dir, "glossary", "extra.yaml"), filepath.Join(h.dir, "glossary", "link.yaml")))
	_, after := fingerprint(h.m.o.Deps)
	assert.Equal(t, "link", after["glossary/link.yaml"])
	assert.NotContains(t, files, "glossary/link.yaml")
}

// TestShards_ClutteredDirStillStampsEveryShard: 3000 other files in the
// shard directory never push a shard out of the fingerprint, so a hand
// edit of it still reloads.
func TestShards_ClutteredDirStillStampsEveryShard(t *testing.T) {
	h := shardedHarness(t, 120, 36)
	dir := filepath.Join(h.dir, "glossary")
	for i := range 3000 {
		require.NoError(t, os.WriteFile(filepath.Join(dir, "junk"+strconv.Itoa(i)+".txt"), nil, 0o644))
	}
	h.press("R")
	_, files := fingerprint(h.m.o.Deps)
	assert.Contains(t, files, "glossary/core.yaml")
	path := filepath.Join(dir, "core.yaml")
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, []byte(strings.Replace(string(b), "terms:\n", "terms:\n  - name: Basket\n", 1)), 0o644))
	h.send(pollTickMsg{})
	assert.Contains(t, h.m.names(pTerms), "Basket", "the edit is seen through the clutter")
}

// TestShards_LinkedShardDirIsNeverListed: a glossary/ that is a link is
// recorded as one, its contents never stamped (the loader refuses it).
func TestShards_LinkedShardDirIsNeverListed(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	elsewhere := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(elsewhere, "x.yaml"), []byte("terms: []\n"), 0o644))
	require.NoError(t, os.Symlink(elsewhere, filepath.Join(h.dir, "glossary")))
	_, files := fingerprint(h.m.o.Deps)
	for p := range files {
		assert.False(t, strings.HasPrefix(p, "glossary/"), "nothing through the link: %s", p)
	}
}
