// Package diff computes line-based differences between two texts and
// renders them as unified diffs. It is plain Go and builds for GOOS=js.
//
// Compute returns the structured form (hunks of lines with their old and
// new line numbers), which the dry runs of apply, fmt and init report and
// which later front ends (generator previews, the TUI's diff viewer) can
// draw themselves; File.Unified renders it in the format patch and git
// apply read.
//
// The edit script is Myers' O(ND) shortest edit script over whole lines,
// after the common prefix and suffix are set aside. Texts that differ in
// more than MaxEdits lines fall back to replacing the differing middle
// wholesale: still a correct diff, just not a minimal one.
package diff

import (
	"strconv"
	"strings"
)

// Context is the number of unchanged lines kept around each change.
const Context = 3

// MaxEdits bounds the Myers search (insertions plus deletions). Beyond it
// the differing middle is replaced as a block, which keeps time and memory
// bounded on unrelated texts.
const MaxEdits = 1000

// Kind is what happened to one line.
type Kind string

// Line kinds, as unified diffs mark them.
const (
	Equal  Kind = " "
	Delete Kind = "-"
	Insert Kind = "+"
)

// Line is one line of a diff.
type Line struct {
	Kind Kind   `json:"kind"`
	Text string `json:"text"` // without its line ending
	// Old and New are 1-based line numbers in each text; 0 where the line
	// is not in that text (Old for an insert, New for a delete).
	Old int `json:"old"`
	New int `json:"new"`
	// NoEOL marks the last line of a text that does not end in a newline.
	NoEOL bool `json:"no_eol,omitempty"`
}

// Hunk is a run of changes with their surrounding context.
type Hunk struct {
	// OldStart and NewStart are as a unified diff header gives them: the
	// first line's number, or, for an empty range, the line before it.
	OldStart int    `json:"old_start"`
	OldLines int    `json:"old_lines"`
	NewStart int    `json:"new_start"`
	NewLines int    `json:"new_lines"`
	Lines    []Line `json:"lines"`
}

// Header is the hunk's @@ line, without a newline.
func (h Hunk) Header() string {
	return "@@ -" + rangeOf(h.OldStart, h.OldLines) + " +" + rangeOf(h.NewStart, h.NewLines) + " @@"
}

// rangeOf follows GNU diff: a count of one is left out.
func rangeOf(start, n int) string {
	if n == 1 {
		return strconv.Itoa(start)
	}
	return strconv.Itoa(start) + "," + strconv.Itoa(n)
}

// File is the difference between two versions of one file.
type File struct {
	// OldName and NewName are the --- and +++ names, as given ("a/x.yaml",
	// or /dev/null for a file created or removed).
	OldName string `json:"old_name"`
	NewName string `json:"new_name"`
	Hunks   []Hunk `json:"hunks"`
	Added   int    `json:"added"`
	Removed int    `json:"removed"`
}

// Empty reports whether the two texts were the same.
func (f File) Empty() bool { return len(f.Hunks) == 0 }

// Compute diffs old against new with Context lines of context.
func Compute(oldName, newName string, old, new []byte) File {
	return ComputeContext(oldName, newName, old, new, Context)
}

// ComputeContext diffs old against new with n lines of context.
func ComputeContext(oldName, newName string, old, new []byte, n int) File {
	f := File{OldName: oldName, NewName: newName, Hunks: []Hunk{}}
	lines := Lines(old, new)
	for _, l := range lines {
		switch l.Kind {
		case Insert:
			f.Added++
		case Delete:
			f.Removed++
		}
	}
	f.Hunks = hunks(lines, max(n, 0))
	return f
}

// Unified renders a unified diff of old and new, or "" when they are the
// same.
func Unified(oldName, newName string, old, new []byte) string {
	return Compute(oldName, newName, old, new).Unified()
}

// Unified renders f as a unified diff, or "" when it is empty.
func (f File) Unified() string {
	if f.Empty() {
		return ""
	}
	var b strings.Builder
	b.WriteString("--- " + f.OldName + "\n")
	b.WriteString("+++ " + f.NewName + "\n")
	for _, h := range f.Hunks {
		b.WriteString(h.Header())
		b.WriteByte('\n')
		for _, l := range h.Lines {
			b.WriteString(string(l.Kind))
			b.WriteString(l.Text)
			b.WriteByte('\n')
			if l.NoEOL {
				b.WriteString("\\ No newline at end of file\n")
			}
		}
	}
	return b.String()
}

// split cuts text into lines, each keeping its "\n" so that a last line
// without one differs from the same text with one.
func split(text []byte) []string {
	var out []string
	s := string(text)
	for s != "" {
		i := strings.IndexByte(s, '\n')
		if i < 0 {
			out = append(out, s)
			break
		}
		out = append(out, s[:i+1])
		s = s[i+1:]
	}
	return out
}

// Lines returns the whole edit script from old to new: every line of both,
// in order, marked equal, deleted or inserted. Within each run of changes
// deletions come before insertions.
func Lines(old, new []byte) []Line {
	a, b := split(old), split(new)
	kinds := script(a, b)
	out := make([]Line, 0, len(kinds))
	i, j := 0, 0
	for _, k := range kinds {
		var raw string
		l := Line{Kind: k}
		switch k {
		case Equal:
			raw = a[i]
			i++
			j++
			l.Old, l.New = i, j
		case Delete:
			raw = a[i]
			i++
			l.Old = i
		case Insert:
			raw = b[j]
			j++
			l.New = j
		}
		l.Text, l.NoEOL = strings.CutSuffix(raw, "\n")
		l.NoEOL = !l.NoEOL
		out = append(out, l)
	}
	return out
}

