//go:build unix

package store

import (
	"os"
	"syscall"
)

// Trust is the project search's trusted predicate for a start directory
// (core.FindIn.Trusted): an entry, read by Lstat (never through a link),
// is trusted when its owner is the current user, root or the start's
// owner (docs/project-format.md, Finding the project).
func Trust(start string) func(path string) bool {
	me := uint32(os.Geteuid())
	owners := map[uint32]bool{me: true, 0: true}
	if uid, ok := ownerOf(start); ok {
		owners[uid] = true
	}
	return func(path string) bool {
		uid, ok := ownerOf(path)
		return ok && owners[uid]
	}
}

func ownerOf(path string) (uint32, bool) {
	fi, err := os.Lstat(path)
	if err != nil {
		return 0, false
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return st.Uid, true
}
