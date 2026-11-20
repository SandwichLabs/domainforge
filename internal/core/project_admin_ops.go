package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"path/filepath"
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
		Run: func(ctx context.Context, d Deps, in ProjectRegIn) (Result[ProjectRegOut], error) {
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
				if e, err = reg.Touch(ctx, in.Dir, p.Name); err != nil {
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
		Run: func(ctx context.Context, d Deps, in ProjectRegIn) (Result[ProjectRegOut], error) {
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
				if e, ok, err = reg.Update(ctx, in.Dir, func(e *ProjectEntry) { e.Archived = on }); err != nil {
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
		Run: func(ctx context.Context, d Deps, in ProjectRegIn) (Result[ProjectRegOut], error) {
			reg, err := needProjects(d)
			if err != nil {
				return Result[ProjectRegOut]{}, err
			}
			e, ok, err := reg.Find(in.Dir)
			if err != nil {
				return Result[ProjectRegOut]{}, err
			}
			if ok && !in.DryRun {
				if ok, err = reg.Forget(ctx, in.Dir); err != nil {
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
			return usage("project.bad_name", "the project needs a name", hint("name"))
		case strings.IndexFunc(n, func(r rune) bool { return r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) }) >= 0 || !utf8.ValidString(n):
			return usage("project.bad_name", fmt.Sprintf("the project name %q has control characters or line breaks", n), hint("name"))
		case len(n) > model.MaxNameLen:
			return usage("project.bad_name", fmt.Sprintf("the project name is longer than %d bytes", model.MaxNameLen), hint("name"))
		}
	}
	if namespace != nil && !model.IsNamespace(*namespace) {
		return usage("project.bad_namespace",
			fmt.Sprintf("the namespace %q must be reverse-DNS style, like com.example.checkout", *namespace), hint("namespace"))
	}
	if version != nil && !isVersion(*version) {
		return usage("project.bad_version",
			fmt.Sprintf("%q is not a schema.org release; give digits and dots, like 30.1", *version), hint("version"))
	}
	return nil
}

// ProjectDuplicateIn is the input to project duplicate.
type ProjectDuplicateIn struct {
	Source    string `json:"source" arg:"source" jsonschema:"the project to copy"`
	Dest      string `json:"dest" arg:"dest" jsonschema:"the directory for the copy: made if missing, and it must hold no project; not inside the source, nor the source inside it"`
	Name      string `json:"name,omitempty" flag:"name" jsonschema:"the copy's name (default: the source's name and Copy)"`
	Namespace string `json:"namespace,omitempty" flag:"namespace" jsonschema:"the copy's reverse-DNS namespace (default: the source's; the copy's identities are new either way)"`
	DryRun    bool   `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the files the copy would write, without writing them"`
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
			Summary: "Copy a project's model and generator settings into a new project with new identities (never its generated files)"},
		Run: runProjectDuplicate,
	}
}

// project duplicate copies the model (new identities), the pinned
// schema.org release and domainforge.yaml's gen: section; the namespace
// is the source's unless one is given. It checks everything with no
// directory made (a dry run on the destination as it is, or as an empty
// one), then makes the destination and writes; a write that fails removes
// the directories it made, when they are empty.
func runProjectDuplicate(ctx context.Context, d Deps, in ProjectDuplicateIn) (Result[ProjectDuplicateOut], error) {
	if strings.TrimSpace(in.Dest) == "" {
		return Result[ProjectDuplicateOut]{}, usage("project.bad_dir", "give the directory for the copy", "domainforge project duplicate . ../copy")
	}
	src, srcFile, err := loadWithFile(d, in.Source)
	if err != nil {
		return Result[ProjectDuplicateOut]{}, err
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = src.Name + " Copy"
	}
	hint := "domainforge project duplicate " + quote(in.Source) + " " + quote(in.Dest) + " --name Copy"
	var given *string
	if in.Namespace != "" {
		given = &in.Namespace
	}
	if err := checkProjectIdentity(&name, given, nil, func(string) string { return hint }); err != nil {
		return Result[ProjectDuplicateOut]{}, err
	}
	ns := src.Namespace
	if given != nil {
		ns = *given
	}
	if s, t := realPath(d, in.Source), realPath(d, in.Dest); nestedIn(t, s) || nestedIn(s, t) {
		return Result[ProjectDuplicateOut]{}, usage("project.nested",
			fmt.Sprintf("the copy's directory %s and the project %s are one inside the other; give a directory outside it", in.Dest, in.Source),
			"domainforge project duplicate "+quote(in.Source)+" ../"+model.Kebab(name))
	}
	seed, err := model.GenSection(srcFile)
	if err != nil {
		return Result[ProjectDuplicateOut]{}, err
	}
	build := func(dd Deps, files Files, dryRun bool) (*model.Project, []FileChange, error) {
		switch existing, err := model.Load(files); {
		case err == nil:
			return nil, nil, contract.Fail(contract.ExitConflict, "project.exists",
				fmt.Sprintf("%s already holds the project %s", in.Dest, existing.Name), "domainforge project duplicate "+quote(in.Source)+" <an empty directory>")
		case !isProblem(err, model.CodeProjectNotFound):
			return nil, nil, err
		}
		if probs := strayModelFiles(files); len(probs) > 0 {
			return nil, nil, &contract.Error{Exit: contract.ExitConflict, Problems: probs}
		}
		doc := model.Export(src)
		doc.Project, doc.Meta = nil, nil
		stripIdentities(reflect.ValueOf(doc))
		p := &model.Project{Name: name, Namespace: ns, SchemaorgVersion: src.SchemaorgVersion, Gen: model.Clone(src).Gen}
		p.SeedProjectFile(seed)
		changes, err := createProject(ctx, dd, files, p, doc, dryRun)
		return p, changes, err
	}

	// Everything is checked before a directory is made. A real run checks
	// with identities of its own, so the write mints what a dry run with
	// the same source would.
	check := d
	if !in.DryRun {
		check.IDs = model.SystemULIDs()
	}
	p, changes, err := withDest(check, in.Dest, func(files Files) (*model.Project, []FileChange, error) { return build(check, files, true) })
	if err != nil || in.DryRun {
		if err != nil {
			return Result[ProjectDuplicateOut]{}, err
		}
		return Result[ProjectDuplicateOut]{
			Data: ProjectDuplicateOut{Source: in.Source, Path: in.Dest, Name: name, Namespace: ns, SchemaorgVersion: p.SchemaorgVersion,
				URI: model.ProjectURI(p), DryRun: true, Files: changes},
			Next: []string{"domainforge project duplicate " + quote(in.Source) + " " + quote(in.Dest)},
		}, nil
	}
	at, done, err := atDir(d, in.Dest, true)
	if err != nil {
		return Result[ProjectDuplicateOut]{}, err
	}
	files, err := needFiles(at)
	if err == nil {
		p, changes, err = build(d, files, false)
	}
	if err != nil {
		done() // closed first: a directory is removed only once nothing holds it
		if files != nil {
			removeMade(files)
		}
		return Result[ProjectDuplicateOut]{}, err
	}
	done()
	probs := register(ctx, d, in.Dest, name)
	return Result[ProjectDuplicateOut]{
		Data: ProjectDuplicateOut{Source: in.Source, Path: in.Dest, Name: name, Namespace: ns, SchemaorgVersion: p.SchemaorgVersion,
			URI: model.ProjectURI(p), Files: changes},
		Problems: probs, Next: []string{"domainforge validate --project " + quote(in.Dest)},
	}, nil
}

// withDest runs f on the files of dir as it is, opened without making
// it; a directory that does not exist is an empty one (noFiles).
func withDest[T, U any](d Deps, dir string, f func(files Files) (T, U, error)) (T, U, error) {
	at, done, err := atDir(d, dir, false)
	if err != nil {
		if contract.ExitCode(err) == contract.ExitNotFound {
			return f(noFiles{})
		}
		var t T
		var u U
		return t, u, err
	}
	defer done()
	files, err := needFiles(at)
	if err != nil {
		var t T
		var u U
		return t, u, err
	}
	return f(files)
}

// DirMaker is Files opened with create that can remove the directories
// the opening made (natively: those that did not exist, deepest first,
// each only while empty), for a write that failed after making them.
type DirMaker interface {
	RemoveMade()
}

// removeMade removes the directories opening files made, if it can tell.
func removeMade(files Files) {
	if m, ok := files.(DirMaker); ok {
		m.RemoveMade()
	}
}

// loadWithFile loads the project in dir, with its domainforge.yaml as
// read.
func loadWithFile(d Deps, dir string) (*model.Project, []byte, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, nil, usage("project.bad_dir", "give the project directory", "domainforge project list")
	}
	at, done, err := atDir(d, dir, false)
	if err != nil {
		return nil, nil, err
	}
	defer done()
	p, files, err := loadProject(at)
	if err != nil {
		return nil, nil, err
	}
	data, err := fs.ReadFile(files, model.ProjectFile)
	if err != nil {
		return nil, nil, contract.Fail(contract.ExitUnavailable, model.CodeUnreadable, "cannot read "+model.ProjectFile+": "+err.Error(), "")
	}
	return p, data, nil
}

