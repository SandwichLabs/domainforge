package gen

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
)

// A generated document is built as a tree of Nodes: ordered mappings,
// lists and scalars, each optionally tagged with the model element it came
// from. The emitters below write the tree as JSON or YAML themselves (no
// map iteration, so key order is the order the generator chose) and record,
// for every line they write, the source of the most specific node on it and
// its JSON pointer. That is the trace: generation is deterministic, so it is
// recomputed by generating again, never stored in the files.

type nodeKind uint8

const (
	kindMap nodeKind = iota
	kindList
	kindString
	kindNumber
	kindBool
	kindNull
)

// Node is one value of a generated document.
type Node struct {
	kind nodeKind
	keys []string
	vals []*Node // a mapping's values, or a list's items
	text string  // a string, or a number as written
	b    bool
	src  *Source
}

// obj is an empty mapping from src (nil: its parent's source).
func obj(src *Source) *Node { return &Node{kind: kindMap, src: src} }

// list is a list from src of items.
func list(src *Source, items ...*Node) *Node {
	return &Node{kind: kindList, vals: items, src: src}
}

func str(s string) *Node { return &Node{kind: kindString, text: s} }

func strs(ss ...string) *Node {
	n := list(nil)
	for _, s := range ss {
		n.vals = append(n.vals, str(s))
	}
	return n
}

func boolean(b bool) *Node { return &Node{kind: kindBool, b: b} }

func integer(i int64) *Node { return &Node{kind: kindNumber, text: strconv.FormatInt(i, 10)} }

// number writes a float as JSON does, whole numbers without a fraction.
func number(f float64) *Node {
	return &Node{kind: kindNumber, text: strconv.FormatFloat(f, 'f', -1, 64)}
}

// from sets n's source and returns n.
func (n *Node) from(src *Source) *Node {
	n.src = src
	return n
}

// set adds key to mapping n and returns n; a nil value is left out. A key
// set twice is a bug (two things generated under one name), so it panics,
// and Generate turns that into an internal error: use replace to change a
// value on purpose.
func (n *Node) set(key string, v *Node) *Node {
	if v == nil {
		return n
	}
	if n.get(key) != nil {
		panic(duplicateKey(key))
	}
	n.keys = append(n.keys, key)
	n.vals = append(n.vals, v)
	return n
}

// duplicateKey is the panic of a key set twice.
type duplicateKey string

// replace sets key's value, in place when present, else at the end.
func (n *Node) replace(key string, v *Node) *Node {
	for i, k := range n.keys {
		if k == key {
			n.vals[i] = v
			return n
		}
	}
	return n.set(key, v)
}

// get returns the value of key in mapping n, or nil.
func (n *Node) get(key string) *Node {
	for i, k := range n.keys {
		if k == key {
			return n.vals[i]
		}
	}
	return nil
}

// take removes key from mapping n and returns its value, or nil.
func (n *Node) take(key string) *Node {
	for i, k := range n.keys {
		if k == key {
			v := n.vals[i]
			n.keys = append(n.keys[:i], n.keys[i+1:]...)
			n.vals = append(n.vals[:i], n.vals[i+1:]...)
			return v
		}
	}
	return nil
}

// insertAfter puts key right after the key after (first when n has none).
func (n *Node) insertAfter(after, key string, v *Node) *Node {
	if n.get(key) != nil {
		panic(duplicateKey(key))
	}
	at := 0
	for i, k := range n.keys {
		if k == after {
			at = i + 1
		}
	}
	n.keys = append(n.keys[:at], append([]string{key}, n.keys[at:]...)...)
	n.vals = append(n.vals[:at], append([]*Node{v}, n.vals[at:]...)...)
	return n
}

// add appends items to list n.
func (n *Node) add(items ...*Node) *Node {
	n.vals = append(n.vals, items...)
	return n
}

func (n *Node) empty() bool { return len(n.vals) == 0 }

// rendered is a document's bytes and, per line (index line-1), the source
// and the JSON pointer of the most specific node on it.
type rendered struct {
	data     []byte
	lines    []*Source
	pointers []string
	// at maps every node's JSON pointer to its source (inherited when the
	// node has none of its own).
	at map[string]*Source
}

type emitter struct {
	buf      bytes.Buffer
	lines    []*Source
	pointers []string
	at       map[string]*Source
}

func newEmitter() *emitter { return &emitter{at: map[string]*Source{}} }

func (e *emitter) line(src *Source, ptr, text string) {
	e.buf.WriteString(text)
	e.buf.WriteByte('\n')
	e.lines = append(e.lines, src)
	e.pointers = append(e.pointers, ptr)
}

func (e *emitter) done() rendered {
	return rendered{data: e.buf.Bytes(), lines: e.lines, pointers: e.pointers, at: e.at}
}

func child(ptr, key string) string {
	return ptr + "/" + strings.NewReplacer("~", "~0", "/", "~1").Replace(key)
}

func pick(n *Node, inherited *Source) *Source {
	if n.src != nil {
		return n.src
	}
	return inherited
}

