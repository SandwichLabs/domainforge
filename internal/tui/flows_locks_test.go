//go:build !js

package tui

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/SandwichLabs/domainforge/internal/model"
)

// REQ-044: a step's locks are shown read-only before its policy.
func TestLockText(t *testing.T) {
	assert.Empty(t, lockText(&model.DocStep{}))
	assert.Equal(t, "holds old  ", lockText(&model.DocStep{Holds: []string{"old"}}))
	assert.Equal(t, "holds a, b; releases a  ", lockText(&model.DocStep{Holds: []string{"a", "b"}, Releases: []string{"a"}}))
}
