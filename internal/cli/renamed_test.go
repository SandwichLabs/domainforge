//go:build !js

package cli

import (
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
)

// A renamed command and a dropped flag fail as usage errors that name what
// replaced them (no alias is kept: docs/contract.md, Checks); each new
// command exists and each dropped flag is gone.
func TestRenamed_CommandsAndDroppedFlagsSuggest(t *testing.T) {
	root := newRootCmd(newApp(Options{}, io.Discard, io.Discard))
	for old, now := range renamedCommands() {
		path, _, _ := strings.Cut(now, " --")
		_, rest, err := root.Find(strings.Fields(path))
		require.NoError(t, err, now)
		require.Empty(t, rest, "%s names a command", now)
		r := run(t, nil, strings.Fields(old)...)
		assert.Equal(t, contract.ExitUsage, r.code, old)
		assert.Contains(t, r.stderr, "renamed: "+old+" is "+now, old)
	}
	for path, flags := range droppedFlags() {
		cmd, _, err := root.Find(strings.Fields(path))
		require.NoError(t, err, path)
		for flag := range flags {
			assert.Nil(t, cmd.Flags().Lookup(flag), "%s --%s still exists", path, flag)
		}
	}
	r := run(t, nil, "validate", "--strict")
	assert.Equal(t, contract.ExitUsage, r.code)
	assert.Contains(t, r.stderr, "--strict is gone: it is a gate by default")
}
