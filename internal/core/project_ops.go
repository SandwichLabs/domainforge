package core

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// DefaultSchemaorgVersion is what init pins when no database is installed.
const DefaultSchemaorgVersion = "30.1"

// InitIn is the input to init.
type InitIn struct {
	Name             string `json:"name" arg:"name" jsonschema:"the project's name, e.g. Checkout"`
	Namespace        string `json:"namespace,omitempty" flag:"namespace" jsonschema:"reverse-DNS namespace, the authority of every meta URI (default: com.example.<name in kebab-case>)"`
	SchemaorgVersion string `json:"schemaorg_version,omitempty" flag:"schemaorg-version" jsonschema:"schema.org release to pin (default: the installed database's, else 30.1)"`
	Template         string `json:"template,omitempty" flag:"template" jsonschema:"what to start from: blank (the default), crud, commerce, booking or event-sourced"`
	DryRun           bool   `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the files init would write, without writing them"`
}

// InitOut reports a new project.
type InitOut struct {
	Name             string       `json:"name" jsonschema:"the project's name"`
	Namespace        string       `json:"namespace" jsonschema:"the URI authority"`
	SchemaorgVersion string       `json:"schemaorg_version" jsonschema:"the pinned schema.org release"`
	URI              string       `json:"uri" jsonschema:"the project's meta URI"`
	DryRun           bool         `json:"dry_run" jsonschema:"true when nothing was written"`
	Files            []FileChange `json:"files" jsonschema:"files written, or that would be"`
}

// Init creates a project in the project directory.
func Init() Op[InitIn, InitOut] {
	return Op[InitIn, InitOut]{
		Meta: Meta{Name: "init", Path: []string{"init"}, Tool: "project_init",
			Summary: "Create a DomainForge project in the project directory", NoDiscover: true},
		Run: runInit,
	}
}

func runInit(ctx context.Context, d Deps, in InitIn) (Result[InitOut], error) {
	name := strings.TrimSpace(in.Name)
	initHint := func(field string) string {
		switch field {
		case "namespace":
			return "domainforge init " + quote(name) + " --namespace com.example.checkout"
		case "version":
			return "domainforge init " + quote(name) + " --schemaorg-version " + DefaultSchemaorgVersion
		}
		return "domainforge init Checkout"
	}
	var given *string
	if in.SchemaorgVersion != "" {
		given = &in.SchemaorgVersion
	}
	if err := checkProjectIdentity(&name, nil, given, initHint); err != nil {
		return Result[InitOut]{}, err
	}
	if in.Template != "" && !slices.Contains(Templates(), in.Template) {
		return Result[InitOut]{}, usage(CodeInitBadTemplate,
			fmt.Sprintf("there is no template %q; templates: %s", in.Template, strings.Join(Templates(), ", ")),
			"domainforge init "+quote(name))
	}
	probs, err := initInside(d)
	if err != nil {
		return Result[InitOut]{}, err
	}
	ns := in.Namespace
	if ns == "" {
		k := model.Kebab(name)
		if k == "" {
			return Result[InitOut]{}, usage(CodeProjectBadNamespace,
				fmt.Sprintf("no namespace can be made from the name %q; give one", name), initHint("namespace"))
		}
		ns = "com.example." + k
		probs = append(probs, contract.Problem{
			Code: CodeInitDefaultNamespace, Severity: contract.SeverityInfo,
			Message: "the namespace defaults to " + ns + "; every meta URI starts with it. To use your own, change project.namespace in " +
				model.ProjectFile + " (DomainForge rewrites the URIs on the next write), or give init a namespace",
			Location: model.ProjectFile,
		})
	}
	if err := checkProjectIdentity(nil, &ns, nil, initHint); err != nil {
		return Result[InitOut]{}, err
	}
	version := in.SchemaorgVersion
	if version == "" {
		version = DefaultSchemaorgVersion
		if st, err := dbStatus(ctx, d); err == nil && st.Active != "" {
			version = st.Active
		}
	}

	// build checks files and writes the project (each run a project and a
	// template document of its own: writing gives them identities).
	build := func(dd Deps, files Files, dryRun bool) (*model.Project, []FileChange, error) {
		switch existing, err := model.Load(files); {
		case err == nil:
			return nil, nil, contract.Fail(contract.ExitConflict, CodeProjectExists,
				fmt.Sprintf("%s already holds the project %s", model.ProjectFile, existing.Name), "domainforge project show")
		case !isProblem(err, model.CodeProjectNotFound):
			return nil, nil, err
		}
		if probs := strayModelFiles(files); len(probs) > 0 {
			return nil, nil, contract.Problems(contract.ExitConflict, probs)
		}
		p := &model.Project{Name: name, Namespace: ns, SchemaorgVersion: version}
		doc, err := templateDocument(in.Template)
		if err != nil {
			return nil, nil, err
		}
		changes, err := createProject(ctx, dd, files, p, doc, dryRun)
		return p, changes, err
	}

	files, err := needFiles(d)
	var p *model.Project
	var changes []FileChange
	switch {
	case err == nil:
		p, changes, err = build(d, files, in.DryRun)
	case contract.ExitCode(err) != contract.ExitNotFound:
	case in.DryRun:
		// The directory does not exist yet: nothing in the way, and a dry
		// run makes nothing.
		p, changes, err = build(d, noFiles{}, true)
	case d.OpenFiles != nil && d.ProjectDir != "":
		p, changes, err = initMissingDir(d, build)
	}
	if err != nil {
		return Result[InitOut]{}, err
	}
	if !in.DryRun {
		probs = append(probs, register(ctx, d, d.ProjectDir, name)...)
	}
	out := InitOut{Name: name, Namespace: ns, SchemaorgVersion: version, URI: model.ProjectURI(p), DryRun: in.DryRun, Files: changes}
	next := []string{"domainforge apply -f model.yaml", "domainforge validate", "domainforge export"}
	if in.DryRun {
		next = []string{"domainforge init " + quote(name)}
	}
	return Result[InitOut]{Data: out, Problems: probs, Next: next}, nil
}

