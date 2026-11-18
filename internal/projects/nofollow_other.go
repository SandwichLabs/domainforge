//go:build !js && !unix

package projects

// noFollow is not available here; the Lstat before the open checks.
const noFollow = 0
