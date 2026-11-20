package schemaapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
)

// Handler serves d.Schema (and d.Assets for status) at the paths above,
// relative to where it is mounted (http.StripPrefix). Search, show, tree
// and status run the core operations, so their envelopes are the CLI's;
// lookup and match call the seam and use the wire types. d.Schema must
// never download a database (domainforge serve builds it with
// db.auto_pull off).
func Handler(d core.Deps) http.Handler {
	h := &handler{d: d, slots: make(chan struct{}, MaxConcurrent)}
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+PathSearch, h.search)
	mux.HandleFunc("GET "+PathShow, h.show)
	mux.HandleFunc("GET "+PathTree, h.tree)
	mux.HandleFunc("GET "+PathStatus, h.status)
	mux.HandleFunc("POST "+PathLookup, h.lookup)
	mux.HandleFunc("POST "+PathMatch, h.match)
	return h.sameOrigin(h.limit(mux))
}

// sameOrigin refuses a request another site's page sent (api.forbidden,
// 403) before it takes a slot: a Sec-Fetch-Site other than same-origin or
// none (typed into the address bar), or an Origin other than this
// server's own ("null" included). A request with neither header (curl, a
// test) is not a browser's cross-site one.
func (h *handler) sameOrigin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
			h.fail(w, forbidden("a request from another site ("+site+")"))
			return
		}
		if origin, ok := r.Header["Origin"]; ok && !sameHost(origin, r.Host) {
			h.fail(w, forbidden("a request from another origin"))
			return
		}
		next.ServeHTTP(w, r)
	})
}

// sameHost reports whether the one Origin names the request's own host and
// port. The scheme is not compared: behind a TLS-terminating proxy the page
// is https and the request reaches us as http. "null" has no host.
func sameHost(origin []string, host string) bool {
	if len(origin) != 1 {
		return false
	}
	u, err := url.Parse(origin[0])
	if err != nil || u.Host == "" || u.Scheme == "" || u.Path != "" || u.User != nil {
		return false
	}
	return strings.EqualFold(u.Host, host)
}

func forbidden(what string) error {
	return contract.Fail(contract.ExitUsage, "api.forbidden",
		"the schema API refuses "+what+": it serves the playground's own page only", "")
}

type handler struct {
	d     core.Deps
	slots chan struct{}
}

// RequestTimeout bounds one request (a query embedding has 15 s of its
// own), so a hung embeddings server cannot hold a slot, or the browser's
// one-at-a-time queue, for long.
const RequestTimeout = 20 * time.Second

// limit bounds the requests in flight: a slow embeddings server must not
// pile up work.
func (h *handler) limit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case h.slots <- struct{}{}:
			defer func() { <-h.slots }()
			ctx, cancel := context.WithTimeout(r.Context(), RequestTimeout)
			defer cancel()
			next.ServeHTTP(w, r.WithContext(ctx))
		default:
			h.fail(w, contract.Fail(contract.ExitUnavailable, "api.busy",
				"the schema API is busy; try again", ""))
		}
	})
}

func tooLarge(what string, limit int) error {
	return contract.Fail(contract.ExitUsage, "api.too_large",
		fmt.Sprintf("%s is over %d", what, limit), "")
}

func badRequest(msg string) error {
	return contract.Fail(contract.ExitUsage, "api.bad_request", msg, "")
}

// params reads query parameters, each capped at MaxQuery bytes, keeping
// the first error.
type params struct {
	r   *http.Request
	err error
}

func (p *params) str(name string) string {
	v := p.r.URL.Query().Get(name)
	if p.err == nil && len(v) > MaxQuery {
		p.err = tooLarge(name+" ("+strconv.Itoa(len(v))+" bytes)", MaxQuery)
	}
	return v
}

func (p *params) int(name string) int {
	v := p.str(name)
	if p.err != nil || v == "" {
		return 0
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		p.err = badRequest(name + " must be a whole number")
	}
	return n
}

func (p *params) bool(name string) bool {
	v := p.str(name)
	if p.err != nil || v == "" {
		return false
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		p.err = badRequest(name + " must be true or false")
	}
	return b
}

func (h *handler) search(w http.ResponseWriter, r *http.Request) {
	p := &params{r: r}
	q := core.SearchQuery{
		Text: p.str("q"), Limit: p.int("limit"), Mode: p.str("mode"), Scope: p.str("scope"),
		Sub: p.str("sub"), Pending: p.bool("pending"), Why: p.bool("why"),
	}
	if p.err != nil {
		h.fail(w, p.err)
		return
	}
	res, err := core.SearchSeam(r.Context(), h.d, q)
	writeResult(w, h.d.Log, res, err)
}

func (h *handler) show(w http.ResponseWriter, r *http.Request) {
	p := &params{r: r}
	id := p.str("id")
	if p.err != nil {
		h.fail(w, p.err)
		return
	}
	env, err := core.SchemaShow().Envelope(r.Context(), h.d, core.SchemaShowIn{ID: id})
	writeEnvelope(w, h.d.Log, env, err)
}

func (h *handler) tree(w http.ResponseWriter, r *http.Request) {
	p := &params{r: r}
	id, depth := p.str("id"), p.int("depth")
	if p.err != nil {
		h.fail(w, p.err)
		return
	}
	env, err := core.SchemaTree().Envelope(r.Context(), h.d, core.SchemaTreeIn{ID: id, Depth: depth})
	writeEnvelope(w, h.d.Log, env, err)
}

// status is db status, with the server's paths left out.
func (h *handler) status(w http.ResponseWriter, r *http.Request) {
	env, err := core.DBStatus().Envelope(r.Context(), h.d, core.EmptyIn{})
	if env.Data != nil {
		env.Data.Dir = ""
		inst := make([]core.DBInstall, len(env.Data.Installed))
		for i, in := range env.Data.Installed {
			in.Path = ""
			inst[i] = in
		}
		env.Data.Installed = inst
	}
	writeEnvelope(w, h.d.Log, env, err)
}

