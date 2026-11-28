package core

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/model"
)

// SearchFS.In binds Trusted and Read to the start it is given, once each,
// and keeps a nil factory, or a factory's nil result, nil: lookAt and
// FindProject branch on nil.
func TestSearchFS_InBindsTheStart(t *testing.T) {
	var trustedFor, readFor []string
	s := SearchFS{
		Home:     "/home/u",
		Open:     func(string) (Files, error) { return nil, nil },
		RealPath: func(d string) string { return d },
		Trusted: func(start string) func(string) bool {
			trustedFor = append(trustedFor, start)
			return func(string) bool { return true }
		},
		Read: func(start string) func(string) ([]byte, error) {
			readFor = append(readFor, start)
			return func(string) ([]byte, error) { return nil, nil }
		},
		SameDir: func(a, b string) bool { return a == b },
	}
	in := s.In("/w/start")
	assert.Equal(t, "/w/start", in.Start)
	assert.Equal(t, "/home/u", in.Home)
	assert.NotNil(t, in.Open)
	assert.NotNil(t, in.RealPath)
	assert.NotNil(t, in.Trusted)
	assert.NotNil(t, in.Read)
	assert.NotNil(t, in.SameDir)
	assert.Equal(t, []string{"/w/start"}, trustedFor)
	assert.Equal(t, []string{"/w/start"}, readFor)

	// Nothing set: the start alone (nil funcs compare equal, any other
	// field set does not).
	assert.Equal(t, FindIn{Start: "/w"}, SearchFS{}.In("/w"))

	// A factory with no predicate (store.Trust where files have no owners)
	// leaves FindIn.Trusted nil: everything trusted.
	nilResult := SearchFS{Trusted: func(string) func(string) bool { return nil }}.In("/w")
	assert.Nil(t, nilResult.Trusted)

	// Find with no Open finds nothing, as FindProject does.
	assert.Equal(t, ProjectSearch{Start: "/w"}, SearchFS{}.Find("/w"))
}

// Find binds both factories to the start it is given, over a real tree
// whose owners are a table (store.Trust's rule: the current user's, or
// the start's owner's). The parent's domainforge.yaml is owned by the
// owner of one start and not the other's, so a
// binding to anything but the start (or Read left unbound, falling back
// to Trusted) changes what is found.
func TestSearchFS_FindTrustsTheStartsOwner(t *testing.T) {
	t.Parallel()
	top, home := scratch(t)
	parent := filepath.Join(top, "p")
	put(t, filepath.Join(parent, model.ProjectFile), projectYAML)
	theirs, mine := filepath.Join(parent, "theirs"), filepath.Join(parent, "mine")
	require.NoError(t, os.MkdirAll(theirs, 0o755))
	require.NoError(t, os.MkdirAll(mine, 0o755))
	const me, them = 1, 2
	owners := map[string]int{theirs: them, filepath.Join(parent, model.ProjectFile): them}
	owner := func(p string) int {
		if u, ok := owners[p]; ok {
			return u
		}
		return me
	}
	trust := func(start string) func(string) bool {
		so := owner(start)
		return func(p string) bool { u := owner(p); return u == me || u == so }
	}
	var readFor []string
	s := SearchFS{Home: home, Open: osOpen, RealPath: testReal, Trusted: trust,
		Read: func(start string) func(string) ([]byte, error) {
			readFor = append(readFor, start)
			trusted := trust(start)
			return func(p string) ([]byte, error) {
				if !trusted(p) {
					return nil, ErrUntrusted
				}
				return os.ReadFile(p)
			}
		}}

	got := s.Find(theirs)
	assert.Equal(t, parent, got.Dir, "their file, from their directory")
	assert.Equal(t, projectYAML, string(got.Data))

	got = s.Find(mine)
	assert.Empty(t, got.Dir, "their file never chooses for me")
	assert.Contains(t, got.Stop, "not owned by you")
	assert.Equal(t, []string{theirs, mine}, readFor, "Read built once per start, for that start")
}
