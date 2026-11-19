//go:build !js

package projects

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strconv"
	"strings"
	"time"
)

// staleLock is how old an exclusive lock file may get before it is taken
// as left by a process that died: a change holds it for milliseconds.
const staleLock = 30 * time.Second

// exclusiveLock is the lock where there is no flock: name created
// exclusively, holding the holder's pid and the time it was taken, and
// removed to unlock. One older than staleLock (by the time it records, else
// its modification time) was left by a process that died: it is removed
// and the exclusive create tried again, so only one waiter takes it.
func exclusiveLock(name string, now func() time.Time) (unlock func(), busy bool, err error) {
	for attempt := 0; attempt < 2; attempt++ {
		f, err := os.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL|noFollow, 0o600)
		if err == nil {
			taken := now().UTC()
			_, werr := fmt.Fprintf(f, "%d %s\n", os.Getpid(), taken.Format(time.RFC3339Nano))
			if cerr := f.Close(); werr == nil {
				werr = cerr
			}
			if werr != nil {
				_ = os.Remove(name)
				return nil, false, werr
			}
			return func() { _ = os.Remove(name) }, false, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return nil, false, err
		}
		if attempt > 0 || !lockStale(name, now()) {
			return nil, true, nil
		}
		if err := os.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, true, nil
		}
	}
	return nil, true, nil
}

// lockStale reports whether the lock file at name was taken more than
// staleLock before now.
func lockStale(name string, now time.Time) bool {
	info, err := os.Lstat(name)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	taken := info.ModTime()
	if data, err := os.ReadFile(name); err == nil {
		if f := strings.Fields(string(data)); len(f) == 2 {
			if _, err := strconv.Atoi(f[0]); err == nil {
				if t, err := time.Parse(time.RFC3339Nano, f[1]); err == nil {
					taken = t
				}
			}
		}
	}
	return now.Sub(taken) > staleLock
}
