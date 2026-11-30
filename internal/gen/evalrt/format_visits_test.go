package evalrt

import (
	"math/rand/v2"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// formatTable reads formats_table_test.tsv: the format table of
// internal/model (a model test holds the file to it), as name, cap and
// expression.
func formatTable(t *testing.T) (names []string, caps map[string]int, exprs map[string]string) {
	t.Helper()
	data, err := os.ReadFile("formats_table_test.tsv")
	require.NoError(t, err)
	caps, exprs = map[string]int{}, map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		f := strings.SplitN(line, "\t", 3)
		require.Len(t, f, 3)
		n, err := strconv.Atoi(f[1])
		require.NoError(t, err)
		names = append(names, f[0])
		caps[f[0]], exprs[f[0]] = n, f[2]
	}
	return names, caps, exprs
}

// The Pike VM's worst case for a format at its cap stays well below the
// evaluators' budget of StepBudget visits, so a format constraint never
// ends as too_costly (the cap is checked first, so no longer value runs the
// expression). Adversarial values of exactly the cap's length: one long
// run of each class the grammar loops over, the near-misses of every
// structure, and random strings of the grammar's alphabet.
func TestFormats_WorstCaseVisitsAtTheCapAreBelowTheBudget(t *testing.T) {
	names, caps, exprs := formatTable(t)
	rnd := rand.New(rand.NewPCG(126, 4))
	alphabet := map[string]string{
		"uuid":          "0123456789abcdefABCDEF-",
		"email":         "aZ09.!#$%&'*+/=?^_`{|}~-@",
		"uri":           "aZ09+.-:/?#[]@!$&'()*+,;=%~_vV",
		"date":          "0123456789-T:Z",
		"date-time":     "0123456789-:.TZ+",
		"time":          "0123456789:.Z+-",
		"ipv4":          "0123456789.",
		"ipv6":          "0123456789abcdefABCDEF:.",
		"hostname":      "aZ09-.",
		"uri-reference": "aZ09+.-:/?#[]@!$&'()*+,;=%~_vV",
	}
	prefix := map[string][]string{
		"uuid":          {"", "00000000-", "00000000-0000-0000-0000-"},
		"email":         {"", "a@", "a@b.", "a@" + strings.Repeat("b", 63) + "."},
		"uri":           {"", "a:", "a://", "a://u@", "a://[", "a://[::", "a://[1:2:3:4:5:6:", "a://h:", "a:/", "a:?", "a:#", "a://h/%41/", "a://[v1."},
		"date":          {"", "2024-", "2024-02-"},
		"date-time":     {"", "2024-02-29T", "2024-02-29T10:30:00.", "2024-02-29T10:30:00+05:"},
		"time":          {"", "10:30:00.", "10:30:00+05:"},
		"ipv4":          {"", "1.", "1.2.3."},
		"ipv6":          {"", "1:", "::", "1::", "1:2:3:4:5:6:", "::1.2.3."},
		"hostname":      {"", "a.", strings.Repeat("a", 63) + ".", "a-"},
		"uri-reference": {"", "//", "//u@", "//[", "//[::", "//[1:2:3:4:5:6:", "//h:", "/", "a/", "?", "#", "a:", "a://"},
	}
	fill := map[string][]string{
		"uuid":          {"0", "f", "-"},
		"email":         {"a", "-", ".", "a.", "a-", "!", "@"},
		"uri":           {"a", "%41", "%4", "/", ":", "1.", "1:", "::", ":1", "[", "@", "a@", "?", "#", "-", ".", "25", "256", "a.b", "[::1]"},
		"date":          {"0", "-", "1"},
		"date-time":     {"0", "1", ".", "9"},
		"time":          {"0", "1", ".", "9"},
		"ipv4":          {"1", ".", "25", "0."},
		"ipv6":          {"1", ":", "f", "a:", "1.", "::"},
		"hostname":      {"a", "-", ".", "a.", "a-", "a-a", strings.Repeat("a", 62)},
		"uri-reference": {"a", "%41", "%4", "/", ":", "1.", "1:", "::", ":1", "[", "@", "a@", "?", "#", "-", ".", "25", "256", "a.b", "!", "[::1]"},
	}
	for _, name := range names {
		x := testRegex(exprs[name])
		max, worst := 0, ""
		try := func(s string) {
			s = clipRunes(s, caps[name])
			_, v := pikeMatch(x.Prog, x.Start, s, int(^uint(0)>>1))
			if v > max {
				max, worst = v, s
			}
		}
		for _, p := range prefix[name] {
			for _, f := range fill[name] {
				try(p + strings.Repeat(f, caps[name]))
			}
		}
		for range 400 {
			p := prefix[name][rnd.IntN(len(prefix[name]))]
			var b strings.Builder
			b.WriteString(p)
			for b.Len() < caps[name] {
				if rnd.IntN(3) == 0 {
					f := fill[name][rnd.IntN(len(fill[name]))]
					b.WriteString(strings.Repeat(f, 1+rnd.IntN(40)))
				} else {
					a := alphabet[name]
					b.WriteByte(a[rnd.IntN(len(a))])
				}
			}
			try(b.String())
		}
		t.Logf("%s: worst %d visits at %d characters (%q...)", name, max, caps[name], worst[:min(len(worst), 40)])
		assert.Less(t, max, StepBudget/4, "%s: a quarter of the budget at most, so a value near the cap leaves room for the rest of the object", name)
	}
}

func clipRunes(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}
