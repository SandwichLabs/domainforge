//go:build !unix && !js

package filesapi_test

import "errors"

func mkfifo(string) error { return errors.ErrUnsupported }
