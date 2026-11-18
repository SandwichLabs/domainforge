package core

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"reflect"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/diff"
	"github.com/SandwichLabs/domainforge/internal/gen"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// The project commands manage projects as a whole: the list of known
// projects (project list|open|archive|unarchive|forget, the registry seam
// Deps.Projects), one project's summary (project show), its settings
// (project edit, through edit like any write), a copy with new identities
// (project duplicate: init and apply as one plan) and removing its files
// (project delete). They are CLI only: an agent works inside one project.

// Codes of the project commands.
const (
	CodeConfirmName  = "project.confirm_name"  // delete's confirmation name is not the project's (exit 2)
	CodeForeignFiles = "project.foreign_files" // delete found files DomainForge did not write (exit 5)
	CodeLinkedFiles  = "project.linked_files"  // delete found a symbolic link among the project's files (exit 5)
)

// ProjectInfo is one registered project as project list shows it.
type ProjectInfo struct {
	Path       string `json:"path" jsonschema:"the project directory, absolute"`
	Name       string `json:"name" jsonschema:"the project's name when it was last seen"`
	LastOpened string `json:"last_opened" jsonschema:"when it was last opened, RFC 3339"`
	Archived   bool   `json:"archived" jsonschema:"archived: kept in the list, opened read-only in the TUI"`
	Exists     bool   `json:"exists" jsonschema:"the directory still holds a domainforge.yaml (checked without loading it)"`
}

// ProjectListOut is the list of known projects.
type ProjectListOut struct {
	Projects []ProjectInfo `json:"projects" jsonschema:"the registered projects, most recently opened first"`
}

// ProjectList lists the registered projects.
func ProjectList() Op[EmptyIn, ProjectListOut] {
	return Op[EmptyIn, ProjectListOut]{
		Meta: Meta{Name: "project.list", Path: []string{"project", "list"}, ReadOnly: true,
			Summary: "List the projects you have created or opened, most recent first"},
		Run: func(ctx context.Context, d Deps, _ EmptyIn) (Result[ProjectListOut], error) {
			reg, err := needProjects(d)
			if err != nil {
				return Result[ProjectListOut]{}, err
			}
			l, err := reg.List(ctx)
			if err != nil {
				return Result[ProjectListOut]{}, err
			}
			out := ProjectListOut{Projects: []ProjectInfo{}}
			for _, e := range l.Entries {
				out.Projects = append(out.Projects, ProjectInfo{Path: e.Path, Name: e.Name, LastOpened: e.LastOpened,
					Archived: e.Archived, Exists: hasProjectFile(d, e.Path)})
			}
			probs := l.Problems
			if probs == nil {
				probs = []contract.Problem{}
			}
			return Result[ProjectListOut]{Data: out, Problems: probs, Next: []string{"domainforge project show <dir>"}}, nil
		},
	}
}

// hasProjectFile reports whether dir holds domainforge.yaml: a stat, never
// a load, so listing many projects stays cheap.
func hasProjectFile(d Deps, dir string) bool {
	if d.OpenFiles == nil {
		return false
	}
	at, done, err := atDir(d, dir, false)
	if err != nil {
		return false
	}
	defer done()
	files, err := at.Files()
	if err != nil {
		return false
	}
	info, err := fs.Stat(files, model.ProjectFile)
	return err == nil && info.Mode().IsRegular()
}

// ProjectShowIn is the input to project show.
type ProjectShowIn struct {
	Dir string `json:"dir,omitempty" arg:"dir" jsonschema:"the project directory (default: the project here)"`
}

// ProjectCounts counts a project's elements.
type ProjectCounts struct {
	Contexts     int `json:"contexts" jsonschema:"bounded contexts"`
	Objects      int `json:"objects" jsonschema:"objects in every context"`
	Machines     int `json:"machines" jsonschema:"state machines (lifecycles)"`
	Flows        int `json:"flows" jsonschema:"flows (use cases)"`
	Rules        int `json:"rules" jsonschema:"business rules"`
	Terms        int `json:"terms" jsonschema:"glossary terms"`
	Requirements int `json:"requirements" jsonschema:"requirements"`
}

// ProjectGeneration is the last generation gen/.manifest records.
type ProjectGeneration struct {
	Files int    `json:"files" jsonschema:"generated files the manifest lists"`
	At    string `json:"at" jsonschema:"when the manifest was last written, RFC 3339"`
}

