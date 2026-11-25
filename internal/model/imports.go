package model

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path"
	"slices"
	"sort"
	"strings"
	"sync"

	"go.yaml.in/yaml/v3"

	"github.com/SandwichLabs/domainforge/internal/contract"
)

// Federation (docs/project-format.md, Federation: imports): a project
// names another project's terms, value objects, objects held by ref and
// requirements, qualified by an import's name (RLTO:Leasing.Money). The
// imported project is loaded beside this one (Import.Project), never merged
// into it, so nothing here can write it.

// Problem codes of imports.
const (
	CodeImportNotAllowed    = "import.not_allowed"
	CodeImportNotFound      = "import.not_found"
	CodeImportUnreadable    = "import.unreadable"
	CodeImportNamespace     = "import.namespace_mismatch"
	CodeImportSelf          = "import.self"
	CodeImportDuplicate     = "import.duplicate"
	CodeImportTooLarge      = "import.too_large"
	CodeImportUnknown       = "import.unknown"
	CodeImportNotImportable = "import.not_importable"
	CodeImportBroken        = "import.broken"
	CodeImportTransitive    = "import.transitive"
	CodeImportChanged       = "import.changed"
	CodeImportUnavailable   = "import.unavailable"
	CodeImportReadOnly      = "import.read_only"
)

// MaxImports caps a project's imports.
const MaxImports = 64

// reservedImportNames may not name an import, in any case: reference
// prefixes on the command line (rule:, flow:, machine:, df://), a schema
// mapping's schema:, the element kinds and URL schemes.
var reservedImportNames = []string{
	"df", "rule", "flow", "machine", "schema", "term", "req", "object", "context",
	"import", "http", "https", "urn", "file",
}

// IsReservedImportName reports whether name may not name an import.
func IsReservedImportName(name string) bool {
	return slices.Contains(reservedImportNames, strings.ToLower(name))
}

// Import is one entry of domainforge.yaml's imports:. Name, Path,
// Namespace and Pin are the file's; the rest is set by whoever loads the
// imports (core) and is never written.
type Import struct {
	Name      string
	Path      string
	Namespace string
	Pin       string
	Pos       Pos

	// Project is the imported model, resolved on its own; nil when it is
	// not loaded (not tried, or Problem says why).
	Project *Project
	// Fingerprint is the imported model's (ImportFingerprint), when loaded.
	Fingerprint string
	// Problem says why the import is not loaded (an error, or the
	// import.unavailable warning); nil when it is loaded or was not tried.
	Problem *contract.Problem
	// Tried is set once a load was attempted.
	Tried bool

	// ReadFiles and ReadBytes are what loading it read (core's caps count
	// them across one operation's loads).
	ReadFiles int
	ReadBytes int64

	// cache holds the imported model's resolution, once SetProject made
	// it; copies of the entry share it.
	cache *importCache
}

type importCache struct {
	once sync.Once
	res  *Resolution
}

// SetProject records the loaded model (nil: not loaded) with a fresh
// resolution cache. Call it before the entry is shared.
func (i *Import) SetProject(p *Project) {
	i.Project, i.cache = p, nil
	if p != nil {
		i.cache = &importCache{}
	}
}

// Loaded reports whether the import's model is there.
func (i *Import) Loaded() bool { return i != nil && i.Project != nil }

// Changed reports a pin the loaded model no longer has.
func (i *Import) Changed() bool {
	return i.Loaded() && i.Pin != "" && i.Fingerprint != "" && i.Pin != i.Fingerprint
}

// resolution is the imported model's own resolution, built once (the
// imported project never changes while it is loaded).
func (i *Import) resolution() *Resolution {
	c := i.cache
	if c == nil {
		return Resolve(i.Project) // set without SetProject: not cached
	}
	c.once.Do(func() { c.res = Resolve(i.Project) })
	return c.res
}

// cloneImport copies an entry and keeps its loaded model (read-only, so
// sharing it is safe).
func cloneImport(i *Import) *Import {
	return &Import{Name: i.Name, Path: i.Path, Namespace: i.Namespace, Pin: i.Pin, Pos: i.Pos,
		Project: i.Project, Fingerprint: i.Fingerprint, Problem: i.Problem, Tried: i.Tried,
		ReadFiles: i.ReadFiles, ReadBytes: i.ReadBytes, cache: i.cache}
}

