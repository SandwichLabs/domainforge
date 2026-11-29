package model

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/textsafe"
)

// Problem codes raised while reading files.
const (
	CodeParseError      = "model.parse_error"
	CodeProjectNotFound = "project.not_found"
)

// decoder reads one file's yaml.Node tree strictly: unknown keys, duplicate
// keys and wrong shapes are problems at file:line, never panics. A strict
// reader matters because a write rewrites the file: a key it did not understand
// would be silently dropped.
type decoder struct {
	file  string
	probs *[]contract.Problem
}

func (d decoder) at(line int) string {
	if line > 0 {
		return d.file + ":" + strconv.Itoa(line)
	}
	return d.file
}

func (d decoder) fail(n *yaml.Node, format string, args ...any) {
	if len(*d.probs) >= MaxProblems {
		// Past the cap only the count is reported (capProblems): keep a
		// placeholder, without formatting a message no one reads (a
		// document with 200k unknown keys would format 200k).
		*d.probs = append(*d.probs, contract.Problem{Code: CodeParseError, Severity: contract.SeverityError})
		return
	}
	line := 0
	if n != nil {
		line = n.Line
	}
	*d.probs = append(*d.probs, contract.Problem{
		Code: CodeParseError, Severity: contract.SeverityError,
		Message: d.file + ": " + fmt.Sprintf(format, args...), Location: d.at(line),
	})
}

// parse returns the document's root node, or nil for an empty document or a
// syntax error (which it records). A second document in the file is an
// error: a write would drop it.
func (d decoder) parse(data []byte) *yaml.Node {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var doc yaml.Node
	if err := dec.Decode(&doc); err != nil {
		if !errors.Is(err, io.EOF) {
			d.yamlError(err)
		}
		return nil
	}
	// Further documents are refused, except an empty one: a bare trailing
	// --- ends the file without adding anything.
	for {
		var extra yaml.Node
		err := dec.Decode(&extra)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			d.yamlError(err)
			break
		}
		if len(extra.Content) == 0 || (isNull(extra.Content[0]) && extra.Content[0].Value == "") {
			continue
		}
		d.fail(extra.Content[0], "holds more than one YAML document; a project file has exactly one")
		break
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 {
		return nil
	}
	if !d.scalarAliasesOnly(doc.Content[0]) {
		return nil
	}
	return doc.Content[0]
}

// yamlError turns a yaml error ("yaml: line 3: …") into problems with a
// file:line location.
func (d decoder) yamlError(err error) {
	msgs := []string{err.Error()}
	var te *yaml.TypeError
	if errors.As(err, &te) {
		msgs = te.Errors
	}
	for _, m := range msgs {
		m = strings.TrimPrefix(m, "yaml: ")
		line := 0
		if rest, ok := strings.CutPrefix(m, "line "); ok {
			num, msg, _ := strings.Cut(rest, ":")
			if n, err := strconv.Atoi(num); err == nil {
				line, m = n, strings.TrimSpace(msg)
			}
		}
		*d.probs = append(*d.probs, contract.Problem{
			Code: CodeParseError, Severity: contract.SeverityError,
			Message: d.file + ": " + m, Location: d.at(line),
		})
	}
}

// mapping returns a mapping's values by key, recording unknown and duplicate
// keys. A null node is an empty mapping.
func (d decoder) mapping(n *yaml.Node, what string, allowed ...string) map[string]*yaml.Node {
	n = deref(n)
	out := map[string]*yaml.Node{}
	if n == nil || isNull(n) {
		return out
	}
	if n.Kind != yaml.MappingNode {
		d.fail(n, "%s must be a mapping", what)
		return out
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		switch {
		case k.Kind != yaml.ScalarNode:
			d.fail(k, "%s has a key that is not a string", what)
		case allowed != nil && !slices.Contains(allowed, k.Value):
			d.fail(k, "%s has an unknown key %q (expected one of %s)", what, k.Value, strings.Join(allowed, ", "))
		case out[k.Value] != nil:
			d.fail(k, "%s sets %q twice", what, k.Value)
		default:
			out[k.Value] = v
		}
	}
	return out
}

func isNull(n *yaml.Node) bool { return n.Kind == yaml.ScalarNode && n.Tag == "!!null" }

// deref follows a YAML alias (*name) to the plain value it names, so an
// anchored scalar reads the same wherever it is used. An alias of a list or
// mapping is not followed (parse has already refused one).
func deref(n *yaml.Node) *yaml.Node {
	t := n
	for i := 0; t != nil && t.Kind == yaml.AliasNode && i < 32; i++ {
		t = t.Alias
	}
	if t != nil && t.Kind == yaml.ScalarNode {
		return t
	}
	return n
}

