package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// The pinned tla2tools.jar: TLC2 2026.11.19 (rev bc1b506), first published
// as the TLA+ v1.8.0 release asset. Upstream's v1.8.0 is a prerelease whose
// asset is replaced in place (issue #117), so the exact jar is mirrored as
// the asset mirrorAsset of this repository's release mirrorTag (task
// tools:mirror uploads it) and downloaded from there. The SHA-256 pin keeps
// TLC's version, and so scripts/tla-expect.txt's counts, where they are.
const (
	jarSHA256   = "fdffef247f563ef6edbfd44958d2a82db79e7564e07cb673262d896353fa6713"
	mirrorOwner = "SandwichLabs"
	mirrorRepo  = "domainforge"
	mirrorTag   = "tools-v1"
	mirrorAsset = "tla2tools.jar"
	gitHubAPI   = "https://api.github.com"
	// maxJar caps the download: the jar is about 6 MiB.
	maxJar = 64 << 20
	// maxReleaseJSON caps the release object.
	maxReleaseJSON = 4 << 20
	// maxRedirects is how many redirects one request may follow.
	maxRedirects = 5
)

// jarHint is what every jar error ends with: the two ways on without one.
const jarHint = "set TLA2TOOLS_JAR to a copy with the pinned SHA-256, or run task tla:check:go (the Go checker, no Java)"

// jarSource is where a missing jar comes from: the mirror release, through
// the GitHub API at api (the token sent to that origin only).
type jarSource struct {
	api    string
	client *http.Client
	token  func(context.Context) string
}

// defaultJarSource is the mirror on github.com, its token GH_TOKEN, then
// GITHUB_TOKEN, then gh auth token (as the db's github:// source).
func defaultJarSource(getenv func(string) string) jarSource {
	s := jarSource{api: gitHubAPI, token: func(ctx context.Context) string {
		for _, v := range []string{"GH_TOKEN", "GITHUB_TOKEN"} {
			if t := cleanToken(getenv(v)); t != "" {
				return t
			}
		}
		return ghAuthToken(ctx)
	}}
	s.client = &http.Client{Timeout: 5 * time.Minute, CheckRedirect: s.checkRedirect}
	return s
}

// jarCache is the shared copy every checkout uses:
// <user cache dir>/domainforge-tla/<sha256>/tla2tools.jar.
func jarCache(getenv func(string) string, sha string) (string, error) {
	dir := getenv("XDG_CACHE_HOME")
	if dir == "" {
		var err error
		if dir, err = os.UserCacheDir(); err != nil {
			return "", fmt.Errorf("no cache directory for tla2tools.jar (%w): %s", err, jarHint)
		}
	}
	return filepath.Join(dir, "domainforge-tla", sha, "tla2tools.jar"), nil
}

// resolveJar is the jar TLC runs, one whose SHA-256 is want (jarSHA256).
// TLA2TOOLS_JAR (explicit) wins: a file there must have it; a missing one
// is downloaded to it. Otherwise the shared cache, seeded from
// <root>/data/tla/tla2tools.jar when that copy has it, else downloaded.
func resolveJar(ctx context.Context, want, explicit, cache, root string, src jarSource, stdout io.Writer) (string, error) {
	if explicit != "" {
		sum, err := fileSHA256(explicit)
		switch {
		case err == nil && sum == want:
			return explicit, nil
		case err == nil:
			return "", fmt.Errorf("TLA2TOOLS_JAR=%s has SHA-256 %s, not the pinned %s: %s", explicit, sum, want, jarHint)
		case !errors.Is(err, os.ErrNotExist):
			return "", fmt.Errorf("cannot read TLA2TOOLS_JAR=%s: %w", explicit, err)
		}
		return explicit, fetchJar(ctx, src, want, explicit, stdout)
	}
	if sum, err := fileSHA256(cache); err == nil && sum == want {
		return cache, nil
	}
	legacy := filepath.Join(root, "data", "tla", "tla2tools.jar")
	if sum, err := fileSHA256(legacy); err == nil && sum == want {
		if err := installJar(cache, func(f *os.File) error {
			in, err := os.Open(legacy)
			if err != nil {
				return err
			}
			defer in.Close()
			_, err = io.Copy(f, in)
			return err
		}); err != nil {
			return "", fmt.Errorf("cannot copy %s into the cache %s: %w", legacy, cache, err)
		}
		return cache, nil
	}
	return cache, fetchJar(ctx, src, want, cache, stdout)
}

