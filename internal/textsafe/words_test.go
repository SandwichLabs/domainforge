package textsafe

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestPlural(t *testing.T) {
	for n, want := range map[int]string{0: "rules", 1: "rule", 2: "rules", -1: "rules"} {
		assert.Equal(t, want, Plural(n, "rule", "rules"), n)
	}
}
