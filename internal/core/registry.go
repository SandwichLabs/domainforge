package core

import (
	"context"
	"errors"
	"io"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// Projects is the registry seam: the user's list of known projects (the
// TUI's Recent projects). Natively it is a JSON file in the data directory
// (internal/projects); it is nil where there is none (the browser), and
// the project commands that need it fail with projects.unavailable.
//
// Directories are given as the user typed them; the implementation makes
// them absolute and clean, so one directory is one entry however it was
// named. Core never touches the OS itself.
type Projects interface {
	// List returns the entries, most recently opened first. A registry
	// file that does not read is a projects.unreadable warning in the
	// list's problems and an empty list, never an error.
	List(ctx context.Context) (ProjectEntries, error)
	// Find returns dir's entry, if it is registered: an entry whose
	// stored path is dir, or resolves to it (a project moved and linked
	// back). Touch, Update and Forget find entries the same way, and wait
	// for another process's change at most until ctx is done.
	Find(dir string) (ProjectEntry, bool, error)
	// Touch registers dir as opened now, with its name cached, adding it
	// (the oldest entries go past the cap) or moving it to the front.
	Touch(ctx context.Context, dir, name string) (ProjectEntry, error)
	// Update changes a registered entry; false when dir is not one.
	Update(ctx context.Context, dir string, change func(e *ProjectEntry)) (ProjectEntry, bool, error)
	// Forget removes dir's entry; false when it was not registered.
	Forget(ctx context.Context, dir string) (bool, error)
}

// ProjectEntry is one registered project.
type ProjectEntry struct {
	Path       string `json:"path" jsonschema:"the project directory, absolute"`
	Name       string `json:"name" jsonschema:"the project's name when it was last seen"`
	LastOpened string `json:"last_opened" jsonschema:"when it was last opened, RFC 3339"`
	Archived   bool   `json:"archived" jsonschema:"archived: kept in the list, opened read-only in the TUI"`
}

// ProjectEntries is what Projects.List returns.
type ProjectEntries struct {
	Entries  []ProjectEntry
	Problems []contract.Problem // projects.unreadable when the file did not read
}

// Registry problem codes.
const (
	// CodeProjectsUnavailable: there is no registry here (exit 4).
	CodeProjectsUnavailable = "projects.unavailable"
	// CodeProjectsUnreadable: the registry file does not read (a warning;
	// the list starts empty) or cannot be written.
	CodeProjectsUnreadable = "projects.unreadable"
	// CodeProjectsNotRegistered: a directory that is not in the list
	// (exit 3).
	CodeProjectsNotRegistered = "projects.not_registered"
)

// needProjects returns the registry, or projects.unavailable.
func needProjects(d Deps) (Projects, error) {
	if d.Projects == nil {
		return nil, contract.Fail(contract.ExitUnavailable, CodeProjectsUnavailable,
			"there is no list of projects here", "use the domainforge CLI")
	}
	return d.Projects, nil
}

// atDir returns d with its project files opened on dir (made first when
// create is set), and a function that releases them. An empty dir is the
// project d already has.
func atDir(d Deps, dir string, create bool) (Deps, func(), error) {
	if dir == "" {
		return d, func() {}, nil
	}
	if d.OpenFiles == nil {
		return d, nil, contract.Fail(contract.ExitUnavailable, CodeProjectUnavailable,
			"there is no project storage here", "use the domainforge CLI")
	}
	files, err := d.OpenFiles(dir, create)
	if ce := (*contract.Error)(nil); errors.As(err, &ce) && isProblem(ce, CodeProjectLinkedDir) {
		return d, nil, ce // the refusal says what is wrong
	}
	if err != nil {
		return d, nil, contract.Fail(contract.ExitNotFound, model.CodeProjectNotFound,
			"cannot open the directory "+dir+": "+err.Error(), "")
	}
	out := d
	out.Files = func() (Files, error) { return files, nil }
	out.ProjectDir = dir
	out.Search = nil // another directory: the search was about the session's
	return out, func() {
		if c, ok := files.(io.Closer); ok {
			_ = c.Close()
		}
	}, nil
}

// projectDir is the directory an operation names: dir, else the project
// d is opened on.
func projectDir(d Deps, dir string) string {
	if dir != "" {
		return dir
	}
	return d.ProjectDir
}
