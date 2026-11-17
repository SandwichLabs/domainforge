package diff

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUnified(t *testing.T) {
	cases := []struct {
		name     string
		old, new string
		want     string
	}{
		{"same", "a\nb\n", "a\nb\n", ""},
		{"both empty", "", "", ""},
		{"all added", "", "a\nb\n", `--- a/f
+++ b/f
@@ -0,0 +1,2 @@
+a
+b
`},
		{"all removed", "a\nb\n", "", `--- a/f
+++ b/f
@@ -1,2 +0,0 @@
-a
-b
`},
		{"one line changed", "a\n", "b\n", `--- a/f
+++ b/f
@@ -1 +1 @@
-a
+b
`},
		{"change in the middle keeps three lines of context", "1\n2\n3\n4\n5\n6\n7\n8\n9\n", "1\n2\n3\n4\nX\n6\n7\n8\n9\n", `--- a/f
+++ b/f
@@ -2,7 +2,7 @@
 2
 3
 4
-5
+X
 6
 7
 8
`},
		{"insert after a line", "1\n2\n", "1\n2\n3\n", `--- a/f
+++ b/f
@@ -1,2 +1,3 @@
 1
 2
+3
`},
		{"pure insertion inside a long file", "1\n2\n3\n4\n5\n6\n7\n8\n", "1\n2\n3\n4\nnew\n5\n6\n7\n8\n", `--- a/f
+++ b/f
@@ -2,6 +2,7 @@
 2
 3
 4
+new
 5
 6
 7
`},
		{"pure deletion at the start", "1\n2\n3\n4\n5\n", "2\n3\n4\n5\n", `--- a/f
+++ b/f
@@ -1,4 +1,3 @@
-1
 2
 3
 4
`},
		{"no trailing newline added", "a\nb", "a\nb\n", `--- a/f
+++ b/f
@@ -1,2 +1,2 @@
 a
-b
\ No newline at end of file
+b
`},
		{"no trailing newline removed", "a\nb\n", "a\nb", `--- a/f
+++ b/f
@@ -1,2 +1,2 @@
 a
-b
+b
\ No newline at end of file
`},
		{"no trailing newline on both", "a\nb", "x\nb", `--- a/f
+++ b/f
@@ -1,2 +1,2 @@
-a
+x
 b
\ No newline at end of file
`},
		{"far apart changes make two hunks", "1\n2\n3\n4\n5\n6\n7\n8\n9\n10\n11\n12\n", "X\n2\n3\n4\n5\n6\n7\n8\n9\n10\n11\nY\n", `--- a/f
+++ b/f
@@ -1,4 +1,4 @@
-1
+X
 2
 3
 4
@@ -9,4 +9,4 @@
 9
 10
 11
-12
+Y
`},
		{"close changes share a hunk", "1\n2\n3\n4\n5\n6\n7\n8\n", "X\n2\n3\n4\n5\n6\n7\nY\n", `--- a/f
+++ b/f
@@ -1,8 +1,8 @@
-1
+X
 2
 3
 4
 5
 6
 7
-8
+Y
`},
		{"a moved block is a delete and an insert", "a\nb\nc\nd\ne\n", "c\nd\ne\na\nb\n", `--- a/f
+++ b/f
@@ -1,5 +1,5 @@
-a
-b
 c
 d
 e
+a
+b
`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Unified("a/f", "b/f", []byte(tc.old), []byte(tc.new))
			assert.Equal(t, tc.want, got)
			if got != "" {
				assert.Equal(t, tc.new, string(apply(t, []byte(tc.old), Compute("a/f", "b/f", []byte(tc.old), []byte(tc.new)))))
			}
		})
	}
}

