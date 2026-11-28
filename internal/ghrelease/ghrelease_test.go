package ghrelease

import (
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Classify in docs/schema-db.md's order: the rate limit first, then the
// token rules for an answer from the API's origin only.
func TestClassify(t *testing.T) {
	api, _ := url.Parse("https://api.github.com")
	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	resp := func(st int, from string, hdr map[string]string) *http.Response {
		r := &http.Response{StatusCode: st, Header: http.Header{}}
		for k, v := range hdr {
			r.Header.Set(k, v)
		}
		u, err := url.Parse(from)
		require.NoError(t, err)
		r.Request = &http.Request{URL: u}
		return r
	}
	const apiURL, storage = "https://api.github.com/repos/o/r/releases/tags/t", "https://objects.example.com/blob"
	limited := map[string]string{"X-RateLimit-Remaining": "0"}
	for _, tc := range []struct {
		name string
		resp *http.Response
		sent bool
		want Kind
	}{
		{"403 limited, no token", resp(403, apiURL, limited), false, RateLimited},
		{"403 limited, a token", resp(403, apiURL, limited), true, RateLimited},
		{"429 with Retry-After", resp(429, apiURL, map[string]string{"Retry-After": "5"}), true, RateLimited},
		{"429 without either", resp(429, apiURL, nil), true, Other},
		{"401, a token", resp(401, apiURL, nil), true, BadToken},
		{"401, no token", resp(401, apiURL, nil), false, NeedToken},
		{"403, no token", resp(403, apiURL, nil), false, NeedToken},
		{"404, no token", resp(404, apiURL, nil), false, NeedToken},
		{"403, a token", resp(403, apiURL, nil), true, CannotRead},
		{"404, a token", resp(404, apiURL, nil), true, CannotRead},
		{"storage 403", resp(403, storage, nil), false, Other},
		{"storage 401", resp(401, storage, nil), true, Other},
		{"500", resp(500, apiURL, nil), true, Other},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := Classify(tc.resp, api, tc.sent, now)
			assert.Equal(t, tc.want, f.Kind)
			assert.Equal(t, tc.resp.StatusCode, f.Status)
			if tc.want == RateLimited {
				assert.NotEmpty(t, f.Reset)
			}
		})
	}
}

func TestNewRequest(t *testing.T) {
	api, _ := url.Parse("https://api.example.com/base/")
	r, err := NewRequest(t.Context(), api, Asset("o", "r", 42)+"?x=1", "application/octet-stream", "ua", "tok")
	require.NoError(t, err)
	assert.Equal(t, "https://api.example.com/base/repos/o/r/releases/assets/42?x=1", r.URL.String())
	assert.Equal(t, "Bearer tok", r.Header.Get("Authorization"))
	assert.Equal(t, "application/octet-stream", r.Header.Get("Accept"))
	r, err = NewRequest(t.Context(), api, ReleaseByTag("o", "r", "t"), "a", "ua", "")
	require.NoError(t, err)
	assert.Empty(t, r.Header.Get("Authorization"), "no token, no header")
	assert.Equal(t, "/base/repos/o/r/releases/tags/t", r.URL.Path)
}
