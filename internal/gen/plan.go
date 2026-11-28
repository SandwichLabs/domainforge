package gen

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// A run compares what the targets generate with what the project holds:
//
//   - gen/.manifest lists every file the generators wrote, with its target
//     and the SHA-256 of the bytes written. It is how a run knows a file is
//     its own: only files it lists are ever replaced without asking, or
//     removed.
//   - A listed file whose bytes no longer match its hash was edited by
//     hand; a file at a generated path that the manifest does not list is
//     someone else's. Replacing or removing either needs confirmation
//     (gen.overwrites_edit, gen.not_generated).
//   - A listed file of a target that runs, which the target no longer
//     generates (an object removed or renamed), is removed where the
//     target writes now; elsewhere (its output moved, or a one-off
//     --output) it is stale: left alone, still listed, reported.
//
// The manifest is written last, after every file, so a run that fails
// part way is simply run again.

// Manifest is gen/.manifest.
type Manifest struct {
	GeneratedBy string          `json:"generated_by"`
	Model       string          `json:"model"`
	Files       []ManifestEntry `json:"files"`
	// Imports are the fingerprints of the imports the run read
	// (docs/generation.md, Imports); none without imports.
	Imports []ManifestImport `json:"imports,omitempty"`
}

// ManifestImport is an import a run read: its name, namespace and the
// imported model's fingerprint.
type ManifestImport struct {
	Name        string `json:"name"`
	Namespace   string `json:"namespace"`
	Fingerprint string `json:"fingerprint"`
}

// ManifestEntry is one generated file.
type ManifestEntry struct {
	Path   string `json:"path"`
	Target string `json:"target"`
	SHA256 string `json:"sha256"`
	// OneOff marks a file written to a one-off output (gen <target>
	// --output): not where the target writes, so a later run neither
	// removes it nor calls it stale.
	OneOff bool `json:"one_off,omitempty"`
}

// File statuses: the TUI's + ~ = −.
const (
	StatusNew       = "new"
	StatusChanged   = "changed"
	StatusUnchanged = "unchanged"
	StatusRemoved   = "removed"
	// StatusStale is a listed file of a target that ran, outside where it
	// writes now (its output moved): never written or removed, reported
	// so it can be removed by hand.
	StatusStale = "stale"
)

// Codes of a run's comparison with the project.
const (
	CodeOverwritesEdit = "gen.overwrites_edit" // a generated file was edited by hand since; replacing or removing it needs confirmation
	CodeNotGenerated   = "gen.not_generated"   // a file at a generated path that the generators did not write
	CodeBadManifest    = "gen.bad_manifest"    // gen/.manifest does not read; every existing file counts as not generated
	CodeStaleOutput    = "gen.stale_output"    // info: a generated file outside where its target writes now, left alone
	CodeDirKept        = "gen.dir_kept"        // warning: a directory the removals left empty that a run could not remove
)

// Planned is one file a run would write, keep or remove.
type Planned struct {
	Path   string
	Target string // empty for the manifest
	Status string
	// Edited is set when replacing or removing the file loses bytes the
	// generators did not write: a hand edit, or a file that is not theirs.
	Edited bool
	Old    []byte // nil: no such file
	New    []byte // nil: removed
}

// Plan is a run: every file of the targets that ran, the manifest last.
type Plan struct {
	Files []Planned
	// Dirs are the directories the removals leave empty, deepest first:
	// below a target's output (never the output itself), real directories
	// (no link at or above them) holding nothing but files the run
	// removes and directories it removes. Apply removes them after the
	// files, each only if it is then empty (model.RemoveEmptyDirs).
	Dirs []PlannedDir
	// Problems are gen.overwrites_edit, gen.not_generated and
	// gen.bad_manifest: what needs confirmation, and why.
	Problems []contract.Problem
}

// PlannedDir is a directory a run removes, and the target whose removed
// files left it empty.
type PlannedDir struct {
	Path   string
	Target string
}

// NeedsConfirmation reports whether the plan replaces or removes a file
// the generators did not write as it is now.
func (pl *Plan) NeedsConfirmation() bool {
	return slices.ContainsFunc(pl.Files, func(f Planned) bool { return f.Edited && f.Status != StatusUnchanged })
}

