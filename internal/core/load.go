package core

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/diff"
	"github.com/SandwichLabs/domainforge/internal/expr"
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
	// Old and New are the file's bytes before and after (nil: absent; for
	// a move Old is From's), for front ends in process (the TUI's undo).
	// They are not part of the JSON.
	Old []byte `json:"-" inproc:"old"`
	New []byte `json:"-" inproc:"new"`
}

// needFiles opens the project directory, or reports a platform without
// project storage as unavailable.
func needFiles(d Deps) (Files, error) {
	if d.Files == nil {
		return nil, contract.Fail(contract.ExitUnavailable, CodeProjectUnavailable,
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
		return nil, nil, notFoundHere(context.Background(), d, err)
	}
	loadNamedImports(d, p, files)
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
	return validateWith(ctx, d, p, nil)
}

// validateCounting is validateProject that also counts the rule cases
// its budget did not reach (validate's not_run).
func validateCounting(ctx context.Context, d Deps, p *model.Project, notRun *int) []contract.Problem {
	return validateOpts(ctx, d, p, nil, notRun)
}

// validateWith is validateProject sharing rule case outcomes through
// cases (edit's before and after: each unchanged case runs once).
func validateWith(ctx context.Context, d Deps, p *model.Project, cases *model.CaseMemo) []contract.Problem {
	return validateOpts(ctx, d, p, cases, nil)
}

func validateOpts(ctx context.Context, d Deps, p *model.Project, cases *model.CaseMemo, notRun *int) []contract.Problem {
	lookup, set, hint := schemaLookup(ctx, d, p)
	version := set.Version
	probs := model.Validate(ctx, p, model.Options{Schema: lookup, SchemaHint: hint, Expressions: expressions(d), RuleBudget: d.ruleBudget, Cases: cases, NotRun: notRun})
	if lookup == nil || version == "" || p.SchemaorgVersion == "" || version == p.SchemaorgVersion {
		return append(probs, outOfDomain(p, set)...)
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

// expressions is the expression checker: Deps.Expressions, or CEL.
func expressions(d Deps) model.Expressions {
	if d.Expressions != nil {
		return d.Expressions
	}
	return expr.New()
}

// schemaLookup looks up every mapping in p at once. It returns nil, so
// Validate warns once that mappings were not checked, when there is no
// database (exit 4) or no mapping to check.
func schemaLookup(ctx context.Context, d Deps, p *model.Project) (model.SchemaLookup, TermSet, string) {
	mappings := model.SchemaMappings(p)
	if d.Schema == nil || len(mappings) == 0 {
		return nil, TermSet{}, ""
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
			return nil, TermSet{}, seamHint(err)
		}
		return termLookup{err: err}, TermSet{}, ""
	}
	return termLookup{found: set.Found}, set, ""
}

// CodeOutOfDomain is the warning for a field mapped to a property that is
// not defined on its object's type or any of the type's supertypes.
const CodeOutOfDomain = "schema.out_of_domain"

// outOfDomain warns about each field mapped to a property whose domain
// (schema:domainIncludes) holds neither its object's mapped type nor any of
// the type's ancestors. It needs the lookup's Domains and Ancestors; it is
// skipped for unmapped objects, without a database, and when the database
// is another release than the project pins (the caller's check).
func outOfDomain(p *model.Project, set TermSet) []contract.Problem {
	if set.Domains == nil || set.Ancestors == nil {
		return nil
	}
	var out []contract.Problem
	for _, c := range p.Contexts {
		for _, o := range c.Objects {
			typ, err := TermID(o.Schema)
			if o.Schema == "" || err != nil {
				continue
			}
			ancestors, ok := set.Ancestors[typ]
			if !ok {
				continue
			}
			for _, f := range o.Fields {
				prop, err := TermID(f.Schema)
				if f.Schema == "" || err != nil {
					continue
				}
				domains, ok := set.Domains[prop]
				if !ok || len(domains) == 0 || slices.ContainsFunc(ancestors, func(a string) bool { return slices.Contains(domains, a) }) {
					continue
				}
				out = append(out, contract.Problem{
					Code: CodeOutOfDomain, Severity: contract.SeverityWarning,
					Message: fmt.Sprintf("%s.%s is mapped to %s, which schema.org defines on %s, not on %s or its supertypes",
						o.Name, f.Name, prop, strings.Join(domains, ", "), typ),
					Location: model.FieldLocation(c, o, f),
					Hint:     "domainforge schema suggest " + quote(c.Name+"."+o.Name),
				})
			}
		}
	}
	return model.AnnotateURIs(p, out)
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
		fc := FileChange{Op: c.Op, Path: c.Path, From: c.From, Added: f.Added, Removed: f.Removed, Old: c.Old, New: c.Data}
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
