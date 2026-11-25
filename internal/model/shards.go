package model

import (
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"

	"github.com/SandwichLabs/domainforge/internal/contract"
)

// Sharded glossary and requirements (docs/project-format.md): a kind kept
// in one file (the default) or, when domainforge.yaml declares it, in a
// directory of shards with the single file's shape. The layout is
// declared, never inferred: the other form is never read.

// Layout values.
const (
	LayoutFile = "file"
	LayoutDir  = "dir"

	GlossaryDir     = "glossary"
	RequirementsDir = "requirements"

	// MaxShards caps the shards of one directory.
	MaxShards = 1024
	// MaxShardName caps a shard's name (its file name before .yaml).
	MaxShardName = 64
	// DefaultShard is the shard a new element goes to when there is none.
	DefaultShard = "default"

	CodeLayoutBadName     = "model.layout_bad_name"
	CodeLayoutIgnored     = "model.layout_ignored"
	CodeShardDefault      = "model.shard_default"
	CodeDuplicateExternal = "req.duplicate_external_id"
	CodeReservedColon     = "term.reserved_colon"
)

// Layout is domainforge.yaml's layout: section.
type Layout struct {
	Glossary     string // file (or empty) | dir
	Requirements string
}

// GlossaryInDir reports the dir layout for terms.
func (p *Project) GlossaryInDir() bool { return p.Layout.Glossary == LayoutDir }

// RequirementsInDir reports the dir layout for requirements.
func (p *Project) RequirementsInDir() bool { return p.Layout.Requirements == LayoutDir }

// windowsDevice are Windows' device names (as bundle.ProjectName refuses
// them): a file con.yaml cannot be made or opened there, with any
// extension and in any case, so no shard has one of these names.
var windowsDevice = map[string]bool{"con": true, "prn": true, "aux": true, "nul": true,
	"com1": true, "com2": true, "com3": true, "com4": true, "com5": true, "com6": true, "com7": true, "com8": true, "com9": true,
	"lpt1": true, "lpt2": true, "lpt3": true, "lpt4": true, "lpt5": true, "lpt6": true, "lpt7": true, "lpt8": true, "lpt9": true}

// IsShardName reports whether s names a shard: lower-case ASCII letters,
// digits and hyphens, starting with a letter or digit, at most 64 bytes,
// and not a Windows device name (con, nul, com1, ...).
func IsShardName(s string) bool {
	if s == "" || len(s) > MaxShardName || windowsDevice[strings.ToLower(s)] {
		return false
	}
	for i := range len(s) {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9':
		case c == '-' && i > 0:
		default:
			return false
		}
	}
	return true
}

// ShardFile is the path of a shard of a kind's directory.
func ShardFile(dir, shard string) string { return dir + "/" + shard + ".yaml" }

// TermFile is the file a term is written to.
func TermFile(p *Project, t *Term) string {
	if p != nil && p.GlossaryInDir() {
		return ShardFile(GlossaryDir, termShard(p, t))
	}
	return GlossaryFile
}

// RequirementFile is the file a requirement is written to.
func RequirementFile(p *Project, q *Requirement) string {
	if p != nil && p.RequirementsInDir() {
		return ShardFile(RequirementsDir, reqShard(p, q))
	}
	return RequirementsFile
}

func termShard(p *Project, t *Term) string {
	if t.Shard != "" {
		return t.Shard
	}
	return FallbackShard(p.GlossaryShards)
}

func reqShard(p *Project, q *Requirement) string {
	if q.Shard != "" {
		return q.Shard
	}
	return FallbackShard(p.RequirementsShards)
}

// FallbackShard is where a new element with no shard named goes: the
// first shard by name, else DefaultShard.
func FallbackShard(shards []string) string {
	if len(shards) == 0 {
		return DefaultShard
	}
	return slices.Min(shards)
}

// AddShard records a shard name (kept sorted, once).
func AddShard(shards []string, name string) []string {
	if name == "" || slices.Contains(shards, name) {
		return shards
	}
	shards = append(shards, name)
	slices.Sort(shards)
	return shards
}

