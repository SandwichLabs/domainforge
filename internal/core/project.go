package core

import (
	"context"
	"fmt"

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

// validateProject runs model.Validate with the schema database when one is
// installed. The check never downloads one (SchemaDB.Lookup), and asks for
// every mapping in one call. When the database's schema.org release is not
// the one the project pins, unknown terms are warnings, not errors, and one
// model.schema_version_mismatch warning says why.
func validateProject(ctx context.Context, d Deps, p *model.Project) []contract.Problem {
	lookup, version := schemaLookup(ctx, d, p)
	probs := model.Validate(ctx, p, model.Options{Schema: lookup})
	if lookup == nil || version == "" || p.SchemaorgVersion == "" || version == p.SchemaorgVersion {
		return probs
	}
	for i := range probs {
		if probs[i].Code == model.CodeSchemaUnknown {
			probs[i].Severity = contract.SeverityWarning
		}
	}
	return append(probs, contract.Problem{
		Code: model.CodeSchemaVersionMismatch, Severity: contract.SeverityWarning,
		Message: fmt.Sprintf("the project pins schema.org %s but the installed database is %s; mappings it does not know are warnings, not errors",
			p.SchemaorgVersion, version),
		Location: model.ProjectFile, Hint: "domainforge db pull --version " + p.SchemaorgVersion,
	})
}

// schemaLookup looks up every mapping in p at once. It returns nil, so
// Validate warns once that mappings were not checked, when there is no
// database (exit 4) or no mapping to check.
func schemaLookup(ctx context.Context, d Deps, p *model.Project) (model.SchemaLookup, string) {
	mappings := model.SchemaMappings(p)
	if d.Schema == nil || len(mappings) == 0 {
		return nil, ""
	}
	var ids []string
	for _, m := range mappings {
		if id, err := TermID(m); err == nil {
			ids = append(ids, id)
		}
	}
	set, err := d.Schema.Lookup(ctx, ids)
	if err != nil {
		if contract.ExitCode(err) == contract.ExitUnavailable {
			if d.Log != nil {
				d.Log.Debug("schema mappings not checked", "error", err)
			}
			return nil, ""
		}
		return termLookup{err: err}, ""
	}
	return termLookup{found: set.Found}, set.Version
}

type termLookup struct {
	found map[string]bool
	err   error
}

// HasTerm implements model.SchemaLookup; an error is reported once by
// Validate as model.schema_unchecked.
func (l termLookup) HasTerm(_ context.Context, id string) (bool, error) {
	if l.err != nil {
		return false, l.err
	}
	tid, err := TermID(id)
	return err == nil && l.found[tid], nil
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
