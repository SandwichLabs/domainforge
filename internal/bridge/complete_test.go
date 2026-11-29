package bridge

import (
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/cliform"
)

func texts(r Reply) []string {
	var out []string
	items, _ := r["items"].([]any)
	for _, it := range items {
		m, _ := it.(map[string]any)
		text, _ := m["text"].(string)
		out = append(out, text)
	}
	return out
}

func TestComplete(t *testing.T) {
	b := &Bridge{}
	c := func(line string, cursor ...int) Reply {
		t.Helper()
		a := args(line)
		if len(cursor) > 0 {
			a = args(line, float64(cursor[0]))
		}
		r := b.Complete(a)
		require.NotContains(t, r, "error", line)
		return r
	}

	// Command words: the groups, then a group's commands.
	r := c("obj")
	assert.Equal(t, []string{"object"}, texts(r))
	assert.Equal(t, 0, r["start"])
	assert.Equal(t, 3, r["end"])
	r = c("domainforge object a")
	assert.Equal(t, []string{"add"}, texts(r))
	assert.Equal(t, 19, r["start"])
	assert.Contains(t, texts(c("object ")), "field", "a group after a group")
	assert.Contains(t, texts(c("object field ")), "edit")
	assert.Equal(t, argv("object", "add", "--json", "--dry-run", "Shop.X"), c("object add Shop.X ")["preview"])

	// Flags: the command's, then the globals; not one given already.
	r = c("object add Shop.Invoice --kind aggregate ")
	assert.Equal(t, "object add", r["command"])
	assert.Equal(t, true, r["dry_run"])
	got := texts(r)
	assert.Contains(t, got, "--description")
	assert.Contains(t, got, "--json")
	assert.NotContains(t, got, "--kind", "given already")
	assert.Equal(t, []string{"--description"}, texts(c("object add Shop.Invoice --desc")))
	// No old name is kept: validate is a gate (--report, no --check or
	// --strict), and rule typecheck has --expression only.
	assert.Equal(t, []string{"--report"}, texts(c("validate --rep")))
	assert.Equal(t, []string{"--check"}, texts(c("apply -f m.yaml --check")))
	assert.NotContains(t, texts(c("validate --")), "--strict")
	assert.NotContains(t, texts(c("validate --")), "--check")
	assert.NotContains(t, texts(c("rule typecheck --object Ordering.Order --ex")), "--expr")
	assert.Equal(t, []string{"--expression"}, texts(c("rule typecheck --object Ordering.Order --ex")))
	assert.Empty(t, texts(c("rule typecheck --expression ")), "--expression waits for its value")
	// A flag waiting for its value gets nothing.
	assert.Empty(t, texts(c("object add Shop.Invoice --kind ")))
	// A word with a quote, or inside an open quote: nothing.
	assert.Empty(t, texts(c("object add 'Shop")))
	assert.Empty(t, texts(c("object add 'Shop --d")))
	// An escaped blank: the word is the tail of the one before, not its own.
	assert.Empty(t, texts(c(`foo\ obj`)))
	assert.Empty(t, texts(c(`object\ `)))
	// After --, positionals only.
	assert.Empty(t, texts(c("object add -- -x ")))

	// The cursor in UTF-16 units: a word after an astral rune.
	line := "object edit '😀' --desc"
	r = c(line, len([]rune(line))+1) // 😀 is two units
	assert.Equal(t, []string{"--description"}, texts(r))

	// The preview: --json --dry-run after the command's path, never after
	// "--" or a value; none for reads, a line that gives --dry-run or
	// --help, or a flag waiting for its value.
	r = c("object field edit Ordering.Order.total --required=false")
	assert.Equal(t, argv("object", "field", "edit", "--json", "--dry-run", "Ordering.Order.total", "--required=false"), r["preview"])
	r = c("--project p object rm -- -odd --yes")
	assert.Equal(t, argv("--project", "p", "object", "rm", "--json", "--dry-run", "--", "-odd", "--yes"), r["preview"])
	assert.NotContains(t, c("object show Shop.Order"), "preview")
	assert.NotContains(t, c("object edit Shop.Order --dry-run"), "preview")
	assert.NotContains(t, c("object edit Shop.Order --help"), "preview")
	assert.NotContains(t, c("object edit Shop.Order --description"), "preview")
	assert.NotContains(t, c("object edit 'Shop"), "preview")
	assert.NotContains(t, c("version"), "preview")
	// gen run: a dry run by default, so its preview is the line without
	// --write (and none for a check).
	assert.Equal(t, argv("gen", "run", "--json", "--target", "openapi"), c("gen run --target openapi --write")["preview"])
	assert.Equal(t, true, c("gen run ")["dry_run"])
	assert.NotContains(t, c("gen run --check"), "preview")
	// The line's own output flags never reach the preview: it is JSON and
	// a dry run whatever was typed (and --dry-run=false gives none).
	for _, line := range []string{"object edit Shop.Order --output yaml", "object edit Shop.Order -o yaml", "object edit Shop.Order -oyaml", "object edit Shop.Order --output=yaml", "object edit Shop.Order --json=false", "--json=false object edit Shop.Order"} {
		got := c(line)["preview"]
		prev, _ := got.([]any)
		require.NotNil(t, prev, line)
		var words []string
		for _, w := range prev {
			s, _ := w.(string)
			words = append(words, s)
		}
		assert.NotContains(t, words, "yaml", line)
		assert.NotContains(t, words, "--json=false", line)
		assert.Contains(t, words, "--json", line)
		assert.Contains(t, words, "--dry-run", line)
	}
	assert.NotContains(t, c("object edit Shop.Order --dry-run=false"), "preview")
	// Bombs: more words than a run takes give no preview and no items.
	bomb := "object edit X" + strings.Repeat(" a", MaxArgs+1)
	r = c(bomb)
	assert.NotContains(t, r, "preview")
	assert.Empty(t, texts(c(bomb+" --d")))

	// Bounded: at most MaxCompletions items; a line over cliform.MaxLine
	// is refused before it is copied; a cursor past the end is the end.
	assert.LessOrEqual(t, len(texts(c("object add X "))), MaxCompletions)
	assert.Equal(t, Reply{"error": "too_large"}, b.Complete(args(strings.Repeat("x", cliform.MaxLine+1))))
	assert.Contains(t, b.Complete(args(3.0)), "error")
	assert.Equal(t, 3, b.Complete(args("obj", 99.0))["end"])
	assert.Equal(t, 0, b.Complete(args("obj", -5.0))["end"])
}

