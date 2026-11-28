package docs_test

// Two lints over the docs readDocs reads (less docs/archive/, history as
// it was): no paragraph longer than maxParagraphWords, and every backticked
// Type.Field of the Go types the docs describe field by field names a field
// or method that exists.

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// maxParagraphWords is the most words a paragraph or a list item may have:
// past it, a rule cannot be skimmed or reviewed. Split it into sub-bullets,
// or move the detail to the area's internals doc.
const maxParagraphWords = 200

// overlongBudget is, per doc, how many paragraphs over maxParagraphWords it
// still has (100 when the lint landed). It may only go down: split one and
// lower its count, and drop the doc when it reaches 0. A doc not listed
// has none.
var overlongBudget = map[string]int{
	"CLAUDE.md":                  1,
	"docs/contract.md":           8,
	"docs/eval.md":               20,
	"docs/generation.md":         8,
	"docs/model-internals.md":    2,
	"docs/playground-guide.md":   7,
	"docs/playground.md":         9,
	"docs/project-federation.md": 2,
	"docs/project-behaviour.md":  9,
	"docs/project-format.md":     3,
	"docs/schema-db.md":          1,
	"docs/specs/README.md":       1,
	"docs/tla-checking.md":       5,
	"docs/tla.md":                12,
	"docs/tui-guide.md":          4,
	"docs/tui.md":                8,
}

var (
	listItem = regexp.MustCompile(`^\s*(?:[-*+]|\d+\.)\s`)
	fence    = regexp.MustCompile("^\\s*(```|~~~)")
)

// paragraph is a paragraph or a list item: where it starts, its words.
type paragraph struct {
	line, words int
	first       string
}

// paragraphs splits a doc's text into paragraphs and list items (each item
// apart from the lines it continues with), skipping fenced code, tables
// and headings.
func paragraphs(text string) []paragraph {
	var out []paragraph
	var cur *paragraph
	flush := func() {
		if cur != nil {
			out = append(out, *cur)
			cur = nil
		}
	}
	inFence := false
	for i, l := range strings.Split(text, "\n") {
		if fence.MatchString(l) {
			flush()
			inFence = !inFence
			continue
		}
		t := strings.TrimSpace(l)
		if inFence || t == "" || strings.HasPrefix(t, "|") || strings.HasPrefix(t, "#") {
			flush()
			continue
		}
		if m := listItem.FindString(l); m != "" {
			flush()
			l = l[len(m):] // the marker is not a word
		}
		if cur == nil {
			cur = &paragraph{line: i + 1, first: firstWords(strings.TrimSpace(l))} // the marker is not a first word
		}
		cur.words += len(strings.Fields(l))
	}
	flush()
	return out
}

// overlong is each doc's paragraphs over maxParagraphWords, by doc.
func overlong(docs map[string]string) map[string][]paragraph {
	out := map[string][]paragraph{}
	for name, text := range docs {
		if strings.HasPrefix(name, "docs/archive/") {
			continue
		}
		for _, p := range paragraphs(text) {
			if p.words > maxParagraphWords {
				out[name] = append(out[name], p)
			}
		}
	}
	return out
}

// checkParagraphs is the lint's findings: a doc with more overlong
// paragraphs than its budget (each one named by line, words and first
// words, so the new one can be found), a budget above what the doc has
// (lower it, so the count only goes down), and a budget for a doc that is
// gone.
func checkParagraphs(docs map[string]string, budget map[string]int) []string {
	long := overlong(docs)
	var findings []string
	for name, ps := range long {
		if len(ps) > budget[name] {
			var at []string
			for _, p := range ps {
				at = append(at, fmt.Sprintf("%d (%d words: %s)", p.line, p.words, p.first))
			}
			findings = append(findings, fmt.Sprintf("%s: %d paragraphs over %d words, %d allowed (overlongBudget); split the new one: lines %s",
				name, len(ps), maxParagraphWords, budget[name], strings.Join(at, "; ")))
		}
	}
	for name, n := range budget {
		if _, ok := docs[name]; !ok {
			findings = append(findings, fmt.Sprintf("%s: in overlongBudget but not a doc the lint reads: drop its entry", name))
			continue
		}
		if len(long[name]) < n {
			findings = append(findings, fmt.Sprintf("%s: %d paragraphs over %d words, budget %d: lower overlongBudget to %d", name, len(long[name]), maxParagraphWords, n, len(long[name])))
		}
	}
	slices.Sort(findings)
	return findings
}