// ProjectGenerator is a generator target and whether gen all runs it.
type ProjectGenerator struct {
	Name    string `json:"name" jsonschema:"the target: openapi or jsonschema"`
	Enabled bool   `json:"enabled" jsonschema:"gen all runs it"`
}

// ProjectShowOut summarises one project.
type ProjectShowOut struct {
	Path             string             `json:"path" jsonschema:"the project directory, as given"`
	Name             string             `json:"name" jsonschema:"the project's name"`
	Namespace        string             `json:"namespace" jsonschema:"the authority of every meta URI"`
	SchemaorgVersion string             `json:"schemaorg_version" jsonschema:"the pinned schema.org release"`
	URI              string             `json:"uri" jsonschema:"the project's meta URI"`
	Counts           ProjectCounts      `json:"counts" jsonschema:"the model's elements"`
	Problems         Totals             `json:"problems" jsonschema:"validate's problems, by severity"`
	Generation       *ProjectGeneration `json:"generation" jsonschema:"the last generation (gen/.manifest); null when there is none"`
	Generators       []ProjectGenerator `json:"generators" jsonschema:"the generator targets and whether gen all runs them"`
	Registered       bool               `json:"registered" jsonschema:"in the list of projects"`
	Archived         bool               `json:"archived" jsonschema:"archived in the list of projects"`
	LastOpened       string             `json:"last_opened" jsonschema:"when it was last opened, RFC 3339; empty when not registered"`
}

// ProjectShow summarises a project: its settings, counts, problems and
// last generation.
func ProjectShow() Op[ProjectShowIn, ProjectShowOut] {
	return Op[ProjectShowIn, ProjectShowOut]{
		Meta: Meta{Name: "project.show", Path: []string{"project", "show"}, ReadOnly: true,
			Summary: "Summarise a project: settings, element counts, problems and the last generation"},
		Run: runProjectShow,
	}
}

func runProjectShow(ctx context.Context, d Deps, in ProjectShowIn) (Result[ProjectShowOut], error) {
	at, done, err := atDir(d, in.Dir, false)
	if err != nil {
		return Result[ProjectShowOut]{}, err
	}
	defer done()
	p, files, err := loadProject(at)
	if err != nil {
		return Result[ProjectShowOut]{}, err
	}
	out := ProjectShowOut{Path: projectDir(d, in.Dir), Name: p.Name, Namespace: p.Namespace, SchemaorgVersion: p.SchemaorgVersion,
		URI: model.ProjectURI(p), Counts: countProject(p), Generators: []ProjectGenerator{}}
	out.Problems.Errors, out.Problems.Warnings, out.Problems.Info = countSeverities(validateProject(ctx, at, p))
	if man := gen.ReadManifest(files); man != nil {
		g := &ProjectGeneration{Files: len(man.Files)}
		if info, err := fs.Stat(files, gen.ManifestFile); err == nil {
			g.At = info.ModTime().UTC().Format(time.RFC3339)
		}
		out.Generation = g
	}
	if cfgs, err := gen.Resolve(p, nil); err == nil {
		for _, c := range cfgs {
			out.Generators = append(out.Generators, ProjectGenerator{Name: c.Target.Name, Enabled: c.Enabled})
		}
	}
	if d.Projects != nil && out.Path != "" {
		if e, ok, err := d.Projects.Find(out.Path); err == nil && ok {
			out.Registered, out.Archived, out.LastOpened = true, e.Archived, e.LastOpened
		}
	}
	return Result[ProjectShowOut]{Data: out, Next: []string{"domainforge validate", "domainforge gen diff"}}, nil
}

func countProject(p *model.Project) ProjectCounts {
	c := ProjectCounts{Contexts: len(p.Contexts), Terms: len(p.Glossary), Requirements: len(p.Requirements)}
	for _, x := range p.Contexts {
		c.Objects += len(x.Objects)
		c.Flows += len(x.Flows)
		for _, o := range x.Objects {
			c.Machines += len(o.Machines)
			c.Rules += len(o.Rules)
		}
	}
	return c
}

