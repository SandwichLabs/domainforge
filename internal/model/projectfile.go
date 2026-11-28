package model

import (
	"bytes"
	"maps"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/SandwichLabs/domainforge/internal/contract"
)

// domainforge.yaml is shared with the tool config layer (internal/config):
// only its project:, meta: and gen: keys are model data. renderProjectFile
// edits project:, meta: and each gen: target's enabled (gen
// enable|disable), output and settings (gen set|unset) in the file's
// yaml.Node tree and leaves every other key and comment where it is. When they already hold what p says, the file is returned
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
		scalarsEqual(root.Content[metaIdx+1], []kv{{"uri", p.URI}}) && genEqual(root, p.Gen) && importsEqual(root, p.Imports) {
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
	syncGen(root, p.Gen)
	syncImports(root, p.Imports)
	if lost := danglingAlias(doc); lost != "" {
		return nil, contract.Fail(contract.ExitConflict, CodeConflict,
			"this change would remove the YAML anchor &"+lost+" that another key of "+ProjectFile+" refers to; nothing was written",
			"edit "+ProjectFile+" by hand: give each key its own value")
	}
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
		return nil, contract.Problems(contract.ExitInvalid, probs)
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
		if carry := removePair(m, i, ""); carry != "" {
			m.FootComment = joinComments(m.FootComment, carry)
		}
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

// genEqual reports whether every gen: target in p says in the file what
// p says: its enabled (when p sets it; nil leaves the file as it is), its
// output and its settings, compared as the model reads them.
func genEqual(root *yaml.Node, targets []*GenTarget) bool {
	file := fileGen(root)
	for _, t := range targets {
		if !genTargetEqual(t, file[t.Name]) {
			return false
		}
	}
	return true
}

func genTargetEqual(t, f *GenTarget) bool {
	if f == nil {
		f = &GenTarget{}
	}
	if t.Enabled != nil && (f.Enabled == nil || *f.Enabled != *t.Enabled) {
		return false
	}
	if t.Enabled == nil && f.Enabled != nil && t.PruneEnabled {
		return false
	}
	return t.Output == f.Output && maps.Equal(t.Settings, f.Settings)
}

// fileGen reads the file's gen: section as Load does, by target name; a
// section that does not read is empty (Load refuses it anyway).
func fileGen(root *yaml.Node) map[string]*GenTarget {
	out := map[string]*GenTarget{}
	gi := keyIndex(root, "gen")
	if gi < 0 {
		return out
	}
	var probs []contract.Problem
	d := decoder{file: ProjectFile, probs: &probs}
	for _, t := range decodeGen(d, root.Content[gi+1]) {
		out[t.Name] = t
	}
	if len(probs) > 0 {
		return map[string]*GenTarget{}
	}
	return out
}

// syncGen writes what p says of each gen: target (genEqual) into the
// file's nodes: enabled (gen enable|disable), output and settings (gen
// set|unset). Only what differs is touched: other keys keep their place
// and comments, a new key goes at the end of its mapping. A settings:
// mapping left empty goes, and so do a target entry and gen: that this
// change empties.
func syncGen(root *yaml.Node, targets []*GenTarget) {
	file := fileGen(root)
	for _, t := range targets {
		f := file[t.Name]
		if genTargetEqual(t, f) {
			continue
		}
		if f == nil {
			f = &GenTarget{}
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
		removed, carry := syncGenTarget(tm, t, f)
		if removed && len(tm.Content) == 0 {
			// The entry, then gen:, go with their comments: carried to a
			// neighbouring key.
			carry = removePair(g, ti, carry)
			if len(g.Content) == 0 {
				carry = removePair(root, gi, carry)
			}
		}
		if carry != "" {
			// Nothing left to carry them to below: the end of the file.
			if n := len(root.Content); n > 0 {
				k := root.Content[n-2]
				k.FootComment = joinComments(k.FootComment, carry)
			} else {
				root.FootComment = joinComments(root.FootComment, carry)
			}
		}
	}
}

// syncGenTarget writes what t says into its entry's mapping tm, where the
// file says f: enabled, output and settings, only what differs. It reports
// whether it removed anything, and the comments of what it removed that
// found no neighbour (removePair).
func syncGenTarget(tm *yaml.Node, t, f *GenTarget) (removed bool, carry string) {
	if t.Enabled != nil && (f.Enabled == nil || *f.Enabled != *t.Enabled) {
		n := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: strconv.FormatBool(*t.Enabled)}
		if ei := keyIndex(tm, "enabled"); ei >= 0 {
			keepComments(n, tm.Content[ei+1])
			tm.Content[ei+1] = n
		} else {
			tm.Content = append([]*yaml.Node{strNode("enabled"), n}, tm.Content...)
		}
	}
	if ei := keyIndex(tm, "enabled"); t.Enabled == nil && t.PruneEnabled && ei >= 0 {
		carry, removed = removePair(tm, ei, ""), true
	}
	if oi := keyIndex(tm, "output"); t.Output != f.Output && t.Output == "" && oi >= 0 {
		carry, removed = removePair(tm, oi, ""), true
	} else if t.Output != f.Output && t.Output != "" {
		setScalar(tm, "output", t.Output)
	}
	if !maps.Equal(t.Settings, f.Settings) {
		rm, c := syncSettings(tm, t.Settings, t.BoolKeys)
		removed, carry = removed || rm, joinComments(carry, c)
	}
	return removed, carry
}

// removePair removes the key at index i of mapping m and its value,
// carrying every comment on them and under them (with carry, comments of
// nodes removed below) to a neighbour: the next key's head comment, else
// the previous key's foot comment, so the file's other comments (one
// above the key, one at the end of the file) survive. When m has no other
// key it returns them, for the caller to carry on (with m's own removal).
func removePair(m *yaml.Node, i int, carry string) string {
	k, v := m.Content[i], m.Content[i+1]
	cs := joinComments(k.HeadComment, k.LineComment, v.HeadComment, v.LineComment)
	for _, c := range v.Content {
		cs = joinComments(cs, subtreeComments(c))
	}
	cs = joinComments(cs, carry, v.FootComment, k.FootComment)
	m.Content = append(m.Content[:i], m.Content[i+2:]...)
	switch {
	case cs == "":
	case i < len(m.Content):
		next := m.Content[i]
		next.HeadComment = joinComments(cs, next.HeadComment)
	case i >= 2:
		prev := m.Content[i-2]
		prev.FootComment = joinComments(prev.FootComment, cs)
	default:
		return cs
	}
	return ""
}

// subtreeComments are the comments of n and of every node under it, in
// document order.
func subtreeComments(n *yaml.Node) string {
	cs := joinComments(n.HeadComment, n.LineComment)
	for _, c := range n.Content {
		cs = joinComments(cs, subtreeComments(c))
	}
	return joinComments(cs, n.FootComment)
}

// joinComments joins comment texts, one per line, leaving out empty ones.
func joinComments(cs ...string) string {
	var out []string
	for _, c := range cs {
		if c != "" {
			out = append(out, c)
		}
	}
	return strings.Join(out, "\n")
}

// syncSettings makes a target's settings: mapping hold want, changing
// only the keys that differ, a yes/no (bools) written as a YAML boolean;
// it reports whether it removed anything, and the comments of what it
// removed that found no neighbour to go to (removePair).
func syncSettings(tm *yaml.Node, want map[string]string, bools []string) (bool, string) {
	si := keyIndex(tm, "settings")
	if si < 0 {
		if len(want) == 0 {
			return false, ""
		}
		tm.Content = append(tm.Content, strNode("settings"), mapNode())
		si = len(tm.Content) - 2
	}
	sm := ensureMapping(tm, si)
	removed, carry := false, ""
	for i := 0; i+1 < len(sm.Content); {
		k := sm.Content[i].Value
		v, ok := want[k]
		switch {
		case !ok:
			carry = joinComments(carry, removePair(sm, i, ""))
			removed = true
			continue
		case !scalarIs(sm.Content[i+1], v):
			n := settingNode(v, slices.Contains(bools, k))
			keepComments(n, sm.Content[i+1])
			sm.Content[i+1] = n
		}
		i += 2
	}
	for _, k := range slices.Sorted(maps.Keys(want)) {
		if keyIndex(sm, k) < 0 {
			put(sm, k, settingNode(want[k], slices.Contains(bools, k)))
		}
	}
	if len(sm.Content) == 0 {
		carry = removePair(tm, si, carry)
		removed = true
	}
	return removed, carry
}

// settingNode is a setting's value as written: true and false as YAML
// booleans for a yes/no setting (bool; as enabled is), anything else a
// string, quoted when YAML would read it as something else (free text
// "true" stays a string).
func settingNode(v string, isBool bool) *yaml.Node {
	if isBool && (v == "true" || v == "false") {
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: v}
	}
	return strNode(v)
}

