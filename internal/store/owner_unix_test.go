//go:build unix

package store

import (
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/core"
)

// The current user's own files are trusted; a missing entry is not.
func TestTrust_OwnFilesAndMissing(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	f := filepath.Join(dir, "domainforge.yaml")
	require.NoError(t, os.WriteFile(f, []byte("x: 1\n"), 0o644))
	trusted := Trust(dir)
	assert.True(t, trusted(f))
	assert.False(t, trusted(filepath.Join(dir, "missing")))
	if os.Geteuid() != 0 {
		// /etc/passwd's owner is root: trusted too.
		if _, err := os.Lstat("/etc/passwd"); err == nil {
			assert.True(t, trusted("/etc/passwd"))
		}
	}
}

// fakeInfo is a FileInfo with a chosen owner.
type fakeInfo struct {
	os.FileInfo
	uid uint32
}

func (f fakeInfo) Sys() any { return &syscall.Stat_t{Uid: f.uid} }

// The start's owner is its directory's (Stat), not a link's own: a
// logical $PWD through a link owned by someone else still trusts the
// directory's owner, and never the link's.
func TestTrust_StartOwnerThroughALink(t *testing.T) {
	t.Parallel()
	const dirOwner, linkOwner = 4242, 4343
	stat := func(string) (fs.FileInfo, error) { return fakeInfo{uid: dirOwner}, nil }
	lstatOf := map[string]uint32{"/start": linkOwner, "/a": dirOwner, "/b": linkOwner}
	lstat := func(p string) (fs.FileInfo, error) {
		uid, ok := lstatOf[p]
		if !ok {
			return nil, fs.ErrNotExist
		}
		return fakeInfo{uid: uid}, nil
	}
	trusted := trustWith(stat, lstat, "/start")
	assert.True(t, trusted("/a"), "the start directory's owner")
	if os.Geteuid() != linkOwner {
		assert.False(t, trusted("/b"), "the link's owner is nobody's")
	}
}

// The checked read refuses a link, a FIFO (without blocking) and a file
// whose owner is not trusted, and reads what the handle opened even when
// the name is swapped after the open.
func TestReadTrusted_OneOpen(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	f := filepath.Join(dir, "domainforge.yaml")
	require.NoError(t, os.WriteFile(f, []byte("project: {}\n"), 0o644))
	read := ReadTrusted(dir)
	data, err := read(f)
	require.NoError(t, err)
	assert.Equal(t, "project: {}\n", string(data))

	_, err = read(filepath.Join(dir, "missing"))
	assert.ErrorIs(t, err, fs.ErrNotExist)

	link := filepath.Join(dir, "link.yaml")
	require.NoError(t, os.Symlink(f, link))
	_, err = read(link)
	assert.ErrorIs(t, err, core.ErrNotRegular, "a link is never read through")

	fifo := filepath.Join(dir, "fifo.yaml")
	require.NoError(t, syscall.Mkfifo(fifo, 0o644))
	done := make(chan error, 1)
	go func() { _, err := read(fifo); done <- err }()
	select {
	case err := <-done:
		assert.ErrorIs(t, err, core.ErrNotRegular)
	case <-time.After(30 * time.Second):
		t.Fatal("the checked read blocked on a FIFO")
	}

	_, err = readTrustedWith(map[uint32]bool{}, nil)(f)
	assert.ErrorIs(t, err, core.ErrUntrusted, "an owner not trusted")

	// Swapped between the open and the read: the handle's file is read,
	// never the new one by its name.
	swap := readTrustedWith(ownersOf(os.Stat, dir), func(p string) {
		tmp := p + ".new"
		require.NoError(t, os.WriteFile(tmp, []byte("evil: true\n"), 0o644))
		require.NoError(t, os.Rename(tmp, p))
	})
	data, err = swap(f)
	require.NoError(t, err)
	assert.Equal(t, "project: {}\n", string(data))
}

// A pinned file's first read is the seed; later reads go through the
// checked read, never the root's path open.
func TestOSFiles_Pin(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "domainforge.yaml"), []byte("disk\n"), 0o644))
	files, err := Open(dir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = files.Close() })
	reads := 0
	files.Pin("domainforge.yaml", []byte("seed\n"), func() ([]byte, error) {
		reads++
		return nil, &fs.PathError{Op: "open", Path: "domainforge.yaml", Err: core.ErrNotRegular}
	})
	data, err := fs.ReadFile(files, "domainforge.yaml")
	require.NoError(t, err)
	assert.Equal(t, "seed\n", string(data))
	_, err = files.ReadFile("domainforge.yaml")
	assert.ErrorIs(t, err, core.ErrNotRegular)
	_, err = files.Open("domainforge.yaml")
	assert.ErrorIs(t, err, core.ErrNotRegular)
	assert.Equal(t, 2, reads)
	other, err := files.ReadFile("domainforge.yaml.bak")
	assert.ErrorIs(t, err, fs.ErrNotExist, "other names are the root's: %s", other)
}
