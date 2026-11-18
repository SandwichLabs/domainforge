//go:build unix

package tui

import (
	"os/signal"
	"syscall"

	"golang.org/x/sys/unix"
)

// canSuspend reports whether ctrl+z can stop the process: a job-control
// shell put it in its own process group (not the session leader's), and
// SIGTSTP is not ignored. Under sh -c, docker run -it or script nothing
// would resume it, so the TUI must not stop.
func canSuspend() bool {
	sid, err := unix.Getsid(0)
	if err != nil {
		return false
	}
	return suspendable(syscall.Getpgrp(), sid, signal.Ignored(syscall.SIGTSTP))
}