// initMissingDir is init into a project directory that does not exist:
// everything is checked first against an empty directory, with no
// directory made (and identities of its own, so the write mints what a
// dry run would), then the directory is made (natively never inside a
// symbolic link: project.linked_dir) and the project written; a write
// that fails removes the directories it made, when they are empty.
func initMissingDir(d Deps, build func(Deps, Files, bool) (*model.Project, []FileChange, error)) (*model.Project, []FileChange, error) {
	check := d
	check.IDs = model.SystemULIDs()
	if _, _, err := build(check, noFiles{}, true); err != nil {
		return nil, nil, err
	}
	at, done, err := atDir(d, d.ProjectDir, true)
	if err != nil {
		return nil, nil, err
	}
	files, err := needFiles(at)
	var p *model.Project
	var changes []FileChange
	if err == nil {
		p, changes, err = build(d, files, false)
	}
	if err != nil {
		done() // closed first: a directory is removed only once nothing holds it
		if files != nil {
			removeMade(files)
		}
		return nil, nil, err
	}
	done()
	return p, changes, nil
}

// createProject writes a new project p, with doc applied to it first (a
// template, or the document a duplicate copies), as one plan: a dry run
// lists every file, and a document that does not apply writes nothing.
// files must hold no project (the callers check).
func createProject(ctx context.Context, d Deps, files Files, p *model.Project, doc *model.Document, dryRun bool) ([]FileChange, error) {
	if doc != nil {
		res, err := model.ApplyDocument(p, doc)
		if err != nil {
			return nil, err
		}
		if err := applyEvents(res); err != nil { // as apply refuses them
			return nil, err
		}
	}
	if err := model.AssignIDs(p, idSource(d)); err != nil {
		return nil, err
	}
	if doc != nil {
		if probs := model.Validate(ctx, p, model.Options{}); model.BlocksWrite(probs) {
			return nil, contract.Problems(contract.ExitInvalid, probs)
		}
	}
	ch, err := model.Plan(p, files)
	if err != nil {
		return nil, initConflict(err)
	}
	return write(p, files, ch, dryRun)
}

// register records dir in the list of projects as opened now. A failure
// is a warning: the project was written all the same.
func register(ctx context.Context, d Deps, dir, name string) []contract.Problem {
	if d.Projects == nil || dir == "" {
		return nil
	}
	if _, err := d.Projects.Touch(ctx, dir, name); err != nil {
		return []contract.Problem{{Code: CodeProjectsUnreadable, Severity: contract.SeverityWarning,
			Message: "the project was not added to the list of projects: " + firstMessage(err)}}
	}
	return nil
}

