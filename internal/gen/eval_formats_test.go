package gen

import (
	"context"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/model"
)

// The formats' fixture: every kind of field a format applies to.
const evalFormatsDoc = `
contexts:
  - name: Fm
    objects:
      - name: Person
        kind: aggregate
        fields:
          - {name: id, type: uuid, identity: true}
      - name: Doc
        kind: aggregate
        fields:
          - {name: id, type: uuid, identity: true}
          - {name: owner, type: ref Person}
          - {name: reviewers, type: "list ref Person"}
          - {name: mail, type: email}
          - {name: site, type: uri}
          - {name: ids, type: list uuid}
          - {name: note, type: string, format: email, pattern: "^[a-z]"}
          - {name: both, type: uuid, format: email}
          - {name: when, type: string, format: date-time}
`

// formatStrings is a corpus for the three formats: the grammars' own
// strings, their near misses, and random strings of their alphabets, the
// same list for every caller (a fixed seed).
func formatStrings() []string {
	out := []string{"", " ", "x", "o1", "not-a-uuid", "a@b.co", "a@b", " a@b.co", "a@b.co\n", "http://a/b", "//a/b", "a:", "a://", "mailto:a@b.co",
		"00000000-0000-0000-0000-000000000000", "123E4567-E89B-12D3-A456-426614174000", "123e4567-e89b-12d3-a456-42661417400", "123e4567-e89b-12d3-a456-426614174000\n",
		"http://[::1]/", "http://[1:2:3:4:5:6:7]/", "http://[v1.x]/", "a@" + strings.Repeat("b", 63), "a@" + strings.Repeat("b", 64), "é@a.co", "a@é.co",
		"http://a/%41", "http://a/%4", "\u212a:", "ａ:b", "a:\u00e9", "\xff", "a@b\xff", strings.Repeat("a", 254) + "@b", "a@" + strings.Repeat("b.", 126) + "c",
		"a:" + strings.Repeat("b", 8190), "a:" + strings.Repeat("b", 8191), strings.Repeat("0", 36), strings.Repeat("0", 37)}
	rnd := rand.New(rand.NewPCG(126, 9))
	alphabets := []string{"0123456789abcdefABCDEF-", "aZ09.!#$%&'*+/=?^_`{|}~-@", "aZ09+.-:/?#[]@!$&'()*+,;=%~_vV", "a-é\u212a ０\n\x00:@.%"}
	pieces := []string{"00000000-", "0000-", "a@", "b.", "http://", "a:", "//", "[::1]", "%41", "%4", "[", "]", "@", "?", "#", "-"}
	for range 1500 {
		var b strings.Builder
		for range 1 + rnd.IntN(14) {
			if rnd.IntN(3) == 0 {
				b.WriteString(pieces[rnd.IntN(len(pieces))])
				continue
			}
			a := []rune(alphabets[rnd.IntN(len(alphabets))])
			for range 1 + rnd.IntN(6) {
				b.WriteRune(a[rnd.IntN(len(a))])
			}
		}
		out = append(out, b.String())
	}
	return out
}

// formatState puts s in every format field of Doc (a long one in the uri
// alone, for the payload's 64 KiB) and s and next in each list.
func formatState(s, next string) map[string]any {
	if len(s) > 1000 {
		return map[string]any{"site": s}
	}
	state := map[string]any{}
	for _, f := range []string{"owner", "mail", "site", "note", "both", "when"} {
		state[f] = s
	}
	for _, f := range []string{"ids", "reviewers"} {
		state[f] = []any{s, next}
	}
	return state
}

// The Go evaluator and DomainForge say the same of every string in every
// format field: the same issues, in the same order, with the same text.
func TestEval_FormatsAgreeWithModel(t *testing.T) {
	t.Parallel()
	p := projectFrom(t, evalFormatsDoc)
	ev, _ := evalBundle(t, p)
	or := newEvalOracle(t, p)
	_, doc := p.Contexts[0], p.Contexts[0].Objects[1]
	require.Equal(t, "Doc", doc.Name)
	ctx := context.Background()
	strs := formatStrings()
	bad := 0
	for i, s := range strs {
		state := formatState(s, strs[(i+1)%len(strs)])
		mp := evalWireModel(t, state)
		want, err := model.CheckInstance(ctx, p, or.sc, doc, mp)
		require.NoError(t, err)
		got, err := ev.CheckObject("Fm.Doc", evalWire(t, state))
		require.NoError(t, err)
		require.Len(t, got.Fields, len(want.Issues), "%q", s)
		for j, w := range want.Issues {
			assert.Equal(t, w.Path, got.Fields[j].Path, "%q", s)
			assert.Equal(t, w.Kind, got.Fields[j].Kind, "%q", s)
			if w.Kind == "format" {
				assert.Equal(t, w.Message, got.Fields[j].Message, "%q", s)
			}
			assert.NotEqual(t, "constraint_error", got.Fields[j].Kind, "%q", s)
			if w.Kind == "format" {
				bad++
			}
		}
	}
	assert.Greater(t, bad, 1000, "the corpus has many format failures")
}

// The TypeScript runtime's corpus (task eval:ts): the same fixture and
// strings through both evaluators, which must give the same issues.
func (c *tsCorpus) formats(t *testing.T) {
	t.Helper()
	p := projectFrom(t, evalFormatsDoc)
	c.bundle("formats", p)
	strs := formatStrings()
	for i, s := range strs {
		c.checkObject("formats", "Fm.Doc", formatState(s, strs[(i+1)%len(strs)]))
	}
}