// jsonString quotes s as JSON does, without escaping <, > and &.
func jsonString(s string) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s) // a string always encodes
	return strings.TrimSuffix(b.String(), "\n")
}

func scalarJSON(n *Node) string {
	switch n.kind {
	case kindString:
		return jsonString(n.text)
	case kindNumber:
		return n.text
	case kindBool:
		return strconv.FormatBool(n.b)
	case kindNull:
		return "null"
	case kindMap:
		return "{}"
	}
	return "[]"
}

func (n *Node) scalar() bool {
	return (n.kind != kindMap && n.kind != kindList) || len(n.vals) == 0
}

// renderJSON writes root as JSON with two-space indentation and a final
// newline, the way encoding/json's MarshalIndent lays it out.
func renderJSON(root *Node, src *Source) rendered {
	e := newEmitter()
	e.json(root, src, "", "", "", "")
	return e.done()
}

func (e *emitter) json(n *Node, inherited *Source, ptr, indent, prefix, comma string) {
	src := pick(n, inherited)
	e.at[ptr] = src
	if n.scalar() {
		e.line(src, ptr, indent+prefix+scalarJSON(n)+comma)
		return
	}
	open, closing := "[", "]"
	if n.kind == kindMap {
		open, closing = "{", "}"
	}
	e.line(src, ptr, indent+prefix+open)
	for i, v := range n.vals {
		c := ","
		if i == len(n.vals)-1 {
			c = ""
		}
		if n.kind == kindMap {
			e.json(v, src, child(ptr, n.keys[i]), indent+"  ", jsonString(n.keys[i])+": ", c)
		} else {
			e.json(v, src, child(ptr, strconv.Itoa(i)), indent+"  ", "", c)
		}
	}
	e.line(src, ptr, indent+closing+comma)
}

// renderYAML writes root, a mapping, as block-style YAML with two-space
// indentation. Strings are plain when that is unambiguous (yamlPlain), else
// double-quoted with JSON's escapes, which YAML reads the same.
func renderYAML(root *Node, src *Source) rendered {
	e := newEmitter()
	e.at[""] = pick(root, src)
	e.yamlMap(root, pick(root, src), "", "", "")
	return e.done()
}

// yamlMap writes mapping n's entries at indent; the first entry's line
// starts with first instead (a list item's "- ").
func (e *emitter) yamlMap(n *Node, src *Source, ptr, indent, first string) {
	for i, k := range n.keys {
		lead := indent
		if i == 0 && first != "" {
			lead = first
		}
		e.yamlEntry(yamlScalar(k)+":", n.vals[i], src, child(ptr, k), lead, indent)
	}
}

// yamlEntry writes one key (head is "key:") and its value.
func (e *emitter) yamlEntry(head string, v *Node, inherited *Source, ptr, lead, indent string) {
	src := pick(v, inherited)
	e.at[ptr] = src
	switch {
	case v.scalar():
		e.line(src, ptr, lead+head+" "+yamlValue(v))
	case v.kind == kindMap:
		e.line(src, ptr, lead+head)
		e.yamlMap(v, src, ptr, indent+"  ", "")
	default:
		e.line(src, ptr, lead+head)
		e.yamlList(v, src, ptr, indent+"  ")
	}
}

func (e *emitter) yamlList(n *Node, src *Source, ptr, indent string) {
	for i, item := range n.vals {
		p := child(ptr, strconv.Itoa(i))
		isrc := pick(item, src)
		e.at[p] = isrc
		switch {
		case item.scalar():
			e.line(isrc, p, indent+"- "+yamlValue(item))
		case item.kind == kindMap:
			e.yamlMap(item, isrc, p, indent+"  ", indent+"- ")
		default:
			e.line(isrc, p, indent+"-")
			e.yamlList(item, isrc, p, indent+"  ")
		}
	}
}

func yamlValue(n *Node) string {
	if n.kind == kindString {
		return yamlScalar(n.text)
	}
	return scalarJSON(n)
}

// yamlScalar writes s plain when no YAML reader could take it for anything
// else, and double-quoted otherwise.
func yamlScalar(s string) string {
	if yamlPlain(s) {
		return s
	}
	return jsonString(s)
}

// yamlPlain is deliberately narrow: it starts with an ASCII letter, "/" or
// "$", holds only letters, digits, spaces and _-./${}(),'+; (no ": ", no
// " #", nothing that starts a flow, an anchor, a tag or a block scalar),
// does not end in a space, and is not a word a YAML 1.1 reader takes for a
// boolean or null.
func yamlPlain(s string) bool {
	if s == "" || strings.HasSuffix(s, " ") {
		return false
	}
	c := s[0]
	if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '/' || c == '$') {
		return false
	}
	for i := range len(s) {
		c := s[i]
		switch {
		case (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9'):
		case strings.IndexByte(" _-./${}(),'+;", c) >= 0:
		default:
			return false
		}
	}
	switch strings.ToLower(s) {
	case "true", "false", "yes", "no", "on", "off", "y", "n", "null":
		return false
	}
	return true
}