// isVersion reports whether v is a schema.org release: digits and dots.
func isVersion(v string) bool {
	for _, part := range strings.Split(v, ".") {
		if part == "" || strings.Trim(part, "0123456789") != "" {
			return false
		}
	}
	return true
}

// strayModelFiles reports model files under contexts/ in a directory with
// no project: init would adopt them unread, so it refuses.
func strayModelFiles(files Files) []contract.Problem {
	var probs []contract.Problem
	_ = fs.WalkDir(files, model.ContextsDir, func(name string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() || !strings.HasSuffix(name, ".yaml") {
			return nil
		}
		probs = append(probs, contract.Problem{
			Code: model.CodeConflict, Severity: contract.SeverityError, Location: name,
			Message: name + " already exists, but there is no project here to read it into; init only creates files",
			Hint:    "domainforge init <name> --project <an empty directory>",
		})
		return nil
	})
	return probs
}

// initConflict replaces Plan's "reload" hint, which does not apply to a
// project that was never loaded, with what init can do instead.
func initConflict(err error) error {
	var ce *contract.Error
	if !errors.As(err, &ce) || ce.Exit != contract.ExitConflict {
		return err
	}
	for i, p := range ce.Problems {
		if p.Code == model.CodeConflict {
			ce.Problems[i].Message = p.Location + " already exists; init only creates files and does not overwrite one it did not write"
			ce.Problems[i].Hint = "domainforge init <name> --project <an empty directory>"
		}
	}
	return ce
}

// ValidateOut summarises a validation.
type ValidateOut struct {
	Files    int `json:"files" jsonschema:"project files checked"`
	Errors   int `json:"errors" jsonschema:"error-severity problems"`
	Warnings int `json:"warnings" jsonschema:"warnings"`
	Info     int `json:"info" jsonschema:"informational findings"`
}

// Validate checks the project.
// ValidateIn is validate's input.
type ValidateIn struct {
	Check  bool `json:"check,omitempty" flag:"check" jsonschema:"the gate (docs/contract.md, Checks): also fail on stale import pins (import.changed is an error); without it validate fails on errors alone"`
	Strict bool `json:"strict,omitempty" flag:"strict" deprecated:"check" jsonschema:"the old name of check (deprecated)"`
}

func Validate() Op[ValidateIn, ValidateOut] {
	return Op[ValidateIn, ValidateOut]{
		Meta: Meta{Name: "validate", Path: []string{"validate"}, Tool: "validate",
			Summary: "Check the project model and report problems", ReadOnly: true},
		Run: runValidate,
	}
}

func runValidate(ctx context.Context, d Deps, in ValidateIn) (Result[ValidateOut], error) {
	p, _, err := loadProject(d)
	if err != nil {
		return Result[ValidateOut]{}, err
	}
	probs := validateProject(ctx, d, p)
	check := in.Check || in.Strict
	if check {
		strictPins(probs)
	}
	errs, warns, infos := countSeverities(probs)
	out := ValidateOut{Files: len(p.Files()), Errors: errs, Warnings: warns, Info: infos}
	if errs > 0 {
		if check {
			return Result[ValidateOut]{}, checkFailed(out, probs, nil)
		}
		return Result[ValidateOut]{}, contract.Problems(contract.ExitInvalid, probs)
	}
	next := []string{"domainforge export"}
	if slices.ContainsFunc(probs, func(p contract.Problem) bool { return p.Hint == "domainforge fmt" }) {
		next = append([]string{"domainforge fmt"}, next...)
	}
	return Result[ValidateOut]{
		Data:     out,
		Problems: probs, Next: next,
	}, nil
}

// Export returns the whole model as one apply document.
// ExportIn is export's input.
type ExportIn struct {
	Import string `json:"import,omitempty" flag:"import" jsonschema:"export this import's project instead (read-only: what this project may name, as Import:Context.Object, Import:Term, Import:REQ-nnn)"`
}

