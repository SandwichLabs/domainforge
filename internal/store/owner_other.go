//go:build !unix && !js

package store

// Trust trusts everything where files have no owners (Windows): the home
// and volume stops are the project search's boundary there.
func Trust(string) func(path string) bool { return nil }
