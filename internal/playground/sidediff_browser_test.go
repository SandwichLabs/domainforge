//go:build browser

package playground

// W6: Generate's side-by-side diff (the TUI's s): rows against the native
// CLI's hunks for a file with a hunk of only removals, an uneven
// replacement and a hunk of only additions; the toggle and its persistence,
// the narrow fallback, J/K, windowing on a large diff, hostile text,
// contrast in both themes.

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// sideDoc: Order's twenty fields are far enough apart that removing b,
// making the list g a string, making k a list and adding zz after t make
// four hunks.
func sideDoc() string {
	var b strings.Builder
	b.WriteString("contexts:\n  - name: Shop\n    objects:\n      - name: Order\n        kind: aggregate\n        fields:\n          - {name: id, type: uuid, identity: true}\n")
	for _, f := range "abcdefghijklmnopqrst" {
		typ := "string"
		if f == 'g' {
			typ = "list string"
		}
		fmt.Fprintf(&b, "          - {name: %c, type: %s}\n", f, typ)
	}
	b.WriteString("      - name: Big\n        kind: aggregate\n        fields:\n          - {name: id, type: uuid, identity: true}\n")
	return b.String()
}

// bigDoc adds forty fields to Big (one diff hunk of well over 100 rows),
// one described with markup and a bidi control.
func bigDoc() string {
	var b strings.Builder
	b.WriteString("contexts:\n  - name: Shop\n    objects:\n      - name: Big\n        fields:\n")
	for i := range 40 {
		fmt.Fprintf(&b, "          - {name: f%02d, type: string}\n", i)
	}
	b.WriteString("          - {name: evil, type: string, description: \"<img src=x onerror=alert(1)>\\u202e\"}\n")
	return b.String()
}

type sideCell struct {
	Kind string `json:"kind"`
	No   int    `json:"no"`
	Text string `json:"text"`
}

type sideRow struct {
	Head string    `json:"head"`
	L    *sideCell `json:"l"`
	R    *sideCell `json:"r"`
}

type sideState struct {
	Side     bool      `json:"side"`
	SideOn   bool      `json:"sideOn"`
	Wide     bool      `json:"wide"`
	Width    int       `json:"width"`
	Row      int       `json:"row"`
	Tab      string    `json:"tab"`
	Toast    string    `json:"toast"`
	SideRows []sideRow `json:"sideRows"`
}

func (b tab) side() sideState {
	b.t.Helper()
	var s sideState
	require.NoError(b.t, json.Unmarshal([]byte(eval[string](b, `JSON.stringify(dfPage.generate.state)`)), &s))
	return s
}

// nativeHunk is one hunk of the native CLI's unified diff text.
type nativeHunk struct {
	head               string
	oldStart, newStart int
	old, new           []string
	kinds              string // the lines' kinds in order
}

var hunkHead = regexp.MustCompile(`^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@`)

