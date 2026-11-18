//go:build unix

package projects

import "syscall"

// noFollow makes opening the list fail on a symbolic link that replaced it
// after the check.
const noFollow = syscall.O_NOFOLLOW