func Export() Op[ExportIn, model.Document] {
	return Op[ExportIn, model.Document]{
		Meta: Meta{Name: "export", Path: []string{"export"}, Tool: "model_get",
			Summary: "Return the whole model as one document, the shape apply reads", ReadOnly: true},
		Run: func(_ context.Context, d Deps, in ExportIn) (Result[model.Document], error) {
			p, files, err := loadProject(d)
			if err != nil {
				return Result[model.Document]{}, err
			}
			if in.Import != "" {
				imp := p.ImportNamed(in.Import)
				if imp == nil {
					return Result[model.Document]{}, contract.Fail(contract.ExitNotFound, model.CodeImportUnknown,
						"the project has no import named "+in.Import, "domainforge import list")
				}
				loadImports(d, p, files, []*model.Import{imp})
				if _, err := resolveImported(imp, in.Import+":x", KindTerm); err != nil && !imp.Loaded() {
					return Result[model.Document]{}, err
				}
				return Result[model.Document]{Data: *model.Export(imp.Project),
					Next: []string{"domainforge import list"}}, nil
			}
			return Result[model.Document]{
				Data: *model.Export(p),
				Next: []string{"domainforge export > model.yaml", "domainforge apply -f model.yaml --dry-run"},
			}, nil
		},
	}
}

// ApplyIn is the input to apply.
type ApplyIn struct {
	Document string `json:"document" file:"file" jsonschema:"the YAML or JSON document to apply: the shape {{cli:export}}{{mcp:model_get}} returns (contexts[].objects[].fields[], glossary, requirements), holding only what changes; elements match by meta: identity, else by name; e.g. {contexts: [{name: Ordering, objects: [{name: Order, fields: [{name: notes, type: text}]}]}]}"`
	DryRun   bool   `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"report the changes and problems without writing"`
	// Check is the gate "the committed model is what the document says"
	// (docs/contract.md, Checks); CheckUnchanged is its old name.
	Check          bool `json:"check,omitempty" flag:"check" jsonschema:"a gate: fail (exit 1, apply.would_change per element and file) if applying the document would change anything; always a dry run"`
	CheckUnchanged bool `json:"check_unchanged,omitempty" flag:"check-unchanged" deprecated:"check" jsonschema:"the old name of check (deprecated)"`
}

// ApplyOut reports what apply changed.
type ApplyOut struct {
	DryRun  bool         `json:"dry_run" jsonschema:"true when nothing was written"`
	Created []string     `json:"created" jsonschema:"elements the document added, e.g. object Ordering.Order"`
	Updated []string     `json:"updated" jsonschema:"elements the document changed"`
	Files   []FileChange `json:"files" jsonschema:"files written, or that would be; empty when the project already matches"`
}

// Apply merges a document into the project.
func Apply() Op[ApplyIn, ApplyOut] {
	return Op[ApplyIn, ApplyOut]{
		Meta: Meta{Name: "apply", Examples: []Example{{Args: `apply -f model.yaml --dry-run`, Comment: "what a document would change, as diffs"}}, Path: []string{"apply"}, Tool: "model_apply",
			Summary: "Add and update model elements from one YAML or JSON document; never deletes"},
		Run: runApply,
	}
}

// MaxDocumentBytes caps an apply document (16 MiB), over MCP as on the CLI.
// bundle.MaxEntry has the same value but caps one file of an imported
// archive, a different limit.
const MaxDocumentBytes = 16 << 20

func runApply(ctx context.Context, d Deps, in ApplyIn) (Result[ApplyOut], error) {
	if len(in.Document) > MaxDocumentBytes {
		return Result[ApplyOut]{}, usage(CodeApplyTooLarge,
			fmt.Sprintf("the document is larger than %d MiB; apply it in parts", MaxDocumentBytes>>20), "")
	}
	if strings.TrimSpace(in.Document) == "" {
		return Result[ApplyOut]{}, usage(CodeApplyNoDocument,
			"there is no document to apply: give it with -f FILE (- for stdin), or as the document argument over MCP",
			"domainforge apply -f model.yaml")
	}
	// Only structural errors refuse the write; semantic ones (an unknown
	// type, say) are reported with the result, so a model can be built up
	// through incomplete states. validate still exits 1 on them.
	if in.CheckUnchanged {
		in.Check = true
	}
	if in.Check {
		in.DryRun = true
	}
	var res model.ApplyResult
	opts := editOpts{dryRun: in.DryRun, all: true, extra: func() []contract.Problem { return res.Problems }}
	e, err := edit(ctx, d, opts, func(p *model.Project) error {
		doc, err := model.ParseDocument([]byte(in.Document))
		if err != nil {
			return err
		}
		if res, err = model.ApplyDocument(p, doc); err != nil {
			return err
		}
		return applyEvents(res)
	})
	if err != nil {
		return Result[ApplyOut]{}, err
	}
	probs, changes := e.problems, e.files
	out := ApplyOut{DryRun: in.DryRun, Created: res.Created, Updated: res.Updated, Files: changes}
	if in.Check && (len(out.Created) > 0 || len(out.Updated) > 0 || len(out.Files) > 0) {
		return Result[ApplyOut]{}, checkFailed(out, wouldChange(out), probs)
	}
	next := []string{"domainforge validate"}
	if in.DryRun {
		next = []string{} // the CLI knows the file; core does not
	}
	return Result[ApplyOut]{Data: out, Problems: probs, Next: next}, nil
}