func TestDocs_ParagraphLength(t *testing.T) {
	docs := readDocs(t, root, repoFiles(t, root))
	for _, f := range checkParagraphs(docs, overlongBudget) {
		t.Error(f)
	}
	// A floor, so a splitter that sees no paragraphs cannot pass.
	n := 0
	for _, text := range docs {
		n += len(paragraphs(text))
	}
	assert.Greater(t, n, 2000, "paragraphs seen")
}

func TestDocs_ParagraphLengthFindsLongOnes(t *testing.T) {
	long := strings.Repeat("word ", maxParagraphWords+1)
	short := strings.Repeat("word ", maxParagraphWords)
	doc := "# T\n\n" + short + "\n\n- " + long + "\n- " + short + "\n\n```\n" + long + long + "\n```\n\n| " + long + " |\n"
	got := paragraphs(doc)
	require.Len(t, got, 3, "the code block and the table are not paragraphs")
	assert.Equal(t, []int{maxParagraphWords, maxParagraphWords + 1, maxParagraphWords}, []int{got[0].words, got[1].words, got[2].words})

	// A wrapped list item counts its continuation lines.
	wrapped := paragraphs("- " + short + "\n  more words\n")
	require.Len(t, wrapped, 1)
	assert.Equal(t, maxParagraphWords+2, wrapped[0].words)

	docs := map[string]string{"docs/a.md": doc, "docs/archive/old.md": long}
	assert.Empty(t, checkParagraphs(docs, map[string]int{"docs/a.md": 1}))
	assert.Len(t, checkParagraphs(docs, nil), 1, "over its budget")
	assert.Len(t, checkParagraphs(docs, map[string]int{"docs/a.md": 2}), 1, "a budget above the count must come down")
	gone := checkParagraphs(docs, map[string]int{"docs/a.md": 1, "docs/gone.md": 1})
	assert.Equal(t, []string{"docs/gone.md: in overlongBudget but not a doc the lint reads: drop its entry"}, gone)

	// Over budget, the finding names each overlong paragraph: its line,
	// its words and how it starts.
	over := checkParagraphs(docs, nil)
	require.Len(t, over, 1)
	assert.Contains(t, over[0], "docs/a.md: 1 paragraphs over 200 words, 0 allowed")
	assert.Contains(t, over[0], fmt.Sprintf("lines 5 (%d words: %s)", maxParagraphWords+1, firstWords(long)))
}

// The Go types the docs describe field by field, by package directory: a
// backticked `Type.Name` or `pkg.Type.Name` of one must name a field or a
// method of it.
var describedTypes = map[string][]string{
	"internal/core":     {"Deps", "FindIn", "SearchFS", "ProjectSearch"},
	"internal/cli":      {"Options"}, // only as cli.Options: other packages have an Options
	"internal/model":    {"Options"},
	"internal/tui":      {"Options"},
	"internal/tlacheck": {"Options"},
	"internal/diagram":  {"Options"},
}

// ambiguous are type names several packages declare: a doc must cite one
// qualified (`cli.Options.Trust`), since a bare `Options.Trust` names no
// type the lint could check, and a rename would keep it green.
var ambiguous = map[string]bool{"Options": true}

// pkgDecls is a package's struct types and each type's methods.
type pkgDecls struct {
	structs map[string]*ast.StructType
	methods map[string][]string
}

// readDecls parses the package in dir (its non-test files).
func readDecls(t *testing.T, dir string) pkgDecls {
	t.Helper()
	out := pkgDecls{structs: map[string]*ast.StructType{}, methods: map[string][]string{}}
	entries, err := os.ReadDir(filepath.Join(root, dir))
	require.NoError(t, err)
	fset := token.NewFileSet()
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(root, dir, e.Name()), nil, parser.SkipObjectResolution)
		require.NoError(t, err)
		for _, d := range f.Decls {
			out.add(d)
		}
	}
	return out
}

func (p pkgDecls) add(d ast.Decl) {
	switch d := d.(type) {
	case *ast.GenDecl:
		for _, s := range d.Specs {
			if ts, ok := s.(*ast.TypeSpec); ok {
				if st, ok := ts.Type.(*ast.StructType); ok {
					p.structs[ts.Name.Name] = st
				}
			}
		}
	case *ast.FuncDecl:
		if d.Recv == nil || len(d.Recv.List) != 1 {
			return
		}
		r := d.Recv.List[0].Type
		if s, ok := r.(*ast.StarExpr); ok {
			r = s.X
		}
		if id, ok := r.(*ast.Ident); ok {
			p.methods[id.Name] = append(p.methods[id.Name], d.Name.Name)
		}
	}
}

