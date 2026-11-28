package core

import (
	"testing"

	"github.com/stretchr/testify/assert"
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

	none := SearchFS{}.In("/w")
	assert.Equal(t, FindIn{Start: "/w"}, FindIn{Start: none.Start, Home: none.Home})
	assert.Nil(t, none.Open)
	assert.Nil(t, none.RealPath)
	assert.Nil(t, none.Trusted)
	assert.Nil(t, none.Read)
	assert.Nil(t, none.SameDir)

	// A factory with no predicate (store.Trust where files have no owners)
	// leaves FindIn.Trusted nil: everything trusted.
	nilResult := SearchFS{Trusted: func(string) func(string) bool { return nil }}.In("/w")
	assert.Nil(t, nilResult.Trusted)

	// Find with no Open finds nothing, as FindProject does.
	assert.Equal(t, ProjectSearch{Start: "/w"}, SearchFS{}.Find("/w"))
}
