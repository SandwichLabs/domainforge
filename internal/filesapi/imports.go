//go:build !js

package filesapi

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/SandwichLabs/domainforge/internal/apiguard"
	"github.com/SandwichLabs/domainforge/internal/config"
	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// Imports over the files API (slice C; docs/playground.md, Disk projects,
// and docs/project-federation.md, Who allows the read). A page names an
// import only by an imports: entry of the served project's own
// domainforge.yaml, read from disk on each call (parsed once per state of
// the file): a path no entry names exactly, as written, is refused before
// anything at it is touched. serve resolves it relative to the served
// project's directory with the native opener (store.Imports, over the
// serving user's import_roots), so only import_roots grants a read, as
// natively. The import must hold a regular domainforge.yaml; it is walked
// under the project tree's rules (no link followed, dot entries and
// node_modules listed and never read, the caps) over only what model.Load
// reads (model.LoadReads), with a metadata stamp, read-only: never under
// a lease, never written.

// ImportOpener opens an import's directory for a walk: store.Imports'
// OpenRoot (filesapi never imports store, which imports it). It refuses a
// path outside import_roots (import.not_allowed, before anything at the
// path is touched), one through a link (import.not_allowed) and a missing
// directory (import.not_found), as a *contract.Error.
type ImportOpener interface {
	OpenRoot(projectDir, path string) (*os.Root, error)
}

// HandlerWithImports is Handler with imports answered through im (nil:
// none allowed, as with no import_roots).
func HandlerWithImports(projects []*Project, token string, log *slog.Logger, im ImportOpener) (http.Handler, error) {
	h, hh, err := newHandler(projects, token, log)
	if err != nil {
		return nil, err
	}
	h.imports = im
	return hh, nil
}

// importPath is the request's import path: exactly one ?path=, of an
// entry's shape (else import.not_allowed, as the native opener words it).
func importPath(r *http.Request) (string, error) {
	vs := r.URL.Query()[ImportQuery]
	if len(vs) != 1 {
		return "", apiguard.BadRequest("an import call names one import path (?path=)")
	}
	p := vs[0]
	if model.ImportPathFault(p) != "" {
		// Not echoed: an entry of no such shape is never opened (core
		// checks it first), so only a request of its own sends one.
		return "", contract.Fail(contract.ExitUsage, model.CodeImportNotAllowed,
			"an import path is a relative path of .. segments then names", "")
	}
	return p, nil
}

func notAllowed(path, why string) error {
	return contract.Fail(contract.ExitUsage, model.CodeImportNotAllowed,
		"import path "+path+" "+why, "domainforge config set import_roots <directory holding the projects>")
}

// notListed refuses a path no imports: entry of the served project names.
// Not echoed: the page sends only what an entry says, so a path of its
// own is a request no front end makes.
func notListed() error {
	return contract.Fail(contract.ExitUsage, model.CodeImportNotAllowed,
		"the import path is not one an imports: entry of the project's "+model.ProjectFile+" names, so it is not read",
		"domainforge import add <name> --path <dir> --namespace <ns>")
}

// importConfig is what a served project's domainforge.yaml says for its
// imports' calls: the first user-only key it sets (config's own check),
// and its imports: entries' paths as Load decodes them. A file that is
// missing, not regular, over MaxFile or does not load names no import.
type importConfig struct {
	key      string // the file's metadata it was read at (statStamp)
	userOnly string
	paths    map[string]bool
}

// importConfig reads the served project's domainforge.yaml from disk for
// an import call, parsing it only when its metadata (size, times, inode)
// changed since the last call's; missing is the project's directory gone.
func (p *Project) importConfig() (cfg importConfig, missing bool) {
	p.mu.Lock()
	if p.missing() {
		p.mu.Unlock()
		return importConfig{}, true
	}
	info, err := p.root.Lstat(model.ProjectFile)
	if err != nil || !info.Mode().IsRegular() || info.Size() > MaxFile {
		p.mu.Unlock()
		return importConfig{}, false
	}
	key := statStamp(info)
	p.impMu.Lock()
	if p.imp != nil && p.imp.key == key {
		c := *p.imp
		p.impMu.Unlock()
		p.mu.Unlock()
		return c, false
	}
	p.impMu.Unlock()
	data, ok := p.readProjectFile(info)
	p.mu.Unlock()
	if !ok {
		return importConfig{}, false // changed while it was read: the next call reads it again
	}
	cfg = importConfig{key: key, paths: map[string]bool{}}
	cfg.userOnly, _ = config.UserOnlyKeyIn(data) // bytes that do not read: Load's error, not this one's
	if is, err := model.ProjectFileImports(data); err == nil {
		for _, i := range is {
			cfg.paths[i.Path] = true
		}
	}
	p.impMu.Lock()
	p.imp = &cfg
	p.impMu.Unlock()
	return cfg, false
}

