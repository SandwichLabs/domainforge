//go:build darwin

package filesapi

import (
	"os"
	"syscall"
)

// ctime is info's change time (nanoseconds), and whether it has one.
func ctime(info os.FileInfo) (int64, bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return st.Ctimespec.Nano(), true
}
