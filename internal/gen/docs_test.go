package gen

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"unicode"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/goldentest"
	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/model/modeltest"
)

// docsFiles generates p's docs pages, with the run's findings.
func docsFiles(t *testing.T, p *model.Project, ov map[string]Override) ([]*File, *Output) {
	t.Helper()
	out := generate(t, p, ov)
	var fs []*File
	for _, f := range out.Files {
		if f.Target == TargetDocs {
			fs = append(fs, f)
		}
	}
	return fs, out
}

// The checkout example's pages are a golden (go test ./internal/gen
// -update rewrites it), generated twice alike, every line traced; docs is
// off in the example, so its committed gen/ does not have them.
func TestDocs_CheckoutGolden(t *testing.T) {
	// Not parallel: with -update it rewrites a directory other tests read.
	p := loadExample(t)
	cfgs, err := Resolve(p, nil)
	require.NoError(t, err)
	for _, c := range cfgs {
		if c.Target.Name == TargetDocs {
			assert.True(t, c.Idle(), "docs is off unless enabled")
		}
	}
	fs, out := docsFiles(t, p, nil)
	var names []string
	for _, f := range fs {
		names = append(names, f.Path)
	}
	assert.Equal(t, []string{"gen/docs/README.md", "gen/docs/glossary.md", "gen/docs/ordering.md", "gen/docs/payments.md", "gen/docs/requirements.md"}, names)
	dir := filepath.Join("testdata", "docs", "checkout")
	if goldentest.Update() {
		require.NoError(t, os.RemoveAll(dir))
		require.NoError(t, os.MkdirAll(dir, 0o755))
	}
	for _, f := range fs {
		path := filepath.Join(dir, filepath.Base(f.Path))
		if goldentest.Update() {
			require.NoError(t, os.WriteFile(path, f.Data, 0o644))
		}
		want, err := os.ReadFile(path)
		require.NoError(t, err, "run go test ./internal/gen -update")
		assert.Equal(t, string(want), string(f.Data), f.Path)
		checkPage(t, f)
	}
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Len(t, entries, len(fs), "a golden the target no longer writes")
	again, _ := docsFiles(t, p, nil)
	require.Len(t, again, len(fs))
	for i := range fs {
		assert.Equal(t, string(fs[i].Data), string(again[i].Data), "deterministic")
	}
	for _, f := range out.Findings {
		assert.False(t, strings.HasPrefix(f.Code, "gen.docs"), "%v", f)
	}
	// A field's row traces to the field, an edge to its transition.
	ordering := fs[2]
	want := map[string]string{
		"| <code>lines</code> |":              "field Ordering.Order.lines",
		"  s1 --> s2 : OrderPlaced":           "transition Ordering.Order#lifecycle/Draft:OrderPlaced:Placed",
		"| <code>CapturePayment</code> |":     "step Ordering.PlaceOrder/CapturePayment",
		`| <a id="df-rule-r-001"></a>R-001 |`: "rule R-001",
	}
	for i, l := range strings.Split(string(ordering.Data), "\n") {
		for prefix, label := range want {
			if strings.HasPrefix(l, prefix) {
				_, src, ok := ordering.Line(i + 1)
				require.True(t, ok)
				assert.Equal(t, label, src.Label, l)
				delete(want, prefix)
			}
		}
	}
	assert.Empty(t, want, "lines not found")
}

// Generating docs changes no byte of the other targets: the same model
// with and without the docs target gives the same files.
func TestDocs_OtherTargetsUnchanged(t *testing.T) {
	t.Parallel()
	p := loadExample(t)
	p.Gen = []*model.GenTarget{{Name: TargetTLA, Enabled: new(true)}}
	cfgs, err := Resolve(p, nil)
	require.NoError(t, err)
	with, err := Generate(p, cfgs)
	require.NoError(t, err)
	var others []*Config
	for _, c := range cfgs {
		if c.Target.Name != TargetDocs {
			others = append(others, c)
		}
	}
	without, err := Generate(p, others)
	require.NoError(t, err)
	var kept []*File
	for _, f := range with.Files {
		if f.Target != TargetDocs {
			kept = append(kept, f)
		}
	}
	require.Len(t, kept, len(without.Files))
	for i := range kept {
		assert.Equal(t, without.Files[i].Path, kept[i].Path)
		assert.Equal(t, string(without.Files[i].Data), string(kept[i].Data), kept[i].Path)
	}
}