// ImportNamed returns the import called name exactly, or nil.
func (p *Project) ImportNamed(name string) *Import {
	for _, i := range p.Imports {
		if i.Name == name {
			return i
		}
	}
	return nil
}

// importFold returns the import whose name matches name ignoring case.
func (p *Project) importFold(name string) *Import {
	for _, i := range p.Imports {
		if strings.EqualFold(i.Name, name) {
			return i
		}
	}
	return nil
}

// SplitImport splits a qualified name, Import:rest. ok is false when name
// has no colon, the part before it is not an identifier or the rest is
// empty.
func SplitImport(name string) (imp, rest string, ok bool) {
	imp, rest, ok = strings.Cut(name, ":")
	if !ok || !IsIdentifier(imp) || rest == "" {
		return "", "", false
	}
	return imp, rest, true
}

// IsImportRequirement reports an imported requirement link, Import:REQ-nnn.
func IsImportRequirement(id string) bool {
	_, rest, ok := SplitImport(id)
	return ok && IsRequirementID(rest)
}

// ImportPathFault says what is wrong with an import's path, or "": a path
// relative to the project directory, with / separators, of zero or more ..
// segments then names, clean otherwise, and a name Windows can open too
// (no colon, no device name, no trailing dot or space).
func ImportPathFault(p string) string {
	if p == "" || p == "." {
		return "the path is empty; give the imported project's directory, relative to this one (../other)"
	}
	if len(p) > MaxPath {
		return fmt.Sprintf("the path is %d bytes long; the limit is %d", len(p), MaxPath)
	}
	if strings.Contains(p, ":") {
		return fmt.Sprintf("the path %q holds a colon (a drive or stream on Windows)", clipAt(p, 64))
	}
	rest := p
	for rest == ".." || strings.HasPrefix(rest, "../") {
		if rest == ".." {
			rest = ""
			break
		}
		rest = rest[3:]
	}
	if rest == "" {
		return ""
	}
	if !CleanRelPath(rest, false).OK() || strings.ContainsFunc(rest, HiddenRune) {
		return fmt.Sprintf("the path %q is not relative: .. segments then names (no leading /, backslash, empty or . segment, or .. after a name)", clipAt(p, 64))
	}
	for _, seg := range strings.Split(rest, "/") {
		base, _, _ := strings.Cut(strings.ToLower(seg), ".")
		switch {
		case windowsDevice[strings.TrimRight(base, " ")]:
			return fmt.Sprintf("the path %q names %s, a Windows device", clipAt(p, 64), seg)
		case strings.HasSuffix(seg, ".") || strings.HasSuffix(seg, " "):
			return fmt.Sprintf("the path %q has a name ending in a dot or space (%q), which Windows drops", clipAt(p, 64), seg)
		}
	}
	return ""
}

// IsPin reports a pin's shape: sha256: and 64 lower-case hex digits.
func IsPin(s string) bool {
	h, ok := strings.CutPrefix(s, "sha256:")
	if !ok || len(h) != 64 {
		return false
	}
	return !strings.ContainsFunc(h, func(r rune) bool { return (r < '0' || r > '9') && (r < 'a' || r > 'f') })
}

// decodeImports reads domainforge.yaml's imports: section.
func decodeImports(d decoder, n *yaml.Node) []*Import {
	var out []*Import
	for _, en := range d.seq(n, "imports") {
		v := d.mapping(en, "an import", "name", "path", "namespace", "pin")
		out = append(out, &Import{
			Name:      d.str(v["name"], "import name"),
			Path:      d.str(v["path"], "import path"),
			Namespace: d.str(v["namespace"], "import namespace"),
			Pin:       d.str(v["pin"], "import pin"),
			Pos:       Pos{File: d.file, Line: en.Line},
		})
	}
	return out
}

// importLoc is where an import's problems are located.
func importLoc(i *Import) string {
	return location(orFile(i.Pos, ProjectFile), "import "+Clip(i.Name))
}

// ImportLocation is where an import's problems are located (core's load
// problems use it too).
func ImportLocation(i *Import) string { return importLoc(i) }

