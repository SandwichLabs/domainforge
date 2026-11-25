package model

import (
	"io/fs"
	"maps"

	"github.com/SandwichLabs/domainforge/internal/contract"
)

// Problem codes raised by Plan, Apply and Save.
const (
	CodeConflict       = "model.conflict"
	CodeRenderMismatch = "model.render_mismatch"
	CodeWriteFailed    = "project.write_failed"
)

const reloadHint = "reload the project and run the command again"

// FS is a writable project directory, the same shape as core.Files: names
// are slash-separated and relative to the project root, Open lists
// directories, WriteFile creates parent directories, WriteNew creates a
// file that must not exist yet (fs.ErrExist for anything there, a symbolic
// link included: it never follows one), Rename replaces its target, and
// Remove deletes a file or an empty directory.
type FS interface {
	fs.ReadFileFS
	WriteFile(name string, data []byte) error
	// WriteNew creates name (and its parent directories) only if nothing
	// is there: an existing file, directory or symbolic link, even a
	// dangling one, is fs.ErrExist, so a planted link is never written
	// through. Temporary files are written with it.
	WriteNew(name string, data []byte) error
	Rename(oldname, newname string) error
	Remove(name string) error
}

// Change operations.
const (
	OpCreate = "create" // a new file
	OpUpdate = "update" // new bytes for an existing file
	OpMove   = "move"   // a renamed context or object: From is removed, Path written
	OpDelete = "delete" // a loaded file nothing maps to any more
)

// Change is one file operation. Old and Data hold the bytes before and
// after, so a caller can show a unified diff: Old is nil for a create, Data
// is nil for a delete, and for a move Old is From's bytes.
type Change struct {
	Op   string `json:"op"`
	Path string `json:"path"`
	From string `json:"from,omitempty"`
	Old  []byte `json:"-"`
	Data []byte `json:"-"`
}

// Changes are the file operations that bring a project directory in line
// with a model, sorted by path.
type Changes struct {
	Files []Change `json:"files"`

	source   *Project          // the project the plan was made from
	next     *Project          // the planned model, URIs and positions settled
	baseline map[string]string // the load baseline once applied
}

// Save gives new elements identities from ids (AssignIDs), plans the write
// (Plan) and applies it (Apply). Afterwards p's URIs, refs and positions
// describe the files as written, and its load baseline is the new files, so
// it can be changed and saved again. On a failed Apply it returns what was
// applied with the error, and p's URIs and positions are left as they were.
func Save(p *Project, fsys FS, ids IDs) (*Changes, error) {
	if err := AssignIDs(p, ids); err != nil {
		return nil, err
	}
	ch, err := Plan(p, fsys)
	if err != nil {
		return nil, err
	}
	return Commit(p, fsys, ch)
}

// Commit applies a plan made from p (Apply) and brings p up to date with
// what was written, so a caller can show a Plan as a dry run and then
// commit that same plan. On success p's URIs, refs and positions describe
// the written files and its load baseline is the new files. On a failure
// partway, the baseline takes in the changes that were applied (so the
// same project saves again once the cause is fixed) and the error is
// returned with them. A plan made from another project is refused.
func Commit(p *Project, fsys FS, ch *Changes) (*Changes, error) {
	if ch.source != p {
		return nil, &contract.Error{Exit: contract.ExitInternal, Problems: []contract.Problem{{
			Code: CodeMissingID, Severity: contract.SeverityError,
			Message: "Commit was given a plan made from a different project; call Plan on this project first",
		}}}
	}
	done, err := Apply(fsys, ch)
	if err != nil {
		p.loaded = foldApplied(p.loaded, done)
		return done, err
	}
	adopt(p, ch.next)
	p.loaded = ch.baseline
	return done, nil
}

// foldApplied returns the baseline after the changes in done: written files
// at the hash of their new bytes, removed ones gone.
func foldApplied(base map[string]string, done *Changes) map[string]string {
	out := maps.Clone(base)
	if out == nil {
		out = map[string]string{}
	}
	for _, c := range done.Files {
		switch c.Op {
		case OpDelete:
			delete(out, c.Path)
		case OpMove:
			delete(out, c.From)
			out[c.Path] = HashOf(c.Data)
		default:
			out[c.Path] = HashOf(c.Data)
		}
	}
	return out
}