// ProjectRegIn names a project directory, for the list's commands.
type ProjectRegIn struct {
	Dir    string `json:"dir" arg:"dir" jsonschema:"the project directory"`
	DryRun bool   `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"report the change to the list of projects without making it"`
}

// ProjectRegOut reports a change to the list of projects.
type ProjectRegOut struct {
	Path       string `json:"path" jsonschema:"the directory, as given"`
	Name       string `json:"name" jsonschema:"the project's name in the list; empty when it is not there"`
	Registered bool   `json:"registered" jsonschema:"in the list after the change"`
	Archived   bool   `json:"archived" jsonschema:"archived after the change"`
	Changed    bool   `json:"changed" jsonschema:"the list changed (open always moves the project to the front)"`
	DryRun     bool   `json:"dry_run" jsonschema:"true when the list was not changed"`
}

// ProjectOpen records a project as opened now.
func ProjectOpen() Op[ProjectRegIn, ProjectRegOut] {
	return Op[ProjectRegIn, ProjectRegOut]{
		Meta: Meta{Name: "project.open", Path: []string{"project", "open"},
			Summary: "Add a project to the list of projects as opened now (what the TUI does when it opens one)"},
		Run: func(_ context.Context, d Deps, in ProjectRegIn) (Result[ProjectRegOut], error) {
			reg, err := needProjects(d)
			if err != nil {
				return Result[ProjectRegOut]{}, err
			}
			p, err := loadAt(d, in.Dir)
			if err != nil {
				return Result[ProjectRegOut]{}, err
			}
			e, _, err := reg.Find(in.Dir)
			if err != nil {
				return Result[ProjectRegOut]{}, err
			}
			if !in.DryRun {
				if e, err = reg.Touch(in.Dir, p.Name); err != nil {
					return Result[ProjectRegOut]{}, err
				}
			}
			out := ProjectRegOut{Path: in.Dir, Name: p.Name, Registered: true, Archived: e.Archived, Changed: true, DryRun: in.DryRun}
			return Result[ProjectRegOut]{Data: out, Next: []string{"domainforge project list"}}, nil
		},
	}
}

// loadAt loads the project in dir.
func loadAt(d Deps, dir string) (*model.Project, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, usage("project.bad_dir", "give the project directory", "domainforge project list")
	}
	at, done, err := atDir(d, dir, false)
	if err != nil {
		return nil, err
	}
	defer done()
	p, _, err := loadProject(at)
	return p, err
}

// ProjectArchive archives a registered project.
func ProjectArchive() Op[ProjectRegIn, ProjectRegOut] { return archiveOp(true) }

// ProjectUnarchive brings an archived project back.
func ProjectUnarchive() Op[ProjectRegIn, ProjectRegOut] { return archiveOp(false) }

func archiveOp(on bool) Op[ProjectRegIn, ProjectRegOut] {
	verb, summary := "unarchive", "Bring an archived project back to the list's active projects"
	if on {
		verb, summary = "archive", "Archive a project in the list of projects: kept, dimmed and opened read-only in the TUI (reversible)"
	}
	return Op[ProjectRegIn, ProjectRegOut]{
		Meta: Meta{Name: "project." + verb, Path: []string{"project", verb}, Summary: summary},
		Run: func(_ context.Context, d Deps, in ProjectRegIn) (Result[ProjectRegOut], error) {
			reg, err := needProjects(d)
			if err != nil {
				return Result[ProjectRegOut]{}, err
			}
			e, ok, err := reg.Find(in.Dir)
			if err != nil {
				return Result[ProjectRegOut]{}, err
			}
			if !ok {
				return Result[ProjectRegOut]{}, notRegistered(in.Dir)
			}
			changed := e.Archived != on
			if changed && !in.DryRun {
				if e, ok, err = reg.Update(in.Dir, func(e *ProjectEntry) { e.Archived = on }); err != nil {
					return Result[ProjectRegOut]{}, err
				} else if !ok {
					return Result[ProjectRegOut]{}, notRegistered(in.Dir)
				}
			}
			next := "domainforge project unarchive " + quote(in.Dir)
			if !on {
				next = "domainforge project archive " + quote(in.Dir)
			}
			out := ProjectRegOut{Path: in.Dir, Name: e.Name, Registered: true, Archived: on, Changed: changed, DryRun: in.DryRun}
			return Result[ProjectRegOut]{Data: out, Next: []string{next}}, nil
		},
	}
}