// spec/ (DomainForge modelled in itself) generates with no findings of
// the target but diagram notes, twice alike, every page well formed. Not
// a golden: every slice changes a requirement's status.
func TestDocs_Spec(t *testing.T) {
	t.Parallel()
	p, err := model.Load(os.DirFS("../../spec"))
	require.NoError(t, err)
	fs, out := docsFiles(t, p, nil)
	require.Greater(t, len(fs), 3)
	for _, f := range out.Findings {
		if strings.HasPrefix(f.Code, "gen.docs") {
			assert.Equal(t, CodeDocsDiagramOmitted, f.Code, f.Message)
		}
	}
	again, _ := docsFiles(t, p, nil)
	for i, f := range fs {
		checkPage(t, f)
		assert.Equal(t, string(f.Data), string(again[i].Data), "deterministic")
		assert.Less(t, len(f.Data), 512<<10, "%s: under the blob check's cap", f.Path)
	}
}

// What a page may hold (docs/generation.md, The docs target): the header
// comment, headings, tables with one column count, list items, prose,
// Mermaid blocks in the target's grammar; no raw HTML but the generator's
// own tags, no control or format characters.
var (
	mmdLabel   = `(?:[\p{L}\p{N} _.,()'+*/=!?]|#[0-9]+;)*`
	mmdState   = `(?:\[\*\]|s[0-9]+)`
	mmdGrammar = []*regexp.Regexp{
		regexp.MustCompile(`^stateDiagram-v2$`),
		regexp.MustCompile(`^  state "` + mmdLabel + `" as s[0-9]+$`),
		regexp.MustCompile(`^  ` + mmdState + ` --> ` + mmdState + `( : ` + mmdLabel + `)?$`),
		regexp.MustCompile(`^sequenceDiagram$`),
		regexp.MustCompile(`^  participant p[0-9]+ as ` + mmdLabel + `$`),
		regexp.MustCompile(`^  p[0-9]+(->>|-->>|--x)p[0-9]+: ` + mmdLabel + `$`),
		regexp.MustCompile(`^  Note over p[0-9]+(,p[0-9]+)?: ` + mmdLabel + `$`),
		regexp.MustCompile(`^  opt (Failure|Interruption #40;any step#41;): ` + mmdLabel + `$`),
		regexp.MustCompile(`^  end$`),
	}
	ownTags   = regexp.MustCompile(`<a id="df-[\p{Ll}\p{Lo}\p{N}-]+"></a>|</?code>|<span></span>|\]\(<[^<>\s]*>\)`)
	headingRe = regexp.MustCompile(`^#{1,4} \S`)
	headerRe  = regexp.MustCompile(`^<!-- [^<>]* -->$`)
)

func unescaped(l string, c byte) int {
	n := 0
	for i := 0; i < len(l); i++ {
		if l[i] == '\\' {
			i++
			continue
		}
		if l[i] == c {
			n++
		}
	}
	return n
}

func checkPage(t *testing.T, f *File) {
	t.Helper()
	lines := strings.Split(strings.TrimSuffix(string(f.Data), "\n"), "\n")
	require.True(t, headerRe.MatchString(lines[0]), "%s: header %q", f.Path, lines[0])
	assert.NotContains(t, strings.TrimSuffix(strings.TrimPrefix(lines[0], "<!--"), "-->"), "--")
	fence, cols := false, 0
	for i, l := range lines {
		at := fmt.Sprintf("%s:%d %q", f.Path, i+1, l)
		_, src, ok := f.Line(i + 1)
		require.True(t, ok, at)
		require.NotNil(t, src, at)
		for _, r := range l {
			require.False(t, r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) || unicode.Is(unicode.Cf, r) || r == 0x2028 || r == 0x2029, at)
		}
		if i == 0 {
			continue
		}
		switch {
		case l == "```mermaid":
			require.False(t, fence, at)
			fence = true
			continue
		case l == "```":
			require.True(t, fence, at)
			fence = false
			continue
		case fence:
			okLine := false
			for _, re := range mmdGrammar {
				okLine = okLine || re.MatchString(l)
			}
			assert.True(t, okLine, "not in the Mermaid grammar: %s", at)
			continue
		}
		assert.Zero(t, unescaped(l, '`'), "a raw backtick: %s", at)
		bare := ownTags.ReplaceAllString(l, "")
		assert.Zero(t, unescaped(bare, '<')+unescaped(bare, '&'), "raw HTML or an entity: %s", at)
		switch {
		case l == "":
			cols = 0
		case strings.HasPrefix(l, "|"):
			n := unescaped(l, '|')
			if cols == 0 {
				cols = n
			}
			assert.Equal(t, cols, n, "a table row with another column count: %s", at)
		case strings.HasPrefix(l, "#"):
			assert.True(t, headingRe.MatchString(l), at)
		case strings.HasPrefix(l, "- "):
		default:
			// Prose: nothing at its start opens a block.
			assert.False(t, strings.ContainsAny(l[:1], ">+-=*~ \t"), "a line that opens a block: %s", at)
			assert.False(t, regexp.MustCompile(`^[0-9]+[.)]`).MatchString(l), "an ordered list: %s", at)
		}
	}
	assert.False(t, fence, "%s: a fence left open", f.Path)
}

