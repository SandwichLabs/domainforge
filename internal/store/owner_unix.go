//go:build unix

package store

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"syscall"

	"github.com/SandwichLabs/domainforge/internal/config"
	"github.com/SandwichLabs/domainforge/internal/core"
)

// Trust is the project search's trusted predicate for a start directory
// (core.FindIn.Trusted): an entry, read by Lstat (never through a link),
// is trusted when its owner is the current user, root or the start's
// owner (docs/project-format.md, Finding the project). The start's owner
// is its directory's (Stat: the start may be a logical $PWD through a
// link, whose own owner says nothing).
func Trust(start string) func(path string) bool {
	return trustWith(os.Stat, os.Lstat, start)
}

// trustWith is Trust over its stat functions (tests fake an owner).
func trustWith(stat, lstat func(string) (fs.FileInfo, error), start string) func(path string) bool {
	owners := ownersOf(stat, start)
	return func(path string) bool {
		uid, ok := uidOf(lstat(path))
		return ok && owners[uid]
	}
}

// ownersOf is the trusted owners for a start: the current user, root and
// the start directory's owner.
func ownersOf(stat func(string) (fs.FileInfo, error), start string) map[uint32]bool {
	owners := map[uint32]bool{uint32(os.Geteuid()): true, 0: true}
	if uid, ok := uidOf(stat(start)); ok {
		owners[uid] = true
	}
	return owners
}

func uidOf(fi fs.FileInfo, err error) (uint32, bool) {
	if err != nil {
		return 0, false
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return st.Uid, true
}

// ReadTrusted is the project search's checked read for a start directory
// (core.FindIn.Read, core.Deps.ReadTrusted): it opens path once, never
// through a symbolic link (O_NOFOLLOW) and never blocking on a FIFO or a
// device (O_NONBLOCK), checks on that handle (fstat) that it is a regular
// file whose owner Trust would accept, and reads at most
// config.MaxProjectFile from it. Nothing is decided by one look and read
// by another, so a swap in a shared parent cannot slip a link, a FIFO or
// someone else's file in between.
func ReadTrusted(start string) func(path string) ([]byte, error) {
	return readTrustedWith(ownersOf(os.Stat, start), nil)
}

// readTrustedWith is ReadTrusted with its owners; opened, when set, runs
// on the handle before it is checked (tests swap the file there).
func readTrustedWith(owners map[uint32]bool, opened func(path string)) func(path string) ([]byte, error) {
	return func(path string) ([]byte, error) {
		f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_NOCTTY, 0)
		switch {
		case errors.Is(err, syscall.ELOOP):
			return nil, &fs.PathError{Op: "open", Path: path, Err: core.ErrNotRegular}
		case err != nil:
			return nil, err
		}
		defer func() { _ = f.Close() }()
		if opened != nil {
			opened(path)
		}
		fi, err := f.Stat()
		if err != nil {
			return nil, err
		}
		if uid, ok := uidOf(fi, nil); !ok || !owners[uid] {
			return nil, &fs.PathError{Op: "open", Path: path, Err: core.ErrUntrusted}
		}
		if !fi.Mode().IsRegular() {
			return nil, &fs.PathError{Op: "open", Path: path, Err: core.ErrNotRegular}
		}
		data, _, err := config.ReadCapped(f, path)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", path, err)
		}
		return data, nil
	}
}
