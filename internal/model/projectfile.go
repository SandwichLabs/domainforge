package model

import (
	"fmt"

	"go.yaml.in/yaml/v3"
)

// domainforge.yaml is shared with the tool config layer (internal/config):
// only its project: and meta: keys are model data. renderProjectFile edits
// those two in the file's yaml.Node tree and leaves every other key and
// comment where it is. When project: and meta: already hold what p says, the
// file is returned unchanged, byte for byte; a re-encode would normalise
// indentation and drop blank lines.

// renderProjectFile returns domainforge.yaml as it should be for p, given
// its current bytes (nil when it does not exist).
func renderProjectFile(current []byte, p *Project) ([]byte, error) {
	p.URI = ProjectURI(p)
	want := []kv{
		{"name", p.Name}, {"namespace", p.Namespace}, {"schemaorg_version", p.SchemaorgVersion},
	}
	var doc yaml.Node
	if len(current) > 0 {
		if err := yaml.Unmarshal(current, &doc); err != nil {
			return nil, fmt.Errorf("read %s: %w", ProjectFile, err)
		}
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 {
		doc = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{mapNode()}}
		current = nil
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%s: the top level must be a mapping", ProjectFile)
	}
	projIdx := keyIndex(root, "project")
	metaIdx := keyIndex(root, "meta")
	if current != nil && projIdx >= 0 && metaIdx >= 0 &&
		scalarsEqual(root.Content[projIdx+1], want) &&
		scalarsEqual(root.Content[metaIdx+1], []kv{{"uri", p.URI}}) {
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
	return encode(&doc)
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
