package core

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/textsafe"
)

// project restore puts model files back to recorded bytes: the TUI's undo
// and redo. It is the one write besides init that does not go through edit,
// because what it writes is the record, not a rendered model; it keeps
// edit's guarantees another way (model.PlanRestore): model files only, each
// must hold what the record says it holds now (model.conflict otherwise,
// nothing written), the result is loaded in memory first and refused if it
// would gain a structural problem the files do not have now, and the write
// is model.Apply's (temporary files and renames, writes before removals).

// CodeBadRestore is a restore document that does not read (exit 2).
const CodeBadRestore = "project.bad_restore"

// RestoreIn is the input to project restore.
type RestoreIn struct {
	Document string `json:"document" file:"file" short:"f" jsonschema:"the restore, JSON: {\"files\": [{\"path\": \"glossary.yaml\", \"sha256\": \"<what the file holds now; empty: it must not exist>\", \"content\": \"<what it gets; null removes it>\"}]}"`
	DryRun   bool   `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show each file's diff without writing"`
	Yes      bool   `json:"yes,omitempty" flag:"yes" jsonschema:"confirm: the files are replaced or removed"`
}

// RestoreDoc is project restore's document.
type RestoreDoc struct {
	Files []RestoreDocFile `json:"files"`
}

// RestoreDocFile is one file of a restore document.
type RestoreDocFile struct {
	Path    string  `json:"path"`
	SHA256  string  `json:"sha256"`
	Content *string `json:"content"`
}

// ProjectRestore puts model files back to the bytes a document records,
// when each still holds what the document says it holds now.
func ProjectRestore() Op[RestoreIn, EditOut] {
	return Op[RestoreIn, EditOut]{
		Meta: Meta{Name: "project.restore", Path: []string{"project", "restore"}, Destructive: true,
			Summary: "Put model files back to recorded bytes, if each holds what the record says (the TUI's undo and redo)"},
		Run: runRestore,
	}
}

func runRestore(ctx context.Context, d Deps, in RestoreIn) (Result[EditOut], error) {
	recs, err := readRestore(in.Document)
	if err != nil {
		return Result[EditOut]{}, err
	}
	files, err := needFiles(d)
	if err != nil {
		return Result[EditOut]{}, err
	}
	ch, err := model.PlanRestore(files, recs)
	if err != nil {
		return Result[EditOut]{}, err
	}
	sim, after, err := checkRestore(ctx, d, files, ch)
	if err != nil {
		return Result[EditOut]{}, err
	}
	n := len(ch.Files)
	if n > 0 && !in.Yes && !in.DryRun {
		return Result[EditOut]{}, usage(CodeConfirmRequired,
			fmt.Sprintf("restoring %d %s needs confirmation: confirm to replace or remove %s", n, textsafe.Plural(n, "file", "files"), textsafe.Plural(n, "it", "them")),
			"domainforge project restore --file - --yes")
	}
	var out []FileChange
	if in.DryRun {
		out = fileChanges(ch, true)
	} else {
		done, err := model.Apply(files, ch)
		if err != nil {
			return Result[EditOut]{}, err
		}
		out = fileChanges(done, false)
	}
	action := ActionUpdated
	if n == 0 {
		action = ActionUnchanged
	}
	res := EditOut{DryRun: in.DryRun, Action: action, Element: "project", URI: model.ProjectURI(sim),
		ElementRef: ElementRef{Kind: "project", Label: "project", URI: model.ProjectURI(sim), Paths: []string{}},
		Also:       []string{}, AlsoRefs: []ElementRef{}, Files: out}
	for _, f := range out {
		res.ElementRef.Paths = append(res.ElementRef.Paths, f.Path)
	}
	res.Totals.Errors, res.Totals.Warnings, res.Totals.Info = countSeverities(after)
	return Result[EditOut]{Data: res, Problems: []contract.Problem{}, Next: []string{"domainforge validate"}}, nil
}

// readRestore reads a restore document.
func readRestore(doc string) ([]model.RestoreFile, error) {
	if len(doc) > MaxDocumentBytes {
		return nil, usage(CodeBadRestore, fmt.Sprintf("the restore document is %d bytes; the limit is %d (16 MiB)", len(doc), MaxDocumentBytes), "")
	}
	var rd RestoreDoc
	dec := json.NewDecoder(strings.NewReader(doc))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&rd); err != nil {
		return nil, usage(CodeBadRestore, "the restore document does not read: "+err.Error(), "")
	}
	recs := make([]model.RestoreFile, 0, len(rd.Files))
	for _, f := range rd.Files {
		r := model.RestoreFile{Path: f.Path, SHA256: strings.ToLower(strings.TrimSpace(f.SHA256))}
		if f.Content != nil {
			r.Data = []byte(*f.Content)
		}
		recs = append(recs, r)
	}
	return recs, nil
}

// checkRestore loads the restored files in memory: a restore must not add
// a structural problem (a duplicate identity, a file that does not read)
// the files do not have now. It returns the result and its problems.
func checkRestore(ctx context.Context, d Deps, files Files, ch *model.Changes) (*model.Project, []contract.Problem, error) {
	var before map[string]bool
	if p, err := model.Load(files); err == nil {
		before = blockingKeys(model.Validate(ctx, p, model.Options{}))
	} else {
		before = blockingKeys(contract.ProblemsOf(err))
	}
	sim, err := ch.Simulate(files)
	if err != nil {
		for _, p := range contract.ProblemsOf(err) {
			if !before[p.Code+"\x00"+p.Message] {
				return nil, nil, refuseRestore("the files would not read back: " + p.Message)
			}
		}
		return nil, nil, err
	}
	after := validateProject(ctx, d, sim)
	for k := range blockingKeys(after) {
		if !before[k] {
			_, msg, _ := strings.Cut(k, "\x00")
			return nil, nil, refuseRestore("the files would have a problem they do not have now: " + msg)
		}
	}
	return sim, after, nil
}

func refuseRestore(why string) error {
	return contract.Fail(contract.ExitConflict, model.CodeConflict, why+"; nothing was restored", "domainforge validate")
}