// danglingAlias is the name of an anchor some alias in doc refers to but
// doc no longer holds (its node was replaced or removed), or "".
func danglingAlias(doc *yaml.Node) string {
	held := map[*yaml.Node]bool{}
	var aliases []*yaml.Node
	var walk func(n *yaml.Node)
	walk = func(n *yaml.Node) {
		held[n] = true
		if n.Kind == yaml.AliasNode {
			aliases = append(aliases, n)
		}
		for _, c := range n.Content {
			walk(c)
		}
	}
	walk(doc)
	for _, a := range aliases {
		if a.Alias != nil && !held[a.Alias] {
			return a.Value
		}
	}
	return ""
}

// scalarIs reports whether n reads as the string v, as the model reads a
// setting (an alias followed, null as empty).
func scalarIs(n *yaml.Node, v string) bool {
	n = deref(n)
	switch {
	case n == nil || isNull(n):
		return v == ""
	case n.Kind != yaml.ScalarNode:
		return false
	}
	return n.Value == v
}

func keepComments(n, was *yaml.Node) {
	n.LineComment, n.HeadComment, n.FootComment = was.LineComment, was.HeadComment, was.FootComment
}

// StripModelSections returns domainforge.yaml without its model sections
// (project:, meta:, gen:, layout: and sources:), for project delete: rest is nil when nothing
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
		if k.Value == "project" || k.Value == "meta" || k.Value == "gen" || k.Value == "layout" || k.Value == "sources" || k.Value == "imports" {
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

// GenSection is domainforge.yaml's model settings other than project:
// and meta: (gen:, layout:, sources:) alone, as a file of its
// own (nil when there is none): what project duplicate seeds the copy's
// domainforge.yaml with (SeedProjectFile).
func GenSection(current []byte) ([]byte, error) {
	doc, err := parseProjectFile(current)
	if err != nil || len(doc.Content) == 0 {
		return nil, err
	}
	root := doc.Content[0]
	var keep []*yaml.Node
	for _, k := range []string{"gen", "layout", "sources", "imports"} {
		if i := keyIndex(root, k); i >= 0 {
			keep = append(keep, root.Content[i], root.Content[i+1])
		}
	}
	if keep == nil {
		return nil, nil
	}
	root.Content = keep
	return encode(doc)
}

// SeedProjectFile makes Plan render domainforge.yaml on seed when the
// directory has none: a new project that keeps another's settings (gen:),
// in the same plan, so a dry run shows them.
func (p *Project) SeedProjectFile(seed []byte) { p.seed = seed }

// importsEqual reports whether the file's imports: says what imports do.
func importsEqual(root *yaml.Node, imports []*Import) bool {
	i := keyIndex(root, "imports")
	if i < 0 {
		return len(imports) == 0
	}
	n := deref(root.Content[i+1])
	if n.Kind != yaml.SequenceNode || len(n.Content) != len(imports) {
		return false
	}
	for j, e := range n.Content {
		if !scalarsEqual(deref(e), importKVs(imports[j])) {
			return false
		}
	}
	return true
}

// importKVs are an entry's keys in order, an empty pin left out.
func importKVs(i *Import) []kv {
	out := []kv{{"name", i.Name}, {"path", i.Path}, {"namespace", i.Namespace}}
	if i.Pin != "" {
		out = append(out, kv{"pin", i.Pin})
	}
	return out
}

// syncImports writes imports: (right after meta:, when new), or removes it
// when there are none.
func syncImports(root *yaml.Node, imports []*Import) {
	if importsEqual(root, imports) {
		return
	}
	i := keyIndex(root, "imports")
	if len(imports) == 0 {
		if i >= 0 {
			_ = removePair(root, i, "")
		}
		return
	}
	seq := seqNode(false)
	for _, imp := range imports {
		m := mapNode()
		for _, x := range importKVs(imp) {
			putStr(m, x.key, x.val)
		}
		seq.Content = append(seq.Content, m)
	}
	if i >= 0 {
		root.Content[i+1] = seq
		return
	}
	at := len(root.Content)
	if mi := keyIndex(root, "meta"); mi >= 0 {
		at = mi + 2
	}
	root.Content = append(root.Content[:at], append([]*yaml.Node{strNode("imports"), seq}, root.Content[at:]...)...)
}
