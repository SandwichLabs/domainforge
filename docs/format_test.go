package docs_test

import (
	"os"
	"strings"
	"testing"

	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The expressions and caps docs/project-behaviour.md, Formats, gives are
// internal/model's table.
func TestFormats_DocsGiveTheTable(t *testing.T) {
	data, err := os.ReadFile("project-behaviour.md")
	require.NoError(t, err)
	doc := string(data)
	for _, d := range model.FormatDefs() {
		assert.Contains(t, doc, "\n  "+d.Name+strings.Repeat(" ", 6-len(d.Name))+d.Expr+"\n", d.Name)
		assert.Contains(t, doc, d.Hint[strings.Index(d.Hint, ", ")+2:], d.Name)
	}
}
