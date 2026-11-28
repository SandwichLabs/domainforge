//go:build !js

package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/gen"
)

// Text mode is short by default and --verbose prints it in full
// (docs/contract.md, Output): advisory infos fold to the first and a
// count, unchanged files are counted, not listed; the envelope is the
// same either way.
func TestText_ShortUnlessVerbose(t *testing.T) {
	p := newProject(t, copyExample(t))
	short := p.run("gen", "all")
	require.Equal(t, contract.ExitOK, short.code, short.stderr)
	assert.Equal(t, 1, strings.Count(short.stderr, "info: "), "one gen.rule_extension note: %s", short.stderr)
	assert.Contains(t, short.stderr, "  … and 4 more gen.rule_extension (--verbose lists them)\n")
	assert.Equal(t, "Generated: 0 new, 0 changed, 14 unchanged, 0 removed.\n", short.stdout, "the headline counts the unchanged files")

	full := p.run("gen", "all", "--verbose")
	require.Equal(t, contract.ExitOK, full.code)
	assert.Equal(t, 5, strings.Count(full.stderr, "info: "))
	assert.NotContains(t, full.stderr, "more gen.rule_extension")
	assert.Equal(t, 14, strings.Count(full.stdout, "\n  = "))

	for _, args := range [][]string{{"gen", "all", "--json"}, {"gen", "all", "--json", "-v"}} {
		r := p.run(args...)
		var env struct {
			Data     struct{ Files []any }
			Problems []struct{ Code string }
		}
		require.NoError(t, json.Unmarshal([]byte(r.stdout), &env), args)
		assert.Len(t, env.Data.Files, 14, "the envelope lists every file")
		n := 0
		for _, pr := range env.Problems {
			if pr.Code == "gen.rule_extension" {
				n++
			}
		}
		assert.Equal(t, 5, n, "and every problem")
	}

	// A failing gen diff --check prints only what changes; a simulation's
	// infos never fold.
	require.Equal(t, contract.ExitOK, p.run("object", "field", "add", "Ordering.Customer", "nickname", "text").code)
	chk := p.run("gen", "diff", "--check", "--stat")
	assert.Equal(t, contract.ExitInvalid, chk.code)
	assert.NotContains(t, chk.stdout, "  = ")
	assert.Contains(t, chk.stdout, "  ~ gen/")
	assert.NotContains(t, chk.stdout, "--- a/", "--stat prints no diff")

	sim := p.run("machine", "simulate", "Ordering.Order#lifecycle", "--event", "OrderShipped", "--event", "OrderShipped")
	require.Equal(t, contract.ExitOK, sim.code, sim.stderr)
	assert.Equal(t, 2, strings.Count(sim.stderr, "info: OrderShipped in Draft"), "a simulation's findings are one per step: %s", sim.stderr)
}

// Only infos fold: a warning sharing an advisory code (first or later)
// prints, and neither hides an info nor takes the count line from them.
func TestText_FoldsOnlyInfos(t *testing.T) {
	code := gen.CodeRuleExtension
	ps := []contract.Problem{
		{Code: code, Severity: contract.SeverityWarning, Message: "w1"},
		{Code: code, Severity: contract.SeverityInfo, Message: "i1"},
		{Code: code, Severity: contract.SeverityInfo, Message: "i2"},
		{Code: code, Severity: contract.SeverityWarning, Message: "w2"},
		{Code: code, Severity: contract.SeverityInfo, Message: "i3"},
	}
	var b bytes.Buffer
	writeProblemsFolded(&b, ps, "", true)
	assert.Equal(t, "warning: w1\ninfo: i1\n  … and 2 more "+code+" (--verbose lists them)\nwarning: w2\n", b.String())

	// One info beside a warning: nothing to fold, no count line.
	b.Reset()
	writeProblemsFolded(&b, ps[:2], "", true)
	assert.Equal(t, "warning: w1\ninfo: i1\n", b.String())
}