// PlanRun compares out (the files of the targets named in ran) with fsys.
func PlanRun(fsys fs.FS, p *model.Project, out *Output, ran []string) (*Plan, error) {
	pl := &Plan{}
	old, oldBytes, err := readManifest(fsys)
	if err != nil {
		return nil, err
	}
	if old == nil && oldBytes != nil {
		pl.Problems = append(pl.Problems, contract.Problem{
			Code: CodeBadManifest, Severity: contract.SeverityWarning, Location: ManifestFile,
			Message: ManifestFile + " does not read as a generators' manifest, so no existing file counts as generated; replacing any needs confirmation",
		})
		old = &Manifest{}
	}
	if old == nil {
		old = &Manifest{}
	}
	listed := map[string]ManifestEntry{}
	for _, e := range old.Files {
		listed[e.Path] = e
	}
	next := &Manifest{GeneratedBy: "domainforge", Model: model.URIScheme + p.Namespace, Files: []ManifestEntry{}}
	for _, i := range model.ImportsNamed(p) {
		if i.Loaded() {
			next.Imports = append(next.Imports, ManifestImport{Name: i.Name, Namespace: i.Namespace, Fingerprint: i.Fingerprint})
		}
	}
	// Entries of targets that do not run stay, unless their file is gone.
	for _, e := range old.Files {
		if !slices.Contains(ran, e.Target) {
			if cur, err := readOptional(fsys, e.Path); err != nil || cur != nil {
				next.Files = append(next.Files, e)
			}
		}
	}
	generated := map[string]bool{}
	for _, f := range out.Files {
		if !slices.Contains(ran, f.Target) {
			continue
		}
		generated[f.Path] = true
		cur, err := readOptional(fsys, f.Path)
		if err != nil {
			return nil, err
		}
		pf := Planned{Path: f.Path, Target: f.Target, Old: cur, New: f.Data}
		e, mine := listed[f.Path]
		switch {
		case cur == nil:
			pf.Status = StatusNew
		case bytes.Equal(cur, f.Data):
			pf.Status = StatusUnchanged
		case mine && e.SHA256 == model.HashOf(cur):
			pf.Status = StatusChanged
		case mine:
			pf.Status, pf.Edited = StatusChanged, true
			pl.Problems = append(pl.Problems, editedProblem(f.Path, "replacing it"))
		default:
			pf.Status, pf.Edited = StatusChanged, true
			pl.Problems = append(pl.Problems, foreignProblem(f.Path))
		}
		pl.Files = append(pl.Files, pf)
		next.Files = append(next.Files, ManifestEntry{Path: f.Path, Target: f.Target, SHA256: model.HashOf(f.Data),
			OneOff: oneOffRun(out.Configs, f.Target)})
	}
	if err := pl.removals(fsys, out, old, next, ran, generated); err != nil {
		return nil, err
	}
	pl.emptied(fsys, out.Configs)
	slices.SortFunc(next.Files, func(a, b ManifestEntry) int { return strings.Compare(a.Path, b.Path) })
	slices.SortFunc(pl.Files, func(a, b Planned) int { return strings.Compare(a.Path, b.Path) })
	data, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode the manifest: %w", err)
	}
	data = append(data, '\n')
	mf := Planned{Path: ManifestFile, Old: oldBytes, New: data, Status: StatusUnchanged}
	switch {
	case oldBytes == nil:
		mf.Status = StatusNew
	case !bytes.Equal(oldBytes, data):
		mf.Status = StatusChanged
	}
	pl.Files = append(pl.Files, mf)
	return pl, nil
}

// removals plans the listed files of the targets that ran which they no
// longer generate: removed where the target writes now, else kept
// listed. Those outside it are stale (reported, one problem per target)
// when the target's configured output moved; a run to a one-off output
// (--output), and a one-off output's own files, leave them quietly.
func (pl *Plan) removals(fsys fs.FS, out *Output, old, next *Manifest, ran []string, generated map[string]bool) error {
	stale := map[string][]string{}
	var order []string
	for _, e := range old.Files {
		if !slices.Contains(ran, e.Target) || generated[e.Path] {
			continue
		}
		cur, err := readOptional(fsys, e.Path)
		if err != nil {
			return err
		}
		if cur == nil {
			continue // already gone: it just leaves the manifest
		}
		if !writesTo(out.Configs, e) {
			// Not where its target writes now: left alone, still listed.
			next.Files = append(next.Files, e)
			if e.OneOff || oneOffRun(out.Configs, e.Target) {
				continue
			}
			pl.Files = append(pl.Files, Planned{Path: e.Path, Target: e.Target, Status: StatusStale, Old: cur, New: cur})
			if stale[e.Target] == nil {
				order = append(order, e.Target)
			}
			stale[e.Target] = append(stale[e.Target], e.Path)
			continue
		}
		pf := Planned{Path: e.Path, Target: e.Target, Status: StatusRemoved, Old: cur}
		if model.HashOf(cur) != e.SHA256 {
			pf.Edited = true
			pl.Problems = append(pl.Problems, editedProblem(e.Path, "removing it (the model no longer generates it)"))
		}
		pl.Files = append(pl.Files, pf)
	}
	for _, t := range order {
		pl.Problems = append(pl.Problems, staleProblem(t, stale[t]))
	}
	return nil
}

