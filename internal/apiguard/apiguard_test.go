package apiguard_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/apiguard"
	"github.com/SandwichLabs/domainforge/internal/contract"
)

// refusals records the code of what the guards refused, as an API's
// envelope writer would see it.
func refusals(code *string, status int) apiguard.Refusals {
	return apiguard.Refusals{
		Fail: func(w http.ResponseWriter, err error) {
			var ce *contract.Error
			if errors.As(err, &ce) && len(ce.Problems) > 0 {
				*code = ce.Problems[0].Code
			}
			w.WriteHeader(status)
		},
		Forbidden: func(what string) error { return apiguard.Forbidden("the test API", what) },
		Busy:      func() error { return apiguard.Busy("the test API") },
	}
}

func TestSameOrigin(t *testing.T) {
	cases := []struct {
		name    string
		headers map[string][]string
		host    string
		refused bool
	}{
		{"no headers (curl)", nil, "127.0.0.1:8765", false},
		{"same-origin", map[string][]string{"Sec-Fetch-Site": {"same-origin"}}, "127.0.0.1:8765", false},
		{"typed into the address bar", map[string][]string{"Sec-Fetch-Site": {"none"}}, "127.0.0.1:8765", false},
		{"cross-site", map[string][]string{"Sec-Fetch-Site": {"cross-site"}}, "127.0.0.1:8765", true},
		{"same-site", map[string][]string{"Sec-Fetch-Site": {"same-site"}}, "127.0.0.1:8765", true},
		{"own origin", map[string][]string{"Origin": {"http://127.0.0.1:8765"}}, "127.0.0.1:8765", false},
		{"own origin, other scheme (a TLS proxy)", map[string][]string{"Origin": {"https://127.0.0.1:8765"}}, "127.0.0.1:8765", false},
		{"own origin, other case", map[string][]string{"Origin": {"http://LOCALHOST:8765"}}, "localhost:8765", false},
		{"another port", map[string][]string{"Origin": {"http://127.0.0.1:9999"}}, "127.0.0.1:8765", true},
		{"another host", map[string][]string{"Origin": {"http://evil.example"}}, "127.0.0.1:8765", true},
		{"null", map[string][]string{"Origin": {"null"}}, "127.0.0.1:8765", true},
		{"two origins", map[string][]string{"Origin": {"http://127.0.0.1:8765", "http://127.0.0.1:8765"}}, "127.0.0.1:8765", true},
		{"origin with a path", map[string][]string{"Origin": {"http://127.0.0.1:8765/x"}}, "127.0.0.1:8765", true},
		{"origin with a user", map[string][]string{"Origin": {"http://u@127.0.0.1:8765"}}, "127.0.0.1:8765", true},
		{"empty origin", map[string][]string{"Origin": {""}}, "127.0.0.1:8765", true},
		{"same-origin fetch, foreign origin", map[string][]string{"Sec-Fetch-Site": {"same-origin"}, "Origin": {"http://evil.example"}}, "127.0.0.1:8765", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var code string
			ran := false
			h := apiguard.SameOrigin(refusals(&code, http.StatusForbidden), http.HandlerFunc(func(http.ResponseWriter, *http.Request) { ran = true }))
			r := httptest.NewRequest(http.MethodGet, "/x", nil)
			r.Host = c.host
			for k, v := range c.headers {
				r.Header[k] = v
			}
			h.ServeHTTP(httptest.NewRecorder(), r)
			assert.Equal(t, !c.refused, ran)
			if c.refused {
				assert.Equal(t, apiguard.CodeForbidden, code)
			}
		})
	}
}