// hostileText is Markdown, Mermaid and HTML injection, with control and
// format characters, line breaks and the names Mermaid reserves.
var hostileText = []string{
	"x | y", "`code`", "```\n# H\n```", "<script>alert(1)</script>", "<!-- c -->", "-->", "%%{init: {}}%%", "end",
	"[*]", "a;b", "a#b", "\n## Heading", "- item", "1. item", "2) item", "[x](javascript:alert(1))", "![i](http://e/x.png)",
	"&amp; &#60;", "$x$", "*em* _em_", "~~s~~", "a‮b", "a\x1bb", "line\r\nbreak", `\|`, `a\`, "=====", "    indented",
	"> quote", `<a id="x">`, "s1 --> s2", "participant p9 as x", "Note over p1: x", " - x", "#59; #35;", "a\x00b",
	"<code>", "</code>", "| --- |", "+ plus", "\t\ttab",
	"{{ site.x }}", "{% raw %}", "https://evil.example/x", "www.example.com", "a@b.example", "@octocat", ":smile:", "\x01\x02",
}

// shapeOf counts a page's structure: headings, list items, table rows,
// fence lines, Mermaid lines by kind, blank lines and paragraphs (a
// description's lines are one paragraph however many there are).
func shapeOf(data []byte) map[string]int {
	out := map[string]int{}
	fence, prose := false, false
	kind := regexp.MustCompile(`^  (state|participant|Note|opt|end|\[\*\]|s[0-9]+|p[0-9]+)`)
	for _, l := range strings.Split(string(data), "\n") {
		was := prose
		prose = false
		switch {
		case strings.HasPrefix(l, "```"):
			fence = !fence
			out["fence"]++
		case fence:
			out["mermaid "+kind.FindString(l)]++
		case l == "":
			out["blank"]++
		case strings.HasPrefix(l, "#"):
			out["heading "+strings.SplitN(l, " ", 2)[0]]++
		case strings.HasPrefix(l, "- "):
			out["item"]++
		case strings.HasPrefix(l, "|"):
			out[fmt.Sprintf("row of %d", unescaped(l, '|'))]++
		default:
			prose = true
			if !was {
				out["paragraph"]++
			}
		}
	}
	return out
}

