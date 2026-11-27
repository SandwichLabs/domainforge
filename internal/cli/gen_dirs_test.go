//go:build !js

package cli

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
)

// gen's text output lists a directory the removals leave empty, on the
// dry run and on the real run, beside the files.
func TestGen_TextListsRemovedDirs(t *testing.T) {
	p := newProject(t, copyExample(t))
	for _, args := range [][]string{{"gen", "enable", "eval"}, {"gen", "all"}, {"gen", "set", "eval", "languages", "ts"}} {
		r := p.run(args...)
		require.Equal(t, contract.ExitOK, r.code, args, r.stdout, r.stderr)
	}
	for _, args := range [][]string{{"gen", "diff"}, {"gen", "all"}} {
		r := p.run(args...)
		require.Equal(t, contract.ExitOK, r.code, r.stderr)
		assert.Contains(t, r.stdout, "  - gen/eval/go/bundle.go", args)
		assert.Regexp(t, `(?m)^  - gen/eval/go/ +empty directory$`, r.stdout, args)
	}
	r := p.run("gen", "all")
	require.Equal(t, contract.ExitOK, r.code)
	assert.NotContains(t, r.stdout, "empty directory", "a second run removes nothing")
}
