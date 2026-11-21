package core

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// ProjectEditIn is the input to project edit.
type ProjectEditIn struct {
	Name             *string `json:"name,omitempty" flag:"name" jsonschema:"the project's new name"`
	Namespace        *string `json:"namespace,omitempty" flag:"namespace" jsonschema:"the new reverse-DNS namespace: every meta URI's authority changes with it, the identities stay"`
	SchemaorgVersion *string `json:"schemaorg_version,omitempty" flag:"schemaorg-version" jsonschema:"the schema.org release to pin, e.g. 30.1"`
	DryRun           bool    `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing"`
}

// ProjectEdit changes the project's settings.
func ProjectEdit() Op[ProjectEditIn, EditOut] {
	return Op[ProjectEditIn, EditOut]{
		Meta: Meta{Name: "project.edit", Path: []string{"project", "edit"},
			Summary: "Change the project's name, namespace (rewriting every meta URI) or pinned schema.org release"},
		Run: runProjectEdit,
	}
}

func runProjectEdit(ctx context.Context, d Deps, in ProjectEditIn) (Result[EditOut], error) {
	if in.Name == nil && in.Namespace == nil && in.SchemaorgVersion == nil {
		return Result[EditOut]{}, usage(CodeNothingToChange, "give at least one of name, namespace and schemaorg_version", "")
	}
	var name *string
	if in.Name != nil {
		n := strings.TrimSpace(*in.Name)
		name = &n
	}
	if err := checkProjectIdentity(name, in.Namespace, in.SchemaorgVersion, func(field string) string {
		switch field {
		case "namespace":
			return "domainforge project edit --namespace com.example.checkout"
		case "version":
			return "domainforge project edit --schemaorg-version " + DefaultSchemaorgVersion
		}
		return "domainforge project edit --name Checkout"
	}); err != nil {
		return Result[EditOut]{}, err
	}
	e, err := edit(ctx, d, editOpts{dryRun: in.DryRun}, func(p *model.Project) error {
		if in.Name != nil {
			p.Name = strings.TrimSpace(*in.Name)
		}
		if in.Namespace != nil {
			p.Namespace = *in.Namespace
		}
		if in.SchemaorgVersion != nil {
			p.SchemaorgVersion = *in.SchemaorgVersion
		}
		return nil
	})
	if err != nil {
		return Result[EditOut]{}, err
	}
	res := e.result(in.DryRun, ActionUpdated, ElementRef{Kind: "project", Label: "project " + e.p.Name, URI: model.ProjectURI(e.p),
		Paths: []string{model.ProjectFile}}, nil, []string{"domainforge project show"})
	if !in.DryRun && e.changed && d.Projects != nil && d.ProjectDir != "" {
		name := e.p.Name
		if _, _, err := d.Projects.Update(ctx, d.ProjectDir, func(x *ProjectEntry) { x.Name = name }); err != nil {
			res.Problems = append(res.Problems, contract.Problem{Code: CodeProjectsUnreadable, Severity: contract.SeverityWarning,
				Message: "the list of projects still has the old name: " + firstMessage(err)})
		}
	}
	return res, nil
}

// projectNameRefuses is a rune a project name may not hold: a control
// character or a line break (model.ControlRune, model.LineBreakRune: the
// Unicode line and paragraph separators too). Format characters (Cf) are
// allowed: the zero-width joiner and non-joiner are part of how some
// names are written (emoji sequences, Persian).
func projectNameRefuses(r rune) bool { return model.ControlRune(r) || model.LineBreakRune(r) }

// checkProjectIdentity checks the parts of a project's identity that are
// given (nil skips one) for init, project edit and project duplicate, so
// they refuse alike: a name that is empty, has control characters or line
// breaks, or is longer than model.MaxNameLen bytes is project.bad_name; a
// namespace that is not reverse-DNS project.bad_namespace; a schema.org
// release that is not digits and dots project.bad_version (all exit 2).
// hint gives the hint for "name", "namespace" or "version".
func checkProjectIdentity(name, namespace, version *string, hint func(field string) string) error {
	if name != nil {
		n := *name
		switch {
		case n == "":
			return usage(CodeProjectBadName, "the project needs a name", hint("name"))
		case strings.ContainsFunc(n, projectNameRefuses) || !utf8.ValidString(n):
			return usage(CodeProjectBadName, fmt.Sprintf("the project name %q has control characters or line breaks", n), hint("name"))
		case len(n) > model.MaxNameLen:
			return usage(CodeProjectBadName, fmt.Sprintf("the project name is longer than %d bytes", model.MaxNameLen), hint("name"))
		}
	}
	if namespace != nil && !model.IsNamespace(*namespace) {
		return usage(CodeProjectBadNamespace,
			fmt.Sprintf("the namespace %q must be reverse-DNS style, like com.example.checkout", *namespace), hint("namespace"))
	}
	if version != nil && !isVersion(*version) {
		return usage(CodeProjectBadVersion,
			fmt.Sprintf("%q is not a schema.org release; give digits and dots, like 30.1", *version), hint("version"))
	}
	return nil
}
