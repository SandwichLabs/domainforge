package model

import (
	"bytes"
	"strconv"

	"go.yaml.in/yaml/v3"

	"github.com/SandwichLabs/domainforge/internal/contract"
)

// domainforge.yaml is shared with the tool config layer (internal/config):
// only its project:, meta: and gen: keys are model data. renderProjectFile
// edits project:, meta: and each gen: target's enabled (gen enable|disable)
// in the file's yaml.Node tree and leaves every other key and comment where
// it is. When they already hold what p says, the file is returned
// unchanged, byte for byte; a re-encode would normalise indentation and
// drop blank lines.

// renderProjectFile returns domainforge.yaml as it should be for p, given
// its current bytes (nil when it does not exist). A current file that is
// not one YAML mapping is a model.parse_error.
func renderProjectFile(current []byte, p *Project) ([]byte, error) {
	p.URI = ProjectURI(p)
	p.Pos = Pos{File: ProjectFile}
	want := []kv{
		{"name", p.Name}, {"namespace", p.Namespace}, {"schemaorg_version", p.SchemaorgVersion},
	}
	doc, err := parseProjectFile(current)
	if err != nil {
		return nil, err
	}
	var keep []byte
	if len(doc.Content) == 0 {
		// Empty, or comments only (yaml.v3 drops those): keep the text
		// above a new mapping.
		if len(bytes.TrimSpace(current)) > 0 {
			keep = append(bytes.TrimRight(current, "\n"), '\n')
		}
		doc.Content = []*yaml.Node{mapNode()}
		current = nil
	}
	root := doc.Content[0]
	projIdx := keyIndex(root, "project")
	metaIdx := keyIndex(root, "meta")
	if current != nil && projIdx >= 0 && metaIdx >= 0 &&
		scalarsEqual(root.Content[projIdx+1], want) &&
		scalarsEqual(root.Content[metaIdx+1], []kv{{"uri", p.URI}}) && genEnabledEqual(root, p.Gen) {
		return current, nil
	}

	if projIdx < 0 {
		root.Content = append([]*yaml.Node{strNode("project"), mapNode()}, root.Content...)
		projIdx = 0
		if metaIdx >= 0 {
			metaIdx += 2
		}
	}
	proj := ensureMapping(root, projIdx)
	for _, w := range want {
		setScalar(proj, w.key, w.val)
	}
	if metaIdx < 0 {
		at := projIdx + 2 // right after project:, as the spec shows
		k := strNode("meta")
		k.LineComment = "# " + metaComment
		root.Content = append(root.Content[:at], append([]*yaml.Node{k, mapNode()}, root.Content[at:]...)...)
		metaIdx = at
	}
	setScalar(ensureMapping(root, metaIdx), "uri", p.URI)
	syncGenEnabled(root, p.Gen)
	out, err := encode(doc)
	if err != nil {
		return nil, err
	}
	return append(keep, out...), nil
}

// parseProjectFile reads domainforge.yaml as a single document whose top
// level is a mapping. It returns a document node (possibly with no content,
// for an empty or comment-only file); anything else is a *contract.Error.
func parseProjectFile(data []byte) (*yaml.Node, error) {
	var probs []contract.Problem
	d := decoder{file: ProjectFile, probs: &probs}
	root := d.parse(data)
	if root != nil && root.Kind != yaml.MappingNode {
		d.fail(root, "the top level must be a mapping")
	}
	if len(probs) > 0 {
		return nil, &contract.Error{Exit: contract.ExitInvalid, Problems: probs}
	}
	var doc yaml.Node
	if len(data) > 0 {
		if err := yaml.Unmarshal(data, &doc); err != nil {
			return nil, &contract.Error{Exit: contract.ExitInvalid, Err: err, Problems: []contract.Problem{{
				Code: CodeParseError, Severity: contract.SeverityError, Location: ProjectFile, Message: err.Error(),
			}}}
		}
	}
	if doc.Kind != yaml.DocumentNode {
		doc = yaml.Node{Kind: yaml.DocumentNode}
	}
	return &doc, nil
}

type kv struct{ key, val string }

func keyIndex(m *yaml.Node, key string) int {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return i
		}
	}
	return -1
}

// scalarsEqual reports whether mapping m holds exactly the non-empty pairs
// in want.
func scalarsEqual(m *yaml.Node, want []kv) bool {
	if m.Kind != yaml.MappingNode {
		return false
	}
	n := 0
	for _, w := range want {
		i := keyIndex(m, w.key)
		if w.val == "" {
			if i >= 0 {
				return false
			}
			continue
		}
		if i < 0 || m.Content[i+1].Kind != yaml.ScalarNode || m.Content[i+1].Value != w.val {
			return false
		}
		n++
	}
	return len(m.Content) == 2*n
}

// ensureMapping makes the value of the key at index i a mapping and returns
// it.
func ensureMapping(m *yaml.Node, i int) *yaml.Node {
	v := m.Content[i+1]
	if v.Kind != yaml.MappingNode {
		v = mapNode()
		m.Content[i+1] = v
	}
	return v
}