func parseHunks(t *testing.T, diff string) []nativeHunk {
	t.Helper()
	var hs []nativeHunk
	for _, l := range strings.Split(diff, "\n") {
		if strings.HasPrefix(l, "--- ") || strings.HasPrefix(l, "+++ ") || strings.HasPrefix(l, `\`) || l == "" {
			continue
		}
		if m := hunkHead.FindStringSubmatch(l); m != nil {
			o, _ := strconv.Atoi(m[1])
			n, _ := strconv.Atoi(m[2])
			hs = append(hs, nativeHunk{head: l, oldStart: o, newStart: n})
			continue
		}
		require.NotEmpty(t, hs, l)
		h := &hs[len(hs)-1]
		h.kinds += l[:1]
		switch l[0] {
		case ' ':
			h.old = append(h.old, l[1:])
			h.new = append(h.new, l[1:])
		case '-':
			h.old = append(h.old, l[1:])
		case '+':
			h.new = append(h.new, l[1:])
		}
	}
	return hs
}

// sameSides asserts the page's side-by-side rows are the native hunks: the
// same headers; per hunk, the left column (blanks skipped) is the old
// side's lines numbered from its start, the right the new side's; a row
// holds an unchanged line on both sides or a removal beside an addition.
func sameSides(t *testing.T, rows []sideRow, hs []nativeHunk) [][]sideRow {
	t.Helper()
	var per [][]sideRow
	for _, r := range rows {
		if r.Head != "" {
			per = append(per, nil)
			continue
		}
		require.NotEmpty(t, per)
		per[len(per)-1] = append(per[len(per)-1], r)
	}
	require.Len(t, per, len(hs))
	heads := []string{}
	for _, r := range rows {
		if r.Head != "" {
			heads = append(heads, r.Head)
		}
	}
	for i, h := range hs {
		assert.Equal(t, h.head, heads[i])
		var left, right []string
		on, nn := h.oldStart, h.newStart
		for _, r := range per[i] {
			require.True(t, r.L != nil || r.R != nil, "a row is never blank on both sides")
			if r.L != nil {
				left = append(left, r.L.Text)
				assert.Equal(t, on, r.L.No, "old line numbers")
				on++
			}
			if r.R != nil {
				right = append(right, r.R.Text)
				assert.Equal(t, nn, r.R.No, "new line numbers")
				nn++
			}
			switch {
			case r.L != nil && r.R != nil && r.L.Kind == " ":
				assert.Equal(t, " ", r.R.Kind)
				assert.Equal(t, r.L.Text, r.R.Text)
			case r.L != nil && r.R != nil:
				assert.Equal(t, "-", r.L.Kind)
				assert.Equal(t, "+", r.R.Kind)
			case r.L != nil:
				assert.Equal(t, "-", r.L.Kind)
			default:
				assert.Equal(t, "+", r.R.Kind)
			}
		}
		assert.Equal(t, h.old, left, "hunk %d old side", i)
		assert.Equal(t, h.new, right, "hunk %d new side", i)
	}
	return per
}

// shape is a hunk's rows as a string: = unchanged, < removed only, >
// added only, x a removal beside an addition.
func shape(rows []sideRow) string {
	var b strings.Builder
	for _, r := range rows {
		switch {
		case r.L != nil && r.R != nil && r.L.Kind == " ":
			b.WriteByte('=')
		case r.L != nil && r.R != nil:
			b.WriteByte('x')
		case r.L != nil:
			b.WriteByte('<')
		default:
			b.WriteByte('>')
		}
	}
	return b.String()
}

func TestBrowser_GenerateSideBySide(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.applied("side", sideDoc())
	ok(t, one.run("gen all --json"))
	for _, line := range []string{
		"object field rm Shop.Order.b --yes",
		"object field edit Shop.Order.g --type string",
		"object field edit Shop.Order.k --type 'list string'",
		"object field add Shop.Order zz string",
	} {
		ok(t, one.run(line))
	}
	one.do(chromedp.Click(chromedp.ID("stdin-toggle")), chromedp.SetValue(chromedp.ID("stdin"), bigDoc()))
	ok(t, one.run("apply -f - --json"))
	one.do(chromedp.Click(chromedp.ID("stdin-toggle")))

	one.generateWS()
	one.selectOutput("gen/schemas/Order.json")
	one.gkeys("3", "]")
	st := one.side()
	require.Equal(t, "Diff", st.Tab)
	require.True(t, st.Wide, "the workspace is %d px", st.Width)
	assert.False(t, st.Side, "unified by default")
	assert.Equal(t, "false", eval[string](one, `document.getElementById("g-side-toggle").getAttribute("aria-pressed")`))
	assert.True(t, eval[bool](one, `!!document.getElementById("g-lines").isConnected && !document.getElementById("g-side")`))

	// s: side by side, old left, new right.
	one.gkeys("s")
	st = one.side()
	assert.True(t, st.Side)
	assert.True(t, st.SideOn)
	assert.Equal(t, "true", eval[string](one, `document.getElementById("g-side-toggle").getAttribute("aria-pressed")`))
	assert.True(t, eval[bool](one, `!!document.getElementById("g-side") && !document.getElementById("g-lines")`))
	assert.Equal(t, []string{"Old line", "Old", "New line", "New"}, eval[[]string](one, `[...document.querySelectorAll("#g-side thead th[scope=col]")].map((x) => x.textContent)`))
	assert.Equal(t, "g-side", eval[string](one, `document.activeElement.id`), "the grid keeps the focus")

	files := one.files()
	dir := t.TempDir()
	writeFiles(t, dir, files)
	g := s.nativeDry(t, dir)
	var diff string
	for _, f := range g.Data.Files {
		if f.Path == "gen/schemas/Order.json" {
			diff = f.Diff
		}
	}
	require.NotEmpty(t, diff)
	hs := parseHunks(t, diff)
	require.Len(t, hs, 4, diff)
	per := sameSides(t, st.SideRows, hs)
	assert.Regexp(t, `^=+<+=+$`, shape(per[0]), "only removals: blank on the right")
	assert.Regexp(t, `^=+x<<<=+$`, shape(per[1]), "four lines replaced by one: the pair, then three against blanks")
	assert.Regexp(t, `^=+x>>>=+$`, shape(per[2]), "one line replaced by four: the pair, then three against blanks")
	assert.Regexp(t, `^=+>+=+$`, shape(per[3]), "only additions: blank on the left")
	// The DOM draws the same rows: the cells' text, signs as text.
	assert.Equal(t, len(st.SideRows), eval[int](one, `document.querySelectorAll("#g-side tbody tr").length`))
	assert.Equal(t, "−", eval[string](one, `document.querySelector("#g-side td.del .sign").textContent`))
	assert.Equal(t, "+", eval[string](one, `document.querySelector("#g-side td.add .sign").textContent`))

	// J and K go from hunk to hunk; the grid's active row follows.
	heads := []int{}
	for i, r := range st.SideRows {
		if r.Head != "" {
			heads = append(heads, i)
		}
	}
	one.gkeys("<")
	for _, want := range heads[1:] {
		one.gkeys("J")
		assert.Equal(t, want, one.side().Row)
		assert.Equal(t, fmt.Sprintf("gs-%d", want), eval[string](one, `document.getElementById("g-side").getAttribute("aria-activedescendant")`))
	}
	one.gkeys("K")
	k := len(heads) - 2
	assert.Equal(t, heads[k], one.side().Row)
	// Toggling keeps the cursor on its line: the hunk header here.
	one.gkeys("s")
	assert.False(t, one.side().SideOn)
	assert.Equal(t, hs[k].head, one.gen().Diff[one.side().Row])
	one.click(`#g-side-toggle`)
	one.genSettled()
	assert.True(t, one.side().SideOn, "the toggle button does what s does")

	// Kept for this viewer: a reload draws side by side again.
	one.load(s.url)
	one.generateWS()
	one.selectOutput("gen/schemas/Order.json")
	one.gkeys("3", "]")
	assert.True(t, one.side().SideOn)

	// Narrower than 1100 px: unified, saying why (the resize re-renders);
	// s says why too.
	one.do(chromedp.EmulateViewport(1000, 900))
	poll[bool](one, `!dfPage.generate.state.sideOn && !!document.getElementById("g-side-note")`, wait)
	one.genSettled()
	assert.True(t, one.side().Side, "the choice stays")
	assert.Contains(t, eval[string](one, `document.getElementById("g-side-note").textContent`), "side by side needs the workspace 1100 px wide")
	assert.True(t, eval[bool](one, `document.getElementById("g-side-toggle").disabled`))
	one.gkeys("s")
	assert.Contains(t, one.side().Toast, "Side by side needs the workspace 1100 px wide")
	assert.True(t, one.side().Side)
	one.do(chromedp.EmulateViewport(1360, 1000))
	poll[bool](one, `dfPage.generate.state.sideOn && !!document.getElementById("g-side")`, wait)

	// A large diff draws a window of at most 100 rows that follows the
	// cursor; hostile text in it is shown escaped, never parsed.
	one.selectOutput("gen/schemas/Big.json")
	one.gkeys("3")
	st = one.side()
	require.Greater(t, len(st.SideRows), 120)
	assert.LessOrEqual(t, eval[int](one, `document.querySelectorAll("#g-side tbody tr").length`), 100)
	one.gkeys(">")
	last := len(st.SideRows) - 1
	assert.Equal(t, last, one.side().Row)
	assert.True(t, eval[bool](one, fmt.Sprintf(`!!document.getElementById("gs-%d")`, last)), "the window follows the cursor")
	assert.LessOrEqual(t, eval[int](one, `document.querySelectorAll("#g-side tbody tr").length`), 100)
	text := eval[string](one, `document.getElementById("g-side").textContent`)
	assert.Contains(t, text, `"description": "<img src=x onerror=alert(1)>`, "markup is text")
	// The generator escapes format characters; a hand edit on disk (the
	// old side) need not: shown escaped as the CLI prints it.
	one.plant("side", "gen/schemas/Big.json", []byte("x\u202e<img src=x onerror=alert(1)>\u200b\n"))
	one.ping()
	one.generateWS()
	one.selectOutput("gen/schemas/Big.json")
	one.gkeys("3", "<")
	text = eval[string](one, `document.getElementById("g-side").textContent`)
	assert.Contains(t, text, `x\u202e<img src=x onerror=alert(1)>\u200b`)
	assert.NotContains(t, text, "\u202e")
	assert.NotContains(t, text, "\u200b")
	assert.False(t, eval[bool](one, `!!document.querySelector("img")`))

	// Contrast in both themes: every text of the grid, on its tint and on
	// the cursor row.
	scoped := strings.Replace(contrast, `document.querySelectorAll("body *")`, `document.querySelectorAll("#g-body *")`, 1)
	require.NotEqual(t, contrast, scoped)
	for _, theme := range []string{"light", "dark"} {
		eval[bool](one, fmt.Sprintf(`(() => { document.documentElement.dataset.theme = %q; return true })()`, theme))
		for _, at := range []string{"<", ">"} {
			one.gkeys(at)
			var w struct {
				Ratio float64 `json:"ratio"`
				Where string  `json:"where"`
			}
			require.NoError(t, json.Unmarshal([]byte(eval[string](one, scoped)), &w))
			assert.GreaterOrEqual(t, w.Ratio, 4.5, "%s: %s", theme, w.Where)
		}
	}
}

// The toggle: aria-pressed is what is drawn, a disabled toggle points at
// the note saying why, a click keeps the focus on it; toggling from a
// removal row lands on the removed line; long lines carry their full text
// and the grid scrolls sideways.
func TestBrowser_GenerateSideBySideReview(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.applied("side-review", sideDoc())
	ok(t, one.run("gen all --json"))
	long := strings.Repeat("a long description ", 30)
	for _, line := range []string{
		"object field rm Shop.Order.b --yes",
		"object field edit Shop.Order.g --type string",
		"object field edit Shop.Order.k --description '" + long + "'",
	} {
		ok(t, one.run(line))
	}
	one.generateWS()
	one.selectOutput("gen/schemas/Order.json")
	one.gkeys("3", "]", "s")
	st := one.side()
	require.True(t, st.SideOn)

	// The pair row of g's change (left removed, right added): s goes to
	// the removed line.
	pair := -1
	for i, r := range st.SideRows {
		if r.L != nil && r.R != nil && r.L.Kind == "-" {
			pair = i
			break
		}
	}
	require.GreaterOrEqual(t, pair, 0)
	one.gkeys("<")
	for one.side().Row < pair {
		one.gkeys("j")
	}
	one.gkeys("s")
	g := one.gen()
	assert.Equal(t, "-"+st.SideRows[pair].L.Text, g.Diff[g.Row], "the removed line, not the one added beside it")

	// A click on the toggle keeps the focus on it.
	one.click(`#g-side-toggle`)
	assert.True(t, one.side().SideOn)
	assert.Equal(t, "g-side-toggle", eval[string](one, `document.activeElement.id`))

	// Long lines: the full text as the cell's title; the grid scrolls.
	title := eval[string](one, `(() => { const c = [...document.querySelectorAll("#g-side td.txt")].find((x) => x.textContent.includes("a long description")); return c ? c.title : "" })()`)
	assert.Contains(t, title, strings.TrimSpace(long))
	assert.True(t, eval[bool](one, `(() => { const w = document.getElementById("g-side").parentElement; return w.scrollWidth > w.clientWidth })()`), "scrolls sideways")
	assert.LessOrEqual(t, eval[int](one, `document.documentElement.scrollWidth`), eval[int](one, `document.documentElement.clientWidth`), "the page does not")

	// Narrow: aria-pressed false (unified is drawn), the toggle described
	// by the note; also when side by side was never chosen.
	one.do(chromedp.EmulateViewport(1000, 900))
	poll[bool](one, `!dfPage.generate.state.sideOn && !!document.getElementById("g-side-note")`, wait)
	assert.Equal(t, "false", eval[string](one, `document.getElementById("g-side-toggle").getAttribute("aria-pressed")`))
	assert.Equal(t, "g-side-note", eval[string](one, `document.getElementById("g-side-toggle").getAttribute("aria-describedby")`))
	one.do(chromedp.EmulateViewport(1360, 1000))
	poll[bool](one, `dfPage.generate.state.sideOn`, wait)
	one.gkeys("s")
	one.do(chromedp.EmulateViewport(1000, 900))
	poll[bool](one, `!!document.getElementById("g-side-note")`, wait)
	assert.Equal(t, "g-side-note", eval[string](one, `document.getElementById("g-side-toggle").getAttribute("aria-describedby")`))
	assert.Contains(t, eval[string](one, `document.getElementById("g-side-note").textContent`), "Side by side needs the workspace 1100 px wide")
}
