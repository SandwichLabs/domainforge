//go:build !js

package cli

import "syscall"

// oNonblock is open(2)'s O_NONBLOCK: openRegular's open never waits on a
// FIFO's writer.
const oNonblock = syscall.O_NONBLOCK
