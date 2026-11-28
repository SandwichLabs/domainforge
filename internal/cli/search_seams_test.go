//go:build !js

package cli

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
)

// fakeOwners is store.Trust's rule over a table of owners instead of the
// disk's: an entry is trusted when its owner is the current user (me) or
// the owner of the start the predicate was built for. A path not listed
// is the current user's.
type fakeOwners map[string]int

const fakeMe = 1

func (o fakeOwners) of(p string) int {
	if u, ok := o[p]; ok {
		return u
	}
	return fakeMe
}

// trust is a fake Options.Trust.
func (o fakeOwners) trust(start string) func(string) bool {
	so := o.of(start)
	return func(p string) bool { u := o.of(p); return u == fakeMe || u == so }
}

// read is a fake Options.ReadTrusted: trust's rule, then the file.
func (o fakeOwners) read(start string) func(string) ([]byte, error) {
	trusted := o.trust(start)
	return func(p string) ([]byte, error) {
		if !trusted(p) {
			return nil, core.ErrUntrusted
		}
		return os.ReadFile(p)
	}
}

// Deps' trust seams are bound as docs/model-internals.md's table says:
// Trusted to the project's directory, ReadTrusted to the search's start,
// at setup and in a TUI session on another project (where Trusted follows
// the session's project and ReadTrusted stays on the start). The owners
// are planted so that each wrong binding (Trust to the start, ReadTrusted
// to the project, the first project's Trusted kept) flips an assertion.
func TestSearchSeams_TrustFollowsTheProjectReadStaysOnTheStart(t *testing.T) {
	isolate(t)
	top, home := discoverTree(t)
	domain := mkdir(t, filepath.Join(top, "domain"))
	require.Equal(t, contract.ExitOK, newProject(t, domain).run("init", "Helpdesk", "-q").code)
	start := mkdir(t, filepath.Join(domain, "contexts", "x"))
	other := t.TempDir()
	mallory := filepath.Join(domain, "mallory.yaml") // owned by the start's owner
	eve := filepath.Join(other, "eve.yaml")          // owned by the other project's owner
	writeFile(t, mallory, "planted\n")
	writeFile(t, eve, "planted\n")
	owners := fakeOwners{start: 2, mallory: 2, other: 3, eve: 3}

	opts := discoverOptions(start, home)
	opts.Trust, opts.ReadTrusted = owners.trust, owners.read
	a := newApp(opts, io.Discard, io.Discard)
	root := newRootCmd(a)
	root.SetArgs([]string{"validate", "-q"})
	require.NoError(t, root.ExecuteContext(context.Background()))
	require.Equal(t, start, a.start)
	require.Equal(t, domain, a.dir, "the project found above the start")

	// Setup: Trusted is the project's (its owner is me, not the start's).
	require.NotNil(t, a.deps.Trusted)
	assert.False(t, a.deps.Trusted(mallory), "Trusted bound to the project, not the start")
	assert.True(t, a.deps.Trusted(filepath.Join(domain, ".git")))
	// ReadTrusted is the start's: its owner's file reads.
	require.NotNil(t, a.deps.ReadTrusted)
	data, err := a.deps.ReadTrusted(mallory)
	require.NoError(t, err, "ReadTrusted bound to the start, not the project")
	assert.Equal(t, "planted\n", string(data))
	_, err = a.deps.ReadTrusted(eve)
	assert.ErrorIs(t, err, core.ErrUntrusted)

	// A TUI session on another project: Trusted is that project's.
	session := a.tuiSession(root, a.deps)
	s, err := session(other, false)
	require.NoError(t, err)
	defer s.Close()
	assert.Equal(t, other, s.Deps.ProjectDir)
	assert.Nil(t, s.Deps.Search)
	require.NotNil(t, s.Deps.Trusted)
	assert.True(t, s.Deps.Trusted(eve), "Trusted follows the session's project")
	assert.False(t, s.Deps.Trusted(mallory))
	_, err = s.Deps.ReadTrusted(mallory)
	require.NoError(t, err, "ReadTrusted stays on the search's start")
	_, err = s.Deps.ReadTrusted(eve)
	assert.ErrorIs(t, err, core.ErrUntrusted)

	// Back on the first project: its own binding again.
	s2, err := session(domain, false)
	require.NoError(t, err)
	defer s2.Close()
	assert.False(t, s2.Deps.Trusted(mallory))
	assert.False(t, s2.Deps.Trusted(eve))
}
