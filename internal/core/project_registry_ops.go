package core

import (
	"context"
	"io/fs"
	"strings"
	"time"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/gen"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// The project commands manage projects as a whole: the list of known
// projects (project list|open|archive|unarchive|forget, the registry seam
// Deps.Projects), one project's summary (project show), its settings
// (project edit, through edit like any write), a copy with new identities
// (project duplicate: init and apply as one plan) and removing its files
// (project delete). They are CLI only: an agent works inside one project.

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
	Name    string `json:"name" jsonschema:"the target: openapi, jsonschema, tla, docs or eval"`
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
		return nil, usage(CodeProjectBadDir, "give the project directory", "domainforge project list")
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
