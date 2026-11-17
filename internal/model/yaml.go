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
)

// Problem codes raised while reading files.
const (
	CodeParseError      = "model.parse_error"
	CodeProjectNotFound = "project.not_found"
)

// decoder reads one file's yaml.Node tree strictly: unknown keys, duplicate
// keys and wrong shapes are problems at file:line, never panics. A strict
// reader matters because Save rewrites the file: a key it did not understand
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
	for _, c := range d.seq(n, what) {
		out = append(out, d.str(c, what+" entries"))
	}
	return out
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
		switch {
		case r == '\n':
		case r < 0x20, r == 0x7f, r == 0x85, r == 0x2028, r == 0x2029, r == 0xfeff:
			return true
		}
	}
	return strings.Contains(v, "\n") && (strings.HasPrefix(v, " ") || strings.HasPrefix(v, "\t"))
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

// encode writes a node as a YAML document with two-space indentation.
func encode(n *yaml.Node) ([]byte, error) {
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