func TestCompute_Counts(t *testing.T) {
	f := Compute("/dev/null", "b/x.yaml", nil, []byte("a\nb\nc\n"))
	assert.Equal(t, 3, f.Added)
	assert.Equal(t, 0, f.Removed)
	require.Len(t, f.Hunks, 1)
	assert.Equal(t, "@@ -0,0 +1,3 @@", f.Hunks[0].Header())
	assert.Equal(t, []Line{
		{Kind: Insert, Text: "a", New: 1},
		{Kind: Insert, Text: "b", New: 2},
		{Kind: Insert, Text: "c", New: 3},
	}, f.Hunks[0].Lines)

	f = Compute("a/x", "b/x", []byte("same\n"), []byte("same\n"))
	assert.True(t, f.Empty())
	assert.NotNil(t, f.Hunks, "hunks must be [] in JSON, not null")
}

func TestLines_DeletesComeFirstInARun(t *testing.T) {
	var kinds []string
	for _, l := range Lines([]byte("a\nb\nc\n"), []byte("x\ny\nc\n")) {
		kinds = append(kinds, string(l.Kind)+l.Text)
	}
	assert.Equal(t, []string{"-a", "-b", "+x", "+y", " c"}, kinds)
}

func TestLines_IsMinimal(t *testing.T) {
	// One insertion and one deletion, not a rewrite of everything.
	ls := Lines([]byte("a\nb\nc\nd\n"), []byte("a\nc\nd\ne\n"))
	changes := 0
	for _, l := range ls {
		if l.Kind != Equal {
			changes++
		}
	}
	assert.Equal(t, 2, changes)
}

// Applying the hunks to the old text gives the new one, whatever the texts.
func TestCompute_RoundTripsRandomTexts(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	words := []string{"a", "b", "c", "d", "e"}
	text := func() string {
		var b strings.Builder
		for range r.IntN(30) {
			b.WriteString(words[r.IntN(len(words))])
			b.WriteByte('\n')
		}
		s := b.String()
		if s != "" && r.IntN(4) == 0 {
			s = strings.TrimSuffix(s, "\n")
		}
		return s
	}
	for i := range 2000 {
		old, new := text(), text()
		for _, ctx := range []int{0, 1, 3} {
			f := ComputeContext("a", "b", []byte(old), []byte(new), ctx)
			require.Equal(t, new, string(apply(t, []byte(old), f)), "case %d ctx %d:\n%q\n%q\n%s", i, ctx, old, new, f.Unified())
		}
	}
}

// Texts too different for the Myers bound still diff correctly.
func TestCompute_FallsBackOnHugeDiffs(t *testing.T) {
	var a, b strings.Builder
	for i := range MaxEdits {
		fmt.Fprintf(&a, "a%d\n", i)
		fmt.Fprintf(&b, "b%d\n", i)
	}
	f := Compute("a", "b", []byte(a.String()), []byte(b.String()))
	assert.Equal(t, MaxEdits, f.Added)
	assert.Equal(t, MaxEdits, f.Removed)
	assert.Equal(t, b.String(), string(apply(t, []byte(a.String()), f)))
}

// apply patches old with f's hunks, checking each context and deleted line.
func apply(t *testing.T, old []byte, f File) []byte {
	t.Helper()
	src := split(old)
	var out []string
	pos := 0 // next unread line of src (0-based)
	for _, h := range f.Hunks {
		first := h.OldStart - 1
		if h.OldLines == 0 {
			first = h.OldStart
		}
		require.GreaterOrEqual(t, first, pos, "hunks overlap")
		out = append(out, src[pos:first]...)
		pos = first
		for _, l := range h.Lines {
			text := l.Text
			if !l.NoEOL {
				text += "\n"
			}
			switch l.Kind {
			case Equal, Delete:
				require.Less(t, pos, len(src), "hunk runs past the end")
				require.Equal(t, src[pos], text, "line %d", pos+1)
				pos++
				if l.Kind == Equal {
					out = append(out, text)
				}
			case Insert:
				out = append(out, text)
			}
		}
	}
	out = append(out, src[pos:]...)
	return []byte(strings.Join(out, ""))
}

