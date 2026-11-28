package contract_test

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/contract/contracttest"
)

// codePrefix is the literal start of a code built at run time
// ("machine.event_" + outcome).
var codePrefix = regexp.MustCompile(`^[a-z][a-z0-9_]*\.[a-z0-9_.]*$`)

// The registry is the source's codes: every code-shaped literal the Go
// source emits (a Code constant, a Code: field, a code argument) is
// listed, every listed code is emitted (or built from an emitted prefix),
// and each is emitted only with the severities listed.
func TestCodes_Registry(t *testing.T) {
	e, err := scanCodes("../../internal", "../../cmd", "../../tools")
	require.NoError(t, err)
	require.Greater(t, len(e.codes), 200, "the scan finds the source's codes")

	byCode := map[string]contract.Code{}
	for i, c := range contract.Codes {
		_, dup := byCode[c.Code]
		assert.False(t, dup, "%s is listed twice", c.Code)
		byCode[c.Code] = c
		if i > 0 {
			assert.Less(t, contract.Codes[i-1].Code, c.Code, "Codes is sorted")
		}
		area, _, dotted := strings.Cut(c.Code, ".")
		if !dotted {
			area = "general"
		}
		assert.Equal(t, area, c.Area, "%s's area", c.Code)
		assert.NotEmpty(t, c.Severities, "%s has a severity", c.Code)
	}

	var prefixes []string
	for p, site := range e.prefixes {
		if !codePrefix.MatchString(p) {
			continue
		}
		prefixes = append(prefixes, p)
		assert.True(t, slices.ContainsFunc(contract.Codes, func(c contract.Code) bool { return strings.HasPrefix(c.Code, p) }),
			"%s builds codes from %q, and none is in contract.Codes", site, p)
	}
	for code, site := range e.codes {
		if !strings.Contains(code, ".") {
			continue // usage, internal, offline: checked below; other words are not codes
		}
		_, ok := byCode[code]
		assert.True(t, ok, "%s emits %s, which is not in contract.Codes (internal/contract/codes.go)", site, code)
	}
	for _, c := range contract.Codes {
		_, ok := e.codes[c.Code]
		built := slices.ContainsFunc(prefixes, func(p string) bool { return strings.HasPrefix(c.Code, p) })
		assert.True(t, ok || built, "%s is in contract.Codes but nothing emits it", c.Code)
		for sv := range e.severities[c.Code] {
			assert.Contains(t, c.Severities, contract.Severity(sv), "%s is emitted as %s (at %s)", c.Code, sv, e.codes[c.Code])
		}
	}
}

// A code has at most one constant, and no package re-exports another's
// (docs/contract.md, Problems: where a code's constant goes).
func TestCodes_OneConstant(t *testing.T) {
	e, err := scanCodes("../../internal", "../../cmd", "../../tools")
	require.NoError(t, err)
	require.NotEmpty(t, e.defined["model.exists"], "the scan finds the code constants")
	for code, names := range e.defined {
		assert.Len(t, names, 1, "%s is defined by %v: keep one (the package nearest to every one that emits it)", code, names)
	}
	for name, site := range e.reexports {
		assert.Fail(t, "a re-exported code", "%s (%s) re-exports another package's code constant: use that one", name, site)
	}
}

// Every code is documented: in docs/contract.md by name or under its
// area's wildcard (`model.*`: project-format.md lists those), and by
// name in the section its Doc names.
func TestCodes_Documented(t *testing.T) {
	contractMD := readDoc(t, "contract.md")
	for _, c := range contract.Codes {
		area, _, _ := strings.Cut(c.Code, ".")
		inContract := strings.Contains(contractMD, "`"+c.Code+"`") || strings.Contains(contractMD, "`"+area+".*`")
		assert.True(t, inContract, "%s is not in docs/contract.md (by name, or as `%s.*`)", c.Code, area)

		file, anchor, ok := strings.Cut(c.Doc, "#")
		if !assert.True(t, ok, "%s's Doc %q is file#section", c.Code, c.Doc) {
			continue
		}
		sec, found := docSection(readDoc(t, file), anchor)
		if assert.True(t, found, "%s: docs/%s has no section #%s", c.Code, file, anchor) {
			assert.True(t, strings.Contains(sec, "`"+c.Code+"`"), "%s: docs/%s#%s does not name it", c.Code, file, anchor)
		}
	}
}

// Codes follow contract.md's conventions (Problems): bad_ for a malformed
// value, never invalid_; cancel spelled cancelled; the playground's zip
// export is bundle.*, as its import is.
func TestCodes_Conventions(t *testing.T) {
	for _, c := range contract.Codes {
		assert.NotContains(t, c.Code, "invalid_", "%s: a malformed value is bad_<what>", c.Code)
		assert.NotContains(t, c.Code, "canceled", "%s: cancel is spelled cancelled", c.Code)
		assert.False(t, strings.HasPrefix(c.Code, "export."), "%s: the zip export's codes are bundle.* (no other export code exists)", c.Code)
	}
}

func TestCodesOf(t *testing.T) {
	assert.Equal(t, []string{}, contracttest.CodesOf(nil))
	assert.Equal(t, []string{"a.b", "usage"}, contracttest.CodesOf([]contract.Problem{{Code: "a.b"}, {Code: "usage"}}))
}

var docs = map[string]string{}

func readDoc(t *testing.T, name string) string {
	t.Helper()
	if s, ok := docs[name]; ok {
		return s
	}
	b, err := os.ReadFile(filepath.Join("..", "..", "docs", name))
	require.NoError(t, err)
	docs[name] = string(b)
	return string(b)
}

var heading = regexp.MustCompile(`^(#{1,6}) +(.*)$`)

// docSection is the text from the heading whose GitHub anchor is anchor
// to the next heading of its level or above; headings in code fences are
// not headings.
func docSection(doc, anchor string) (string, bool) {
	var b strings.Builder
	level, fence := 0, false
	for l := range strings.Lines(doc) {
		if strings.HasPrefix(l, "```") {
			fence = !fence
		}
		if m := heading.FindStringSubmatch(strings.TrimRight(l, "\n")); m != nil && !fence {
			switch {
			case level > 0 && len(m[1]) <= level:
				return b.String(), true
			case level == 0 && slug(m[2]) == anchor:
				level = len(m[1])
			}
		}
		if level > 0 {
			b.WriteString(l)
		}
	}
	return b.String(), level > 0
}

var notSlug = regexp.MustCompile(`[^\p{L}\p{N}_\- ]`)

// slug is GitHub's anchor for a heading.
func slug(h string) string {
	return strings.ReplaceAll(notSlug.ReplaceAllString(strings.ToLower(strings.TrimSpace(h)), ""), " ", "-")
}