// realPath is dir's canonical name (Deps.RealPath), or its lexical clean.
func realPath(d Deps, dir string) string {
	if d.RealPath != nil {
		return d.RealPath(dir)
	}
	return filepath.Clean(dir)
}

// nestedIn reports whether dir is base or inside it (by path segments:
// /a/bc is not inside /a/b).
func nestedIn(dir, base string) bool {
	rel, err := filepath.Rel(base, dir)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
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
	Expect      string `json:"expect,omitempty" flag:"expect" jsonschema:"the digest a dry run reported: the delete refuses if the files to remove are no longer the ones it listed"`
	DryRun      bool   `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"list the files it would remove, without removing them"`
	Yes         bool   `json:"yes,omitempty" flag:"yes" jsonschema:"confirm: the project's files are removed"`
}

// ProjectDeleteOut reports a deleted project.
type ProjectDeleteOut struct {
	Path       string       `json:"path" jsonschema:"the project directory, as given"`
	Name       string       `json:"name" jsonschema:"the project's name"`
	DryRun     bool         `json:"dry_run" jsonschema:"true when nothing was removed"`
	Files      []FileChange `json:"files" jsonschema:"the files removed (domainforge.yaml updated instead when it holds other settings), or that would be"`
	Dirs       []string     `json:"dirs" jsonschema:"directories removed because they were left empty, or that would be"`
	Digest     string       `json:"digest" jsonschema:"a digest of the files and their contents; give it to expect so the delete removes exactly what the dry run listed"`
	LeftBehind []string     `json:"left_behind" jsonschema:"files outside gen/ the manifest lists that are not what generating this project gives now (edited, or never ours): left where they are"`
	Forgotten  bool         `json:"forgotten" jsonschema:"it was removed from the list of projects"`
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
// and the generated files: each file under gen/ that gen/.manifest lists
// (vetted like a generator's output) whose bytes still hash to what the
// manifest records, each listed file outside gen/ that also holds exactly
// what generating the project now gives at that path (anything else listed
// there is left in place and reported, left_behind), and the manifest; then the directories that left empty.
// domainforge.yaml loses only project:, meta: and gen: when it holds other
// settings. It refuses, listing them, when contexts/ or gen/ hold anything
// else (project.foreign_files), when a listed file was edited since it was
// generated (project.changed_files), when any of those paths is or passes
// through a symbolic link (project.linked_files), when the files are not
// those a dry run listed (expect; project.changed_since_dry_run), and when
// the project does not load (fix it first, or remove the files by hand).
//
// It removes in an order that keeps a partial failure retryable, the
// project loading whole at every step: first the outputs outside gen/,
// whose ownership needs the whole model to generate from, and if any of
// those fails it stops there (nothing else removed); then the files under
// gen/, the manifest (only once all of them went), each context's objects
// and flows, then its context.yaml (only once they went), the glossary and
// requirements, and domainforge.yaml last, only when everything else went.
// Past gen/ a failure does not stop it: what remains is reported
// (project.not_removed, exit 4) and running delete again finishes the job.
// Only then is the project forgotten from the list. A project that does not
// load is refused like any other: delete never removes what it did not
// load.
func runProjectDelete(ctx context.Context, d Deps, in ProjectDeleteIn) (Result[ProjectDeleteOut], error) {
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
	if in.Expect != "" && in.Expect != pl.digest {
		n := len(pl.changes)
		return Result[ProjectDeleteOut]{}, contract.Fail(contract.ExitConflict, CodeChangedSinceDryRun,
			fmt.Sprintf("the files of project %s changed since the dry run: it would now remove %d %s, not the ones listed; nothing was removed",
				p.Name, n, plural(n, "file", "files")),
			"domainforge project delete "+quote(in.Dir)+" --dry-run")
	}
	dirs := slices.Sorted(slices.Values(pl.dirs))
	out := ProjectDeleteOut{Path: in.Dir, Name: p.Name, DryRun: in.DryRun, Files: pl.changes, Dirs: dirs, Digest: pl.digest, LeftBehind: pl.left}
	if in.DryRun {
		return Result[ProjectDeleteOut]{Data: out, Next: []string{confirm}}, nil
	}
	if probs := pl.apply(files); len(probs) > 0 {
		return Result[ProjectDeleteOut]{}, &contract.Error{Exit: contract.ExitUnavailable, Problems: probs}
	}
	for i := range out.Files {
		out.Files[i].Diff = ""
	}
	out.Dirs = pl.removedDirs(files)
	var probs []contract.Problem
	if d.Projects != nil {
		ok, err := d.Projects.Forget(ctx, in.Dir)
		if err != nil {
			probs = append(probs, contract.Problem{Code: CodeProjectsUnreadable, Severity: contract.SeverityWarning,
				Message: "the files are gone, but the list of projects still has it: " + firstMessage(err)})
		}
		out.Forgotten = ok
	}
	return Result[ProjectDeleteOut]{Data: out, Problems: probs, Next: []string{}}, nil
}

// More codes of project delete.
const (
	CodeChangedFiles       = "project.changed_files"         // delete found generated files edited since (exit 5)
	CodeChangedSinceDryRun = "project.changed_since_dry_run" // delete's files are not those its dry run listed (exit 5)
	CodeNotRemoved         = "project.not_removed"           // delete could not remove a file; running it again finishes (exit 4)
)

// deletePlan is what project delete removes.
type deletePlan struct {
	changes []FileChange // the removals, and domainforge.yaml's update when it keeps other settings, by path
	dirs    []string     // directories that may be left empty (contexts/, gen/, outputs' parents), deepest first
	digest  string       // the changes' paths and contents
	left    []string     // manifest-listed files outside gen/ that are not ours: left in place
	regens  int          // how often planning generated the project (at most once, only when needed)
	stage   map[string]int
}

// The order removals run in (deleteStage).
const (
	stageOutside = iota // outputs outside gen/: a failure stops the delete
	stageGenerated
	stageManifest
	stageModel   // objects and flows
	stageContext // context.yaml
	stageTop     // glossary and requirements
	stageProject // domainforge.yaml
)

func planDelete(files Files, p *model.Project) (*deletePlan, error) {
	top, err := fs.ReadDir(files, ".")
	if err != nil {
		return nil, contract.Fail(contract.ExitUnavailable, model.CodeUnreadable, "cannot list the project directory: "+err.Error(), "")
	}
	kinds := map[string]fs.FileMode{}
	for _, e := range top {
		kinds[e.Name()] = e.Type()
	}
	pl := &deletePlan{stage: map[string]int{}}
	sc := &deleteScan{files: files, kinds: kinds, present: map[string]bool{}, listed: map[string]bool{}, outDirs: map[string]bool{}}
	owned := map[string]bool{}
	for _, f := range p.Files() {
		owned[f] = true
	}
	sc.p = p
	sc.generated(pl)
	pl.regens = sc.regens
	pl.left = slices.Compact(slices.Sorted(slices.Values(sc.left)))
	if pl.left == nil {
		pl.left = []string{}
	}
	if err := sc.walk(pl, owned); err != nil {
		return nil, err
	}
	if len(sc.links) > 0 {
		return nil, refuseDelete(CodeLinkedFiles, sc.links, " is a symbolic link; delete removes only regular files, and never through a link",
			"remove the link by hand, then delete again")
	}
	if len(sc.foreign) > 0 {
		return nil, refuseDelete(CodeForeignFiles, sc.foreign, " was not written by DomainForge; delete removes only the project's own files",
			"move it out of the project, then delete again")
	}
	if len(sc.changed) > 0 {
		return nil, refuseDelete(CodeChangedFiles, sc.changed, " was generated, but edited since (it does not match "+gen.ManifestFile+"); delete removes only files as they were generated",
			"domainforge gen all (to regenerate it), or remove it by hand, then delete again")
	}
	if err := pl.plan(files, sc.present); err != nil {
		return nil, err
	}
	for dir := range sc.outDirs {
		if sc.emptied(dir) {
			pl.dirs = append(pl.dirs, dir)
		}
	}
	slices.SortFunc(pl.dirs, func(a, b string) int {
		if c := strings.Count(b, "/") - strings.Count(a, "/"); c != 0 {
			return c
		}
		return strings.Compare(a, b)
	})
	pl.dirs = slices.Compact(pl.dirs)
	return pl, nil
}

// deleteScan collects what project delete finds.
type deleteScan struct {
	files                   Files
	kinds                   map[string]fs.FileMode // the project directory's entries
	present                 map[string]bool        // files to remove
	listed                  map[string]bool        // every file the manifest lists
	outDirs                 map[string]bool        // the directories of outputs outside gen/
	p                       *model.Project
	regen                   map[string][]byte // what generating gives now, by path (regenerated, on first need)
	regenDone               bool
	regens                  int // how often it generated (tests: at most once)
	links, foreign, changed []string
	left                    []string // listed outside gen/, not ours: left in place
}

// generated owns the manifest (when gen/ is a real directory and it
// reads) and each file it lists whose bytes still hash to what it
// records; a listed file edited since is changed, one that is missing is
// skipped, and one at or under a link is a link.
func (sc *deleteScan) generated(pl *deletePlan) {
	g, ok := sc.kinds["gen"]
	if !ok || !g.IsDir() || g&fs.ModeSymlink != 0 {
		return
	}
	man := gen.ReadManifest(sc.files)
	if man == nil {
		return
	}
	sc.present[gen.ManifestFile] = true
	pl.stage[gen.ManifestFile] = stageManifest
	for _, e := range man.Files {
		sc.listed[e.Path] = true
		if !strings.HasPrefix(e.Path, "gen/") {
			sc.outside(pl, e)
			continue
		}
		if link := linkAlong(sc.files, e.Path); link != "" {
			sc.links = append(sc.links, link)
			continue
		}
		info, err := lstat(sc.files, e.Path)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			continue // gone already (a delete run before, or by hand)
		case err != nil || !info.Mode().IsRegular():
			sc.foreign = append(sc.foreign, e.Path)
			continue
		}
		data, err := fs.ReadFile(sc.files, e.Path)
		if err != nil {
			sc.foreign = append(sc.foreign, e.Path)
			continue
		}
		if sum := sha256.Sum256(data); hex.EncodeToString(sum[:]) != e.SHA256 {
			sc.changed = append(sc.changed, e.Path)
			continue
		}
		sc.present[e.Path] = true
		pl.stage[e.Path] = stageGenerated
	}
	slices.Sort(sc.links)
	sc.links = slices.Compact(sc.links)
}

