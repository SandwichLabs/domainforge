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
          - {name: sites, type: list uri}
          - {name: ids, type: list uuid}
          - {name: note, type: string, format: email, pattern: "^[a-z]"}
          - {name: both, type: uuid, format: email}
          - {name: when, type: string, format: iri}
          - {name: day, type: string, format: date}
          - {name: at, type: string, format: date-time}
          - {name: clock, type: string, format: time}
          - {name: v4, type: string, format: ipv4}
          - {name: v6, type: string, format: ipv6}
          - {name: host, type: string, format: hostname}
          - {name: uref, type: string, format: uri-reference}
          - {name: uuidhost, type: uuid, format: hostname}
          - {name: uuidref, type: uuid, format: uri-reference}
          - {name: siteref, type: uri, format: uri-reference}
          - {name: mailref, type: email, format: uri-reference}
          - {name: hostref, type: ref Host}
          - {name: urefref, type: ref UriRef}
      - name: Host
        kind: aggregate
        fields:
          - {name: id, type: string, format: hostname, identity: true}
      - name: UriRef
        kind: aggregate
        fields:
          - {name: id, type: uri, format: uri-reference, identity: true}
`

// formatStrings is a corpus for the ten formats: the grammars' own
// strings, their near misses, and random strings of their alphabets, the
// same list for every caller (a fixed seed).
func formatStrings() []string {
	out := []string{"", " ", "x", "o1", "not-a-uuid", "a@b.co", "a@b", " a@b.co", "a@b.co\n", "http://a/b", "//a/b", "a:", "a://", "mailto:a@b.co",
		"00000000-0000-0000-0000-000000000000", "123E4567-E89B-12D3-A456-426614174000", "123e4567-e89b-12d3-a456-42661417400", "123e4567-e89b-12d3-a456-426614174000\n",
		"http://[::1]/", "http://[1:2:3:4:5:6:7]/", "http://[v1.x]/", "a@" + strings.Repeat("b", 63), "a@" + strings.Repeat("b", 64), "é@a.co", "a@é.co",
		"http://a/%41", "http://a/%4", "\u212a:", "ａ:b", "a:\u00e9", "\xff", "a@b\xff", strings.Repeat("a", 254) + "@b", "a@" + strings.Repeat("b.", 126) + "c",
		"a:" + strings.Repeat("b", 8190), "a:" + strings.Repeat("b", 8191), strings.Repeat("0", 36), strings.Repeat("0", 37),
		"2024-01-15", "2024-02-29", "2023-02-29", "1900-02-29", "2000-02-29", "0000-01-01", "2024-13-01", "2024-04-31",
		"2024-01-15T10:30:00Z", "2024-01-15T10:30:00.5+05:30", "2024-01-15T10:30:00", "2024-01-15t10:30:00z", "2024-12-31T23:59:60Z", "2024-01-15 10:30:00Z",
		"10:30:00Z", "10:30:00.123-08:00", "24:00:00Z", "10:30:00",
		"0.0.0.0", "255.255.255.255", "256.1.1.1", "01.2.3.4", "1.2.3", "192.0.2.1",
		"::", "::1", "2001:db8::1", "::ffff:192.0.2.1", "1:2:3:4:5:6:7", "1::2::3", "fe80::1%eth0", "1:2:3:4:5:6:1.2.3.4",
		"localhost", "example.com", "a-b.example", "-a.com", "a-.com", "a_b.com", "example.com.", strings.Repeat("a", 63) + ".com", strings.Repeat("a", 64) + ".com", strings.Repeat("a.", 126) + "a", strings.Repeat("a.", 127) + "a",
		"/a/b", "a/b", "../x?y#z", "#f", "?q", "a:b", "1a:b", "./a:b", "//h/p", "//[::1]:80/x", "a b", "%41", "%zz"}
	rnd := rand.New(rand.NewPCG(126, 9))
	alphabets := []string{"0123456789abcdefABCDEF-", "aZ09.!#$%&'*+/=?^_`{|}~-@", "aZ09+.-:/?#[]@!$&'()*+,;=%~_vV", "a-é\u212a ０\n\x00:@.%",
		"0123456789-T:Z.+tz ", "0123456789.:abcdefABCDEF%", "aZ09-._ ", "0123456789-:.TZ+"}
	pieces := []string{"00000000-", "0000-", "a@", "b.", "http://", "a:", "//", "[::1]", "%41", "%4", "[", "]", "@", "?", "#", "-",
		"2024-", "02-29", "T10:30:00", "Z", "+05:30", ".5", "1.", "255.", "::", "1:2:", "a.", "-a", "../", "a/b:"}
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
	for _, f := range []string{"owner", "mail", "site", "note", "both", "when", "day", "at", "clock", "v4", "v6", "host", "uref",
		"uuidhost", "uuidref", "siteref", "mailref", "hostref", "urefref"} {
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
	c.checkObject("formats", "Fm.Doc", worstCaseSites(true))
	c.checkObject("formats", "Fm.Doc", worstCaseSites(false))
}

// worstCaseSites is seven uris of the cap's length (a 64 KiB payload holds
// that many): valid ones, or each broken by a last space.
func worstCaseSites(valid bool) map[string]any {
	site := "a:" + strings.Repeat("b", 8190)
	if !valid {
		site = site[:len(site)-1] + " "
	}
	sites := make([]any, 7)
	for i := range sites {
		sites[i] = site
	}
	return map[string]any{"id": "00000000-0000-4000-8000-000000000001", "sites": sites}
}

// A format check never ends in constraint_error, however many worst-case
// values one payload holds: each value is its own run, in core and in the
// Go evaluator (and the TypeScript one, in its corpus).
func TestEval_FormatsSevenWorstCaseUrisNeverErr(t *testing.T) {
	t.Parallel()
	p := projectFrom(t, evalFormatsDoc)
	ev, _ := evalBundle(t, p)
	or := newEvalOracle(t, p)
	doc := p.Contexts[0].Objects[1]
	for _, valid := range []bool{true, false} {
		state := worstCaseSites(valid)
		want, err := model.CheckInstance(context.Background(), p, or.sc, doc, evalWireModel(t, state))
		require.NoError(t, err)
		got, err := ev.CheckObject("Fm.Doc", evalWire(t, state))
		require.NoError(t, err)
		wantFormat := 0
		if !valid {
			wantFormat = 7
		}
		var coreKinds, goKinds []string
		for _, is := range want.Issues {
			coreKinds = append(coreKinds, is.Kind)
		}
		for _, f := range got.Fields {
			goKinds = append(goKinds, f.Kind)
		}
		for name, issues := range map[string][]string{"core": coreKinds, "go": goKinds} {
			assert.NotContains(t, issues, "constraint_error", "%s, valid=%t", name, valid)
			assert.Len(t, issues, wantFormat, "%s, valid=%t", name, valid)
			for _, k := range issues {
				assert.Equal(t, "format", k, name)
			}
		}
	}
}