func (h *handler) lookup(w http.ResponseWriter, r *http.Request) {
	var req LookupRequest
	if err := readJSON(r, &req); err != nil {
		h.fail(w, err)
		return
	}
	if len(req.IDs) > MaxIDs {
		h.fail(w, tooLarge("ids ("+strconv.Itoa(len(req.IDs))+")", MaxIDs))
		return
	}
	for _, id := range req.IDs {
		if len(id) > MaxQuery {
			h.fail(w, tooLarge("an id ("+strconv.Itoa(len(id))+" bytes)", MaxQuery))
			return
		}
	}
	if h.d.Schema == nil {
		h.fail(w, contract.Fail(contract.ExitUnavailable, core.CodeDBUnavailable, "the server has no schema.org database", ""))
		return
	}
	set, err := h.d.Schema.Lookup(r.Context(), req.IDs)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeEnvelope(w, h.d.Log, contract.Success(termSetWire(set), nil, nil), nil)
}

func (h *handler) match(w http.ResponseWriter, r *http.Request) {
	var req MatchRequest
	if err := readJSON(r, &req); err != nil {
		h.fail(w, err)
		return
	}
	if len(req.Type) > MaxQuery {
		h.fail(w, tooLarge("type ("+strconv.Itoa(len(req.Type))+" bytes)", MaxQuery))
		return
	}
	if len(req.Texts) > MaxTexts {
		h.fail(w, tooLarge("texts ("+strconv.Itoa(len(req.Texts))+")", MaxTexts))
		return
	}
	for _, t := range req.Texts {
		if len(t) > MaxText {
			h.fail(w, tooLarge("a text ("+strconv.Itoa(len(t))+" bytes)", MaxText))
			return
		}
	}
	m, ok := h.d.Schema.(core.PropertyMatcher)
	if !ok {
		h.fail(w, contract.Fail(contract.ExitUnavailable, core.CodeDBUnavailable,
			"this schema.org source cannot list a type's properties", "use the domainforge CLI"))
		return
	}
	res, err := m.MatchProperties(r.Context(), core.PropertyQuery{Type: req.Type, Texts: req.Texts})
	if err != nil {
		h.fail(w, err)
		return
	}
	writeEnvelope(w, h.d.Log, contract.Success(matchWire(res), res.Problems, nil), nil)
}

// readJSON decodes a JSON body of at most MaxBody bytes.
func readJSON(r *http.Request, v any) error {
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		return contract.Fail(contract.ExitUsage, "api.bad_request", "the body must be application/json", "")
	}
	b, err := io.ReadAll(io.LimitReader(r.Body, MaxBody+1))
	if err != nil {
		return badRequest("cannot read the body")
	}
	if len(b) > MaxBody {
		return tooLarge("the body", MaxBody)
	}
	if err := json.Unmarshal(b, v); err != nil {
		return badRequest("the body is not valid JSON: " + err.Error())
	}
	return nil
}

func writeResult[T any](w http.ResponseWriter, log *slog.Logger, res core.Result[T], err error) {
	if err != nil {
		writeEnvelope(w, log, contract.Failure[T](err), err)
		return
	}
	writeEnvelope(w, log, contract.Success(res.Data, res.Problems, res.Next), nil)
}

func (h *handler) fail(w http.ResponseWriter, err error) {
	writeEnvelope(w, h.d.Log, contract.Failure[struct{}](err), err)
}

// statusOf maps an exit code to an HTTP status.
func statusOf(exit int, problems []contract.Problem) int {
	switch exit {
	case contract.ExitOK:
		return http.StatusOK
	case contract.ExitUsage:
		if len(problems) > 0 {
			switch problems[0].Code {
			case "api.too_large":
				return http.StatusRequestEntityTooLarge
			case "api.forbidden":
				return http.StatusForbidden
			}
		}
		return http.StatusBadRequest
	case contract.ExitNotFound:
		return http.StatusNotFound
	case contract.ExitUnavailable:
		return http.StatusServiceUnavailable
	case contract.ExitInvalid:
		return http.StatusUnprocessableEntity
	case contract.ExitConflict:
		return http.StatusConflict
	}
	return http.StatusInternalServerError
}

// serverFailed is what an untyped error (a bug, or a cancelled request)
// becomes on the wire: the API is unavailable, with a generic message, so
// no exit 70 and no internal error text ever reaches a client.
func serverFailed() error {
	return contract.Fail(contract.ExitUnavailable, core.CodeDBUnavailable,
		"the schema API failed on the server; its log has the details", "run the command again")
}

func writeEnvelope[T any](w http.ResponseWriter, log *slog.Logger, env contract.Envelope[T], err error) {
	exit := contract.ExitCode(err)
	if exit == contract.ExitInternal {
		if log != nil && !errors.Is(err, context.Canceled) {
			log.Error("schema API request failed", "error", err)
		}
		err = serverFailed()
		env, exit = contract.Failure[T](err), contract.ExitUnavailable
	}
	b, merr := json.Marshal(env)
	if merr != nil {
		if log != nil {
			log.Error("schema API response does not encode", "error", merr)
		}
		exit, b = contract.ExitUnavailable, []byte(`{"ok":false,"data":null,"problems":[{"code":"db.unavailable","severity":"error","message":"the schema API failed on the server; its log has the details"}],"next":[]}`)
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set(ExitHeader, strconv.Itoa(exit))
	w.WriteHeader(statusOf(exit, env.Problems))
	_, _ = w.Write(b)
}
