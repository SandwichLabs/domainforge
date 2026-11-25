//go:build !js

package filesapi

import (
	"log/slog"
	"net/http"
	"time"
)

// HoldProject takes p's mutex, as a call in flight does, until the
// returned func lets it go.
func HoldProject(p *Project) func() {
	p.mu.Lock()
	return p.mu.Unlock
}

// SetLease sets p's lease TTL and how long a read waits for a lease (0:
// the default); before serving p.
func SetLease(p *Project, ttl, wait time.Duration) { p.leaseTTL, p.leaseWait = ttl, wait }

// ExpireLease runs p's lease out now, as its TTL would (false: none live).
func ExpireLease(p *Project) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	l := p.lease
	if l == nil {
		return false
	}
	l.expires = time.Time{}
	return p.live() == nil
}

// HasLease reports whether p has a live lease.
func HasLease(p *Project) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.live() != nil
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

// LeaseWaiters is how many reads wait for p's lease.
func LeaseWaiters(p *Project) int { return int(p.leaseWaiting.Load()) }