// setScalar sets key to val in mapping m, keeping the key's comments; an
// empty val removes the key.
func setScalar(m *yaml.Node, key, val string) {
	i := keyIndex(m, key)
	switch {
	case val == "" && i >= 0:
		m.Content = append(m.Content[:i], m.Content[i+2:]...)
	case val == "":
	case i >= 0:
		v := m.Content[i+1]
		if v.Kind == yaml.ScalarNode && v.Value == val {
			return
		}
		n := strNode(val)
		n.LineComment, n.HeadComment, n.FootComment = v.LineComment, v.HeadComment, v.FootComment
		m.Content[i+1] = n
	default:
		put(m, key, strNode(val))
	}
}

// genEnabledEqual reports whether every gen: target whose enabled p sets
// (gen enable|disable; nil leaves the file as it is) says so in the file.
func genEnabledEqual(root *yaml.Node, targets []*GenTarget) bool {
	for _, t := range targets {
		if t.Enabled == nil {
			continue
		}
		v := genEnabledNode(root, t.Name)
		if v == nil {
			return false
		}
		var b bool
		if v.Kind != yaml.ScalarNode || v.Decode(&b) != nil || b != *t.Enabled {
			return false
		}
	}
	return true
}

// genEnabledNode is gen.<name>.enabled's value node in the file, or nil.
func genEnabledNode(root *yaml.Node, name string) *yaml.Node {
	gi := keyIndex(root, "gen")
	if gi < 0 || root.Content[gi+1].Kind != yaml.MappingNode {
		return nil
	}
	g := root.Content[gi+1]
	ti := keyIndex(g, name)
	if ti < 0 || g.Content[ti+1].Kind != yaml.MappingNode {
		return nil
	}
	t := g.Content[ti+1]
	if ei := keyIndex(t, "enabled"); ei >= 0 {
		return t.Content[ei+1]
	}
	return nil
}

// syncGenEnabled writes each gen: target's enabled that p sets, adding
// gen: (at the end) and the target's entry when missing, and keeping the
// comments on what it replaces.
func syncGenEnabled(root *yaml.Node, targets []*GenTarget) {
	for _, t := range targets {
		if t.Enabled == nil {
			continue
		}
		gi := keyIndex(root, "gen")
		if gi < 0 {
			root.Content = append(root.Content, strNode("gen"), mapNode())
			gi = len(root.Content) - 2
		}
		g := ensureMapping(root, gi)
		ti := keyIndex(g, t.Name)
		if ti < 0 {
			g.Content = append(g.Content, strNode(t.Name), mapNode())
			ti = len(g.Content) - 2
		}
		tm := ensureMapping(g, ti)
		n := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: strconv.FormatBool(*t.Enabled)}
		if ei := keyIndex(tm, "enabled"); ei >= 0 {
			v := tm.Content[ei+1]
			n.LineComment, n.HeadComment, n.FootComment = v.LineComment, v.HeadComment, v.FootComment
			tm.Content[ei+1] = n
			continue
		}
		tm.Content = append([]*yaml.Node{strNode("enabled"), n}, tm.Content...)
	}
}

// StripModelSections returns domainforge.yaml without its model sections
// (project:, meta: and gen:), for project delete: rest is nil when nothing
// else is in it (the whole file goes), else the file re-encoded with only
// the other keys and their comments.
func StripModelSections(current []byte) (rest []byte, err error) {
	doc, err := parseProjectFile(current)
	if err != nil {
		return nil, err
	}
	if len(doc.Content) == 0 {
		return nil, nil
	}
	root := doc.Content[0]
	var kept []*yaml.Node
	for i := 0; i+1 < len(root.Content); i += 2 {
		k := root.Content[i]
		if k.Value == "project" || k.Value == "meta" || k.Value == "gen" {
			continue
		}
		kept = append(kept, k, root.Content[i+1])
	}
	if len(kept) == 0 {
		return nil, nil
	}
	root.Content = kept
	return encode(doc)
}

// GenSection is domainforge.yaml's gen: section alone, as a file of its
// own (nil when there is none): what project duplicate seeds the copy's
// domainforge.yaml with (SeedProjectFile).
func GenSection(current []byte) ([]byte, error) {
	doc, err := parseProjectFile(current)
	if err != nil || len(doc.Content) == 0 {
		return nil, err
	}
	root := doc.Content[0]
	i := keyIndex(root, "gen")
	if i < 0 {
		return nil, nil
	}
	root.Content = []*yaml.Node{root.Content[i], root.Content[i+1]}
	return encode(doc)
}

// SeedProjectFile makes Plan render domainforge.yaml on seed when the
// directory has none: a new project that keeps another's settings (gen:),
// in the same plan, so a dry run shows them.
func (p *Project) SeedProjectFile(seed []byte) { p.seed = seed }