func notRegistered(dir string) error {
	return contract.Fail(contract.ExitNotFound, CodeProjectsNotRegistered,
		dir+" is not in the list of projects", "domainforge project open "+quote(dir))
}

// ProjectForget removes a project from the list, leaving its files.
func ProjectForget() Op[ProjectRegIn, ProjectRegOut] {
	return Op[ProjectRegIn, ProjectRegOut]{
		Meta: Meta{Name: "project.forget", Path: []string{"project", "forget"},
			Summary: "Remove a project from the list of projects; its files stay"},
		Run: func(_ context.Context, d Deps, in ProjectRegIn) (Result[ProjectRegOut], error) {
			reg, err := needProjects(d)
			if err != nil {
				return Result[ProjectRegOut]{}, err
			}
			e, ok, err := reg.Find(in.Dir)
			if err != nil {
				return Result[ProjectRegOut]{}, err
			}
			if ok && !in.DryRun {
				if ok, err = reg.Forget(in.Dir); err != nil {
					return Result[ProjectRegOut]{}, err
				}
			}
			out := ProjectRegOut{Path: in.Dir, Name: e.Name, Changed: ok, DryRun: in.DryRun}
			return Result[ProjectRegOut]{Data: out, Next: []string{"domainforge project open " + quote(in.Dir)}}, nil
		},
	}
}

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
	if in.Name != nil {
		if err := checkProjectName(strings.TrimSpace(*in.Name), "domainforge project edit --name Checkout"); err != nil {
			return Result[EditOut]{}, err
		}
	}
	if in.Namespace != nil && !model.IsNamespace(*in.Namespace) {
		return Result[EditOut]{}, usage("project.bad_namespace",
			fmt.Sprintf("the namespace %q must be reverse-DNS style, like com.example.checkout", *in.Namespace),
			"domainforge project edit --namespace com.example.checkout")
	}
	if in.SchemaorgVersion != nil && !isVersion(*in.SchemaorgVersion) {
		return Result[EditOut]{}, usage("project.bad_version",
			fmt.Sprintf("%q is not a schema.org release; give digits and dots, like 30.1", *in.SchemaorgVersion),
			"domainforge project edit --schemaorg-version "+DefaultSchemaorgVersion)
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
		if _, _, err := d.Projects.Update(d.ProjectDir, func(x *ProjectEntry) { x.Name = name }); err != nil {
			res.Problems = append(res.Problems, contract.Problem{Code: CodeProjectsUnreadable, Severity: contract.SeverityWarning,
				Message: "the list of projects still has the old name: " + firstMessage(err)})
		}
	}
	return res, nil
}

// checkProjectName refuses an empty name or one with control characters.
func checkProjectName(name, hint string) error {
	if name == "" {
		return usage("init.bad_name", "the project needs a name", hint)
	}
	if strings.IndexFunc(name, func(r rune) bool { return r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) }) >= 0 || !utf8.ValidString(name) {
		return usage("init.bad_name", fmt.Sprintf("the project name %q has control characters or line breaks", name), hint)
	}
	if len(name) > model.MaxNameLen {
		return usage("init.bad_name", fmt.Sprintf("the project name is longer than %d bytes", model.MaxNameLen), hint)
	}
	return nil
}

// ProjectDuplicateIn is the input to project duplicate.
type ProjectDuplicateIn struct {
	Source string `json:"source" arg:"source" jsonschema:"the project to copy"`
	Dest   string `json:"dest" arg:"dest" jsonschema:"the directory for the copy: made if missing, and it must hold no project"`
	Name   string `json:"name,omitempty" flag:"name" jsonschema:"the copy's name (default: the source's name and Copy); its namespace is com.example.<name in kebab-case>"`
	DryRun bool   `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the files the copy would write, without writing them"`
}

// ProjectDuplicateOut reports a copy.
type ProjectDuplicateOut struct {
	Source           string       `json:"source" jsonschema:"the project copied"`
	Path             string       `json:"path" jsonschema:"the copy's directory"`
	Name             string       `json:"name" jsonschema:"the copy's name"`
	Namespace        string       `json:"namespace" jsonschema:"the copy's namespace"`
	SchemaorgVersion string       `json:"schemaorg_version" jsonschema:"the pinned schema.org release, the source's"`
	URI              string       `json:"uri" jsonschema:"the copy's meta URI"`
	DryRun           bool         `json:"dry_run" jsonschema:"true when nothing was written"`
	Files            []FileChange `json:"files" jsonschema:"files written in the copy's directory, or that would be"`
}