// emptied plans the directories the removals leave empty (Plan.Dirs).
// Only directories below the output of the removed file's target count,
// and only ones that are real (no link at or above them) and hold, once
// the run is done, nothing: every entry a file the run removes or a
// directory it removes, and no file the run writes below them. A name the
// listing spells otherwise than the manifest (a case-insensitive disk) is
// not the run's, so its directory stays.
func (pl *Plan) emptied(fsys fs.FS, cfgs []*Config) {
	gone := map[string]bool{}    // files the run removes
	kept := map[string]bool{}    // directories holding a file the run writes or keeps
	owner := map[string]string{} // candidate directory: its target
	var cands []string
	kept[path.Dir(ManifestFile)] = true // written last, after the directories
	for _, f := range pl.Files {
		if f.Status != StatusRemoved {
			for d := path.Dir(f.Path); d != "." && d != "/" && !kept[d]; d = path.Dir(d) {
				kept[d] = true
			}
			continue
		}
		gone[f.Path] = true
		root := outputOf(cfgs, f.Target)
		if root == "" || !strings.HasPrefix(f.Path, root+"/") {
			continue
		}
		for _, d := range model.ParentDirs([]string{f.Path}, root) {
			if _, ok := owner[d]; !ok {
				owner[d] = f.Target
				cands = append(cands, d)
			}
		}
	}
	// Deepest first, so a directory emptied by the one below it goes too.
	slices.SortFunc(cands, func(a, b string) int {
		if c := strings.Count(b, "/") - strings.Count(a, "/"); c != 0 {
			return c
		}
		return strings.Compare(a, b)
	})
	removed := map[string]bool{}
	for _, d := range cands {
		if !kept[d] && emptiedDir(fsys, d, gone, removed) {
			removed[d] = true
			pl.Dirs = append(pl.Dirs, PlannedDir{Path: d, Target: owner[d]})
		}
	}
}

// emptiedDir reports whether d is a real directory that holds, once the
// run is done, nothing: each entry a regular file in gone or a directory
// in removed (never a link).
func emptiedDir(fsys fs.FS, d string, gone, removed map[string]bool) bool {
	if !realDir(fsys, d) {
		return false
	}
	entries, err := fs.ReadDir(fsys, d)
	if err != nil {
		return false
	}
	for _, e := range entries {
		p := d + "/" + e.Name()
		if e.Type()&fs.ModeSymlink != 0 || !(e.Type().IsRegular() && gone[p] || e.IsDir() && removed[p]) {
			return false
		}
	}
	return true
}

// realDir reports whether d is a directory with no symbolic link at it or
// above it.
func realDir(fsys fs.FS, d string) bool {
	info, err := model.Lstat(fsys, d)
	if err != nil || !info.IsDir() || info.Mode()&fs.ModeSymlink != 0 {
		return false
	}
	l, err := model.LinkAlong(fsys, d)
	return err == nil && l == ""
}

// outputOf is the output directory of a target that writes one; empty for
// a target that writes a file.
func outputOf(cfgs []*Config, target string) string {
	for _, c := range cfgs {
		if c.Target.Name == target && c.Target.Dir {
			return c.Output
		}
	}
	return ""
}

// staleProblem is one target's stale files, listed (the first ten).
func staleProblem(target string, paths []string) contract.Problem {
	list := paths
	more := ""
	if len(list) > 10 {
		list, more = list[:10], fmt.Sprintf(" and %d more", len(paths)-10)
	}
	n := "a file"
	if len(paths) > 1 {
		n = fmt.Sprintf("%d files", len(paths))
	}
	return contract.Problem{
		Code: CodeStaleOutput, Severity: contract.SeverityInfo, Location: paths[0],
		Message: target + " generated " + n + " where it no longer writes (its output moved): " + strings.Join(list, ", ") + more +
			"; a run leaves them alone",
		Hint: "remove them by hand when nothing needs them",
	}
}

