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
	"slices"
	"sort"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/diff"
	"github.com/SandwichLabs/domainforge/internal/gen"
	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/textsafe"
)

// Codes of the project commands.
const (
	CodeConfirmName  = "project.confirm_name"  // delete's confirmation name is not the project's (exit 2)
	CodeForeignFiles = "project.foreign_files" // delete found files DomainForge did not write (exit 5)
	CodeLinkedFiles  = "project.linked_files"  // delete found a symbolic link among the project's files (exit 5)
)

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
		return Result[ProjectDeleteOut]{}, usage(CodeProjectBadDir, "give the project directory", "domainforge project list")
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
	pl, err := planDeleteWith(at, files, p)
	if err != nil {
		return Result[ProjectDeleteOut]{}, err
	}
	confirm := "domainforge project delete " + quote(in.Dir) + " --yes --confirm-name " + quote(p.Name)
	if !in.DryRun && !in.Yes {
		n := len(pl.changes)
		return Result[ProjectDeleteOut]{}, usage(CodeConfirmRequired,
			fmt.Sprintf("deleting project %s removes %d %s: confirm, and type the project's name", p.Name, n, textsafe.Plural(n, "file", "files")), confirm)
	}
	if !in.DryRun && in.ConfirmName != p.Name {
		return Result[ProjectDeleteOut]{}, usage(CodeConfirmName,
			fmt.Sprintf("the name typed to confirm (%q) is not the project's name, %q", in.ConfirmName, p.Name), confirm)
	}
	if in.Expect != "" && in.Expect != pl.digest {
		n := len(pl.changes)
		return Result[ProjectDeleteOut]{}, contract.Fail(contract.ExitConflict, CodeChangedSinceDryRun,
			fmt.Sprintf("the files of project %s changed since the dry run: it would now remove %d %s, not the ones listed; nothing was removed",
				p.Name, n, textsafe.Plural(n, "file", "files")),
			"domainforge project delete "+quote(in.Dir)+" --dry-run")
	}
	dirs := slices.Sorted(slices.Values(pl.dirs))
	out := ProjectDeleteOut{Path: in.Dir, Name: p.Name, DryRun: in.DryRun, Files: pl.changes, Dirs: dirs, Digest: pl.digest, LeftBehind: pl.left}
	if in.DryRun {
		return Result[ProjectDeleteOut]{Data: out, Next: []string{confirm}}, nil
	}
	if probs := pl.apply(files); len(probs) > 0 {
		return Result[ProjectDeleteOut]{}, contract.Problems(contract.ExitUnavailable, probs)
	}
	for i := range out.Files {
		out.Files[i].Diff = ""
	}
	out.Dirs = pl.removed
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
	removed []string     // the directories apply removed, sorted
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

