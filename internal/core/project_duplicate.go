package core

import (
	"context"
	"fmt"
	"io/fs"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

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
		return Result[ProjectDuplicateOut]{}, usage(CodeProjectBadDir, "give the directory for the copy", "domainforge project duplicate . ../copy")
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
		return Result[ProjectDuplicateOut]{}, usage(CodeProjectNested,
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
			return nil, nil, contract.Fail(contract.ExitConflict, CodeProjectExists,
				fmt.Sprintf("%s already holds the project %s", in.Dest, existing.Name), "domainforge project duplicate "+quote(in.Source)+" <an empty directory>")
		case !isProblem(err, model.CodeProjectNotFound):
			return nil, nil, err
		}
		if probs := strayModelFiles(files); len(probs) > 0 {
			return nil, nil, contract.Problems(contract.ExitConflict, probs)
		}
		doc := model.Export(src)
		doc.Project, doc.Meta = nil, nil
		stripIdentities(reflect.ValueOf(doc))
		p := &model.Project{Name: name, Namespace: ns, SchemaorgVersion: src.SchemaorgVersion, Gen: model.Clone(src).Gen,
			Layout: src.Layout, SourceBase: src.SourceBase}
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
		return nil, nil, usage(CodeProjectBadDir, "give the project directory", "domainforge project list")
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
