//go:build !js

package assets

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/SandwichLabs/domainforge/internal/config"
	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/schemadb"
)

// The github:// source (docs/schema-db.md, From a GitHub release): the
// database is published as assets of one release, tagged db-v1.
const (
	defaultGitHubAPI = "https://api.github.com"
	// maxReleaseJSON caps each JSON body the API returns (the release, a
	// page of its assets).
	maxReleaseJSON = 4 << 20
	// maxReleaseAssets caps the assets one release may list (GitHub's own
	// limit is 1000).
	maxReleaseAssets = 1000
	// assetsPerPage is the asset list's page size (GitHub's most).
	assetsPerPage = 100
	// maxAssetName: a longer name is never a database or the manifest.
	maxAssetName = 255
	// maxManifest caps the manifest, as for any source.
	maxManifest = 1 << 20
	// maxRedirects is how many redirects one request may follow.
	maxRedirects = 5
	// ghTimeout bounds gh auth token.
	ghTimeout = 5 * time.Second
	// maxGHOutput caps what gh auth token may print.
	maxGHOutput = 4 << 10
)

// gitHubTag is the release that holds format v<FormatVersion>.
var gitHubTag = "db-v" + strconv.Itoa(schemadb.FormatVersion)

// gitHub is the Manager's GitHub client: the API base, a client that keeps
// the token on the API's origin only, and the token lookup.
type gitHub struct {
	api    *url.URL
	client *http.Client
	token  func(context.Context) string
}

func newGitHub(opts Options) gitHub {
	api, err := url.Parse(strings.TrimSuffix(opts.GitHubAPI, "/"))
	if opts.GitHubAPI == "" || err != nil {
		api, _ = url.Parse(defaultGitHubAPI)
	}
	token := opts.GitHubToken
	if token == nil {
		token = envOrGHToken(os.Getenv, func(ctx context.Context) string { return ghAuthToken(ctx, "gh", ghTimeout) })
	}
	g := gitHub{api: api, token: token}
	g.client = &http.Client{Timeout: 30 * time.Minute, Transport: opts.GitHubTransport, CheckRedirect: g.checkRedirect}
	return g
}

// envOrGHToken is the default token lookup: the first of GH_TOKEN,
// GITHUB_TOKEN, then gh (run only when neither variable gave a token).
func envOrGHToken(getenv func(string) string, gh func(context.Context) string) func(context.Context) string {
	return func(ctx context.Context) string {
		for _, v := range []string{"GH_TOKEN", "GITHUB_TOKEN"} {
			if t := cleanToken(getenv(v)); t != "" {
				return t
			}
		}
		return gh(ctx)
	}
}

// ghAuthToken runs bin auth token --hostname github.com with a timeout and
// stderr discarded. A failure, an empty result or one with control
// characters means no token, never an error.
func ghAuthToken(ctx context.Context, bin string, timeout time.Duration) string {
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
	return cleanToken(out.buf.String())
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

// cleanToken trims a token; one holding a control character or a space
// inside it is no token.
func cleanToken(s string) string {
	s = strings.TrimSpace(s)
	if strings.IndexFunc(s, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) >= 0 {
		return ""
	}
	return s
}

// origin is a URL's scheme and host (with its port), lower case.
func origin(u *url.URL) string { return strings.ToLower(u.Scheme + "://" + u.Host) }

// checkRedirect follows https redirects only, at most maxRedirects, and
// drops Authorization once any hop has left the API's origin: the client
// copies the first request's headers onto every hop, so each hop checks
// the whole chain and the token never comes back.
func (g gitHub) checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) > maxRedirects {
		return fmt.Errorf("refused a redirect past %d hops", maxRedirects)
	}
	if req.URL.Scheme != "https" {
		return errors.New("refused a redirect that is not https")
	}
	api := origin(g.api)
	off := origin(req.URL) != api
	for _, v := range via {
		off = off || origin(v.URL) != api
	}
	if off {
		req.Header.Del("Authorization")
	}
	return nil
}

// ghRelease is the part of GitHub's release object read here: its id. Its
// embedded assets list is not trusted to be complete; ghAssets pages
// through the release's assets instead.
type ghRelease struct {
	ID int64 `json:"id"`
}

type ghAsset struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	State string `json:"state"`
}

// ghSource is one github://OWNER/REPO pull: what messages name it by.
type ghSource struct {
	owner, repo, token string
}

func (s ghSource) String() string {
	return "github://" + s.owner + "/" + s.repo + " (release " + gitHubTag + ")"
}