// imports checks each entry's shape (structural: a write refuses it).
func (b *blocker) imports(p *Project) {
	if len(p.Imports) > MaxImports {
		b.add(CodeTooLarge, location(orFile(p.Pos, ProjectFile), "imports"), "the project has %d imports; the limit is %d", len(p.Imports), MaxImports)
		return
	}
	names := map[string]string{}
	for _, i := range p.Imports {
		loc := importLoc(i)
		switch {
		case i.Name == "":
			b.add(CodeInvalidName, loc, "an import has no name")
		case len(i.Name) > MaxNameLen:
			b.add(CodeInvalidName, loc, "the import name %s is %d bytes long; a name has at most %d", Clip(i.Name), len(i.Name), MaxNameLen)
		case !IsIdentifier(i.Name):
			b.add(CodeInvalidName, loc, "the import name %q is not an identifier (an ASCII letter, then letters, digits or underscores)", Clip(i.Name))
		case IsReservedImportName(i.Name):
			b.add(CodeReservedName, loc, "%s cannot name an import: it is reserved (%s)", i.Name, strings.Join(reservedImportNames, ", "))
		case names[strings.ToLower(i.Name)] != "":
			b.dup(loc, "two imports are named %s and %s (names are compared ignoring case)", names[strings.ToLower(i.Name)], i.Name)
		default:
			names[strings.ToLower(i.Name)] = i.Name
		}
		if why := ImportPathFault(i.Path); why != "" {
			b.add(CodeInvalid, loc, "import %s: %s", Clip(i.Name), why)
		}
		switch {
		case i.Namespace == "":
			b.add(CodeInvalid, loc, "import %s has no namespace (the imported project's, e.g. com.example.other)", Clip(i.Name))
		case !IsNamespace(i.Namespace):
			b.add(CodeInvalid, loc, "import %s: the namespace %q must be reverse-DNS style, like com.example.other", Clip(i.Name), clipAt(i.Namespace, 64))
		}
		if i.Pin != "" && !IsPin(i.Pin) {
			b.add(CodeInvalid, loc, "import %s: the pin must be sha256: and 64 lower-case hex digits (domainforge import pin %s writes it)", Clip(i.Name), Clip(i.Name))
		}
	}
}

