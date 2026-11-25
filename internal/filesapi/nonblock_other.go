//go:build !unix && !js

package filesapi

// syscallNonblock is 0 where there is no O_NONBLOCK to ask for.
const syscallNonblock = 0