// gitHubRelease resolves a version from the db-v1 release: the form, then
// --offline, then the release, its assets page by page, then its manifest.
func (m *Manager) gitHubRelease(ctx context.Context, version string) (schemadb.Release, source, error) {
	owner, repo, err := config.ParseGitHub(m.cfg.DB.URL)
	if err != nil {
		return schemadb.Release{}, source{}, err
	}
	s := ghSource{owner: owner, repo: repo}
	if m.cfg.Offline {
		return schemadb.Release{}, source{}, contract.Fail(contract.ExitUnavailable, "offline",
			"cannot download from "+s.String()+" with --offline", "run again without --offline")
	}
	s.token = m.gh.token(ctx)

	var rel ghRelease
	if err := m.ghJSON(ctx, s, "/repos/"+owner+"/"+repo+"/releases/tags/"+gitHubTag, "the release", &rel); err != nil {
		return schemadb.Release{}, source{}, err
	}
	if rel.ID <= 0 {
		return schemadb.Release{}, source{}, badRelease(s, "it has no numeric id")
	}
	assets, err := m.ghAssets(ctx, s, rel.ID)
	if err != nil {
		return schemadb.Release{}, source{}, err
	}
	// Only uploaded assets count: a failed upload leaves a starter one.
	uploaded := map[string]int64{}
	for _, a := range assets {
		if a.State != "uploaded" || a.ID <= 0 || a.Name == "" || len(a.Name) > maxAssetName {
			continue
		}
		if _, dup := uploaded[a.Name]; !dup {
			uploaded[a.Name] = a.ID
		}
	}
	m.log.Debug("read the database release", "source", "github://"+owner+"/"+repo, "tag", gitHubTag,
		"assets", len(assets), "uploaded", len(uploaded))

	manID, ok := uploaded[schemadb.ManifestName]
	if !ok {
		return schemadb.Release{}, source{}, contract.Fail(contract.ExitUnavailable, "db.bad_manifest",
			fmt.Sprintf("%s has no uploaded %s", s, schemadb.ManifestName),
			"try again in a moment: a publish replaces the manifest by deleting it first")
	}
	mr, _, err := m.ghAsset(ctx, s, manID, schemadb.ManifestName)
	if err != nil {
		return schemadb.Release{}, source{}, err
	}
	var man schemadb.Manifest
	err = json.NewDecoder(io.LimitReader(mr, maxManifest)).Decode(&man)
	_ = mr.Close()
	if err != nil {
		return schemadb.Release{}, source{}, contract.Fail(contract.ExitUnavailable, "db.bad_manifest",
			fmt.Sprintf("cannot read the database manifest of %s: %v", s, redactErr(err)), "")
	}
	// Every database the manifest lists must be a plain asset name of an
	// uploaded asset of this release, not only the one pulled.
	for _, d := range man.Databases {
		if d.Path == "" || strings.ContainsAny(d.Path, `/\`) || strings.Contains(d.Path, "..") {
			return schemadb.Release{}, source{}, contract.Fail(contract.ExitUnavailable, "db.bad_manifest",
				fmt.Sprintf("the manifest of %s has a path that is not a plain asset name: %q", s, d.Path), "")
		}
		if _, ok := uploaded[d.Path]; !ok {
			return schemadb.Release{}, source{}, contract.Fail(contract.ExitUnavailable, "db.bad_manifest",
				fmt.Sprintf("the manifest of %s names %q, which is not an uploaded asset of the release", s, d.Path), "")
		}
	}
	found, err := find(man, version)
	if err != nil {
		return schemadb.Release{}, source{}, err
	}
	id := uploaded[found.Path]
	return found, source{
		open: func(ctx context.Context) (io.ReadCloser, int64, error) {
			return m.ghAsset(ctx, s, id, found.Path)
		},
		shown: "github://" + owner + "/" + repo + " (release " + gitHubTag + ", " + found.Path + ")",
		// Decided by the manifest's path: the asset URL has no suffix.
		zst: strings.HasSuffix(found.Path, ".zst"),
	}, nil
}

// ghJSON reads an API path's JSON into dst, its body capped at
// maxReleaseJSON.
func (m *Manager) ghJSON(ctx context.Context, s ghSource, p, what string, dst any) error {
	body, _, err := m.ghGet(ctx, s, p, "application/vnd.github+json", what)
	if err != nil {
		return err
	}
	raw, err := io.ReadAll(io.LimitReader(body, maxReleaseJSON+1))
	_ = body.Close()
	if err != nil {
		return contract.Fail(contract.ExitUnavailable, "download.failed",
			fmt.Sprintf("cannot read %s of %s: %v", what, s, redactErr(err)), "check the network")
	}
	if len(raw) > maxReleaseJSON {
		return badRelease(s, what+" is over 4 MiB")
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return badRelease(s, what+" does not read: "+err.Error())
	}
	return nil
}

// ghAssets lists a release's assets, assetsPerPage a page, at most
// maxReleaseAssets in all: a full last page is followed by one more
// request, and any asset on it is over the cap.
func (m *Manager) ghAssets(ctx context.Context, s ghSource, id int64) ([]ghAsset, error) {
	var all []ghAsset
	for page := 1; ; page++ {
		var got []ghAsset
		p := fmt.Sprintf("/repos/%s/%s/releases/%d/assets?per_page=%d&page=%d", s.owner, s.repo, id, assetsPerPage, page)
		if err := m.ghJSON(ctx, s, p, "the release's assets", &got); err != nil {
			return nil, err
		}
		if len(all)+len(got) > maxReleaseAssets || len(got) > assetsPerPage {
			return nil, badRelease(s, fmt.Sprintf("it lists over %d assets", maxReleaseAssets))
		}
		all = append(all, got...)
		if len(got) < assetsPerPage {
			return all, nil
		}
	}
}

func badRelease(s ghSource, why string) error {
	return contract.Fail(contract.ExitUnavailable, "db.bad_manifest", fmt.Sprintf("cannot read %s: %s", s, why), "")
}

// ghAsset downloads an asset by its numeric id, from the API (never from
// a URL the release lists).
func (m *Manager) ghAsset(ctx context.Context, s ghSource, id int64, name string) (io.ReadCloser, int64, error) {
	return m.ghGet(ctx, s, "/repos/"+s.owner+"/"+s.repo+"/releases/assets/"+strconv.FormatInt(id, 10),
		"application/octet-stream", name)
}

// ghGet requests an API path, the token sent as a bearer to the API's
// origin only, and returns the body of a 200.
func (m *Manager) ghGet(ctx context.Context, s ghSource, p, accept, what string) (io.ReadCloser, int64, error) {
	u := *m.gh.api
	p, u.RawQuery, _ = strings.Cut(p, "?")
	u.Path = strings.TrimSuffix(u.Path, "/") + p
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, 0, fmt.Errorf("request %s %s: %w", s, what, redactErr(err))
	}
	req.Header.Set("User-Agent", "domainforge/"+m.build)
	req.Header.Set("Accept", accept)
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if s.token != "" {
		req.Header.Set("Authorization", "Bearer "+s.token)
	}
	resp, err := m.gh.client.Do(req)
	if err != nil {
		return nil, 0, contract.Fail(contract.ExitUnavailable, "download.failed",
			fmt.Sprintf("cannot download %s of %s: %v", what, s, redactErr(err)), "check the network")
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		return nil, 0, m.ghFailure(resp, s, what)
	}
	return resp.Body, resp.ContentLength, nil
}

// ghFailure maps a response that is not 200, in the documented order. The
// unauthorized rules apply to an answer from the API's origin; a storage
// host's error is the status.
func (m *Manager) ghFailure(resp *http.Response, s ghSource, what string) error {
	st := resp.StatusCode
	h := resp.Header
	fromAPI := resp.Request != nil && origin(resp.Request.URL) == origin(m.gh.api)
	sent := s.token != ""
	limited := (st == http.StatusForbidden || st == http.StatusTooManyRequests) && strings.TrimSpace(h.Get("X-RateLimit-Remaining")) == "0"
	retry := st == http.StatusTooManyRequests && h.Get("Retry-After") != ""
	ownerRepo := s.owner + "/" + s.repo
	unauthorized := func(hint string) error {
		return contract.Fail(contract.ExitUnavailable, "db.unauthorized",
			fmt.Sprintf("cannot read %s: HTTP %d", s, st), hint)
	}
	switch {
	case limited || retry:
		return contract.Fail(contract.ExitUnavailable, "download.failed",
			fmt.Sprintf("cannot read %s: the GitHub API rate limit is reached; %s", s, resetsAt(h, time.Now())),
			"wait, or set GH_TOKEN (a token has a higher limit)")
	case fromAPI && st == http.StatusUnauthorized && sent:
		return unauthorized("the token is invalid or expired")
	case fromAPI && !sent && (st == http.StatusUnauthorized || st == http.StatusForbidden || st == http.StatusNotFound):
		return unauthorized("set GH_TOKEN, or sign in with gh auth login (a private repository needs a token that can read it)")
	case fromAPI && sent && (st == http.StatusForbidden || st == http.StatusNotFound):
		return unauthorized("the token cannot read " + ownerRepo +
			" (fine-grained tokens need Contents: read; SAML SSO needs the token authorised), or the repository has no release " + gitHubTag)
	}
	return contract.Fail(contract.ExitUnavailable, "download.failed",
		fmt.Sprintf("cannot download %s of %s: HTTP %d", what, s, st), "check db.url and try again")
}

// resetsAt says when a rate limit resets, from Retry-After (seconds or an
// HTTP date) or X-RateLimit-Reset (Unix seconds). A value out of range or
// unreadable is not repeated.
func resetsAt(h http.Header, now time.Time) string {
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
