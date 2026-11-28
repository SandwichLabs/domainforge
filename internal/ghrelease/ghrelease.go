// Package ghrelease is the GitHub release-asset client that the database's
// github:// source (internal/assets) and tools/tlarun's tla2tools.jar
// download share: the token lookup, the redirect policy that keeps the
// token on the API's origin, the request (an asset by its numeric id), and
// what a response that is not 200 means. Each caller words its own errors
// from a Failure; the rules are docs/schema-db.md's, From a GitHub release.
package ghrelease

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const (
	// DefaultAPI is github.com's API.
	DefaultAPI = "https://api.github.com"
	// MaxRedirects is how many redirects one request may follow.
	MaxRedirects = 5
	// GHTimeout bounds gh auth token.
	GHTimeout = 5 * time.Second
	// maxGHOutput caps what gh auth token may print.
	maxGHOutput = 4 << 10
)

// DefaultToken is the token lookup both users run: GH_TOKEN, GITHUB_TOKEN,
// then gh auth token (GHTimeout).
func DefaultToken(getenv func(string) string) func(context.Context) string {
	return EnvOrGH(getenv, func(ctx context.Context) string { return GHAuthToken(ctx, "gh", GHTimeout) })
}

// EnvOrGH is the first of GH_TOKEN, GITHUB_TOKEN, then gh (run only when
// neither variable gave a token).
func EnvOrGH(getenv func(string) string, gh func(context.Context) string) func(context.Context) string {
	return func(ctx context.Context) string {
		for _, v := range []string{"GH_TOKEN", "GITHUB_TOKEN"} {
			if t := CleanToken(getenv(v)); t != "" {
				return t
			}
		}
		return gh(ctx)
	}
}

// GHAuthToken runs bin auth token --hostname github.com with a timeout and
// stderr discarded. A failure, an empty result or one with control
// characters means no token, never an error.
func GHAuthToken(ctx context.Context, bin string, timeout time.Duration) string {
	path, err := exec.LookPath(bin)
	if err != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "auth", "token", "--hostname", "github.com")
	out := &capped{max: maxGHOutput}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, out, io.Discard
	cmd.WaitDelay = time.Second // a child that keeps stdout open cannot hold us
	if err := cmd.Run(); err != nil || out.over {
		return ""
	}
	return CleanToken(out.buf.String())
}

// capped is a writer that keeps at most max bytes and records that it was
// given more. (Not an embedded bytes.Buffer: io.Copy would use its
// ReadFrom and bypass the cap.)
type capped struct {
	buf  bytes.Buffer
	max  int
	over bool
}

func (c *capped) Write(p []byte) (int, error) {
	if c.buf.Len()+len(p) > c.max {
		c.over = true
		return len(p), nil
	}
	return c.buf.Write(p)
}

// CleanToken trims a token; one holding a control character or a space
// inside it is no token.
func CleanToken(s string) string {
	s = strings.TrimSpace(s)
	if strings.IndexFunc(s, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) >= 0 {
		return ""
	}
	return s
}

// Origin is a URL's scheme and host (with its port), lower case.
func Origin(u *url.URL) string { return strings.ToLower(u.Scheme + "://" + u.Host) }

// CheckRedirect is an http.Client's CheckRedirect for api: https redirects
// only, at most MaxRedirects, and Authorization dropped once any hop has
// left api's origin. The client copies the first request's headers onto
// every hop, so each hop checks the whole chain and the token never comes
// back (an asset redirects to a storage host that must never see it).
func CheckRedirect(api *url.URL) func(*http.Request, []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		if len(via) > MaxRedirects {
			return fmt.Errorf("refused a redirect past %d hops", MaxRedirects)
		}
		if req.URL.Scheme != "https" {
			return errors.New("refused a redirect that is not https")
		}
		o := Origin(api)
		off := Origin(req.URL) != o
		for _, v := range via {
			off = off || Origin(v.URL) != o
		}
		if off {
			req.Header.Del("Authorization")
		}
		return nil
	}
}

