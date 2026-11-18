//go:build !js

package cli

import (
	"bytes"
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
)

// Without a terminal the TUI refuses with a usage error, and domainforge
// alone prints help; a bad --workspace is caught first.
func TestTUI_NeedsATerminal(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	cases := []struct {
		args []string
		code int
		out  string
	}{
		{[]string{"tui"}, 2, "tui.no_terminal"},
		{[]string{"tui", "--workspace", "nope"}, 2, "tui.bad_workspace"},
		{[]string{"tui", "--workspace", "Schema"}, 2, "tui.no_terminal"},
		{nil, 0, "Usage:"},
	}
	for _, tc := range cases {
		var stdout, stderr bytes.Buffer
		args := append([]string{"--project", t.TempDir()}, tc.args...)
		if tc.code != 0 {
			args = append(args, "--json")
		}
		code := Run(context.Background(), args, &stdout, &stderr, Options{Build: testBuild, Interactive: true})
		assert.Equal(t, tc.code, code, "%v", tc.args)
		assert.Contains(t, stdout.String()+stderr.String(), tc.out, "%v", tc.args)
	}
}
