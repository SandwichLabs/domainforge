//go:build !unix && !js

package bridge

import "errors"

func mkfifoAt(string) error { return errors.ErrUnsupported }
