package config

import (
	"regexp"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
)

// GitHubScheme marks a db.url that names a GitHub repository whose db-v1
// release holds the database (docs/schema-db.md, From a GitHub release).
const GitHubScheme = "github:"

// maxGitHubName caps OWNER and REPO (GitHub's own limits are 39 and 100).
const maxGitHubName = 100

var gitHubForm = regexp.MustCompile(`^github://([A-Za-z0-9._-]+)/([A-Za-z0-9._-]+)$`)

// IsGitHub reports whether raw uses the github: scheme (in any case), so
// it must be exactly github://OWNER/REPO.
func IsGitHub(raw string) bool {
	return len(raw) >= len(GitHubScheme) && strings.EqualFold(raw[:len(GitHubScheme)], GitHubScheme)
}

// ParseGitHub reads github://OWNER/REPO. Anything else (a path, query,
// fragment, user info, another case of the scheme, a name that is . or ..
// or holds other characters) is config.invalid, exit 2; the message never
// repeats the value, which could hold a credential.
func ParseGitHub(raw string) (owner, repo string, err error) {
	m := gitHubForm.FindStringSubmatch(raw)
	if m == nil || badGitHubName(m[1]) || badGitHubName(m[2]) {
		return "", "", contract.Fail(contract.ExitUsage, CodeInvalid,
			"db.url with the github scheme must be exactly github://OWNER/REPO (letters, digits, -, _ and ., at most 100 each, not . or ..; no path, query, fragment or user info)",
			"domainforge config set db.url github://SandwichLabs/domainforge")
	}
	return m[1], m[2], nil
}

func badGitHubName(s string) bool { return s == "." || s == ".." || len(s) > maxGitHubName }
