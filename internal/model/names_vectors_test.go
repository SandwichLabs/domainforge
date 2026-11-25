package model

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// nameVector is one case of testdata/names.json: a name and whether the
// rule takes it.
type nameVector struct {
	In string `json:"in"`
	OK bool   `json:"ok"`
}

// The name rules the playground mirrors in JavaScript answer as
// testdata/names.json says (web's TestJSNameRules and internal/playground's
// TestBrowser_NameVectors hold the page's copies to the same file).
func TestNameVectors(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "names.json"))
	require.NoError(t, err)
	var v struct {
		Shard      []nameVector `json:"shard"`
		Identifier []nameVector `json:"identifier"`
		CaseNumber []nameVector `json:"caseNumber"`
	}
	require.NoError(t, json.Unmarshal(raw, &v))
	for rule, c := range map[string]struct {
		cases []nameVector
		f     func(string) bool
	}{"shard": {v.Shard, IsShardName}, "identifier": {v.Identifier, IsIdentifier}, "caseNumber": {v.CaseNumber, CaseNameIsNumber}} {
		require.NotEmpty(t, c.cases, rule)
		for _, x := range c.cases {
			assert.Equal(t, x.OK, c.f(x.In), "%s %q", rule, x.In)
		}
	}
}
