package schemadb

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// ManifestName is the manifest's file name under <db.url>/v<FormatVersion>/.
// CI uploads database files first and the manifest last, so a client never
// sees a manifest that points at a file that is not there yet.
const ManifestName = "manifest.json"

// Manifest lists the published databases for one format version. Each
// database names the embedding model its vectors need in its own meta table.
type Manifest struct {
	Format    int       `json:"format"`
	Latest    string    `json:"latest"` // schema.org version
	Databases []Release `json:"databases"`
	Mirrors   []string  `json:"mirrors,omitempty"` // other base URLs with the same layout
}

// Release is one published database file.
type Release struct {
	SchemaOrgVersion string `json:"schemaorg_version"`
	Path             string `json:"path"` // relative to the manifest, e.g. "schemaorg-30.1.db.zst"
	SHA256           string `json:"sha256"`
	Bytes            int64  `json:"bytes"`
	BuiltAt          string `json:"built_at"`
}

// Find returns the release for a schema.org version ("" means Latest).
func (m Manifest) Find(version string) (Release, bool) {
	if version == "" {
		version = m.Latest
	}
	for _, r := range m.Databases {
		if r.SchemaOrgVersion == version {
			return r, true
		}
	}
	return Release{}, false
}

// FileName is the installed file name for a schema.org version.
func FileName(version string) string { return "schemaorg-" + version + ".db" }

// ReleaseName is the published name of a compressed database: named by its
// SHA-256 (the first 12 hex digits), so a published file is never
// overwritten.
func ReleaseName(version, sha string) string {
	return fmt.Sprintf("schemaorg-%s-%s.db.zst", version, sha[:12])
}

// CompareVersions orders schema.org versions numerically: "9.0" < "29.4" < "30.1".
func CompareVersions(a, b string) int {
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := range max(len(as), len(bs)) {
		var x, y int
		if i < len(as) {
			x, _ = strconv.Atoi(as[i])
		}
		if i < len(bs) {
			y, _ = strconv.Atoi(bs[i])
		}
		if c := cmp.Compare(x, y); c != 0 {
			return c
		}
	}
	return strings.Compare(a, b)
}

// SortNewestFirst sorts versions, newest first.
func SortNewestFirst(versions []string) {
	slices.SortFunc(versions, func(a, b string) int { return CompareVersions(b, a) })
}