// scalarAliasesOnly refuses an alias that stands for a list or a mapping.
// The node tree shares an aliased collection, but reading it expands every
// use: a few kilobytes of nested aliases (a billion laughs) would expand to
// gigabytes. Scalar aliases cannot multiply, so they are kept. The walk
// visits each node once and never follows an alias.
func (d decoder) scalarAliasesOnly(root *yaml.Node) bool {
	ok := true
	stack := []*yaml.Node{root}
	for len(stack) > 0 {
		n := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if n.Kind == yaml.AliasNode {
			if t := deref(n); t.Kind != yaml.ScalarNode {
				d.fail(n, "the alias *%s stands for a list or mapping; only plain values may be aliased, since expanding collections can make a small file enormous", n.Value)
				ok = false
			}
			continue
		}
		stack = append(stack, n.Content...)
	}
	return ok
}

// MaxProblems is how many parse problems one read reports; the rest are
// counted in a final problem.
const MaxProblems = 100

func capProblems(probs []contract.Problem) []contract.Problem {
	if len(probs) <= MaxProblems {
		return probs
	}
	more := len(probs) - MaxProblems
	return append(probs[:MaxProblems:MaxProblems], contract.Problem{
		Code: CodeParseError, Severity: contract.SeverityError,
		Message: fmt.Sprintf("and %d more problems", more),
	})
}

// str reads a scalar as a string; absent and null are "".
func (d decoder) str(n *yaml.Node, what string) string {
	n = deref(n)
	if n == nil || isNull(n) {
		return ""
	}
	if n.Kind != yaml.ScalarNode {
		d.fail(n, "%s must be a string", what)
		return ""
	}
	return n.Value
}

func (d decoder) boolean(n *yaml.Node, what string) bool {
	n = deref(n)
	if n == nil || isNull(n) {
		return false
	}
	var b bool
	if n.Kind != yaml.ScalarNode || n.Decode(&b) != nil {
		d.fail(n, "%s must be true or false", what)
	}
	return b
}

func (d decoder) seq(n *yaml.Node, what string) []*yaml.Node {
	n = deref(n)
	if n == nil || isNull(n) {
		return nil
	}
	if n.Kind != yaml.SequenceNode {
		d.fail(n, "%s must be a list", what)
		return nil
	}
	return n.Content
}

func (d decoder) strs(n *yaml.Node, what string) []string {
	var out []string
	for i, c := range d.seq(n, what) {
		out = append(out, d.item(c, what, i, false))
	}
	return out
}

// enumStrs reads an enum's items (strs, and a bool is refused too); field names it in a message.
func (d decoder) enumStrs(n *yaml.Node, field string) []string {
	what := enumWhat(field)
	var out []string
	for i, c := range d.seq(n, what) {
		out = append(out, d.item(c, what, i, true))
	}
	return out
}

// maxEnumFieldEcho caps a field name echoed in an enum message.
const maxEnumFieldEcho = 40

// enumWhat names a field's enum in a message; the field name is model text
// (a hostile one), so it goes through textsafe.Echo.
func enumWhat(field string) string {
	return "the enum of " + textsafe.Echo(field, maxEnumFieldEcho)
}

// item reads item i of a list of strings. A null is never meant (it would
// read as an empty name), and for an enum, whose items are values, nor is a
// bool: both are model.bad_value with a hint to quote the text. A number
// keeps its text.
func (d decoder) item(c *yaml.Node, what string, i int, enum bool) string {
	t := deref(c)
	switch {
	case t == nil || isNull(t):
		d.failValue(c, what, i, "is null", "quote it to mean the text (\"null\")")
		return ""
	case enum && t.Kind == yaml.ScalarNode && t.Tag == "!!bool":
		if t.Style&yaml.TaggedStyle != 0 {
			// An explicit !!bool tag: quoting the text does not help.
			d.failValue(c, what, i, "is tagged !!bool ("+textsafe.Echo(t.Value, maxEnumFieldEcho)+")", "remove the !!bool tag; a quoted value is a string")
			return ""
		}
		d.failValue(c, what, i, "is a bool ("+t.Value+")", "quote it to mean the text (\""+t.Value+"\")")
		return ""
	}
	return d.str(c, what+" entries")
}

