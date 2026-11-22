//go:build !js

package tui

import "github.com/SandwichLabs/domainforge/internal/textsafe"

// Text from the model, the disk and the operations is drawn into fixed
// cells, so it must not carry line breaks or terminal controls: a newline
// would break the frame and an escape byte could restyle or move the
// cursor. The rules are internal/textsafe's (shared with the playground's
// diagram).

// oneLine makes s safe for a single-line cell (textsafe.OneLine).
func oneLine(s string) string { return textsafe.OneLine(s) }

// clean keeps line breaks for text that wraps (textsafe.Clean).
func clean(s string) string { return textsafe.Clean(s) }
