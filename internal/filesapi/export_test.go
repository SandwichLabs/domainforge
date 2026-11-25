//go:build !js

package filesapi

// HoldProject takes p's mutex, as a call in flight does, until the
// returned func lets it go.
func HoldProject(p *Project) func() {
	p.mu.Lock()
	return p.mu.Unlock
}