// outside decides a listed file outside gen/: the manifest comes with
// whatever repository was cloned, so a hash it records proves nothing
// there. The file is the project's only when it also holds exactly the
// bytes generating this project now gives at that path (regenerated);
// anything else (edited, a link, never generated here) is left where it
// is and reported, never refused: it is outside the project's own folders.
func (sc *deleteScan) outside(pl *deletePlan, e gen.ManifestEntry) {
	info, err := lstat(sc.files, e.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return // gone already
	}
	want, ok := sc.regenerated()[e.Path]
	owned := err == nil && ok && info.Mode().IsRegular() && linkAlong(sc.files, e.Path) == ""
	if owned {
		data, err := fs.ReadFile(sc.files, e.Path)
		sum := sha256.Sum256(data)
		owned = err == nil && bytes.Equal(data, want) && hex.EncodeToString(sum[:]) == e.SHA256
	}
	if !owned {
		sc.left = append(sc.left, e.Path)
		return
	}
	sc.present[e.Path] = true
	pl.stage[e.Path] = stageOutside
	for dir := path.Dir(e.Path); dir != "."; dir = path.Dir(dir) {
		sc.outDirs[dir] = true // an output's own directories: removed when left empty
	}
}

// regenerated is what generating the project gives now (every target,
// enabled or not, with its gen: settings), by path; generated once, on the
// first listed file outside gen/. Empty when it does not generate, and
// then nothing outside gen/ is the project's.
func (sc *deleteScan) regenerated() map[string][]byte {
	if sc.regenDone {
		return sc.regen
	}
	sc.regenDone = true
	cfgs, err := gen.Resolve(sc.p, nil)
	if err != nil {
		return nil
	}
	out, err := gen.Generate(sc.p, cfgs)
	if err != nil {
		return nil
	}
	sc.regen = make(map[string][]byte, len(out.Files))
	for _, f := range out.Files {
		sc.regen[f.Path] = f.Data
	}
	sc.regens++
	return sc.regen
}

