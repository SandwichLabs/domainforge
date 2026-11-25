// Package apiguard holds the guards domainforge serve's JSON APIs share
// (docs/playground.md, Guards): the loopback Host check, same origin, the
// requests in flight, a deadline per request, and JSON POST bodies with a
// cap. Each API words its own refusals through a Refusals of its own, so
// the schema API's messages stay its own and the files API gets its
// own. Plain Go: it builds for js (schemaapi does).
package apiguard

import (
	"context"
	"encoding/json"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/SandwichLabs/domainforge/internal/contract"
)

// Codes every API shares (contract.md, Schema API and Files API).
const (
	CodeForbidden  = "api.forbidden"
	CodeBusy       = "api.busy"
	CodeTooLarge   = "api.too_large"
	CodeBadRequest = "api.bad_request"
)

// Refusals is how one API answers what the guards refuse: Fail writes
// err as that API's envelope; Forbidden and Busy build its errors.
type Refusals struct {
	// Fail writes err as the API's failure response.
	Fail func(w http.ResponseWriter, err error)
	// Forbidden is the error for a request another site sent; what says
	// which ("a request from another site (cross-site)").
	Forbidden func(what string) error
	// Busy is the error when every slot is taken.
	Busy func() error
}

// Forbidden is the api.forbidden error (exit 2, HTTP 403) for an API
// named api ("the schema API").
func Forbidden(api, what string) error {
	return contract.Fail(contract.ExitUsage, CodeForbidden,
		api+" refuses "+what+": it serves the playground's own page only", "")
}

// Busy is the api.busy error (exit 4, HTTP 503) for an API named api.
func Busy(api string) error {
	return contract.Fail(contract.ExitUnavailable, CodeBusy, api+" is busy; try again", "")
}

// TooLarge is api.too_large (exit 2): what is over limit.
func TooLarge(what string, limit int) error {
	return contract.Fail(contract.ExitUsage, CodeTooLarge, what+" is over "+strconv.Itoa(limit), "")
}

// BadRequest is api.bad_request (exit 2).
func BadRequest(msg string) error {
	return contract.Fail(contract.ExitUsage, CodeBadRequest, msg, "")
}

// SameOrigin refuses a request another site's page sent before next runs
// (so before a slot is taken): a Sec-Fetch-Site other than same-origin or
// none (typed into the address bar), or an Origin other than this
// server's own ("null" included). A request with neither header (curl, a
// test) is not a browser's cross-site one.
func SameOrigin(rf Refusals, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
			rf.Fail(w, rf.Forbidden("a request from another site ("+site+")"))
			return
		}
		if origin, ok := r.Header["Origin"]; ok && !SameHost(origin, r.Host) {
			rf.Fail(w, rf.Forbidden("a request from another origin"))
			return
		}
		next.ServeHTTP(w, r)
	})
}

// SameHost reports whether the one Origin names the request's own host and
// port. The scheme is not compared: behind a TLS-terminating proxy the page
// is https and the request reaches us as http. "null" has no host.
func SameHost(origin []string, host string) bool {
	if len(origin) != 1 {
		return false
	}
	u, err := url.Parse(origin[0])
	if err != nil || u.Host == "" || u.Scheme == "" || u.Path != "" || u.User != nil {
		return false
	}
	return strings.EqualFold(u.Host, host)
}

// Slots bounds the requests in flight; a request that finds none free is
// refused with rf.Busy at once, never queued.
type Slots chan struct{}

// NewSlots makes n slots.
func NewSlots(n int) Slots { return make(Slots, n) }

// Limit runs next in a slot, with a deadline of timeout on its context.
func Limit(rf Refusals, slots Slots, timeout time.Duration, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
			ctx, cancel := context.WithTimeout(r.Context(), timeout)
			defer cancel()
			next.ServeHTTP(w, r.WithContext(ctx))
		default:
			rf.Fail(w, rf.Busy())
		}
	})
}

// ReadJSON decodes a JSON body (application/json, any parameters) of at
// most max bytes into v.
func ReadJSON(r *http.Request, max int, v any) error {
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		return BadRequest("the body must be application/json")
	}
	b, err := io.ReadAll(io.LimitReader(r.Body, int64(max)+1))
	if err != nil {
		return BadRequest("cannot read the body")
	}
	if len(b) > max {
		return TooLarge("the body", max)
	}
	if err := json.Unmarshal(b, v); err != nil {
		return BadRequest("the body is not valid JSON: " + err.Error())
	}
	return nil
}

// IsLoopback reports whether host (no port) is localhost or a loopback IP.
func IsLoopback(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// LoopbackHost reports whether a request's Host header (host[:port])
// names this machine by a loopback name: a page on another site cannot
// reach a loopback server by rebinding its own name to 127.0.0.1.
func LoopbackHost(hostport string) bool {
	host, _, err := net.SplitHostPort(hostport)
	if err != nil {
		host = hostport
	}
	return IsLoopback(strings.Trim(host, "[]"))
}
