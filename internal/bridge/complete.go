package bridge

import (
	"fmt"
	"strings"
	"sync"
	"unicode/utf16"

	"github.com/SandwichLabs/domainforge/internal/cliform"
	"github.com/SandwichLabs/domainforge/internal/core"
)

// MaxCompletions caps the items one complete reply lists.
const MaxCompletions = 50

// catalog is the generated catalog's operations, decoded once per Bridge.
type catalog struct {
	once sync.Once
	ops  []core.CatalogOp
	err  error
}

func (c *catalog) get() ([]core.CatalogOp, error) {
	c.once.Do(func() { c.ops, c.err = core.CatalogOperations() })
	return c.ops, c.err
}

// Complete is the command sheet's completion and dry-run preview
// (docs/contract.md, Playground worker protocol: complete): complete(line, cursor), the
// cursor in UTF-16 units, is
//
//	{start, end, items: [{text, kind, usage}], command, usage, summary,
//	 read_only, dry_run, preview?}
//
// items complete the word that ends at the cursor (start..end, UTF-16):
// the next command word while the line names no command yet, else the
// command's flags and the global ones (not one given already, unless it
// repeats); at most MaxCompletions. A word holding a quote or a
// backslash, or one inside an open quote, gets none: the line is only
// ever split by cliform.Split, never by a second tokenizer. preview is
// the argv of the whole line's dry run (--json --dry-run after the
// command's path), only when the line splits, names a command that has
// --dry-run and does not give it (nor --help) already. A line over
// cliform.MaxLine is {error: too_large}. Pure, so the worker answers it
// outside its queue; a panic is an error reply.
func (b *Bridge) Complete(args []Value) (res Reply) {
	defer func() {
		if p := recover(); p != nil {
			res = Reply{"error": fmt.Sprintf("internal: %v", p)}
		}
	}()
	if len(args) == 0 || args[0].Type() != TypeString {
		return Reply{"error": "complete needs a string"}
	}
	n := args[0].Len()
	if n > cliform.MaxLine {
		return Reply{"error": "too_large"}
	}
	cursor := n
	if len(args) > 1 && args[1].Type() == TypeNumber {
		cursor = max(0, min(args[1].Int(), n))
	}
	ops, err := b.cat.get()
	if err != nil {
		return Reply{"error": err.Error()}
	}
	return complete(ops, args[0].String(), args[0].Prefix(cursor), cursor)
}