// A refused request never takes a slot: with every slot held, a cross-site
// request is still api.forbidden, a same-origin one api.busy, and a freed
// slot is usable again.
func TestLimit_SlotsAndOrder(t *testing.T) {
	var code string
	rf := refusals(&code, http.StatusServiceUnavailable)
	slots := apiguard.NewSlots(2)
	hold, held := make(chan struct{}), make(chan struct{}, 2)
	h := apiguard.SameOrigin(rf, apiguard.Limit(rf, slots, time.Minute, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		held <- struct{}{}
		<-hold
	})))
	done := make(chan struct{})
	for range 2 {
		go func() {
			h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/x", nil))
			done <- struct{}{}
		}()
	}
	<-held
	<-held

	r := httptest.NewRequest(http.MethodGet, "/x", nil)
	r.Header.Set("Sec-Fetch-Site", "cross-site")
	h.ServeHTTP(httptest.NewRecorder(), r)
	assert.Equal(t, apiguard.CodeForbidden, code, "refused before a slot")

	code = ""
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/x", nil))
	assert.Equal(t, apiguard.CodeBusy, code)

	close(hold)
	<-done
	<-done
	code = ""
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/x", nil))
	assert.Empty(t, code, "a freed slot serves again")
}

func TestLimit_Deadline(t *testing.T) {
	var code string
	rf := refusals(&code, http.StatusServiceUnavailable)
	var deadline time.Time
	var ok bool
	h := apiguard.Limit(rf, apiguard.NewSlots(1), time.Hour, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		deadline, ok = r.Context().Deadline()
	}))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/x", nil))
	require.True(t, ok, "the request's context has a deadline")
	assert.WithinDuration(t, time.Now().Add(time.Hour), deadline, time.Minute)
}

func TestReadJSON(t *testing.T) {
	const max = 15 // {"a":"0123456"} is 15 bytes
	cases := []struct {
		name, ctype, body, code string
	}{
		{"ok", "application/json", `{"a":"b"}`, ""},
		{"charset", "application/json; charset=utf-8", `{"a":"b"}`, ""},
		{"exactly the cap", "application/json", `{"a":"0123456"}`, ""},
		{"over the cap", "application/json", `{"a":"01234567"}`, apiguard.CodeTooLarge},
		{"a form", "application/x-www-form-urlencoded", `a=b`, apiguard.CodeBadRequest},
		{"text/plain (a simple request)", "text/plain", `{"a":"b"}`, apiguard.CodeBadRequest},
		{"no type", "", `{"a":"b"}`, apiguard.CodeBadRequest},
		{"malformed type", "application/", `{"a":"b"}`, apiguard.CodeBadRequest},
		{"not JSON", "application/json", `{"a":`, apiguard.CodeBadRequest},
		{"wrong shape", "application/json", `[1]`, apiguard.CodeBadRequest},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(c.body))
			if c.ctype != "" {
				r.Header.Set("Content-Type", c.ctype)
			}
			var v map[string]string
			err := apiguard.ReadJSON(r, max, &v)
			if c.code == "" {
				require.NoError(t, err)
				assert.NotEmpty(t, v["a"])
				return
			}
			var ce *contract.Error
			require.ErrorAs(t, err, &ce)
			assert.Equal(t, c.code, ce.Problems[0].Code)
			assert.Equal(t, contract.ExitUsage, ce.Exit)
		})
	}
}

func TestLoopbackHost(t *testing.T) {
	for host, want := range map[string]bool{
		"127.0.0.1:8765": true, "localhost:8765": true, "LocalHost": true, "[::1]:8765": true, "::1": true,
		"127.0.0.2": true, "127.0.0.1": true,
		"evil.example:8765": false, "localhost.evil.example": false, "192.168.1.2:8765": false,
		"0.0.0.0:8765": false, "": false, "[::]:8765": false,
	} {
		assert.Equal(t, want, apiguard.LoopbackHost(host), host)
	}
}

func TestErrors(t *testing.T) {
	for _, c := range []struct {
		err  error
		code string
		exit int
	}{
		{apiguard.Forbidden("the test API", "x"), apiguard.CodeForbidden, contract.ExitUsage},
		{apiguard.Busy("the test API"), apiguard.CodeBusy, contract.ExitUnavailable},
		{apiguard.TooLarge("the body", 3), apiguard.CodeTooLarge, contract.ExitUsage},
		{apiguard.BadRequest("x"), apiguard.CodeBadRequest, contract.ExitUsage},
	} {
		var ce *contract.Error
		require.ErrorAs(t, c.err, &ce)
		assert.Equal(t, c.code, ce.Problems[0].Code)
		assert.Equal(t, c.exit, ce.Exit)
	}
	assert.Contains(t, apiguard.Busy("the test API").Error(), "the test API is busy")
}
