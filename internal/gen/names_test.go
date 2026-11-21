package gen

import (
	"fmt"
	"path"
	"slices"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"

	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/model/modeltest"
)

// The checks before they shared model.HiddenRune and model.CleanRelPath
// (frozen copies, verbatim), against the current ones.

func oldHidden(r rune) bool {
	return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029' || r == '\u00ad'
}
func oldCheckText(v string) error {
	switch {
	case strings.TrimSpace(v) == "":
		return fmt.Errorf("it is empty")
	case len(v) > MaxText:
		return fmt.Errorf("it is longer than %d characters", MaxText)
	case strings.ContainsFunc(v, func(r rune) bool { return r < ' ' || r == 0x7f }):
		return fmt.Errorf("it has control characters")
	}
	return nil
}
func oldCheckOutput(p string, dir bool) string {
	// Compared ignoring case: on macOS Contexts/ is contexts/.
	lp := strings.ToLower(p)
	segs := strings.Split(p, "/")
	switch {
	case p == "":
		return "is empty"
	case len(p) > MaxPath:
		return fmt.Sprintf("is longer than %d bytes", MaxPath)
	case dir && len(p) > MaxPath-MaxSegment-1:
		// Its files' paths (a name under it) must fit MaxPath too: the
		// manifest checks them as outputs.
		return fmt.Sprintf("is longer than %d bytes (a directory: the files in it must fit %d)", MaxPath-MaxSegment-1, MaxPath)
	case slices.ContainsFunc(segs, func(seg string) bool { return len(seg) > MaxSegment }):
		return fmt.Sprintf("has a name longer than %d bytes", MaxSegment)
	case slices.ContainsFunc(segs, func(seg string) bool { return strings.TrimSpace(seg) != seg }):
		return "has a name that starts or ends with a space"
	case strings.Contains(p, `\`) || strings.HasPrefix(p, "/") || (len(p) > 1 && p[1] == ':'):
		return "must be a relative, slash-separated path"
	case path.Clean(p) != p || p == "." || p == ".." || strings.HasPrefix(p, "../"):
		return "must be a clean path inside the project (no .., no trailing /)"
	case lp == model.ProjectFile || lp == model.GlossaryFile || lp == model.RequirementsFile ||
		lp == model.ContextsDir || strings.HasPrefix(lp, model.ContextsDir+"/") ||
		lp == ManifestFile:
		return "would overwrite the model or the generators' manifest"
	case modelFileParent(lp):
		return "would be inside a model file"
	case slices.ContainsFunc(strings.Split(p, "/"), func(seg string) bool { return strings.HasPrefix(seg, ".") }):
		return "must not be or be in a hidden file or directory"
	case !dir && !slices.Contains([]string{".yaml", ".yml", ".json"}, path.Ext(lp)):
		return "must end in .yaml, .yml or .json"
	}
	return ""
}
func TestHidden_SameRunesAsBefore(t *testing.T) {
	for r := rune(0); r <= unicode.MaxRune; r++ {
		if oldHidden(r) != model.HiddenRune(r) {
			t.Fatalf("U+%04X: hidden %v, HiddenRune %v", r, oldHidden(r), model.HiddenRune(r))
		}
	}
}

// checkOutput accepts and refuses exactly what it did, with the same
// message, over the corpus and outputs that pass every other rule but one.
func TestCheckOutput_SameAsBeforeOverHostileNames(t *testing.T) {
	for _, dir := range []bool{false, true} {
		for _, n := range append(modeltest.HostileNames(), hostileOutputs()...) {
			if before, got := oldCheckOutput(n, dir), checkOutput(n, dir); got != before {
				t.Errorf("checkOutput(%q, %v) = %q, before %q", n, dir, got, before)
			}
		}
	}
}

// hostileOutputs are outputs that pass every other rule, each with one
// thing the shared rules refuse.
func hostileOutputs() []string {
	var out []string
	for _, r := range []string{"\x01", "\x1b", "\x7f", "\u0085", "\u009b", "\u00ad", "\u200b", "\u200d", "\u202e", "\u2028", "\u2029", "\ufeff", "\xff"} {
		out = append(out, "gen/a"+r+"b.yaml", "gen/a"+r+"b")
	}
	return append(out, "gen/C:x.yaml", "gen/z:/x.json", "gen/a/c:", "gen/1:x.yaml")
}

func TestCheckText_HiddenAsGenSet(t *testing.T) {
	for _, v := range modeltest.HostileNames() {
		before, now := oldCheckText(v), checkText(v)
		switch {
		case (before == nil) == (now == nil):
			if before != nil {
				assert.Equal(t, before.Error(), now.Error(), v)
			}
		case before == nil:
			// Accepted before, refused now: a hidden character only C0 and
			// DEL were checked for here, which an api_version written in
			// domainforge.yaml (not through gen set) reached.
			assert.True(t, strings.ContainsFunc(v, model.HiddenRune), "%q", v)
			assert.False(t, strings.ContainsFunc(v, func(r rune) bool { return r < ' ' || r == 0x7f }), "%q", v)
			assert.EqualError(t, now, "it has control characters")
		default:
			t.Errorf("checkText(%q) accepts what it refused before", v)
		}
	}
}

var _ = utf8.ValidString
