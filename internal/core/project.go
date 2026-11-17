package core

import (
	"context"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/diff"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// FileChange is one file a write creates, updates, moves or deletes. Dry
// runs carry the unified diff; real runs leave it out.
type FileChange struct {
	Op      string `json:"op" jsonschema:"create, update, move or delete"`
	Path    string `json:"path" jsonschema:"the file, relative to the project root"`
	From    string `json:"from,omitempty" jsonschema:"for a move: the file it replaces"`
	Added   int    `json:"added" jsonschema:"lines added"`
	Removed int    `json:"removed" jsonschema:"lines removed"`
	Diff    string `json:"diff,omitempty" jsonschema:"dry runs: the unified diff (a/ old, b/ new, /dev/null for none)"`
}

// needFiles opens the project directory, or reports a platform without
// project storage as unavailable.
func needFiles(d Deps) (Files, error) {
	if d.Files == nil {
		return nil, contract.Fail(contract.ExitUnavailable, "project.unavailable",
			"there is no project storage here", "use the domainforge CLI")
	}
	return d.Files()
}

// loadProject opens and reads the project.
func loadProject(d Deps) (*model.Project, Files, error) {
	files, err := needFiles(d)
	if err != nil {
		return nil, nil, err
	}
	p, err := model.Load(files)
	if err != nil {
		return nil, nil, err
	}
	return p, files, nil
}

// idSource is where new elements' identities come from.
func idSource(d Deps) model.IDs {
	if d.IDs != nil {
		return d.IDs
	}
	return model.SystemULIDs()
}

// schemaLookup checks schema: mappings against Deps.Schema. It is nil when
// no database can be opened, so model.Validate warns once that the
// mappings were not checked (with the db pull hint) instead of failing.
func schemaLookup(ctx context.Context, d Deps) model.SchemaLookup {
	if d.Schema == nil {
		return nil
	}
	if _, err := d.Schema.Show(ctx, "schema:Thing"); err != nil && contract.ExitCode(err) != contract.ExitNotFound {
		if d.Log != nil {
			d.Log.Debug("schema mappings not checked", "error", err)
		}
		return nil
	}
	return termLookup{d.Schema}
}

type termLookup struct{ db SchemaDB }

// HasTerm implements model.SchemaLookup: a term the database does not have
// (exit 3) is false; any other failure is an error, which Validate reports
// once as model.schema_unchecked.
func (l termLookup) HasTerm(ctx context.Context, id string) (bool, error) {
	tid, err := TermID(id)
	if err != nil {
		return false, nil
	}
	if _, err := l.db.Show(ctx, tid); err != nil {
		if contract.ExitCode(err) == contract.ExitNotFound {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// fileChanges lists a plan's files, with unified diffs for a dry run.
func fileChanges(ch *model.Changes, withDiff bool) []FileChange {
	out := []FileChange{}
	for _, c := range ch.Files {
		oldName, newName := "a/"+c.Path, "b/"+c.Path
		switch c.Op {
		case model.OpCreate:
			oldName = "/dev/null"
		case model.OpDelete:
			newName = "/dev/null"
		case model.OpMove:
			oldName = "a/" + c.From
		}
		f := diff.Compute(oldName, newName, c.Old, c.Data)
		fc := FileChange{Op: c.Op, Path: c.Path, From: c.From, Added: f.Added, Removed: f.Removed}
		if withDiff {
			fc.Diff = f.Unified()
		}
		out = append(out, fc)
	}
	return out
}

// write shows a plan (dry run) or commits it.
func write(p *model.Project, files Files, ch *model.Changes, dryRun bool) ([]FileChange, error) {
	if dryRun {
		return fileChanges(ch, true), nil
	}
	done, err := model.Commit(p, files, ch)
	if err != nil {
		return nil, err
	}
	return fileChanges(done, false), nil
}

func countSeverities(probs []contract.Problem) (errs, warns, infos int) {
	for _, p := range probs {
		switch p.Severity {
		case contract.SeverityError:
			errs++
		case contract.SeverityWarning:
			warns++
		default:
			infos++
		}
	}
	return errs, warns, infos
}