// ImportFingerprint is the fingerprint of a loaded project as an import
// (the spec's framing): SHA-256 over one line per input, sorted by name,
// name NUL hex(sha256(bytes)) LF, where the inputs are the model files
// read (but domainforge.yaml) and domainforge.yaml#model, the model
// sections of domainforge.yaml in a fixed rendering. The imported
// project's own imports, gen: and tool config are not in it.
func ImportFingerprint(p *Project) string {
	type in struct{ name, sum string }
	var ins []in
	for f, sum := range p.loaded {
		if f != ProjectFile {
			ins = append(ins, in{f, sum})
		}
	}
	var model strings.Builder
	for _, kv := range [][2]string{
		{"project.name", p.Name}, {"project.namespace", p.Namespace}, {"project.schemaorg_version", p.SchemaorgVersion},
		{"meta.uri", p.URI}, {"layout.glossary", p.Layout.Glossary}, {"layout.requirements", p.Layout.Requirements},
		{"sources.base", p.SourceBase},
	} {
		fmt.Fprintf(&model, "%s=%q\n", kv[0], kv[1])
	}
	ins = append(ins, in{ProjectFile + "#model", hashOf([]byte(model.String()))})
	sort.Slice(ins, func(a, b int) bool { return ins[a].name < ins[b].name })
	h := sha256.New()
	for _, x := range ins {
		h.Write([]byte(x.name + "\x00" + x.sum + "\n"))
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

// ImportsNamed lists the imports p's model names (field types, requirement
// links, meta.refs keys), each once, in p.Imports order: what an
// operation has to load.
func ImportsNamed(p *Project) []*Import {
	named := map[string]bool{}
	note := func(s string) {
		if imp, _, ok := SplitImport(s); ok {
			named[imp] = true
		}
	}
	for _, c := range p.Contexts {
		for _, o := range c.Objects {
			for _, f := range o.Fields {
				if t, err := ParseType(f.Type); err == nil && t.Import != "" {
					named[t.Import] = true
				}
			}
			for _, id := range objectRequirements(o) {
				note(id)
			}
			for k := range o.Refs {
				note(k)
			}
		}
		for _, f := range c.Flows {
			for _, id := range f.Requirements {
				note(id)
			}
		}
	}
	var out []*Import
	for _, i := range p.Imports {
		if named[i.Name] {
			out = append(out, i)
		}
	}
	return out
}

// QualifiedNames lists every import-qualified name p's model writes as a
// value (field types' targets and requirement links), each once: what an
// edit compares before and after to find the names it writes.
func QualifiedNames(p *Project) map[string]bool {
	out := map[string]bool{}
	for _, c := range p.Contexts {
		for _, o := range c.Objects {
			for _, f := range o.Fields {
				if t, err := ParseType(f.Type); err == nil && t.Import != "" {
					out[t.Target()] = true
				}
			}
			for _, id := range objectRequirements(o) {
				if _, _, ok := SplitImport(id); ok {
					out[id] = true
				}
			}
		}
		for _, f := range c.Flows {
			for _, id := range f.Requirements {
				if _, _, ok := SplitImport(id); ok {
					out[id] = true
				}
			}
		}
	}
	return out
}

// ImportedElementExists reports whether a qualified name (a type's target
// or a requirement link) names an element of its loaded import.
func ImportedElementExists(p *Project, name string) bool {
	impName, rest, ok := SplitImport(name)
	imp := p.ImportNamed(impName)
	if !ok || !imp.Loaded() {
		return false
	}
	if IsRequirementID(rest) {
		return imp.resolution().reqs[rest] != nil
	}
	return imp.resolution().lookupObject(nil, rest) != nil
}

// RebaseImportPath rewrites a source path of an imported element, relative
// to the import's source base, relative to this project's source base, or
// returns false when that needs a .. (it is then left out).
func RebaseImportPath(p *Project, imp *Import, src string) (string, bool) {
	root := strings.Repeat("/a", 2*MaxPath) // deeper than any .. a base or path may climb
	local := path.Join(root, p.SourceBase)
	base := path.Join(root, imp.Path, imp.Project.SourceBase, src)
	rel, ok := strings.CutPrefix(base, local+"/")
	if !ok || !CleanRelPath(rel, false).OK() {
		return "", false
	}
	return rel, true
}

// IsQualifiedImport reports a name of the Import:rest form.
func IsQualifiedImport(name string) bool {
	_, _, ok := SplitImport(name)
	return ok
}

// EmbeddedImports lists the imported objects p embeds, directly or through
// other imported objects (within their own project), each once, in model
// order: what generation inlines and expressions see.
func EmbeddedImports(p *Project, r *Resolution) []*Object {
	var out []*Object
	seen := map[*Object]bool{}
	var walk func(o *Object)
	walk = func(o *Object) {
		for _, f := range o.Fields {
			t, err := ParseType(f.Type)
			if err != nil || t.Primitive != "" || t.Ref || (r.ImportOf(o) != nil && t.Import != "") {
				continue
			}
			if r.ImportOf(o) == nil && t.Import == "" {
				continue
			}
			target := r.Object(o, t.Target())
			if r.ImportOf(o) == nil && target != nil && target.Kind != KindValueObject {
				continue // import.not_importable: only value objects are embedded from an import
			}
			if target != nil && !seen[target] && r.ImportOf(target) != nil {
				seen[target] = true
				out = append(out, target)
				walk(target)
			}
		}
	}
	for _, c := range p.Contexts {
		for _, o := range c.Objects {
			walk(o)
		}
	}
	return out
}

// ImportsKey is the imports' entries as one string, for comparing two
// versions of a project (the export does not see them).
func ImportsKey(p *Project) string {
	var b strings.Builder
	for _, i := range p.Imports {
		fmt.Fprintf(&b, "%q %q %q %q\n", i.Name, i.Path, i.Namespace, i.Pin)
	}
	return b.String()
}

// MisplacedImportNames lists the qualified names p writes where an
// import's elements may not stand (an entity's aggregate, a transition's
// event, a flow's objects and events, a relation's context), each once:
// what an edit refuses to write anew (import.not_importable).
func MisplacedImportNames(p *Project) map[string]bool {
	out := map[string]bool{}
	note := func(s string) {
		if IsQualifiedImport(s) {
			out[s] = true
		}
	}
	for _, c := range p.Contexts {
		for _, rel := range c.Relations {
			note(rel.To)
		}
		for _, o := range c.Objects {
			note(o.Aggregate)
			for _, m := range o.Machines {
				for _, t := range m.Transitions {
					note(t.Event)
				}
			}
		}
		for _, f := range c.Flows {
			for _, n := range flowNames(f) {
				note(n.name)
			}
		}
	}
	return out
}
