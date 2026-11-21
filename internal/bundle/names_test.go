package bundle

import (
	"fmt"
	"strings"
	"testing"
	"testing/fstest"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"

	"github.com/SandwichLabs/domainforge/internal/model/modeltest"
)

// The name checks before they shared model.CleanRelPath (frozen copies,
// verbatim), against the current ones over the hostile corpus: the same
// verdict and the same message for every name, except the differences
// listed (each one a fix, with the current outcome).
func oldBadName(name string) string {
	switch {
	case name == "":
		return "has an empty name"
	case len(name) > MaxPath:
		return fmt.Sprintf("has a name over %d bytes", MaxPath)
	case !utf8.ValidString(name):
		return "has a name that is not UTF-8"
	case strings.ContainsRune(name, '\\'):
		return "has a backslash in its name"
	case strings.HasPrefix(name, "/"):
		return "is an absolute path"
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			return "has a control character in its name"
		}
	}
	segs := strings.Split(strings.TrimSuffix(name, "/"), "/")
	if len(segs) > MaxDepth+2 { // a wrapper and the file itself
		return fmt.Sprintf("is nested over %d directories deep", MaxDepth)
	}
	for _, s := range segs {
		switch {
		case s == "":
			return "has an empty path segment"
		case s == "." || s == "..":
			return "has a " + s + " path segment"
		case len(s) >= 2 && s[1] == ':' && (s[0] >= 'a' && s[0] <= 'z' || s[0] >= 'A' && s[0] <= 'Z'):
			return "has a drive letter"
		}
	}
	return ""
}
func oldProjectName(p string) string {
	for i := 0; i < len(p); i++ {
		if c := p[i]; c < 0x20 || c > 0x7e {
			return "has a character other than printable ASCII in its name"
		}
	}
	if strings.ContainsRune(p, ':') {
		return "has a ':' in its name"
	}
	for _, seg := range strings.Split(p, "/") {
		switch {
		case len(seg) > MaxSegment:
			return fmt.Sprintf("has a name segment over %d bytes", MaxSegment)
		case strings.HasSuffix(seg, ".") || strings.HasSuffix(seg, " "):
			return "has a name segment ending in a dot or a space"
		}
		base, _, _ := strings.Cut(strings.ToLower(seg), ".")
		if reserved[strings.TrimRight(base, " ")] {
			return "has a name segment that is a Windows device name (" + seg + ")"
		}
	}
	return ""
}
func TestNames_SameAcceptedSetAsBefore(t *testing.T) {
	// ProjectName: a name the import refuses (badName) must not export.
	// Before, a backslash, an empty segment (a//b, a trailing /), a leading
	// / or the empty name passed ProjectName (export's only check) while the
	// import refused them. Only names ProjectName accepted before change:
	// every message it gave stays.
	projectDiff := map[string]string{
		"":                  "has an empty name",
		"/":                 "is an absolute path",
		"/a":                "is an absolute path",
		"//a":               "is an absolute path",
		"a\\b":              "has a backslash in its name",
		"\\a":               "has a backslash in its name",
		"gen\\openapi.yaml": "has a backslash in its name",
		"/a\\b":             "has a backslash in its name",
		"a//b":              "has an empty path segment",
		"a/":                "has an empty path segment",
		"a//":               "has an empty path segment",
		"gen/":              "has an empty path segment",
		"gen/x.yaml/":       "has an empty path segment",
	}
	for _, n := range modeltest.HostileNames() {
		assert.Equal(t, oldBadName(n), badName(n), "badName(%q)", n)
		want := oldProjectName(n)
		if d, ok := projectDiff[n]; ok {
			assert.Empty(t, want, "listed difference %q: accepted before", n)
			want = d
		}
		assert.Equal(t, want, ProjectName(n), "ProjectName(%q)", n)
	}
}

// A file whose name the import refuses fails the export instead (every
// export imports). Before, a backslash in a name exported, and the
// import of that zip was import.bad_name.
func TestExport_RefusesWhatImportRefuses(t *testing.T) {
	fsys := fstest.MapFS{
		"domainforge.yaml":               {Data: []byte("project: {name: x}\n")},
		`contexts/ordering/a\b.yaml`:     {Data: []byte("x: 1\n")},
		"contexts/ordering/context.yaml": {Data: []byte("name: ordering\n")},
	}
	_, err := Export(fsys, false)
	require.Error(t, err)
	assert.Equal(t, CodeExportName, contract.ProblemsOf(err)[0].Code)
	assert.Contains(t, err.Error(), "backslash")
}
