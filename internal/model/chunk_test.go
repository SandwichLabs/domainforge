package model

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"
)

// assertChunksAlike checks that encoding n in parts, at several limits,
// gives the bytes of one encode, and that it was split at the smallest.
func assertChunksAlike(t *testing.T, name string, n *yaml.Node) int {
	t.Helper()
	whole, err := encodeWhole(n)
	require.NoError(t, err)
	for _, limit := range []int{1, 2, 3, 7, 40, 1000} {
		got, err := encodeChunked(n, limit)
		require.NoError(t, err)
		assert.Equal(t, string(whole), string(got), "%s at limit %d", name, limit)
	}
	ch := &chunker{sizes: map[*yaml.Node]int{}, limit: 1}
	_, ok := ch.encode(n)
	assert.True(t, ok, "%s was not split", name)
	return ch.parts
}

// Every file of the example and the spec, and a rendered object with every
// kind of payload value, encode the same in parts as whole.
func TestEncodeChunked_SameBytesAsOneEncode(t *testing.T) {
	for _, dir := range []string{filepath.Join("..", "..", "examples", "checkout"), filepath.Join("..", "..", "spec")} {
		require.NoError(t, fs.WalkDir(os.DirFS(dir), ".", func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(p, ".yaml") || p == "model.yaml" {
				return err
			}
			data, err := os.ReadFile(filepath.Join(dir, p))
			require.NoError(t, err)
			var doc yaml.Node
			require.NoError(t, yaml.Unmarshal(data, &doc))
			if len(doc.Content) == 1 && doc.Content[0].Kind == yaml.MappingNode {
				assertChunksAlike(t, p, doc.Content[0])
			}
			return nil
		}))
	}

	p := casesProject(3, 4)
	o := p.Contexts[0].Objects[0]
	o.Fields = append(o.Fields, &Field{Name: "note", Type: "string", Description: "a long description: with a colon, # a hash and 'quotes' that runs past eighty columns, so the encoder might fold it"})
	payloads := []map[string]any{
		{"s": "multi\nline\ntext", "q": "it's \"quoted\"", "colon": "a: b", "empty": "", "yes": "yes", "num": "42"},
		{"list": []any{}, "map": map[string]any{}, "nested": []any{map[string]any{"a": int64(1), "b": []any{"x", "y"}}, []any{int64(1), int64(2)}}},
		{"flow": map[string]any{"amount": 10.5, "currency": "EUR"}, "deep": map[string]any{"a": map[string]any{"b": map[string]any{"c": nil, "d": true}}}},
		{"long key with spaces that is quite long indeed, longer than sixty-four characters": int64(1), "key: colon": "v"},
		{"items": []any{map[string]any{"price": map[string]any{"amount": int64(10), "currency": "EUR"}, "quantity": int64(2), "sku": "A-1", "tags": []any{"a", "b"}}}},
	}
	for i, r := range o.Rules {
		r.Message = fmt.Sprintf("rule %d says: %q", i, "x")
		for j, tc := range r.Tests {
			tc.Payload = payloads[(i+j)%len(payloads)]
		}
	}
	r := &Rule{ID: "R-099", Expression: "true"} // no tests
	o.Rules = append(o.Rules, r)
	require.NoError(t, AssignIDs(p, testIDs()))
	RefreshURIs(p)
	n := renderObject(p, Resolve(p), p.Contexts[0], o)
	// Split down to the scalars inside each payload: far more parts than
	// the file's top-level keys.
	assert.Greater(t, assertChunksAlike(t, "a rendered object", n), 50)
}