// CodeApplyWouldChange is apply's check: an element the document would
// create or update, or a file it would write (exit 1).
const CodeApplyWouldChange = "apply.would_change"

// wouldChange is apply's check findings: each element the document
// would create or update, then each file it would write. Files alone
// (nothing created or updated) are the project's pending normalisation.
func wouldChange(out ApplyOut) []contract.Problem {
	var ps []contract.Problem
	add := func(msg, loc, hint string) {
		ps = append(ps, contract.Problem{Code: CodeApplyWouldChange, Severity: contract.SeverityError, Message: msg, Location: loc, Hint: hint})
	}
	for _, el := range out.Created {
		add("the document would create "+el, "", "")
	}
	for _, el := range out.Updated {
		add("the document would update "+el, "", "")
	}
	hint := ""
	if len(out.Created)+len(out.Updated) == 0 {
		hint = "domainforge fmt"
	}
	for _, f := range out.Files {
		verb := "would change"
		switch f.Op {
		case model.OpCreate:
			verb = "would be created"
		case model.OpDelete:
			verb = "would be removed"
		}
		msg := fmt.Sprintf("%s %s (+%d -%d)", f.Path, verb, f.Added, f.Removed)
		if f.Op == model.OpMove {
			msg = fmt.Sprintf("%s would be moved to %s (+%d -%d)", f.From, f.Path, f.Added, f.Removed)
		}
		add(msg, f.Path, hint)
	}
	return ps
}

// FmtIn is the input to fmt.
type FmtIn struct {
	DryRun bool `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing them"`
}

// FmtOut reports what fmt changed.
type FmtOut struct {
	DryRun  bool         `json:"dry_run" jsonschema:"true when nothing was written"`
	Renamed int          `json:"renamed" jsonschema:"stale names rewritten (references to elements renamed by hand)"`
	Files   []FileChange `json:"files" jsonschema:"files written, or that would be; empty when the project is already formatted"`
}

// Fmt rewrites the project in canonical form.
func Fmt() Op[FmtIn, FmtOut] {
	return Op[FmtIn, FmtOut]{
		Meta: Meta{Name: "fmt", Path: []string{"fmt"}, Tool: "model_fmt",
			Summary: "Rewrite stale names, assign missing identities and write the files in canonical form"},
		Run: func(ctx context.Context, d Deps, in FmtIn) (Result[FmtOut], error) {
			renamed := 0
			e, err := edit(ctx, d, editOpts{dryRun: in.DryRun, all: true}, func(p *model.Project) error {
				renamed = model.RewriteStaleNames(p) + model.CanonicalEvents(p)
				return nil
			})
			if err != nil {
				return Result[FmtOut]{}, err
			}
			changes := e.files
			next := []string{"domainforge validate"}
			if in.DryRun && len(changes) > 0 {
				next = []string{"domainforge fmt"}
			}
			return Result[FmtOut]{Data: FmtOut{DryRun: in.DryRun, Renamed: renamed, Files: changes}, Next: next}, nil
		},
	}
}

// strictPins makes stale import pins errors (validate --check; gen's real
// runs and gen diff --check refuse on them too).
func strictPins(probs []contract.Problem) {
	for i := range probs {
		if probs[i].Code == model.CodeImportChanged {
			probs[i].Severity = contract.SeverityError
		}
	}
}
