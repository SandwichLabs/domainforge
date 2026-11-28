package core

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// Imports (docs/project-format.md, Federation: imports): the seam that
// reads another project read-only, and loading a project's imports
// beside it.

// ImportOpener opens imported projects. Natively it is internal/store's,
// over os.Root, allowing only directories under import_roots; nil means
// imports cannot be read here (the browser), so every one is unloaded
// with import.unavailable.
type ImportOpener interface {
	// Open opens path, an import's (relative to projectDir, the project's
	// directory as Deps.ProjectDir names it),
	// read-only. It refuses a path outside every allowed root
	// (import.not_allowed, before anything at the path is touched), one
	// that passes a symbolic link, and a directory that is not there
	// (import.not_found), as a *contract.Error.
	Open(projectDir, path string) (*ImportDir, error)
}

// ImportDir is an opened import: its files (model files are read through
// it; a symbolic link among them fails to open), the directory's own
// FileInfo (for os.SameFile) and its close.
type ImportDir struct {
	FS    fs.FS
	Info  fs.FileInfo
	Close func() error
}

// Caps of one operation's imports, all of them together (each is also a
// project, so the same caps hold for it alone).
const (
	MaxImportFiles = model.MaxTreeEntries
	MaxImportBytes = model.MaxTreeBytes
)

// errImportTooLarge is a read past the imports' caps.
var errImportTooLarge = errors.New("the imports are over their caps")

// importBudget counts what one operation's imports read: each file or
// directory once (a listed entry, or a name opened without a listing),
// and every byte.
type importBudget struct {
	files, maxFiles int
	bytes, maxBytes int64
	seen            map[string]bool
}

func newImportBudget(d Deps, p *model.Project) *importBudget {
	b := &importBudget{maxFiles: MaxImportFiles, maxBytes: MaxImportBytes, seen: map[string]bool{}}
	if d.importCaps != nil {
		b.maxFiles, b.maxBytes = d.importCaps.files, d.importCaps.bytes
	}
	for _, i := range p.Imports {
		if i.Loaded() { // loaded earlier in this operation: it counts
			b.files += i.ReadFiles
			b.bytes += i.ReadBytes
		}
	}
	return b
}

// importCaps replaces the caps (tests).
type importCaps struct {
	files int
	bytes int64
}

func (b *importBudget) count(name string) bool {
	if !b.seen[name] {
		b.seen[name] = true
		b.files++
	}
	return b.files <= b.maxFiles
}

// cappedFS counts what is read of one import against the budget.
type cappedFS struct {
	fsys   fs.FS
	b      *importBudget
	prefix string // the import's own key in the budget's names
}

func (c cappedFS) Open(name string) (fs.File, error) {
	if !c.b.count(c.prefix + name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: errImportTooLarge}
	}
	f, err := c.fsys.Open(name)
	if err != nil {
		return nil, err
	}
	return cappedFile{f, c, name}, nil
}

type cappedFile struct {
	fs.File
	c    cappedFS
	name string
}

func (f cappedFile) Read(p []byte) (int, error) {
	n, err := f.File.Read(p)
	f.c.b.bytes += int64(n)
	if f.c.b.bytes > f.c.b.maxBytes {
		return n, errImportTooLarge
	}
	return n, err
}

func (f cappedFile) ReadDir(n int) ([]fs.DirEntry, error) {
	d, ok := f.File.(fs.ReadDirFile)
	if !ok {
		return nil, &fs.PathError{Op: "readdir", Err: errors.New("not a directory")}
	}
	es, err := d.ReadDir(n)
	for _, e := range es {
		if !f.c.b.count(f.c.prefix + path.Join(f.name, e.Name())) {
			return nil, errImportTooLarge
		}
	}
	return es, err
}

// importProblem is an import's problem, located at its entry.
func importProblem(i *model.Import, code string, sev contract.Severity, hint, format string, args ...any) *contract.Problem {
	return &contract.Problem{Code: code, Severity: sev, Location: model.ImportLocation(i), Hint: hint,
		Message: fmt.Sprintf("import %s: ", model.Clip(i.Name)) + fmt.Sprintf(format, args...)}
}

// entryOK reports an entry whose shape lets it load (its faults are
// structural problems, reported by validation).
func entryOK(i *model.Import) bool {
	return model.IsIdentifier(i.Name) && !model.IsReservedImportName(i.Name) &&
		model.ImportPathFault(i.Path) == "" && model.IsNamespace(i.Namespace)
}