// decodeLayout reads domainforge.yaml's layout: section.
func decodeLayout(d decoder, n *yaml.Node) Layout {
	v := d.mapping(n, "layout", "glossary", "requirements")
	l := Layout{Glossary: d.str(v["glossary"], "layout.glossary"), Requirements: d.str(v["requirements"], "layout.requirements")}
	for _, kv := range []struct {
		key string
		val *string
	}{{"glossary", &l.Glossary}, {"requirements", &l.Requirements}} {
		switch *kv.val {
		case "", LayoutFile:
			*kv.val = ""
		case LayoutDir:
		default:
			d.fail(v[kv.key], "layout.%s must be dir or file", kv.key)
			*kv.val = ""
		}
	}
	return l
}

// decodeSourcesSection reads domainforge.yaml's sources: section.
func decodeSourcesSection(d decoder, n *yaml.Node) string {
	v := d.mapping(n, "sources", "base")
	return d.str(v["base"], "sources.base")
}

// SourceBaseFault says what is wrong with a sources.base, or "": a path
// relative to the project directory made of .. segments then a clean
// path, "." (or empty) for the project directory itself.
func SourceBaseFault(base string) string {
	if base == "" || base == "." {
		return ""
	}
	if len(base) > MaxPath {
		return fmt.Sprintf("sources.base is %d bytes long; the limit is %d", len(base), MaxPath)
	}
	rest := base
	for {
		switch {
		case rest == "..":
			return ""
		case strings.HasPrefix(rest, "../"):
			rest = rest[3:]
			continue
		}
		break
	}
	if !CleanRelPath(rest, false).OK() {
		return fmt.Sprintf("sources.base %q is not a relative path of .. segments then names (no leading /, backslash, empty or . segment, or .. after a name)", ClipAt(base, 64))
	}
	return ""
}

// ExternalIDFault says what keeps s from being an external ID, or "".
func ExternalIDFault(s string) string {
	switch {
	case s == "":
		return ""
	case len(s) > MaxNameLen:
		return fmt.Sprintf("is %d bytes long; an external ID has at most %d", len(s), MaxNameLen)
	case !utf8.ValidString(s):
		return "is not UTF-8"
	case strings.ContainsFunc(s, HiddenRune):
		return "holds a control, line break or format character"
	case strings.TrimSpace(s) != s:
		return "has white space at an end"
	case strings.HasPrefix(s, "-"):
		return "starts with - (it would read as a flag)"
	case IsRequirementID(strings.ToUpper(s)):
		return "has the shape of a REQ-nnn ID"
	case IsRuleID(strings.ToUpper(s)):
		return "has the shape of a rule ID (R-nnn)"
	case strings.HasPrefix(strings.ToLower(s), "df:"):
		return "starts with df:, the shape of a meta URI"
	}
	if i := strings.IndexByte(s, ':'); i > 0 && IsIdentifier(s[:i]) && IsRequirementID(strings.ToUpper(s[i+1:])) {
		return "has the shape of an imported requirement (Import:REQ-nnn)"
	}
	return ""
}

// shardDir lists a kind's directory: its shards in name order. Other
// .yaml/.yml files are layout_bad_name errors (not read), anything else a
// layout_ignored note. A directory or shard that is a symbolic link, and
// more than MaxShards shards, stop the load.
func (l *loader) shardDir(dir string) ([]string, error) {
	if info, err := Lstat(l.fsys, dir); err == nil && info.Mode()&fs.ModeSymlink != 0 {
		l.probs = append(l.probs, contract.Problem{Code: CodeInvalid, Severity: contract.SeverityError, Location: dir,
			Message: dir + " is a symbolic link; DomainForge never reads or writes a shard directory through a link"})
		return nil, nil
	}
	entries, err := fs.ReadDir(l.fsys, dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, unreadable(dir, err)
	}
	var shards []string
	for _, e := range entries {
		name := e.Name()
		file := dir + "/" + name
		base, isYAML := strings.CutSuffix(name, ".yaml")
		lower := strings.ToLower(name)
		switch {
		case !e.IsDir() && isYAML && IsShardName(base):
			if e.Type()&fs.ModeSymlink != 0 {
				l.probs = append(l.probs, contract.Problem{Code: CodeInvalid, Severity: contract.SeverityError, Location: file,
					Message: file + " is a symbolic link; DomainForge never reads or writes a shard through a link"})
				continue
			}
			shards = append(shards, base)
		case !e.IsDir() && !strings.HasPrefix(name, ".") && (strings.HasSuffix(lower, ".yaml") || strings.HasSuffix(lower, ".yml")):
			l.notes = append(l.notes, contract.Problem{Code: CodeLayoutBadName, Severity: contract.SeverityError, Location: file,
				Message: file + " is not read: a shard's name is lower-case letters, digits and hyphens (at most 64) then .yaml; rename it"})
		default:
			l.notes = append(l.notes, contract.Problem{Code: CodeLayoutIgnored, Severity: contract.SeverityInfo, Location: file,
				Message: file + " is not read: only shard files (" + dir + "/<name>.yaml) are"})
		}
	}
	if len(shards) > MaxShards {
		l.probs = append(l.probs, contract.Problem{Code: CodeTooLarge, Severity: contract.SeverityError, Location: dir,
			Message: fmt.Sprintf("%s holds %d shards; the limit is %d", dir, len(shards), MaxShards)})
		return nil, nil
	}
	slices.Sort(shards)
	return shards, nil
}

