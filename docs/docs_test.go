// Package docs_test pins the docs' cross-references: every link to a
// docs anchor and every prose citation of a docs section, in the docs and
// in the code, names a heading that exists, and a doc with a table of
// contents lists every ## and ### heading. A split of a doc that leaves a
// citation behind fails here, not in a review. It also keeps the word
// counts docs/README.md states within wordSlack of the docs' own.
//
// What it reads: the files git tracks (git ls-files) and, of the
// untracked files git does not ignore (git ls-files --others
// --exclude-standard), the docs (README.md, CONTRIBUTING.md, CLAUDE.md,
// CHANGELOG.md, docs/**/*.md), so a new doc is checked, and can be linked to, before it
// is added; any other untracked file, and every ignored one (dist/,
// scratch), is not read. Without git it walks the tree, less skipDirs.
// The go test cache does not see the git subprocesses: adding a doc does
// not invalidate a cached pass (run go test -count=1 ./docs/ to be sure;
// a change to a doc the test already reads does invalidate it).
package docs_test

import (
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A doc's headings: each GitHub anchor (duplicates suffixed -1, -2, as
// GitHub does), each heading's text, and the ## and ### anchors in order.
type doc struct {
	anchors  map[string]bool
	titles   []string // normalised heading and run-in texts, what a citation may name
	sections []string // ## and ### anchors, in order
	toc      map[string]bool
	hasTOC   bool
}

var (
	headingRE = regexp.MustCompile(`^(#{1,6}) +(.*?) *#*$`)
	notSlug   = regexp.MustCompile(`[^\p{L}\p{M}\p{N}_\- ]`)
	tocItem   = regexp.MustCompile(`^\s*[-*] \[.*\]\(#([^)\s]+)\)`)
	selfLink  = regexp.MustCompile(`\]\(#([^)\s]+)\)`)
	// A link or reference to a doc's anchor: x.md#a, ../x.md#a, docs/x.md#a.
	anchorRef = regexp.MustCompile(`([A-Za-z0-9_./-]*[A-Za-z0-9_-]\.md)#([\p{L}\p{N}_%-]+)`)
	// A prose citation: x.md, Section (the file named as the docs name it).
	citeRef = regexp.MustCompile(`((?:docs/)?(?:specs/)?(?:[a-z][a-z-]*|README|CLAUDE|CONTRIBUTING)\.md), +`)
	// A link to a file with no anchor: [x](file.md), [x](../x.md).
	fileLink = regexp.MustCompile(`\]\(([^)\s#:]+\.md)\)`)
	// A heading's trailing parenthetical, which a citation may leave out:
	// "The Go checker" for "The Go checker (`internal/tlacheck`)".
	trailingParen = regexp.MustCompile(` +\([^()]*\)$`)
	// A run-in, which a citation may name below its section: a paragraph
	// or a list item that starts with bold text, or a list item that
	// starts with italic text ("**Names are at most 128 bytes**",
	// "- *The workspace frame* (`web/workspace.js`)").
	runIn = regexp.MustCompile(`^\s*(?:[-*] |\d+\. )?(?:\*\*([^*]+)\*\*|\*([^*\s][^*]*)\*[ :(.,])`)
)

// slug is GitHub's anchor for a heading's text.
func slug(h string) string {
	h = strings.ToLower(strings.TrimSpace(h))
	return strings.ReplaceAll(notSlug.ReplaceAllString(h, ""), " ", "-")
}

// norm is a heading or a citation as compared: no markup, one space,
// lower case.
func norm(s string) string {
	s = strings.NewReplacer("`", "", "*", "", "\\", "", `"`, "").Replace(s)
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

func parseDoc(text string) *doc {
	d := &doc{anchors: map[string]bool{}, toc: map[string]bool{}}
	seen := map[string]int{}
	fence, pastFirstH2 := false, false
	for l := range strings.SplitSeq(text, "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), "```") {
			fence = !fence
			continue
		}
		if fence {
			continue
		}
		if m := headingRE.FindStringSubmatch(l); m != nil {
			d.addHeading(len(m[1]), m[2], seen)
			pastFirstH2 = pastFirstH2 || len(m[1]) == 2
			continue
		}
		if m := runIn.FindStringSubmatch(l); m != nil {
			d.titles = append(d.titles, norm(strings.TrimSuffix(m[1]+m[2], ".")))
		}
		if m := tocItem.FindStringSubmatch(l); m != nil && !pastFirstH2 {
			d.hasTOC = true
			d.toc[m[1]] = true
		}
	}
	return d
}

// addHeading records a heading of level lvl: its anchor (GitHub's, a
// duplicate suffixed), the names a citation may give it, and a ## or ###
// as a section the contents must list.
func (d *doc) addHeading(lvl int, text string, seen map[string]int) {
	s := slug(text)
	if n := seen[s]; n > 0 {
		seen[s] = n + 1
		s = fmt.Sprintf("%s-%d", s, n)
	} else {
		seen[s] = 1
	}
	d.anchors[s] = true
	d.titles = append(d.titles, norm(text))
	if short := trailingParen.ReplaceAllString(text, ""); short != text {
		d.titles = append(d.titles, norm(short))
	}
	// "Locks" for "Locks: `holds:` and `releases:`".
	if short, _, ok := strings.Cut(text, ": "); ok {
		d.titles = append(d.titles, norm(short))
	}
	if lvl == 2 || lvl == 3 {
		d.sections = append(d.sections, s)
	}
}

// cites says whether rest, the text after "x.md, ", starts with one of
// d's headings or run-ins followed by the end of the name: punctuation,
// the end, " (" (what in it), or " and " (two sections cited at once).
func (d *doc) cites(rest string) bool {
	line, _, _ := strings.Cut(rest, "\n")
	r, first := norm(strings.ReplaceAll(rest, "\n", " ")), norm(line)
	for _, t := range d.titles {
		if t == first {
			return true // a name that ends its line, as a YAML value does
		}
		if t == "" || !strings.HasPrefix(r, t) {
			continue
		}
		after := r[len(t):]
		if after == "" || strings.HasPrefix(after, " and ") || strings.HasPrefix(after, " (") {
			return true
		}
		c := rune(after[0])
		if !unicode.IsLetter(c) && !unicode.IsDigit(c) && c != ' ' && c != '-' && c != '_' {
			return true
		}
	}
	return false
}

// The repository's root, from this package's directory.
const root = ".."

// Directories never read: other trees, build output, data, caches.
var skipDirs = map[string]bool{".git": true, ".claude": true, "dist": true, "data": true, "node_modules": true, ".cache": true}

var textExt = map[string]bool{".go": true, ".md": true, ".js": true, ".mjs": true, ".ts": true, ".tla": true, ".cfg": true, ".yaml": true, ".yml": true, ".txt": true, ".sh": true, ".json": true, ".html": true, ".css": true}

// A finding: where, and what is wrong.
type finding struct{ at, what string }

// checker holds the docs (by path from the root, slash-separated) and
// counts what it checked.
type checker struct {
	docs           map[string]*doc
	exists         func(path string) bool // a file at this slash path from the root
	links, cites   int
	findings       []finding
	tocDocsChecked int
}

func newChecker(docs map[string]string) *checker {
	c := &checker{docs: map[string]*doc{}}
	c.exists = func(p string) bool { return c.docs[p] != nil }
	for p, t := range docs {
		c.docs[p] = parseDoc(t)
	}
	return c
}

// resolve names the doc a reference in file from means, or "" for a
// file that is not one of the docs (a generated page, a test fixture).
func (c *checker) resolve(from, ref string) string {
	if ref == "README.md" && !strings.HasSuffix(from, ".md") {
		return "" // in code, a generated page's README as often as the repository's
	}
	if strings.HasSuffix(from, ".md") {
		if p := path.Clean(path.Join(path.Dir(from), ref)); c.docs[p] != nil {
			return p
		}
	}
	if p := path.Clean(ref); c.docs[p] != nil {
		return p
	}
	if strings.Contains(ref, "/") || ref == "README.md" {
		return ""
	}
	if c.docs["docs/"+ref] != nil {
		return "docs/" + ref
	}
	return ""
}

// lineOf is the 1-based line of offset i in text.
func lineOf(text string, i int) int { return strings.Count(text[:i], "\n") + 1 }

// commentPrefix strips what a continuation line of a comment starts with.
var commentPrefix = regexp.MustCompile(`^\s*(?://+|#+|\(\*|\*+|--|;+)?\s*`)

// following is the text after offset i in text: the rest of its line and
// the next two lines, comment markers dropped, joined by spaces.
func following(text string, i int) string {
	rest := text[i:]
	lines := strings.SplitN(rest, "\n", 4)
	if len(lines) > 3 {
		lines = lines[:3]
	}
	for k := range lines {
		if k > 0 {
			lines[k] = commentPrefix.ReplaceAllString(lines[k], "")
		}
		lines[k] = strings.TrimSuffix(strings.TrimSpace(lines[k]), "*)")
	}
	return strings.Join(lines, "\n")
}

func (c *checker) check(file, text string) {
	isDoc := c.docs[file] != nil
	for _, m := range anchorRef.FindAllStringSubmatchIndex(text, -1) {
		ref, anchor := text[m[2]:m[3]], text[m[4]:m[5]]
		target := c.resolve(file, ref)
		if target == "" {
			if isDoc && !strings.HasPrefix(ref, "http") && !strings.Contains(text[max(0, m[0]-30):m[0]], "://") {
				c.findings = append(c.findings, finding{fmt.Sprintf("%s:%d", file, lineOf(text, m[0])), "no such doc: " + ref})
			}
			continue
		}
		c.links++
		if !c.docs[target].anchors[anchor] {
			c.findings = append(c.findings, finding{fmt.Sprintf("%s:%d", file, lineOf(text, m[0])), fmt.Sprintf("%s has no heading #%s", target, anchor)})
		}
	}
	if isDoc {
		for _, m := range fileLink.FindAllStringSubmatchIndex(text, -1) {
			c.links++
			if ref := text[m[2]:m[3]]; !c.exists(path.Clean(path.Join(path.Dir(file), ref))) {
				c.findings = append(c.findings, finding{fmt.Sprintf("%s:%d", file, lineOf(text, m[0])), "no such file: " + ref})
			}
		}
		for _, m := range selfLink.FindAllStringSubmatchIndex(text, -1) {
			c.links++
			if a := text[m[2]:m[3]]; !c.docs[file].anchors[a] {
				c.findings = append(c.findings, finding{fmt.Sprintf("%s:%d", file, lineOf(text, m[0])), "no heading #" + a})
			}
		}
	}
	for _, m := range citeRef.FindAllStringSubmatchIndex(text, -1) {
		target := c.resolve(file, text[m[2]:m[3]])
		if target == "" {
			continue
		}
		c.cites++
		if rest := following(text, m[1]); !c.docs[target].cites(rest) {
			c.findings = append(c.findings, finding{fmt.Sprintf("%s:%d", file, lineOf(text, m[0])), fmt.Sprintf("%s has no section %q", target, firstWords(rest))})
		}
	}
}

// checkTOCs: a doc whose table of contents comes before its first ##
// lists every ## and ### heading.
func (c *checker) checkTOCs() {
	for p, d := range c.docs {
		if !d.hasTOC {
			continue
		}
		c.tocDocsChecked++
		for _, s := range d.sections {
			if !d.toc[s] {
				c.findings = append(c.findings, finding{p, "its contents do not list #" + s})
			}
		}
	}
}

func firstWords(s string) string {
	f := strings.Fields(s)
	return strings.Join(f[:min(len(f), 6)], " ")
}

// repoFiles lists the files of the repository at dir (root for the
// checks) by slash path from it:
// the tracked ones (git ls-files), and of the untracked files git does not
// ignore (git ls-files --others --exclude-standard) the docs readDocs
// reads, so a new doc is checked and can be linked to before it is added
// (docs/README.md, Checking the docs); any other stray file in a working
// tree fails nothing. Without git, every file but those under skipDirs.
//
// The go test cache does not see these git subprocesses: a new untracked
// doc does not invalidate a cached pass (go test -count=1 ./docs/).
func repoFiles(t *testing.T, dir string) []string {
	t.Helper()
	if out, err := exec.Command("git", "-C", dir, "ls-files", "-z").Output(); err == nil && len(out) > 0 {
		var files []string
		add := func(out []byte, keep func(string) bool) {
			for f := range strings.SplitSeq(strings.TrimRight(string(out), "\x00"), "\x00") {
				if f == "" || !keep(f) {
					continue
				}
				if info, err := os.Lstat(filepath.Join(dir, f)); err == nil && info.Mode().IsRegular() {
					files = append(files, f) // a tracked file removed in the tree is gone
				}
			}
		}
		add(out, func(string) bool { return true })
		others, err := exec.Command("git", "-C", dir, "ls-files", "-z", "--others", "--exclude-standard").Output()
		require.NoError(t, err)
		add(others, isDoc)
		return files
	}
	var files []string
	err := filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.IsDir() {
			if p != dir && (skipDirs[e.Name()] || strings.HasPrefix(e.Name(), ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		files = append(files, filepath.ToSlash(rel))
		return nil
	})
	require.NoError(t, err)
	return files
}

// isDoc is whether p is a doc the checks read.
func isDoc(p string) bool {
	return p == "README.md" || p == "CLAUDE.md" || p == "CONTRIBUTING.md" || p == "CHANGELOG.md" || (strings.HasPrefix(p, "docs/") && strings.HasSuffix(p, ".md"))
}

// readDocs reads every doc of files in the tree at dir: docs/**/*.md,
// README.md, CONTRIBUTING.md, CLAUDE.md and CHANGELOG.md, by slash path
// from it.
func readDocs(t *testing.T, dir string, files []string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, p := range files {
		if isDoc(p) {
			b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(p)))
			require.NoError(t, err)
			out[p] = string(b)
		}
	}
	require.Contains(t, out, "CLAUDE.md")
	return out
}

// repoFiles in a working tree: of the untracked files, a doc is listed
// (and readDocs reads it), so it is checked before it is added; any other
// untracked file, and an ignored doc, are not.
func TestDocs_RepoFilesUntracked(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	dir := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
		require.NoError(t, err, string(out))
	}
	write := func(p, s string) {
		t.Helper()
		full := filepath.Join(dir, filepath.FromSlash(p))
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(t, os.WriteFile(full, []byte(s), 0o644))
	}
	git("init", "-q")
	write("CLAUDE.md", "# tracked\n")
	git("add", "CLAUDE.md")
	write("docs/new.md", "# untracked doc\n")
	write("notes.txt", "untracked, not a doc\n")
	write("docs/ignored.md", "# ignored\n")
	write(".git/info/exclude", "docs/ignored.md\n")

	files := repoFiles(t, dir)
	assert.ElementsMatch(t, []string{"CLAUDE.md", "docs/new.md"}, files)
	docs := readDocs(t, dir, files)
	assert.Equal(t, "# untracked doc\n", docs["docs/new.md"])
	assert.NotContains(t, docs, "notes.txt")
}

func TestDocs_ReferencesResolve(t *testing.T) {
	files := repoFiles(t, root)
	docs := readDocs(t, root, files)
	c := newChecker(docs)
	all := map[string]bool{}
	for _, f := range files {
		all[f] = true
	}
	c.exists = func(p string) bool {
		if all[p] {
			return true
		}
		info, err := os.Stat(filepath.Join(root, filepath.FromSlash(p)))
		return err == nil && info.IsDir() // a link to a directory's README is a file link; a directory is fine too
	}
	for _, rel := range files {
		if strings.HasPrefix(rel, "docs/archive/") || rel == "docs/docs_test.go" {
			continue // history, as it was; this file's fixtures break on purpose
		}
		if !textExt[path.Ext(rel)] || (strings.HasSuffix(rel, ".md") && docs[rel] == "") {
			// A markdown file that is not one of the docs (a generated
			// page, a fixture) links within its own tree; not ours.
			continue
		}
		p := filepath.Join(root, filepath.FromSlash(rel))
		if info, err := os.Stat(p); err != nil || info.Size() > 4<<20 {
			continue
		}
		b, err := os.ReadFile(p)
		require.NoError(t, err)
		c.check(rel, string(b))
	}
	c.checkTOCs()
	slices.SortFunc(c.findings, func(a, b finding) int { return strings.Compare(a.at, b.at) })
	for _, f := range c.findings {
		t.Errorf("%s: %s", f.at, f.what)
	}
	// Floors, so a pattern that matches nothing cannot pass.
	assert.Greater(t, c.links, 500, "anchor links checked")
	assert.Greater(t, c.cites, 200, "prose citations checked")
	assert.GreaterOrEqual(t, c.tocDocsChecked, 8, "docs with contents checked")
}

// The checker itself: each kind of break it must catch, and what it must
// let through.
func TestDocs_CheckerFindsBreaks(t *testing.T) {
	docs := map[string]string{
		"docs/a.md": "# A\n\n- [One](#one)\n- [Two](#two)\n  - [Sub](#sub)\n\n## One\n\n```\n## Not a heading\n```\n\n## Two\n\n### Sub\n\n## Two\n",
		"CLAUDE.md": "# C\n\n## Rules\n",
		"docs/b.md": "# B\n\n## Running a flow\n\n## Checking the TLA+: `gen check`\n\nSee [one](a.md#one) and [here](#running-a-flow).\n",
	}
	cases := []struct {
		name, file, text string
		bad              bool
	}{
		{"a link to a heading", "x.go", "// docs/a.md#one", false},
		{"a duplicate heading's -1 anchor", "x.go", "// docs/a.md#two-1", false},
		{"a link to a heading in a fence", "x.go", "// docs/a.md#not-a-heading", true},
		{"a link to no heading", "x.go", "// docs/a.md#three", true},
		{"a bare name in code", "x.go", "// see b.md#running-a-flow", false},
		{"a citation", "x.go", "// (docs/b.md, Running a flow)", false},
		{"a citation wrapped over comment lines", "x.go", "// (docs/b.md, Running a\n// flow): the rest", false},
		{"a citation with markup", "x.go", "// (b.md, *Checking the TLA+: `gen check`*)", false},
		{"a citation of a moved section", "x.go", "// (docs/a.md, Running a flow)", true},
		{"a longer name that begins with a heading", "x.go", "// (docs/b.md, Running a flowchart)", true},
		{"a longer name, a word more", "x.go", "// (docs/b.md, Running a flow outside)", true},
		{"two sections at once", "x.go", "// (docs/b.md, Running a flow and Sub)", false},
		{"a file that is not a doc", "x.go", "// glossary.md#order and glossary.md, Order", false},
		{"a self link in a doc", "docs/c.md", "[x](#nowhere)", true},
		{"a relative link in a doc", "docs/specs/c.md", "[x](../a.md#sub)", false},
		{"a link to a missing doc", "docs/c.md", "[x](missing.md#a)", true},
		{"a file link", "docs/c.md", "[x](a.md) and [y](specs/../b.md)", false},
		{"a file link to a missing file", "docs/c.md", "[x](gone.md)", true},
		{"a citation of CLAUDE.md", "x.go", "// (CLAUDE.md, Rules)", false},
		{"a citation of a section CLAUDE.md lacks", "x.go", "// (CLAUDE.md, Nowhere)", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			all := map[string]string{tc.file: tc.text}
			for k, v := range docs {
				all[k] = v
			}
			if !strings.HasSuffix(tc.file, ".md") {
				delete(all, tc.file)
			}
			c := newChecker(all)
			c.check(tc.file, tc.text)
			assert.Equal(t, tc.bad, len(c.findings) > 0, "%v", c.findings)
		})
	}
	t.Run("contents miss a section", func(t *testing.T) {
		c := newChecker(map[string]string{"docs/a.md": docs["docs/a.md"]})
		c.checkTOCs()
		require.Len(t, c.findings, 1)
		assert.Contains(t, c.findings[0].what, "#two-1")
	})
	t.Run("the docs' own links resolve", func(t *testing.T) {
		c := newChecker(docs)
		c.check("docs/b.md", docs["docs/b.md"])
		assert.Empty(t, c.findings)
		assert.Equal(t, 2, c.links)
	})
}

// wordSlack is how far a stated word count may be from the doc's: a
// count is a reading budget, not a pin, so an edit of a few paragraphs
// moves no index line, and a doc that grows by a sixth does.
const wordSlack = 0.15

var (
	// A stated count, wrapped or not: [x](doc.md) (1,900 words).
	wordCount = regexp.MustCompile(`\]\(([^)\s#]+\.md)\)\s+\(([\d,]+)\s+words\)`)
	// The reading order's total: about 15,000 words in all.
	wordTotal = regexp.MustCompile(`about\s+([\d,]+)\s+words\s+in\s+all`)
)

// checkWordCounts checks index (docs/README.md's text) against words, a
// doc's word count by its slash path from the root (false: no such doc):
// every stated count is within wordSlack of the doc's, and the reading
// order's total within wordSlack of the sum of its docs' counts. It
// returns the findings and how many counts it checked.
func checkWordCounts(index string, words func(string) (int, bool)) (findings []string, checked int) {
	near := func(stated, real int) bool {
		return float64(stated) >= float64(real)*(1-wordSlack) && float64(stated) <= float64(real)*(1+wordSlack)
	}
	num := func(s string) int { n, _ := strconv.Atoi(strings.ReplaceAll(s, ",", "")); return n }
	order := index
	if _, after, ok := strings.Cut(index, "\n## Reading order\n"); ok {
		order, _, _ = strings.Cut(after, "\n## ")
	} else {
		findings = append(findings, "no ## Reading order section")
	}
	sum := 0
	for _, m := range wordCount.FindAllStringSubmatch(index, -1) {
		p := path.Clean(path.Join("docs", m[1]))
		real, ok := words(p)
		if !ok {
			findings = append(findings, "a word count for no doc: "+m[1])
			continue
		}
		checked++
		if stated := num(m[2]); !near(stated, real) {
			findings = append(findings, fmt.Sprintf("%s: stated %d words, has %d (state about %d)", p, stated, real, (real+50)/100*100))
		}
	}
	for _, m := range wordCount.FindAllStringSubmatch(order, -1) {
		if real, ok := words(path.Clean(path.Join("docs", m[1]))); ok {
			sum += real
		}
	}
	if m := wordTotal.FindStringSubmatch(order); m == nil {
		findings = append(findings, "the reading order states no total (about N words in all)")
	} else if stated := num(m[1]); !near(stated, sum) {
		findings = append(findings, fmt.Sprintf("the reading order: stated %d words in all, its docs have %d (state about %d)", stated, sum, (sum+500)/1000*1000))
	}
	return findings, checked
}

// The word counts docs/README.md states, against the docs as they are
// (strings.Fields, as wc -w counts).
func TestDocs_WordCounts(t *testing.T) {
	docs := readDocs(t, root, repoFiles(t, root))
	findings, checked := checkWordCounts(docs["docs/README.md"], func(p string) (int, bool) {
		text, ok := docs[p]
		return len(strings.Fields(text)), ok
	})
	for _, f := range findings {
		t.Errorf("docs/README.md: %s", f)
	}
	assert.GreaterOrEqual(t, checked, 15, "word counts checked")
}

func TestDocs_WordCountsFindDrift(t *testing.T) {
	words := func(p string) (int, bool) {
		n, ok := map[string]int{"README.md": 1000, "docs/a.md": 2000, "docs/b.md": 10000}[p]
		return n, ok
	}
	const order = "# Docs\n\n## Reading order\n\n1. [R](../README.md) (%s words)\n2. [A](a.md) (2,000\n   words)\n\nAbout that: about %s words in all.\n\n## By area\n\n- [B](b.md) (%s words)\n"
	cases := []struct {
		name, readme, total, b string
		bad                    int
	}{
		{"all near", "1,000", "3,000", "10,000", 0},
		{"within the slack", "1,140", "3,400", "8,600", 0},
		{"a count too low", "800", "3,000", "10,000", 1},
		{"a count too high", "1,000", "3,000", "11,600", 1},
		{"a total that counts the by-area docs", "1,000", "13,000", "10,000", 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, checked := checkWordCounts(fmt.Sprintf(order, tc.readme, tc.total, tc.b), words)
			assert.Len(t, f, tc.bad, "%v", f)
			assert.Equal(t, 3, checked)
		})
	}
	t.Run("a count for a missing doc", func(t *testing.T) {
		f, _ := checkWordCounts("# D\n\n## Reading order\n\n[G](gone.md) (10 words), about 0 words in all\n", words)
		assert.Equal(t, []string{"a word count for no doc: gone.md"}, f)
	})
	t.Run("no total", func(t *testing.T) {
		f, _ := checkWordCounts("# D\n\n## Reading order\n\n[A](a.md) (2,000 words)\n", words)
		assert.Len(t, f, 1)
	})
}