// mutated is the checkout example with h's text in every model string the
// pages write, names included (a model with errors still generates on a
// dry run), and an element of each kind added.
func mutated(t *testing.T, h func() string) *model.Project {
	p := loadExample(t)
	src := func() []model.Source {
		line := 7
		return []model.Source{{Ref: h(), Path: h(), Line: &line, Symbol: h(), URL: "https://example.com/a|b<c>`d`", Note: h()},
			{URL: "javascript:alert(1)", Ref: h()}}
	}
	p.Name = h()
	for _, c := range p.Contexts {
		c.Description, c.Sources = h(), src()
		for _, rel := range c.Relations {
			rel.Role, rel.Note = h(), h()
		}
		for _, o := range c.Objects {
			o.Description, o.Sources, o.Schema = h(), src(), h()
			for _, f := range o.Fields {
				f.Description, f.Sources, f.Pattern, f.Format = h(), src(), h(), h()
				f.Enum = append(f.Enum, h())
			}
			for _, m := range o.Machines {
				m.Description, m.Sources = h(), src()
				for _, s := range m.States {
					s.Description = h()
				}
				// A state with a text name, and a transition into it.
				bad := h()
				m.States = append(m.States, &model.State{Name: bad, Terminal: true})
				for _, tr := range m.Transitions {
					tr.Description, tr.Sources, tr.Guard = h(), src(), h()
					tr.Actions = append(tr.Actions, h())
					tr.Effects = map[string]string{"total": h()}
				}
				m.Transitions = append(m.Transitions, &model.Transition{From: m.States[0].Name, To: bad, Event: h(), Command: h(), Guard: h()})
			}
			for _, r := range o.Rules {
				r.Message, r.Expression, r.Sources = h(), h(), src()
			}
			o.Rules = append(o.Rules, &model.Rule{ID: h(), Message: h()})
		}
		for _, fl := range c.Flows {
			fl.Description, fl.Sources = h(), src()
			fl.Instances = append(fl.Instances, &model.Instance{Name: h(), Aggregate: h(), Start: h(), With: map[string]any{h(): h()}})
			for _, s := range fl.Steps {
				s.Actor, s.Policy, s.Sources = h(), h(), src()
				s.Failures = append(s.Failures, &model.Failure{When: h(), Event: h(), Compensation: h(), Instances: []string{h()}})
			}
			fl.Steps = append(fl.Steps, &model.Step{Command: h(), Event: h()})
			fl.Interruptions = append(fl.Interruptions, &model.Interruption{When: h(), Event: h(), Compensation: h(), Instance: h()})
		}
	}
	for _, term := range p.Glossary {
		term.Name, term.Definition, term.Sources = h(), h(), src()
		term.Synonyms, term.Forbidden = []string{h()}, []string{h()}
	}
	for _, q := range p.Requirements {
		q.Title, q.Body, q.ExternalID, q.Status, q.Sources = h(), h(), h(), h(), src()
		q.Acceptance = append(q.Acceptance, h())
	}
	return p
}

// TestDocs_HostileText puts injection into every model string the pages
// write and checks the pages' structure: each page is well formed
// (checkPage) and has exactly the headings, list items, table rows,
// fences and Mermaid lines of the same model with plain text.
func TestDocs_HostileText(t *testing.T) {
	t.Parallel()
	n := 0
	hostile := func() string {
		n++
		return hostileText[n%len(hostileText)] + " " + strings.Join(hostileText, " ")
	}
	m := 0
	plain := func() string {
		m++
		return fmt.Sprintf("Plain%d", m)
	}
	keys := map[string]Override{TargetDocs: {Set: map[string]string{"source_keys": "ref,path,line,symbol,url,note"}}}
	fs, _ := docsFiles(t, mutated(t, hostile), keys)
	want, _ := docsFiles(t, mutated(t, plain), keys)
	require.Len(t, fs, 5)
	require.Len(t, want, 5)
	for i, f := range fs {
		checkPage(t, f)
		assert.Equal(t, shapeOf(want[i].Data), shapeOf(f.Data), "%s: the structure of the plain model's page", f.Path)
		// Only http(s) links: the javascript: source has no link.
		assert.NotContains(t, string(f.Data), "(<javascript:", f.Path)
	}
}