// members adds typ's methods and fields to set, an embedded struct's
// fields included (they are promoted).
func (p pkgDecls) members(set map[string]bool, typ string) {
	for _, m := range p.methods[typ] {
		set[m] = true
	}
	st := p.structs[typ]
	if st == nil {
		return
	}
	for _, f := range st.Fields.List {
		for _, n := range f.Names {
			set[n.Name] = true
		}
		if id, ok := f.Type.(*ast.Ident); ok && len(f.Names) == 0 {
			p.members(set, id.Name)
		}
	}
}

// typeMembers is each described type's fields (embedded structs' included)
// and methods, read with go/parser.
func typeMembers(t *testing.T) map[string]map[string]bool {
	t.Helper()
	out := map[string]map[string]bool{}
	for dir, types := range describedTypes {
		pkg := filepath.Base(dir)
		decls := readDecls(t, dir)
		for _, typ := range types {
			require.Contains(t, decls.structs, typ, "%s.%s", pkg, typ)
			set := map[string]bool{}
			decls.members(set, typ)
			if !ambiguous[typ] {
				out[typ] = set
			}
			out[pkg+"."+typ] = set
		}
	}
	return out
}

// memberRef is a backticked Type.Name, Type.Name(...) or pkg.Type.Name.
var memberRef = regexp.MustCompile("`((?:[a-z]+\\.)?[A-Z][A-Za-z]*)\\.([A-Za-z_][A-Za-z0-9_]*)(?:\\([^`]*\\))?[^`]*`")

// checkMembers is the citations in docs of a described type's member that
// does not exist, and how many it checked.
func checkMembers(docs map[string]string, members map[string]map[string]bool) (findings []string, checked int) {
	for name, text := range docs {
		if strings.HasPrefix(name, "docs/archive/") {
			continue
		}
		for _, m := range memberRef.FindAllStringSubmatchIndex(text, -1) {
			typ, member := text[m[2]:m[3]], text[m[4]:m[5]]
			if ambiguous[typ] {
				checked++
				findings = append(findings, fmt.Sprintf("%s:%d: `%s.%s` is ambiguous: name its package (`cli.%s.%s`, `tui.%s.%s`, …)", name, lineOf(text, m[0]), typ, member, typ, member, typ, member))
				continue
			}
			set, ok := members[typ]
			if !ok {
				continue
			}
			checked++
			if !set[member] {
				findings = append(findings, fmt.Sprintf("%s:%d: `%s.%s` names no field or method of %s", name, lineOf(text, m[0]), typ, member, typ))
			}
		}
	}
	slices.Sort(findings)
	return findings, checked
}

func TestDocs_GoMembersExist(t *testing.T) {
	docs := readDocs(t, root, repoFiles(t, root))
	findings, checked := checkMembers(docs, typeMembers(t))
	for _, f := range findings {
		t.Error(f)
	}
	assert.Greater(t, checked, 30, "member citations checked")
}

func TestDocs_GoMembersFindsStale(t *testing.T) {
	members := map[string]map[string]bool{"FindIn": {"Trusted": true}, "core.FindIn": {"Trusted": true}, "cli.Options": {"Trust": true}}
	docs := map[string]string{
		"docs/a.md":           "`FindIn.Trusted`, `core.FindIn.Trusted(path)`, `FindIn.Owned`, `Other.Owned`, `cli.app.setup`",
		"docs/b.md":           "`cli.Options.Trust`, `cli.Options.Gone`, `Options.Trust`",
		"docs/archive/old.md": "`FindIn.Owned`, `Options.Trust`",
	}
	findings, checked := checkMembers(docs, members)
	assert.Equal(t, 6, checked)
	assert.Equal(t, []string{
		"docs/a.md:1: `FindIn.Owned` names no field or method of FindIn",
		"docs/b.md:1: `Options.Trust` is ambiguous: name its package (`cli.Options.Trust`, `tui.Options.Trust`, …)",
		"docs/b.md:1: `cli.Options.Gone` names no field or method of cli.Options",
	}, findings)
}