// complete is Complete over a decoded catalog: line is the whole line,
// prefix its text before the cursor (cursor UTF-16 units).
func complete(ops []core.CatalogOp, line, prefix string, cursor int) Reply {
	globals := append(core.GlobalFlags(), core.CatalogFlag{Name: "help", Short: "h", Type: "bool", Usage: "help for the command"})
	// The word the cursor ends: back to the last blank.
	i := strings.LastIndexAny(prefix, " \t\n") + 1
	word := prefix[i:]
	start := cursor - len(utf16.Encode([]rune(word)))
	res := Reply{"start": start, "end": cursor, "items": []any{}, "command": "", "usage": "", "summary": "", "read_only": false, "dry_run": false}
	if whole, err := cliform.Split(line); err == nil && len(whole) <= MaxArgs {
		if p := parse(ops, globals, whole); p.op != nil {
			describe(res, p.op)
			if prev := previewArgv(p); prev != nil {
				res["preview"] = prev
			}
		}
	}
	if strings.ContainsAny(word, `'"\`) {
		return res
	}
	before, err := cliform.Split(prefix[:i])
	if err != nil || len(before) > MaxArgs || !ownWord(prefix, before, word) {
		return res // inside an open quote, or the blank was escaped
	}
	p := parse(ops, globals, before)
	if p.op != nil {
		describe(res, p.op)
	}
	switch {
	case p.rest || p.pending:
		// After "--" every word is a positional; a flag's value is free.
	case strings.HasPrefix(word, "-") || (word == "" && p.op != nil && !p.more):
		res["items"] = flagItems(p, globals, word)
	case p.args == 0:
		res["items"] = commandItems(ops, p, word)
	}
	return res
}

// ownWord: cliform.Split reads the text before the cursor as the words
// before it plus word itself (none when word is empty), so the word is
// one the completion may replace: never the tail of a word whose blank was
// escaped (foo\ bar).
func ownWord(prefix string, before []string, word string) bool {
	all, err := cliform.Split(prefix)
	if err != nil {
		return false
	}
	if word == "" {
		return len(all) == len(before)
	}
	return len(all) == len(before)+1 && all[len(all)-1] == word
}

// flagItems are the flags of the line's command and the global ones that
// start with word, less those given already that do not repeat.
func flagItems(p parsed, globals []core.CatalogFlag, word string) []any {
	flags := globals
	if p.op != nil {
		flags = append(append([]core.CatalogFlag{}, p.op.Flags...), globals...)
	}
	items := []any{}
	for _, f := range flags {
		if len(items) >= MaxCompletions {
			break
		}
		if (p.used[f.Name] && !f.Repeatable) || !strings.HasPrefix("--"+f.Name, word) {
			continue
		}
		items = append(items, map[string]any{"text": "--" + f.Name, "kind": "flag", "usage": f.Usage})
	}
	return items
}

// commandItems are the next words of the command paths that extend the
// line's path and start with word, each once.
func commandItems(ops []core.CatalogOp, p parsed, word string) []any {
	items := []any{}
	seen := map[string]bool{}
	groups := core.GroupSummaries()
	for k := range ops {
		path := strings.Fields(ops[k].Command)
		if len(path) <= len(p.path) || !samePrefix(path, p.path) {
			continue
		}
		next := path[len(p.path)]
		if seen[next] || !strings.HasPrefix(next, word) || len(items) >= MaxCompletions {
			continue
		}
		seen[next] = true
		usage := groups[next]
		if len(path) == len(p.path)+1 {
			usage = ops[k].Summary
		}
		items = append(items, map[string]any{"text": next, "kind": "command", "usage": usage})
	}
	return items
}

// parsed is what a line's words say: the command path matched, the
// operation it names, its flags given, its positional words, whether the
// last word is a flag waiting for its value, and whether "--" was seen.
type parsed struct {
	path    []string
	op      *core.CatalogOp
	pathEnd int // the index in the words just after the path's last word
	more    bool
	used    map[string]bool
	args    int
	pending bool
	rest    bool
	dry     bool
	words   []string
	drop    map[int]bool // the words of the line's output flags (--json, --output, -o)
}

// flagOf is the flag a word names (name without dashes, short or long)
// among the command's and the global ones, or nil.
func (p *parsed) flagOf(globals []core.CatalogFlag, name string, short bool) *core.CatalogFlag {
	lists := [][]core.CatalogFlag{globals}
	if p.op != nil {
		lists = [][]core.CatalogFlag{p.op.Flags, globals}
	}
	for _, l := range lists {
		for k := range l {
			if (!short && l[k].Name == name) || (short && l[k].Short != "" && l[k].Short == name) {
				return &l[k]
			}
		}
	}
	return nil
}

// flag reads the flag at words[i]; it returns the index of the last word
// it took (its value's, when it takes one).
func (p *parsed) flag(globals []core.CatalogFlag, i int) int {
	w := p.words[i]
	name, short := strings.TrimPrefix(w, "--"), !strings.HasPrefix(w, "--")
	if short {
		name = w[1:]
	}
	name, _, hasValue := strings.Cut(name, "=")
	if short && len(name) > 1 {
		// -oyaml: a short flag with its value attached.
		if g := p.flagOf(globals, name[:1], true); g != nil && g.Type != "bool" {
			name, hasValue = name[:1], true
		}
	}
	f := p.flagOf(globals, name, short)
	if f == nil {
		return i
	}
	p.used[f.Name] = true
	p.dry = p.dry || f.Name == "dry-run" || f.Name == "help"
	// The output's flags are the preview's own (--json): the line's go,
	// and so does --write (gen run, whose dry run is its default).
	out := f.Name == "output" || f.Name == "json"
	if out || f.Name == "write" {
		p.drop[i] = true
	}
	if f.Type == "bool" || hasValue {
		return i
	}
	if i+1 < len(p.words) {
		if out {
			p.drop[i+1] = true
		}
		return i + 1
	}
	p.pending = true
	return i
}

// pathWord extends the command path with w when an operation's path goes
// on with it.
func (p *parsed) pathWord(ops []core.CatalogOp, w string, i int) bool {
	next := append(append([]string{}, p.path...), w)
	if p.args > 0 || !extends(ops, next) {
		return false
	}
	p.path = next
	p.pathEnd = i + 1
	p.op = nil
	want := strings.Join(p.path, " ")
	for k := range ops {
		if ops[k].Command == want {
			p.op = &ops[k]
		}
	}
	return true
}

func parse(ops []core.CatalogOp, globals []core.CatalogFlag, words []string) parsed {
	p := parsed{used: map[string]bool{}, words: words, drop: map[int]bool{}}
	for i := 0; i < len(words); i++ {
		w := words[i]
		p.pending = false
		switch {
		case p.rest:
			p.args++
		case w == "--":
			p.rest = true
		case strings.HasPrefix(w, "-") && w != "-":
			i = p.flag(globals, i)
		case p.pathWord(ops, w, i):
		default:
			p.args++
		}
	}
	p.more = p.op == nil || extends(ops, append(append([]string{}, p.path...), ""))
	return p
}

// extends: some operation's path starts with path (an empty last word
// asks whether any path is longer than the rest).
func extends(ops []core.CatalogOp, path []string) bool {
	for k := range ops {
		full := strings.Fields(ops[k].Command)
		if len(full) < len(path) {
			continue
		}
		last := path[len(path)-1]
		if last == "" {
			if len(full) > len(path)-1 && samePrefix(full, path[:len(path)-1]) {
				return true
			}
			continue
		}
		if samePrefix(full, path) {
			return true
		}
	}
	return false
}

func samePrefix(full, path []string) bool {
	if len(path) > len(full) {
		return false
	}
	for i := range path {
		if full[i] != path[i] {
			return false
		}
	}
	return true
}

func describe(res Reply, op *core.CatalogOp) {
	dry := false
	for _, f := range op.Flags {
		dry = dry || f.Name == "dry-run" || f.Name == "write"
	}
	res["command"] = op.Command
	res["usage"] = op.Usage
	res["summary"] = op.Summary
	res["read_only"] = op.ReadOnly
	res["dry_run"] = dry
}

// previewArgv is the line's argv with --json --dry-run after its
// command's path, or nil when it has no dry run to show. A command whose
// dry run is its default (gen run: a write flag) is previewed with
// --json and without --write, and not at all as a check.
func previewArgv(p parsed) []any {
	if p.op == nil || p.op.ReadOnly || p.dry || p.pending {
		return nil
	}
	has, dryByDefault := false, false
	for _, f := range p.op.Flags {
		has = has || f.Name == "dry-run"
		dryByDefault = dryByDefault || f.Name == "write"
	}
	switch {
	case dryByDefault && p.used["check"]:
		return nil
	case !has && !dryByDefault:
		return nil
	}
	flag := "--dry-run"
	if !has {
		flag = ""
	}
	// The line's output flags go (the preview reads the envelope); the
	// argv stays within what a run takes (MaxArgs words, MaxArgBytes).
	out := make([]any, 0, len(p.words)+2)
	size := 0
	add := func(w string) {
		out = append(out, w)
		size += len(w)
	}
	for i, w := range p.words {
		if i == p.pathEnd {
			add("--json")
			if flag != "" {
				add(flag)
			}
		}
		if !p.drop[i] {
			add(w)
		}
	}
	if p.pathEnd == len(p.words) {
		add("--json")
		if flag != "" {
			add(flag)
		}
	}
	if len(out) > MaxArgs || size > MaxArgBytes {
		return nil
	}
	return out
}
