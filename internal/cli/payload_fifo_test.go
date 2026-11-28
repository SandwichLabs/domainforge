//go:build unix

package cli

import (
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
)

// A FIFO (or any file that is not regular) is refused before it is
// opened, so a FIFO with no writer never blocks the command.
func TestPayloadFile_FIFOIsRefused(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, syscall.Mkfifo(filepath.Join(dir, "fifo"), 0o644))
	r := payloadReader(t, dir, "")
	v := "@fifo"
	err := r.value("payload", &v)
	require.Error(t, err)
	assert.Equal(t, core.CodeFileUnreadable, contract.ProblemsOf(err)[0].Code)
	assert.Contains(t, contract.ProblemsOf(err)[0].Message, "not a regular file")
}