// loadNamedImports loads the imports p's model names: what every operation
// that loads the project needs to resolve its names.
func loadNamedImports(d Deps, p *model.Project, files Files) {
	loadImports(d, p, files, model.ImportsNamed(p))
}

// loadImports loads each of which not tried yet: opened through
// Deps.Imports, read under the caps, then checked (its namespace, not this
// project, not another import's directory or namespace). A failure is the
// import's Problem; it never fails the operation.
func loadImports(d Deps, p *model.Project, files Files, which []*model.Import) {
	budget := newImportBudget(d, p)
	var self fs.FileInfo
	if files != nil {
		self, _ = fs.Stat(files, ".")
	}
	type seen struct {
		info fs.FileInfo
		imp  *model.Import
	}
	var opened []seen
	for _, i := range p.Imports {
		if i.Loaded() {
			opened = append(opened, seen{nil, i})
		}
	}
	for _, i := range which {
		if i.Tried || !entryOK(i) || p.ImportNamed(i.Name) != i {
			continue
		}
		i.Tried = true
		if d.Imports == nil {
			i.Problem = importProblem(i, model.CodeImportUnavailable, contract.SeverityWarning, "use the domainforge CLI",
				"imports cannot be read here; its references are not checked")
			continue
		}
		dir, err := d.Imports.Open(d.ProjectDir, i.Path)
		if err != nil {
			i.Problem = openProblem(i, err)
			continue
		}
		files0, bytes0 := budget.files, budget.bytes
		ip, prob := readImport(i, dir, budget)
		i.ReadFiles, i.ReadBytes = budget.files-files0, budget.bytes-bytes0
		if dir.Close != nil {
			_ = dir.Close()
		}
		if prob != nil {
			i.Problem = prob
			continue
		}
		switch {
		case self != nil && dir.Info != nil && os.SameFile(self, dir.Info), ip.Namespace == p.Namespace:
			i.Problem = importProblem(i, model.CodeImportSelf, contract.SeverityError, "", "%s is this project", i.Path)
			continue
		case ip.Namespace != i.Namespace:
			i.Problem = importProblem(i, model.CodeImportNamespace, contract.SeverityError, "",
				"%s holds the project %s, not %s", i.Path, ip.Namespace, i.Namespace)
			continue
		}
		dup := ""
		for _, o := range opened {
			if (o.info != nil && dir.Info != nil && os.SameFile(o.info, dir.Info)) || o.imp.Namespace == i.Namespace {
				dup = o.imp.Name
				break
			}
		}
		if dup != "" {
			i.Problem = importProblem(i, model.CodeImportDuplicate, contract.SeverityError, "domainforge import rm "+i.Name,
				"it imports the project %s imports (%s); keep one", dup, i.Namespace)
			continue
		}
		i.SetProject(ip)
		i.Fingerprint = model.ImportFingerprint(ip)
		opened = append(opened, seen{dir.Info, i})
	}
}

// openProblem is the opener's refusal as the import's problem.
func openProblem(i *model.Import, err error) *contract.Problem {
	if probs := contract.ProblemsOf(err); len(probs) > 0 {
		pr := probs[0]
		pr.Location = model.ImportLocation(i)
		pr.Message = "import " + model.Clip(i.Name) + ": " + pr.Message
		return &pr
	}
	return importProblem(i, model.CodeImportUnreadable, contract.SeverityError, "", "cannot open %s: %v", i.Path, err)
}

