package core

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// DefaultSchemaorgVersion is what init pins when no database is installed.
const DefaultSchemaorgVersion = "30.1"

// Templates init can start a project from.
func Templates() []string { return []string{"blank"} }

// InitIn is the input to init.
type InitIn struct {
	Name             string `json:"name" arg:"name" jsonschema:"the project's name, e.g. Checkout"`
	Namespace        string `json:"namespace,omitempty" flag:"namespace" jsonschema:"reverse-DNS namespace, the authority of every meta URI (default: com.example.<name in kebab-case>)"`
	SchemaorgVersion string `json:"schemaorg_version,omitempty" flag:"schemaorg-version" jsonschema:"schema.org release to pin (default: the installed database's, else 30.1)"`
	Template         string `json:"template,omitempty" flag:"template" jsonschema:"what to start from: blank (the default and, for now, the only template)"`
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
			Summary: "Create a DomainForge project in the project directory"},
		Run: runInit,
	}
}

func runInit(ctx context.Context, d Deps, in InitIn) (Result[InitOut], error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return Result[InitOut]{}, contract.Fail(contract.ExitUsage, "init.bad_name",
			"the project needs a name", "domainforge init Checkout")
	}
	if in.Template != "" && !slices.Contains(Templates(), in.Template) {
		return Result[InitOut]{}, contract.Fail(contract.ExitUsage, "init.bad_template",
			fmt.Sprintf("there is no template %q; templates: %s", in.Template, strings.Join(Templates(), ", ")),
			"domainforge init "+quote(name))
	}
	var probs []contract.Problem
	ns := in.Namespace
	if ns == "" {
		k := model.Kebab(name)
		if k == "" {
			return Result[InitOut]{}, contract.Fail(contract.ExitUsage, "init.bad_namespace",
				fmt.Sprintf("no namespace can be made from the name %q; give one", name),
				"domainforge init "+quote(name)+" --namespace com.example.project")
		}
		ns = "com.example." + k
		probs = append(probs, contract.Problem{
			Code: "init.default_namespace", Severity: contract.SeverityInfo,
			Message: "the namespace defaults to " + ns + "; every meta URI starts with it. To use your own, change project.namespace in " +
				model.ProjectFile + " (DomainForge rewrites the URIs on the next write), or init with --namespace",
			Location: model.ProjectFile,
		})
	}
	if !model.IsNamespace(ns) {
		return Result[InitOut]{}, contract.Fail(contract.ExitUsage, "init.bad_namespace",
			fmt.Sprintf("the namespace %q must be reverse-DNS style, like com.example.checkout", ns),
			"domainforge init "+quote(name)+" --namespace com.example.checkout")
	}
	version := in.SchemaorgVersion
	if version == "" {
		version = DefaultSchemaorgVersion
		if d.Assets != nil {
			if st, err := d.Assets.DBStatus(ctx); err == nil && st.Active != "" {
				version = st.Active
			}
		}
	}

	files, err := needFiles(d)
	if err != nil {
		return Result[InitOut]{}, err
	}
	switch existing, err := model.Load(files); {
	case err == nil:
		return Result[InitOut]{}, contract.Fail(contract.ExitConflict, "project.exists",
			fmt.Sprintf("%s already holds the project %s", model.ProjectFile, existing.Name), "domainforge validate")
	case !isProblem(err, model.CodeProjectNotFound):
		return Result[InitOut]{}, err
	}

	p := &model.Project{Name: name, Namespace: ns, SchemaorgVersion: version}
	if err := model.AssignIDs(p, idSource(d)); err != nil {
		return Result[InitOut]{}, err
	}
	ch, err := model.Plan(p, files)
	if err != nil {
		return Result[InitOut]{}, err
	}
	changes, err := write(p, files, ch, in.DryRun)
	if err != nil {
		return Result[InitOut]{}, err
	}
	out := InitOut{Name: name, Namespace: ns, SchemaorgVersion: version, URI: model.ProjectURI(p), DryRun: in.DryRun, Files: changes}
	next := []string{"domainforge apply -f model.yaml", "domainforge validate", "domainforge export"}
	if in.DryRun {
		next = []string{"domainforge init " + quote(name)}
	}
	return Result[InitOut]{Data: out, Problems: probs, Next: next}, nil
}

// isProblem reports whether err carries a problem with the given code.
func isProblem(err error, code string) bool {
	var ce *contract.Error
	return errors.As(err, &ce) && slices.ContainsFunc(ce.Problems, func(p contract.Problem) bool { return p.Code == code })
}

