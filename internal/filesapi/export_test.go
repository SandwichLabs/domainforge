//go:build !js

package filesapi

import (
	"log/slog"
	"net/http"
)

// HoldProject takes p's mutex, as a call in flight does, until the
// returned func lets it go.
func HoldProject(p *Project) func() {
	p.mu.Lock()
	return p.mu.Unlock
}

// SetAfterLstat makes every walk of p call f between an entry's Lstat
// and its open (set it before serving p).
func SetAfterLstat(p *Project, f func(rel string)) { p.afterLstat = f }

// WithRealPath is o resolving directories with f instead of realPath.
func WithRealPath(o Roots, f func(string) string) Roots {
	o.realPath = f
	return o
}

// HandlerWaiting is Handler with how many trees wait for the encode slot.
func HandlerWaiting(projects []*Project, token string, log *slog.Logger) (http.Handler, func() int, error) {
	h, hh, err := newHandler(projects, token, log)
	if err != nil {
		return nil, nil, err
	}
	return hh, func() int { return int(h.waiting.Load()) }, nil
}