// failValue is a model.bad_value problem about item i of a list.
func (d decoder) failValue(n *yaml.Node, what string, i int, why, hint string) {
	if len(*d.probs) >= MaxProblems {
		*d.probs = append(*d.probs, contract.Problem{Code: CodeParseError, Severity: contract.SeverityError})
		return
	}
	line := 0
	if n != nil {
		line = n.Line
	}
	*d.probs = append(*d.probs, contract.Problem{
		Code: CodeBadValue, Severity: contract.SeverityError,
		Message: fmt.Sprintf("%s: item %d of %s %s; %s", d.file, i+1, what, why, hint), Location: d.at(line),
	})
}

// strMap reads a mapping of strings (meta.fields, meta.refs, meta.terms).
func (d decoder) strMap(n *yaml.Node, what string) map[string]string {
	vals := d.mapping(n, what)
	if len(vals) == 0 {
		return nil
	}
	out := make(map[string]string, len(vals))
	for k, v := range vals {
		out[k] = d.str(v, what+"."+k)
	}
	return out
}

// Encoding. Model files are built as yaml.Node trees so key order is fixed
// and meta maps keep file order; every string is tagged !!str so values such
// as "30.1", "true" or "~" are quoted and read back as strings.

const metaComment = "written by DomainForge; do not edit"

func strNode(v string) *yaml.Node {
	n := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: v}
	if needsDoubleQuotes(v) {
		n.Style = yaml.DoubleQuotedStyle
	}
	return n
}

// needsDoubleQuotes picks the escaped style for strings the default styles
// would mangle or another reader would misread:
//   - yes, no, on, off, y and n, which YAML 1.1 readers take as booleans;
//   - control characters other than newline (tab, carriage return), and the
//     Unicode line breaks U+0085, U+2028 and U+2029, which plain and block
//     scalars cannot carry faithfully;
//   - multi-line text whose first line starts with a space or tab, which a
//     literal block would read as indentation.
func needsDoubleQuotes(v string) bool {
	switch strings.ToLower(v) {
	case "y", "n", "yes", "no", "on", "off":
		return true
	}
	for _, r := range v {
		if quotedRune(r) {
			return true
		}
	}
	return strings.Contains(v, "\n") && (strings.HasPrefix(v, " ") || strings.HasPrefix(v, "\t"))
}

// quotedRune is a rune only a double-quoted scalar carries faithfully: a
// C0 control or DEL other than newline, a line break (model's
// LineBreakRune: NEL, U+2028, U+2029) or the byte order mark. Not every
// HiddenRune: C1 controls the encoder double-quotes by itself, and format
// characters (a zero-width joiner in an emoji) read back as written in
// any style, so quoting them would only rewrite files.
func quotedRune(r rune) bool {
	return r != '\n' && (r < 0x20 || r == 0x7f || LineBreakRune(r) || r == 0xfeff)
}