// oneOffRun reports whether target runs to a one-off output (a flag).
func oneOffRun(cfgs []*Config, target string) bool {
	for _, c := range cfgs {
		if c.Target.Name == target {
			return c.OutputSource == FromFlag
		}
	}
	return false
}

// writesTo reports whether e's path is one its target writes now: its
// output file, or a file with one of its extensions directly in its
// output directory.
func writesTo(cfgs []*Config, e ManifestEntry) bool {
	for _, c := range cfgs {
		if c.Target.Name != e.Target {
			continue
		}
		if c.Target.Dir {
			if !slices.Contains(c.Target.Extensions(), path.Ext(e.Path)) {
				return false
			}
			dir := path.Dir(e.Path)
			if dir == c.Output {
				return true
			}
			for _, sub := range c.Target.Subdirs {
				if dir == c.Output+"/"+sub {
					return true
				}
			}
			return false
		}
		return e.Path == c.Output
	}
	return false
}

func editedProblem(p, doing string) contract.Problem {
	return contract.Problem{
		Code: CodeOverwritesEdit, Severity: contract.SeverityWarning, Location: p,
		Message: p + " was edited by hand since it was generated; " + doing + " loses those edits. Put the change in the model instead",
	}
}

func foreignProblem(p string) contract.Problem {
	return contract.Problem{
		Code: CodeNotGenerated, Severity: contract.SeverityWarning, Location: p,
		Message: p + " is not a file the generators wrote (" + ManifestFile + " does not list it); generating replaces it",
	}
}

// readManifest reads gen/.manifest: nil and nil bytes when there is none;
// nil with the bytes when it does not read.
func readManifest(fsys fs.FS) (*Manifest, []byte, error) {
	data, err := readOptional(fsys, ManifestFile)
	if err != nil || data == nil {
		return nil, nil, err
	}
	var m Manifest
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil || m.GeneratedBy != "domainforge" || len(m.Imports) > model.MaxImports {
		return nil, data, nil
	}
	// The manifest comes with whatever repository was cloned: every path
	// must be one a target could write (inside the project, never a model
	// file), so a hostile one cannot make a run remove anything else.
	for _, e := range m.Files {
		if t := TargetNamed(e.Target); t == nil || len(e.SHA256) != 64 || !entryPathOK(t, e.Path) {
			return nil, data, nil
		}
	}
	return &m, data, nil
}

// entryPathOK reports whether p is a path t could write: an output file
// (checkOutput), or for a target that writes a directory, a file with one
// of its extensions directly in a directory that could be its output.
func entryPathOK(t *Target, p string) bool {
	if t.Name == TargetOpenAPI || t.Name == TargetJSONSchema {
		// As before the tla target: an entry is any path an output file
		// could be (manifests written then must still read).
		return checkOutput(p, false) == ""
	}
	// A file the tla or docs target writes in a directory gen set accepts
	// as its output (checkOutput for a directory): whatever gen set takes
	// round-trips through the manifest.
	dir, base := path.Dir(p), path.Base(p)
	for _, sub := range t.Subdirs {
		if d, ok := strings.CutSuffix(dir, "/"+sub); ok && d != "" && checkOutput(d, true) == "" {
			dir = d
			break
		}
	}
	return dir != "." && checkOutput(dir, true) == "" && slices.Contains(t.Extensions(), path.Ext(base)) &&
		len(base) <= MaxSegment && !strings.HasPrefix(base, ".") && strings.TrimSpace(base) == base &&
		!strings.ContainsAny(base, "\\:") && model.CleanRelPath(base, false).OK()
}

// ReadManifest reads the manifest for a summary: nil when there is none or
// it does not read.
func ReadManifest(fsys fs.FS) *Manifest {
	m, _, _ := readManifest(fsys)
	return m
}

func readOptional(fsys fs.FS, name string) ([]byte, error) {
	data, err := fs.ReadFile(fsys, name)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, nil
	case err != nil:
		// The path as the project names it, never the OS's (absolute).
		var pe *fs.PathError
		if errors.As(err, &pe) {
			err = pe.Err
		}
		return nil, contract.Fail(contract.ExitUnavailable, model.CodeUnreadable, fmt.Sprintf("cannot read %s: %v", name, err), "")
	case data == nil:
		data = []byte{}
	}
	return data, nil
}

