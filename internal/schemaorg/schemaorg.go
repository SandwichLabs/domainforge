// Package schemaorg parses a schema.org release (the JSON-LD "current" file)
// into a flat vocabulary that tools/dbbuild loads into the schema database.
//
// It is plain Go with no platform dependencies.
package schemaorg

import (
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
)

// Term kinds.
const (
	KindType        = "type"
	KindProperty    = "property"
	KindEnumeration = "enumeration" // a type whose instances are a fixed set of members
	KindMember      = "member"      // one value of an enumeration
	KindDataType    = "datatype"
)

// Licence and attribution for the vocabulary, which the database must carry
// (https://schema.org/docs/terms.html).
const (
	Licence     = "CC-BY-SA-3.0"
	Attribution = "Contains the schema.org vocabulary (https://schema.org), " +
		"licensed under the Creative Commons Attribution-ShareAlike 3.0 licence " +
		"(https://creativecommons.org/licenses/by-sa/3.0/)."
)

// Term is one schema.org type, property, enumeration member or data type.
type Term struct {
	ID      string // "schema:Order"
	Kind    string
	Label   string
	Comment string // plain text: HTML and wiki links removed
	// Section is "core" or the extension it belongs to: "pending",
	// "health-lifesci", "auto", "bib", "meta".
	Section      string
	Parents      []string // subClassOf, subPropertyOf, or a member's enumeration
	Domain       []string // properties: types that may have this property
	Range        []string // properties: types its values may take
	SupersededBy string
}

// Vocab is a parsed release, terms sorted by ID.
type Vocab struct {
	Terms []Term
}

type node struct {
	ID           string     `json:"@id"`
	Type         oneOrMany  `json:"@type"`
	Label        langString `json:"rdfs:label"`
	Comment      langString `json:"rdfs:comment"`
	SubClassOf   refs       `json:"rdfs:subClassOf"`
	SubPropOf    refs       `json:"rdfs:subPropertyOf"`
	Domain       refs       `json:"schema:domainIncludes"`
	Range        refs       `json:"schema:rangeIncludes"`
	IsPartOf     refs       `json:"schema:isPartOf"`
	SupersededBy refs       `json:"schema:supersededBy"`
}

// Parse reads a schema.org JSON-LD release. Nodes outside the schema:
// namespace (external superclasses such as bibo: or fibo: terms) are dropped,
// and so are references to them.
func Parse(r io.Reader) (*Vocab, error) {
	var doc struct {
		Graph []node `json:"@graph"`
	}
	if err := json.NewDecoder(r).Decode(&doc); err != nil {
		return nil, fmt.Errorf("decode schema.org JSON-LD: %w", err)
	}
	nodes := map[string]node{}
	for _, n := range doc.Graph {
		if strings.HasPrefix(n.ID, "schema:") && n.Label != "" {
			nodes[n.ID] = n
		}
	}
	if len(nodes) == 0 {
		return nil, fmt.Errorf("decode schema.org JSON-LD: no schema: terms in @graph")
	}

	c := classifier{nodes: nodes, enum: map[string]bool{}}
	keep := func(ids []string) []string {
		out := []string{}
		for _, id := range ids {
			if _, ok := nodes[id]; ok {
				out = append(out, id)
			}
		}
		slices.Sort(out)
		return slices.Compact(out)
	}

	v := &Vocab{}
	for _, n := range nodes {
		t := Term{
			ID:      n.ID,
			Label:   string(n.Label),
			Comment: CleanComment(string(n.Comment)),
			Section: section(n.IsPartOf),
			Domain:  keep(n.Domain),
			Range:   keep(n.Range),
		}
		if len(n.SupersededBy) > 0 {
			t.SupersededBy = n.SupersededBy[0]
		}
		var parents []string
		t.Kind, parents = c.kind(n)
		t.Parents = keep(parents)
		v.Terms = append(v.Terms, t)
	}
	slices.SortFunc(v.Terms, func(a, b Term) int { return strings.Compare(a.ID, b.ID) })
	return v, nil
}

// classifier assigns term kinds, caching which classes are enumerations.
type classifier struct {
	nodes map[string]node
	enum  map[string]bool
}

