//go:build !unix && !js

package tui

func canSuspend() bool { return false }