// Page names and anchors: letters and digits of any script (NFC,
// lowercased); a reserved or shared slug takes a short hash of the full
// name, the same in any order, so adding an element never moves another's
// anchor onto it.
func TestDocs_PageNamesAndAnchors(t *testing.T) {
	t.Parallel()
	doc := func(objects string) string {
		return `
contexts:
  - name: Readme
    objects:
` + objects + `
  - name: README_
  - name: "€"
  - name: "注文"
  - name: "Café"
`
	}
	two := "      - {name: Order_Line, kind: entity}\n      - {name: OrderLine, kind: entity}\n      - {name: \"顧客\", kind: entity}\n      - {name: \"Ünïcode\", kind: entity}"
	p := projectFrom(t, doc(two))
	fs, _ := docsFiles(t, p, nil)
	var names []string
	for _, f := range fs {
		names = append(names, filepath.Base(f.Path))
		checkPage(t, f)
	}
	h := func(s string) string { sum := sha256.Sum256([]byte(s)); return hex.EncodeToString(sum[:4]) }
	assert.ElementsMatch(t, []string{"README.md", "context.md", "readme-" + h("Readme") + ".md", "readme-" + h("README_") + ".md", "注文.md", "café.md"}, names)
	var page string
	for _, f := range fs {
		if strings.HasSuffix(f.Path, "readme-"+h("Readme")+".md") {
			page = string(f.Data)
		}
	}
	assert.Contains(t, page, `<a id="df-object-order-line-`+h("Order_Line")+`"></a>`)
	assert.Contains(t, page, `<a id="df-object-order-line-`+h("OrderLine")+`"></a>`)
	assert.Contains(t, page, `<a id="df-object-顧客"></a>`)
	assert.Contains(t, page, `<a id="df-object-ünïcode"></a>`)

	// Order-independent: the same elements in reverse order get the same
	// anchors, and a new element alike in slug never takes an old anchor.
	rev := projectFrom(t, doc("      - {name: \"Ünïcode\", kind: entity}\n      - {name: \"顧客\", kind: entity}\n      - {name: OrderLine, kind: entity}\n      - {name: Order_Line, kind: entity}"))
	d1 := &docs{g: newGenerator(p), pages: map[*model.Context]string{}, anchor: map[any]string{}, page: map[any]string{},
		terms: map[*model.Term]string{}, reqs: map[string]string{}, linked: map[string][]docsBacklink{}, seenLink: map[docsLinkKey]bool{}}
	d1.plan()
	d2 := &docs{g: newGenerator(rev), pages: map[*model.Context]string{}, anchor: map[any]string{}, page: map[any]string{},
		terms: map[*model.Term]string{}, reqs: map[string]string{}, linked: map[string][]docsBacklink{}, seenLink: map[docsLinkKey]bool{}}
	d2.plan()
	byName := func(d *docs, pr *model.Project) map[string]string {
		out := map[string]string{}
		for _, o := range pr.Contexts[0].Objects {
			out[o.Name] = d.anchor[o]
		}
		return out
	}
	assert.Equal(t, byName(d1, p), byName(d2, rev))
	alone := projectFrom(t, doc("      - {name: OrderLine, kind: entity}"))
	d3 := &docs{g: newGenerator(alone), pages: map[*model.Context]string{}, anchor: map[any]string{}, page: map[any]string{},
		terms: map[*model.Term]string{}, reqs: map[string]string{}, linked: map[string][]docsBacklink{}, seenLink: map[docsLinkKey]bool{}}
	d3.plan()
	old := d3.anchor[alone.Contexts[0].Objects[0]]
	assert.Equal(t, "df-object-order-line", old)
	for _, a := range byName(d1, p) {
		assert.NotEqual(t, old, a, "adding Order_Line does not hand OrderLine's old anchor to anyone")
	}
}

// Sources write the keys source_keys names (default ref and url), a url
// only when validate accepts it, a path as code, never a link.
func TestDocs_SourceKeys(t *testing.T) {
	t.Parallel()
	p := loadExample(t)
	line := 42
	o := p.Contexts[0].Objects[0]
	o.Sources = []model.Source{
		{Ref: "MCC § 13-72-065(A)", URL: "https://example.org/mcc", Path: "app/x.ts", Line: &line, Symbol: "X.y", Note: "a note"},
		{Path: "only/a/path.go"},
		{Ref: "bad url", URL: "ftp://example.org/x"},
	}
	page := func(ov map[string]Override) string {
		fs, _ := docsFiles(t, p, ov)
		for _, f := range fs {
			if strings.HasSuffix(f.Path, "/ordering.md") {
				return string(f.Data)
			}
		}
		t.Fatal("no ordering.md")
		return ""
	}
	def := page(nil)
	assert.Contains(t, def, "- [MCC § 13-72-065(A)](<https://example.org/mcc>)\n- bad url\n")
	assert.NotContains(t, def, "app/x.ts")
	assert.NotContains(t, def, "only/a/path.go")
	assert.NotContains(t, def, "ftp:")
	all := page(map[string]Override{TargetDocs: {Set: map[string]string{"source_keys": "ref,path,line,symbol,url,note"}}})
	assert.Contains(t, all, "- [MCC § 13-72-065(A)](<https://example.org/mcc>) · <code>app/x.ts:42</code> · <code>X.y</code> · a note\n- <code>only/a/path.go</code>\n- bad url\n")
	assert.NotContains(t, all, "(<only")
	_, err := Resolve(p, map[string]Override{TargetDocs: {Set: map[string]string{"source_keys": "ref,secret"}}})
	require.Error(t, err)
}

