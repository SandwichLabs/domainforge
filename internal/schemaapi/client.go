package schemaapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
)

// Client is a core.SchemaDB (and PropertyMatcher and SchemaStatus) that
// calls the schema API at Base, e.g. http://127.0.0.1:8765/api/schema. In
// the browser net/http uses fetch, which yields to the event loop, so it
// must run off a js.FuncOf callback (the bridge's Run goroutine does).
type Client struct {
	Base string
	HTTP *http.Client // nil: a client of its own, never http.DefaultClient
	// Timeout bounds one call, response body included (0: CallTimeout).
	// Past it the call is db.unavailable, so a stalled server cannot hold
	// the browser's one-at-a-time queue.
	Timeout time.Duration
}

// CallTimeout is a call's default deadline: the server's own bound plus
// slack for the trip.
const CallTimeout = RequestTimeout + 5*time.Second

var (
	_ core.SchemaDB        = (*Client)(nil)
	_ core.PropertyMatcher = (*Client)(nil)
	_ core.SchemaStatus    = (*Client)(nil)
)

// Search implements core.SchemaDB: it sends the already-normalised query.
func (c *Client) Search(ctx context.Context, q core.SearchQuery) (core.SearchResult, error) {
	v := url.Values{"q": {q.Text}, "limit": {strconv.Itoa(q.Limit)}, "mode": {q.Mode}}
	if q.Scope != "" {
		v.Set("scope", q.Scope)
	}
	if q.Sub != "" {
		v.Set("sub", q.Sub)
	}
	if q.Pending {
		v.Set("pending", "true")
	}
	if q.Why {
		v.Set("why", "true")
	}
	var out core.SchemaSearchOut
	problems, err := c.call(ctx, http.MethodGet, PathSearch, v, nil, &out)
	if err != nil {
		return core.SearchResult{}, err
	}
	return core.SearchResult{Mode: out.Mode, Hits: out.Results, Total: out.Total, Version: out.Version, Problems: problems}, nil
}

// Show implements core.SchemaDB.
func (c *Client) Show(ctx context.Context, id string) (core.SchemaTerm, error) {
	var out core.SchemaTerm
	_, err := c.call(ctx, http.MethodGet, PathShow, url.Values{"id": {id}}, nil, &out)
	return out, err
}

// Tree implements core.SchemaDB.
func (c *Client) Tree(ctx context.Context, q core.TreeQuery) (core.SchemaTreeOut, error) {
	var out core.SchemaTreeOut
	_, err := c.call(ctx, http.MethodGet, PathTree, url.Values{"id": {q.ID}, "depth": {strconv.Itoa(q.Depth)}}, nil, &out)
	return out, err
}

// lookupChunkBytes bounds the ids of one lookup request (their JSON), well
// under MaxBody.
const lookupChunkBytes = MaxBody / 2

// Lookup implements core.SchemaDB. It gives what the local database gives
// for any list: an id over MaxQuery bytes names no term, so it is not
// found without asking, and a list over the server's caps (MaxIDs, the
// body size) goes in several requests whose answers are merged.
func (c *Client) Lookup(ctx context.Context, ids []string) (core.TermSet, error) {
	var chunks [][]string
	cur, size := []string{}, 0
	for _, id := range ids {
		if len(id) > MaxQuery {
			continue
		}
		enc, _ := json.Marshal(id) // as sent: <, > and & take 6 bytes each
		n := len(enc) + 1          // and the comma
		if len(cur) == MaxIDs || (len(cur) > 0 && size+n > lookupChunkBytes) {
			chunks, cur, size = append(chunks, cur), []string{}, 0
		}
		cur, size = append(cur, id), size+n
	}
	chunks = append(chunks, cur) // one request even for none: it carries the version
	// One deadline for the whole lookup, however many requests it takes.
	cctx, cancel := context.WithTimeout(ctx, c.timeout())
	defer cancel()
	var set core.TermSet
	for i, chunk := range chunks {
		var out TermSetWire
		if _, err := c.callIn(ctx, cctx, http.MethodPost, PathLookup, nil, LookupRequest{IDs: chunk}, &out); err != nil {
			return core.TermSet{}, err
		}
		if i == 0 {
			set = out.termSet()
			continue
		}
		set.Found = merge(set.Found, out.Found)
		set.Kinds = merge(set.Kinds, out.Kinds)
		set.Domains = merge(set.Domains, out.Domains)
		set.Ancestors = merge(set.Ancestors, out.Ancestors)
	}
	return set, nil
}