// kind returns a node's kind and its raw parent references.
func (c classifier) kind(n node) (string, []string) {
	switch {
	case slices.Contains(n.Type, "schema:DataType") || n.ID == "schema:DataType":
		return KindDataType, n.SubClassOf
	case slices.Contains(n.Type, "rdf:Property"):
		return KindProperty, n.SubPropOf
	case slices.Contains(n.Type, "rdfs:Class"):
		if n.ID != "schema:Enumeration" && c.isEnum(n.ID, map[string]bool{}) {
			return KindEnumeration, n.SubClassOf
		}
		return KindType, n.SubClassOf
	default:
		// An instance: its @type is the enumeration it belongs to.
		return KindMember, n.Type
	}
}

// isEnum reports whether a class descends from schema:Enumeration.
func (c classifier) isEnum(id string, seen map[string]bool) bool {
	if v, ok := c.enum[id]; ok {
		return v
	}
	if id == "schema:Enumeration" {
		return true
	}
	if seen[id] {
		return false
	}
	seen[id] = true
	found := false
	for _, p := range c.nodes[id].SubClassOf {
		if c.isEnum(p, seen) {
			found = true
			break
		}
	}
	c.enum[id] = found
	return found
}

func section(parts []string) string {
	for _, p := range parts {
		host := strings.TrimPrefix(p, "https://")
		if name, ok := strings.CutSuffix(host, ".schema.org"); ok {
			return name
		}
	}
	return "core"
}

var (
	wikiLink = regexp.MustCompile(`\[\[([^\]]+)\]\]`)
	mdLink   = regexp.MustCompile(`\[([^\]]+)\]\([^)]*\)`)
	htmlTag  = regexp.MustCompile(`<[^>]*>`)
	spaces   = regexp.MustCompile(`[ \t]+`)
	blank    = regexp.MustCompile(`\n\s*\n+`)
)

// CleanComment turns a schema.org comment into plain text: [[Term]] links
// become the term name, Markdown and HTML links keep their text, tags and
// entities go, and whitespace collapses.
func CleanComment(s string) string {
	s = strings.ReplaceAll(s, `\n`, "\n")
	s = wikiLink.ReplaceAllString(s, "$1")
	s = strings.ReplaceAll(s, "[[", "") // unclosed links in the source, e.g. "[[value]"
	s = mdLink.ReplaceAllString(s, "$1")
	s = strings.NewReplacer("<br/>", "\n", "<br />", "\n", "<br>", "\n").Replace(s)
	s = htmlTag.ReplaceAllString(s, "")
	s = strings.NewReplacer("&amp;", "&", "&lt;", "<", "&gt;", ">", "&quot;", `"`, "&#39;", "'", "&nbsp;", " ").Replace(s)
	s = spaces.ReplaceAllString(s, " ")
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimSpace(l)
	}
	s = blank.ReplaceAllString(strings.Join(lines, "\n"), "\n\n")
	return strings.TrimSpace(s)
}

// oneOrMany decodes a JSON string or array of strings.
type oneOrMany []string

func (o *oneOrMany) UnmarshalJSON(b []byte) error {
	var one string
	if err := json.Unmarshal(b, &one); err == nil {
		*o = []string{one}
		return nil
	}
	var many []string
	if err := json.Unmarshal(b, &many); err != nil {
		return fmt.Errorf("want string or array of strings: %w", err)
	}
	*o = many
	return nil
}

// refs decodes {"@id": x}, a list of them, or a bare string.
type refs []string

func (r *refs) UnmarshalJSON(b []byte) error {
	type ref struct {
		ID string `json:"@id"`
	}
	var one ref
	if err := json.Unmarshal(b, &one); err == nil && one.ID != "" {
		*r = []string{one.ID}
		return nil
	}
	var many []ref
	if err := json.Unmarshal(b, &many); err == nil {
		for _, m := range many {
			*r = append(*r, m.ID)
		}
		return nil
	}
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return fmt.Errorf("want @id reference: %w", err)
	}
	*r = []string{s}
	return nil
}

// langString decodes a plain string or {"@language": "en", "@value": x}.
type langString string

func (l *langString) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err == nil {
		*l = langString(s)
		return nil
	}
	var v struct {
		Value string `json:"@value"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return fmt.Errorf("want string or @value: %w", err)
	}
	*l = langString(v.Value)
	return nil
}