// Past the caps: a machine with too many states and a flow with too many
// participants keep their tables and lose their diagrams (an info each);
// a page over the byte cap is a stub (a warning). Linear: a model ten
// times larger gives pages about ten times larger.
func TestDocs_Caps(t *testing.T) {
	t.Parallel()
	p := projectFrom(t, `
contexts:
  - name: Big
    objects:
      - name: Thing
        kind: aggregate
        fields:
          - {name: id, type: uuid, identity: true}
          - {name: status, type: string}
        machines:
          - name: life
            field: status
            states:
              - {name: S0, initial: true}
`)
	o := p.Contexts[0].Objects[0]
	m := o.Machines[0]
	for i := 1; i <= docsMaxStates; i++ {
		m.States = append(m.States, &model.State{Name: fmt.Sprintf("S%d", i)})
		m.Transitions = append(m.Transitions, &model.Transition{From: fmt.Sprintf("S%d", i-1), To: fmt.Sprintf("S%d", i)})
	}
	f := &model.Flow{Name: "Wide"}
	for i := 0; i <= docsMaxParticipants; i++ {
		f.Steps = append(f.Steps, &model.Step{Command: fmt.Sprintf("C%d", i), Actor: fmt.Sprintf("A%d", i)})
	}
	p.Contexts[0].Flows = []*model.Flow{f}
	fs, out := docsFiles(t, p, nil)
	page := string(fs[1].Data)
	checkPage(t, fs[1])
	assert.NotContains(t, page, "```mermaid")
	assert.Equal(t, 2, strings.Count(page, "The diagram is left out"))
	assert.Contains(t, page, "| S100 |")
	var omitted int
	for _, fd := range out.Findings {
		if fd.Code == CodeDocsDiagramOmitted {
			omitted++
		}
	}
	assert.Equal(t, 2, omitted)

	// The page cap.
	cfgs, err := Resolve(p, nil)
	require.NoError(t, err)
	g := newGenerator(p)
	g.docsCap = 1000
	var cfg *Config
	for _, c := range cfgs {
		if c.Target.Name == TargetDocs {
			cfg = c
		}
	}
	small := genDocs(g, cfg)
	stub := string(small[1].Data)
	assert.Less(t, len(stub), 1000)
	assert.Contains(t, stub, "would pass the cap of 1000 bytes")
	assert.Equal(t, CodeDocsTooLarge, g.findings[len(g.findings)-1].Code)
	checkPage(t, small[1])

	// Linear in the model.
	size := func(k int) int {
		q := projectFrom(t, "contexts:\n  - name: L\n")
		for i := range k {
			q.Contexts[0].Objects = append(q.Contexts[0].Objects, &model.Object{Name: fmt.Sprintf("O%d", i), Kind: "value_object",
				Description: strings.Repeat("| ` < & ", 50), Fields: []*model.Field{{Name: "a", Type: "string", Description: strings.Repeat("<", 100)}}})
		}
		fs, _ := docsFiles(t, q, nil)
		return len(fs[1].Data)
	}
	one, ten := size(20), size(200)
	assert.Less(t, ten, 11*one)
}