// readProjectFile reads domainforge.yaml whole, as info described it (no
// link followed, never past its size); ok is false when it is not that
// file any more or does not read (under p.mu).
func (p *Project) readProjectFile(info os.FileInfo) ([]byte, bool) {
	f, err := p.root.OpenFile(model.ProjectFile, os.O_RDONLY|syscallNonblock, 0)
	if err != nil {
		return nil, false
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil || !sameStat(info, st) || !st.Mode().IsRegular() {
		return nil, false
	}
	data, err := io.ReadAll(io.LimitReader(f, info.Size()+1))
	if err != nil || int64(len(data)) != info.Size() {
		return nil, false
	}
	return data, true
}

// openImport runs the checks for one import call: the project served and
// on disk, its domainforge.yaml setting no user-only key (natively that is
// a config error for every command) and naming the path in an imports:
// entry, then the opener's, then a regular domainforge.yaml in the import.
func (h *handler) openImport(r *http.Request) (*Project, string, *os.Root, error) {
	p, err := h.project(r)
	if err != nil {
		return nil, "", nil, err
	}
	ip, err := importPath(r)
	if err != nil {
		return nil, "", nil, err
	}
	cfg, missing := p.importConfig()
	switch {
	case missing:
		return nil, "", nil, gone(p.Name())
	case cfg.userOnly != "":
		return nil, "", nil, contract.Fail(contract.ExitUsage, config.CodeInvalid,
			cfg.userOnly+" cannot be set in a project file ("+model.ProjectFile+"); set it in your user config or as "+config.EnvVar(cfg.userOnly),
			"domainforge config path")
	case !cfg.paths[ip]:
		return nil, "", nil, notListed()
	case h.imports == nil:
		return nil, "", nil, notAllowed(ip, "is outside the directories import_roots allows")
	}
	root, err := h.imports.OpenRoot(p.Dir, ip)
	if err != nil {
		return nil, "", nil, err
	}
	if err := projectFileIn(root, ip); err != nil {
		_ = root.Close()
		return nil, "", nil, err
	}
	return p, ip, root, nil
}

// projectFileIn refuses an import whose directory holds no regular
// domainforge.yaml, in native loading's words (core's readImport): none is
// import.not_found, anything else there (a link, a directory, a FIFO)
// import.unreadable, as Load's project.unreadable.
func projectFileIn(root *os.Root, path string) error {
	info, err := root.Lstat(model.ProjectFile)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return contract.Fail(contract.ExitNotFound, model.CodeImportNotFound,
			path+" is not a DomainForge project (no "+model.ProjectFile+" with a project: section)", "")
	case err != nil || !info.Mode().IsRegular():
		return contract.Fail(contract.ExitUnavailable, model.CodeImportUnreadable,
			path+" does not load: "+model.CodeUnreadable+" at "+model.ProjectFile, "validate the imported project")
	}
	return nil
}

// importErr words a walk's refusal of an import as the import's: over a
// cap import.too_large, a file that cannot be read import.unreadable;
// the path as the entry writes it, never the server's.
func importErr(path string, err error) error {
	probs := contract.ProblemsOf(err)
	if len(probs) == 0 {
		return err
	}
	pr := probs[0]
	switch pr.Code {
	case "project.too_large":
		return contract.Fail(contract.ExitUsage, model.CodeImportTooLarge,
			"import path "+path+" is over the playground's caps for one tree: "+afterColon(pr.Message), pr.Hint)
	case model.CodeUnreadable:
		return contract.Fail(contract.ExitUnavailable, model.CodeImportUnreadable,
			"import path "+path+" does not read: "+afterColon(pr.Message), "")
	}
	return err
}

// afterColon is a walk message's reason, after its "project NAME …:".
func afterColon(msg string) string {
	if _, why, ok := strings.Cut(msg, ": "); ok {
		return why
	}
	return msg
}

// importTree is GET /{id}/import?path=P: the import's model files' tree.
// It takes the encode slot as a tree does (a tree's bytes are large), and
// neither the project's mutex nor its lease: an import is never written.
func (h *handler) importTree(w http.ResponseWriter, r *http.Request) {
	_, ip, root, err := h.openImport(r)
	if err != nil {
		h.fail(w, err)
		return
	}
	defer func() { _ = root.Close() }()
	ctx := r.Context()
	h.waiting.Add(1)
	select {
	case h.encode <- struct{}{}:
		h.waiting.Add(-1)
	case <-ctx.Done():
		h.waiting.Add(-1)
		h.fail(w, apiguard.Busy("the files API"))
		return
	}
	t, err := walkImport(ctx, root, ip, walkRead)
	if err != nil {
		<-h.encode
		h.fail(w, err)
		return
	}
	exit, status, b := encodeEnvelope(h.log, contract.Success(t, nil, nil), nil)
	t = TreeOut{}
	<-h.encode
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(TreeWriteTimeout))
	send(w, exit, status, b)
}

// importStamp is GET /{id}/import/stamp?path=P: the import's stamp, so
// the page sees an outside edit to it (Changes on disk).
func (h *handler) importStamp(w http.ResponseWriter, r *http.Request) {
	_, ip, root, err := h.openImport(r)
	if err != nil {
		h.fail(w, err)
		return
	}
	defer func() { _ = root.Close() }()
	t, err := walkImport(r.Context(), root, ip, walkStat)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeEnvelope(w, h.log, contract.Success(StampOut{Stamp: t.Stamp}, nil, nil), nil)
}

// walkImport walks an import's model files (model.LoadReads), named by
// its path for messages; on a disk that folds case (domainforge.yaml and
// DOMAINFORGE.YAML one file: no probe, serve never writes in an import)
// Load's fixed names match in any case, and the tree says so.
func walkImport(ctx context.Context, root *os.Root, path string, mode walkMode) (TreeOut, error) {
	fold := sameEntry(root, model.ProjectFile, strings.ToUpper(model.ProjectFile))
	t, err := walkWith(ctx, root, path, mode, nil, &importWalk{fold: fold})
	if err != nil {
		return TreeOut{}, importErr(path, err)
	}
	t.CaseInsensitive = fold
	if t.Files == nil {
		t.Files = []FileWire{}
	}
	if t.Dirs == nil {
		t.Dirs = []string{}
	}
	if t.Links == nil {
		t.Links = []LinkWire{}
	}
	if t.Skipped == nil {
		t.Skipped = []SkippedWire{}
	}
	return t, nil
}