// walk scans the project's own top-level paths and walks contexts/ and
// gen/ without following links: the owned files there, the links and
// everything else (foreign); it records the directories.
func (sc *deleteScan) walk(pl *deletePlan, owned map[string]bool) error {
	for _, name := range []string{model.ProjectFile, model.GlossaryFile, model.RequirementsFile, model.ContextsDir, "gen"} {
		switch k := sc.kinds[name]; {
		case k&fs.ModeSymlink != 0:
			sc.links = append(sc.links, name)
		case owned[name] && k.IsRegular():
			sc.present[name] = true
			pl.stage[name] = stageTop
		}
	}
	pl.stage[model.ProjectFile] = stageProject
	for _, root := range []string{model.ContextsDir, "gen"} {
		if k, ok := sc.kinds[root]; !ok || !k.IsDir() || k&fs.ModeSymlink != 0 {
			continue
		}
		werr := fs.WalkDir(sc.files, root, func(name string, e fs.DirEntry, err error) error {
			switch {
			case err != nil:
				return err
			case e.IsDir():
				pl.dirs = append(pl.dirs, name)
			case e.Type()&fs.ModeSymlink != 0:
				if !slices.Contains(sc.links, name) {
					sc.links = append(sc.links, name)
				}
			case root == "gen" && (sc.listed[name] || name == gen.ManifestFile && sc.present[name]):
				// the manifest and its files: generated decided
			case root == model.ContextsDir && owned[name] && e.Type().IsRegular():
				sc.present[name] = true
				pl.stage[name] = stageModel
				if path.Base(name) == "context.yaml" {
					pl.stage[name] = stageContext
				}
			default:
				sc.foreign = append(sc.foreign, name)
			}
			return nil
		})
		if werr != nil {
			return contract.Fail(contract.ExitUnavailable, model.CodeUnreadable, "cannot list "+root+": "+werr.Error(), "")
		}
	}
	return nil
}