// readImport loads an opened import's model under the budget. Its problems
// name the import and the file, never the file's contents beyond the parse
// error's own words.
func readImport(i *model.Import, dir *ImportDir, b *importBudget) (*model.Project, *contract.Problem) {
	ip, err := model.Load(cappedFS{fsys: dir.FS, b: b, prefix: i.Name + "\x00"})
	switch {
	case errors.Is(err, errImportTooLarge):
		return nil, importProblem(i, model.CodeImportTooLarge, contract.SeverityError, "",
			"the imports read here are over their caps (%d files and directories, %d MiB, all imports of one command together)", MaxImportFiles, MaxImportBytes>>20)
	case err != nil:
		probs := contract.ProblemsOf(err)
		if len(probs) > 0 && probs[0].Code == model.CodeProjectNotFound {
			return nil, importProblem(i, model.CodeImportNotFound, contract.SeverityError, "", "%s is not a DomainForge project (no %s with a project: section)", i.Path, model.ProjectFile)
		}
		if len(probs) > 0 {
			return nil, importProblem(i, model.CodeImportUnreadable, contract.SeverityError, "validate the imported project",
				"%s does not load: %s at %s", i.Path, probs[0].Code, probs[0].Location)
		}
		return nil, importProblem(i, model.CodeImportUnreadable, contract.SeverityError, "", "%s does not load: %s", i.Path, scrubErr(err))
	}
	if blocking := model.BlockingProblems(ip); len(blocking) > 0 {
		return nil, importProblem(i, model.CodeImportUnreadable, contract.SeverityError, "validate the imported project",
			"%s has a structural problem: %s at %s", i.Path, blocking[0].Code, blocking[0].Location)
	}
	return ip, nil
}

// scrubErr is an error's text, one line.
func scrubErr(err error) string {
	s := err.Error()
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return s
}

// writtenImportNames loads the imports p now names and refuses a change
// that writes a qualified name (one not there before) into an import the
// project does not declare (import.unknown) or that does not load here
// (its own problem): such a name is never written unchecked. A name into
// a loaded import that holds no such element is written, as an unknown
// local type is (validation reports it).
func writtenImportNames(d Deps, p *model.Project, files Files, before map[string]bool) error {
	loadNamedImports(d, p, files)
	var probs []contract.Problem
	for name := range model.QualifiedNames(p) {
		if before[name] {
			continue
		}
		impName, _, _ := model.SplitImport(name)
		switch i := p.ImportNamed(impName); {
		case i == nil:
			probs = append(probs, contract.Problem{Code: model.CodeImportUnknown, Severity: contract.SeverityError,
				Message: name + " names the import " + impName + ", which the project does not declare",
				Hint:    "domainforge import add " + impName + " --path <dir> --namespace <ns>"})
		case !i.Loaded():
			pr := contract.Problem{Code: model.CodeImportUnavailable, Severity: contract.SeverityError,
				Message: name + " names the import " + impName + ", which does not load here, so it is not written unchecked"}
			if i.Problem != nil {
				pr.Message += " (" + i.Problem.Code + ": " + i.Problem.Message + ")"
				pr.Hint = i.Problem.Hint
			}
			probs = append(probs, pr)
		}
	}
	if len(probs) == 0 {
		return nil
	}
	slices.SortFunc(probs, func(a, b contract.Problem) int { return strings.Compare(a.Message, b.Message) })
	return contract.Problems(contract.ExitNotFound, probs)
}

// changeChecked runs an edit's change, then refuses the qualified names it
// writes into an undeclared or unloaded import (writtenImportNames).
func changeChecked(d Deps, p *model.Project, files Files, change func(p *model.Project) error) error {
	before, misplaced, prefixed := model.QualifiedNames(p), model.MisplacedImportNames(p), termNames(p)
	if err := change(p); err != nil {
		return err
	}
	var probs []contract.Problem
	for name := range model.ImportPrefixedTerms(p) {
		if !prefixed[name] {
			probs = append(probs, contract.Problem{Code: model.CodeReservedColon, Severity: contract.SeverityError,
				Message: fmt.Sprintf("the term %q would read as a term of the import %s: a term's name may not start with an import's name and a colon; choose another name", name, strings.SplitN(name, ":", 2)[0])})
		}
	}
	for name := range model.MisplacedImportNames(p) {
		if !misplaced[name] {
			probs = append(probs, contract.Problem{Code: model.CodeImportNotImportable, Severity: contract.SeverityError,
				Message: name + " names an import's element where none may stand (an aggregate, an event, a flow's object, a relation): behaviour stays in the project that owns it"})
		}
	}
	if len(probs) > 0 {
		slices.SortFunc(probs, func(a, b contract.Problem) int { return strings.Compare(a.Message, b.Message) })
		return contract.Problems(contract.ExitUsage, probs)
	}
	return writtenImportNames(d, p, files, before)
}

// termNames are p's term names: a term the change keeps its name in is not
// one it creates or renames.
func termNames(p *model.Project) map[string]bool {
	out := map[string]bool{}
	for _, t := range p.Glossary {
		out[t.Name] = true
	}
	return out
}
