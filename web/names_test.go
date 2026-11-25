package web

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type nameVector struct {
	In string `json:"in"`
	OK bool   `json:"ok"`
}

// jsPattern is the regular expression a JavaScript source declares by
// decl (the text before the literal, say "const SHARD = "), compiled as
// Go's: the page's patterns are plain classes and anchors, which mean the
// same in both, and an i flag becomes (?i).
func jsPattern(t *testing.T, file, decl string) *regexp.Regexp {
	t.Helper()
	src, err := os.ReadFile(file)
	require.NoError(t, err)
	m := regexp.MustCompile(regexp.QuoteMeta(decl) + `/((?:[^/\\\n]|\\.)+)/([a-z]*)`).FindSubmatch(src)
	require.NotNil(t, m, "%s declares %s", file, decl)
	re := string(m[1])
	if strings.Contains(string(m[2]), "i") {
		re = "(?i)" + re
	}
	return regexp.MustCompile(re)
}

func readVectors(t *testing.T, path string, v any) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", path))
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(raw, v))
}

// The page's name rules are Go's: each pattern answers the shared vectors
// (internal/model/testdata/names.json, internal/bridge/testdata/
// project-dirs.json) as model's and bridge's functions do (their own tests
// read the same files; internal/playground's TestBrowser_NameVectors runs
// the page's functions on them). opfs.js runs in the worker, so only this
// test reaches its NAME.
func TestJSNameRules(t *testing.T) {
	var model struct {
		Shard      []nameVector `json:"shard"`
		Identifier []nameVector `json:"identifier"`
		CaseNumber []nameVector `json:"caseNumber"`
	}
	readVectors(t, "internal/model/testdata/names.json", &model)
	var bridge struct {
		ProjectDir []nameVector `json:"projectDir"`
	}
	readVectors(t, "internal/bridge/testdata/project-dirs.json", &bridge)

	shard, device := jsPattern(t, "domain-forms.js", "const SHARD = "), jsPattern(t, "domain-forms.js", "const DEVICE = ")
	field := jsPattern(t, "lifecycle.js", "export const isFieldName = (s) => ")
	opfs, projects := jsPattern(t, "opfs.js", "const NAME = "), jsPattern(t, "projects.js", "const NAME = ")

	// rules-edit.js's GO_SPACE is a string of regular-expression source;
	// \uXXXX is \x{XXXX} in Go.
	src, err := os.ReadFile("rules-edit.js")
	require.NoError(t, err)
	m := regexp.MustCompile(`const GO_SPACE = "([^"]*)";`).FindSubmatch(src)
	require.NotNil(t, m, "rules-edit.js declares GO_SPACE")
	space := strings.ReplaceAll(string(m[1]), `\\`, `\`)
	space = regexp.MustCompile(`\\u([0-9a-fA-F]{4})`).ReplaceAllString(space, `\x{$1}`)
	trim := regexp.MustCompile(`^[` + space + `]+|[` + space + `]+$`)
	digits := regexp.MustCompile(`^[0-9]+$`)

	for rule, c := range map[string]struct {
		cases []nameVector
		f     func(string) bool
	}{
		"shard":      {model.Shard, func(s string) bool { return !device.MatchString(s) && shard.MatchString(s) }},
		"identifier": {model.Identifier, field.MatchString},
		"caseNumber": {model.CaseNumber, func(s string) bool {
			x := trim.ReplaceAllString(s, "")
			return x != "" && digits.MatchString(x)
		}},
		"opfs.js projectDir":     {bridge.ProjectDir, opfs.MatchString},
		"projects.js projectDir": {bridge.ProjectDir, projects.MatchString},
	} {
		require.NotEmpty(t, c.cases, rule)
		for _, x := range c.cases {
			assert.Equal(t, x.OK, c.f(x.In), "%s %q", rule, x.In)
		}
	}
}