// emptied reports whether removing the present files leaves dir empty:
// everything in it goes, or is a directory that is emptied too. Only then
// does the plan list it (the real run removes only empty directories, so
// the dry run must not promise more).
func (sc *deleteScan) emptied(dir string) bool {
	entries, err := fs.ReadDir(sc.files, dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		name := dir + "/" + e.Name()
		switch {
		case e.Type()&fs.ModeSymlink != 0:
			return false
		case e.IsDir():
			if !sc.emptied(name) {
				return false
			}
		case !sc.present[name]:
			return false
		}
	}
	return true
}

// lstat describes name without following a link: Lstat where the files
// have it, else its entry in its directory's listing.
func lstat(files Files, name string) (fs.FileInfo, error) {
	if l, ok := files.(fs.ReadLinkFS); ok {
		return l.Lstat(name)
	}
	entries, err := fs.ReadDir(files, path.Dir(name))
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if e.Name() == path.Base(name) {
			return e.Info()
		}
	}
	return nil, &fs.PathError{Op: "lstat", Path: name, Err: fs.ErrNotExist}
}

// linkAlong is the first of name's directories, or name itself, that is a
// symbolic link; empty when there is none.
func linkAlong(files Files, name string) string {
	parts := strings.Split(name, "/")
	for i := range parts {
		p := strings.Join(parts[:i+1], "/")
		info, err := lstat(files, p)
		if err != nil {
			return ""
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return p
		}
	}
	return ""
}