// ProjectDuplicate copies a project's model into a new project.
func ProjectDuplicate() Op[ProjectDuplicateIn, ProjectDuplicateOut] {
	return Op[ProjectDuplicateIn, ProjectDuplicateOut]{
		Meta: Meta{Name: "project.duplicate", Path: []string{"project", "duplicate"},
			Summary: "Copy a project's model into a new project with new identities (never its generated files)"},
		Run: runProjectDuplicate,
	}
}

func runProjectDuplicate(ctx context.Context, d Deps, in ProjectDuplicateIn) (Result[ProjectDuplicateOut], error) {
	if strings.TrimSpace(in.Dest) == "" {
		return Result[ProjectDuplicateOut]{}, usage("project.bad_dir", "give the directory for the copy", "domainforge project duplicate . ../copy")
	}
	src, err := loadAt(d, in.Source)
	if err != nil {
		return Result[ProjectDuplicateOut]{}, err
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = src.Name + " Copy"
	}
	hint := "domainforge project duplicate " + quote(in.Source) + " " + quote(in.Dest) + " --name Copy"
	if err := checkProjectName(name, hint); err != nil {
		return Result[ProjectDuplicateOut]{}, err
	}
	k := model.Kebab(name)
	if k == "" {
		return Result[ProjectDuplicateOut]{}, usage("init.bad_namespace",
			fmt.Sprintf("no namespace can be made from the name %q; give another name", name), hint)
	}
	ns := "com.example." + k
	doc := model.Export(src)
	doc.Project, doc.Meta = nil, nil
	stripIdentities(reflect.ValueOf(doc))

	var files Files
	at, done, err := atDir(d, in.Dest, !in.DryRun)
	switch {
	case err == nil:
		defer done()
		if files, err = needFiles(at); err != nil {
			return Result[ProjectDuplicateOut]{}, err
		}
	case in.DryRun && contract.ExitCode(err) == contract.ExitNotFound:
		files = noFiles{} // the directory does not exist yet: nothing in the way
	default:
		return Result[ProjectDuplicateOut]{}, err
	}
	switch existing, err := model.Load(files); {
	case err == nil:
		return Result[ProjectDuplicateOut]{}, contract.Fail(contract.ExitConflict, "project.exists",
			fmt.Sprintf("%s already holds the project %s", in.Dest, existing.Name), "domainforge project duplicate "+quote(in.Source)+" <an empty directory>")
	case !isProblem(err, model.CodeProjectNotFound):
		return Result[ProjectDuplicateOut]{}, err
	}
	if probs := strayModelFiles(files); len(probs) > 0 {
		return Result[ProjectDuplicateOut]{}, &contract.Error{Exit: contract.ExitConflict, Problems: probs}
	}
	p := &model.Project{Name: name, Namespace: ns, SchemaorgVersion: src.SchemaorgVersion}
	changes, err := createProject(ctx, d, files, p, doc, in.DryRun)
	if err != nil {
		return Result[ProjectDuplicateOut]{}, err
	}
	var probs []contract.Problem
	if !in.DryRun {
		probs = register(d, in.Dest, name)
	}
	return Result[ProjectDuplicateOut]{
		Data: ProjectDuplicateOut{Source: in.Source, Path: in.Dest, Name: name, Namespace: ns, SchemaorgVersion: p.SchemaorgVersion,
			URI: model.ProjectURI(p), DryRun: in.DryRun, Files: changes},
		Problems: probs, Next: []string{"domainforge validate --project " + quote(in.Dest)},
	}, nil
}

