package schemaapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
)

// Client is a core.SchemaDB (and PropertyMatcher and SchemaStatus) that
// calls the schema API at Base, e.g. http://127.0.0.1:8765/api/schema. In
// the browser net/http uses fetch, which yields to the event loop, so it
// must run off a js.FuncOf callback (the bridge's Run goroutine does).
type Client struct {
	Base string
	HTTP *http.Client // nil: http.DefaultClient
}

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

// Lookup implements core.SchemaDB.
func (c *Client) Lookup(ctx context.Context, ids []string) (core.TermSet, error) {
	if ids == nil {
		ids = []string{}
	}
	var out TermSetWire
	if _, err := c.call(ctx, http.MethodPost, PathLookup, nil, LookupRequest{IDs: ids}, &out); err != nil {
		return core.TermSet{}, err
	}
	return out.termSet(), nil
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

// call sends one request and decodes the envelope's data into out. A
// failure envelope comes back as the *contract.Error it was.
func (c *Client) call(ctx context.Context, method, path string, query url.Values, body, out any) ([]contract.Problem, error) {
	u := c.Base + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("encode the request: %w", err)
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
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, c.unavailable("the request failed")
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxResponse+1))
	switch {
	case err != nil:
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, c.unavailable("reading the response failed")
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
		return nil, &contract.Error{Exit: exit, Problems: env.Problems}
	}
	if err := json.Unmarshal(env.Data, out); err != nil {
		return nil, c.unavailable("the response data does not decode")
	}
	return env.Problems, nil
}