// glossaryShards reads glossary/: every shard's terms in name order, with
// meta.terms merged across shards (a term moved by hand keeps its URI).
func (l *loader) glossaryShards(p *Project) ([]*Term, error) {
	shards, err := l.shardDir(GlossaryDir)
	if err != nil || shards == nil {
		return nil, err
	}
	p.GlossaryShards = shards
	var terms []*Term
	merged := map[string]string{}
	for _, s := range shards {
		file := ShardFile(GlossaryDir, s)
		root, _, err := l.read(file)
		if err != nil {
			return nil, err
		}
		got, uris := decodeGlossaryFile(l.dec(file), root)
		for k, v := range uris {
			if _, ok := merged[k]; !ok {
				merged[k] = v
			}
		}
		for _, t := range got {
			t.Shard = s
		}
		terms = append(terms, got...)
	}
	for _, t := range terms {
		if t.URI == "" {
			t.URI = merged[t.Name]
			t.ID = idOf(t.URI)
		}
	}
	return terms, nil
}

// requirementShards reads requirements/: every shard's requirements in
// name order.
func (l *loader) requirementShards(p *Project) ([]*Requirement, error) {
	shards, err := l.shardDir(RequirementsDir)
	if err != nil || shards == nil {
		return nil, err
	}
	p.RequirementsShards = shards
	var reqs []*Requirement
	for _, s := range shards {
		file := ShardFile(RequirementsDir, s)
		root, _, err := l.read(file)
		if err != nil {
			return nil, err
		}
		got := decodeRequirements(l.dec(file), root)
		for _, q := range got {
			q.Shard = s
		}
		reqs = append(reqs, got...)
	}
	return reqs, nil
}

// renderShards adds one file per shard of a dir-layout kind: every shard
// loaded (an empty one stays) and every shard an element names now.
func renderTermShards(p *Project, add func(file, from string, n *yaml.Node, verify func([]byte) string) error) error {
	byShard := map[string][]*Term{}
	shards := slices.Clone(p.GlossaryShards)
	for _, t := range p.Glossary {
		s := termShard(p, t)
		byShard[s] = append(byShard[s], t)
		shards = AddShard(shards, s)
	}
	for _, s := range shards {
		terms := byShard[s]
		file := ShardFile(GlossaryDir, s)
		if err := add(file, "", renderTerms(p, terms, file), verifyTerms(terms, s)); err != nil {
			return err
		}
	}
	return nil
}

func renderRequirementShards(p *Project, add func(file, from string, n *yaml.Node, verify func([]byte) string) error) error {
	byShard := map[string][]*Requirement{}
	shards := slices.Clone(p.RequirementsShards)
	for _, q := range p.Requirements {
		s := reqShard(p, q)
		byShard[s] = append(byShard[s], q)
		shards = AddShard(shards, s)
	}
	for _, s := range shards {
		reqs := byShard[s]
		file := ShardFile(RequirementsDir, s)
		if err := add(file, "", renderReqs(reqs, file), verifyReqs(reqs, s)); err != nil {
			return err
		}
	}
	return nil
}

// isShardPath reports a path that is a shard of either kind.
func isShardPath(name string) bool {
	dir, file := path.Split(name)
	base, ok := strings.CutSuffix(file, ".yaml")
	return ok && (dir == GlossaryDir+"/" || dir == RequirementsDir+"/") && IsShardName(base)
}

