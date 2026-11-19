//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly

package projects

import (
	"errors"
	"os"
	"syscall"
)

// noFollow makes opening the list fail on a symbolic link that replaced it
// after the check.
const noFollow = syscall.O_NOFOLLOW

// lockFile takes an exclusive flock on name (made if missing, never through
// a link, and never removed): busy when another process holds it. The
// kernel releases it if the process dies.
func lockFile(name string) (unlock func(), busy bool, err error) {
	f, err := os.OpenFile(name, os.O_RDWR|os.O_CREATE|noFollow, 0o600)
	if err != nil {
		return nil, false, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EINTR) {
			return nil, true, nil
		}
		return nil, false, err
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, false, nil
}

func lockHint(string) string { return "try again once the other DomainForge has finished" }
