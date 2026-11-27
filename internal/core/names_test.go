package core

import (
	"strings"
	"testing"
	"unicode"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/gen"
	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/model/modeltest"
)

// The rune checks before they shared model's (frozen copies, verbatim).
func oldShownHidden(r rune) bool { return r < ' ' || r == 0x7f || unicode.Is(unicode.Cf, r) }
func oldProjectNameRefuses(r rune) bool {
	return r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0)
}

// shownName hides what model.HiddenRune reports. Before, C1 controls
// (U+0080 to U+009F: U+009B is CSI on some terminals) and U+2028/U+2029
// were echoed; those are the only runes it now hides that it showed.
func TestShownName_HidesWhatHiddenRuneReports(t *testing.T) {
	t.Parallel()
	for r := rune(0); r <= unicode.MaxRune; r++ {
		before, now := oldShownHidden(r), model.HiddenRune(r)
		switch {
		case before == now:
		case now && (r >= 0x80 && r <= 0x9f || r == 0x2028 || r == 0x2029):
		default:
			t.Fatalf("U+%04X: before %v, now %v", r, before, now)
		}
	}
	for _, s := range []string{"a\u009bb", "a b", "a\u0085b", "a‮b", "a\nb"} {
		assert.Equal(t, "(not shown)", shownName(s), "%q", s)
	}
	assert.Equal(t, "api_version", shownName("api_version"))
	for _, n := range modeltest.HostileNames() {
		if len(n) <= gen.MaxEcho && !strings.ContainsFunc(n, model.HiddenRune) {
			assert.Equal(t, n, shownName(n))
		}
	}
}

// A project name refuses a line break as its message says: U+2028 and
// U+2029 were accepted before; nothing else changed (format characters
// such as the zero-width non-joiner stay allowed).
func TestProjectName_RefusesLineSeparators(t *testing.T) {
	t.Parallel()
	for r := rune(0); r <= unicode.MaxRune; r++ {
		before, now := oldProjectNameRefuses(r), projectNameRefuses(r)
		if before != now && !(now && (r == 0x2028 || r == 0x2029)) {
			t.Fatalf("U+%04X: before %v, now %v", r, before, now)
		}
	}
	hint := func(string) string { return "" }
	for _, n := range []string{"Check out", "Check out", "Check\nout", "Check\u0085out"} {
		err := checkProjectIdentity(&n, nil, nil, hint)
		require.Error(t, err, "%q", n)
		assert.Equal(t, CodeProjectBadName, codeOf(err))
	}
	for _, n := range []string{"Checkout", "م‌ی", "fam \U0001f468‍\U0001f469", "Café"} {
		assert.NoError(t, checkProjectIdentity(&n, nil, nil, hint), "%q", n)
	}
}