// A large file with scattered changes diffs exactly and quickly: anchoring
// on unique lines keeps each Myers search small.
func TestCompute_LargeFileScatteredChanges(t *testing.T) {
	var a, b strings.Builder
	r := rand.New(rand.NewPCG(3, 4))
	changed := map[int]bool{}
	for len(changed) < 500 {
		changed[r.IntN(50_000)] = true
	}
	for i := range 50_000 {
		line := fmt.Sprintf("  - name: field%d\n    type: string\n", i) // half the lines repeat
		a.WriteString(line)
		if changed[i] {
			line = fmt.Sprintf("  - name: field%d\n    type: integer\n", i)
		}
		b.WriteString(line)
	}
	f := Compute("a", "b", []byte(a.String()), []byte(b.String()))
	assert.Equal(t, 500, f.Added)
	assert.Equal(t, 500, f.Removed)
	assert.Equal(t, b.String(), string(apply(t, []byte(a.String()), f)))
	assert.Equal(t, b.String(), string(patchText(t, []byte(a.String()), f.Unified())))
}

// The unified text, not only the structured hunks, patches old into new.
func TestUnified_PatchesWithATextApplier(t *testing.T) {
	r := rand.New(rand.NewPCG(5, 6))
	words := []string{"a", "b", "c", "d"}
	text := func() string {
		var b strings.Builder
		for range r.IntN(20) {
			b.WriteString(words[r.IntN(len(words))] + "\n")
		}
		s := b.String()
		if s != "" && r.IntN(3) == 0 {
			s = strings.TrimSuffix(s, "\n")
		}
		return s
	}
	for i := range 1000 {
		old, new := text(), text()
		u := Unified("a/f", "b/f", []byte(old), []byte(new))
		require.Equal(t, new, string(patchText(t, []byte(old), u)), "case %d:\n%s", i, u)
	}
}

// patchText applies a unified diff, as patch would: it parses the text,
// checks every context and removed line, and honours the no-newline marker.
func patchText(t *testing.T, old []byte, unified string) []byte {
	t.Helper()
	if unified == "" {
		return old
	}
	src := split(old)
	lines := strings.SplitAfter(unified, "\n")
	require.True(t, strings.HasPrefix(lines[0], "--- ") && strings.HasPrefix(lines[1], "+++ "), unified)
	var out []string
	pos := 0
	last := func(dst *[]string) { // drop the newline of the line just added
		(*dst)[len(*dst)-1] = strings.TrimSuffix((*dst)[len(*dst)-1], "\n")
	}
	var lastKind byte
	for _, l := range lines[2:] {
		switch {
		case l == "":
		case strings.HasPrefix(l, "@@ -"):
			var os, ol, ns, nl int
			hdr := strings.TrimSuffix(strings.TrimPrefix(l, "@@ -"), " @@\n")
			oldR, newR, ok := strings.Cut(hdr, " +")
			require.True(t, ok, l)
			parse := func(r string, start, n *int) {
				*n = 1
				if s, c, has := strings.Cut(r, ","); has {
					_, err := fmt.Sscan(s, start)
					require.NoError(t, err)
					_, err = fmt.Sscan(c, n)
					require.NoError(t, err)
					return
				}
				_, err := fmt.Sscan(r, start)
				require.NoError(t, err)
			}
			parse(oldR, &os, &ol)
			parse(newR, &ns, &nl)
			first := os - 1
			if ol == 0 {
				first = os
			}
			require.GreaterOrEqual(t, first, pos)
			out = append(out, src[pos:first]...)
			pos = first
		case l == "\\ No newline at end of file\n":
			switch lastKind {
			case ' ':
				last(&out)
				src[pos-1] = strings.TrimSuffix(src[pos-1], "\n")
			case '+':
				last(&out)
			case '-':
				require.Equal(t, len(src), pos, "the old file ends here")
			}
		default:
			lastKind = l[0]
			body := l[1:]
			switch l[0] {
			case ' ', '-':
				require.Less(t, pos, len(src))
				want := strings.TrimSuffix(src[pos], "\n")
				require.Equal(t, want, strings.TrimSuffix(body, "\n"), "line %d", pos+1)
				if l[0] == ' ' {
					out = append(out, src[pos])
				}
				pos++
			case '+':
				out = append(out, body)
			default:
				t.Fatalf("bad diff line %q", l)
			}
		}
	}
	out = append(out, src[pos:]...)
	return []byte(strings.Join(out, ""))
}