// script is the edit script turning a into b, one Kind per line.
func script(a, b []string) []Kind {
	pre := 0
	for pre < len(a) && pre < len(b) && a[pre] == b[pre] {
		pre++
	}
	suf := 0
	for suf < len(a)-pre && suf < len(b)-pre && a[len(a)-1-suf] == b[len(b)-1-suf] {
		suf++
	}
	out := make([]Kind, 0, len(a)+len(b))
	for range pre {
		out = append(out, Equal)
	}
	mid := myers(a[pre:len(a)-suf], b[pre:len(b)-suf])
	out = append(out, deletesFirst(mid)...)
	for range suf {
		out = append(out, Equal)
	}
	return out
}

// myers returns a shortest edit script from a to b, or a wholesale
// replacement when that needs more than MaxEdits edits.
func myers(a, b []string) []Kind {
	n, m := len(a), len(b)
	if n == 0 || m == 0 {
		return replace(n, m)
	}
	limit := min(n+m, MaxEdits)
	off := limit + 1
	v := make([]int, 2*limit+3)
	// trace[d] holds v[-d..d] as it was before step d.
	var trace [][]int
	for d := 0; d <= limit; d++ {
		trace = append(trace, append([]int(nil), v[off-d:off+d+1]...))
		for k := -d; k <= d; k += 2 {
			var x int
			if k == -d || (k != d && v[off+k-1] < v[off+k+1]) {
				x = v[off+k+1] // down: an insertion
			} else {
				x = v[off+k-1] + 1 // right: a deletion
			}
			y := x - k
			for x < n && y < m && a[x] == b[y] {
				x++
				y++
			}
			v[off+k] = x
			if x >= n && y >= m {
				return backtrack(trace, n, m)
			}
		}
	}
	return replace(n, m)
}

// backtrack walks the trace from (n, m) back to (0, 0).
func backtrack(trace [][]int, n, m int) []Kind {
	var rev []Kind
	x, y := n, m
	for d := len(trace) - 1; d >= 0; d-- {
		v := trace[d] // v[k] is at v[k+d]
		k := x - y
		var prevK int
		if k == -d || (k != d && v[k-1+d] < v[k+1+d]) {
			prevK = k + 1
		} else {
			prevK = k - 1
		}
		prevX := 0
		if d > 0 {
			prevX = v[prevK+d]
		}
		prevY := prevX - prevK
		for x > prevX && y > prevY {
			rev = append(rev, Equal)
			x--
			y--
		}
		if d == 0 {
			break
		}
		if x == prevX {
			rev = append(rev, Insert)
		} else {
			rev = append(rev, Delete)
		}
		x, y = prevX, prevY
	}
	out := make([]Kind, len(rev))
	for i, k := range rev {
		out[len(rev)-1-i] = k
	}
	return out
}

func replace(n, m int) []Kind {
	out := make([]Kind, 0, n+m)
	for range n {
		out = append(out, Delete)
	}
	for range m {
		out = append(out, Insert)
	}
	return out
}

// deletesFirst reorders each run of changes between equal lines so its
// deletions come before its insertions, as people expect to read them.
// Any order within a run describes the same change.
func deletesFirst(ks []Kind) []Kind {
	out := make([]Kind, 0, len(ks))
	for i := 0; i < len(ks); {
		if ks[i] == Equal {
			out = append(out, Equal)
			i++
			continue
		}
		j := i
		dels, ins := 0, 0
		for ; j < len(ks) && ks[j] != Equal; j++ {
			if ks[j] == Delete {
				dels++
			} else {
				ins++
			}
		}
		out = append(out, replace(dels, ins)...)
		i = j
	}
	return out
}

// hunks groups an edit script into hunks with ctx lines of context; changes
// closer than 2*ctx lines share a hunk.
func hunks(lines []Line, ctx int) []Hunk {
	out := []Hunk{}
	for i := 0; i < len(lines); {
		if lines[i].Kind == Equal {
			i++
			continue
		}
		start := max(i-ctx, 0)
		end := i // one past the last change in the hunk
		for j := i; j < len(lines); j++ {
			if lines[j].Kind == Equal {
				continue
			}
			if j-end > 2*ctx {
				break
			}
			end = j + 1
		}
		stop := min(end+ctx, len(lines))
		out = append(out, makeHunk(lines, start, stop))
		i = stop
	}
	return out
}

func makeHunk(lines []Line, start, stop int) Hunk {
	h := Hunk{Lines: append([]Line(nil), lines[start:stop]...)}
	// Lines before the hunk in each text.
	oldBefore, newBefore := 0, 0
	for _, l := range lines[:start] {
		if l.Kind != Insert {
			oldBefore++
		}
		if l.Kind != Delete {
			newBefore++
		}
	}
	for _, l := range h.Lines {
		if l.Kind != Insert {
			h.OldLines++
		}
		if l.Kind != Delete {
			h.NewLines++
		}
	}
	h.OldStart, h.NewStart = oldBefore, newBefore
	if h.OldLines > 0 {
		h.OldStart++
	}
	if h.NewLines > 0 {
		h.NewStart++
	}
	return h
}
