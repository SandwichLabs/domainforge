package gen

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"
)

// DurationPattern matches exactly the text time.ParseDuration reads, but
// for a total past int64 nanoseconds (which it refuses and the pattern
// takes): a table of edges, then every string of up to five characters
// over the grammar's alphabet.
func TestDurationPattern_IsParseDuration(t *testing.T) {
	t.Parallel()
	re := regexp.MustCompile(DurationPattern)
	assert.False(t, re2Only(DurationPattern), "ECMA-262 and RE2 alike")
	for _, s := range []string{
		"0", "+0", "-0", "00", "0h", "1h30m", "-2.5s", "300ms", "1us", "1µs", "1μs", "1ns", ".5s", "5.s", ".s", ".", "",
		"1hm", "1H", "1h ", " 1h", "1", "h", "1.5.5s", "1h-1m", "+-1s", "1e3s", "1_000s", "1d", "0.000000001ns",
		"1h1h", "9223372036ns", "1mss", "1msm", "+.5h", "-.h", "1.h2.m", "0x1s", "１s",
	} {
		_, err := time.ParseDuration(s)
		assert.Equal(t, err == nil, re.MatchString(s), "%q: ParseDuration's error %v", s, err)
	}
	// Past int64 nanoseconds: refused by ParseDuration, taken by the
	// pattern (the one documented difference).
	for _, s := range []string{"9223372036854775808ns", "2562048h", "99999999999999999999s"} {
		_, err := time.ParseDuration(s)
		require.Error(t, err, s)
		assert.True(t, re.MatchString(s), s)
	}
	alphabet := []string{"0", "1", ".", "-", "+", "h", "m", "s", "n", "u", "µ", "μ", "x"}
	n := 0
	var walk func(prefix string, depth int)
	walk = func(prefix string, depth int) {
		_, err := time.ParseDuration(prefix)
		if (err == nil) != re.MatchString(prefix) {
			t.Errorf("%q: ParseDuration's error %v, the pattern matches %v", prefix, err, re.MatchString(prefix))
		}
		n++
		if depth == 5 {
			return
		}
		for _, a := range alphabet {
			walk(prefix+a, depth+1)
		}
	}
	walk("", 0)
	assert.Greater(t, n, 400000, "every string up to five characters")
}

// A duration field is a string with DurationPattern, no format (JSON
// Schema's duration is ISO 8601, which no payload reader takes), in the
// jsonschema and openapi targets, a list's items too; a field's own
// pattern replaces it.
func TestDurationSchema_PatternNotFormat(t *testing.T) {
	t.Parallel()
	p := projectFrom(t, `
contexts:
  - name: C
    objects:
      - name: O
        kind: value_object
        fields:
          - {name: wait, type: duration}
          - {name: waits, type: list duration}
          - {name: own, type: duration, pattern: '^[0-9]+s$'}
`)
	out := generate(t, p, nil)
	var js, api []byte
	for _, f := range out.Files {
		switch {
		case f.Target == TargetJSONSchema && strings.HasSuffix(f.Path, "/O.json"):
			js = f.Data
		case f.Target == TargetOpenAPI:
			api = f.Data
		}
	}
	require.NotNil(t, js)
	require.NotNil(t, api)
	type prop struct {
		Type    string `json:"type" yaml:"type"`
		Format  string `json:"format" yaml:"format"`
		Pattern string `json:"pattern" yaml:"pattern"`
		Items   *struct {
			Format  string `json:"format" yaml:"format"`
			Pattern string `json:"pattern" yaml:"pattern"`
		} `json:"items" yaml:"items"`
	}
	var doc struct {
		Properties map[string]prop `json:"properties"`
	}
	require.NoError(t, json.Unmarshal(js, &doc))
	var spec struct {
		Components struct {
			Schemas map[string]struct {
				Properties map[string]prop `yaml:"properties"`
			} `yaml:"schemas"`
		} `yaml:"components"`
	}
	require.NoError(t, yaml.Unmarshal(api, &spec))
	for name, props := range map[string]map[string]prop{"jsonschema": doc.Properties, "openapi": spec.Components.Schemas["O"].Properties} {
		assert.Equal(t, prop{Type: "string", Pattern: DurationPattern}, props["wait"], name)
		require.NotNil(t, props["waits"].Items, name)
		assert.Equal(t, DurationPattern, props["waits"].Items.Pattern, name)
		assert.Empty(t, props["waits"].Items.Format, name)
		assert.Equal(t, "^[0-9]+s$", props["own"].Pattern, name)
		assert.Empty(t, props["own"].Format, name)
	}
	assert.NotContains(t, string(js), `"duration"`)
	assert.NotContains(t, string(api), "format: duration")
}
