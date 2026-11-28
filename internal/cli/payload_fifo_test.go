//go:build unix

package cli

import (
	"io"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
)

// A FIFO (or any file that is not regular) is refused, from the handle
// opened without blocking, so a FIFO with no writer never blocks the
// command.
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

// A file flag (-f PATH) reads only a regular file too, through the same
// non-blocking open: a FIFO with no writer is refused at once, never
// waited on, whether it was a FIFO all along or swapped in for a file.
func TestFileFlag_FIFOIsRefused(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "doc.yaml")
	require.NoError(t, syscall.Mkfifo(path, 0o644))
	cmd := &cobra.Command{}
	cmd.SetIn(strings.NewReader(""))
	a := newApp(Options{}, io.Discard, io.Discard)
	var doc string
	errc := make(chan error, 1)
	go func() { errc <- readFileFlag(cmd, a, "file", path, &doc) }()
	var err error
	select {
	case err = <-errc:
	case <-time.After(time.Minute):
		t.Fatal("-f on a FIFO with no writer blocked")
	}
	require.Error(t, err)
	assert.Equal(t, contract.ExitUnavailable, contract.ExitCode(err))
	assert.Equal(t, core.CodeFileUnreadable, contract.ProblemsOf(err)[0].Code)
	assert.Equal(t, "--file: "+path+" is not a regular file; pipe it to - instead", contract.ProblemsOf(err)[0].Message)
	assert.Empty(t, doc)

	// A directory is refused the same way.
	err = readFileFlag(cmd, a, "file", dir, &doc)
	require.Error(t, err)
	assert.Equal(t, core.CodeFileUnreadable, contract.ProblemsOf(err)[0].Code)
}
