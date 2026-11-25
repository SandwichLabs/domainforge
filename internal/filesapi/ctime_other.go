//go:build !linux && !darwin && !js

package filesapi

import "os"

// ctime: no change time here, so the swap check is the device, inode and
// size alone.
func ctime(os.FileInfo) (int64, bool) { return 0, false }