// Hostile lines: never a panic, always a bounded reply.
func FuzzComplete(f *testing.F) {
	for _, s := range []string{"", "object add 'a", `x "\`, "-- --", "--kind", "object field edit a --type '"} {
		f.Add(s, 3)
	}
	b := &Bridge{}
	f.Fuzz(func(t *testing.T, line string, cursor int) {
		r := b.Complete(args(line, float64(cursor)))
		if _, bad := r["error"]; bad {
			return
		}
		items, _ := r["items"].([]any)
		assert.LessOrEqual(t, len(items), MaxCompletions)
		if len(items) == 0 {
			return
		}
		// Items replace exactly the last word cliform.Split reads before
		// the cursor (or add one after a blank).
		start, _ := r["start"].(int)
		end, _ := r["end"].(int)
		u := utf16.Encode([]rune(line))
		if end > len(u) || start < 0 {
			t.Fatalf("range %d..%d of %d", start, end, len(u))
		}
		prefix := string(utf16.Decode(u[:end]))
		word := string(utf16.Decode(u[start:end]))
		all, err := cliform.Split(prefix)
		require.NoError(t, err)
		if word != "" {
			require.NotEmpty(t, all)
			assert.Equal(t, word, all[len(all)-1])
		}
		assert.LessOrEqual(t, start, end)
	})
}
