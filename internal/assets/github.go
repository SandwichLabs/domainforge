//go:build !js

package assets

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/SandwichLabs/domainforge/internal/config"
	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/ghrelease"
	"github.com/SandwichLabs/domainforge/internal/schemadb"
)

// The github:// source (docs/schema-db.md, From a GitHub release): the
// database is published as assets of one release, tagged db-v1.
const (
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
	maxRedirects = ghrelease.MaxRedirects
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
		api, _ = url.Parse(ghrelease.DefaultAPI)
	}
	token := opts.GitHubToken
	if token == nil {
		token = ghrelease.DefaultToken(os.Getenv)
	}
	g := gitHub{api: api, token: token}
	g.client = &http.Client{Timeout: 30 * time.Minute, Transport: opts.GitHubTransport, CheckRedirect: ghrelease.CheckRedirect(api)}
	return g
}

// The shared client's pieces (internal/ghrelease), under the names this
// package's tests use.
func envOrGHToken(getenv func(string) string, gh func(context.Context) string) func(context.Context) string {
	return ghrelease.EnvOrGH(getenv, gh)
}

func ghAuthToken(ctx context.Context, bin string, timeout time.Duration) string {
	return ghrelease.GHAuthToken(ctx, bin, timeout)
}

func cleanToken(s string) string { return ghrelease.CleanToken(s) }

func origin(u *url.URL) string { return ghrelease.Origin(u) }

func resetsAt(h http.Header, now time.Time) string { return ghrelease.ResetsAt(h, now) }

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
	if err := m.ghJSON(ctx, s, ghrelease.ReleaseByTag(owner, repo, gitHubTag), "the release", &rel); err != nil {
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
	return m.ghGet(ctx, s, ghrelease.Asset(s.owner, s.repo, id), "application/octet-stream", name)
}

// ghGet requests an API path, the token sent as a bearer to the API's
// origin only, and returns the body of a 200.
func (m *Manager) ghGet(ctx context.Context, s ghSource, p, accept, what string) (io.ReadCloser, int64, error) {
	req, err := ghrelease.NewRequest(ctx, m.gh.api, p, accept, "domainforge/"+m.build, s.token)
	if err != nil {
		return nil, 0, fmt.Errorf("request %s %s: %w", s, what, redactErr(err))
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

// ghFailure maps a response that is not 200, in the documented order
// (ghrelease.Classify). The unauthorized rules apply to an answer from the
// API's origin; a storage host's error is the status.
func (m *Manager) ghFailure(resp *http.Response, s ghSource, what string) error {
	f := ghrelease.Classify(resp, m.gh.api, s.token != "", time.Now())
	unauthorized := func(hint string) error {
		return contract.Fail(contract.ExitUnavailable, "db.unauthorized",
			fmt.Sprintf("cannot read %s: HTTP %d", s, f.Status), hint)
	}
	switch f.Kind {
	case ghrelease.RateLimited:
		return contract.Fail(contract.ExitUnavailable, "download.failed",
			fmt.Sprintf("cannot read %s: the GitHub API rate limit is reached; %s", s, f.Reset),
			"wait, or set GH_TOKEN (a token has a higher limit)")
	case ghrelease.BadToken:
		return unauthorized("the token is invalid or expired")
	case ghrelease.NeedToken:
		return unauthorized("set GH_TOKEN, or sign in with gh auth login (a private repository needs a token that can read it)")
	case ghrelease.CannotRead:
		return unauthorized("the token cannot read " + s.owner + "/" + s.repo +
			" (fine-grained tokens need Contents: read; SAML SSO needs the token authorised), or the repository has no release " + gitHubTag)
	}
	return contract.Fail(contract.ExitUnavailable, "download.failed",
		fmt.Sprintf("cannot download %s of %s: HTTP %d", what, s, f.Status), "check db.url and try again")
}