// planDeleteWith plans the removal of p's files, generating through d
// (whose generation tests count).
func planDeleteWith(d Deps, files Files, p *model.Project) (*deletePlan, error) {
	top, err := fs.ReadDir(files, ".")
	if err != nil {
		return nil, contract.Fail(contract.ExitUnavailable, model.CodeUnreadable, "cannot list the project directory: "+err.Error(), "")
	}
	kinds := map[string]fs.FileMode{}
	for _, e := range top {
		kinds[e.Name()] = e.Type()
	}
	pl := &deletePlan{stage: map[string]int{}}
	sc := &deleteScan{d: d, files: files, kinds: kinds, present: map[string]bool{}, listed: map[string]bool{}, outDirs: map[string]bool{}}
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
	if len(sc.unreadable) > 0 {
		slices.Sort(sc.unreadable)
		return nil, contract.Fail(contract.ExitUnavailable, model.CodeUnreadable,
			"cannot check the project's files for symbolic links ("+strings.Join(sc.unreadable, "; ")+"); nothing was removed", "")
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
	d                       Deps
	files                   Files
	kinds                   map[string]fs.FileMode // the project directory's entries
	present                 map[string]bool        // files to remove
	listed                  map[string]bool        // every file the manifest lists
	outDirs                 map[string]bool        // the directories of outputs outside gen/
	p                       *model.Project
	regen                   map[string][]byte // what generating gives now, by path (regenerated, on first need)
	regenDone               bool
	regens                  int      // how often it generated (tests: at most once)
	unreadable              []string // paths whose way could not be checked for links, with why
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
		link, checked := sc.linkAlong(e.Path)
		if !checked {
			continue
		}
		if link != "" {
			sc.links = append(sc.links, link)
			continue
		}
		info, err := model.Lstat(sc.files, e.Path)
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
	info, err := model.Lstat(sc.files, e.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return // gone already
	}
	want, ok := sc.regenerated()[e.Path]
	owned := err == nil && ok && info.Mode().IsRegular()
	if owned {
		link, checked := sc.linkAlong(e.Path)
		owned = checked && link == ""
	}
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
	// An idle target counts only when the manifest lists files of it.
	man := gen.ReadManifest(sc.files)
	out, err := sc.d.generate(sc.p, slices.DeleteFunc(cfgs, func(c *gen.Config) bool { return c.Idle() && man.Hash(c.Target.Name) == "" }))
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
	if err := sc.shardDirs(pl, owned); err != nil {
		return err
	}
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
	return contract.Problems(contract.ExitConflict, probs)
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
	// Only an empty real directory goes; one that is not is left.
	pl.removed, _ = model.RemoveEmptyDirs(files, pl.dirs)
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
	msg := fmt.Sprintf("%d %s could not be removed", len(r.probs), textsafe.Plural(len(r.probs), "file", "files"))
	if r.stopped {
		msg += "; they are outside gen/, so nothing else was removed (the whole model decides which are the project's)"
	}
	if len(r.kept) > 0 {
		slices.Sort(r.kept)
		msg += "; " + strings.Join(r.kept, ", ") + " " + textsafe.Plural(len(r.kept), "is", "are") + " kept so delete can find the rest"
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

// linkAlong is model.LinkAlong for delete: a path along name it cannot
// describe (other than one that is not there) is recorded and refuses the
// delete (unreadable), never taken for "no link".
// It returns the link ("" for none) and whether the way was checked.
func (sc *deleteScan) linkAlong(name string) (string, bool) {
	link, err := model.LinkAlong(sc.files, name)
	if err != nil {
		sc.unreadable = append(sc.unreadable, name+": "+err.Error())
		return "", false
	}
	return link, true
}

// shardDirs scans the declared shard directories (layout: dir): the
// shards the project loaded go with the glossary and the requirements;
// anything else there is foreign, a link is a link. An undeclared
// directory of that name is not the project's and is never looked at.
func (sc *deleteScan) shardDirs(pl *deletePlan, owned map[string]bool) error {
	for _, dir := range []string{model.GlossaryDir, model.RequirementsDir} {
		if (dir == model.GlossaryDir && !sc.p.GlossaryInDir()) || (dir == model.RequirementsDir && !sc.p.RequirementsInDir()) {
			continue
		}
		k, ok := sc.kinds[dir]
		switch {
		case !ok:
			continue
		case k&fs.ModeSymlink != 0:
			sc.links = append(sc.links, dir)
			continue
		case !k.IsDir():
			continue
		}
		entries, err := fs.ReadDir(sc.files, dir)
		if err != nil {
			return contract.Fail(contract.ExitUnavailable, model.CodeUnreadable, "cannot list "+dir+": "+err.Error(), "")
		}
		pl.dirs = append(pl.dirs, dir)
		for _, e := range entries {
			name := dir + "/" + e.Name()
			switch {
			case e.Type()&fs.ModeSymlink != 0:
				sc.links = append(sc.links, name)
			case owned[name] && e.Type().IsRegular():
				sc.present[name] = true
				pl.stage[name] = stageTop
			default:
				sc.foreign = append(sc.foreign, name)
			}
		}
	}
	return nil
}
