//go:build !js && !(linux || darwin || freebsd || netbsd || openbsd || dragonfly)

package projects

import "time"

// noFollow is not available here; the Lstat before the open checks.
const noFollow = 0

// lockFile is an exclusive lock file here (no flock): exclusiveLock.
func lockFile(name string) (unlock func(), busy bool, err error) {
	return exclusiveLock(name, time.Now)
}

func lockHint(name string) string {
	return "if no other DomainForge is running, remove " + name + " and try again"
}