// One rule with thousands of cases: no part handed to the encoder holds
// more than the limit, and the bytes are those of one encode.
func TestEncodeChunked_OneHugeRuleStaysWithinTheLimit(t *testing.T) {
	p := casesProject(1, 3000)
	for j, tc := range p.Contexts[0].Objects[0].Rules[0].Tests {
		tc.Payload = map[string]any{"n": int64(j), "line": map[string]any{"sku": fmt.Sprintf("A-%d", j), "tags": []any{"a", "b"}}}
	}
	require.NoError(t, AssignIDs(p, testIDs()))
	RefreshURIs(p)
	n := renderObject(p, Resolve(p), p.Contexts[0], p.Contexts[0].Objects[0])
	whole, err := encodeWhole(n)
	require.NoError(t, err)
	ch := &chunker{sizes: map[*yaml.Node]int{}, limit: chunkNodes}
	require.Greater(t, ch.size(n), 10*chunkNodes)
	got, ok := ch.encode(n)
	require.True(t, ok)
	assert.Equal(t, string(whole), string(got))
	assert.LessOrEqual(t, ch.maxPart, chunkNodes)
}

// An export document (EncodeDocument) of a large project is split too,
// with the same bytes.
func TestEncodeChunked_ExportDocument(t *testing.T) {
	p, _ := loadExample(t)
	big := casesProject(5, 300)
	p.Contexts = append(p.Contexts, big.Contexts...)
	require.NoError(t, AssignIDs(p, testIDs()))
	RefreshURIs(p)
	data, err := EncodeDocument(Export(p))
	require.NoError(t, err)
	var doc yaml.Node
	require.NoError(t, yaml.Unmarshal(data, &doc))
	whole, err := encodeWhole(doc.Content[0])
	require.NoError(t, err)
	assert.Equal(t, string(whole), string(data))
	assertChunksAlike(t, "an export", doc.Content[0])
}

// Comments that could move between parts make encode fall back to one
// encode: on a key whose value is flow style or empty, on a scalar, head
// and foot comments.
func TestEncodeChunked_CommentsFallBackToOneEncode(t *testing.T) {
	key := func(name, line, head, foot string) *yaml.Node {
		k := strNode(name)
		k.LineComment, k.HeadComment, k.FootComment = line, head, foot
		return k
	}
	seq := func(flow bool, items ...string) *yaml.Node {
		s := seqNode(flow)
		for _, it := range items {
			s.Content = append(s.Content, strNode(it))
		}
		return s
	}
	block := func() *yaml.Node { return seq(false, "x", "y", "z") }
	commented := strNode("v")
	commented.LineComment = "# on a scalar"
	footed := seq(false, "x", "y")
	footed.Content[1].FootComment = "# foot of an item"
	inputs := map[string][]*yaml.Node{
		"line comment, flow value":  {key("a", "# c", "", ""), seq(true, "1", "2"), strNode("b"), block()},
		"line comment, empty value": {key("a", "# c", "", ""), mapNode(), strNode("b"), block()},
		"line comment, empty seq":   {key("a", "# c", "", ""), seq(true), strNode("b"), block()},
		"line comment, scalar":      {key("a", "# c", "", ""), strNode("v"), strNode("b"), block()},
		"scalar value comment":      {strNode("a"), commented, strNode("b"), block()},
		"head comment on a key":     {strNode("a"), block(), key("b", "", "# head", ""), block()},
		"foot comment on a key":     {key("a", "", "", "# foot"), block(), strNode("b"), block()},
		"foot comment in a list":    {strNode("a"), footed, strNode("b"), block()},
	}
	for name, content := range inputs {
		m := mapNode()
		m.Content = content
		assert.False(t, commentsSplit(m), name)
		whole, err := encodeWhole(m)
		require.NoError(t, err)
		got, err := encodeChunked(m, 1)
		require.NoError(t, err)
		assert.Equal(t, string(whole), string(got), name)
	}
	// The meta: line comment, on a non-empty block mapping, still splits.
	m := mapNode()
	meta := mapNode()
	put(meta, "uri", strNode("df://x#y"))
	m.Content = []*yaml.Node{strNode("a"), block(), key("meta", "# written by DomainForge", "", ""), meta}
	assert.True(t, commentsSplit(m))
}