// stripIdentities clears every meta: of an export document (each
// element's *model.DocMeta), so applying it mints new identities. It walks
// the document's structs and lists, never maps (rule case payloads).
func stripIdentities(v reflect.Value) {
	switch v.Kind() {
	case reflect.Pointer:
		if !v.IsNil() {
			stripIdentities(v.Elem())
		}
	case reflect.Slice:
		for i := range v.Len() {
			stripIdentities(v.Index(i))
		}
	case reflect.Struct:
		meta := reflect.TypeFor[*model.DocMeta]()
		for i := range v.NumField() {
			f := v.Field(i)
			if !v.Type().Field(i).IsExported() {
				continue
			}
			if f.Type() == meta {
				f.SetZero()
				continue
			}
			stripIdentities(f)
		}
	}
}

// noFiles is a directory that does not exist yet, for a dry run: nothing
// reads, and nothing may be written.
type noFiles struct{}

func (noFiles) Open(name string) (fs.File, error) {
	return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
}
func (noFiles) ReadFile(name string) ([]byte, error) {
	return nil, &fs.PathError{Op: "read", Path: name, Err: fs.ErrNotExist}
}
func (noFiles) WriteFile(string, []byte) error { return errors.ErrUnsupported }
func (noFiles) WriteNew(string, []byte) error  { return errors.ErrUnsupported }
func (noFiles) Rename(string, string) error    { return errors.ErrUnsupported }
func (noFiles) Remove(string) error            { return errors.ErrUnsupported }

// ProjectDeleteIn is the input to project delete.
type ProjectDeleteIn struct {
	Dir         string `json:"dir" arg:"dir" jsonschema:"the project directory"`
	ConfirmName string `json:"confirm_name,omitempty" flag:"confirm-name" jsonschema:"the project's name, typed to confirm"`
	DryRun      bool   `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"list the files it would remove, without removing them"`
	Yes         bool   `json:"yes,omitempty" flag:"yes" jsonschema:"confirm: the project's files are removed"`
}

// ProjectDeleteOut reports a deleted project.
type ProjectDeleteOut struct {
	Path      string       `json:"path" jsonschema:"the project directory, as given"`
	Name      string       `json:"name" jsonschema:"the project's name"`
	DryRun    bool         `json:"dry_run" jsonschema:"true when nothing was removed"`
	Files     []FileChange `json:"files" jsonschema:"the files removed (domainforge.yaml updated instead when it holds other settings), or that would be"`
	Dirs      []string     `json:"dirs" jsonschema:"directories removed because they were left empty, or that would be"`
	Forgotten bool         `json:"forgotten" jsonschema:"it was removed from the list of projects"`
}

// ProjectDelete removes a project's files: only those DomainForge owns.
func ProjectDelete() Op[ProjectDeleteIn, ProjectDeleteOut] {
	return Op[ProjectDeleteIn, ProjectDeleteOut]{
		Meta: Meta{Name: "project.delete", Path: []string{"project", "delete"}, Destructive: true,
			Summary: "Delete a project's files (the model files, and the generated files its manifest lists), only if nothing else is among them"},
		Run: runProjectDelete,
	}
}

