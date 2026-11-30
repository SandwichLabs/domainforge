//go:build pele

package gen

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/model"
)

// TestPele_Diagrams renders every Mermaid diagram the docs target writes
// for the checkout example, spec/, the hostile fixture and the grouped-transitions fixture (a guard over 80 bytes, a short && guard, a group of three from-states) with Pele, a
// Mermaid renderer, under node (task docs:diagrams sets DOMAINFORGE_PELE
// to the pinned copy): any parse or render error fails. GitHub draws with
// mermaid.js, so Pele is a proxy for it, not the renderer itself.
func TestPele_Diagrams(t *testing.T) {
	t.Parallel()
	peleJS := os.Getenv("DOMAINFORGE_PELE")
	require.NotEmpty(t, peleJS, "run task docs:diagrams (it sets DOMAINFORGE_PELE to the pinned Pele)")
	require.FileExists(t, peleJS)
	spec, err := model.Load(os.DirFS("../../spec"))
	require.NoError(t, err)
	n := 0
	hostile := func() string {
		n++
		return hostileText[n%len(hostileText)] + " " + strings.Join(hostileText, " ")
	}
	dir := t.TempDir()
	block := regexp.MustCompile("(?s)```mermaid\n(.*?)\n```")
	count := map[string]int{}
	for name, p := range map[string]*model.Project{"checkout": loadExample(t), "spec": spec, "hostile": mutated(t, hostile), "grouped": withGroupedTransitions(t)} {
		fs, _ := docsFiles(t, p, nil)
		for _, f := range fs {
			for i, m := range block.FindAllSubmatch(f.Data, -1) {
				file := fmt.Sprintf("%s-%s-%02d.mmd", name, strings.TrimSuffix(filepath.Base(f.Path), ".md"), i+1)
				require.NoError(t, os.WriteFile(filepath.Join(dir, file), m[1], 0o600))
				count[name]++
			}
		}
	}
	for _, name := range []string{"checkout", "spec", "hostile", "grouped"} {
		require.Positive(t, count[name], "%s has diagrams", name)
	}
	// Not vacuous: a diagram that does not parse must fail.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "zz-broken.mmd"), []byte("stateDiagram-v2\n  s1 --> : : -->\n  state \"x as\n"), 0o600))
	var out, stderr bytes.Buffer
	cmd := exec.Command("node", "../../scripts/pele-check.mjs", peleJS, dir)
	cmd.Stdout, cmd.Stderr = &out, &stderr
	require.NoError(t, cmd.Run(), stderr.String())
	seen := 0
	sc := bufio.NewScanner(&out)
	for sc.Scan() {
		var r struct {
			File  string  `json:"file"`
			OK    bool    `json:"ok"`
			Error *string `json:"error"`
		}
		require.NoError(t, json.Unmarshal(sc.Bytes(), &r), sc.Text())
		if r.File == "zz-broken.mmd" {
			assert.False(t, r.OK, "a broken diagram fails")
			continue
		}
		seen++
		if !r.OK {
			src, _ := os.ReadFile(filepath.Join(dir, r.File))
			assert.True(t, r.OK, "%s: %s\n%s", r.File, *r.Error, src)
		}
	}
	assert.Equal(t, count["checkout"]+count["spec"]+count["hostile"]+count["grouped"], seen, "every diagram rendered")
	t.Logf("rendered %d diagrams: %v", seen, count)
}