func mapNode() *yaml.Node { return &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"} }

func seqNode(flow bool) *yaml.Node {
	n := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
	if flow {
		n.Style = yaml.FlowStyle
	}
	return n
}

func put(m *yaml.Node, key string, v *yaml.Node) { m.Content = append(m.Content, strNode(key), v) }

// putStr adds key: v unless v is empty.
func putStr(m *yaml.Node, key, v string) {
	if v != "" {
		put(m, key, strNode(v))
	}
}

// putTrue adds key: true when b is set.
// putStrMap writes a mapping of strings, keys sorted, when it has any.
func putStrMap(m *yaml.Node, key string, vs map[string]string) {
	if len(vs) == 0 {
		return
	}
	keys := make([]string, 0, len(vs))
	for k := range vs {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	n := mapNode()
	for _, k := range keys {
		put(n, k, strNode(vs[k]))
	}
	put(m, key, n)
}

func putTrue(m *yaml.Node, key string, b bool) {
	if b {
		put(m, key, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: "true"})
	}
}

// putStrs adds a list of strings unless it is empty.
func putStrs(m *yaml.Node, key string, vs []string, flow bool) {
	if len(vs) == 0 {
		return
	}
	s := seqNode(flow)
	for _, v := range vs {
		s.Content = append(s.Content, strNode(v))
	}
	put(m, key, s)
}

// orderedMap is a string map that keeps insertion order and ignores repeats.
type orderedMap struct {
	keys []string
	vals map[string]string
}

func (o *orderedMap) set(k, v string) {
	if o.vals == nil {
		o.vals = map[string]string{}
	}
	if _, ok := o.vals[k]; !ok {
		o.keys = append(o.keys, k)
	}
	o.vals[k] = v
}

func (o *orderedMap) node() *yaml.Node {
	m := mapNode()
	for _, k := range o.keys {
		put(m, k, strNode(o.vals[k]))
	}
	return m
}

func (o *orderedMap) asMap() map[string]string {
	if len(o.keys) == 0 {
		return nil
	}
	return o.vals
}

// putMeta appends the meta: section, marked with its comment.
func putMeta(m, meta *yaml.Node) {
	k := strNode("meta")
	k.LineComment = "# " + metaComment
	m.Content = append(m.Content, k, meta)
}

// encode writes a node as a YAML document with two-space indentation. A
// large block mapping is encoded in parts (encodeChunked): the YAML
// encoder keeps every event of a document until it is done, several
// hundred bytes per scalar, so one object file with thousands of rule
// cases would hold hundreds of megabytes at once.
func encode(n *yaml.Node) ([]byte, error) {
	return encodeChunked(n, chunkNodes)
}

// encodeChunked is encode, splitting collections of more than limit nodes.
func encodeChunked(n *yaml.Node, limit int) ([]byte, error) {
	if n.Kind == yaml.MappingNode {
		ch := &chunker{sizes: map[*yaml.Node]int{}, limit: limit}
		if ch.size(n) > limit && ch.descends(n) && commentsSplit(n) {
			if out, ok := ch.encode(n); ok {
				return out, nil
			}
		}
	}
	return encodeWhole(n)
}

func encodeWhole(n *yaml.Node) ([]byte, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(n); err != nil {
		return nil, fmt.Errorf("encode yaml: %w", err)
	}
	if err := enc.Close(); err != nil {
		return nil, fmt.Errorf("encode yaml: %w", err)
	}
	return buf.Bytes(), nil
}

// chunkNodes is the most nodes encode hands the YAML encoder at once
// (where the structure allows splitting).
const chunkNodes = 4096

// chunker encodes a block mapping in parts with the bytes one encode of the
// whole would give. Each part (a mapping pair or a sequence item) is
// encoded inside copies of its ancestors that hold only it, so the encoder
// sees the same nesting; then the lines the ancestors contribute, already
// written by an earlier part, are cut. In block style each ancestor key
// whose value is a collection is exactly one line ("rules:", or "- tests:"
// when it is the first key of a sequence item), and a later key of a
// sequence item gets its "- " replaced by spaces. Only plain block
// collections without comments are split; anything unexpected falls back
// to one encode.
type chunker struct {
	out     bytes.Buffer
	sizes   map[*yaml.Node]int
	limit   int
	parts   int // encodes made, for tests
	maxPart int // the most nodes one part held, for tests
	path    []step
	bad     bool
}

// step is one ancestor of a part: a mapping and the key the part is under,
// or a sequence (key nil) the part is an item of.
type step struct {
	parent, key *yaml.Node
}

func (c *chunker) size(n *yaml.Node) int {
	if s, ok := c.sizes[n]; ok {
		return s
	}
	s := 1
	for _, k := range n.Content {
		s += c.size(k)
	}
	c.sizes[n] = s
	return s
}

// descends reports whether n is a collection the chunker may split.
func (c *chunker) descends(n *yaml.Node) bool {
	if (n.Kind != yaml.MappingNode && n.Kind != yaml.SequenceNode) || len(n.Content) == 0 ||
		n.Style&yaml.FlowStyle != 0 || n.Anchor != "" || hasComment(n) {
		return false
	}
	if n.Kind == yaml.MappingNode {
		for i := 0; i < len(n.Content); i += 2 {
			if k := n.Content[i]; k.HeadComment != "" || k.FootComment != "" {
				return false
			}
		}
	}
	return true
}

// throughKey reports whether the chunker may descend into the value under
// k: the encoder writes k as one plain line, not a complex ("? ") key, and
// with no comment.
func throughKey(k *yaml.Node) bool {
	return k.Kind == yaml.ScalarNode && k.Style == 0 && !hasComment(k) && len(k.Value) <= 64 &&
		!strings.ContainsAny(k.Value, "\n:#'\"")
}

// commentsSplit reports whether n's comments survive encoding in parts:
// the only comment allowed is a line comment on a key whose value is a
// non-empty block collection (meta: # written by DomainForge…), which
// stays on the key's line. Any other (on a scalar, a flow or empty
// collection, a head or foot comment) may move or gain blank lines
// between parts, so n is encoded whole.
func commentsSplit(n *yaml.Node) bool {
	if n.HeadComment != "" || n.FootComment != "" || n.LineComment != "" {
		return false
	}
	for i, k := range n.Content {
		if n.Kind == yaml.MappingNode && i%2 == 0 {
			v := n.Content[i+1]
			if k.HeadComment != "" || k.FootComment != "" || len(k.Content) > 0 {
				return false
			}
			if k.LineComment != "" && ((v.Kind != yaml.MappingNode && v.Kind != yaml.SequenceNode) ||
				len(v.Content) == 0 || v.Style&yaml.FlowStyle != 0) {
				return false
			}
			continue
		}
		if !commentsSplit(k) {
			return false
		}
	}
	return true
}

func hasComment(n *yaml.Node) bool {
	return n.HeadComment != "" || n.LineComment != "" || n.FootComment != ""
}

func (c *chunker) encode(root *yaml.Node) ([]byte, bool) {
	c.container(root, 0, false)
	if c.bad {
		return nil, false
	}
	return c.out.Bytes(), true
}

// container writes the parts of n, a mapping or a sequence whose ancestors
// are c.path. skip is how many ancestor lines its first part must cut,
// and dedash whether the first line it writes is a later key of a sequence
// item (its "- " becomes spaces).
func (c *chunker) container(n *yaml.Node, skip int, dedash bool) {
	keys := 0 // every ancestor key is one line, written by the first part
	for _, s := range c.path {
		if s.key != nil {
			keys++
		}
	}
	inItem := n.Kind == yaml.MappingNode && len(c.path) > 0 && c.path[len(c.path)-1].key == nil
	stride := 1
	if n.Kind == yaml.MappingNode {
		stride = 2
	}
	for i := 0; i < len(n.Content) && !c.bad; i += stride {
		s, d := skip, dedash
		if i > 0 {
			s, d = keys, n.Kind == yaml.MappingNode && inItem
		}
		child := n.Content[i+stride-1]
		var key *yaml.Node
		if stride == 2 {
			key = n.Content[i]
		}
		// Descend into a large block collection: a mapping's value, or a
		// sequence's mapping item (not a sequence in a sequence).
		if c.size(child) > c.limit && c.descends(child) &&
			(child.Kind == yaml.MappingNode || key != nil) && (key == nil || throughKey(key)) {
			c.path = append(c.path, step{parent: n, key: key})
			c.container(child, s, d)
			c.path = c.path[:len(c.path)-1]
			continue
		}
		c.part(n, key, child, s, d)
	}
}

// part encodes one pair (key set) or item of n inside its ancestors and
// writes it, less the skip lines already written.
func (c *chunker) part(n, key, child *yaml.Node, skip int, dedash bool) {
	cur := shallow(n)
	if key != nil {
		cur.Content = []*yaml.Node{key, child}
	} else {
		cur.Content = []*yaml.Node{child}
	}
	for i := len(c.path) - 1; i >= 0; i-- {
		s := c.path[i]
		w := shallow(s.parent)
		if s.key != nil {
			w.Content = []*yaml.Node{s.key, cur}
		} else {
			w.Content = []*yaml.Node{cur}
		}
		cur = w
	}
	c.parts++
	c.maxPart = max(c.maxPart, c.size(child))
	data, err := encodeWhole(cur)
	if err != nil {
		c.bad = true
		return
	}
	for range skip {
		i := bytes.IndexByte(data, '\n')
		if i < 0 {
			c.bad = true
			return
		}
		data = data[i+1:]
	}
	if dedash {
		ind := len(data) - len(bytes.TrimLeft(data, " "))
		if !bytes.HasPrefix(data[ind:], []byte("- ")) {
			c.bad = true
			return
		}
		data[ind] = ' '
	}
	c.out.Write(data)
}

// shallow copies a collection node without its content.
func shallow(n *yaml.Node) *yaml.Node {
	w := *n
	w.Content = nil
	return &w
}

// number reads an optional number (a field bound); absent and null are nil.
func (d decoder) number(n *yaml.Node, what string) *float64 {
	n = deref(n)
	if n == nil || isNull(n) {
		return nil
	}
	var f float64
	if n.Kind != yaml.ScalarNode || (n.Tag != "!!int" && n.Tag != "!!float") || n.Decode(&f) != nil || math.IsInf(f, 0) || math.IsNaN(f) {
		d.fail(n, "%s must be a number", what)
		return nil
	}
	return &f
}

// count reads an optional non-negative integer (a length bound).
func (d decoder) count(n *yaml.Node, what string) *int {
	n = deref(n)
	if n == nil || isNull(n) {
		return nil
	}
	var v int
	if n.Kind != yaml.ScalarNode || n.Tag != "!!int" || n.Decode(&v) != nil || v < 0 {
		d.fail(n, "%s must be a whole number, 0 or more", what)
		return nil
	}
	return &v
}