// plan lists each present file's removal (domainforge.yaml's update when
// it keeps other settings), with its diff, and the digest of them all.
func (pl *deletePlan) plan(files Files, present map[string]bool) error {
	names := slices.Sorted(maps.Keys(present))
	h := sha256.New()
	for _, n := range names {
		old, err := fs.ReadFile(files, n)
		if err != nil {
			return contract.Fail(contract.ExitUnavailable, model.CodeUnreadable, "cannot read "+n+": "+err.Error(), "")
		}
		var data []byte
		op := model.OpDelete
		if n == model.ProjectFile {
			rest, err := model.StripModelSections(old)
			if err != nil {
				return err
			}
			if rest != nil {
				op, data = model.OpUpdate, rest
			}
		}
		sum := sha256.Sum256(old)
		fmt.Fprintf(h, "%s %s %x\n", op, n, sum)
		newName := "/dev/null"
		if data != nil {
			newName = "b/" + n
		}
		f := diff.Compute("a/"+n, newName, old, data)
		pl.changes = append(pl.changes, FileChange{Op: op, Path: n, Added: f.Added, Removed: f.Removed, Diff: f.Unified(), Old: old, New: data})
	}
	pl.digest = hex.EncodeToString(h.Sum(nil))[:16]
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

// apply removes in stage order, going on past a failure: the generated
// files, the manifest (once they all went), each context's objects and
// flows, its context.yaml (once they went), the glossary and requirements,
// and domainforge.yaml (removed, or its remainder written over it) only
// once everything else went; then the directories left empty. It returns
// what remains, as problems.
func (pl *deletePlan) apply(files Files) []contract.Problem {
	run := &deleteRun{files: files, failed: map[string]bool{}}
	for stage := stageOutside; stage <= stageProject; stage++ {
		for _, c := range pl.changes {
			if pl.stage[c.Path] == stage {
				run.step(stage, c)
			}
		}
		if stage == stageOutside && len(run.probs) > 0 {
			// Their ownership is decided by generating from the whole
			// model: keep all of it for the retry.
			run.stopped = true
			break
		}
	}
	for _, dir := range pl.dirs {
		_ = files.Remove(dir) // only an empty directory goes; one that is not is left
	}
	return run.result()
}

// deleteRun is one delete's progress: the failures, and the files kept
// because one before them failed.
type deleteRun struct {
	files  Files
	probs  []contract.Problem
	failed map[string]bool // "gen", and each context directory with a failure
	kept   []string
	// stopped: an output outside gen/ was not removed, so nothing else was.
	stopped bool
}

// step removes (or, for domainforge.yaml's remainder, writes) c, unless
// what it depends on failed.
func (r *deleteRun) step(stage int, c FileChange) {
	ctx := contextDirOf(c.Path)
	switch {
	case stage == stageManifest && r.failed["gen"],
		stage == stageContext && r.failed[ctx],
		stage == stageProject && len(r.probs) > 0:
		r.kept = append(r.kept, c.Path) // kept: a retry needs it to find the rest
		return
	case stage == stageProject && c.Op == model.OpUpdate:
		if err := writeRest(r.files, c); err != nil {
			r.fail(c.Path, "cannot write "+c.Path+": "+err.Error())
		}
		return
	}
	if err := r.files.Remove(c.Path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		r.fail(c.Path, "cannot remove "+c.Path+": "+err.Error())
		r.failed[ctx] = true
		if stage == stageGenerated {
			r.failed["gen"] = true
		}
	}
}

func (r *deleteRun) fail(path, msg string) {
	r.probs = append(r.probs, contract.Problem{Code: CodeNotRemoved, Severity: contract.SeverityError, Location: path, Message: msg})
}

// result is what remains: each failure, then what it kept.
func (r *deleteRun) result() []contract.Problem {
	if len(r.probs) == 0 {
		return nil
	}
	msg := fmt.Sprintf("%d %s could not be removed", len(r.probs), plural(len(r.probs), "file", "files"))
	if r.stopped {
		msg += "; they are outside gen/, so nothing else was removed (the whole model decides which are the project's)"
	}
	if len(r.kept) > 0 {
		slices.Sort(r.kept)
		msg += "; " + strings.Join(r.kept, ", ") + " " + plural(len(r.kept), "is", "are") + " kept so delete can find the rest"
	}
	return append(r.probs, contract.Problem{Code: CodeNotRemoved, Severity: contract.SeverityError,
		Message: msg + ": fix the cause, then run delete again to finish", Hint: "domainforge project delete <dir> --yes --confirm-name <name>"})
}

// contextDirOf is contexts/<name> for a path under it, else empty.
func contextDirOf(p string) string {
	parts := strings.SplitN(p, "/", 3)
	if len(parts) < 2 || parts[0] != model.ContextsDir {
		return ""
	}
	return parts[0] + "/" + parts[1]
}

// writeRest writes domainforge.yaml's remainder: a temporary file renamed
// over it.
func writeRest(files Files, c FileChange) error {
	tmp, err := model.WriteTemp(files, c.Path, c.New)
	if err != nil {
		return err
	}
	if err := files.Rename(tmp, c.Path); err != nil {
		_ = files.Remove(tmp)
		return err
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