// The manifest takes the docs target's .md pages (an old manifest still
// reads), a hand-written page at a generated path is not overwritten
// without yes, and a second run changes nothing.
func TestDocs_ManifestAndOwnership(t *testing.T) {
	t.Parallel()
	p := loadExample(t)
	p.Gen = []*model.GenTarget{{Name: TargetDocs, Enabled: new(true)}}
	out := generate(t, p, nil)
	dir := t.TempDir()
	fsys := modeltest.NewDirFS(dir)
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "gen", "docs"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "gen", "docs", "README.md"), []byte("mine\n"), 0o644))
	pl, err := PlanRun(fsys, p, out, TargetNames())
	require.NoError(t, err)
	assert.True(t, pl.NeedsConfirmation())
	require.NotEmpty(t, pl.Problems)
	assert.Equal(t, CodeNotGenerated, pl.Problems[0].Code)
	require.NoError(t, os.Remove(filepath.Join(dir, "gen", "docs", "README.md")))
	pl, err = PlanRun(fsys, p, out, TargetNames())
	require.NoError(t, err)
	require.NoError(t, Apply(fsys, pl))
	m := ReadManifest(fsys)
	require.NotNil(t, m, "the manifest with .md entries reads")
	var md int
	for _, e := range m.Files {
		if e.Target == TargetDocs {
			md++
			assert.True(t, strings.HasPrefix(e.Path, "gen/docs/") && strings.HasSuffix(e.Path, ".md"), e.Path)
		}
	}
	assert.Equal(t, 5, md)
	pl, err = PlanRun(fsys, p, generate(t, p, nil), TargetNames())
	require.NoError(t, err)
	for _, f := range pl.Files {
		assert.Equal(t, StatusUnchanged, f.Status, f.Path)
	}
	// A renamed context's old page is removed, its new one created.
	q := model.Clone(p)
	q.Contexts[1].Name = "Billing"
	pl, err = PlanRun(fsys, q, generate(t, q, nil), TargetNames())
	require.NoError(t, err)
	st := map[string]string{}
	for _, f := range pl.Files {
		st[f.Path] = f.Status
	}
	assert.Equal(t, StatusRemoved, st["gen/docs/payments.md"])
	assert.Equal(t, StatusNew, st["gen/docs/billing.md"])

	// gen/docs a symbolic link to elsewhere: nothing is written through it.
	elsewhere := t.TempDir()
	require.NoError(t, os.RemoveAll(filepath.Join(dir, "gen", "docs")))
	require.NoError(t, os.Symlink(elsewhere, filepath.Join(dir, "gen", "docs")))
	pl, err = PlanRun(fsys, p, out, TargetNames())
	if err == nil {
		err = Apply(fsys, pl)
	}
	require.Error(t, err)
	assert.Contains(t, err.Error(), "symbolic link")
	left, err := os.ReadDir(elsewhere)
	require.NoError(t, err)
	assert.Empty(t, left)

	// An entry the docs target could not write (not .md, hidden, a model file)
	// makes the manifest unreadable, so it never removes a file.
	for _, bad := range []string{"gen/docs/x.yaml", "gen/docs/.x.md", "gen/.docs/x.md", "contexts/x.md", "glossary.yaml"} {
		assert.False(t, entryPathOK(TargetNamed(TargetDocs), bad), bad)
	}
	assert.True(t, entryPathOK(TargetNamed(TargetDocs), "gen/docs/ordering.md"))
	assert.True(t, entryPathOK(TargetNamed(TargetOpenAPI), "gen/openapi.yaml"), "as before")
}

// A flow whose interruptions and failures reach every instance would be
// instances × interruptions lines: the diagram stops building at its caps,
// so what it holds is bounded whatever the product, and the page stays
// linear in the model (counts, not time).
func TestDocs_SequenceBomb(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name              string
		instances, events int
	}{
		{"many instances", 2000, 2000},
		{"instances under the cap", 40, 2000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := projectFrom(t, "contexts:\n  - name: B\n    objects:\n      - {name: A, kind: aggregate}\n")
			c := p.Contexts[0]
			f := &model.Flow{Name: "F"}
			var all []string
			for i := range tc.instances {
				f.Instances = append(f.Instances, &model.Instance{Name: fmt.Sprintf("i%d", i), Aggregate: "A"})
				all = append(all, fmt.Sprintf("i%d", i))
			}
			step := &model.Step{Command: "Go", Actor: "X", Instances: all, Event: "E"}
			for i := range tc.events {
				f.Interruptions = append(f.Interruptions, &model.Interruption{When: fmt.Sprintf("w%d", i), Event: "E"})
				step.Failures = append(step.Failures, &model.Failure{When: fmt.Sprintf("f%d", i), Event: "E"})
			}
			f.Steps = []*model.Step{step}
			c.Flows = []*model.Flow{f}
			cfgs, err := Resolve(p, nil)
			require.NoError(t, err)
			g := newGenerator(p)
			var cfg *Config
			for _, x := range cfgs {
				if x.Target.Name == TargetDocs {
					cfg = x
				}
			}
			d := &docs{g: g, cfg: cfg, keys: parseSourceKeys(DefaultSourceKeys), pages: map[*model.Context]string{}, anchor: map[any]string{},
				page: map[any]string{}, terms: map[*model.Term]string{}, reqs: map[string]string{}, linked: map[string][]docsBacklink{},
				seenLink: map[docsLinkKey]bool{}, cap: docsMaxPage}
			d.plan()
			q := d.buildSequence(c, f, g.src.flow(c, f))
			assert.True(t, q.over)
			assert.LessOrEqual(t, len(q.ids), docsMaxParticipants)
			assert.LessOrEqual(t, q.messages, docsMaxMessages)
			assert.LessOrEqual(t, len(q.ls), 1+docsMaxParticipants+docsMaxMessages)
			pages := genDocs(g, cfg)
			page := string(pages[1].Data)
			assert.NotContains(t, page, "```mermaid")
			assert.Contains(t, page, "The diagram is left out")
			// The tables: a row per interruption and per failure, the
			// step's instances once: linear in what the model holds.
			assert.Less(t, strings.Count(page, "\n"), 3*(tc.instances+2*tc.events)+200)
		})
	}
}