// merge adds b's entries to a; nil stays nil only when both are (the
// server left the map out).
func merge[V any](a, b map[string]V) map[string]V {
	if a == nil && b == nil {
		return nil
	}
	if a == nil {
		a = make(map[string]V, len(b))
	}
	for k, v := range b {
		a[k] = v
	}
	return a
}

// MatchProperties implements core.PropertyMatcher.
func (c *Client) MatchProperties(ctx context.Context, q core.PropertyQuery) (core.PropertyMatches, error) {
	texts := q.Texts
	if texts == nil {
		texts = []string{}
	}
	var out MatchWire
	problems, err := c.call(ctx, http.MethodPost, PathMatch, nil, MatchRequest{Type: q.Type, Texts: texts}, &out)
	if err != nil {
		return core.PropertyMatches{}, err
	}
	m := out.matches()
	m.Problems = problems
	return m, nil
}

// DBStatus implements core.SchemaStatus: the database the API serves.
func (c *Client) DBStatus(ctx context.Context) (core.DBInfo, error) {
	var out core.DBInfo
	_, err := c.call(ctx, http.MethodGet, PathStatus, nil, nil, &out)
	return out, err
}

// unavailable is how a broken transport reports: the database is not
// reachable (exit 4), never a bug.
func (c *Client) unavailable(why string) error {
	return contract.Fail(contract.ExitUnavailable, "db.unavailable",
		"the schema API is not available: "+why, "start it with: domainforge serve")
}

func (c *Client) timeout() time.Duration {
	if c.Timeout > 0 {
		return c.Timeout
	}
	return CallTimeout
}

// failed reports a transport error: the caller's own cancellation as it
// is, our deadline as the API not answering in time, anything else as
// unavailable.
func (c *Client) failed(parent, ctx context.Context, what string) error {
	if parent.Err() != nil {
		return contract.Cancelled(parent.Err())
	}
	if ctx.Err() != nil {
		return contract.Fail(contract.ExitUnavailable, "db.unavailable",
			"the schema API did not answer within "+c.timeout().String(),
			"check that domainforge serve is running and its embeddings server answers; then run the command again")
	}
	return c.unavailable(what)
}

// call sends one request and decodes the envelope's data into out. A
// failure envelope comes back as the *contract.Error it was.
func (c *Client) call(parent context.Context, method, path string, query url.Values, body, out any) ([]contract.Problem, error) {
	ctx, cancel := context.WithTimeout(parent, c.timeout())
	defer cancel()
	return c.callIn(parent, ctx, method, path, query, body, out)
}

// callIn is call under ctx, the call's deadline (derived from parent,
// the caller's context): a chunked lookup shares one across its requests.
func (c *Client) callIn(parent, ctx context.Context, method, path string, query url.Values, body, out any) ([]contract.Problem, error) {
	u := c.Base + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, c.unavailable("cannot encode the request")
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return nil, c.unavailable("bad API address")
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{} // its own: never http.DefaultClient's settings
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, c.failed(parent, ctx, "the request failed")
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxResponse+1))
	switch {
	case err != nil:
		return nil, c.failed(parent, ctx, "reading the response failed")
	case len(raw) > MaxResponse:
		return nil, c.unavailable("the response is over " + strconv.Itoa(MaxResponse) + " bytes")
	}
	var env struct {
		OK       *bool              `json:"ok"`
		Data     json.RawMessage    `json:"data"`
		Problems []contract.Problem `json:"problems"`
	}
	if err := json.Unmarshal(raw, &env); err != nil || env.OK == nil {
		return nil, c.unavailable("the response is not an envelope (HTTP " + strconv.Itoa(resp.StatusCode) + ")")
	}
	if !*env.OK {
		exit, err := strconv.Atoi(resp.Header.Get(ExitHeader))
		if err != nil || exit <= 0 || len(env.Problems) == 0 {
			return nil, c.unavailable("a failure without an exit code or problems")
		}
		if exit == contract.ExitInternal {
			// A bug on the server is not one here: the API failed.
			return nil, c.unavailable("the server failed (HTTP " + strconv.Itoa(resp.StatusCode) + ")")
		}
		return nil, &contract.Error{Exit: exit, Problems: env.Problems}
	}
	if err := json.Unmarshal(env.Data, out); err != nil {
		return nil, c.unavailable("the response data does not decode")
	}
	return env.Problems, nil
}