// fetchJar downloads the mirrored jar to dst through a temporary file
// beside it, checks its SHA-256, then renames it into place.
func fetchJar(ctx context.Context, src jarSource, want, dst string, stdout io.Writer) error {
	fmt.Fprintf(stdout, "tla:check: downloading %s from the release %s of github.com/%s/%s into %s\n", mirrorAsset, mirrorTag, mirrorOwner, mirrorRepo, dst)
	err := installJar(dst, func(f *os.File) error {
		var err error
		for attempt := range 3 {
			if attempt > 0 {
				if _, err := f.Seek(0, io.SeekStart); err != nil {
					return err
				}
				if err := f.Truncate(0); err != nil {
					return err
				}
			}
			var retry bool
			if retry, err = src.download(ctx, f); err == nil || !retry || ctx.Err() != nil {
				break
			}
		}
		if err != nil {
			return err
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return err
		}
		h := sha256.New()
		if _, err := io.Copy(h, f); err != nil {
			return err
		}
		if sum := hex.EncodeToString(h.Sum(nil)); sum != want {
			return fmt.Errorf("the downloaded jar has SHA-256 %s, not the pinned %s", sum, want)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("cannot download tla2tools.jar: %w; %s", err, jarHint)
	}
	return nil
}

// installJar writes dst through fill on a temporary file in dst's
// directory (made if missing), renamed over dst only when fill succeeded.
func installJar(dst string, fill func(*os.File) error) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".tla2tools-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	err = fill(tmp)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), dst)
}

// download writes the mirror's asset to f: the release by its tag, then
// the asset by its id. retry says whether another attempt may help (a
// network error or a 5xx, not a 4xx or a missing asset).
func (s jarSource) download(ctx context.Context, f *os.File) (retry bool, err error) {
	token := s.token(ctx)
	var rel struct {
		Assets []struct {
			ID   int64  `json:"id"`
			Name string `json:"name"`
		} `json:"assets"`
	}
	body, retry, err := s.get(ctx, "/repos/"+mirrorOwner+"/"+mirrorRepo+"/releases/tags/"+mirrorTag, "application/vnd.github+json", token, "the release "+mirrorTag)
	if err != nil {
		return retry, err
	}
	data, err := io.ReadAll(io.LimitReader(body, maxReleaseJSON+1))
	body.Close()
	if err != nil {
		return true, fmt.Errorf("read the release %s: %w", mirrorTag, err)
	}
	if len(data) > maxReleaseJSON {
		return false, fmt.Errorf("the release %s's JSON is over %d bytes", mirrorTag, maxReleaseJSON)
	}
	if err := json.Unmarshal(data, &rel); err != nil {
		return false, fmt.Errorf("read the release %s: %w", mirrorTag, err)
	}
	var id int64
	for _, a := range rel.Assets {
		if a.Name == mirrorAsset {
			id = a.ID
		}
	}
	if id == 0 {
		return false, fmt.Errorf("the release %s of %s/%s has no asset %s (task tools:mirror uploads it)", mirrorTag, mirrorOwner, mirrorRepo, mirrorAsset)
	}
	body, retry, err = s.get(ctx, "/repos/"+mirrorOwner+"/"+mirrorRepo+"/releases/assets/"+strconv.FormatInt(id, 10), "application/octet-stream", token, mirrorAsset)
	if err != nil {
		return retry, err
	}
	defer body.Close()
	n, err := io.Copy(f, io.LimitReader(body, maxJar+1))
	if err != nil {
		return true, fmt.Errorf("download %s: %w", mirrorAsset, err)
	}
	if n > maxJar {
		return false, fmt.Errorf("%s is over %d bytes", mirrorAsset, maxJar)
	}
	return false, nil
}

// get requests an API path with the token as a bearer (on the API's origin
// only) and returns the body of a 200. Errors name the status and what to
// do, never the token.
func (s jarSource) get(ctx context.Context, path, accept, token, what string) (io.ReadCloser, bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(s.api, "/")+path, nil)
	if err != nil {
		return nil, false, fmt.Errorf("request %s: %w", what, err)
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", "domainforge-tlarun")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, true, fmt.Errorf("get %s: %w", what, err)
	}
	if resp.StatusCode == http.StatusOK {
		return resp.Body, false, nil
	}
	resp.Body.Close()
	where := mirrorOwner + "/" + mirrorRepo
	switch st := resp.StatusCode; {
	case st == http.StatusUnauthorized && token != "":
		return nil, false, fmt.Errorf("get %s of %s: HTTP %d: the token is invalid or expired", what, where, st)
	case (st == http.StatusUnauthorized || st == http.StatusForbidden || st == http.StatusNotFound) && token == "":
		return nil, false, fmt.Errorf("get %s of %s: HTTP %d: set GH_TOKEN, or sign in with gh auth login (the repository is private)", what, where, st)
	case st == http.StatusForbidden || st == http.StatusNotFound:
		return nil, false, fmt.Errorf("get %s of %s: HTTP %d: the token cannot read %s, or there is no release %s (task tools:mirror creates it)", what, where, st, where, mirrorTag)
	case st >= 500:
		return nil, true, fmt.Errorf("get %s of %s: HTTP %d", what, where, st)
	default:
		return nil, false, fmt.Errorf("get %s of %s: HTTP %d", what, where, st)
	}
}

// checkRedirect follows https redirects only, at most maxRedirects, and
// drops Authorization once any hop has left the API's origin (the asset
// redirects to a storage host that must never see the token).
func (s jarSource) checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) > maxRedirects {
		return fmt.Errorf("refused a redirect past %d hops", maxRedirects)
	}
	if req.URL.Scheme != "https" {
		return errors.New("refused a redirect that is not https")
	}
	api, err := url.Parse(s.api)
	if err != nil {
		return err
	}
	origin := func(u *url.URL) string { return strings.ToLower(u.Scheme + "://" + u.Host) }
	off := origin(req.URL) != origin(api)
	for _, v := range via {
		off = off || origin(v.URL) != origin(api)
	}
	if off {
		req.Header.Del("Authorization")
	}
	return nil
}

// ghAuthToken is gh auth token's output, or "" when gh is missing, fails,
// or prints something that is not a token.
func ghAuthToken(ctx context.Context) string {
	path, err := exec.LookPath("gh")
	if err != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "auth", "token", "--hostname", "github.com")
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, io.Discard
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil || out.Len() > 4<<10 {
		return ""
	}
	return cleanToken(out.String())
}

// cleanToken trims a token; one with a control character or a space
// inside it is no token.
func cleanToken(s string) string {
	s = strings.TrimSpace(s)
	if strings.IndexFunc(s, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) >= 0 {
		return ""
	}
	return s
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