// Hash is a short fingerprint of a target's files in a manifest: what it
// last generated. Empty when the manifest lists none.
func (m *Manifest) Hash(target string) string {
	if m == nil {
		return ""
	}
	h := sha256.New()
	n := 0
	for _, e := range m.Files {
		if e.Target == target {
			fmt.Fprintf(h, "%s %s\n", e.SHA256, e.Path)
			n++
		}
	}
	if n == 0 {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))[:12]
}

// Apply writes a plan: every new or changed file (to a temporary file
// renamed over it), then removals, the manifest, and last the directories
// the removals left empty. Pruning is best-effort: a directory that cannot
// be removed (no longer empty, a link on its way now, a read-only parent)
// stays, with a gen.dir_kept warning in pl.Problems, and pl.Dirs keeps only
// the directories removed.
func Apply(fsys model.FS, pl *Plan) error {
	// Every path first, so a refused one leaves nothing half written.
	for _, f := range pl.Files {
		if f.Status != StatusUnchanged && f.Status != StatusStale {
			if err := linkedDir(fsys, f.Path); err != nil {
				return model.WriteFailed(f.Path, err)
			}
		}
	}
	var manifest *Planned
	for i := range pl.Files {
		f := &pl.Files[i]
		if f.Path == ManifestFile {
			manifest = f
			continue
		}
		if f.Status == StatusNew || f.Status == StatusChanged {
			if err := writeGenerated(fsys, f.Path, f.New); err != nil {
				return err
			}
		}
	}
	for _, f := range pl.Files {
		if f.Status == StatusRemoved {
			if err := linkedDir(fsys, f.Path); err != nil {
				return model.WriteFailed(f.Path, err)
			}
			if err := fsys.Remove(f.Path); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return model.WriteFailed(f.Path, err)
			}
		}
	}
	if manifest != nil && manifest.Status != StatusUnchanged {
		if err := writeGenerated(fsys, manifest.Path, manifest.New); err != nil {
			return err
		}
	}
	pl.removeDirs(fsys)
	return nil
}

// removeDirs removes the directories the removals left empty, deepest
// first (pl.Dirs' order), each only if it is still an empty real directory
// with no link on its way (model.RemoveEmptyDirs). One that stays is a
// gen.dir_kept warning; pl.Dirs is left with the ones removed.
func (pl *Plan) removeDirs(fsys model.FS) {
	var removed []PlannedDir
	for _, d := range pl.Dirs {
		done, err := model.RemoveEmptyDirs(fsys, []string{d.Path})
		if len(done) == 1 {
			removed = append(removed, d)
			continue
		}
		why := "it is no longer an empty real directory"
		if pe := (*model.PruneError)(nil); errors.As(err, &pe) {
			why = "it could not be removed: " + pe.Err.Error()
		}
		pl.Problems = append(pl.Problems, contract.Problem{
			Code: CodeDirKept, Severity: contract.SeverityWarning, Location: d.Path,
			Message: d.Path + " was left empty by the removals but stays: " + why + "; the generated files are written",
			Hint:    "remove it by hand if nothing needs it",
		})
	}
	pl.Dirs = removed
}

// writeGenerated writes a generated file (docs/generation.md, Files edited by hand),
// never through a link: data to a new, randomly named temporary file beside
// name (created exclusively, so a planted file or link there is never
// written through) and renames it over name; a symbolic link at name is
// replaced, not followed. A directory on the way that is a symbolic link
// is refused: it would carry the write out of the output directory.
func writeGenerated(fsys model.FS, name string, data []byte) error {
	if err := linkedDir(fsys, name); err != nil {
		return model.WriteFailed(name, err)
	}
	tmp, err := model.WriteTemp(fsys, name, data)
	if err != nil {
		return model.WriteFailed(name, err)
	}
	if err := fsys.Rename(tmp, name); err != nil {
		_ = fsys.Remove(tmp)
		return model.WriteFailed(name, err)
	}
	return nil
}

// linkedDir refuses a name whose directory, or one above it, is a symbolic
// link (model.LinkAlong over the directory: a link at the name itself is
// replaced by the rename, not followed), and one whose way cannot be
// described (anything but not there): a write is never let through on a
// check that did not run.
func linkedDir(fsys fs.FS, name string) error {
	d, err := model.LinkAlong(fsys, path.Dir(name))
	switch {
	case err != nil:
		return fmt.Errorf("cannot check %s for symbolic links: %w", path.Dir(name), err)
	case d != "":
		return fmt.Errorf("%s is a symbolic link; generated files are written and removed only in real directories", d)
	}
	return nil
}
