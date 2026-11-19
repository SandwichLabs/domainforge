//go:build !js && !(linux || darwin || freebsd || netbsd || openbsd || dragonfly)

package projects

import (
	"errors"
	"io/fs"
	"os"
)

// noFollow is not available here; the Lstat before the open checks.
const noFollow = 0

// tryLock creates name exclusively and removes it to unlock: busy when it
// exists. A process that dies holding it leaves it behind, so the error
// after the wait says to remove it.
func tryLock(name string) (unlock func(), busy bool, err error) {
	f, err := os.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return nil, true, nil
	}
	if err != nil {
		return nil, false, err
	}
	_ = f.Close()
	return func() { _ = os.Remove(name) }, false, nil
}

func lockHint(name string) string {
	return "if no other DomainForge is running, remove " + name + " and try again"
}
