package tlacheck

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// IsSpaceCap is true for the caps a smaller model can stay under (its
// distinct states, their memory, one set's size) and false for the
// others (nesting, depth, an input's size, tokens, timeouts).
func TestCheck_SpaceCap(t *testing.T) {
	explode := mod("VARIABLES x, y\nInit == x = 0 /\\ y = 0\nNext == x' \\in 0..1000 /\\ y' \\in 0..1000\nSpec == Init /\\ [][Next]_<<x, y>>")
	_, err := checkSrc(t, explode, cfgOf(), Options{Limits: Limits{MaxStates: 5000}})
	requireCode(t, err, CodeTooLarge)
	assert.True(t, IsSpaceCap(err), "states")

	_, err = checkSrc(t, explode, cfgOf(), Options{Limits: Limits{MaxMemory: 100_000}})
	requireCode(t, err, CodeTooLarge)
	assert.True(t, IsSpaceCap(err), "memory")

	big := mod("VARIABLE x\nInit == x \\in [1..30 -> 1..30]\nNext == UNCHANGED x\n" + spec1)
	_, err = checkSrc(t, big, cfgOf(), Options{})
	requireCode(t, err, CodeTooLarge)
	assert.True(t, IsSpaceCap(err), "a set's size")

	deep := mod("RECURSIVE F(_)\nF(n) == IF n = 0 THEN 0 ELSE 1 + F(n - 1)\nVARIABLE x\nInit == x = F(1000000)\nNext == UNCHANGED x\n" + spec1)
	_, err = checkSrc(t, deep, cfgOf(), Options{})
	requireCode(t, err, CodeTooLarge)
	assert.False(t, IsSpaceCap(err), "evaluation depth")

	lim := DefaultLimits()
	lim.MaxTokens = 10
	_, err = lex("M", strings.Repeat("x ", 11), lim)
	requireCode(t, err, CodeTooLarge)
	assert.False(t, IsSpaceCap(err), "tokens")
	assert.False(t, IsSpaceCap(nil))
}
