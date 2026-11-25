//go:build unix

package filesapi

import "syscall"

// syscallNonblock opens a file without blocking: an entry swapped for a
// FIFO between its Lstat and its open must not hang the walk (the open
// file's Stat then refuses it).
const syscallNonblock = syscall.O_NONBLOCK