// quote quotes a shell argument that needs it.
func quote(s string) string {
	if s != "" && strings.IndexFunc(s, func(r rune) bool {
		return !(r == '-' || r == '_' || r == '.' || (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z'))
	}) < 0 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// ValidateOut summarises a validation.
type ValidateOut struct {
	Files    int `json:"files" jsonschema:"project files checked"`
	Errors   int `json:"errors" jsonschema:"error-severity problems"`
	Warnings int `json:"warnings" jsonschema:"warnings"`
	Info     int `json:"info" jsonschema:"informational findings"`
}

// Validate checks the project.
func Validate() Op[EmptyIn, ValidateOut] {
	return Op[EmptyIn, ValidateOut]{
		Meta: Meta{Name: "validate", Path: []string{"validate"}, Tool: "validate",
			Summary: "Check the project model and report problems", ReadOnly: true},
		Run: runValidate,
	}
}

func runValidate(ctx context.Context, d Deps, _ EmptyIn) (Result[ValidateOut], error) {
	p, _, err := loadProject(d)
	if err != nil {
		return Result[ValidateOut]{}, err
	}
	probs := model.Validate(ctx, p, model.Options{Schema: schemaLookup(ctx, d)})
	errs, warns, infos := countSeverities(probs)
	if errs > 0 {
		return Result[ValidateOut]{}, &contract.Error{Exit: contract.ExitInvalid, Problems: probs}
	}
	next := []string{"domainforge export"}
	if slices.ContainsFunc(probs, func(p contract.Problem) bool { return p.Hint == "domainforge fmt" }) {
		next = append([]string{"domainforge fmt"}, next...)
	}
	return Result[ValidateOut]{
		Data:     ValidateOut{Files: len(p.Files()), Errors: errs, Warnings: warns, Info: infos},
		Problems: probs, Next: next,
	}, nil
}

// Export returns the whole model as one apply document.
func Export() Op[EmptyIn, model.Document] {
	return Op[EmptyIn, model.Document]{
		Meta: Meta{Name: "export", Path: []string{"export"}, Tool: "model_get",
			Summary: "Return the whole model as one document, the shape apply reads", ReadOnly: true},
		Run: func(_ context.Context, d Deps, _ EmptyIn) (Result[model.Document], error) {
			p, _, err := loadProject(d)
			if err != nil {
				return Result[model.Document]{}, err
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
	Document string `json:"document" file:"file" short:"f" jsonschema:"the YAML or JSON document to apply"`
	DryRun   bool   `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"report the changes and problems without writing"`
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
		Meta: Meta{Name: "apply", Path: []string{"apply"}, Tool: "model_apply",
			Summary: "Add and update model elements from one YAML or JSON document; never deletes"},
		Run: runApply,
	}
}

func runApply(ctx context.Context, d Deps, in ApplyIn) (Result[ApplyOut], error) {
	if strings.TrimSpace(in.Document) == "" {
		return Result[ApplyOut]{}, contract.Fail(contract.ExitUsage, "apply.no_document",
			"there is no document to apply: give it with -f FILE (- for stdin), or as the document argument over MCP",
			"domainforge apply -f model.yaml")
	}
	p, files, err := loadProject(d)
	if err != nil {
		return Result[ApplyOut]{}, err
	}
	doc, err := model.ParseDocument([]byte(in.Document))
	if err != nil {
		return Result[ApplyOut]{}, err
	}
	res, err := model.ApplyDocument(p, doc)
	if err != nil {
		return Result[ApplyOut]{}, err
	}
	if err := model.AssignIDs(p, idSource(d)); err != nil {
		return Result[ApplyOut]{}, err
	}
	probs := append(res.Problems, model.Validate(ctx, p, model.Options{Schema: schemaLookup(ctx, d)})...)
	if model.HasErrors(probs) {
		return Result[ApplyOut]{}, &contract.Error{Exit: contract.ExitInvalid, Problems: probs}
	}
	ch, err := model.Plan(p, files)
	if err != nil {
		return Result[ApplyOut]{}, err
	}
	changes, err := write(p, files, ch, in.DryRun)
	if err != nil {
		return Result[ApplyOut]{}, err
	}
	next := []string{"domainforge validate"}
	if in.DryRun && len(changes) > 0 {
		next = []string{"domainforge apply -f FILE"}
	}
	return Result[ApplyOut]{
		Data:     ApplyOut{DryRun: in.DryRun, Created: res.Created, Updated: res.Updated, Files: changes},
		Problems: probs, Next: next,
	}, nil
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
		Run: func(_ context.Context, d Deps, in FmtIn) (Result[FmtOut], error) {
			p, files, err := loadProject(d)
			if err != nil {
				return Result[FmtOut]{}, err
			}
			renamed := model.RewriteStaleNames(p)
			if err := model.AssignIDs(p, idSource(d)); err != nil {
				return Result[FmtOut]{}, err
			}
			ch, err := model.Plan(p, files)
			if err != nil {
				return Result[FmtOut]{}, err
			}
			changes, err := write(p, files, ch, in.DryRun)
			if err != nil {
				return Result[FmtOut]{}, err
			}
			next := []string{"domainforge validate"}
			if in.DryRun && len(changes) > 0 {
				next = []string{"domainforge fmt"}
			}
			return Result[FmtOut]{Data: FmtOut{DryRun: in.DryRun, Renamed: renamed, Files: changes}, Next: next}, nil
		},
	}
}