// checkRequirementsExtra reports duplicate external IDs (ignoring case)
// and terms named with a colon.
func (v *validator) checkExternalIDs() {
	seen := map[string]string{}
	for _, q := range v.p.Requirements {
		if q.ExternalID == "" || ExternalIDFault(q.ExternalID) != "" {
			continue
		}
		k := FoldExternalID(q.ExternalID)
		if first, ok := seen[k]; ok {
			v.add(CodeDuplicateExternal, contract.SeverityError, location(orFile(q.Pos, RequirementFile(v.p, q)), q.ID), "",
				"%s has the external ID %s, which %s has too (external IDs are compared ignoring case)", q.ID, q.ExternalID, first)
			continue
		}
		seen[k] = q.ID
	}
	for _, t := range v.p.Glossary {
		switch {
		case colonTermIsImport(v.p, t.Name):
			v.add(CodeReservedColon, contract.SeverityError, location(orFile(t.Pos, TermFile(v.p, t)), t.Name), "",
				"the term %q holds a colon after the name of an import, so it reads as that import's term; rename it", t.Name)
		case strings.Contains(t.Name, ":"):
			v.add(CodeReservedColon, contract.SeverityWarning, location(orFile(t.Pos, TermFile(v.p, t)), t.Name), "",
				"the term %q holds a colon, which imports use as their qualifier (Import:Term); it is an error once the part before it names an import", t.Name)
		}
	}
}

// FoldExternalID is how external IDs are compared: strings.ToLower, as
// the spec says (not Unicode case folding: "ſ1" is not "s1").
func FoldExternalID(s string) string { return strings.ToLower(s) }

// ExternalIDOwner returns the requirement with external ID id (ignoring
// case), other than except, or nil.
func ExternalIDOwner(p *Project, id string, except *Requirement) *Requirement {
	for _, q := range p.Requirements {
		if q != except && q.ExternalID != "" && FoldExternalID(q.ExternalID) == FoldExternalID(id) {
			return q
		}
	}
	return nil
}

// ProjectShards lists a dir-layout kind's shards: those loaded and those
// its elements name now, sorted.
func ProjectShards(p *Project, dir string) []string {
	if dir == GlossaryDir {
		out := slices.Clone(p.GlossaryShards)
		for _, t := range p.Glossary {
			out = AddShard(out, termShard(p, t))
		}
		return out
	}
	out := slices.Clone(p.RequirementsShards)
	for _, q := range p.Requirements {
		out = AddShard(out, reqShard(p, q))
	}
	return out
}

// RequirementsWhere names where the requirements are kept, for messages:
// requirements.yaml, or requirements/ in the dir layout.
func RequirementsWhere(p *Project) string {
	if p != nil && p.RequirementsInDir() {
		return RequirementsDir + "/"
	}
	return RequirementsFile
}

// readDocShards reads a document's informational shards: a mapping of
// glossary and requirements to lists of shard names. Anything else is a
// fault (apply refuses it, model.bad_value), never a parse error.
func readDocShards(n *yaml.Node) (*DocShards, string) {
	n = deref(n)
	if n.Kind != yaml.MappingNode {
		return nil, "shards must be a mapping of glossary and requirements to lists of shard names"
	}
	out := &DocShards{}
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := deref(n.Content[i]), deref(n.Content[i+1])
		var dst *[]string
		switch k.Value {
		case "glossary":
			dst = &out.Glossary
		case "requirements":
			dst = &out.Requirements
		default:
			return nil, fmt.Sprintf("shards has an unknown key %q (expected glossary or requirements)", ClipAt(k.Value, 64))
		}
		if isNull(v) {
			continue
		}
		if v.Kind != yaml.SequenceNode {
			return nil, "shards." + k.Value + " must be a list of shard names"
		}
		for _, item := range v.Content {
			item = deref(item)
			if item.Kind != yaml.ScalarNode || !IsShardName(item.Value) {
				return nil, fmt.Sprintf("shards.%s holds %q, which is not a shard name", k.Value, ClipAt(item.Value, 64))
			}
			*dst = append(*dst, item.Value)
		}
	}
	return out, ""
}
