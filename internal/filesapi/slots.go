//go:build !js

package filesapi

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/SandwichLabs/domainforge/internal/apiguard"
)

// slot is a request's hold on one of the API's slots (MaxConcurrent): a
// read that waits for another command's lease gives it back while it
// waits (lockFree), so readers waiting on a lease can never take every
// slot from the lease's own calls.
type slot struct {
	slots apiguard.Slots
	held  bool // nil slots: a call the live lease carries, which takes none
}

type slotKey struct{}

// release gives the slot back (none held: nothing).
func (s *slot) release() {
	if s != nil && s.held {
		<-s.slots
		s.held = false
	}
}

// take takes a slot again, never waiting for one: false when none is free.
func (s *slot) take() bool {
	if s == nil || s.slots == nil || s.held {
		return true
	}
	select {
	case s.slots <- struct{}{}:
		s.held = true
		return true
	default:
		return false
	}
}

func slotOf(ctx context.Context) *slot {
	s, _ := ctx.Value(slotKey{}).(*slot)
	return s
}

// limit runs next in a slot with a deadline of timeout, as apiguard.Limit
// does, but a call carrying its project's live lease (LeaseHeader,
// compared in constant time) takes no slot: the lease's own command is
// never refused api.busy because other requests fill the slots.
func (h *handler) limit(rf apiguard.Refusals, slots apiguard.Slots, timeout time.Duration, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := &slot{} // the live lease's own call: no slot
		if !h.carriesLiveLease(r) {
			s.slots = slots
			if !s.take() {
				rf.Fail(w, rf.Busy())
				return
			}
		}
		defer s.release()
		ctx, cancel := context.WithTimeout(context.WithValue(r.Context(), slotKey{}, s), timeout)
		defer cancel()
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// carriesLiveLease reports whether r names a served project (its path's
// first part) and carries that project's live lease.
func (h *handler) carriesLiveLease(r *http.Request) bool {
	got := r.Header.Get(LeaseHeader)
	if got == "" {
		return false
	}
	id, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	p, ok := h.byID[id]
	if !ok {
		return false
	}
	live := p.liveID.Load()
	return live != nil && sameLease(*live, got)
}
