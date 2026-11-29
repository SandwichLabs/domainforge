package core

import (
	"context"
	"slices"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// The import commands (docs/project-format.md, Federation: imports). CLI
// only: agents set imports: through model_apply and read an import's
// project through model_get's import.

// KindImport is the element kind of an import entry in results.
const KindImport = "import"

// ImportView is one import and whether it loads here.
type ImportView struct {
	Name        string       `json:"name" jsonschema:"the qualifier"`
	Path        string       `json:"path" jsonschema:"the imported project's directory, relative to this one"`
	Namespace   string       `json:"namespace" jsonschema:"the imported project's namespace"`
	Pin         string       `json:"pin" jsonschema:"the pinned fingerprint; empty when not pinned"`
	Fingerprint string       `json:"fingerprint" jsonschema:"the imported model's fingerprint now; empty when it does not load"`
	State       string       `json:"state" jsonschema:"loaded, changed (loaded, but not what the pin says), or the problem code that keeps it from loading"`
	Message     string       `json:"message" jsonschema:"why it does not load; empty when it does"`
	Status      string       `json:"status" jsonschema:"what a front end shows: ok (loaded), changed (loaded, not its pin), not_allowed (import.not_allowed: outside import_roots, through a symbolic link, or a path that cannot be checked or is not a relative path), missing (import.not_found), unloaded (imports cannot be read here: import.unavailable) or error (any other problem: state names it)"`
	Uses        []ImportUse  `json:"uses" jsonschema:"the imported names this project writes, by the local element that writes each: read-only here"`
	Terms       []ImportTerm `json:"terms" jsonschema:"a loaded import's glossary terms, by name (the first MaxImportTermsShown), read-only: they satisfy glossary.missing_term here; empty when it does not load"`
	TermCount   int          `json:"term_count" jsonschema:"how many terms the loaded import's glossary holds (terms may list fewer)"`
}

// ImportTerm is one term of a loaded import's glossary, as a front end
// shows it: its name qualified by the import's, and its definition.
type ImportTerm struct {
	Name       string   `json:"name" jsonschema:"the term's name in its project"`
	Qualified  string   `json:"qualified" jsonschema:"the name qualified by the import: RLTO:Tenant"`
	Definition string   `json:"definition" jsonschema:"its definition, as its project writes it"`
	Synonyms   []string `json:"synonyms" jsonschema:"its synonyms"`
}

// MaxImportTermsShown caps the terms import list carries per import.
const MaxImportTermsShown = 500

// ImportUse is one imported name a local element writes: a field's type
// (embedded or by ref) or a requirement link.
type ImportUse struct {
	Name string     `json:"name" jsonschema:"the qualified name as written: RLTO:Leasing.Money, RLTO:REQ-012"`
	As   string     `json:"as" jsonschema:"embedded (a field's type), ref (a field's ref) or requirement (a link)"`
	By   ElementRef `json:"by" jsonschema:"the local element that writes it"`
}

// Import statuses (ImportView.Status).
const (
	ImportOK         = "ok"
	ImportChanged    = "changed"
	ImportNotAllowed = "not_allowed"
	ImportMissing    = "missing"
	ImportUnloaded   = "unloaded"
	ImportError      = "error"
)

// importStatus is a state's status.
func importStatus(state string) string {
	switch state {
	case "loaded":
		return ImportOK
	case "changed":
		return ImportChanged
	case model.CodeImportNotAllowed:
		return ImportNotAllowed
	case model.CodeImportNotFound:
		return ImportMissing
	case model.CodeImportUnavailable:
		return ImportUnloaded
	}
	return ImportError
}

// ImportListOut lists the imports.
type ImportListOut struct {
	Imports []ImportView `json:"imports" jsonschema:"the project's imports, in domainforge.yaml's order"`
}

func importView(i *model.Import) ImportView {
	v := ImportView{Name: i.Name, Path: i.Path, Namespace: i.Namespace, Pin: i.Pin, Fingerprint: i.Fingerprint, State: "loaded"}
	switch {
	case i.Problem != nil:
		v.State, v.Message = i.Problem.Code, i.Problem.Message
	case !i.Loaded():
		v.State = "invalid"
		v.Message = "the entry is not valid (domainforge validate says why)"
	case i.Changed():
		v.State = "changed"
	}
	v.Status = importStatus(v.State)
	v.Terms = []ImportTerm{}
	if i.Loaded() && i.Problem == nil {
		terms := slices.Clone(i.Project.Glossary)
		slices.SortStableFunc(terms, func(a, b *model.Term) int { return strings.Compare(a.Name, b.Name) })
		v.TermCount = len(terms)
		for _, t := range terms[:min(len(terms), MaxImportTermsShown)] {
			syn := slices.Clone(t.Synonyms)
			if syn == nil {
				syn = []string{}
			}
			v.Terms = append(v.Terms, ImportTerm{Name: t.Name, Qualified: i.Name + ":" + t.Name, Definition: t.Definition, Synonyms: syn})
		}
	}
	return v
}

// ImportList lists the imports, loading each.
func ImportList() Op[EmptyIn, ImportListOut] {
	return Op[EmptyIn, ImportListOut]{
		Meta: Meta{Name: "import.list", Path: []string{"import", "list"}, Summary: "List the projects this one imports and whether each loads", ReadOnly: true},
		Run: func(_ context.Context, d Deps, _ EmptyIn) (Result[ImportListOut], error) {
			p, files, err := loadProject(d)
			if err != nil {
				return Result[ImportListOut]{}, err
			}
			loadImports(d, p, files, p.Imports)
			out := ImportListOut{Imports: []ImportView{}}
			for _, i := range p.Imports {
				v := importView(i)
				v.Uses = importUses(p, i.Name)
				out.Imports = append(out.Imports, v)
			}
			next := []string{"domainforge import add <name> --path <dir> --namespace <ns>"}
			if len(p.Imports) > 0 {
				next = []string{"domainforge export --import " + quote(p.Imports[0].Name)}
			}
			return Result[ImportListOut]{Data: out, Next: next}, nil
		},
	}
}

// ImportAddIn adds an import.
type ImportAddIn struct {
	Name        string `json:"name" arg:"name" jsonschema:"the import's name, the qualifier: an identifier (RLTO)"`
	Path        string `json:"path" flag:"path" jsonschema:"the imported project's directory, relative to this one (../landlord-tenant)"`
	Namespace   string `json:"namespace" flag:"namespace" jsonschema:"the imported project's namespace (gov.chicago.rlto)"`
	Pin         bool   `json:"pin,omitempty" flag:"pin" jsonschema:"also pin the imported model's fingerprint now"`
	IfNotExists bool   `json:"if_not_exists,omitempty" flag:"if-not-exists" jsonschema:"succeed without changes when an import of that name exists"`
	DryRun      bool   `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing"`
}

func importRef(name string) ElementRef {
	return ElementRef{Kind: KindImport, Label: "import " + name, URI: "", Paths: []string{model.ProjectFile}}
}

// ImportAdd adds an import to domainforge.yaml.
func ImportAdd() Op[ImportAddIn, EditOut] {
	return Op[ImportAddIn, EditOut]{
		Meta: Meta{Name: "import.add", Path: []string{"import", "add"}, Summary: "Import another project, read-only: its terms, value objects, objects by ref and requirements"},
		Run: func(ctx context.Context, d Deps, in ImportAddIn) (Result[EditOut], error) {
			name := strings.TrimSpace(in.Name)
			if strings.TrimSpace(in.Path) == "" || strings.TrimSpace(in.Namespace) == "" {
				return Result[EditOut]{}, usage(model.CodeBadValue, "an import needs a path (its directory, relative to this project) and a namespace (the imported project's)", "")
			}
			e, err := edit(ctx, d, editOpts{dryRun: in.DryRun}, func(p *model.Project) error {
				if p.ImportNamed(name) != nil {
					if in.IfNotExists {
						return nil
					}
					return exists("import "+name, "domainforge import list")
				}
				i := &model.Import{Name: name, Path: strings.TrimSpace(in.Path), Namespace: strings.TrimSpace(in.Namespace)}
				p.Imports = append(p.Imports, i)
				if len(model.BlockingProblems(p)) > 0 {
					return nil // refused with the problems by edit
				}
				files, _ := needFiles(d)
				loadImports(d, p, files, []*model.Import{i}) // its problem, if any, is one the edit introduces
				if in.Pin {
					if !i.Loaded() {
						return notLoaded(i)
					}
					i.Pin = i.Fingerprint
				}
				return nil
			})
			if err != nil {
				return Result[EditOut]{}, err
			}
			return e.result(in.DryRun, ActionCreated, importRef(name), nil, []string{"domainforge export --import " + quote(name)}), nil
		},
	}
}

// notLoaded is the refusal of a pin on an import that does not load.
func notLoaded(i *model.Import) error {
	pr := contract.Problem{Code: model.CodeImportUnavailable, Severity: contract.SeverityError, Message: "import " + i.Name + " does not load here, so it cannot be pinned"}
	if i.Problem != nil {
		pr = *i.Problem
		pr.Severity = contract.SeverityError
	}
	return contract.Problems(contract.ExitNotFound, []contract.Problem{pr})
}

// ImportRmIn removes an import.
type ImportRmIn struct {
	Name   string `json:"name" arg:"name" jsonschema:"the import's name"`
	Yes    bool   `json:"yes,omitempty" flag:"yes" short:"y" jsonschema:"confirm the removal when elements still name the import"`
	DryRun bool   `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing"`
}

// importUsers lists the elements that name the import: fields whose type
// does, and links to its requirements (each once, as broken: import rm's
// also_refs).
func importUsers(p *model.Project, name string) []ElementRef {
	var out []ElementRef
	for _, u := range importUses(p, name) {
		r := u.By
		r.Relation = "broken"
		out = append(out, r)
	}
	return out
}

// importUses lists the imported names the project writes into the
// import, in file order: each field whose type names it, and each link to
// one of its requirements (an object's, a rule's, a flow's).
func importUses(p *model.Project, name string) []ImportUse {
	out := []ImportUse{}
	names := func(id string) bool {
		imp, _, ok := model.SplitImport(id)
		return ok && imp == name
	}
	link := func(kind, label, uri, file, id string) ImportUse {
		return ImportUse{Name: id, As: "requirement", By: ElementRef{Kind: kind, Label: label + " -> " + id, URI: uri, Paths: []string{file}}}
	}
	for _, c := range p.Contexts {
		for _, o := range c.Objects {
			out = append(out, objectImportUses(p, c, o, name, names, link)...)
		}
		for _, f := range c.Flows {
			for _, id := range f.Requirements {
				if names(id) {
					out = append(out, link(KindFlow, "flow "+flowRef(c, f), model.FlowURI(p, c, f), model.FlowFile(c, f), id))
				}
			}
		}
	}
	return out
}

// objectImportUses is importUses for one object: its fields, its links
// and its rules' links.
func objectImportUses(p *model.Project, c *model.Context, o *model.Object, name string, names func(string) bool,
	link func(kind, label, uri, file, id string) ImportUse) []ImportUse {
	var out []ImportUse
	for _, f := range o.Fields {
		if t, err := model.ParseType(f.Type); err == nil && t.Import == name {
			as := "embedded"
			if t.Ref {
				as = "ref"
			}
			out = append(out, ImportUse{Name: t.Target(), As: as, By: fieldEl(c, o, f).ref(p)})
		}
	}
	uri, file := model.ObjectURI(p, c, o), model.ObjectFile(c, o)
	for _, id := range o.Requirements {
		if names(id) {
			out = append(out, link(KindObject, "object "+objRef(c, o), uri, file, id))
		}
	}
	for _, ru := range o.Rules {
		for _, id := range ru.Requirements {
			if names(id) {
				out = append(out, link(KindRule, "rule "+ru.ID, uri, file, id))
			}
		}
	}
	return out
}

// ImportRm removes an import from domainforge.yaml; the elements that
// still name it are listed and need confirmation.
func ImportRm() Op[ImportRmIn, EditOut] {
	return Op[ImportRmIn, EditOut]{
		Meta: Meta{Name: "import.rm", Destructive: true, Path: []string{"import", "rm"}, Summary: "Stop importing a project (elements that name it are listed)"},
		Run: func(ctx context.Context, d Deps, in ImportRmIn) (Result[EditOut], error) {
			name := strings.TrimSpace(in.Name)
			var users []ElementRef
			e, err := edit(ctx, d, editOpts{dryRun: in.DryRun, destructive: true, yes: in.Yes,
				what: func() string {
					if len(users) == 0 {
						return ""
					}
					labels := make([]string, len(users))
					for i, u := range users {
						labels[i] = u.Label
					}
					return "removing import " + name + ", which " + strings.Join(labels, ", ") + " still name"
				},
				confirm: func() string { return "domainforge import rm " + quote(name) + " --yes" },
			}, func(p *model.Project) error {
				i := p.ImportNamed(name)
				if i == nil {
					return contract.Fail(contract.ExitNotFound, model.CodeImportUnknown, "the project has no import named "+name, "domainforge import list")
				}
				users = importUsers(p, name)
				p.Imports = slicesDelete(p.Imports, i)
				return nil
			})
			if err != nil {
				return Result[EditOut]{}, err
			}
			return e.result(in.DryRun, ActionRemoved, importRef(name), users, []string{"domainforge validate"}), nil
		},
	}
}

func slicesDelete(list []*model.Import, i *model.Import) []*model.Import {
	out := make([]*model.Import, 0, len(list))
	for _, x := range list {
		if x != i {
			out = append(out, x)
		}
	}
	return out
}

// ImportPinIn pins imports.
type ImportPinIn struct {
	Name   string `json:"name,omitempty" arg:"name" jsonschema:"the import to pin; empty with all"`
	All    bool   `json:"all,omitempty" flag:"all" jsonschema:"pin every import"`
	DryRun bool   `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing"`
}

// ImportPin writes the imported models' current fingerprints as their pins.
func ImportPin() Op[ImportPinIn, EditOut] {
	return Op[ImportPinIn, EditOut]{
		Meta: Meta{Name: "import.pin", Path: []string{"import", "pin"}, Summary: "Pin imports to the imported models as they are now (their fingerprints)"},
		Run: func(ctx context.Context, d Deps, in ImportPinIn) (Result[EditOut], error) {
			name := strings.TrimSpace(in.Name)
			if (name == "") == !in.All {
				return Result[EditOut]{}, usage(model.CodeBadValue, "name one import, or give all (not both)", "domainforge import pin --all")
			}
			label := "import " + name
			if in.All {
				label = "imports"
			}
			e, err := edit(ctx, d, editOpts{dryRun: in.DryRun}, func(p *model.Project) error {
				which := p.Imports
				if !in.All {
					i := p.ImportNamed(name)
					if i == nil {
						return contract.Fail(contract.ExitNotFound, model.CodeImportUnknown, "the project has no import named "+name, "domainforge import list")
					}
					which = []*model.Import{i}
				}
				files, _ := needFiles(d)
				loadImports(d, p, files, which)
				for _, i := range which {
					if !i.Loaded() {
						return notLoaded(i)
					}
				}
				for _, i := range which {
					i.Pin = i.Fingerprint
				}
				return nil
			})
			if err != nil {
				return Result[EditOut]{}, err
			}
			return e.result(in.DryRun, ActionUpdated, ElementRef{Kind: KindImport, Label: label, Paths: []string{model.ProjectFile}}, nil, []string{"domainforge import list"}), nil
		},
	}
}