// project delete is the third write besides init and project restore that
// does not go through edit: it removes the project rather than changing
// the model. It removes only what DomainForge owns: the files model.Load
// read (domainforge.yaml, the glossary, the requirements, contexts/**),
// gen/.manifest and the files under gen/ it lists, then the directories
// that left empty. domainforge.yaml loses only project:, meta: and gen:
// when it holds other settings. It refuses, listing them, when contexts/
// or gen/ hold anything else (project.foreign_files) or when any of those
// paths is a symbolic link (project.linked_files), and when the project
// does not load (fix it first, or remove the files by hand).
func runProjectDelete(_ context.Context, d Deps, in ProjectDeleteIn) (Result[ProjectDeleteOut], error) {
	if strings.TrimSpace(in.Dir) == "" {
		return Result[ProjectDeleteOut]{}, usage("project.bad_dir", "give the project directory", "domainforge project list")
	}
	at, done, err := atDir(d, in.Dir, false)
	if err != nil {
		return Result[ProjectDeleteOut]{}, err
	}
	defer done()
	p, files, err := loadProject(at)
	if err != nil {
		return Result[ProjectDeleteOut]{}, err
	}
	pl, err := planDelete(files, p)
	if err != nil {
		return Result[ProjectDeleteOut]{}, err
	}
	confirm := "domainforge project delete " + quote(in.Dir) + " --yes --confirm-name " + quote(p.Name)
	if !in.DryRun && !in.Yes {
		n := len(pl.changes)
		return Result[ProjectDeleteOut]{}, usage(CodeConfirmRequired,
			fmt.Sprintf("deleting project %s removes %d %s: confirm, and type the project's name", p.Name, n, plural(n, "file", "files")), confirm)
	}
	if !in.DryRun && in.ConfirmName != p.Name {
		return Result[ProjectDeleteOut]{}, usage(CodeConfirmName,
			fmt.Sprintf("the name typed to confirm (%q) is not the project's name, %q", in.ConfirmName, p.Name), confirm)
	}
	dirs := slices.Sorted(slices.Values(pl.dirs))
	out := ProjectDeleteOut{Path: in.Dir, Name: p.Name, DryRun: in.DryRun, Files: pl.changes, Dirs: dirs}
	if in.DryRun {
		return Result[ProjectDeleteOut]{Data: out, Next: []string{confirm}}, nil
	}
	if err := pl.apply(files); err != nil {
		return Result[ProjectDeleteOut]{}, err
	}
	for i := range out.Files {
		out.Files[i].Diff = ""
	}
	out.Dirs = pl.removedDirs(files)
	var probs []contract.Problem
	if d.Projects != nil {
		ok, err := d.Projects.Forget(in.Dir)
		if err != nil {
			probs = append(probs, contract.Problem{Code: CodeProjectsUnreadable, Severity: contract.SeverityWarning,
				Message: "the files are gone, but the list of projects still has it: " + firstMessage(err)})
		}
		out.Forgotten = ok
	}
	return Result[ProjectDeleteOut]{Data: out, Problems: probs, Next: []string{}}, nil
}

// deletePlan is what project delete removes.
type deletePlan struct {
	changes []FileChange // the removals, and domainforge.yaml's update when it keeps other settings
	rest    []byte       // domainforge.yaml without the model sections; nil: removed
	dirs    []string     // directories under contexts/ and gen/ (and they), deepest first
}

func planDelete(files Files, p *model.Project) (*deletePlan, error) {
	top, err := fs.ReadDir(files, ".")
	if err != nil {
		return nil, contract.Fail(contract.ExitUnavailable, model.CodeUnreadable, "cannot list the project directory: "+err.Error(), "")
	}
	kinds := map[string]fs.FileMode{}
	for _, e := range top {
		kinds[e.Name()] = e.Type()
	}
	owned := ownedFiles(files, p, kinds)
	pl := &deletePlan{}
	present, links, foreign, err := pl.scan(files, owned, kinds)
	if err != nil {
		return nil, err
	}
	if len(links) > 0 {
		return nil, refuseDelete(CodeLinkedFiles, links, " is a symbolic link; delete removes only regular files, and never through a link",
			"remove the link by hand, then delete again")
	}
	if len(foreign) > 0 {
		return nil, refuseDelete(CodeForeignFiles, foreign, " was not written by DomainForge; delete removes only the project's own files",
			"move it out of the project, then delete again")
	}
	if err := pl.plan(files, present); err != nil {
		return nil, err
	}
	slices.SortFunc(pl.dirs, func(a, b string) int {
		if c := strings.Count(b, "/") - strings.Count(a, "/"); c != 0 {
			return c
		}
		return strings.Compare(a, b)
	})
	return pl, nil
}

// ownedFiles are the files project delete may remove: those model.Load
// read, and when gen/ is a directory, gen/.manifest and the files under
// gen/ it lists (a manifest that does not read vouches for nothing).
func ownedFiles(files Files, p *model.Project, kinds map[string]fs.FileMode) map[string]bool {
	owned := map[string]bool{}
	for _, f := range p.Files() {
		owned[f] = true
	}
	if man := gen.ReadManifest(files); man != nil && kinds["gen"].IsDir() && kinds["gen"]&fs.ModeSymlink == 0 {
		owned[gen.ManifestFile] = true
		for _, e := range man.Files {
			if strings.HasPrefix(e.Path, "gen/") {
				owned[e.Path] = true
			}
		}
	}
	return owned
}

