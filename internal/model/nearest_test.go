package model

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestNearest(t *testing.T) {
	t.Parallel()
	prims := Primitives()
	for _, tc := range []struct {
		word  string
		cands []string
		want  string
	}{
		{"strin", prims, "string"},
		{"String", prims, "string"},  // case only: distance 0
		{"integr", prims, "integer"}, // one edit
		{"intgr", prims, "integer"},  // two edits, a long word
		{"dat", prims, "date"},       // one edit, a short word
		{"dt", prims, ""},            // too far for a short word
		{"Customer", prims, ""},      // nothing near
		{"Mony", []string{"Money"}, "Money"},
		{"ab", []string{"ac", "ad"}, "ac"}, // a tie: the earlier
		{strings.Repeat("x", 65), []string{strings.Repeat("x", 64)}, ""},
	} {
		assert.Equal(t, tc.want, Nearest(tc.word, tc.cands), tc.word)
	}
	assert.Equal(t, 1, Levenshtein("color", "colour"))
	assert.Equal(t, 3, Levenshtein("", "abc"))
}

func TestStateFromValue(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "Requested", stateFromValue("requested"))
	assert.Equal(t, "InProgress", stateFromValue("in_progress"))
	assert.Equal(t, "OnHold", stateFromValue("on-hold"))
	assert.Equal(t, "", stateFromValue("1st"))
}

func TestGenOutputs(t *testing.T) {
	t.Parallel()
	got := GenOutputs([]byte("project: {name: P}\ngen:\n  openapi: {output: api/openapi.yaml}\n  jsonschema: {enabled: false}\n"))
	assert.Equal(t, []string{"api/openapi.yaml"}, got)
	assert.Nil(t, GenOutputs([]byte("a: &x [1]\nb: *x\n")))
}