// A 200 KB name and 3000 sources and links: names a label repeats are
// clipped, so the pages stay linear, and a page past the cap stops being
// written and is a stub whose title is clipped too.
func TestDocs_PageBomb(t *testing.T) {
	t.Parallel()
	big := strings.Repeat("N", 200<<10)
	p := projectFrom(t, "contexts:\n  - name: B\n    objects:\n      - {name: A, kind: aggregate, fields: [{name: x, type: string}]}\n")
	o := p.Contexts[0].Objects[0]
	o.Name = big
	f := o.Fields[0]
	f.Name = big
	for i := range 3000 {
		f.Sources = append(f.Sources, model.Source{Ref: fmt.Sprintf("r%d", i)})
		id := fmt.Sprintf("REQ-%04d", i)
		p.Requirements = append(p.Requirements, &model.Requirement{ID: id, Title: "t", Status: "draft"})
		o.Requirements = append(o.Requirements, id)
	}
	fs, out := docsFiles(t, p, nil)
	total := 0
	for _, pg := range fs {
		total += len(pg.Data)
	}
	// The big name a few times (heading, rows), not once per source or link.
	assert.Less(t, total, 20*len(big)+3000*600)
	for _, fd := range out.Findings {
		assert.NotEqual(t, CodeDocsTooLarge, fd.Code)
	}
	for _, pg := range fs {
		if strings.HasSuffix(pg.Path, "/requirements.md") {
			assert.Equal(t, 3000, strings.Count(string(pg.Data), "- [object B.NNNN"), "a backlink per requirement, clipped")
		}
	}

	// Past the cap: the stub, its title clipped.
	cfgs, err := Resolve(p, nil)
	require.NoError(t, err)
	g := newGenerator(p)
	g.docsCap = 64 << 10
	var cfg *Config
	for _, c := range cfgs {
		if c.Target.Name == TargetDocs {
			cfg = c
		}
	}
	p.Contexts[0].Name = big
	small := genDocs(g, cfg)
	for _, pg := range small {
		assert.LessOrEqual(t, len(pg.Data), 64<<10, pg.Path)
	}
	stub := string(small[1].Data)
	assert.Contains(t, stub, "would pass the cap of 65536 bytes")
	assert.Less(t, len(stub), 1000)
}

// mdText leaves no autolink, mention, emoji or template braces, and a
// link whose text is all control characters still has text.
func TestDocs_TextEscapes(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"see https://x.example": "see https:<span></span>//x.example",
		"www.example.com":       "w<span></span>ww.example.com",
		"mail a@b.example":      "mail a@<span></span>b.example",
		"ping @octocat":         "ping @<span></span>octocat",
		"so :smile: here":       "so :<span></span>smile: here",
		"schema:Order":          "schema:Order",
		"{{ x }}":               "\\{\\{ x \\}\\}",
		"Status: done":          "Status: done",
	} {
		assert.Equal(t, want, mdText(in), in)
	}
	assert.Equal(t, "[link](<https://x.example>)", mdLink(mdText("\x01\x02"), "https://x.example"))
	assert.Equal(t, "café", slug("Cafe\u0301"), "NFC")
	assert.Equal(t, "注文-履歴", slug("注文 履歴"))
}