// scan walks contexts/ and gen/ without following links: the owned files
// there, the links (anywhere among the project's paths) and everything
// else (foreign); it records the directories.
func (pl *deletePlan) scan(files Files, owned map[string]bool, kinds map[string]fs.FileMode) (present map[string]bool, links, foreign []string, err error) {
	present = map[string]bool{}
	for _, name := range []string{model.ProjectFile, model.GlossaryFile, model.RequirementsFile, model.ContextsDir, "gen"} {
		switch k := kinds[name]; {
		case k&fs.ModeSymlink != 0:
			links = append(links, name)
		case owned[name] && k.IsRegular():
			present[name] = true
		}
	}
	for _, root := range []string{model.ContextsDir, "gen"} {
		if k, ok := kinds[root]; !ok || !k.IsDir() || k&fs.ModeSymlink != 0 {
			continue
		}
		werr := fs.WalkDir(files, root, func(name string, e fs.DirEntry, err error) error {
			switch {
			case err != nil:
				return err
			case e.IsDir():
				pl.dirs = append(pl.dirs, name)
			case e.Type()&fs.ModeSymlink != 0:
				links = append(links, name)
			case !e.Type().IsRegular() || !owned[name]:
				foreign = append(foreign, name)
			default:
				present[name] = true
			}
			return nil
		})
		if werr != nil {
			return nil, nil, nil, contract.Fail(contract.ExitUnavailable, model.CodeUnreadable, "cannot list "+root+": "+werr.Error(), "")
		}
	}
	return present, links, foreign, nil
}

// plan lists each present file's removal (domainforge.yaml's update when
// it keeps other settings), with its diff.
func (pl *deletePlan) plan(files Files, present map[string]bool) error {
	names := make([]string, 0, len(present))
	for n := range present {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		old, err := fs.ReadFile(files, n)
		if err != nil {
			return contract.Fail(contract.ExitUnavailable, model.CodeUnreadable, "cannot read "+n+": "+err.Error(), "")
		}
		var data []byte
		op := model.OpDelete
		if n == model.ProjectFile {
			if pl.rest, err = model.StripModelSections(old); err != nil {
				return err
			}
			if pl.rest != nil {
				op, data = model.OpUpdate, pl.rest
			}
		}
		newName := "/dev/null"
		if data != nil {
			newName = "b/" + n
		}
		f := diff.Compute("a/"+n, newName, old, data)
		pl.changes = append(pl.changes, FileChange{Op: op, Path: n, Added: f.Added, Removed: f.Removed, Diff: f.Unified(), Old: old, New: data})
	}
	return nil
}

func refuseDelete(code string, paths []string, why, hint string) error {
	sort.Strings(paths)
	probs := make([]contract.Problem, 0, len(paths))
	for _, p := range paths {
		probs = append(probs, contract.Problem{Code: code, Severity: contract.SeverityError, Location: p, Message: p + why, Hint: hint})
	}
	return &contract.Error{Exit: contract.ExitConflict, Problems: probs}
}

// apply writes domainforge.yaml's remainder (a temporary file renamed over
// it), then removes the files, then the directories left empty.
func (pl *deletePlan) apply(files Files) error {
	for _, c := range pl.changes {
		if c.Op != model.OpUpdate {
			continue
		}
		tmp, err := model.WriteTemp(files, c.Path, c.New)
		if err != nil {
			return contract.Fail(contract.ExitUnavailable, model.CodeUnreadable, "cannot write "+c.Path+": "+err.Error(), "")
		}
		if err := files.Rename(tmp, c.Path); err != nil {
			_ = files.Remove(tmp)
			return contract.Fail(contract.ExitUnavailable, model.CodeUnreadable, "cannot write "+c.Path+": "+err.Error(), "")
		}
	}
	for _, c := range pl.changes {
		if c.Op != model.OpDelete {
			continue
		}
		if err := files.Remove(c.Path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return contract.Fail(contract.ExitUnavailable, model.CodeUnreadable, "cannot remove "+c.Path+": "+err.Error(), "")
		}
	}
	for _, dir := range pl.dirs {
		_ = files.Remove(dir) // only an empty directory goes; one that is not is left
	}
	return nil
}

// removedDirs are the planned directories that are gone now.
func (pl *deletePlan) removedDirs(files Files) []string {
	out := []string{}
	for _, dir := range pl.dirs {
		if _, err := fs.Stat(files, dir); errors.Is(err, fs.ErrNotExist) {
			out = append(out, dir)
		}
	}
	slices.Sort(out)
	return out
}
