package core

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
)

func TestUpsertSection(t *testing.T) {
	t.Parallel()
	const sec = AgentBeginMarker + "\nnew\n" + AgentEndMarker
	cases := []struct{ name, old, want string }{
		{"empty file", "", sec + "\n"},
		{"appended after a blank line", "# Mine\n\nkeep\n", "# Mine\n\nkeep\n\n" + sec + "\n"},
		{"no final newline", "keep", "keep\n\n" + sec + "\n"},
		{"already ends in a blank line", "keep\n\n", "keep\n\n" + sec + "\n"},
		{"replaced in place, the rest byte for byte",
			"a  \n" + AgentBeginMarker + "\nold\nold\n" + AgentEndMarker + "\n\tz",
			"a  \n" + sec + "\n\tz"},
		{"CRLF stays CRLF", "keep\r\n", "keep\r\n\r\n" + strings.ReplaceAll(sec, "\n", "\r\n") + "\r\n"},
		{"markers in a fenced block are text", "```md\n" + sec + "\n```\n", "```md\n" + sec + "\n```\n\n" + sec + "\n"},
		{"markers inside a line are text", "see `" + AgentBeginMarker + "`\n", "see `" + AgentBeginMarker + "`\n\n" + sec + "\n"},
		{"inline code on a backtick line is not a fence", "```domainforge validate``` is handy\n" + AgentBeginMarker + "\nold\n" + AgentEndMarker + "\n",
			"```domainforge validate``` is handy\n" + sec + "\n"},
		{"indented marker lines count", "x\n  " + AgentBeginMarker + "\nold\n  " + AgentEndMarker + "\ny\n", "x\n" + sec + "\ny\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := upsertSection("AGENTS.md", []byte(tc.old), sec)
			require.NoError(t, err)
			assert.Equal(t, tc.want, string(got))
			again, err := upsertSection("AGENTS.md", got, sec)
			require.NoError(t, err)
			assert.Equal(t, string(got), string(again), "idempotent")
		})
	}
	for _, bad := range []string{
		AgentBeginMarker + "\nno end\n",
		AgentEndMarker + "\n" + AgentBeginMarker + "\n",
		sec + "\n" + sec + "\n",
	} {
		_, err := upsertSection("AGENTS.md", []byte(bad), sec)
		require.Error(t, err)
		assert.Equal(t, "agent.bad_markers", contract.ProblemsOf(err)[0].Code)
		assert.Equal(t, contract.ExitConflict, contract.ExitCode(err))
	}
	// An unclosed fence hides the end marker; the error says to look for it.
	_, err := upsertSection("AGENTS.md", []byte(AgentBeginMarker+"\n```sh\nnever closed\n"+AgentEndMarker+"\n"), sec)
	require.Error(t, err)
	assert.Equal(t, "agent.bad_markers", contract.ProblemsOf(err)[0].Code)
	assert.Contains(t, contract.ProblemsOf(err)[0].Message, "never closed")
	for _, bin := range []string{"\xff\xfe#\x00 \x00", "a\x00b\n", "\xc3\x28"} {
		_, err := upsertSection("AGENTS.md", []byte(bin), sec)
		require.Error(t, err)
		assert.Equal(t, "agent.not_text", contract.ProblemsOf(err)[0].Code)
	}
}

func TestWithFrontmatter(t *testing.T) {
	t.Parallel()
	assert.Equal(t, skillFrontmatter+"# Mine\n", string(withFrontmatter([]byte("# Mine\n"))))
	has := "---\nname: mine\n---\nbody\n"
	assert.Equal(t, has, string(withFrontmatter([]byte(has))))
}

// The guidance names the exit codes from the contract and carries no
// version, so rerunning agent init is a no-op across releases.
func TestAgentSection(t *testing.T) {
	t.Parallel()
	s := agentSection(".")
	assert.True(t, strings.HasPrefix(s, AgentBeginMarker+"\n"))
	assert.True(t, strings.HasSuffix(s, "\n"+AgentEndMarker))
	for _, e := range ExitCodes() {
		assert.Contains(t, s, "| "+strconv.Itoa(e.Code)+" | "+e.Meaning+" |")
	}
	assert.NotContains(t, s, "{{")
}

func TestAgentDescribe(t *testing.T) {
	t.Parallel()
	res, err := AgentDescribe().Run(context.Background(), Deps{}, AgentDescribeIn{})
	require.NoError(t, err)
	c := res.Data
	require.Len(t, c.Operations, len(Operations()))
	for i, d := range Operations() {
		m := d.Describe()
		op := c.Operations[i]
		assert.Equal(t, m.Name, op.Name)
		assert.Equal(t, strings.Join(m.Path, " "), op.Command)
		assert.Equal(t, m.Destructive, op.Destructive, m.Name)
		assert.Equal(t, m.ReadOnly, op.ReadOnly, m.Name)
		assert.Equal(t, m.Tool == "", op.Tool == nil, m.Name)
		assert.Contains(t, c.Schemas, op.OutputType, m.Name)
		assert.NotNil(t, op.InputSchema, m.Name)
	}

	for _, ref := range []string{"object.add", "object add", "  object   add ", "model_apply"} {
		res, err := AgentDescribe().Run(context.Background(), Deps{}, AgentDescribeIn{Op: ref})
		require.NoError(t, err, ref)
		require.Len(t, res.Data.Operations, 1, ref)
		assert.Len(t, res.Data.Schemas, 1, ref)
	}
	_, err = AgentDescribe().Run(context.Background(), Deps{}, AgentDescribeIn{Op: "object frobnicate"})
	assert.Equal(t, "agent.unknown_operation", contract.ProblemsOf(err)[0].Code)
	assert.Equal(t, contract.ExitNotFound, contract.ExitCode(err))
}

func TestConfigOps_UnavailableWithoutTheSeam(t *testing.T) {
	t.Parallel()
	_, err := ConfigList().Run(context.Background(), Deps{}, ConfigListIn{})
	assert.Equal(t, "config.unavailable", contract.ProblemsOf(err)[0].Code)
	assert.Equal(t, contract.ExitUnavailable, contract.ExitCode(err))
}
