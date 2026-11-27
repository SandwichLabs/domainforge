//go:build !js

package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"

	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/gen"
)

// The Outputs panel lists the directories a run removes after the files,
// one line each ("empty directory"); the cursor and its count stay on the
// files.
func TestGenerate_OutputsListRemovedDirs(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	gw := &h.m.gw
	gw.run = &core.GenOut{
		Files: []core.GenFile{{Path: "gen/eval/go/bundle.go", Target: gen.TargetEval, Status: gen.StatusRemoved}},
		Dirs:  []core.GenDir{{Path: "gen/eval/go", Target: gen.TargetEval}},
	}
	h.m.syncOutputs()
	out := ansi.Strip(strings.Join(h.m.outputsPanel(70, 12), "\n"))
	assert.Contains(t, out, "gen/eval/go/bundle.go")
	assert.Regexp(t, `gen/eval/go/ +empty directory`, out)
	assert.Contains(t, out, "1/1", "the count is the files'")
	assert.Equal(t, "gen/eval/go/bundle.go", gw.outCur.key)
}