// ReleaseByTag is the API path of a release by its tag.
func ReleaseByTag(owner, repo, tag string) string {
	return "/repos/" + owner + "/" + repo + "/releases/tags/" + tag
}

// Asset is the API path of an asset by its numeric id: assets are always
// downloaded from it, never from a URL a release lists.
func Asset(owner, repo string, id int64) string {
	return "/repos/" + owner + "/" + repo + "/releases/assets/" + strconv.FormatInt(id, 10)
}

// NewRequest is a GET of api plus p (which may carry a ?query), with the
// API's headers and, when token is set, the token as a bearer (the
// client's CheckRedirect keeps it on api's origin).
func NewRequest(ctx context.Context, api *url.URL, p, accept, userAgent, token string) (*http.Request, error) {
	u := *api
	p, u.RawQuery, _ = strings.Cut(p, "?")
	u.Path = strings.TrimSuffix(u.Path, "/") + p
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", accept)
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	return req, nil
}

// Kind is what a response that is not 200 means, in the order Classify
// tries them.
type Kind int

const (
	// Other is any other status (a storage host's error after a redirect
	// among them: its token was never sent).
	Other Kind = iota
	// RateLimited: X-RateLimit-Remaining: 0 on a 403 or 429, or a 429
	// with Retry-After. Failure.Reset says when it resets.
	RateLimited
	// BadToken: a 401 from the API to a request that sent a token.
	BadToken
	// NeedToken: a 401, 403 or 404 from the API to one that sent none.
	NeedToken
	// CannotRead: a 403 or 404 from the API to one that sent a token.
	CannotRead
)

// Failure is a classified response that is not 200.
type Failure struct {
	Status int
	Kind   Kind
	// Reset is when a rate limit resets (RateLimited only).
	Reset string
}

// Classify reads a response that is not 200 to a request to api; sent is
// whether it carried a token. The token rules apply to an answer from
// api's origin only.
func Classify(resp *http.Response, api *url.URL, sent bool, now time.Time) Failure {
	st, h := resp.StatusCode, resp.Header
	fromAPI := resp.Request != nil && Origin(resp.Request.URL) == Origin(api)
	limited := (st == http.StatusForbidden || st == http.StatusTooManyRequests) && strings.TrimSpace(h.Get("X-RateLimit-Remaining")) == "0"
	retry := st == http.StatusTooManyRequests && h.Get("Retry-After") != ""
	f := Failure{Status: st}
	switch {
	case limited || retry:
		f.Kind, f.Reset = RateLimited, ResetsAt(h, now)
	case fromAPI && st == http.StatusUnauthorized && sent:
		f.Kind = BadToken
	case fromAPI && !sent && (st == http.StatusUnauthorized || st == http.StatusForbidden || st == http.StatusNotFound):
		f.Kind = NeedToken
	case fromAPI && sent && (st == http.StatusForbidden || st == http.StatusNotFound):
		f.Kind = CannotRead
	}
	return f
}

// ResetsAt says when a rate limit resets, from Retry-After (seconds or an
// HTTP date) or X-RateLimit-Reset (Unix seconds). A value out of range or
// unreadable is not repeated.
func ResetsAt(h http.Header, now time.Time) string {
	if ra := strings.TrimSpace(h.Get("Retry-After")); ra != "" {
		if n, err := strconv.ParseInt(ra, 10, 64); err == nil && n >= 0 && n <= 7*24*3600 {
			return "retry after " + strconv.FormatInt(n, 10) + " s"
		}
		if t, err := http.ParseTime(ra); err == nil && t.Year() >= 2000 && t.Year() < 3000 {
			return "retry after " + t.UTC().Format(time.RFC3339)
		}
	}
	if rs := strings.TrimSpace(h.Get("X-RateLimit-Reset")); rs != "" {
		if n, err := strconv.ParseInt(rs, 10, 64); err == nil && n > 0 && n < 32503680000 { // before year 3000
			t := time.Unix(n, 0).UTC()
			return "it resets at " + t.Format(time.RFC3339) + " (in " + t.Sub(now).Round(time.Second).String() + ")"
		}
	}
	return "try again later"
}
